//! v2bot 最小唤醒闭环集成测试（T1–T5）：全部离线，模型端点用本进程内 TCP mock。
//!
//! 只读断言：请求体、消息落库、outbox、幂等、重启恢复、工具回灌、CLI 自检。
//! 需要 `--features headless,v2-bot`；T6（headless-only 兼容）由 CI 的
//! `cargo check/test --features headless` 承担。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::io::{BufRead, BufReader, Read, Write};
use std::net::{TcpListener, TcpStream};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::{BotRow, Db};
use autoai_runtime::v2bot::{now_secs, scheduler};

/// 进程内 mock LLM：按顺序回放响应体；记录每个请求的 path 与 JSON body。
struct MockLlm {
    base_url: String,
    requests: Arc<Mutex<Vec<(String, Value)>>>,
}

impl MockLlm {
    fn start(responses: Vec<Value>) -> Self {
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind mock llm");
        let port = listener.local_addr().expect("mock addr").port();
        let requests = Arc::new(Mutex::new(Vec::new()));
        let sink = Arc::clone(&requests);
        std::thread::spawn(move || {
            for (idx, stream) in listener.incoming().enumerate() {
                let Ok(stream) = stream else { break };
                let body = match read_request(stream.try_clone().expect("clone stream")) {
                    Ok((path, body)) => {
                        sink.lock().expect("requests").push((path, body));
                        responses.get(idx).cloned().unwrap_or_else(
                            || json!({"choices": [{"message": {"content": "extra"}}]}),
                        )
                    }
                    Err(err) => {
                        eprintln!("mock llm: read request failed: {err}");
                        json!({"error": {"message": err}})
                    }
                };
                respond(stream, &body);
            }
        });
        Self {
            base_url: format!("http://127.0.0.1:{port}"),
            requests,
        }
    }

    fn request_count(&self) -> usize {
        self.requests.lock().expect("requests").len()
    }

    fn request(&self, idx: usize) -> (String, Value) {
        self.requests
            .lock()
            .expect("requests")
            .get(idx)
            .cloned()
            .expect("request recorded")
    }
}

fn respond(mut stream: TcpStream, body: &Value) {
    let text = body.to_string();
    let out = format!(
        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
        text.len(),
        text
    );
    let _ = stream.write_all(out.as_bytes());
    let _ = stream.flush();
}

/// 读一个 HTTP 请求（兼容 curl 的 chunked 与 Content-Length 两种 body 编码）。
fn read_request(stream: TcpStream) -> Result<(String, Value), String> {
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

fn temp_path(name: &str) -> PathBuf {
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    std::env::temp_dir().join(format!("autobot-v2-{name}-{}-{nanos}", std::process::id()))
}

fn workspace(name: &str) -> PathBuf {
    let dir = temp_path(name);
    std::fs::create_dir_all(&dir).expect("create workspace");
    dir
}

fn config(base_url: &str, db_path: &Path, workspace_root: &Path) -> V2BotConfig {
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

fn bot(next_wake_at: Option<i64>, cron: &str) -> BotRow {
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
    }
}

fn cleanup(db_path: &Path) {
    for suffix in ["", "-wal", "-shm"] {
        let _ = std::fs::remove_file(format!("{}{suffix}", db_path.display()));
    }
    let _ = std::fs::remove_file(db_path.with_extension("lock"));
}

/// T1：一次到期唤醒 → 1 次模型请求、2 条消息、≥3 条 outbox、调度清空。
#[test]
fn t1_one_wake_end_to_end() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "第一轮唤醒完成。"}}]
    })]);
    let db_path = temp_path("t1.sqlite");
    let ws = workspace("t1-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.due, 1);
    assert_eq!(report.ran, 1);
    assert_eq!(report.failed, 0);
    assert_eq!(mock.request_count(), 1);
    let (path, body) = mock.request(0);
    assert_eq!(path, "/v1/chat/completions");
    assert_eq!(body["model"], "mock-model");
    assert_eq!(body["stream"], false);
    let messages = body["messages"].as_array().expect("messages array");
    assert!(messages.len() >= 2, "system + user");
    assert_eq!(messages[0]["role"], "system");
    assert_eq!(messages[messages.len() - 1]["role"], "user");
    assert_eq!(body["tools"][0]["function"]["name"], "read_file");

    let counts = db.counts().expect("counts");
    assert_eq!(counts.messages, 2);
    let types = db.outbox_types().expect("outbox types");
    for want in ["bot.wake.started", "turn.message", "turn.terminal"] {
        assert!(
            types.iter().any(|t| t == want),
            "outbox missing {want}: {types:?}"
        );
    }
    let saved = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(saved.next_wake_at, None, "one-shot wake clears schedule");
    drop(db);
    cleanup(&db_path);
}

