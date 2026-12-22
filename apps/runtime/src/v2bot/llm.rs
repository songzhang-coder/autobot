//! OpenAI 兼容 `chat/completions`（M1 非流式）。
//!
//! 不新增 HTTP 客户端 crate：复用系统 `curl` 子进程（与 `update.rs` 同思路）。
//! 模型密钥只写进 600 权限的临时 curl 配置文件（不进 argv、不进日志），用完即删。

use std::io::Write;
use std::path::PathBuf;
use std::process::{Command, Stdio};

use serde_json::{json, Value};

use super::config::{resolve_chat_completions_url, LlmConfig};
use super::{V2Error, V2Result};

#[derive(Debug, Clone, PartialEq)]
pub struct ChatMessage {
    pub role: String,
    pub content: String,
    /// assistant 消息的 tool_calls（OpenAI 原始数组），按原样回传。
    pub tool_calls: Option<Value>,
    pub tool_call_id: Option<String>,
}

impl ChatMessage {
    pub fn text(role: &str, content: &str) -> Self {
        Self {
            role: role.to_string(),
            content: content.to_string(),
            tool_calls: None,
            tool_call_id: None,
        }
    }
}

#[derive(Debug, Clone)]
pub struct ChatRequest {
    pub model: String,
    pub messages: Vec<ChatMessage>,
    pub tools: Vec<Value>,
}

#[derive(Debug, Clone, PartialEq)]
pub struct ToolCall {
    pub id: String,
    pub name: String,
    pub arguments: Value,
}

/// O6a / R14：OpenAI 兼容响应里的 token 用量（字段缺失容错为 0）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct TokenUsage {
    /// 输入（prompt）token 总数（包含 `cached_tokens`）。
    pub prompt_tokens: i64,
    /// 输出（completion）token 总数。
    pub completion_tokens: i64,
    /// 其中命中提示缓存的输入 token（`prompt_tokens_details.cached_tokens`）。
    pub cached_tokens: i64,
}

/// R15 / O6b：一次 provider 尝试的留痕（不含任何凭据/密文）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AttemptTrace {
    pub provider_id: String,
    /// `ok` / `config` / `network` / `timeout` / `http_NNN` / `parse` / `http_error`
    pub outcome: String,
    /// 失败后是否允许继续尝试链上的下一个 provider。
    pub fallback_eligible: bool,
    pub duration_ms: u64,
}

#[derive(Debug, Clone, PartialEq)]
pub struct ChatResponse {
    pub content: String,
    pub tool_calls: Vec<ToolCall>,
    /// 响应 `usage`；缺省/非对象为 `None`（不记用量行）。
    pub usage: Option<TokenUsage>,
    /// 命中的 gateway provider id；本地配置调用为空串。
    pub provider_id: String,
    /// R15 / O6b：本次调用按顺序留下的尝试记录（本地直连为空）。
    pub attempts: Vec<AttemptTrace>,
}

pub fn build_body(req: &ChatRequest) -> Value {
    let mut messages: Vec<Value> = Vec::with_capacity(req.messages.len());
    for m in &req.messages {
        let mut item = json!({"role": m.role, "content": m.content});
        if let Some(calls) = &m.tool_calls {
            item["tool_calls"] = calls.clone();
        }
        if let Some(id) = &m.tool_call_id {
            item["tool_call_id"] = Value::String(id.clone());
        }
        messages.push(item);
    }
    let mut body = json!({
        "model": req.model,
        "messages": messages,
        "stream": false,
    });
    if !req.tools.is_empty() {
        body["tools"] = Value::Array(req.tools.clone());
        body["tool_choice"] = Value::String("auto".into());
    }
    body
}

