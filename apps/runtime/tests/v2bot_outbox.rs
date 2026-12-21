//! v2bot 离线 outbox 状态机集成测试（O1–O8）：全部离线，不访问网络。
//!
//! 覆盖：drain 顺序/幂等、mark_sent、重试退避、maxAttempts 耗尽、prune 只删 sent、
//! export_jsonl 无密钥、重启保留、CLI status/dump 与非法动作词。
//!
//! 需要 `--features headless,v2-bot`；headless-only 构建不编译本文件。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use serde_json::{json, Value};

use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::outbox::{self, OutboxConfig, RetryOutcome};

mod common;
use common::{cleanup, temp_path};

fn seed_event(db: &Db, event_id: &str, now: i64) -> i64 {
    let payload = json!({"wakeId": event_id, "text": format!("事件 {event_id}")});
    let inserted = db
        .insert_outbox(event_id, "turn.message", "bot-test", "s1", &payload, now)
        .expect("insert outbox");
    assert!(inserted, "event {event_id} should be inserted");
    db.outbox_rows()
        .expect("rows")
        .into_iter()
        .find(|r| r.event_id == event_id)
        .expect("row")
        .id
}

fn cfg_with(batch_size: usize, max_attempts: i64, backoff_sec: u64) -> OutboxConfig {
    OutboxConfig {
        batch_size,
        max_attempts,
        backoff_sec,
        ..OutboxConfig::default()
    }
}

/// O1：drain 按 id 升序、受 batchSize 限制；重复 event_id 不增行。
#[test]
fn o1_drain_is_ordered_bounded_and_idempotent() {
    let now = 1_797_814_800;
    let db = Db::open_in_memory().expect("open db");
    seed_event(&db, "e1", now);
    seed_event(&db, "e2", now);
    seed_event(&db, "e3", now);
    let payload = json!({"wakeId": "e1"});
    assert!(
        !db.insert_outbox("e1", "turn.message", "bot-test", "s1", &payload, now + 1)
            .expect("duplicate insert"),
        "duplicate event_id must not insert a new row"
    );
    assert_eq!(db.outbox_rows().expect("rows").len(), 3);

    let cfg = cfg_with(2, 5, 60);
    let first = outbox::drain(&db, &cfg, now).expect("drain 1");
    assert_eq!(first.len(), 2);
    assert_eq!(first[0].event_id, "e1");
    assert_eq!(first[1].event_id, "e2");
    assert!(first[0].id < first[1].id, "id must ascend");

    let second = outbox::drain(&db, &cfg, now).expect("drain 2");
    assert_eq!(second.len(), 1);
    assert_eq!(second[0].event_id, "e3");

    assert!(outbox::drain(&db, &cfg, now).expect("drain 3").is_empty());
}

/// O2：mark_sent 写 sent/sent_at，drain 不再返回；重复 ack 幂等。
#[test]
fn o2_mark_sent_removes_from_drain() {
    let now = 1_797_814_800;
    let db = Db::open_in_memory().expect("open db");
    let id1 = seed_event(&db, "e1", now);
    let id2 = seed_event(&db, "e2", now);
    let cfg = cfg_with(10, 5, 60);
    assert_eq!(outbox::drain(&db, &cfg, now).expect("drain").len(), 2);

    assert_eq!(
        outbox::mark_sent(&db, &[id1, id2], now + 5).expect("ack"),
        2
    );
    let rows = db.outbox_rows().expect("rows");
    for row in &rows {
        assert_eq!(row.status, "sent");
    }
    let events = outbox::export_jsonl(&db, None, 10).expect("export");
    let lines: Vec<&str> = events.lines().collect();
    assert_eq!(lines.len(), 2);
    let first: Value = serde_json::from_str(lines[0]).expect("jsonl");
    assert_eq!(first["status"], "sent");
    assert!(first["sentAt"].is_number(), "{first}");

    assert!(outbox::drain(&db, &cfg, now + 5)
        .expect("drain after")
        .is_empty());
    assert_eq!(
        outbox::mark_sent(&db, &[id1], now + 6).expect("ack twice"),
        0,
        "ack is idempotent"
    );
}

