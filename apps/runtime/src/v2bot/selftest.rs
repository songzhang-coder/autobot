//! `--v2-selftest`：一次性端到端自检（临时库或配置里的 dbPath）。
//!
//! 流程：造一个立即到期的 bot → 本地调度跑一轮 → 输出 JSON 摘要。
//! 不启动调度循环、不连接网关；模型端点由 `v2bot.llm.baseUrl` 或 `OPENAI_BASE_URL` 指定。

use std::path::Path;

use serde_json::json;

use super::config::{V2BotConfig, DEFAULT_DB_PATH};
use super::db::{BotRow, Db};
use super::{now_secs, scheduler, V2Error, V2Result};

#[derive(Debug, Clone)]
pub struct SelfTestReport {
    pub ok: bool,
    pub db_path: String,
    pub bot_id: String,
    pub session_id: String,
    pub messages: i64,
    pub outbox: i64,
    pub wake_runs: i64,
    pub next_wake_at: Option<i64>,
    pub model: String,
    pub rounds: usize,
    pub tool_calls: usize,
    /// 待投递 outbox 条数（M2.6）。
    pub outbox_pending: i64,
    /// 最近一次 wake_run 的状态（M2.6；无记录为 None）。
    pub last_wake_status: Option<String>,
}

impl SelfTestReport {
    pub fn to_json(&self) -> String {
        serde_json::to_string(&json!({
            "ok": self.ok,
            "dbPath": self.db_path,
            "botId": self.bot_id,
            "sessionId": self.session_id,
            "messages": self.messages,
            "outbox": self.outbox,
            "wakeRuns": self.wake_runs,
            "nextWakeAt": self.next_wake_at,
            "model": self.model,
            "rounds": self.rounds,
            "toolCalls": self.tool_calls,
            "outboxPending": self.outbox_pending,
            "lastWakeStatus": self.last_wake_status,
        }))
        .unwrap_or_else(|_| "{\"ok\":false}".to_string())
    }
}

pub fn run(config_path: Option<&Path>) -> V2Result<SelfTestReport> {
    let path = config_path
        .ok_or_else(|| V2Error::Config("--v2-selftest requires --config PATH".into()))?;
    let cfg = V2BotConfig::load_from_file(path, true)?
        .ok_or_else(|| V2Error::Config(format!("{} has no v2bot block", path.display())))?;
    if !cfg.enabled {
        return Err(V2Error::Config("v2bot.enabled is false".into()));
    }

    let temp_db = if cfg.db_path_explicit && cfg.db_path != DEFAULT_DB_PATH {
        None
    } else {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        Some(
            std::env::temp_dir()
                .join(format!(
                    "autobot-v2-selftest-{}-{nanos}.sqlite",
                    std::process::id()
                ))
                .to_string_lossy()
                .to_string(),
        )
    };
    let db_path = temp_db.clone().unwrap_or_else(|| cfg.db_path.clone());

    if cfg.log_json {
        scheduler::set_log_json(true);
    }
    let now = now_secs();
    let report = {
        let db = Db::open(&db_path)?;
        scheduler::recover_on_start(&db, now)?;
        let bot_id = "selftest";
        let bot = BotRow {
            bot_id: bot_id.to_string(),
            name: "selftest bot".into(),
            enabled: true,
            wake_text: "selftest wake".into(),
            wake_cron: String::new(),
            next_wake_at: Some(now),
            model: String::new(),
            config_version: 0,
            updated_at: now,
            source: "local".into(),
            sleep_until: None,
            sleep_text: String::new(),
            next_retry_at: None,
            retry_count: 0,
            last_wake_at: None,
            owner_node_id: String::new(),
            lease_expires_at: None,
            lease_sec: 0,
        };
        db.upsert_bot(&bot)?;
        let run = scheduler::run_due_wakes_once(&db, &cfg, now)?;
        let counts = db.counts()?;
        let session_id = db.latest_session(bot_id)?.unwrap_or_default();
        let next_wake_at = db.get_bot(bot_id)?.and_then(|b| b.next_wake_at);
        let outbox_pending = db.outbox_summary()?.pending;
        let last_wake_status = db.latest_wake_runs(1)?.into_iter().next().map(|r| r.status);
        SelfTestReport {
            ok: run.ran == 1 && counts.messages >= 2,
            db_path: db_path.clone(),
            bot_id: bot_id.to_string(),
            session_id,
            messages: counts.messages,
            outbox: counts.outbox,
            wake_runs: counts.wake_runs,
            next_wake_at,
            model: cfg.llm.model.clone(),
            rounds: run.rounds_total,
            tool_calls: run.tool_calls_total,
            outbox_pending,
            last_wake_status,
        }
    };

    if let Some(tmp) = temp_db {
        let _ = std::fs::remove_file(&tmp);
        let _ = std::fs::remove_file(format!("{tmp}-wal"));
        let _ = std::fs::remove_file(format!("{tmp}-shm"));
    }
    Ok(report)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn missing_config_path_is_an_error() {
        let err = run(None).unwrap_err();
        assert!(err.to_string().contains("--config"));
    }

    #[test]
    fn report_json_has_expected_keys() {
        let report = SelfTestReport {
            ok: true,
            db_path: "/tmp/x.sqlite".into(),
            bot_id: "selftest".into(),
            session_id: "s1".into(),
            messages: 2,
            outbox: 3,
            wake_runs: 1,
            next_wake_at: None,
            model: "m".into(),
            rounds: 0,
            tool_calls: 0,
            outbox_pending: 3,
            last_wake_status: Some("ok".into()),
        };
        let json = report.to_json();
        for key in [
            "\"ok\":true",
            "\"messages\":2",
            "\"outbox\":3",
            "\"wakeRuns\":1",
            "\"outboxPending\":3",
            "\"lastWakeStatus\":\"ok\"",
        ] {
            assert!(json.contains(key), "{json}");
        }
    }
}