pub fn parse_response(v: &Value) -> V2Result<ChatResponse> {
    let choice = v
        .get("choices")
        .and_then(Value::as_array)
        .and_then(|a| a.first())
        .ok_or_else(|| V2Error::Llm("response has no choices".into()))?;
    let message = choice
        .get("message")
        .ok_or_else(|| V2Error::Llm("response choice has no message".into()))?;
    let content = match message.get("content") {
        Some(Value::String(s)) => s.clone(),
        Some(Value::Array(parts)) => parts
            .iter()
            .filter_map(|p| p.get("text").and_then(Value::as_str))
            .collect::<Vec<_>>()
            .join(""),
        _ => String::new(),
    };
    let mut tool_calls = Vec::new();
    if let Some(calls) = message.get("tool_calls").and_then(Value::as_array) {
        for call in calls {
            let id = call
                .get("id")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string();
            let func = call.get("function").cloned().unwrap_or(Value::Null);
            let name = func
                .get("name")
                .and_then(Value::as_str)
                .unwrap_or("")
                .to_string();
            let args_raw = func.get("arguments").cloned().unwrap_or(Value::Null);
            let arguments = match args_raw {
                Value::String(s) => serde_json::from_str(&s).unwrap_or(Value::String(s)),
                other => other,
            };
            tool_calls.push(ToolCall {
                id,
                name,
                arguments,
            });
        }
    }
    let usage = parse_usage(v.get("usage"));
    Ok(ChatResponse {
        content,
        tool_calls,
        usage,
        provider_id: String::new(),
        attempts: Vec::new(),
    })
}

/// 解析响应 `usage`：`prompt_tokens` / `completion_tokens` / `prompt_tokens_details.cached_tokens`
/// （兼容 `input_tokens` / `output_tokens` 别名；负数按 0；缺失字段 0；缺整个 usage 返回 None）。
pub fn parse_usage(raw: Option<&Value>) -> Option<TokenUsage> {
    let usage = raw?.as_object()?;
    let pick = |keys: &[&str]| -> i64 {
        keys.iter()
            .find_map(|k| usage.get(*k).and_then(Value::as_i64))
            .unwrap_or(0)
            .max(0)
    };
    let cached = usage
        .get("prompt_tokens_details")
        .and_then(Value::as_object)
        .and_then(|d| d.get("cached_tokens"))
        .and_then(Value::as_i64)
        .unwrap_or(0)
        .max(0);
    Some(TokenUsage {
        prompt_tokens: pick(&["prompt_tokens", "input_tokens"]),
        completion_tokens: pick(&["completion_tokens", "output_tokens"]),
        cached_tokens: cached,
    })
}

pub fn call(cfg: &LlmConfig, req: &ChatRequest) -> V2Result<ChatResponse> {
    call_once(cfg, req).map_err(|e| V2Error::Llm(e.detail))
}

/// R15 / O6b：单次 curl 调用失败时的分类（outcome 用于留痕/日志，eligible 决定是否回退）。
#[derive(Debug)]
struct AttemptError {
    outcome: String,
    eligible: bool,
    detail: String,
}

impl AttemptError {
    fn new(outcome: impl Into<String>, eligible: bool, detail: impl Into<String>) -> Self {
        Self {
            outcome: outcome.into(),
            eligible,
            detail: detail.into(),
        }
    }
}

/// HTTP 状态码映射：401/403（凭据各自独立）/408/429/5xx 可回退；其余 4xx 不重试。
fn http_outcome(status: u16) -> (String, bool) {
    let eligible = matches!(status, 401 | 403 | 408 | 429) || status >= 500;
    (format!("http_{status}"), eligible)
}

/// 从 curl `--write-out "\n%{http_code}"` 追加的尾部拆出 body 与状态码。
fn split_http_status(stdout: &str) -> (&str, Option<u16>) {
    if let Some(idx) = stdout.rfind('\n') {
        let tail = stdout[idx + 1..].trim();
        if tail.len() == 3 && tail.bytes().all(|b| b.is_ascii_digit()) {
            if let Ok(code) = tail.parse::<u16>() {
                return (&stdout[..idx], Some(code));
            }
        }
    }
    (stdout, None)
}

