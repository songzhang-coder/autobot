//! R10：`wake_runs` 的 trigger/event_id/rerun_of 与本地事件队列（暂停/恢复/重跑）。
//!
//! 需要 `--features headless,v2-bot`；全部离线，模型端点用本进程内 TCP mock。
//! 覆盖：
//! - R10-T1 schema v12 与 `wake_runs` 事件列（trigger/event_id/rerun_of/trigger_text）+ 幂等；
//! - R10-T2 `wake_queue` 的 `(bot_id,event_id)` 幂等、FIFO 抢占、状态流转；
//! - R10-T3 bot 暂停 → 事件只入队不执行；恢复后 drain 一次并落 `wake_runs(trigger='event')`；
//! - R10-T4 重跑入队 → drain 出一条 `trigger='rerun'` + `rerun_of` 指向原 run。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use serde_json::json;

use autoai_runtime::v2bot::db::{Db, SCHEMA_VERSION};
use autoai_runtime::v2bot::{events, now_secs};

mod common;
use common::{bot, cleanup, config, temp_path, workspace, MockLlm};

fn open(tag: &str) -> (Db, std::path::PathBuf, std::path::PathBuf) {
    let db_path = temp_path(&format!("r10-{tag}.sqlite"));
    let ws = workspace(&format!("r10-{tag}-ws"));
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(None, "")).expect("upsert bot");
    (db, db_path, ws)
}

