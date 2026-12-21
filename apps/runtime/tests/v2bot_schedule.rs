//! M2.2：调度语义与失败重试集成测试（S1–S7，离线 mock LLM）。
//!
//! 覆盖：失败指数退避与重试成功、重启后重试状态保留、睡眠唤醒、错过后补一次、
//! 重试耗尽（retryMax=1 / retryMax=0）、时区别名。
//! 需要 `--features headless,v2-bot`；`--features headless` 兼容由 CI 另行覆盖。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use serde_json::json;

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::{cron, now_secs, scheduler};

mod common;
use common::{bot, cleanup, config, temp_path, workspace, MockLlm, MockReply};

fn ok_reply(content: &str) -> MockReply {
    MockReply::ok(json!({"choices": [{"message": {"role": "assistant", "content": content}}]}))
}

fn err_500() -> MockReply {
    MockReply::status(500, json!({"error": {"message": "mock upstream failure"}}))
}

/// S1：第一次 500 → 记录 failed/attempt=1/next_retry_at=now+backoff；到点重试成功并清空重试状态。
#[test]
fn s1_failure_retries_then_succeeds() {
    // 第 1 次 500，第 2 次正常（带 20ms 延迟，覆盖 mock 的慢响应回放路径）。
    let mock = MockLlm::start_script(vec![err_500(), ok_reply("重试成功。").with_delay(20)]);
    let db_path = temp_path("s1.sqlite");
    let ws = workspace("s1-ws");
    let mut cfg = config(&mock.base_url, &db_path, &ws);
    cfg.daemon.retry_max = 2;
    cfg.daemon.retry_backoff_sec = 60;
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let first = scheduler::run_due_wakes_once(&db, &cfg, now).expect("first tick");
    assert_eq!(first.due, 1);
    assert_eq!(first.ran, 0);
    assert_eq!(first.failed, 1);
    assert_eq!(first.rounds_total, 0);
    assert_eq!(first.tool_calls_total, 0);
    assert_eq!(mock.request_count(), 1);

    let failed_bot = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(failed_bot.retry_count, 1);
    assert_eq!(
        failed_bot.next_retry_at,
        Some(now + 60),
        "first retry delay = retryBackoffSec"
    );
    assert_eq!(
        failed_bot.next_wake_at,
        Some(now),
        "scheduled time kept while retrying"
    );
    assert_eq!(failed_bot.last_wake_at, Some(now));

    let runs = db.list_wake_runs("bot-test").expect("wake runs");
    assert_eq!(runs.len(), 1);
    assert_eq!(runs[0].status, "failed");
    assert_eq!(runs[0].attempt, 1);
    assert_eq!(runs[0].trigger, "cron");
    let last_err = runs[0].last_error.clone().expect("last_error recorded");
    assert!(
        last_err.contains("500") || last_err.contains("curl"),
        "last_error={last_err}"
    );
    assert!(!last_err.contains("test-key"), "key leaked: {last_err}");

    let outbox = db.outbox_rows().expect("outbox rows");
    assert!(
        outbox
            .iter()
            .any(|o| o.event_type == "turn.terminal" && o.payload.contains("\"failed\"")),
        "missing failed terminal: {outbox:?}"
    );
    assert!(
        !outbox
            .iter()
            .any(|o| o.event_type == "turn.terminal" && o.payload.contains("\"ok\"")),
        "must not report ok on failed wake"
    );

    let retry_at = failed_bot.next_retry_at.expect("retry scheduled");
    let second = scheduler::run_due_wakes_once(&db, &cfg, retry_at).expect("retry tick");
    assert_eq!(second.due, 1);
    assert_eq!(second.ran, 1);
    assert_eq!(second.failed, 0);
    assert_eq!(mock.request_count(), 2);

    let done = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(done.next_retry_at, None);
    assert_eq!(done.retry_count, 0);
    assert_eq!(done.next_wake_at, None, "one-shot clears after success");
    assert_eq!(done.last_wake_at, Some(retry_at));

    let runs = db.list_wake_runs("bot-test").expect("wake runs");
    assert_eq!(runs.len(), 2, "initial + retry");
    let attempts: Vec<i64> = runs.iter().map(|r| r.attempt).collect();
    assert_eq!(attempts, vec![1, 2]);
    assert_eq!(runs[0].status, "failed");
    assert_eq!(runs[1].status, "ok");

    let outbox = db.outbox_rows().expect("outbox rows");
    assert!(
        outbox
            .iter()
            .any(|o| o.event_type == "turn.terminal" && o.payload.contains("\"ok\"")),
        "missing success terminal: {outbox:?}"
    );

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S2：失败后关闭并重开同一 DB，`next_retry_at`/`retry_count` 仍在；到点重试成功。
#[test]
fn s2_retry_state_survives_restart() {
    let mock = MockLlm::start_script(vec![err_500(), ok_reply("重启后重试成功。")]);
    let db_path = temp_path("s2.sqlite");
    let ws = workspace("s2-ws");
    let mut cfg = config(&mock.base_url, &db_path, &ws);
    cfg.daemon.retry_max = 2;
    cfg.daemon.retry_backoff_sec = 30;
    let now = now_secs();
    let retry_at = {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");
        let rep = scheduler::run_due_wakes_once(&db, &cfg, now).expect("first tick");
        assert_eq!(rep.failed, 1);
        let b = db.get_bot("bot-test").expect("get bot").expect("bot row");
        assert_eq!(b.retry_count, 1);
        assert_eq!(b.next_retry_at, Some(now + 30));
        b.next_retry_at.expect("retry scheduled")
    };

    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("reopen db");
    let persisted = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(persisted.retry_count, 1);
    assert_eq!(persisted.next_retry_at, Some(retry_at));
    assert_eq!(persisted.next_wake_at, Some(now));

    let second = scheduler::run_due_wakes_once(&db, &cfg, retry_at).expect("retry after restart");
    assert_eq!(second.ran, 1);
    assert_eq!(second.failed, 0);
    assert_eq!(mock.request_count(), 2);
    let done = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(done.next_retry_at, None);
    assert_eq!(done.retry_count, 0);
    assert_eq!(done.next_wake_at, None);
    assert_eq!(db.list_wake_runs("bot-test").expect("runs").len(), 2);

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S3：睡眠唤醒优先于未来 cron，使用 sleep_text，跑完清空 sleep 字段且 next_wake_at 不变。
#[test]
fn s3_sleep_wake_precedes_cron_and_clears() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "睡眠唤醒完成。"}}]
    })]);
    let db_path = temp_path("s3.sqlite");
    let ws = workspace("s3-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let future = now + 3600;
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let cron = r#"[{"id":"daily","expr":"0 9 * * *","tz":"+08:00","text":"早"}]"#;
    db.upsert_bot(&bot(Some(future), cron)).expect("upsert bot");
    let sleep_text = "睡眠到点：检查夜间任务";
    db.set_sleep("bot-test", Some(now), sleep_text, now)
        .expect("set sleep");

    let rep = scheduler::run_due_wakes_once(&db, &cfg, now).expect("sleep tick");
    assert_eq!(rep.ran, 1);
    assert_eq!(rep.failed, 0);
    assert_eq!(mock.request_count(), 1);
    let (_, body) = mock.request(0);
    let text = body.to_string();
    assert!(text.contains(sleep_text), "sleep_text not sent: {text}");

    let after = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(after.sleep_until, None);
    assert_eq!(after.sleep_text, "");
    assert_eq!(after.next_wake_at, Some(future), "future cron unchanged");
    let runs = db.list_wake_runs("bot-test").expect("runs");
    assert_eq!(runs.len(), 1);
    assert_eq!(runs[0].trigger, "sleep");

    // sleep_until 未到 → 不跑。
    db.set_sleep("bot-test", Some(now + 1800), "以后", now)
        .expect("set future sleep");
    let idle = scheduler::run_due_wakes_once(&db, &cfg, now).expect("idle tick");
    assert_eq!(idle.due, 0);
    assert_eq!(mock.request_count(), 1);
    let still = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(still.sleep_until, Some(now + 1800));

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S4：`next_wake_at` 落后 3 小时的每分钟 cron 只补跑 1 次，下一次从 now 起算。
#[test]
fn s4_missed_schedule_catches_up_once() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "补跑一次。"}}]
    })]);
    let db_path = temp_path("s4.sqlite");
    let ws = workspace("s4-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let cron_raw = r#"[{"id":"every-minute","expr":"* * * * *","text":"每分钟"}]"#;
    db.upsert_bot(&bot(Some(now - 3 * 3600), cron_raw))
        .expect("upsert bot");

    let rep = scheduler::run_due_wakes_once(&db, &cfg, now).expect("catch-up tick");
    assert_eq!(rep.ran, 1);
    assert_eq!(mock.request_count(), 1, "must not replay past 180 slots");

    let after = db.get_bot("bot-test").expect("get bot").expect("bot row");
    let entries = cron::parse_wake_cron(&after.wake_cron);
    let expected = cron::next_due(&entries, now, cfg.tz_offset_minutes);
    assert_eq!(after.next_wake_at, expected);
    assert!(
        after.next_wake_at.expect("next scheduled") > now,
        "next schedule must be in the future"
    );

    let again = scheduler::run_due_wakes_once(&db, &cfg, now).expect("second tick");
    assert_eq!(again.due, 0);
    assert_eq!(mock.request_count(), 1);
    assert_eq!(db.counts().expect("counts").wake_runs, 1);

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S6：`retryMax=1` 连续失败 → 一次性 bot 清空计划、写 `retry_exhausted`、重试字段清空。
#[test]
fn s6_retry_exhaustion_marks_terminal_and_clears_schedule() {
    let mock = MockLlm::start_script(vec![err_500(), err_500()]);
    let db_path = temp_path("s6.sqlite");
    let ws = workspace("s6-ws");
    let mut cfg = config(&mock.base_url, &db_path, &ws);
    cfg.daemon.retry_max = 1;
    cfg.daemon.retry_backoff_sec = 60;
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let first = scheduler::run_due_wakes_once(&db, &cfg, now).expect("first tick");
    assert_eq!(first.failed, 1);
    let after_first = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(after_first.retry_count, 1);
    let retry_at = after_first.next_retry_at.expect("retry scheduled");
    assert_eq!(retry_at, now + 60);

    let second = scheduler::run_due_wakes_once(&db, &cfg, retry_at).expect("retry tick");
    assert_eq!(second.failed, 1);
    assert_eq!(second.ran, 0);
    assert_eq!(mock.request_count(), 2);

    let done = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(done.next_wake_at, None, "one-shot cleared after exhaustion");
    assert_eq!(done.next_retry_at, None);
    assert_eq!(done.retry_count, 0);

    let runs = db.list_wake_runs("bot-test").expect("runs");
    assert_eq!(runs.len(), 2);
    assert_eq!(
        runs.iter().map(|r| r.attempt).collect::<Vec<_>>(),
        vec![1, 2]
    );
    assert!(runs.iter().all(|r| r.status == "failed"));
    let outbox = db.outbox_rows().expect("outbox rows");
    let exhausted = outbox
        .iter()
        .filter(|o| o.event_type == "turn.terminal" && o.payload.contains("retry_exhausted"))
        .count();
    assert_eq!(
        exhausted, 1,
        "exactly one retry_exhausted terminal: {outbox:?}"
    );

    // 再跑一个 tick 不应再产生请求。
    let idle = scheduler::run_due_wakes_once(&db, &cfg, retry_at + 3600).expect("idle tick");
    assert_eq!(idle.due, 0);
    assert_eq!(mock.request_count(), 2);

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S7：`retryMax=0`（不重试）首次失败即耗尽，写 `retry_exhausted` 且不安排重试。
#[test]
fn s7_retry_max_zero_exhausts_immediately() {
    let mock = MockLlm::start_script(vec![err_500()]);
    let db_path = temp_path("s7.sqlite");
    let ws = workspace("s7-ws");
    let mut cfg = config(&mock.base_url, &db_path, &ws);
    cfg.daemon.retry_max = 0;
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let rep = scheduler::run_due_wakes_once(&db, &cfg, now).expect("tick");
    assert_eq!(rep.failed, 1);
    assert_eq!(mock.request_count(), 1);
    let after = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(after.next_wake_at, None);
    assert_eq!(after.next_retry_at, None);
    assert_eq!(after.retry_count, 0);
    let outbox = db.outbox_rows().expect("outbox rows");
    assert!(
        outbox
            .iter()
            .any(|o| o.event_type == "turn.terminal" && o.payload.contains("retry_exhausted")),
        "missing retry_exhausted: {outbox:?}"
    );
    let runs = db.list_wake_runs("bot-test").expect("runs");
    assert_eq!(runs.len(), 1);
    assert_eq!(runs[0].attempt, 1);
    assert_eq!(runs[0].status, "failed");

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S5：`wakeCron` 里的 `Asia/Shanghai` 别名与 `+08:00` 在 `tzOffsetMinutes=0` 下结果一致（+480）。
#[test]
fn s5_tz_alias_matches_fixed_offset() {
    let now = 1_797_814_799; // 2026-12-21T00:59:59Z
    let next_for = |tz: &str| -> Option<i64> {
        let root = json!({
            "v2bot": {
                "enabled": true,
                "tzOffsetMinutes": 0,
                "dbPath": "/tmp/unused.sqlite",
                "workspaceRoot": "/tmp",
                "llm": {"baseUrl": "https://x/v1", "model": "m", "apiKey": "k"},
                "bots": [{
                    "botId": "tz-bot",
                    "wakeCron": [{"id": "m", "expr": "0 9 * * *", "tz": tz, "text": ""}]
                }]
            }
        });
        let cfg = V2BotConfig::from_value(&root, false)
            .expect("config parses")
            .expect("v2bot section");
        assert_eq!(cfg.tz_offset_minutes, 0);
        cron::next_due(&cfg.bots[0].wake_cron, now, cfg.tz_offset_minutes)
    };
    let shanghai = next_for("Asia/Shanghai");
    let fixed = next_for("+08:00");
    let utc = next_for("UTC");
    assert_eq!(shanghai, Some(1_797_814_800));
    assert_eq!(shanghai, fixed, "alias must equal fixed offset");
    assert_eq!(utc, Some(1_797_843_600), "UTC 09:00 is 8h later");
}
