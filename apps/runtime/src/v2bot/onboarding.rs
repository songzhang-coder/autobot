//! M2.1 首次引导与本地配置同步：
//! - `--v2-init`：生成不含密钥的配置模板；
//! - `--v2-check-config`：解析校验并输出脱敏摘要；
//! - `sync_bots_from_config`：把 `v2bot.bots[]` 同步到本地 SQLite（`source='local'`）；
//! - `--v2-daemon`：单进程锁 → 同步 → 恢复 → 前台调度循环。
//!
//! 不访问网络、不连接网关；密钥只从环境变量按配置名读取，不写入模板或日志。

use std::collections::HashMap;
use std::path::{Path, PathBuf};

use serde_json::{json, Value};

use super::config::{
    DaemonConfig, V2BotConfig, DEFAULT_API_KEY_ENV, DEFAULT_DB_PATH, DEFAULT_NODE_TOKEN_ENV,
    NODE_PROTOCOL_VERSION,
};
use super::context::ContextPolicy;
use super::cron::{self, CronEntry};
use super::db::{BotRow, Db};
use super::scheduler::{self, LockGuard};
use super::tools::ToolPolicy;
use super::{format_ts, now_secs, V2Error, V2Result};

pub const INIT_DEFAULT_BOT_ID: &str = "default";
pub const INIT_DEFAULT_MODEL: &str = "gpt-4o-mini";
pub const INIT_DEFAULT_BASE_URL: &str = "https://api.openai.com/v1";
pub const INIT_DEFAULT_WAKE_TEXT: &str = "定时唤醒：检查待办事项并简短汇报。";

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct SyncReport {
    pub inserted: usize,
    pub updated: usize,
    pub unchanged: usize,
    pub skipped_gateway: usize,
}

/// `--v2-check-config` 输出的 node 摘要（M3.2；只报 token 是否配置，绝不输出 token）。
#[derive(Debug, Clone)]
pub struct NodeCheck {
    pub configured: bool,
    pub enabled: bool,
    pub url: String,
    pub token_configured: bool,
    pub protocol_version: u8,
    pub heartbeat_sec: u64,
    pub features: Vec<String>,
}

#[derive(Debug, Clone)]
pub struct ConfigCheck {
    pub config_path: String,
    pub enabled: bool,
    pub db_path: String,
    pub workspace_root: String,
    pub bots: usize,
    pub cron_entries: usize,
    pub model: String,
    pub base_url: String,
    pub api_key_configured: bool,
    /// R15 / O6b：provider 失败回退顺序（只含 provider id，不含凭据）。
    pub provider_order: Vec<String>,
    pub tz_offset_minutes: i32,
    pub daemon: DaemonConfig,
    pub tools: ToolPolicy,
    pub context: ContextPolicy,
    pub memory_file: String,
    pub node: NodeCheck,
}

