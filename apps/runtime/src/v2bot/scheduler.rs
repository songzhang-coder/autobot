//! 唤醒调度：到期判定、睡眠/一次性/cron、失败指数退避、单进程互斥、幂等抢占、重启恢复、前台循环。

use std::fs::{File, OpenOptions};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::mpsc::{self, RecvTimeoutError};
use std::time::{Duration, Instant};

use serde_json::json;

use super::agent;
use super::config::V2BotConfig;
use super::cron;
use super::db::{BotRow, Db};
use super::usage;
use super::{format_ts, now_secs, V2Error, V2Result};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct RunReport {
    pub due: usize,
    pub ran: usize,
    pub skipped: usize,
    pub failed: usize,
    /// 本轮所有成功唤醒累计的模型轮次（供 `--v2-status`/M2.6）。
    pub rounds_total: usize,
    /// 本轮所有成功唤醒累计的工具调用次数（供 `--v2-status`/M2.6）。
    pub tool_calls_total: usize,
    /// O6a / R14：因每 bot 日/月预算用尽而暂停的唤醒数（未调用模型）。
    pub paused: usize,
    /// R25：因单轮墙钟预算超时而中止的唤醒数。
    pub budget: usize,
}

impl RunReport {
    fn empty(due: usize) -> Self {
        Self {
            due,
            ran: 0,
            skipped: 0,
            failed: 0,
            rounds_total: 0,
            tool_calls_total: 0,
            paused: 0,
            budget: 0,
        }
    }
}

/// 本次到期的唤醒类型（优先级：睡眠 > 失败重试 > 计划）。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum WakeKind {
    Sleep,
    Retry,
    Scheduled,
}

