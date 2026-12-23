//! M4.4：`ask` 权限策略的待决表与工具执行门。
//!
//! - 非 `ask` 策略（`deny`/`readonly`/`allow`）保持 M3 行为：工具执行不被拦截，
//!   仅用于本地即时决策（不联网）。
//! - `ask` 策略：只读工具（`read_file`/`list_dir`/`stat`）直接放行；`write_file`/`exec`
//!   在工具执行前调用 [`PermissionGate::authorize`]，向网关发 `permission.request`
//!   并等待 `permission.response`（由会话循环经 [`PermissionGate::route_response`] 路由）。
//!   超时 / 取消 / 无应答一律拒绝且不执行工具；返回文本分别对应 `permission timeout` /
//!   `permission cancelled` / `permission denied`。任何日志/错误都不包含工具参数或密钥。

use std::collections::{HashMap, VecDeque};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{mpsc, Mutex};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{json, Value};

use crate::v2bot::config::{NodeConfig, PermissionPolicy};
use crate::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};
use crate::v2bot::{format_ts, now_secs};

/// `ask` 策略下直接放行的只读工具集合（与 `readonly` 策略一致）。
pub const READONLY_TOOLS: [&str; 3] = ["read_file", "list_dir", "stat"];

/// 需要浏览器确认的工具（`ask` 策略）。
pub const ASK_TOOLS: [&str; 2] = ["write_file", "exec"];

/// `permission.request.data.expiresAt` 的默认相对时间（秒），仅用于无 config 构造。
pub const DEFAULT_ASK_TIMEOUT_SEC: u64 = 60;

/// 工具执行门的裁决。
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum PermissionVerdict {
    /// 允许执行工具。
    Allow,
    /// 拒绝执行（携带工具错误文本，不含参数/密钥）。
    Deny(String),
}

/// 权限门统计（供会话统计/测试；不含工具参数）。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct PermissionStats {
    pub requests: u64,
    pub allowed: u64,
    pub denied: u64,
    pub timeouts: u64,
    pub cancelled: u64,
}

struct PendingAsk {
    reply: mpsc::Sender<&'static str>,
}

struct GateInner {
    pending: HashMap<String, PendingAsk>,
    outbound: VecDeque<Envelope>,
    stats: PermissionStats,
}

/// 进程内权限门：待决表 + 出站 `permission.request` 队列 + 统计。
pub struct PermissionGate {
    node_id: String,
    policy: PermissionPolicy,
    timeout: Duration,
    inner: Mutex<GateInner>,
}

fn next_request_id() -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = COUNTER.fetch_add(1, Ordering::SeqCst);
    format!("perm-{nanos:x}-{seq:x}")
}

fn next_frame_id() -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = COUNTER.fetch_add(1, Ordering::SeqCst);
    format!("perm.req-{nanos:x}-{seq:x}")
}

fn field_str(data: &Value, key: &str) -> String {
    data.get(key)
        .and_then(Value::as_str)
        .unwrap_or("")
        .trim()
        .to_string()
}

/// 从工具参数提取可展示的 `argv`（不包含文件正文等大字段/潜在秘密）。
pub fn permission_argv(tool: &str, args: &Value) -> Option<Value> {
    match tool {
        "exec" => match args.get("argv") {
            Some(Value::Array(items)) => Some(Value::Array(
                items
                    .iter()
                    .map(|v| match v {
                        Value::String(s) => Value::String(s.chars().take(256).collect()),
                        other => Value::String(other.to_string().chars().take(256).collect()),
                    })
                    .collect(),
            )),
            _ => None,
        },
        "write_file" => args
            .get("path")
            .and_then(Value::as_str)
            .map(|p| json!([p.chars().take(256).collect::<String>()])),
        // R8：记忆工具只展示层/键/id（绝不含正文内容）。
        "memory_add" => {
            let layer = args.get("layer").and_then(Value::as_str).unwrap_or("");
            let key = args.get("key").and_then(Value::as_str).unwrap_or("");
            Some(json!([
                layer.chars().take(64).collect::<String>(),
                key.chars().take(64).collect::<String>()
            ]))
        }
        // R32：memory_append 只展示固定标签，绝不发送记忆正文。
        "memory_append" => Some(json!(["memoryFile"])),
        "memory_forget" => {
            if let Some(id) = args.get("id").and_then(Value::as_str) {
                Some(json!([id.chars().take(64).collect::<String>()]))
            } else {
                let layer = args.get("layer").and_then(Value::as_str).unwrap_or("");
                let key = args.get("key").and_then(Value::as_str).unwrap_or("");
                Some(json!([
                    layer.chars().take(64).collect::<String>(),
                    key.chars().take(64).collect::<String>()
                ]))
            }
        }
        _ => None,
    }
}