impl ConfigCheck {
    pub fn to_text(&self) -> String {
        let mut text = format!(
            "config={}\nenabled={}\ndbPath={}\nworkspaceRoot={}\nbots={} (cronEntries={})\nmodel={}\nbaseUrl={}\napiKey={}\nproviderOrder={}\ntzOffsetMinutes={}\ndaemon.pollSec={} catchUpMax={} retryMax={} retryBackoffSec={} concurrency={} turnBudgetSec={}\ntools.read=true write={} list={} stat={} maxWriteBytes={} maxListEntries={}\ntools.exec.enabled={} allow=[{}] timeoutSec={} maxOutputBytes={}\ncontext.maxChars={} toolResultChars={} memoryMaxChars={} titleMaxChars={} memoryFile={} mode={}",
            self.config_path,
            self.enabled,
            self.db_path,
            self.workspace_root,
            self.bots,
            self.cron_entries,
            self.model,
            self.base_url,
            if self.api_key_configured { "configured" } else { "missing" },
            if self.provider_order.is_empty() {
                "-".to_string()
            } else {
                self.provider_order.join(",")
            },
            self.tz_offset_minutes,
            self.daemon.poll_sec,
            self.daemon.catch_up_max,
            self.daemon.retry_max,
            self.daemon.retry_backoff_sec,
            self.daemon.concurrency,
            self.daemon.turn_budget_sec,
            self.tools.allow_write,
            self.tools.allow_list_dir,
            self.tools.allow_stat,
            self.tools.max_write_bytes,
            self.tools.max_list_entries,
            self.tools.exec.enabled,
            self.tools.exec.allow.join(","),
            self.tools.exec.timeout_sec,
            self.tools.exec.max_output_bytes,
            self.context.max_chars,
            self.context.tool_result_chars,
            self.context.memory_max_chars,
            self.context.title_max_chars,
            self.memory_file,
            if self.context.explicit { "charBudget" } else { "historyLimit" },
        );
        text.push_str(&format!(
            "\nnode: enabled={} configured={} url={} token={} protocolVersion={} heartbeatSec={} features={}",
            self.node.enabled,
            self.node.configured,
            if self.node.url.is_empty() {
                "-"
            } else {
                self.node.url.as_str()
            },
            if self.node.token_configured {
                "configured"
            } else {
                "missing"
            },
            self.node.protocol_version,
            self.node.heartbeat_sec,
            self.node.features.join(","),
        ));
        // O5d / R20：沙箱配置与探测摘要（只增行，不改既有行）。
        {
            let probe = super::sandbox::probe_host(&self.tools.exec);
            let decision = super::sandbox::resolve(&self.tools.exec, &probe);
            text.push_str(&format!(
                "\ntools.exec.sandbox.mode={} allowUnsafe={} dockerImage={} effective={} degraded={} refused={}",
                self.tools.exec.sandbox.mode.as_str(),
                self.tools.exec.sandbox.allow_unsafe,
                self.tools.exec.sandbox.docker_image,
                decision.effective.as_str(),
                decision.degraded,
                decision.refused,
            ));
            text.push_str(&format!(
                "\nsandbox.probe: bwrap={} landlock={} docker={}",
                probe.bwrap.detail, probe.landlock.detail, probe.docker.detail
            ));
            if self.tools.exec.enabled {
                if let Some(warn) = &decision.warning {
                    text.push_str(&format!("\nWARNING: {warn}"));
                } else if decision.effective.as_str() == "off" {
                    text.push_str(
                        "\nWARNING: tools.exec.enabled=true 且 tools.exec.sandbox.mode=off — exec 不是安全沙箱，当前在无沙箱状态运行：模型可直接读写宿主文件并访问网络；建议设 tools.exec.sandbox.mode=auto",
                    );
                } else {
                    text.push_str(
                        "\nNOTE: tools.exec.enabled=true — 命令限制在 allow 列表与 workspace 内，并在已配置的沙箱中执行",
                    );
                }
            }
        }
        // R32：工作区记忆文件只读摘要（只增行，不改既有行）。
        let append_enabled = self.tools.memory.enabled
            && self.tools.memory.write != super::tools::MemoryWritePolicy::Deny;
        match super::context::memory_file_status_in(
            &self.workspace_root,
            &self.memory_file,
            self.context.memory_max_chars,
        ) {
            Ok(st) => text.push_str(&format!(
                "\nmemory.file={} path={} exists={} bytes={} lines={} budgetChars={} truncated={} appendToolEnabled={} writePolicy={}",
                st.memory_file,
                st.path,
                st.exists,
                st.bytes,
                st.lines,
                st.budget_chars,
                st.truncated,
                append_enabled,
                self.tools.memory.write.as_str(),
            )),
            Err(err) => text.push_str(&format!(
                "\nmemory.file={} error={err} appendToolEnabled={} writePolicy={}",
                self.memory_file,
                append_enabled,
                self.tools.memory.write.as_str(),
            )),
        }
        text
    }
}

/// 把配置里的 cron 数组编码为 `bots.wake_cron` 的 JSON 字符串（空数组为 ""）。
pub fn encode_wake_cron(entries: &[CronEntry]) -> V2Result<String> {
    if entries.is_empty() {
        return Ok(String::new());
    }
    let array: Vec<Value> = entries
        .iter()
        .map(|e| {
            json!({
                "id": e.id,
                "expr": e.expr,
                "tz": e.tz,
                "text": e.text,
            })
        })
        .collect();
    Ok(serde_json::to_string(&array)?)
}