impl WakeKind {
    fn trigger(self) -> &'static str {
        match self {
            WakeKind::Sleep => "sleep",
            WakeKind::Retry => "retry",
            WakeKind::Scheduled => "cron",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct WakePick {
    kind: WakeKind,
    scheduled_at: i64,
    attempt: i64,
}

/// 启动时（daemon/selftest）调用：把崩溃残留的 running 唤醒标 failed。
pub fn recover_on_start(db: &Db, now: i64) -> V2Result<usize> {
    db.recover_orphan_runs(now)
}

/// 从 bot 当前状态选出本次要处理的唤醒；`None` 表示当前没有可执行到期项。
///
/// - 睡眠优先：`sleep_until <= now` 时先跑睡眠唤醒；
/// - 有 `next_retry_at` 时只处理重试（未到点则等待，不再触发普通计划）；
/// - 否则 `next_wake_at <= now` 触发计划唤醒（错过后只补一次，按当前 now 推进）。
fn select_wake(bot: &BotRow, now: i64) -> Option<WakePick> {
    if !bot.enabled {
        return None;
    }
    if let Some(t) = bot.sleep_until {
        if t <= now {
            return Some(WakePick {
                kind: WakeKind::Sleep,
                scheduled_at: t,
                attempt: bot.retry_count.max(0) + 1,
            });
        }
    }
    if let Some(t) = bot.next_retry_at {
        if t <= now {
            return Some(WakePick {
                kind: WakeKind::Retry,
                scheduled_at: t,
                attempt: bot.retry_count.max(0) + 1,
            });
        }
        return None;
    }
    if let Some(t) = bot.next_wake_at {
        if t <= now {
            return Some(WakePick {
                kind: WakeKind::Scheduled,
                scheduled_at: t,
                attempt: 1,
            });
        }
    }
    None
}

/// 失败后的指数退避：`retryBackoffSec * 2^(retry_count_after-1)`，上限 1 小时。
pub fn backoff_delay_sec(base_sec: u64, retry_count_after: i64) -> i64 {
    let base = base_sec.clamp(10, 3600);
    let exp = (retry_count_after - 1).clamp(0, 10) as u32;
    let multiplier = 1u64.checked_shl(exp).unwrap_or(u64::MAX);
    (base.saturating_mul(multiplier)).min(3600) as i64
}

/// M3.3：gateway bot 的本地租约是否已过期（含 `node.leaseGraceSec` 宽限）。
///
/// `source='local'` 的 bot 永远返回 false，不受网关租约影响。
pub fn lease_expired(bot: &BotRow, now: i64, grace_sec: i64) -> bool {
    if bot.source != "gateway" {
        return false;
    }
    let grace = grace_sec.max(0);
    bot.lease_expires_at
        .is_some_and(|expires| expires.saturating_add(grace) <= now)
}

/// 处理当前所有到期唤醒；返回本轮统计。可重复调用（幂等）。
///
/// 每个 bot 每 tick 默认最多跑 1 次（`catchUpMax=1`）；`catchUpMax>1` 时允许同一 tick
/// 连续补跑，但总耗时不超过 `pollSec`。
pub fn run_due_wakes_once(db: &Db, cfg: &V2BotConfig, now: i64) -> V2Result<RunReport> {
    let due_bots = db.due_bots(now)?;
    let total = due_bots.len();
    // R25：默认 concurrency=1 与现状完全一致（串行）；内存库无法多连接共享，也回退串行。
    if cfg.daemon.concurrency <= 1 || total <= 1 || db.path() == ":memory:" {
        let mut report = RunReport::empty(total);
        let max_runs = cfg.daemon.catch_up_max.max(1) as usize;
        let tick_started = Instant::now();
        let poll_budget = Duration::from_secs(cfg.daemon.poll_sec.max(1));
        let lease_grace = cfg.node.lease_grace_sec as i64;
        for bot in &due_bots {
            process_one_bot(
                db,
                cfg,
                bot,
                now,
                &mut report,
                max_runs,
                tick_started,
                poll_budget,
                lease_grace,
            )?;
        }
        return Ok(report);
    }
    run_due_bots_concurrent(
        db.path(),
        cfg,
        &due_bots,
        now,
        cfg.daemon.concurrency as usize,
    )
}

/// 单个 bot 在本 tick 内的处理（暂停/租约跳过 + catchUp 循环）。
#[allow(clippy::too_many_arguments)]
fn process_one_bot(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    now: i64,
    report: &mut RunReport,
    max_runs: usize,
    tick_started: Instant,
    poll_budget: Duration,
    lease_grace: i64,
) -> V2Result<()> {
    // R10：被暂停的 bot 不跑定时唤醒（恢复后 next_wake_at/cron 保留，继续按原计划）。
    if db.bot_paused_at(&bot.bot_id)?.is_some() {
        report.skipped += 1;
        log_line("skip", &bot.bot_id, "-", 1, 0, "bot-paused");
        return Ok(());
    }
    if lease_expired(bot, now, lease_grace) {
        report.skipped += 1;
        log_line("skip", &bot.bot_id, "-", 1, 0, "lease-expired");
        return Ok(());
    }
    let mut current = Some(bot.clone());
    for run_idx in 0..max_runs {
        let Some(bot) = current.take() else { break };
        let Some(pick) = select_wake(&bot, now) else {
            break;
        };
        process_bot_wake(db, cfg, &bot, pick, now, report)?;
        if run_idx + 1 >= max_runs || tick_started.elapsed() >= poll_budget {
            break;
        }
        if let Some(next) = db.get_bot(&bot.bot_id)? {
            if select_wake(&next, now).is_some() {
                current = Some(next);
            }
        }
    }
    Ok(())
}

/// R25：concurrency>1 时，N 个 worker 线程各自打开独立 Db 连接（WAL + busy_timeout 由
/// `Db::init` 设置），从共享下标领取到期 bot；每个 bot 仍只由 claim_wake_attempt 保证跑一次。
fn run_due_bots_concurrent(
    db_path: &str,
    cfg: &V2BotConfig,
    bots: &[BotRow],
    now: i64,
    workers: usize,
) -> V2Result<RunReport> {
    let total = bots.len();
    let next = AtomicUsize::new(0);
    let results: Vec<V2Result<RunReport>> = std::thread::scope(|scope| {
        let next = &next;
        let mut handles = Vec::new();
        for _ in 0..workers.min(total) {
            handles.push(scope.spawn(move || -> V2Result<RunReport> {
                let db = Db::open(db_path)?;
                let mut report = RunReport::empty(0);
                let max_runs = cfg.daemon.catch_up_max.max(1) as usize;
                let tick_started = Instant::now();
                let poll_budget = Duration::from_secs(cfg.daemon.poll_sec.max(1));
                let lease_grace = cfg.node.lease_grace_sec as i64;
                loop {
                    let idx = next.fetch_add(1, Ordering::SeqCst);
                    if idx >= total {
                        break;
                    }
                    process_one_bot(
                        &db,
                        cfg,
                        &bots[idx],
                        now,
                        &mut report,
                        max_runs,
                        tick_started,
                        poll_budget,
                        lease_grace,
                    )?;
                }
                Ok(report)
            }));
        }
        handles
            .into_iter()
            .map(|handle| {
                handle.join().unwrap_or_else(|_| {
                    Err(V2Error::Config(
                        "concurrency worker 线程 panic（已捕获，未影响其它 bot）".into(),
                    ))
                })
            })
            .collect()
    });
    let mut agg = RunReport::empty(total);
    for result in results {
        let report = result?;
        agg.ran += report.ran;
        agg.skipped += report.skipped;
        agg.failed += report.failed;
        agg.rounds_total += report.rounds_total;
        agg.tool_calls_total += report.tool_calls_total;
        agg.paused += report.paused;
        agg.budget += report.budget;
    }
    Ok(agg)
}

fn process_bot_wake(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    pick: WakePick,
    now: i64,
    report: &mut RunReport,
) -> V2Result<()> {
    let kind = pick.kind;
    let scheduled_at = pick.scheduled_at;
    let attempt = pick.attempt;
    let wake_id = format!("{}:{}", bot.bot_id, scheduled_at);
    let session_id = match db.latest_session(&bot.bot_id)? {
        Some(s) => s,
        None => db.create_session(&bot.bot_id, now)?,
    };
    if !db.claim_wake_attempt(
        &wake_id,
        &bot.bot_id,
        &session_id,
        kind.trigger(),
        scheduled_at,
        attempt,
        now,
        None,
        None,
        None,
    )? {
        report.skipped += 1;
        log_line("skip", &bot.bot_id, &wake_id, attempt, 0, "already-ran");
        handle_skipped(db, cfg, bot, kind, now)?;
        return Ok(());
    }

    // O6a / R14：预算判定在写 started outbox / 调模型之前；达到上限则暂停并推进到下一周期。
    if let Some(reason) = usage::check_budget(db, cfg, &bot.bot_id, now)? {
        let reason = agent::truncate_chars(&reason, 500);
        db.finish_wake_with_error(&wake_id, "paused", Some(&reason), now)?;
        report.paused += 1;
        log_line("paused", &bot.bot_id, &wake_id, attempt, 0, &reason);
        handle_success(db, cfg, bot, kind, now)?;
        return Ok(());
    }

    match kind {
        WakeKind::Sleep => log_line(
            "sleep",
            &bot.bot_id,
            &wake_id,
            attempt,
            0,
            &format!("due={scheduled_at}"),
        ),
        WakeKind::Retry => log_line(
            "retry",
            &bot.bot_id,
            &wake_id,
            attempt,
            0,
            &format!("due={scheduled_at} retryCount={}", bot.retry_count),
        ),
        WakeKind::Scheduled => {}
    }

    db.set_last_wake(&bot.bot_id, Some(now), now)?;
    let started = Instant::now();
    let payload = json!({
        "wakeId": wake_id.as_str(),
        "botId": bot.bot_id.as_str(),
        "sessionId": session_id.as_str(),
        "scheduledAt": scheduled_at,
        "attempt": attempt,
        "trigger": kind.trigger(),
    });
    db.insert_outbox(
        &format!("{wake_id}:started"),
        "bot.wake.started",
        &bot.bot_id,
        &session_id,
        &payload,
        now,
    )?;
    log_line("start", &bot.bot_id, &wake_id, attempt, 0, kind.trigger());

    let fallback = "定时唤醒：检查是否有需要推进的事项，没有就简短说明。";
    let text = match kind {
        WakeKind::Sleep => {
            let sleep = bot.sleep_text.trim();
            if !sleep.is_empty() {
                sleep
            } else if bot.wake_text.trim().is_empty() {
                fallback
            } else {
                bot.wake_text.as_str()
            }
        }
        _ => {
            if bot.wake_text.trim().is_empty() {
                fallback
            } else {
                bot.wake_text.as_str()
            }
        }
    };
    let (wake_result, budget_hit) = run_wake_with_budget(db, cfg, bot, text, &wake_id, now);
    if budget_hit {
        let elapsed_ms = started.elapsed().as_millis() as u64;
        let budget_msg = agent::truncate_chars(
            &format!(
                "budget: 单轮超过 turnBudgetSec={}（elapsed={}ms），已中止并继续下一个 bot",
                cfg.daemon.turn_budget_sec, elapsed_ms
            ),
            500,
        );
        db.finish_wake_with_error(&wake_id, "budget", Some(&budget_msg), now)?;
        report.budget += 1;
        log_line(
            "budget",
            &bot.bot_id,
            &wake_id,
            attempt,
            started.elapsed().as_millis() as i64,
            &budget_msg,
        );
        // 不按失败重试：推进下一次计划，避免慢 bot 反复占住 worker。
        handle_success(db, cfg, bot, kind, now)?;
        return Ok(());
    }
    match wake_result {
        Ok(outcome) => {
            db.finish_wake_with_error(&wake_id, "ok", None, now)?;
            report.ran += 1;
            report.rounds_total += outcome.rounds;
            report.tool_calls_total += outcome.tool_calls;
            log_line(
                "done",
                &bot.bot_id,
                &wake_id,
                attempt,
                started.elapsed().as_millis() as i64,
                &format!("rounds={} tools={}", outcome.rounds, outcome.tool_calls),
            );
            handle_success(db, cfg, bot, kind, now)?;
        }
        Err(err) => {
            let err_msg = err.to_string();
            let last_error = agent::truncate_chars(&err_msg, 500);
            db.finish_wake_with_error(&wake_id, "failed", Some(&last_error), now)?;
            report.failed += 1;
            log_line(
                "error",
                &bot.bot_id,
                &wake_id,
                attempt,
                started.elapsed().as_millis() as i64,
                &err_msg,
            );
            handle_failure(
                db,
                cfg,
                bot,
                kind,
                &wake_id,
                &session_id,
                attempt,
                now,
                &err_msg,
            )?;
        }
    }
    Ok(())
}

/// R25：单轮预算。0 = 不限；>0 时起 watcher 线程，到点置协作取消并发回「超时」标志。
///
/// 取消只在 agent 的轮次/工具边界生效，进行中的 curl 调用仍受 `llm.timeoutSec` 约束。
fn run_wake_with_budget(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    text: &str,
    wake_id: &str,
    now: i64,
) -> (V2Result<agent::WakeOutcome>, bool) {
    let budget_sec = cfg.daemon.turn_budget_sec;
    if budget_sec == 0 {
        return (agent::run_wake(db, cfg, bot, text, wake_id, now), false);
    }
    let cancel = AtomicBool::new(false);
    let (tx, rx) = mpsc::channel::<()>();
    std::thread::scope(|scope| {
        let cancel_ref = &cancel;
        let watcher = scope.spawn(
            move || match rx.recv_timeout(Duration::from_secs(budget_sec)) {
                Err(RecvTimeoutError::Timeout) => {
                    cancel_ref.store(true, Ordering::SeqCst);
                    true
                }
                _ => false,
            },
        );
        let result = agent::run_wake_with_cancel(db, cfg, bot, text, wake_id, now, Some(&cancel));
        let _ = tx.send(());
        let hit = watcher.join().unwrap_or(false);
        (result, hit)
    })
}

/// 唤醒成功：清空重试状态；睡眠则清空睡眠字段；到期计划按 now 推进（未来计划保持不变）。
fn handle_success(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    kind: WakeKind,
    now: i64,
) -> V2Result<()> {
    db.set_retry_state(&bot.bot_id, None, 0, now)?;
    match kind {
        WakeKind::Sleep => {
            db.set_sleep(&bot.bot_id, None, "", now)?;
            if bot.next_wake_at.is_some_and(|t| t <= now) {
                advance_schedule(db, cfg, bot, now)?;
            }
        }
        WakeKind::Retry | WakeKind::Scheduled => {
            if bot.next_wake_at.is_some_and(|t| t <= now) {
                advance_schedule(db, cfg, bot, now)?;
            }
        }
    }
    Ok(())
}

/// 唤醒失败：未超过 `retryMax` 则安排指数退避重试；耗尽后清重试、一次性清计划/cron 按 now
/// 推下一次，并写 `turn.terminal{status:"failed",reason:"retry_exhausted"}`。
#[allow(clippy::too_many_arguments)]
fn handle_failure(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    kind: WakeKind,
    wake_id: &str,
    session_id: &str,
    attempt: i64,
    now: i64,
    err_msg: &str,
) -> V2Result<()> {
    let retry_max = cfg.daemon.retry_max as i64;
    let retry_count = bot.retry_count.max(0);
    if retry_count < retry_max {
        let next_count = retry_count + 1;
        let delay = backoff_delay_sec(cfg.daemon.retry_backoff_sec, next_count);
        let retry_at = now + delay;
        db.set_retry_state(&bot.bot_id, Some(retry_at), next_count, now)?;
        if kind == WakeKind::Sleep {
            // 睡眠失败转为重试，不保留 sleep 触发条件。
            db.set_sleep(&bot.bot_id, None, "", now)?;
        }
        log_line(
            "retry",
            &bot.bot_id,
            wake_id,
            attempt,
            0,
            &format!("scheduled retryAt={retry_at} retryCount={next_count} delaySec={delay}"),
        );
        let payload = json!({
            "status": "failed",
            "sessionId": session_id,
            "wakeId": wake_id,
            "botId": bot.bot_id.as_str(),
            "reason": err_msg,
        });
        db.insert_outbox(
            &format!("{wake_id}:terminal:failed"),
            "turn.terminal",
            &bot.bot_id,
            session_id,
            &payload,
            now,
        )?;
    } else {
        db.set_retry_state(&bot.bot_id, None, 0, now)?;
        if kind == WakeKind::Sleep {
            db.set_sleep(&bot.bot_id, None, "", now)?;
        }
        let entries = cron::parse_wake_cron(&bot.wake_cron);
        if !entries.is_empty() {
            advance_schedule(db, cfg, bot, now)?;
        } else {
            db.set_next_wake(&bot.bot_id, None, now)?;
        }
        let payload = json!({
            "status": "failed",
            "reason": "retry_exhausted",
            "lastError": agent::truncate_chars(err_msg, 500),
            "sessionId": session_id,
            "wakeId": wake_id,
            "botId": bot.bot_id.as_str(),
            "attempt": attempt,
        });
        db.insert_outbox(
            &format!("{wake_id}:terminal:failed"),
            "turn.terminal",
            &bot.bot_id,
            session_id,
            &payload,
            now,
        )?;
        log_line(
            "retry",
            &bot.bot_id,
            wake_id,
            attempt,
            0,
            "exhausted reason=retry_exhausted",
        );
    }
    Ok(())
}

/// 幂等跳过：同一 wake_id 已跑过时清理对应触发状态，避免下一 tick 再次命中。
fn handle_skipped(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    kind: WakeKind,
    now: i64,
) -> V2Result<()> {
    match kind {
        WakeKind::Sleep => {
            db.set_sleep(&bot.bot_id, None, "", now)?;
            if bot.next_wake_at.is_some_and(|t| t <= now) {
                advance_schedule(db, cfg, bot, now)?;
            }
        }
        WakeKind::Retry => {
            db.set_retry_state(&bot.bot_id, None, 0, now)?;
            if bot.next_wake_at.is_some_and(|t| t <= now) {
                advance_schedule(db, cfg, bot, now)?;
            }
        }
        WakeKind::Scheduled => {
            advance_schedule(db, cfg, bot, now)?;
        }
    }
    Ok(())
}

/// 推进 `next_wake_at`：有 cron 从 now 起取下一次（不补跑中间槽）；无 cron（一次性）置 NULL。
pub fn advance_schedule(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    now: i64,
) -> V2Result<Option<i64>> {
    let entries = cron::parse_wake_cron(&bot.wake_cron);
    let next = cron::next_due(&entries, now, cfg.tz_offset_minutes);
    db.set_next_wake(&bot.bot_id, next, now)?;
    Ok(next)
}

/// M2.6：JSON 日志开关（`--v2-log-json` 或 `v2bot.logJson=true`）。
static LOG_JSON: AtomicBool = AtomicBool::new(false);

pub fn set_log_json(enabled: bool) {
    LOG_JSON.store(enabled, Ordering::SeqCst);
}

pub fn log_json_enabled() -> bool {
    LOG_JSON.load(Ordering::SeqCst)
}

fn redact_token(tok: &str) -> String {
    let lower = tok.to_ascii_lowercase();
    if lower.starts_with("sk-") || lower.starts_with("bearer") || lower.contains("enc:v1:") {
        "***".to_string()
    } else {
        tok.to_string()
    }
}

/// 日志脱敏：把形如 `sk-...` / `Bearer ...` / `enc:v1:...` 的词替换为 `***`。
pub fn redact_secret_text(s: &str) -> String {
    s.split_whitespace()
        .map(redact_token)
        .collect::<Vec<_>>()
        .join(" ")
}

fn error_code_for(phase: &str, extra: &str) -> Option<&'static str> {
    if phase == "error" {
        Some("wake_failed")
    } else if extra.contains("exhausted") {
        Some("retry_exhausted")
    } else if extra.contains("already-ran") {
        Some("already_ran")
    } else {
        None
    }
}

pub(crate) fn log_line(
    phase: &str,
    bot_id: &str,
    wake_id: &str,
    attempt: i64,
    dur_ms: i64,
    extra: &str,
) {
    let msg = agent::truncate_chars(&redact_secret_text(extra), 160);
    if log_json_enabled() {
        let level = match phase {
            "error" => "error",
            "retry" | "skip" => "warn",
            _ => "info",
        };
        let line = json!({
            "ts": format_ts(now_secs()),
            "level": level,
            "phase": phase,
            "bot": bot_id,
            "wake": wake_id,
            "attempt": attempt,
            "durMs": dur_ms,
            "errorCode": error_code_for(phase, extra),
            "message": msg,
        });
        eprintln!("{line}");
    } else {
        eprintln!(
            "ts={} bot={} wake={} phase={} attempt={} dur_ms={} {}",
            format_ts(now_secs()),
            bot_id,
            wake_id,
            phase,
            attempt,
            dur_ms,
            msg
        );
    }
}

/// 前台轮询：轮询间隔读取 `cfg.daemon.poll_sec`（默认 15 秒）。
pub fn run_forever(db: &Db, cfg: &V2BotConfig) -> V2Result<()> {
    let now = now_secs();
    let recovered = recover_on_start(db, now)?;
    if recovered > 0 {
        eprintln!("ts={} phase=recover orphans={recovered}", format_ts(now));
    }
    loop {
        let now = now_secs();
        if let Err(err) = run_due_wakes_once(db, cfg, now) {
            eprintln!("ts={} phase=error err={err}", format_ts(now));
        }
        if let Err(err) =
            super::events::run_queued_wakes_once(db, cfg, now, cfg.daemon.catch_up_max as usize)
        {
            eprintln!("ts={} phase=error err={err}", format_ts(now));
        }
        let poll_sec = cfg.daemon.poll_sec.max(1);
        std::thread::sleep(Duration::from_secs(poll_sec));
    }
}

/// 单进程互斥锁：跨平台统一用 std 文件锁（Unix `flock` / Windows `LockFileEx`）。
///
/// R24：Windows 不再用「独占创建文件」（崩溃/断电后残留 `.lock` 会让第二次启动永久 lock busy）。
/// `File::try_lock` 在进程退出时由内核释放；残留 `.lock` 文件本身不再阻塞启动。
pub struct LockGuard {
    _file: File,
    path: PathBuf,
}

impl LockGuard {
    pub fn acquire(db_path: &str) -> V2Result<Self> {
        let path = Path::new(db_path).with_extension("lock");
        if let Some(parent) = path.parent() {
            if !parent.as_os_str().is_empty() {
                std::fs::create_dir_all(parent)?;
            }
        }
        // std::fs::File::try_lock（Rust 1.89 起稳定，本 crate rust-version = 1.96）：
        // Unix 走 flock、Windows 走 LockFileEx，免去对 libc/Win32 的直接依赖。
        let file = OpenOptions::new()
            .create(true)
            .truncate(false)
            .read(true)
            .write(true)
            .open(&path)?;
        if file.try_lock().is_err() {
            // 诊断用：锁文件存在但拿不到时，把文件年龄一起给出，便于判断「真有 daemon 在跑」还是「残留文件」。
            let age = std::fs::metadata(&path)
                .and_then(|m| m.modified())
                .ok()
                .and_then(|t| t.elapsed().ok())
                .map(|d| d.as_secs());
            let age_text = match age {
                Some(secs) => format!("；文件 {secs}s 前创建"),
                None => String::new(),
            };
            return Err(V2Error::Lock(format!(
                "另一个 v2 daemon 正持有 {}（进程退出会自动释放；若确认没有 daemon 在运行，删除该 .lock 文件后重试）{age_text}",
                path.display()
            )));
        }
        Ok(Self { _file: file, path })
    }