fn call_once(cfg: &LlmConfig, req: &ChatRequest) -> Result<ChatResponse, AttemptError> {
    let url = resolve_chat_completions_url(&cfg.base_url);
    if url.is_empty() {
        return Err(AttemptError::new("config", true, "llm baseUrl is empty"));
    }
    let body = build_body(req);
    let payload = serde_json::to_string(&body)
        .map_err(|e| AttemptError::new("config", true, format!("encode request: {e}")))?;
    let conf_path = write_curl_conf(&url, &cfg.api_key, cfg.timeout_sec)
        .map_err(|e| AttemptError::new("config", true, format!("write curl conf: {e}")))?;
    let guard = ConfGuard(Some(conf_path.clone()));

    let mut child = Command::new(curl_bin())
        .arg("--config")
        .arg(&conf_path)
        .arg("--write-out")
        .arg("\n%{http_code}")
        .arg("--data-binary")
        .arg("@-")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| AttemptError::new("network", true, format!("spawn curl: {e}")))?;
    if let Some(mut stdin) = child.stdin.take() {
        if let Err(e) = stdin.write_all(payload.as_bytes()) {
            return Err(AttemptError::new(
                "network",
                true,
                format!("write curl stdin: {e}"),
            ));
        }
    }
    let output = child
        .wait_with_output()
        .map_err(|e| AttemptError::new("network", true, format!("wait curl: {e}")))?;
    drop(guard);

    let stdout = String::from_utf8_lossy(&output.stdout);
    let (body_text, http_status) = split_http_status(&stdout);
    if !output.status.success() {
        let code = output.status.code().unwrap_or(-1);
        let stderr = String::from_utf8_lossy(&output.stderr);
        let hint = classify_exit(code);
        let (outcome, eligible) = if code == 28 {
            ("timeout".to_string(), true)
        } else if code == 22 {
            match http_status {
                Some(status) if status >= 400 => http_outcome(status),
                _ => ("http_error".to_string(), false),
            }
        } else {
            // 6/DNS、7/connect、35/TLS、52/empty reply、56/recv 等网络层错误均可回退。
            ("network".to_string(), true)
        };
        let detail = match http_status {
            Some(status) if code == 22 => format!(
                "curl exit {code} ({hint}, http {status}): {}",
                truncate(&stderr, 200)
            ),
            _ => format!("curl exit {code} ({hint}): {}", truncate(&stderr, 200)),
        };
        return Err(AttemptError::new(outcome, eligible, detail));
    }
    if let Some(status) = http_status {
        if !(200..300).contains(&status) {
            let (outcome, eligible) = http_outcome(status);
            let detail = format!("curl http {status}: {}", truncate(body_text, 200));
            return Err(AttemptError::new(outcome, eligible, detail));
        }
    }
    let value: Value = serde_json::from_str(body_text.trim())
        .map_err(|e| AttemptError::new("parse", true, format!("parse response JSON: {e}")))?;
    parse_response(&value).map_err(|e| AttemptError::new("parse", true, e.to_string()))
}

/// 组装失败回退链：显式/按模型命中的主选在前，其后按 `providerOrder` 保序去重。
#[cfg(feature = "v2-node")]
fn build_chain(primary: Option<&str>, order: &[String]) -> Vec<String> {
    let mut chain: Vec<String> = Vec::new();
    if let Some(p) = primary.map(str::trim).filter(|s| !s.is_empty()) {
        chain.push(p.to_string());
    }
    for id in order {
        let id = id.trim();
        if !id.is_empty() && !chain.iter().any(|existing| existing == id) {
            chain.push(id.to_string());
        }
    }
    chain
}

/// 按链依次解析 provider 并调用；可回退失败继续，不可回退失败立即终止。
#[cfg(feature = "v2-node")]
fn call_chain(
    db: &crate::v2bot::db::Db,
    token: &str,
    chain: &[String],
    fallback: &LlmConfig,
    req: &ChatRequest,
) -> V2Result<ChatResponse> {
    let log_fallback = chain.len() > 1;
    let mut attempts: Vec<AttemptTrace> = Vec::with_capacity(chain.len());
    let mut failures: Vec<String> = Vec::new();
    let mut last_detail = String::new();

    for (idx, id) in chain.iter().enumerate() {
        let attempt = idx + 1;
        let started = std::time::Instant::now();
        let resolved = match crate::v2bot::provider_store::resolve_llm_config(
            db, token, id, fallback,
        ) {
            Ok(cfg) => cfg,
            Err(msg) => {
                let duration_ms = started.elapsed().as_millis() as u64;
                attempts.push(AttemptTrace {
                    provider_id: id.clone(),
                    outcome: "config".into(),
                    fallback_eligible: true,
                    duration_ms,
                });
                failures.push(format!("{id}(config)"));
                last_detail = msg;
                if log_fallback {
                    eprintln!(
                            "ts={} phase=llm-fallback provider={} attempt={} outcome=config fallbackEligible=true durationMs={}",
                            super::now_secs(),
                            id,
                            attempt,
                            duration_ms
                        );
                }
                continue;
            }
        };
        match call_once(&resolved, req) {
            Ok(mut resp) => {
                let duration_ms = started.elapsed().as_millis() as u64;
                attempts.push(AttemptTrace {
                    provider_id: id.clone(),
                    outcome: "ok".into(),
                    fallback_eligible: false,
                    duration_ms,
                });
                resp.provider_id = id.clone();
                resp.attempts = attempts;
                if log_fallback {
                    eprintln!(
                        "ts={} phase=llm-fallback provider={} attempt={} outcome=ok fallbackEligible=false durationMs={}",
                        super::now_secs(),
                        id,
                        attempt,
                        duration_ms
                    );
                    eprintln!(
                        "ts={} phase=llm-fallback result=ok provider={} attempts={}",
                        super::now_secs(),
                        id,
                        attempt
                    );
                }
                return Ok(resp);
            }
            Err(err) => {
                let duration_ms = started.elapsed().as_millis() as u64;
                attempts.push(AttemptTrace {
                    provider_id: id.clone(),
                    outcome: err.outcome.clone(),
                    fallback_eligible: err.eligible,
                    duration_ms,
                });
                failures.push(format!("{id}({})", err.outcome));
                if log_fallback {
                    eprintln!(
                        "ts={} phase=llm-fallback provider={} attempt={} outcome={} fallbackEligible={} durationMs={}",
                        super::now_secs(),
                        id,
                        attempt,
                        err.outcome,
                        err.eligible,
                        duration_ms
                    );
                }
                if !err.eligible {
                    return Err(V2Error::Llm(format!(
                        "provider {id} 失败({}): {}",
                        err.outcome, err.detail
                    )));
                }
                last_detail = err.detail;
            }
        }
    }

    if log_fallback {
        eprintln!(
            "ts={} phase=llm-fallback result=exhausted attempts={}",
            super::now_secs(),
            chain.len()
        );
    }
    Err(V2Error::Llm(format!(
        "所有 provider 均失败: {}; 最后错误: {}",
        failures.join(", "),
        last_detail
    )))
}