impl PermissionGate {
    /// 按配置构造：`node.permission_policy` 与 `node.permission_timeout_sec`。
    pub fn from_config(node_id: &str, cfg: &NodeConfig) -> Self {
        let secs = cfg.permission_timeout_sec.clamp(1, 3600);
        Self::new(node_id, cfg.permission_policy, Duration::from_secs(secs))
    }

    /// 显式构造（测试可注入较短超时）。
    pub fn new(node_id: &str, policy: PermissionPolicy, timeout: Duration) -> Self {
        Self {
            node_id: node_id.to_string(),
            policy,
            timeout,
            inner: Mutex::new(GateInner {
                pending: HashMap::new(),
                outbound: VecDeque::new(),
                stats: PermissionStats::default(),
            }),
        }
    }

    pub fn policy(&self) -> PermissionPolicy {
        self.policy
    }

    pub fn timeout(&self) -> Duration {
        self.timeout
    }

    /// 本地即时决策（不联网）：`Some(true)`=放行，`Some(false)`=拒绝，`None`=需向浏览器确认。
    /// 仅 `ask` 策略会返回 `None`（`write_file`/`exec`）。
    pub fn decide(&self, tool: &str) -> Option<bool> {
        let name = tool.trim();
        if self.policy != PermissionPolicy::Ask {
            return Some(self.policy.decide(name) == "allow");
        }
        if READONLY_TOOLS.contains(&name) {
            return Some(true);
        }
        if ASK_TOOLS.contains(&name) {
            return None;
        }
        // R8：记忆工具由 v2bot.tools.memory.write 单独决定（ask 时经 authorize_ask 确认），
        // 节点级 ask 对其放行以免双重确认。
        if crate::v2bot::tools::is_memory_tool(name) {
            return Some(true);
        }
        Some(false)
    }

    /// 工具执行门前置检查：`Allow` 才执行工具；`Deny(text)` 直接生成工具错误文本。
    pub fn authorize(
        &self,
        tool: &str,
        args: &Value,
        run_id: &str,
        bot_id: &str,
        session_id: &str,
        cancel: Option<&AtomicBool>,
    ) -> PermissionVerdict {
        // 非 ask：保持 M3 行为，不拦截工具执行。
        if self.policy != PermissionPolicy::Ask {
            return PermissionVerdict::Allow;
        }
        // R8：记忆工具由 v2bot.tools.memory.write 单独决定（ask 时调用 authorize_ask），
        // 节点级 ask 不拦截也不重复发 permission.request。
        if crate::v2bot::tools::is_memory_tool(tool) {
            return PermissionVerdict::Allow;
        }
        match self.decide(tool) {
            Some(true) => return PermissionVerdict::Allow,
            Some(false) => return PermissionVerdict::Deny("permission denied".to_string()),
            None => {}
        }
        self.ask_browser(tool, args, run_id, bot_id, session_id, cancel)
    }

    /// R8：强制走浏览器确认流程（复用既有 `permission.request` 出站队列与 `route_response`），
    /// 不受 `node.permissionPolicy` 影响；供 `ask` 策略的记忆写入/忘记等逐次确认工具复用。
    pub fn authorize_ask(
        &self,
        tool: &str,
        args: &Value,
        run_id: &str,
        bot_id: &str,
        session_id: &str,
        cancel: Option<&AtomicBool>,
    ) -> PermissionVerdict {
        self.ask_browser(tool, args, run_id, bot_id, session_id, cancel)
    }

