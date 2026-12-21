//! v2 集成测试共用工具：进程内 mock LLM、临时库/工作区、测试配置。
//!
//! 只供 `tests/v2bot_*.rs` 使用；不访问外网、不读真实密钥。
#![allow(dead_code)]

use std::io::{BufRead, BufReader, Read, Write};
use std::net::{TcpListener, TcpStream};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::BotRow;

/// mock LLM 单次响应：HTTP 状态码、JSON body、可选延迟（用于 500/慢响应测试）。
#[derive(Clone, Debug)]
pub struct MockReply {
    pub status: u16,
    pub body: Value,
    pub delay_ms: u64,
}

impl MockReply {
    pub fn ok(body: Value) -> Self {
        Self {
            status: 200,
            body,
            delay_ms: 0,
        }
    }

    pub fn status(status: u16, body: Value) -> Self {
        Self {
            status,
            body,
            delay_ms: 0,
        }
    }

    pub fn slow(delay_ms: u64, body: Value) -> Self {
        Self {
            status: 200,
            body,
            delay_ms,
        }
    }

    pub fn with_delay(mut self, delay_ms: u64) -> Self {
        self.delay_ms = delay_ms;
        self
    }
}

/// 进程内 mock LLM：按顺序回放 `MockReply`（可含 HTTP 500 与延迟）；记录每个请求的 path 与 JSON body。
pub struct MockLlm {
    pub base_url: String,
    requests: Arc<Mutex<Vec<(String, Value)>>>,
}

impl MockLlm {
    pub fn start(responses: Vec<Value>) -> Self {
        Self::start_script(responses.into_iter().map(MockReply::ok).collect())
    }

    pub fn start_script(replies: Vec<MockReply>) -> Self {
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind mock llm");
        let port = listener.local_addr().expect("mock addr").port();
        let requests = Arc::new(Mutex::new(Vec::new()));
        let sink = Arc::clone(&requests);
        std::thread::spawn(move || {
            for (idx, stream) in listener.incoming().enumerate() {
                let Ok(stream) = stream else { break };
                let reply = match read_request(stream.try_clone().expect("clone stream")) {
                    Ok((path, body)) => {
                        sink.lock().expect("requests").push((path, body));
                        replies.get(idx).cloned().unwrap_or_else(|| {
                            MockReply::ok(json!({"choices": [{"message": {"content": "extra"}}]}))
                        })
                    }
                    Err(err) => {
                        eprintln!("mock llm: read request failed: {err}");
                        MockReply::status(500, json!({"error": {"message": err}}))
                    }
                };
                if reply.delay_ms > 0 {
                    std::thread::sleep(Duration::from_millis(reply.delay_ms));
                }
                respond_status(stream, reply.status, &reply.body);
            }
        });
        Self {
            base_url: format!("http://127.0.0.1:{port}"),
            requests,
        }
    }

    pub fn request_count(&self) -> usize {
        self.requests.lock().expect("requests").len()
    }

    pub fn request(&self, idx: usize) -> (String, Value) {
        self.requests
            .lock()
            .expect("requests")
            .get(idx)
            .cloned()
            .expect("request recorded")
    }
}

pub fn respond_status(mut stream: TcpStream, status: u16, body: &Value) {
    let text = body.to_string();
    let reason = match status {
        200 => "OK",
        500 => "Internal Server Error",
        502 => "Bad Gateway",
        503 => "Service Unavailable",
        504 => "Gateway Timeout",
        _ => "Status",
    };
    let out = format!(
        "HTTP/1.1 {status} {reason}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
        text.len(),
        text
    );
    let _ = stream.write_all(out.as_bytes());
    let _ = stream.flush();
}

pub fn respond(stream: TcpStream, body: &Value) {
    respond_status(stream, 200, body);
}