/// M3.4 / R15：按 `providerId` 取本地解密后的 `LlmConfig` 再调用；失败按 `providerOrder` 回退。
#[cfg(feature = "v2-node")]
pub fn call_with_provider(
    db: &crate::v2bot::db::Db,
    token: &str,
    provider_id: &str,
    fallback: &LlmConfig,
    req: &ChatRequest,
) -> V2Result<ChatResponse> {
    let chain = build_chain(Some(provider_id), &fallback.provider_order);
    if chain.is_empty() {
        return Err(V2Error::Llm(format!(
            "provider 未配置: {}",
            provider_id.trim()
        )));
    }
    call_chain(db, token, &chain, fallback, req)
}

/// M3.4 / R15：按模型名选择 gateway provider（匹配不到按 `providerOrder` 回退链，仍为空则本地配置）。
#[cfg(feature = "v2-node")]
pub fn call_for_model(
    db: &crate::v2bot::db::Db,
    token: &str,
    model: &str,
    fallback: &LlmConfig,
    req: &ChatRequest,
) -> V2Result<ChatResponse> {
    let matched =
        crate::v2bot::provider_store::find_provider_id_by_model(db, model).map_err(V2Error::Llm)?;
    let chain = build_chain(matched.as_deref(), &fallback.provider_order);
    if chain.is_empty() {
        let mut resp = call(fallback, req)?;
        resp.provider_id = String::new();
        resp.attempts = Vec::new();
        return Ok(resp);
    }
    call_chain(db, token, &chain, fallback, req)
}

fn classify_exit(code: i32) -> &'static str {
    match code {
        22 => "http_error",
        28 => "timeout",
        6 => "dns_error",
        7 => "connect_error",
        35 => "tls_error",
        _ => "curl_error",
    }
}

fn truncate(s: &str, max: usize) -> String {
    // 只保留单行、限长；调用方保证不含密钥（curl 的 stderr 不会回显 header 值）。
    let line: String = s.lines().next().unwrap_or("").trim().to_string();
    if line.chars().count() <= max {
        return line;
    }
    line.chars().take(max).collect::<String>() + "…"
}

fn write_curl_conf(url: &str, api_key: &str, timeout_sec: u64) -> V2Result<PathBuf> {
    // M3.6：并发线程可能读到同一纳秒时间戳（CI 实测 v2bot_wake 的 T1/T4 撞名互相覆盖
    // curl conf，导致请求打到另一个测试的 mock）；文件名补 pid + 进程内原子序号保证唯一。
    use std::sync::atomic::{AtomicU64, Ordering};
    static SEQ: AtomicU64 = AtomicU64::new(0);
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = SEQ.fetch_add(1, Ordering::SeqCst);
    let path = std::env::temp_dir().join(format!(
        "autobot-v2-curl-{}-{nanos}-{seq}.conf",
        std::process::id()
    ));
    let conf = format!(
        "url = \"{}\"\nheader = \"Authorization: Bearer {}\"\nheader = \"Content-Type: application/json\"\nsilent\nshow-error\nfail-with-body\nmax-time = {}\n",
        escape_conf(url),
        escape_conf(api_key),
        timeout_sec
    );
    std::fs::write(&path, conf)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600));
    }
    Ok(path)
}

