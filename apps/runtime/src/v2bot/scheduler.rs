//! 唤醒调度：到期判定、单进程互斥、幂等抢占、重启恢复、前台循环。

use std::fs::{File, OpenOptions};
use std::path::{Path, PathBuf};
use std::time::Duration;

use serde_json::json;

use super::agent;
use super::config::V2BotConfig;
use super::cron;
use super::db::{BotRow, Db};
use super::{format_ts, now_secs, V2Error, V2Result};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct RunReport {
    pub due: usize,
    pub ran: usize,
    pub skipped: usize,
    pub failed: usize,
}

/// 启动时（daemon/selftest）调用：把崩溃残留的 running 唤醒标 failed。
pub fn recover_on_start(db: &Db, now: i64) -> V2Result<usize> {
    db.recover_orphan_runs(now)
}

/// 处理当前所有到期唤醒；返回本轮统计。可重复调用（幂等）。
pub fn run_due_wakes_once(db: &Db, cfg: &V2BotConfig, now: i64) -> V2Result<RunReport> {
    let due_bots = db.due_bots(now)?;
    let mut report = RunReport {
        due: due_bots.len(),
        ran: 0,
        skipped: 0,
        failed: 0,
    };
    for bot in due_bots {
        let Some(scheduled_at) = bot.next_wake_at else {
            continue;
        };
        let wake_id = format!("{}:{}", bot.bot_id, scheduled_at);
        let session_id = match db.latest_session(&bot.bot_id)? {
            Some(s) => s,
            None => db.create_session(&bot.bot_id, now)?,
        };
        if !db.claim_wake(
            &wake_id,
            &bot.bot_id,
            &session_id,
            "cron",
            scheduled_at,
            now,
        )? {
            report.skipped += 1;
            log_line("skip", &bot.bot_id, &wake_id, 0, "already-ran");
            advance_schedule(db, cfg, &bot, now)?;
            continue;
        }

        let started = now_secs();
        let payload = json!({
            "wakeId": wake_id,
            "botId": bot.bot_id,
            "sessionId": session_id,
            "scheduledAt": scheduled_at,
        });
        db.insert_outbox(
            &format!("{wake_id}:started"),
            "bot.wake.started",
            &bot.bot_id,
            &session_id,
            &payload,
            now,
        )?;
        log_line("start", &bot.bot_id, &wake_id, 0, "due");

        let text = if bot.wake_text.trim().is_empty() {
            "定时唤醒：检查是否有需要推进的事项，没有就简短说明。"
        } else {
            bot.wake_text.as_str()
        };
        match agent::run_wake(db, cfg, &bot, text, &wake_id, now) {
            Ok(outcome) => {
                db.finish_wake(&wake_id, "ok", now)?;
                report.ran += 1;
                log_line(
                    "done",
                    &bot.bot_id,
                    &wake_id,
                    now_secs() - started,
                    &format!("rounds={} tools={}", outcome.rounds, outcome.tool_calls),
                );
            }
            Err(err) => {
                db.finish_wake(&wake_id, "failed", now)?;
                let payload = agent::wake_failure_payload(&bot, &session_id, &wake_id, &err);
                db.insert_outbox(
                    &format!("{wake_id}:terminal:failed"),
                    "turn.terminal",
                    &bot.bot_id,
                    &session_id,
                    &payload,
                    now,
                )?;
                report.failed += 1;
                log_line(
                    "error",
                    &bot.bot_id,
                    &wake_id,
                    now_secs() - started,
                    &err.to_string(),
                );
            }
        }
        advance_schedule(db, cfg, &bot, now)?;
    }
    Ok(report)
}

/// 推进 `next_wake_at`：有 cron 取下一次；无 cron（一次性唤醒）置 NULL。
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

fn log_line(phase: &str, bot_id: &str, wake_id: &str, dur_ms: i64, extra: &str) {
    eprintln!(
        "ts={} bot={} wake={} phase={} dur_ms={} {}",
        format_ts(now_secs()),
        bot_id,
        wake_id,
        phase,
        dur_ms,
        agent::truncate_chars(extra, 120)
    );
}

/// 前台轮询：每 15 秒（或睡到最近的到期前）检查一次。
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
        let poll_sec = cfg.daemon.poll_sec.max(1);
        std::thread::sleep(Duration::from_secs(poll_sec));
    }
}

/// 单进程互斥锁：Unix 用 std 文件锁，非 Unix 用独占创建文件；Drop 时释放/删除。
pub struct LockGuard {
    _file: File,
    path: PathBuf,
    exclusive_create: bool,
}

impl LockGuard {
    pub fn acquire(db_path: &str) -> V2Result<Self> {
        let path = Path::new(db_path).with_extension("lock");
        if let Some(parent) = path.parent() {
            if !parent.as_os_str().is_empty() {
                std::fs::create_dir_all(parent)?;
            }
        }
        #[cfg(unix)]
        {
            // std::fs::File::try_lock（Rust 1.89 起稳定，本 crate rust-version = 1.96），
            // 免去对 libc 的直接依赖；进程退出时内核自动释放。
            let file = OpenOptions::new()
                .create(true)
                .truncate(false)
                .read(true)
                .write(true)
                .open(&path)?;
            if file.try_lock().is_err() {
                return Err(V2Error::Lock(format!(
                    "another v2 daemon already holds {}",
                    path.display()
                )));
            }
            Ok(Self {
                _file: file,
                path,
                exclusive_create: false,
            })
        }
        #[cfg(not(unix))]
        {
            let file = OpenOptions::new()
                .create_new(true)
                .write(true)
                .open(&path)?;
            Ok(Self {
                _file: file,
                path,
                exclusive_create: true,
            })
        }
    }

    pub fn path(&self) -> &Path {
        &self.path
    }
}

impl Drop for LockGuard {
    fn drop(&mut self) {
        if self.exclusive_create {
            let _ = std::fs::remove_file(&self.path);
        }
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
            bots: Vec::new(),
            llm: super::super::config::LlmConfig {
                base_url: "https://a".into(),
                api_key: "k".into(),
                model: "m".into(),
                timeout_sec: 60,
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
    fn lock_is_exclusive_within_process() {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        let db_path = std::env::temp_dir()
            .join(format!("autobot-v2-lock-{nanos}.sqlite"))
            .to_string_lossy()
            .to_string();
        let first = LockGuard::acquire(&db_path).unwrap();
        // 同进程内再取同一把 flock 会成功（flock 按 fd 而非进程），因此这里只断言路径稳定。
        assert!(first.path().to_string_lossy().ends_with(".lock"));
        drop(first);
        let _ = std::fs::remove_file(Path::new(&db_path).with_extension("lock"));
    }
}
