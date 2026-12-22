//! M5.5 / S7：PG → 本地 SQLite 迁移导入测试（M1–M6）。
//!
//! 全部离线；输入是 `scripts/v2-export-from-pg.sh` 的 JSONL 格式。
//! 运行：`cargo test --features headless,v2-bot --test v2bot_migrate`。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::{Path, PathBuf};
use std::process::Output;

use serde_json::{json, Value};

use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::migrate::{self, MAX_MESSAGE_CONTENT_BYTES, TRUNCATION_MARKER};

mod common;
use common::{cleanup, temp_path, workspace};

fn write_jsonl(path: &Path, records: &[Value]) {
    let mut out = String::new();
    for record in records {
        out.push_str(&record.to_string());
        out.push('\n');
    }
    std::fs::write(path, out).expect("write jsonl");
}

fn bot(id: &str) -> Value {
    json!({
        "kind": "bot",
        "botId": id,
        "name": format!("name-{id}"),
        "enabled": true,
        "source": "local",
        "configVersion": 3,
        "wakeText": "wake",
        "wakeCron": "*/5 * * * *",
        "nextWakeAt": 1_700_000_000,
        "model": "mock-model",
        "updatedAt": 1_700_000_100
    })
}

fn session(session_id: &str, bot_id: &str) -> Value {
    json!({
        "kind": "session",
        "sessionId": session_id,
        "botId": bot_id,
        "title": format!("title-{session_id}"),
        "titleSource": "model",
        "sessionKind": "bot",
        "createdAt": 1_700_000_000,
        "updatedAt": 1_700_000_200,
        "lastTurnAt": 1_700_000_200
    })
}

fn event(
    event_id: &str,
    session_id: &str,
    bot_id: &str,
    event_type: &str,
    seq: i64,
    message: Option<(&str, &str)>,
) -> Value {
    let data = match message {
        Some((role, content)) => json!({
            "message": {"role": role, "content": content}
        }),
        None => json!({}),
    };
    json!({
        "kind": "event",
        "eventId": event_id,
        "sessionId": session_id,
        "botId": bot_id,
        "eventType": event_type,
        "botSeq": seq,
        "createdAt": 1_700_000_000 + seq,
        "payload": {
            "type": event_type,
            "data": data,
            "sessionId": session_id
        }
    })
}

fn sample_records() -> Vec<Value> {
    vec![
        bot("b1"),
        bot("b2"),
        session("s1", "b1"),
        session("s2", "b1"),
        session("s3", "b2"),
        event(
            "e1",
            "s1",
            "b1",
            "item.completed",
            1,
            Some(("user", "hello")),
        ),
        event(
            "e2",
            "s1",
            "b1",
            "item.completed",
            2,
            Some(("assistant", "hi there")),
        ),
        event("e3", "s1", "b1", "item.started", 3, None),
        event("e4", "s2", "b1", "turn.terminal", 4, None),
    ]
}

fn jsonl_path(name: &str) -> PathBuf {
    temp_path(&format!("migrate-{name}.jsonl"))
}

fn config_json(base_url: &str, db_path: &Path, ws: &Path) -> Value {
    json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "llm": {
                "baseUrl": base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            }
        }
    })
}

fn run_cli(args: &[&str]) -> Output {
    std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .args(args)
        .output()
        .expect("run autoai-runtime")
}

fn stdout_of(out: &Output) -> String {
    String::from_utf8_lossy(&out.stdout).to_string()
}

fn stderr_of(out: &Output) -> String {
    String::from_utf8_lossy(&out.stderr).to_string()
}