/// O3：mark_retry 递增 attempts、写退避 next_attempt_at；到点后重新可 drain。
#[test]
fn o3_mark_retry_schedules_backoff_then_drains_again() {
    let now = 1_797_814_800;
    let db = Db::open_in_memory().expect("open db");
    let id = seed_event(&db, "e1", now);
    let cfg = cfg_with(10, 5, 30);

    let outcome = outbox::mark_retry(&db, &cfg, id, "http 500", now).expect("retry");
    match outcome {
        RetryOutcome::Scheduled {
            attempts,
            next_attempt_at,
        } => {
            assert_eq!(attempts, 1);
            assert_eq!(next_attempt_at, now + 30);
        }
        other => panic!("expected scheduled retry, got {other:?}"),
    }
    assert!(
        outbox::drain(&db, &cfg, now + 29)
            .expect("drain before")
            .is_empty(),
        "retry must wait for backoff"
    );
    let due = outbox::drain(&db, &cfg, now + 30).expect("drain at backoff");
    assert_eq!(due.len(), 1);
    assert_eq!(due[0].attempts, 1);
    assert_eq!(due[0].last_error.as_deref(), Some("http 500"));

    // 第二次失败：attempts=2，退避翻倍（30 * 2^(2-1) = 60）。
    match outbox::mark_retry(&db, &cfg, id, "http 500 again", now + 30).expect("retry 2") {
        RetryOutcome::Scheduled {
            attempts,
            next_attempt_at,
        } => {
            assert_eq!(attempts, 2);
            assert_eq!(next_attempt_at, now + 30 + 60);
        }
        other => panic!("expected scheduled retry, got {other:?}"),
    }
}

/// O4：attempts 达到 maxAttempts → failed、last_error 截断、不再参与 drain。
#[test]
fn o4_retry_exhaustion_marks_failed_with_truncated_error() {
    let now = 1_797_814_800;
    let db = Db::open_in_memory().expect("open db");
    let id = seed_event(&db, "e1", now);
    let cfg = cfg_with(10, 2, 10);

    let first = outbox::mark_retry(&db, &cfg, id, "boom", now).expect("retry 1");
    assert!(matches!(first, RetryOutcome::Scheduled { attempts: 1, .. }));

    let long_error = "e".repeat(600);
    let second = outbox::mark_retry(&db, &cfg, id, &long_error, now + 10).expect("retry 2");
    match second {
        RetryOutcome::Failed { attempts } => assert_eq!(attempts, 2),
        other => panic!("expected failed, got {other:?}"),
    }
    let row = db
        .outbox_rows()
        .expect("rows")
        .into_iter()
        .find(|r| r.id == id)
        .expect("row");
    assert_eq!(row.status, "failed");
    let err = row.last_error.expect("last_error");
    assert!(
        err.len() <= 500,
        "last_error must be truncated: {}",
        err.len()
    );
    assert_eq!(row.next_attempt_at, None);
    assert!(
        outbox::drain(&db, &cfg, now + 3600)
            .expect("drain")
            .is_empty(),
        "failed events never drain"
    );

    let summary = outbox::summary(&db).expect("summary");
    assert_eq!(summary.failed, 1);
    assert_eq!(summary.pending, 0);
}

/// O5：prune 只删过期/超量的 sent；pending 与 failed 永不自动删除。
#[test]
fn o5_prune_only_removes_sent_rows() {
    let now = 1_797_814_800;
    let db = Db::open_in_memory().expect("open db");
    let old1 = seed_event(&db, "old1", now - 3 * 86_400);
    let old2 = seed_event(&db, "old2", now - 2 * 86_400);
    let recent = seed_event(&db, "recent", now - 600);
    let _pending = seed_event(&db, "pending", now);
    let failed = seed_event(&db, "failed", now);

    outbox::mark_sent(&db, &[old1, old2], now - 3 * 86_400).expect("ack old");
    outbox::mark_sent(&db, &[recent], now - 600).expect("ack recent");
    outbox::mark_failed(&db, failed, "permanent", now).expect("mark failed");

    let cfg = OutboxConfig {
        retention_days: 1,
        max_rows: 1,
        ..OutboxConfig::default()
    };
    let removed = outbox::prune(&db, &cfg, now).expect("prune");
    assert_eq!(removed, 2, "only the two expired sent rows are pruned");

    let rows = db.outbox_rows().expect("rows");
    let remaining: Vec<(String, String)> =
        rows.into_iter().map(|r| (r.event_id, r.status)).collect();
    assert!(
        remaining.contains(&("recent".to_string(), "sent".to_string())),
        "{remaining:?}"
    );
    assert!(
        remaining.contains(&("pending".to_string(), "pending".to_string())),
        "{remaining:?}"
    );
    assert!(
        remaining.contains(&("failed".to_string(), "failed".to_string())),
        "{remaining:?}"
    );
    assert!(!remaining.iter().any(|(id, _)| id == "old1" || id == "old2"));
}

