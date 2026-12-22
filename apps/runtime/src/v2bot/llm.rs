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

#[derive(Debug, Clone, PartialEq)]
pub struct ChatResponse {
    pub content: String,
    pub tool_calls: Vec<ToolCall>,
    /// 响应 `usage`；缺省/非对象为 `None`（不记用量行）。
    pub usage: Option<TokenUsage>,
    /// 命中的 gateway provider id；本地配置调用为空串。
    pub provider_id: String,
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
    let url = resolve_chat_completions_url(&cfg.base_url);
    if url.is_empty() {
        return Err(V2Error::Llm("llm baseUrl is empty".into()));
    }
    let body = build_body(req);
    let payload = serde_json::to_string(&body)?;
    let conf_path = write_curl_conf(&url, &cfg.api_key, cfg.timeout_sec)?;
    let guard = ConfGuard(Some(conf_path.clone()));

    let mut child = Command::new(curl_bin())
        .arg("--config")
        .arg(&conf_path)
        .arg("--data-binary")
        .arg("@-")
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| V2Error::Llm(format!("spawn curl: {e}")))?;
    if let Some(mut stdin) = child.stdin.take() {
        stdin
            .write_all(payload.as_bytes())
            .map_err(|e| V2Error::Llm(format!("write curl stdin: {e}")))?;
    }
    let output = child
        .wait_with_output()
        .map_err(|e| V2Error::Llm(format!("wait curl: {e}")))?;
    drop(guard);

    if !output.status.success() {
        let code = output.status.code().unwrap_or(-1);
        let stderr = String::from_utf8_lossy(&output.stderr);
        let hint = classify_exit(code);
        return Err(V2Error::Llm(format!(
            "curl exit {code} ({hint}): {}",
            truncate(&stderr, 200)
        )));
    }
    let stdout = String::from_utf8_lossy(&output.stdout);
    let value: Value = serde_json::from_str(stdout.trim())
        .map_err(|e| V2Error::Llm(format!("parse response JSON: {e}")))?;
    parse_response(&value)
}

/// M3.4：按 `providerId` 取本地解密后的 `LlmConfig` 再调用（保持 [`call`] 兼容 M2 测试）。
#[cfg(feature = "v2-node")]
pub fn call_with_provider(
    db: &crate::v2bot::db::Db,
    token: &str,
    provider_id: &str,
    fallback: &LlmConfig,
    req: &ChatRequest,
) -> V2Result<ChatResponse> {
    let resolved =
        crate::v2bot::provider_store::resolve_llm_config(db, token, provider_id, fallback)
            .map_err(V2Error::Llm)?;
    let mut resp = call(&resolved, req)?;
    resp.provider_id = provider_id.trim().to_string();
    Ok(resp)
}

/// M3.4：按模型名选择 gateway provider（匹配不到回退本地 `fallback`）再调用。
#[cfg(feature = "v2-node")]
pub fn call_for_model(
    db: &crate::v2bot::db::Db,
    token: &str,
    model: &str,
    fallback: &LlmConfig,
    req: &ChatRequest,
) -> V2Result<ChatResponse> {
    let (resolved, matched_id) = crate::v2bot::provider_store::resolve_llm_config_by_model_with_id(
        db, token, model, fallback,
    )
    .map_err(V2Error::Llm)?;
    let mut resp = call(&resolved, req)?;
    resp.provider_id = matched_id;
    Ok(resp)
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