/// M1：空库导入 bots/sessions/events，计数与内容正确。
#[test]
fn m1_import_into_empty_db() {
    let db_path = temp_path("migrate-m1.sqlite");
    let file = jsonl_path("m1");
    write_jsonl(&file, &sample_records());
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");

    let report =
        migrate::import_jsonl(&db, file.to_string_lossy().as_ref(), None, false).expect("import");
    assert_eq!(report.bots, 2);
    assert_eq!(report.sessions, 3);
    assert_eq!(report.events, 4);
    assert_eq!(report.skipped_events, 0);
    assert_eq!(report.messages, 2);
    assert_eq!(report.truncated_messages, 0);
    assert_eq!(report.integrity.as_deref(), Some("ok"));

    let counts = db.counts().expect("counts");
    assert_eq!(counts.sessions, 3);
    assert_eq!(counts.messages, 2);
    assert_eq!(db.list_bots().expect("bots").len(), 2);
    let bot1 = db.get_bot("b1").expect("bot").expect("b1");
    assert_eq!(bot1.name, "name-b1");
    assert_eq!(bot1.wake_cron, "*/5 * * * *");
    assert_eq!(bot1.source, "local");
    let messages = db.messages_tail("s1", 10).expect("messages");
    assert_eq!(messages.len(), 2);
    assert_eq!(messages[0].role, "user");
    assert_eq!(messages[0].content, "hello");
    assert_eq!(messages[1].role, "assistant");
    assert_eq!(messages[1].content, "hi there");
    // 非 item.completed 事件只进 synced_events，不重建消息。
    assert_eq!(db.synced_event_count("b1").expect("synced"), 4);
    assert_eq!(db.synced_event_count("b2").expect("synced"), 0);

    cleanup(&db_path);
    let _ = std::fs::remove_file(&file);
}

/// M2：重复导入幂等（不新增计数、不重复消息）。
#[test]
fn m2_repeated_import_is_idempotent() {
    let db_path = temp_path("migrate-m2.sqlite");
    let file = jsonl_path("m2");
    write_jsonl(&file, &sample_records());
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    migrate::import_jsonl(&db, file.to_string_lossy().as_ref(), None, false).expect("first");
    let before = db.counts().expect("counts");

    let second =
        migrate::import_jsonl(&db, file.to_string_lossy().as_ref(), None, false).expect("second");
    assert_eq!(second.events, 0);
    assert_eq!(second.skipped_events, 4);
    assert_eq!(second.messages, 0);
    let after = db.counts().expect("counts");
    assert_eq!(before, after);
    assert_eq!(after.messages, 2);
    assert_eq!(after.sessions, 3);

    cleanup(&db_path);
    let _ = std::fs::remove_file(&file);
}

/// M3：超长消息按 UTF-8 字符边界截断并计入报告。
#[test]
fn m3_truncates_oversized_message() {
    let db_path = temp_path("migrate-m3.sqlite");
    let file = jsonl_path("m3");
    let long = "中".repeat(MAX_MESSAGE_CONTENT_BYTES / 3 + 10);
    write_jsonl(
        &file,
        &[
            bot("b1"),
            session("s1", "b1"),
            event(
                "e1",
                "s1",
                "b1",
                "item.completed",
                1,
                Some(("assistant", long.as_str())),
            ),
        ],
    );
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let report =
        migrate::import_jsonl(&db, file.to_string_lossy().as_ref(), None, false).expect("import");
    assert_eq!(report.truncated_messages, 1);
    let messages = db.messages_tail("s1", 10).expect("messages");
    assert_eq!(messages.len(), 1);
    assert!(messages[0].content.ends_with(TRUNCATION_MARKER));
    assert!(messages[0].content.len() <= MAX_MESSAGE_CONTENT_BYTES + TRUNCATION_MARKER.len());

    cleanup(&db_path);
    let _ = std::fs::remove_file(&file);
}

/// M4：非法 JSONL 报错且整体回滚（不写库）。
#[test]
fn m4_invalid_jsonl_rolls_back() {
    let db_path = temp_path("migrate-m4.sqlite");
    let file = jsonl_path("m4");
    let mut text = String::new();
    text.push_str(&bot("b1").to_string());
    text.push('\n');
    text.push_str(&session("s1", "b1").to_string());
    text.push('\n');
    text.push_str("{not-json}\n");
    std::fs::write(&file, text).expect("write bad jsonl");
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");

    let err = migrate::import_jsonl(&db, file.to_string_lossy().as_ref(), None, false)
        .expect_err("must fail");
    let text = err.to_string();
    assert!(text.contains("第 3 行"), "{text}");
    let counts = db.counts().expect("counts");
    assert_eq!(counts.sessions, 0);
    assert_eq!(counts.messages, 0);
    assert!(db.list_bots().expect("bots").is_empty());

    cleanup(&db_path);
    let _ = std::fs::remove_file(&file);
}