    pub fn path(&self) -> &Path {
        &self.path
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::v2bot::db::BotRow;

    fn cfg() -> V2BotConfig {
        V2BotConfig {
            enabled: true,
            db_path: ":memory:".into(),
            db_path_explicit: false,
            workspace_root: "/tmp".into(),
            tz_offset_minutes: 480,
            history_limit: 40,
            tool_rounds: 2,
            daemon: super::super::config::DaemonConfig::default(),
            outbox: super::super::outbox::OutboxConfig::default(),
            budget: super::super::config::BudgetPolicy::default(),
            pricing: super::super::config::PricingConfig::default(),
            tools: super::super::tools::ToolPolicy::new("/tmp"),
            context: super::super::context::ContextPolicy::default(),
            memory_file: "MEMORY.md".into(),
            log_json: false,
            key_rotation_grace_sec: 3600,
            node: super::super::config::NodeConfig::default(),
            bots: Vec::new(),
            llm: super::super::config::LlmConfig {
                base_url: "https://a".into(),
                api_key: "k".into(),
                model: "m".into(),
                timeout_sec: 60,
                provider_order: Vec::new(),
            },
        }
    }

    fn bot(next: Option<i64>, wake_cron: &str) -> BotRow {
        BotRow {
            bot_id: "bot-1".into(),
            name: "b".into(),
            enabled: true,
            wake_text: "w".into(),
            wake_cron: wake_cron.into(),
            next_wake_at: next,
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

    #[test]
    fn advance_one_shot_clears_schedule() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        db.upsert_bot(&bot(Some(now), "")).unwrap();
        let next = advance_schedule(&db, &cfg(), &bot(Some(now), ""), now).unwrap();
        assert_eq!(next, None);
        assert_eq!(db.get_bot("bot-1").unwrap().unwrap().next_wake_at, None);
    }

    #[test]
    fn advance_cron_moves_to_next_minute() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        let b = bot(Some(now), r#"[{"id":"m","expr":"* * * * *"}]"#);
        db.upsert_bot(&b).unwrap();
        let next = advance_schedule(&db, &cfg(), &b, now).unwrap();
        assert_eq!(next, Some(now + 60));
    }

    #[test]
    fn select_wake_prefers_sleep_then_retry_then_schedule() {
        let now = 1_797_814_800;
        let mut b = bot(Some(now - 10), "");
        b.retry_count = 1;
        b.next_retry_at = Some(now - 5);
        b.sleep_until = Some(now - 1);
        b.sleep_text = "sleep".into();
        let pick = select_wake(&b, now).expect("due");
        assert_eq!(pick.kind, WakeKind::Sleep);
        assert_eq!(pick.scheduled_at, now - 1);
        assert_eq!(pick.attempt, 2);

        b.sleep_until = Some(now + 100);
        let pick = select_wake(&b, now).expect("retry due");
        assert_eq!(pick.kind, WakeKind::Retry);
        assert_eq!(pick.scheduled_at, now - 5);
        assert_eq!(pick.attempt, 2);

        b.next_retry_at = None;
        b.retry_count = 0;
        let pick = select_wake(&b, now).expect("schedule due");
        assert_eq!(pick.kind, WakeKind::Scheduled);
        assert_eq!(pick.scheduled_at, now - 10);
        assert_eq!(pick.attempt, 1);

        // 睡眠未到、重试在等待：不得触发已过期的普通计划。
        let mut pending = bot(Some(now - 10), "");
        pending.retry_count = 1;
        pending.next_retry_at = Some(now + 30);
        pending.sleep_until = Some(now + 60);
        assert!(select_wake(&pending, now).is_none());

        // 睡眠未到但重试已到：重试优先于普通计划。
        pending.next_retry_at = Some(now);
        let pick = select_wake(&pending, now).expect("retry");
        assert_eq!(pick.kind, WakeKind::Retry);

        // 睡眠未到、无重试、计划未到：都不跑。
        let mut future = bot(Some(now + 60), "");
        future.sleep_until = Some(now + 120);
        assert!(select_wake(&future, now).is_none());

        // enabled=0 一律不跑。
        let mut disabled = bot(Some(now - 1), "");
        disabled.enabled = false;
        assert!(select_wake(&disabled, now).is_none());
    }

    #[test]
    fn backoff_is_exponential_and_capped() {
        assert_eq!(backoff_delay_sec(60, 1), 60);
        assert_eq!(backoff_delay_sec(60, 2), 120);
        assert_eq!(backoff_delay_sec(60, 3), 240);
        assert_eq!(backoff_delay_sec(60, 7), 3600);
        assert_eq!(backoff_delay_sec(60, 20), 3600);
        // 范围 clamp：base < 10 → 10；base > 3600 → 3600。
        assert_eq!(backoff_delay_sec(1, 1), 10);
        assert_eq!(backoff_delay_sec(99999, 1), 3600);
    }

    fn temp_db_path(tag: &str) -> String {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir()
            .join(format!("autobot-v2-lock-{tag}-{nanos}.sqlite"))
            .to_string_lossy()
            .to_string()
    }

    #[test]
    fn lock_is_exclusive_within_process() {
        let db_path = temp_db_path("excl");
        let first = LockGuard::acquire(&db_path).expect("first lock");
        assert!(first.path().to_string_lossy().ends_with(".lock"));
        // 同一进程第二次取锁必须失败（Unix flock 按 open file description、Windows LockFileEx
        // 按句柄，都不是「同进程可重入」），错误文案给中文下一步。
        let second = LockGuard::acquire(&db_path);
        assert!(second.is_err(), "second acquire must fail");
        let msg = second.err().unwrap().to_string();
        assert!(msg.contains("另一个 v2 daemon"), "msg={msg}");
        drop(first);
        // 释放后可再次获取（Drop 不删文件；Windows 上残留 .lock 不应阻塞）。
        let third = LockGuard::acquire(&db_path).expect("re-acquire after drop");
        drop(third);
        let _ = std::fs::remove_file(Path::new(&db_path).with_extension("lock"));
    }

    #[test]
    fn stale_lock_file_does_not_block_acquire() {
        let db_path = temp_db_path("stale");
        let lock_path = Path::new(&db_path).with_extension("lock");
        // 模拟崩溃残留：文件存在但没有进程持有锁。
        std::fs::write(&lock_path, b"stale").expect("write stale lock");
        let guard = LockGuard::acquire(&db_path).expect("acquire over stale file");
        assert!(guard.path().exists());
        drop(guard);
        let _ = std::fs::remove_file(&lock_path);
    }
}