    fn ask_browser(
        &self,
        tool: &str,
        args: &Value,
        run_id: &str,
        bot_id: &str,
        session_id: &str,
        cancel: Option<&AtomicBool>,
    ) -> PermissionVerdict {
        let tool = tool.trim();
        let request_id = next_request_id();
        let now = now_secs();
        let expires_at = now + self.timeout.as_secs().max(1) as i64;
        let mut data = json!({
            "requestId": request_id,
            "tool": tool,
            "reason": "ask policy requires browser confirmation",
            "expiresAt": format_ts(expires_at),
        });
        if let Some(argv) = permission_argv(tool, args) {
            data["argv"] = argv;
        }
        if !run_id.trim().is_empty() {
            data["runId"] = json!(run_id.trim());
        }
        let frame = Envelope {
            v: PROTOCOL_VERSION,
            msg_type: MessageType::PermissionRequest,
            id: next_frame_id(),
            ts: format_ts(now),
            node_id: self.node_id.clone(),
            bot_id: Some(bot_id.to_string()).filter(|b| !b.trim().is_empty()),
            session_id: Some(session_id.to_string()).filter(|s| !s.trim().is_empty()),
            seq: None,
            ack: false,
            idempotency_key: None,
            data,
        };
        let (tx, rx) = mpsc::channel::<&'static str>();
        {
            let Ok(mut inner) = self.inner.lock() else {
                return PermissionVerdict::Deny("permission denied".to_string());
            };
            inner
                .pending
                .insert(request_id.clone(), PendingAsk { reply: tx });
            inner.outbound.push_back(frame);
            inner.stats.requests += 1;
        }
        let deadline = Instant::now() + self.timeout;
        loop {
            if cancel.is_some_and(|c| c.load(Ordering::SeqCst)) {
                self.remove_pending(&request_id);
                self.bump(|s| s.cancelled += 1);
                return PermissionVerdict::Deny("permission cancelled".to_string());
            }
            let remaining = deadline.saturating_duration_since(Instant::now());
            if remaining.is_zero() {
                self.remove_pending(&request_id);
                self.bump(|s| {
                    s.timeouts += 1;
                    s.denied += 1;
                });
                return PermissionVerdict::Deny("permission timeout".to_string());
            }
            let slice = remaining.min(Duration::from_millis(20));
            match rx.recv_timeout(slice) {
                Ok("allow") => {
                    self.bump(|s| s.allowed += 1);
                    return PermissionVerdict::Allow;
                }
                Ok(_) => {
                    self.bump(|s| s.denied += 1);
                    return PermissionVerdict::Deny("permission denied".to_string());
                }
                Err(mpsc::RecvTimeoutError::Timeout) => continue,
                Err(mpsc::RecvTimeoutError::Disconnected) => {
                    self.remove_pending(&request_id);
                    self.bump(|s| s.denied += 1);
                    return PermissionVerdict::Deny("permission denied".to_string());
                }
            }
        }
    }

    /// 路由入站 `permission.response`：命中待决则唤醒等待方并返回 true；重复/迟到返回 false。
    pub fn route_response(&self, request_id: &str, decision: &str, _by: &str) -> bool {
        let id = request_id.trim();
        if id.is_empty() {
            return false;
        }
        let Ok(mut inner) = self.inner.lock() else {
            return false;
        };
        let Some(pending) = inner.pending.remove(id) else {
            return false;
        };
        let allow = decision.trim().eq_ignore_ascii_case("allow");
        let _ = pending.reply.send(if allow { "allow" } else { "deny" });
        true
    }

    /// 取走当前待发送的 `permission.request` 帧（由会话循环 `poll_outbound` 发送）。
    pub fn drain_outbound(&self) -> Vec<Envelope> {
        let Ok(mut inner) = self.inner.lock() else {
            return Vec::new();
        };
        inner.outbound.drain(..).collect()
    }

    /// 当前待决数量。
    pub fn pending_count(&self) -> usize {
        self.inner.lock().map(|i| i.pending.len()).unwrap_or(0)
    }

    /// 统计快照。
    pub fn stats(&self) -> PermissionStats {
        self.inner
            .lock()
            .map(|i| i.stats.clone())
            .unwrap_or_default()
    }

    fn remove_pending(&self, request_id: &str) {
        if let Ok(mut inner) = self.inner.lock() {
            inner.pending.remove(request_id);
            inner
                .outbound
                .retain(|f| field_str(&f.data, "requestId") != request_id);
        }
    }

    fn bump(&self, f: impl FnOnce(&mut PermissionStats)) {
        if let Ok(mut inner) = self.inner.lock() {
            f(&mut inner.stats);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn ask_policy_decide_local_tools() {
        let gate = PermissionGate::new("rt-test", PermissionPolicy::Ask, Duration::from_millis(50));
        assert_eq!(gate.decide("read_file"), Some(true));
        assert_eq!(gate.decide("list_dir"), Some(true));
        assert_eq!(gate.decide("stat"), Some(true));
        assert_eq!(gate.decide("write_file"), None);
        assert_eq!(gate.decide("exec"), None);
        assert_eq!(gate.decide("unknown_tool"), Some(false));
    }

    #[test]
    fn parse_argv_omits_write_content() {
        let args = json!({"path": "a.txt", "content": "SECRET-CONTENT"});
        let argv = permission_argv("write_file", &args).expect("argv");
        assert_eq!(argv, json!(["a.txt"]));
        assert!(!argv.to_string().contains("SECRET-CONTENT"));
        let exec_args = json!({"argv": ["echo", "hi"], "cwd": "."});
        assert_eq!(
            permission_argv("exec", &exec_args),
            Some(json!(["echo", "hi"]))
        );
    }
}