/// R10-T1：schema v12，事件 run 落 trigger/event_id/trigger_text，重复抢占返回 false。
#[test]
fn r10_t1_wake_run_records_event_identity() {
    let (db, db_path, ws) = open("t1");
    assert_eq!(SCHEMA_VERSION, 12);
    let session = db.create_session("bot-test", 10).expect("session");
    let now = now_secs();
    assert!(db
        .claim_wake_attempt(
            "bot-test:event:evt-1",
            "bot-test",
            &session,
            "event",
            100,
            1,
            now,
            Some("evt-1"),
            None,
            Some("请处理事件 evt-1"),
        )
        .expect("claim event run"));
    let run = db
        .get_wake_run("bot-test:event:evt-1")
        .expect("get run")
        .expect("run row");
    assert_eq!(run.trigger, "event");
    assert_eq!(run.event_id.as_deref(), Some("evt-1"));
    assert_eq!(run.rerun_of, None);
    assert_eq!(run.trigger_text.as_deref(), Some("请处理事件 evt-1"));
    assert_eq!(run.attempt, 1);
    // 同 eventId 再次抢占（例如网关重投）不产生第二条 run。
    assert!(!db
        .claim_wake_attempt(
            "bot-test:event:evt-1",
            "bot-test",
            &session,
            "event",
            100,
            1,
            now + 1,
            Some("evt-1"),
            None,
            Some("重投"),
        )
        .expect("dup claim"));
    assert_eq!(db.list_wake_runs("bot-test").expect("list").len(), 1);
    db.finish_wake("bot-test:event:evt-1", "ok", now + 2)
        .expect("finish");
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// R10-T2：队列 `(bot_id,event_id)` 幂等、FIFO 抢占、done 收尾。
#[test]
fn r10_t2_queue_idempotent_and_fifo() {
    let (db, db_path, ws) = open("t2");
    let now = now_secs();
    assert!(db
        .enqueue_wake(
            "q-1",
            "bot-test",
            "event",
            Some("evt-a"),
            "先来的",
            None,
            now
        )
        .expect("enqueue first"));
    assert!(!db
        .enqueue_wake("q-2", "bot-test", "event", Some("evt-a"), "重复", None, now)
        .expect("enqueue dup event"));
    assert!(db
        .enqueue_wake(
            "q-3",
            "bot-test",
            "event",
            Some("evt-b"),
            "后来的",
            None,
            now + 1
        )
        .expect("enqueue second"));
    let pending = db.pending_queue_bots().expect("pending bots");
    assert_eq!(pending, vec!["bot-test".to_string()]);
    let first = db
        .claim_next_wake("bot-test", now + 2)
        .expect("claim")
        .expect("row");
    assert_eq!(first.queue_id, "q-1", "按 created_at 先来先服务");
    assert_eq!(first.event_id.as_deref(), Some("evt-a"));
    let consumed = db
        .list_wake_queue("bot-test", Some("consumed"), 10)
        .expect("list consumed");
    assert_eq!(consumed.len(), 1);
    assert_eq!(consumed[0].queue_id, "q-1");
    assert!(consumed[0].consumed_at.is_some());
    assert!(db
        .claim_next_wake("bot-test", now + 3)
        .expect("claim 2")
        .is_some());
    assert!(db
        .claim_next_wake("bot-test", now + 4)
        .expect("claim 3")
        .is_none());
    assert!(db
        .finish_queue_entry("q-1", "done", now + 5)
        .expect("finish"));
    let pending_rows = db
        .list_wake_queue("bot-test", Some("pending"), 10)
        .expect("list pending");
    assert!(pending_rows.is_empty());
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// R10-T3：暂停时事件只入队；恢复后 drain 1 条并落 wake_runs(trigger='event')。
#[test]
fn r10_t3_pause_blocks_then_resume_drains() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "事件处理完成。"}}]
    })]);
    let db_path = temp_path("r10-t3.sqlite");
    let ws = workspace("r10-t3-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(None, "")).expect("bot");
    db.set_bot_paused("bot-test", true, "手动暂停", now)
        .expect("pause");
    assert!(db.bot_paused_at("bot-test").expect("paused at").is_some());
    db.enqueue_wake(
        "q-evt",
        "bot-test",
        "event",
        Some("evt-p1"),
        "处理事件 evt-p1",
        None,
        now,
    )
    .expect("enqueue");

    let blocked = events::run_queued_wakes_once(&db, &cfg, now + 1, 4).expect("blocked drain");
    assert_eq!(blocked.picked, 0, "暂停中不消费队列");
    assert_eq!(blocked.ran, 0);
    assert_eq!(mock.request_count(), 0);

    db.set_bot_paused("bot-test", false, "", now + 2)
        .expect("resume");
    assert!(db.bot_paused_at("bot-test").expect("paused at").is_none());
    let report = events::run_queued_wakes_once(&db, &cfg, now + 3, 4).expect("drain after resume");
    assert_eq!(report.picked, 1);
    assert_eq!(report.ran, 1);
    assert_eq!(report.failed, 0);
    assert_eq!(mock.request_count(), 1);

    let runs = db.list_wake_runs("bot-test").expect("runs");
    assert_eq!(runs.len(), 1);
    let run = &runs[0];
    assert_eq!(run.wake_id, "bot-test:event:evt-p1");
    assert_eq!(run.trigger, "event");
    assert_eq!(run.event_id.as_deref(), Some("evt-p1"));
    assert_eq!(run.trigger_text.as_deref(), Some("处理事件 evt-p1"));
    assert_eq!(run.status, "ok");
    let queue = db.list_wake_queue("bot-test", None, 10).expect("queue");
    assert_eq!(queue.len(), 1);
    assert_eq!(queue[0].status, "done");
    assert_eq!(db.counts().expect("counts").messages, 2);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// R10-T4：重跑入队 → drain 出新 run（trigger='rerun' + rerun_of 指向原 run）。
#[test]
fn r10_t4_rerun_queue_creates_rerun_run() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "重跑完成。"}}]
    })]);
    let db_path = temp_path("r10-t4.sqlite");
    let ws = workspace("r10-t4-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(None, "")).expect("bot");
    let session = db.create_session("bot-test", now).expect("session");
    // 原 run：一次已完成的 cron 唤醒。
    assert!(db
        .claim_wake_attempt(
            "bot-test:100",
            "bot-test",
            &session,
            "cron",
            100,
            1,
            now,
            None,
            None,
            None
        )
        .expect("claim original"));
    db.finish_wake("bot-test:100", "ok", now + 1)
        .expect("finish");
    // 重跑：入队（rerun_of 指向原 wake_id）。
    assert!(db
        .enqueue_wake(
            "q-rerun",
            "bot-test",
            "rerun",
            None,
            "",
            Some("bot-test:100"),
            now + 2
        )
        .expect("enqueue rerun"));
    let report = events::run_queued_wakes_once(&db, &cfg, now + 3, 4).expect("drain rerun");
    assert_eq!(report.picked, 1);
    assert_eq!(report.ran, 1);
    assert_eq!(mock.request_count(), 1);
    let runs = db.list_wake_runs("bot-test").expect("runs");
    assert_eq!(runs.len(), 2);
    let rerun = runs
        .iter()
        .find(|r| r.trigger == "rerun")
        .expect("rerun run");
    assert_eq!(rerun.wake_id, "bot-test:rerun:q-rerun");
    assert_eq!(rerun.rerun_of.as_deref(), Some("bot-test:100"));
    assert_eq!(rerun.status, "ok");
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}