fn escape_conf(raw: &str) -> String {
    raw.replace('\\', "\\\\").replace('"', "\\\"")
}

struct ConfGuard(Option<PathBuf>);

impl Drop for ConfGuard {
    fn drop(&mut self) {
        if let Some(path) = self.0.take() {
            let _ = std::fs::remove_file(path);
        }
    }
}

/// 与 `update.rs` 一致：Windows 用 `curl.exe`，其它平台用 `curl`。
fn curl_bin() -> &'static str {
    if cfg!(target_os = "windows") {
        "curl.exe"
    } else {
        "curl"
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn body_includes_system_history_and_tools() {
        let req = ChatRequest {
            model: "m".into(),
            messages: vec![
                ChatMessage::text("system", "you are a bot"),
                ChatMessage::text("user", "wake up"),
            ],
            tools: vec![json!({"type":"function","function":{"name":"read_file"}})],
        };
        let body = build_body(&req);
        assert_eq!(body["model"], "m");
        assert_eq!(body["messages"][0]["role"], "system");
        assert_eq!(body["messages"][1]["content"], "wake up");
        assert_eq!(body["tools"][0]["function"]["name"], "read_file");
        assert_eq!(body["tool_choice"], "auto");
        assert_eq!(body["stream"], false);
    }

    #[test]
    fn body_without_tools_has_no_tools_key() {
        let req = ChatRequest {
            model: "m".into(),
            messages: vec![ChatMessage::text("user", "hi")],
            tools: vec![],
        };
        let body = build_body(&req);
        assert!(body.get("tools").is_none());
    }

    #[test]
    fn parse_content_and_tool_calls() {
        let v = json!({"choices":[{"message":{"content":"ok","tool_calls":[
            {"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}
        ]}}]});
        let resp = parse_response(&v).unwrap();
        assert_eq!(resp.content, "ok");
        assert_eq!(resp.tool_calls[0].name, "read_file");
        assert_eq!(resp.tool_calls[0].arguments["path"], "a.txt");
    }

    #[test]
    fn parse_empty_content_and_no_tool_calls() {
        let v = json!({"choices":[{"message":{"content":null}}]});
        let resp = parse_response(&v).unwrap();
        assert!(resp.content.is_empty());
        assert!(resp.tool_calls.is_empty());
    }

    #[test]
    fn missing_choices_is_error_not_panic() {
        let err = parse_response(&json!({"error":{"message":"nope"}})).unwrap_err();
        assert!(err.to_string().contains("choices"));
    }

    #[test]
    fn curl_conf_escapes_quotes_and_is_private() {
        let path = write_curl_conf("https://x/v1/chat/completions", "k\"ey", 30).unwrap();
        let text = std::fs::read_to_string(&path).unwrap();
        assert!(text.contains("max-time = 30"));
        assert!(text.contains("url = \"https://x/v1/chat/completions\""));
        assert!(!text.contains("k\"ey"));
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = std::fs::metadata(&path).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode, 0o600);
        }
        let _ = std::fs::remove_file(path);
    }

    #[test]
    fn curl_conf_paths_are_unique_under_concurrency() {
        // M3.6：多个线程同时写 curl conf 时路径不能碰撞（各自内容也要独立）。
        let mut handles = Vec::new();
        for i in 0..16 {
            handles.push(std::thread::spawn(move || {
                let url = format!("http://127.0.0.1:{}/v1/chat/completions", 18000 + i);
                let path = write_curl_conf(&url, "k", 30).unwrap();
                let text = std::fs::read_to_string(&path).unwrap();
                let _ = std::fs::remove_file(&path);
                (path, url, text)
            }));
        }
        let mut seen = std::collections::HashSet::new();
        for h in handles {
            let (path, url, text) = h.join().unwrap();
            assert!(
                seen.insert(path.clone()),
                "duplicate curl conf path: {path:?}"
            );
            assert!(
                text.contains(&format!("url = \"{url}\"")),
                "conf content mixed up for {url}: {text}"
            );
        }
    }
}