/// T2：崩溃残留的 running 唤醒在重启时标 failed 并写 outbox，随后调度仍可推进。
#[test]
fn t2_restart_recovery_marks_orphan_run() {
    let db_path = temp_path("t2.sqlite");
    let ws = workspace("t2-ws");
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        db.upsert_bot(&bot(Some(0), "")).expect("upsert bot");
        let session = db.create_session("bot-test", 10).expect("session");
        assert!(db
            .claim_wake("bot-test:0", "bot-test", &session, "cron", 0, 10)
            .expect("claim"));
    }
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("reopen db");
    let recovered = scheduler::recover_on_start(&db, 20).expect("recover");
    assert_eq!(recovered, 1);
    let types = db.outbox_types().expect("outbox types");
    assert!(types.iter().any(|t| t == "turn.terminal"), "{types:?}");
    let counts = db.counts().expect("counts");
    assert_eq!(counts.wake_runs, 1);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// T3：工具轮 —— 第一次返回 tool_calls，第二次返回最终文本，工具结果回灌进第二次请求。
#[test]
fn t3_tool_round_feeds_file_content_back() {
    let ws = workspace("t3-ws");
    std::fs::write(ws.join("note.txt"), "工作区里的待办：写报告\n").expect("write note");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_1", "type": "function", "function": {"name": "read_file", "arguments": "{\"path\":\"note.txt\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "已读过 note.txt，继续推进。"}}]}),
    ]);
    let db_path = temp_path("t3.sqlite");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.ran, 1);
    assert_eq!(mock.request_count(), 2);
    let (_, second) = mock.request(1);
    let second_text = second.to_string();
    assert!(
        second_text.contains("写报告"),
        "tool result not fed back: {second_text}"
    );
    let messages = second["messages"].as_array().expect("messages");
    assert!(
        messages
            .iter()
            .any(|m| m["role"] == "tool" && m["tool_call_id"] == "call_1"),
        "{messages:?}"
    );
    // 落库：user / assistant(tool_calls) / tool / assistant
    let session = db
        .latest_session("bot-test")
        .expect("session")
        .expect("has session");
    let tail = db.messages_tail(&session, 10).expect("tail");
    let roles: Vec<&str> = tail.iter().map(|m| m.role.as_str()).collect();
    assert_eq!(roles, vec!["user", "assistant", "tool", "assistant"]);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// T4：同一 scheduled_at 重复调度只跑一次（wake_runs 主键幂等）。
#[test]
fn t4_same_scheduled_at_runs_once() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "幂等轮"}}]
    })]);
    let db_path = temp_path("t4.sqlite");
    let ws = workspace("t4-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let first = scheduler::run_due_wakes_once(&db, &cfg, now).expect("first run");
    assert_eq!(first.ran, 1);
    // 模拟另一进程/重入把同一到期时间又写了回来。
    db.set_next_wake("bot-test", Some(now), now)
        .expect("reset schedule");
    let second = scheduler::run_due_wakes_once(&db, &cfg, now).expect("second run");
    assert_eq!(second.due, 1);
    assert_eq!(second.ran, 0);
    assert_eq!(second.skipped, 1);
    assert_eq!(
        mock.request_count(),
        1,
        "same wake_id must not call the model twice"
    );
    let counts = db.counts().expect("counts");
    assert_eq!(counts.wake_runs, 1);
    assert_eq!(counts.messages, 2);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// T5：`--v2-selftest --config <临时配置>` 走真实二进制，输出 JSON 且退出码 0。
#[test]
fn t5_cli_selftest_reports_ok() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "自检通过"}}]
    })]);
    let ws = workspace("t5-ws");
    let db_path = temp_path("t5.sqlite");
    let cfg_path = temp_path("t5.json");
    let cfg = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "llm": {
                "baseUrl": mock.base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            }
        }
    });
    std::fs::write(&cfg_path, cfg.to_string()).expect("write config");

    let out = std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .arg("--v2-selftest")
        .arg("--config")
        .arg(&cfg_path)
        .output()
        .expect("run selftest");
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let stderr = String::from_utf8_lossy(&out.stderr).to_string();
    assert!(
        out.status.success(),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    let report: Value = serde_json::from_str(stdout.trim()).expect("json report");
    assert_eq!(report["ok"], true, "{report}");
    assert!(report["messages"].as_i64().unwrap_or(0) >= 2, "{report}");
    assert_eq!(report["model"], "mock-model");
    assert_eq!(mock.request_count(), 1);
    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}