/// 生成不含密钥的配置模板；已存在且 `force=false` 时报错（CLI 退出码 2）。
pub fn init_config(
    path: &Path,
    bot_id: Option<&str>,
    model: Option<&str>,
    force: bool,
) -> V2Result<PathBuf> {
    if path.exists() && !force {
        return Err(V2Error::Config(format!(
            "{} already exists; pass --force to overwrite",
            path.display()
        )));
    }
    let bot_id = bot_id
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(INIT_DEFAULT_BOT_ID);
    super::config::validate_bot_id(bot_id)
        .map_err(|e| V2Error::Config(format!("--bot-id: {e}")))?;
    let model = model
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(INIT_DEFAULT_MODEL);
    let home = std::env::var("HOME")
        .or_else(|_| std::env::var("USERPROFILE"))
        .unwrap_or_else(|_| ".".to_string());
    let workspace_root = Path::new(&home).join("autobot-workspace");
    let template = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": DEFAULT_DB_PATH,
            "workspaceRoot": workspace_root.to_string_lossy(),
            "tzOffsetMinutes": 480,
            "historyLimit": 40,
            "toolRounds": 2,
            "daemon": {
                "pollSec": 15,
                "catchUpMax": 1,
                "retryMax": 2,
                "retryBackoffSec": 60
            },
            "context": {
                "maxChars": 24000,
                "toolResultChars": 4000,
                "memoryMaxChars": 4000,
                "titleMaxChars": 24
            },
            "memoryFile": "MEMORY.md",
            "logJson": false,
            "node": {
                "enabled": false,
                "url": "",
                "tokenEnv": DEFAULT_NODE_TOKEN_ENV,
                "tokenFile": "",
                "protocolVersion": NODE_PROTOCOL_VERSION,
                "features": ["bot.host", "provider.push", "session.sync"],
                "heartbeatSec": 20,
                "reconnectMinMs": 1000,
                "reconnectMaxMs": 60000
            },
            "bots": [{
                "botId": bot_id,
                "name": "常驻助手",
                "enabled": true,
                "model": model,
                "wakeText": INIT_DEFAULT_WAKE_TEXT,
                "wakeOnce": false,
                "wakeCron": [{
                    "id": "daily",
                    "expr": "0 9 * * *",
                    "tz": "Asia/Shanghai",
                    "text": "每日唤醒"
                }]
            }],
            "llm": {
                "baseUrl": INIT_DEFAULT_BASE_URL,
                "apiKeyEnv": DEFAULT_API_KEY_ENV,
                "model": model,
                "timeoutSec": 60,
                "providerOrder": []
            }
        }
    });
    if let Some(parent) = path.parent() {
        if !parent.as_os_str().is_empty() {
            std::fs::create_dir_all(parent)?;
        }
    }
    let text = serde_json::to_string_pretty(&template)?;
    std::fs::write(path, text)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = std::fs::set_permissions(path, std::fs::Permissions::from_mode(0o600));
    }
    Ok(path.to_path_buf())
}

/// 解析并校验配置，返回脱敏摘要（不含 apiKey 值）。
pub fn check_config(path: &Path) -> V2Result<ConfigCheck> {
    let cfg = V2BotConfig::load_from_file_lenient(path, false)?
        .ok_or_else(|| V2Error::Config(format!("{} has no v2bot block", path.display())))?;
    Ok(ConfigCheck {
        config_path: path.display().to_string(),
        enabled: cfg.enabled,
        db_path: cfg.db_path.clone(),
        workspace_root: cfg.workspace_root.clone(),
        bots: cfg.bots.len(),
        cron_entries: cfg.bots.iter().map(|b| b.wake_cron.len()).sum(),
        model: cfg.llm.model.clone(),
        base_url: cfg.llm.base_url.clone(),
        api_key_configured: !cfg.llm.api_key.is_empty(),
        provider_order: cfg.llm.provider_order.clone(),
        tz_offset_minutes: cfg.tz_offset_minutes,
        daemon: cfg.daemon.clone(),
        tools: cfg.tools.clone(),
        context: cfg.context.clone(),
        memory_file: cfg.memory_file.clone(),
        node: NodeCheck {
            configured: !cfg.node.url.is_empty(),
            enabled: cfg.node.enabled,
            url: cfg.node.url.clone(),
            token_configured: cfg.node.read_token().ok().flatten().is_some(),
            protocol_version: cfg.node.protocol_version,
            heartbeat_sec: cfg.node.heartbeat_sec,
            features: cfg.node.features.clone(),
        },
    })
}

