//! R10：事件 / 重跑排队唤醒的本地 drain。
//!
//! 网关签名 webhook 入口把事件转成 `turn.prompt{trigger:"event", eventId}` 下发到 runtime；
//! runtime 侧统一由 `wake_queue` 承接（暂停时只入队不执行，恢复后按 created_at 顺序 drain），
//! 每次真正执行都落一条 `wake_runs`（`trigger='event'|'rerun'`，带 `event_id` / `rerun_of` / `trigger_text`）。

use serde_json::json;

use super::agent;
use super::config::V2BotConfig;
use super::db::{Db, WakeQueueRow};
use super::scheduler::log_line;
use super::{now_secs, V2Result};

/// 一次队列 drain 的统计（不含量/正文）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct EventReport {
    /// 本次从队列取出的条目数。
    pub picked: usize,
    pub ran: usize,
    pub skipped: usize,
    pub failed: usize,
}

/// 队列条目对应的 `wake_runs.wake_id`：rerun 优先，其次 event，否则 queue。
pub fn queue_wake_id(q: &WakeQueueRow) -> String {
    match (&q.rerun_of, &q.event_id) {
        (Some(of), _) if !of.trim().is_empty() => format!("{}:rerun:{}", q.bot_id, q.queue_id),
        (_, Some(ev)) if !ev.trim().is_empty() => format!("{}:event:{}", q.bot_id, ev),
        _ => format!("{}:queue:{}", q.bot_id, q.queue_id),
    }
}

/// 事件缺省唤醒正文（`wake_queue.text` 为空时使用）。
const FALLBACK_EVENT_TEXT: &str =
    "事件唤醒：处理刚收到的事件；如果没有需要推进的动作，就简短说明。";

/// 按 bot 逐个 drain pending 队列；被暂停（`bot_pauses`）的 bot 只跳过、不消费。
pub fn run_queued_wakes_once(
    db: &Db,
    cfg: &V2BotConfig,
    now: i64,
    max_per_bot: usize,
) -> V2Result<EventReport> {
    let max_per_bot = max_per_bot.max(1);
    let mut report = EventReport::default();
    for bot_id in db.pending_queue_bots()? {
        if db.bot_paused_at(&bot_id)?.is_some() {
            report.skipped += 1;
            log_line("skip", &bot_id, "-", 1, 0, "bot-paused");
            continue;
        }
        for _ in 0..max_per_bot {
            let Some(q) = db.claim_next_wake(&bot_id, now)? else {
                break;
            };
            report.picked += 1;
            let Some(bot) = db.get_bot(&bot_id)? else {
                report.skipped += 1;
                db.finish_queue_entry(&q.queue_id, "failed", now)?;
                log_line("skip", &bot_id, &q.queue_id, 1, 0, "unknown-bot");
                continue;
            };
            let session_id = match db.latest_session(&bot_id)? {
                Some(s) => s,
                None => db.create_session(&bot_id, now)?,
            };
            let wake_id = queue_wake_id(&q);
            if !db.claim_wake_attempt(
                &wake_id,
                &bot_id,
                &session_id,
                &q.trigger,
                q.created_at,
                1,
                now,
                q.event_id.as_deref(),
                q.rerun_of.as_deref(),
                Some(q.text.as_str()),
            )? {
                report.skipped += 1;
                db.finish_queue_entry(&q.queue_id, "done", now)?;
                log_line("skip", &bot_id, &wake_id, 1, 0, "already-ran");
                continue;
            }
            db.set_last_wake(&bot_id, Some(now), now)?;
            let payload = json!({
                "wakeId": wake_id.as_str(),
                "botId": bot_id.as_str(),
                "sessionId": session_id.as_str(),
                "trigger": q.trigger.as_str(),
                "eventId": q.event_id,
                "rerunOf": q.rerun_of,
                "queueId": q.queue_id.as_str(),
            });
            db.insert_outbox(
                &format!("{wake_id}:started"),
                "bot.wake.started",
                &bot_id,
                &session_id,
                &payload,
                now,
            )?;
            log_line("start", &bot_id, &wake_id, 1, 0, q.trigger.as_str());
            let started = std::time::Instant::now();
            let text = if q.text.trim().is_empty() {
                FALLBACK_EVENT_TEXT
            } else {
                q.text.as_str()
            };
            match agent::run_wake(db, cfg, &bot, text, &wake_id, now) {
                Ok(outcome) => {
                    db.finish_wake_with_error(&wake_id, "ok", None, now)?;
                    db.finish_queue_entry(&q.queue_id, "done", now)?;
                    report.ran += 1;
                    log_line(
                        "done",
                        &bot_id,
                        &wake_id,
                        1,
                        started.elapsed().as_millis() as i64,
                        &format!("rounds={} tools={}", outcome.rounds, outcome.tool_calls),
                    );
                }
                Err(err) => {
                    let msg = agent::truncate_chars(&err.to_string(), 500);
                    db.finish_wake_with_error(&wake_id, "failed", Some(&msg), now)?;
                    db.finish_queue_entry(&q.queue_id, "failed", now)?;
                    report.failed += 1;
                    log_line(
                        "error",
                        &bot_id,
                        &wake_id,
                        1,
                        started.elapsed().as_millis() as i64,
                        &err.to_string(),
                    );
                }
            }
        }
    }
    Ok(report)
}