/// O6：export_jsonl 输出 3 行、字段完整，不含任何密钥样式串。
#[test]
fn o6_export_jsonl_is_complete_and_secret_free() {
    let now = 1_797_814_800;
    let db = Db::open_in_memory().expect("open db");
    seed_event(&db, "e1", now);
    seed_event(&db, "e2", now + 1);
    seed_event(&db, "e3", now + 2);
    let text = outbox::export_jsonl(&db, None, 100).expect("export");
    let lines: Vec<&str> = text.trim_end().lines().collect();
    assert_eq!(lines.len(), 3);
    for line in &lines {
        let value: Value = serde_json::from_str(line).expect("json line");
        for key in [
            "id",
            "eventId",
            "type",
            "botId",
            "sessionId",
            "payload",
            "status",
            "attempts",
            "createdAt",
        ] {
            assert!(value.get(key).is_some(), "missing {key} in {line}");
        }
        assert_eq!(value["type"], "turn.message");
    }
    for needle in ["sk-", "Bearer", "enc:v1:"] {
        assert!(!text.contains(needle), "export leaked {needle}");
    }
    // status 过滤与 limit。
    let limited = outbox::export_jsonl(&db, Some("pending"), 2).expect("export limited");
    assert_eq!(limited.trim_end().lines().count(), 2);
}

/// O7：关闭/重开库后 pending/attempts/next_attempt_at 保留，drain 顺序不变。
#[test]
fn o7_restart_preserves_queue_and_attempt_state() {
    let now = 1_797_814_800;
    let db_path = temp_path("o7.sqlite");
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        let id1 = seed_event(&db, "e1", now);
        seed_event(&db, "e2", now + 1);
        seed_event(&db, "e3", now + 2);
        let cfg = cfg_with(10, 5, 60);
        outbox::mark_retry(&db, &cfg, id1, "restart-test", now).expect("retry");
    }
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("reopen db");
        let cfg = cfg_with(10, 5, 60);
        let due = outbox::drain(&db, &cfg, now + 1).expect("drain after restart");
        assert_eq!(
            due.iter().map(|e| e.event_id.as_str()).collect::<Vec<_>>(),
            vec!["e2", "e3"]
        );
        let later = outbox::drain(&db, &cfg, now + 60).expect("drain at backoff");
        assert_eq!(later.len(), 1);
        assert_eq!(later[0].event_id, "e1");
        assert_eq!(later[0].attempts, 1);
        assert_eq!(later[0].last_error.as_deref(), Some("restart-test"));
        assert!(later[0].next_attempt_at.is_some());
    }
    cleanup(&db_path);
}

/// O8：CLI `--v2-outbox status` 输出计数、`dump --limit` 行数正确、非法动作词给中文错误。
#[test]
fn o8_cli_status_and_dump() {
    let now = 1_797_814_800;
    let db_path = temp_path("o8.sqlite");
    let cfg_path = temp_path("o8.json");
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        seed_event(&db, "e1", now);
        seed_event(&db, "e2", now);
        seed_event(&db, "e3", now);
        let sent = seed_event(&db, "e4", now);
        outbox::mark_sent(&db, &[sent], now).expect("ack");
        let cfg = json!({
            "v2bot": {
                "enabled": false,
                "dbPath": db_path.to_string_lossy(),
                "outbox": {"batchSize": 2, "maxAttempts": 3, "backoffSec": 45}
            }
        });
        std::fs::write(&cfg_path, cfg.to_string()).expect("write config");
    }

    let bin = env!("CARGO_BIN_EXE_autoai-runtime");
    let status = std::process::Command::new(bin)
        .args(["--v2-outbox", "status", "--config"])
        .arg(&cfg_path)
        .output()
        .expect("run status");
    let stdout = String::from_utf8_lossy(&status.stdout).to_string();
    assert!(
        status.status.success(),
        "stderr={}",
        String::from_utf8_lossy(&status.stderr)
    );
    assert!(stdout.contains("pending=3"), "{stdout}");
    assert!(stdout.contains("sent=1"), "{stdout}");
    assert!(stdout.contains("failed=0"), "{stdout}");

    let dump = std::process::Command::new(bin)
        .args([
            "--v2-outbox",
            "dump",
            "--limit",
            "2",
            "--status",
            "pending",
            "--config",
        ])
        .arg(&cfg_path)
        .output()
        .expect("run dump");
    assert!(
        dump.status.success(),
        "stderr={}",
        String::from_utf8_lossy(&dump.stderr)
    );
    let dump_out = String::from_utf8_lossy(&dump.stdout).to_string();
    assert_eq!(dump_out.trim_end().lines().count(), 2, "{dump_out}");
    for line in dump_out.trim_end().lines() {
        let value: Value = serde_json::from_str(line).expect("dump json line");
        assert_eq!(value["status"], "pending");
    }

    let bad = std::process::Command::new(bin)
        .args(["--v2-outbox", "bogus", "--config"])
        .arg(&cfg_path)
        .output()
        .expect("run bad action");
    assert_eq!(
        bad.status.code(),
        Some(2),
        "invalid action must be a usage error"
    );
    let stderr = String::from_utf8_lossy(&bad.stderr).to_string();
    assert!(stderr.contains("动作词非法"), "{stderr}");

    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
}