/// 同步配置里的 bots 到本地库：只 upsert `source='local'`，不覆盖 `gateway` 行、不删行。
pub fn sync_bots_from_config(
    db: &Db,
    cfg: &V2BotConfig,
    now: i64,
    config_path: Option<&Path>,
) -> V2Result<SyncReport> {
    let existing: HashMap<String, BotRow> = db
        .list_bots()?
        .into_iter()
        .map(|b| (b.bot_id.clone(), b))
        .collect();
    let mut report = SyncReport::default();
    for bot in &cfg.bots {
        if let Some(prev) = existing.get(&bot.bot_id) {
            if prev.source == "gateway" {
                eprintln!(
                    "ts={} phase=config-skip bot={} reason=source-gateway",
                    format_ts(now),
                    bot.bot_id
                );
                report.skipped_gateway += 1;
                continue;
            }
        }
        let cron_json = encode_wake_cron(&bot.wake_cron)?;
        let prev = existing.get(&bot.bot_id);
        let changed = match prev {
            None => true,
            Some(p) => {
                p.name != bot.name
                    || p.enabled != bot.enabled
                    || p.wake_text != bot.wake_text
                    || p.wake_cron != cron_json
                    || p.model != bot.model
                    || p.source != "local"
            }
        };
        let next_wake_at = match prev {
            None => {
                if bot.wake_once {
                    Some(now)
                } else if !bot.wake_cron.is_empty() {
                    cron::next_due(&bot.wake_cron, now, cfg.tz_offset_minutes)
                } else {
                    None
                }
            }
            Some(p) => {
                if p.next_wake_at.is_some() {
                    p.next_wake_at
                } else if bot.wake_once && changed {
                    // 配置刚改过且要求立即跑一次：重新排期。
                    Some(now)
                } else if !bot.wake_once && !bot.wake_cron.is_empty() {
                    cron::next_due(&bot.wake_cron, now, cfg.tz_offset_minutes)
                } else {
                    None
                }
            }
        };
        let config_version = match prev {
            None => 1,
            Some(p) => {
                if changed {
                    p.config_version + 1
                } else {
                    p.config_version
                }
            }
        };
        let updated_at = match prev {
            None => now,
            Some(p) if changed || p.next_wake_at != next_wake_at => now,
            Some(p) => p.updated_at,
        };
        let row = BotRow {
            bot_id: bot.bot_id.clone(),
            name: bot.name.clone(),
            enabled: bot.enabled,
            wake_text: bot.wake_text.clone(),
            wake_cron: cron_json,
            next_wake_at,
            model: bot.model.clone(),
            config_version,
            updated_at,
            source: "local".to_string(),
            sleep_until: prev.and_then(|p| p.sleep_until),
            sleep_text: prev.map(|p| p.sleep_text.clone()).unwrap_or_default(),
            next_retry_at: prev.and_then(|p| p.next_retry_at),
            retry_count: prev.map(|p| p.retry_count).unwrap_or(0),
            last_wake_at: prev.and_then(|p| p.last_wake_at),
            owner_node_id: prev.map(|p| p.owner_node_id.clone()).unwrap_or_default(),
            lease_expires_at: prev.and_then(|p| p.lease_expires_at),
            lease_sec: prev.map(|p| p.lease_sec).unwrap_or(0),
        };
        db.upsert_bot(&row)?;
        match prev {
            None => report.inserted += 1,
            Some(_) if changed => report.updated += 1,
            Some(_) => report.unchanged += 1,
        }
    }
    if let Some(path) = config_path {
        db.set_meta("config_file", &path.display().to_string())?;
        db.set_meta("config_loaded_at", &now.to_string())?;
    }
    Ok(report)
}

