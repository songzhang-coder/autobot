//! R29：`--v2-daemon` 人读/JSON 日志的 `rounds`/`tools`/`dur_ms` 计数口径回归测试。
//!
//! 红测：修复前 `phase=done` 行打印 `dur_ms=0 rounds=0 tools=0`（dur_ms 传秒差、rounds 只数工具轮）。
//! 绿测：`rounds` 为 LLM 请求轮次（直接回复=1），`dur_ms`/`durMs` 为真实毫秒（mock 延迟 80ms → ≥ 40ms）。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::io::{BufRead, BufReader};
use std::process::{Command, Stdio};
use std::sync::mpsc;
use std::time::Duration;

use serde_json::{json, Value};

mod common;
use common::{cleanup, temp_path, workspace, MockLlm};

fn bin() -> &'static str {
    env!("CARGO_BIN_EXE_autoai-runtime")
}

fn write_cfg(
    base_url: &str,
    db_path: &std::path::Path,
    ws: &std::path::Path,
    cfg_path: &std::path::Path,
) {
    let cfg = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "daemon": {"pollSec": 1},
            "llm": {
                "baseUrl": base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            },
            "bots": [{
                "botId": "bot-test",
                "name": "logger bot",
                "enabled": true,
                "model": "mock-model",
                "wakeText": "R29 log 口径测试",
                "wakeOnce": true,
                "wakeCron": []
            }]
        }
    });
    std::fs::write(cfg_path, cfg.to_string()).expect("write config");
}

/// 启动 daemon（mock LLM 延迟 80ms 的直接回复），从 stderr 收集直到出现 `phase=done` 行。
fn spawn_and_read_done(mock_delay_ms: u64, json_log: bool) -> (Vec<String>, Vec<String>) {
    let mock = MockLlm::start_script(vec![common::MockReply::ok(
        json!({"choices": [{"message": {"role": "assistant", "content": "R29 mock 完成。"}}]}),
    )
    .with_delay(mock_delay_ms)]);
    // 两个测试并行：db 文件名需不同，否则 with_extension("lock") 得到同一锁名。
    let tag = if json_log { "json" } else { "text" };
    let db_path = temp_path(&format!("r29log-{tag}.sqlite"));
    let ws = workspace(&format!("r29log-{tag}-ws"));
    let cfg_path = temp_path(&format!("r29log-{tag}.json"));
    write_cfg(&mock.base_url, &db_path, &ws, &cfg_path);
    let lock_path = db_path.with_extension("lock");
    let _ = std::fs::remove_file(&lock_path);

    let mut args = vec![
        "--v2-daemon".to_string(),
        "--config".to_string(),
        cfg_path.to_string_lossy().to_string(),
    ];
    if json_log {
        args.push("--v2-log-json".to_string());
    }
    let mut child = Command::new(bin())
        .args(&args)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .expect("spawn daemon");
    let stderr = child.stderr.take().expect("stderr pipe");
    let (tx, rx) = mpsc::channel::<String>();
    std::thread::spawn(move || {
        for line in BufReader::new(stderr).lines().map_while(Result::ok) {
            let _ = tx.send(line);
        }
    });
    let mut lines = Vec::new();
    let mut done = None;
    let deadline = std::time::Instant::now() + Duration::from_secs(20);
    while std::time::Instant::now() < deadline {
        match rx.recv_timeout(Duration::from_millis(500)) {
            Ok(line) => {
                let is_done = if json_log {
                    serde_json::from_str::<Value>(&line)
                        .ok()
                        .and_then(|v| v.get("phase").and_then(Value::as_str).map(|s| s == "done"))
                        .unwrap_or(false)
                } else {
                    line.contains("phase=done")
                };
                lines.push(line.clone());
                if is_done {
                    done = Some(line);
                    break;
                }
            }
            Err(mpsc::RecvTimeoutError::Timeout) => {
                if let Ok(Some(status)) = child.try_wait() {
                    panic!("daemon exited early: {status:?}; lines={lines:?}");
                }
            }
            Err(mpsc::RecvTimeoutError::Disconnected) => break,
        }
    }
    let _ = child.kill();
    let _ = child.wait();
    cleanup(&db_path);
    let _ = std::fs::remove_file(&lock_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
    let done = done.unwrap_or_else(|| panic!("no phase=done line within timeout; lines={lines:?}"));
    (lines, vec![done])
}

fn field_u64(line: &str, key: &str) -> u64 {
    let pat = format!("{key}=");
    let start = line
        .find(&pat)
        .unwrap_or_else(|| panic!("missing {pat}: {line}"))
        + pat.len();
    line[start..]
        .chars()
        .take_while(|c| c.is_ascii_digit())
        .collect::<String>()
        .parse::<u64>()
        .unwrap_or_else(|_| panic!("bad {key} value: {line}"))
}

/// 人读日志：真实完成 1 次 LLM 直接回复（无工具）→ `rounds=1 tools=0`，`dur_ms` 为毫秒（≥40ms）。
#[test]
fn daemon_text_log_done_reports_real_ms_and_rounds() {
    let (_all, done) = spawn_and_read_done(80, false);
    let line = &done[0];
    assert!(line.contains("phase=done"), "{line}");
    assert_eq!(
        field_u64(line, "rounds"),
        1,
        "rounds must count LLM turns: {line}"
    );
    assert_eq!(field_u64(line, "tools"), 0, "{line}");
    let dur_ms = field_u64(line, "dur_ms");
    assert!(
        dur_ms >= 40,
        "dur_ms must be milliseconds (mock delay 80ms), got {dur_ms}: {line}"
    );
}

/// JSON 日志：`durMs` 为毫秒（≥40ms），`message` 为 `rounds=1 tools=0`。
#[test]
fn daemon_json_log_done_reports_real_ms_and_rounds() {
    let (_all, done) = spawn_and_read_done(80, true);
    let v: Value = serde_json::from_str(&done[0]).expect("json log line");
    assert_eq!(v["phase"], "done", "{v}");
    assert!(
        v["durMs"].as_u64().unwrap_or(0) >= 40,
        "durMs must be milliseconds: {v}"
    );
    assert_eq!(v["message"], "rounds=1 tools=0", "{v}");
}