/// 读一个 HTTP 请求（兼容 curl 的 chunked 与 Content-Length 两种 body 编码）。
pub fn read_request(stream: TcpStream) -> Result<(String, Value), String> {
    let mut reader = BufReader::new(stream.try_clone().map_err(|e| e.to_string())?);
    let mut request_line = String::new();
    reader
        .read_line(&mut request_line)
        .map_err(|e| e.to_string())?;
    let path = request_line
        .split_whitespace()
        .nth(1)
        .ok_or_else(|| format!("bad request line: {request_line}"))?
        .to_string();
    let mut length = 0usize;
    let mut chunked = false;
    loop {
        let mut line = String::new();
        reader.read_line(&mut line).map_err(|e| e.to_string())?;
        let trimmed = line.trim_end_matches(['\r', '\n']);
        if trimmed.is_empty() {
            break;
        }
        if let Some((name, value)) = trimmed.split_once(':') {
            match name.to_ascii_lowercase().as_str() {
                "content-length" => length = value.trim().parse().unwrap_or(0),
                "transfer-encoding" if value.to_ascii_lowercase().contains("chunked") => {
                    chunked = true
                }
                _ => {}
            }
        }
    }
    let mut body = Vec::new();
    if chunked {
        loop {
            let mut size_line = String::new();
            reader
                .read_line(&mut size_line)
                .map_err(|e| e.to_string())?;
            let size = usize::from_str_radix(size_line.trim().trim_end_matches(';'), 16)
                .map_err(|e| format!("bad chunk size {size_line:?}: {e}"))?;
            if size == 0 {
                let mut tail = String::new();
                let _ = reader.read_line(&mut tail);
                break;
            }
            let mut chunk = vec![0u8; size];
            reader.read_exact(&mut chunk).map_err(|e| e.to_string())?;
            body.extend_from_slice(&chunk);
            let mut crlf = [0u8; 2];
            let _ = reader.read_exact(&mut crlf);
        }
    } else if length > 0 {
        body.resize(length, 0);
        reader.read_exact(&mut body).map_err(|e| e.to_string())?;
    }
    let parsed = serde_json::from_slice(&body)
        .map_err(|e| format!("body is not json ({e}): {}", String::from_utf8_lossy(&body)))?;
    Ok((path, parsed))
}

pub fn temp_path(name: &str) -> PathBuf {
    // M3.6：并行测试同进程内只靠纳秒可能撞名，补原子序号保证唯一。
    use std::sync::atomic::{AtomicU64, Ordering};
    static SEQ: AtomicU64 = AtomicU64::new(0);
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = SEQ.fetch_add(1, Ordering::SeqCst);
    std::env::temp_dir().join(format!(
        "autobot-v2-{name}-{}-{nanos}-{seq}",
        std::process::id()
    ))
}

pub fn workspace(name: &str) -> PathBuf {
    let dir = temp_path(name);
    std::fs::create_dir_all(&dir).expect("create workspace");
    dir
}

pub fn config(base_url: &str, db_path: &Path, workspace_root: &Path) -> V2BotConfig {
    let root = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": workspace_root.to_string_lossy(),
            "tzOffsetMinutes": 480,
            "historyLimit": 40,
            "toolRounds": 2,
            "llm": {
                "baseUrl": base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            }
        }
    });
    V2BotConfig::from_value(&root, false)
        .expect("config parses")
        .expect("v2bot section present")
}

pub fn bot(next_wake_at: Option<i64>, cron: &str) -> BotRow {
    BotRow {
        bot_id: "bot-test".into(),
        name: "test bot".into(),
        enabled: true,
        wake_text: "检查待办".into(),
        wake_cron: cron.into(),
        next_wake_at,
        model: String::new(),
        config_version: 0,
        updated_at: 0,
        source: "local".into(),
        sleep_until: None,
        sleep_text: String::new(),
        next_retry_at: None,
        retry_count: 0,
        last_wake_at: None,
        owner_node_id: String::new(),
        lease_expires_at: None,
        lease_sec: 0,
    }
}

pub fn cleanup(db_path: &Path) {
    for suffix in ["", "-wal", "-shm"] {
        let _ = std::fs::remove_file(format!("{}{suffix}", db_path.display()));
    }
    let _ = std::fs::remove_file(db_path.with_extension("lock"));
}