/// `--v2-daemon`：锁 → 打开库 → 同步配置 bots → 恢复孤儿 → 前台循环。
pub fn run_daemon(config_path: &Path) -> V2Result<()> {
    let cfg = V2BotConfig::load_from_file(config_path, false)?
        .ok_or_else(|| V2Error::Config(format!("{} has no v2bot block", config_path.display())))?;
    if !cfg.enabled {
        return Err(V2Error::Config("v2bot.enabled is false".into()));
    }
    if cfg.log_json {
        scheduler::set_log_json(true);
    }
    // 先取锁再写库，避免两个 daemon 同时同步。
    let _lock = LockGuard::acquire(&cfg.db_path)?;
    let db = Db::open(&cfg.db_path)?;
    let now = now_secs();
    let report = sync_bots_from_config(&db, &cfg, now, Some(config_path))?;
    eprintln!(
        "ts={} phase=config bots_inserted={} bots_updated={} bots_unchanged={} skipped_gateway={}",
        format_ts(now),
        report.inserted,
        report.updated,
        report.unchanged,
        report.skipped_gateway
    );
    let recovered = scheduler::recover_on_start(&db, now)?;
    if recovered > 0 {
        eprintln!("ts={} phase=recover orphans={recovered}", format_ts(now));
    }
    scheduler::run_forever(&db, &cfg)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::v2bot::config::BotConfig;

    fn test_cfg(bots: Vec<BotConfig>) -> V2BotConfig {
        V2BotConfig {
            enabled: true,
            db_path: ":memory:".into(),
            db_path_explicit: false,
            workspace_root: "/tmp".into(),
            tz_offset_minutes: 480,
            history_limit: 40,
            tool_rounds: 2,
            daemon: DaemonConfig::default(),
            outbox: super::super::outbox::OutboxConfig::default(),
            budget: super::super::config::BudgetPolicy::default(),
            pricing: super::super::config::PricingConfig::default(),
            tools: super::super::tools::ToolPolicy::new("/tmp"),
            context: super::super::context::ContextPolicy::default(),
            memory_file: "MEMORY.md".into(),
            log_json: false,
            key_rotation_grace_sec: 3600,
            node: crate::v2bot::config::NodeConfig::default(),
            bots,
            llm: super::super::config::LlmConfig {
                base_url: "https://x/v1".into(),
                api_key: "k".into(),
                model: "m".into(),
                timeout_sec: 60,
                provider_order: Vec::new(),
            },
        }
    }

    fn bot_cfg(bot_id: &str, wake_once: bool, cron: Vec<CronEntry>) -> BotConfig {
        BotConfig {
            bot_id: bot_id.into(),
            name: format!("name-{bot_id}"),
            enabled: true,
            model: String::new(),
            wake_text: "wake".into(),
            wake_once,
            wake_cron: cron,
        }
    }

    #[test]
    fn encode_wake_cron_roundtrips() {
        let entries = vec![CronEntry {
            id: "m".into(),
            expr: "0 9 * * *".into(),
            tz: "Asia/Shanghai".into(),
            text: "早".into(),
        }];
        let raw = encode_wake_cron(&entries).unwrap();
        assert!(raw.contains("\"expr\":\"0 9 * * *\""));
        let parsed = cron::parse_wake_cron(&raw);
        assert_eq!(parsed.len(), 1);
        assert_eq!(parsed[0].id, "m");
        assert_eq!(encode_wake_cron(&[]).unwrap(), "");
    }

    #[test]
    fn sync_inserts_then_updates_and_increments_config_version() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        let mut cfg = test_cfg(vec![bot_cfg("b1", true, vec![])]);
        let r1 = sync_bots_from_config(&db, &cfg, now, Some(Path::new("/tmp/c.json"))).unwrap();
        assert_eq!(r1.inserted, 1);
        let first = db.get_bot("b1").unwrap().unwrap();
        assert_eq!(first.source, "local");
        assert_eq!(first.config_version, 1);
        assert_eq!(first.next_wake_at, Some(now));
        let r2 = sync_bots_from_config(&db, &cfg, now + 1, None).unwrap();
        assert_eq!(r2.unchanged, 1);
        assert_eq!(db.get_bot("b1").unwrap().unwrap().config_version, 1);

        cfg.bots[0].name = "renamed".into();
        let r3 = sync_bots_from_config(&db, &cfg, now + 2, None).unwrap();
        assert_eq!(r3.updated, 1);
        let third = db.get_bot("b1").unwrap().unwrap();
        assert_eq!(third.name, "renamed");
        assert_eq!(third.config_version, 2);
        assert_eq!(
            db.meta_value("config_file").unwrap().as_deref(),
            Some("/tmp/c.json")
        );
    }

    #[test]
    fn sync_never_overwrites_gateway_bot() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        let mut gw = BotRow {
            bot_id: "gw".into(),
            name: "gateway row".into(),
            enabled: true,
            wake_text: "gw".into(),
            wake_cron: String::new(),
            next_wake_at: None,
            model: String::new(),
            config_version: 9,
            updated_at: 1,
            source: "gateway".into(),
            sleep_until: None,
            sleep_text: String::new(),
            next_retry_at: None,
            retry_count: 0,
            last_wake_at: None,
            owner_node_id: "rt-node-a".into(),
            lease_expires_at: Some(now + 90),
            lease_sec: 90,
        };
        db.upsert_bot(&gw).unwrap();
        let cfg = test_cfg(vec![bot_cfg("gw", true, vec![])]);
        let report = sync_bots_from_config(&db, &cfg, now, None).unwrap();
        assert_eq!(report.skipped_gateway, 1);
        gw = db.get_bot("gw").unwrap().unwrap();
        assert_eq!(gw.name, "gateway row");
        assert_eq!(gw.source, "gateway");
        assert_eq!(gw.config_version, 9);
    }

    #[test]
    fn sync_computes_next_cron_for_new_bot() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_799; // 2026-12-21T00:59:59Z
        let entries = vec![CronEntry {
            id: "m".into(),
            expr: "0 9 * * *".into(),
            tz: "Asia/Shanghai".into(),
            text: "".into(),
        }];
        let cfg = test_cfg(vec![bot_cfg("cron-bot", false, entries)]);
        let report = sync_bots_from_config(&db, &cfg, now, None).unwrap();
        assert_eq!(report.inserted, 1);
        assert_eq!(
            db.get_bot("cron-bot").unwrap().unwrap().next_wake_at,
            Some(1_797_814_800)
        );
    }

    #[test]
    fn sync_keeps_existing_schedule_on_restart() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        let cfg = test_cfg(vec![bot_cfg("b1", true, vec![])]);
        sync_bots_from_config(&db, &cfg, now, None).unwrap();
        // 模拟已跑完一次性唤醒。
        db.set_next_wake("b1", None, now + 5).unwrap();
        let r = sync_bots_from_config(&db, &cfg, now + 10, None).unwrap();
        assert_eq!(r.unchanged, 1);
        assert_eq!(db.get_bot("b1").unwrap().unwrap().next_wake_at, None);
    }

    #[test]
    fn init_writes_template_without_secret_and_refuses_overwrite() {
        let dir = std::env::temp_dir().join(format!("autobot-v2-init-test-{}", std::process::id()));
        let path = dir.join("runtime.json");
        let _ = std::fs::remove_dir_all(&dir);
        let written = init_config(&path, Some("demo"), Some("m1"), false).unwrap();
        assert_eq!(written, path);
        let raw = std::fs::read_to_string(&path).unwrap();
        let v: Value = serde_json::from_str(&raw).unwrap();
        assert_eq!(v["v2bot"]["bots"][0]["botId"], "demo");
        assert!(v["v2bot"]["llm"].get("apiKey").is_none());
        assert!(init_config(&path, None, None, false).is_err());
        assert!(init_config(&path, None, None, true).is_ok());
        let _ = std::fs::remove_dir_all(&dir);
    }
}