/// M5：`--dry-run` 只统计，不写库；CLI 在库不存在时也不创建文件。
#[test]
fn m5_dry_run_has_no_side_effects() {
    let db_path = temp_path("migrate-m5.sqlite");
    let file = jsonl_path("m5");
    write_jsonl(&file, &sample_records());
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    migrate::import_jsonl(&db, file.to_string_lossy().as_ref(), None, false).expect("import");
    let before = db.counts().expect("counts");

    let report =
        migrate::import_jsonl(&db, file.to_string_lossy().as_ref(), None, true).expect("dry run");
    assert!(report.dry_run);
    assert_eq!(report.bots, 2);
    assert_eq!(report.sessions, 3);
    assert_eq!(report.events, 4);
    assert_eq!(report.messages, 2);
    let after = db.counts().expect("counts");
    assert_eq!(before, after);

    let missing_db = temp_path("migrate-m5-missing.sqlite");
    let cfg_path = temp_path("migrate-m5.json");
    let ws = workspace("migrate-m5-ws");
    std::fs::write(
        &cfg_path,
        config_json("http://127.0.0.1:9", &missing_db, &ws).to_string(),
    )
    .expect("write config");
    let out = run_cli(&[
        "--v2-import",
        "--from",
        file.to_string_lossy().as_ref(),
        "--dry-run",
        "--config",
        cfg_path.to_string_lossy().as_ref(),
    ]);
    assert!(
        out.status.success(),
        "stdout={} stderr={}",
        stdout_of(&out),
        stderr_of(&out)
    );
    assert!(stdout_of(&out).contains("dryRun=true"));
    assert!(!missing_db.exists(), "dry-run must not create db file");

    cleanup(&db_path);
    let _ = std::fs::remove_file(&file);
    let _ = std::fs::remove_file(&cfg_path);
}

/// M6：导入后 `--v2-status` 计数与源端一致；`--bot` 过滤只导入目标 bot。
#[test]
fn m6_status_counts_match_source_and_bot_filter() {
    let db_path = temp_path("migrate-m6.sqlite");
    let file = jsonl_path("m6");
    write_jsonl(&file, &sample_records());
    let cfg_path = temp_path("migrate-m6.json");
    let ws = workspace("migrate-m6-ws");
    std::fs::write(
        &cfg_path,
        config_json("http://127.0.0.1:9", &db_path, &ws).to_string(),
    )
    .expect("write config");

    let out = run_cli(&[
        "--v2-import",
        "--from",
        file.to_string_lossy().as_ref(),
        "--config",
        cfg_path.to_string_lossy().as_ref(),
    ]);
    assert!(
        out.status.success(),
        "stdout={} stderr={}",
        stdout_of(&out),
        stderr_of(&out)
    );
    assert!(stdout_of(&out).contains("bots=2"));
    assert!(stdout_of(&out).contains("sessions=3"));
    assert!(stdout_of(&out).contains("messages=2"));

    let out = run_cli(&[
        "--v2-status",
        "--json",
        "--config",
        cfg_path.to_string_lossy().as_ref(),
    ]);
    assert!(out.status.success(), "stderr={}", stderr_of(&out));
    let report: Value = serde_json::from_str(stdout_of(&out).trim()).expect("status json");
    assert_eq!(report["counts"]["bots"], 2);
    assert_eq!(report["counts"]["sessions"], 3);
    assert_eq!(report["counts"]["messages"], 2);

    // --bot 过滤：只导入 b2 及其会话/事件。
    let filtered_db = temp_path("migrate-m6-filtered.sqlite");
    let filtered_cfg = temp_path("migrate-m6-filtered.json");
    std::fs::write(
        &filtered_cfg,
        config_json("http://127.0.0.1:9", &filtered_db, &ws).to_string(),
    )
    .expect("write filtered config");
    let out = run_cli(&[
        "--v2-import",
        "--from",
        file.to_string_lossy().as_ref(),
        "--bot",
        "b2",
        "--config",
        filtered_cfg.to_string_lossy().as_ref(),
    ]);
    assert!(out.status.success(), "stderr={}", stderr_of(&out));
    let db = Db::open(filtered_db.to_string_lossy().as_ref()).expect("open filtered");
    let bots = db.list_bots().expect("bots");
    assert_eq!(bots.len(), 1);
    assert_eq!(bots[0].bot_id, "b2");
    assert_eq!(db.counts().expect("counts").sessions, 1);

    cleanup(&db_path);
    cleanup(&filtered_db);
    let _ = std::fs::remove_file(&file);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_file(&filtered_cfg);
}
