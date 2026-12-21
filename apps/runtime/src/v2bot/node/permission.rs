//! M3.5：`permission.request` 的本地策略与占位响应（M3-D6）。
//!
//! M3 不等待浏览器答复：runtime 按 `v2bot.node.permissionPolicy` 本地决策
//! （默认 `deny`；`readonly` 仅放行只读工具 `read_file`/`list_dir`/`stat`；`allow` 全放行），
//! 立即回一条 `permission.response` 占位帧；响应与错误均不包含工具参数或密钥。

use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{SystemTime, UNIX_EPOCH};

use serde_json::{json, Value};

use crate::v2bot::config::PermissionPolicy;
use crate::v2bot::format_ts;
use crate::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};

fn next_response_id() -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = COUNTER.fetch_add(1, Ordering::SeqCst);
    format!("perm.resp-{nanos:x}-{seq:x}")
}

/// 一次权限帧的本地决策结果。
#[derive(Debug, Clone, PartialEq)]
pub struct PermissionOutcome {
    pub request_id: String,
    pub tool: String,
    /// `"allow"` 或 `"deny"`。
    pub decision: &'static str,
    pub policy: PermissionPolicy,
    /// 回发给网关的 `permission.response` 帧（占位，M4 由浏览器答复替换）。
    pub response: Envelope,
}

fn field_str(data: &Value, key: &str) -> String {
    data.get(key)
        .and_then(Value::as_str)
        .unwrap_or("")
        .trim()
        .to_string()
}

/// 计算本地决策并构造 `permission.response` 占位帧。
pub fn handle_permission_request(
    policy: PermissionPolicy,
    node_id: &str,
    env: &Envelope,
    now: i64,
) -> PermissionOutcome {
    let mut request_id = field_str(&env.data, "requestId");
    if request_id.is_empty() {
        request_id = env.id.clone();
    }
    let tool = field_str(&env.data, "tool");
    let decision = policy.decide(&tool);
    let response = Envelope {
        v: PROTOCOL_VERSION,
        msg_type: MessageType::PermissionResponse,
        id: next_response_id(),
        ts: format_ts(now),
        node_id: node_id.to_string(),
        bot_id: env.bot_id.clone(),
        session_id: env.session_id.clone(),
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({
            "requestId": request_id,
            "tool": tool,
            "decision": decision,
            "policy": policy.as_str(),
            "placeholder": true,
        }),
    };
    PermissionOutcome {
        request_id,
        tool,
        decision,
        policy,
        response,
    }
}
