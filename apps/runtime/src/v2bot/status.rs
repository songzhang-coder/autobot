//! M2.6 可观测性/诊断：`--v2-status` 只读运行态摘要与 `--v2-doctor` 离线自检。
//!
//! 约束：
//! - 不启动调度、不取锁、不写 DB（只读连接 `SQLITE_OPEN_READ_ONLY`）；
//! - 不实际调用模型；`--v2-doctor` 只跑 `curl --version` 与临时文件探测；
//! - 输出只包含 `apiKeyConfigured` 布尔，**绝不输出** `apiKey`/token/`sk-`/`enc:v1:`。

use std::path::Path;

use serde_json::{json, Value};

use super::config::V2BotConfig;
use super::db::{self, BotRow, Db, OutboxCounts, WakeRunRow};
use super::memory::{self, MemoryLayerStats};
#[cfg(feature = "v2-node")]
use super::node::tls::{cert_expiry, normalize_mode, TLS_MODE_OFF, TLS_MODE_REQUIRED};
use super::{format_ts, V2Error, V2Result};

/// `recentWakeRuns` 最多返回条数。
pub const RECENT_WAKE_RUNS_LIMIT: usize = 10;

#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct StatusCounts {
    pub sessions: i64,
    pub messages: i64,
    pub outbox: i64,
    pub wake_runs: i64,
    pub bots: i64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct StatusBot {
    pub bot_id: String,
    pub name: String,
    pub enabled: bool,
    pub source: String,
    pub next_wake_at: Option<i64>,
    pub next_retry_at: Option<i64>,
    pub retry_count: i64,
    pub sleep_until: Option<i64>,
    pub last_wake_at: Option<i64>,
}

impl StatusBot {
    fn from_row(b: &BotRow) -> Self {
        Self {
            bot_id: b.bot_id.clone(),
            name: b.name.clone(),
            enabled: b.enabled,
            source: b.source.clone(),
            next_wake_at: b.next_wake_at,
            next_retry_at: b.next_retry_at,
            retry_count: b.retry_count,
            sleep_until: b.sleep_until,
            last_wake_at: b.last_wake_at,
        }
    }
}

/// v2-node 客户端摘要（M3.2；只读配置与 token 是否存在，不含 token 明文）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct NodeStatus {
    pub configured: bool,
    pub enabled: bool,
    pub url: String,
    pub node_id: Option<String>,
    pub token_configured: bool,
    pub heartbeat_sec: u64,
    pub protocol_version: u8,
}

impl NodeStatus {
    pub fn from_config(cfg: &V2BotConfig) -> Self {
        Self {
            configured: !cfg.node.url.is_empty(),
            enabled: cfg.node.enabled,
            url: cfg.node.url.clone(),
            node_id: crate::device_id::compute_device_id().ok(),
            token_configured: cfg.node.read_token().ok().flatten().is_some(),
            heartbeat_sec: cfg.node.heartbeat_sec,
            protocol_version: cfg.node.protocol_version,
        }
    }
}

/// R8：`--v2-status` / `--v2-memory stats` 的只读记忆摘要（预算/分层计数；不含正文）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct MemoryStatus {
    pub budget_chars: usize,
    pub profile_max_chars: usize,
    pub projects_max_chars: usize,
    pub episodic_max_chars: usize,
    pub projects_top_k: usize,
    pub episodic_top_k: usize,
    pub tools_enabled: bool,
    pub write_policy: String,
    pub layers: MemoryLayerStats,
}

impl MemoryStatus {
    /// 从配置构造（layers 先置零；有 DB 时由 `collect_status` 填充）。
    pub fn from_config(cfg: &V2BotConfig) -> Self {
        Self {
            budget_chars: cfg.context.memory_max_chars,
            profile_max_chars: cfg.context.memory_profile_max_chars,
            projects_max_chars: cfg.context.memory_projects_max_chars,
            episodic_max_chars: cfg.context.memory_episodic_max_chars,
            projects_top_k: cfg.context.memory_projects_top_k,
            episodic_top_k: cfg.context.memory_episodic_top_k,
            tools_enabled: cfg.tools.memory.enabled,
            write_policy: cfg.tools.memory.write.as_str().to_string(),
            layers: MemoryLayerStats::default(),
        }
    }

    /// `stats` / `StatusReport::to_value` 共用的 JSON 形状（只新增键，不改既有键）。
    pub fn to_value(&self) -> Value {
        json!({
            "budgetChars": self.budget_chars,
            "profileMaxChars": self.profile_max_chars,
            "projectsMaxChars": self.projects_max_chars,
            "episodicMaxChars": self.episodic_max_chars,
            "projectsTopK": self.projects_top_k,
            "episodicTopK": self.episodic_top_k,
            "toolsEnabled": self.tools_enabled,
            "writePolicy": self.write_policy,
            "layers": {
                "profile": self.layers.profile,
                "projects": self.layers.projects,
                "episodic": self.layers.episodic,
            },
            "total": self.layers.total,
            "totalChars": self.layers.total_chars,
        })
    }
}

/// O5d / R20：exec 沙箱状态摘要（探测结果 + 裁决；供 `--v2-status` 新键 `execSandbox`）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ExecSandboxStatus {
    pub decision: super::sandbox::SandboxDecision,
    pub probe: super::sandbox::SandboxProbe,
    pub allow_unsafe: bool,
    pub docker_image: String,
}

impl ExecSandboxStatus {
    pub fn from_config(cfg: &V2BotConfig) -> Self {
        let probe = super::sandbox::probe_host(&cfg.tools.exec);
        let decision = super::sandbox::resolve(&cfg.tools.exec, &probe);
        Self {
            decision,
            probe,
            allow_unsafe: cfg.tools.exec.sandbox.allow_unsafe,
            docker_image: cfg.tools.exec.sandbox.docker_image.clone(),
        }
    }

    pub fn to_value(&self) -> Value {
        let mut value = self.decision.to_value();
        if let Some(obj) = value.as_object_mut() {
            obj.insert("allowUnsafe".into(), json!(self.allow_unsafe));
            obj.insert("dockerImage".into(), json!(self.docker_image));
            obj.insert("probe".into(), self.probe.to_value());
        }
        value
    }

    pub fn to_text(&self) -> String {
        let mut line = format!(
            "execSandbox: mode={} effective={} degraded={} refused={} allowUnsafe={}",
            self.decision.requested.as_str(),
            self.decision.effective.as_str(),
            self.decision.degraded,
            self.decision.refused,
            self.allow_unsafe
        );
        if let Some(w) = &self.decision.warning {
            line.push_str(&format!("\n  warning: {w}"));
        }
        line
    }
}

/// `--v2-status` 的只读摘要（JSON 键见 `to_value`）。
#[derive(Debug, Clone)]
pub struct StatusReport {
    pub schema_version: i64,
    pub db_path: String,
    pub config_source: String,
    pub counts: StatusCounts,
    pub bots: Vec<StatusBot>,
    pub outbox: OutboxCounts,
    pub next_wake_at: Option<i64>,
    pub recent_wake_runs: Vec<WakeRunRow>,
    pub lock_present: bool,
    pub llm_base_url: String,
    pub llm_model: String,
    pub api_key_configured: bool,
    /// R15 / O6b：provider 失败回退顺序（`v2bot.llm.providerOrder`，只含 id）。
    pub llm_provider_order: Vec<String>,
    /// v2-node 配置摘要（M3.2）。
    pub node: Option<NodeStatus>,
    /// M3.4：本地 `providers` 表已启用的 provider id（只列 id，不含凭据/密文）。
    pub providers: Vec<String>,
    /// R8：记忆注入预算与分层计数摘要。
    pub memory: MemoryStatus,
    /// O5d / R20：exec 沙箱探测与裁决摘要（只增键）。
    pub exec_sandbox: ExecSandboxStatus,
    /// R25：daemon 并发 worker 数（默认 1）。
    pub daemon_concurrency: u32,
    /// R25：单轮墙钟预算秒数（0 = 不限）。
    pub daemon_turn_budget_sec: u64,
}

impl StatusReport {
    pub fn to_value(&self) -> Value {
        let bots: Vec<Value> = self
            .bots
            .iter()
            .map(|b| {
                json!({
                    "botId": b.bot_id,
                    "name": b.name,
                    "enabled": b.enabled,
                    "source": b.source,
                    "nextWakeAt": b.next_wake_at,
                    "nextRetryAt": b.next_retry_at,
                    "retryCount": b.retry_count,
                    "sleepUntil": b.sleep_until,
                    "lastWakeAt": b.last_wake_at,
                })
            })
            .collect();
        let runs: Vec<Value> = self
            .recent_wake_runs
            .iter()
            .map(|r| {
                json!({
                    "wakeId": r.wake_id,
                    "botId": r.bot_id,
                    "sessionId": r.session_id,
                    "trigger": r.trigger,
                    "status": r.status,
                    "attempt": r.attempt,
                    "startedAt": r.started_at,
                    "finishedAt": r.finished_at,
                    "lastError": r.last_error,
                })
            })
            .collect();
        json!({
            "schemaVersion": self.schema_version,
            "dbPath": self.db_path,
            "configSource": self.config_source,
            "counts": {
                "sessions": self.counts.sessions,
                "messages": self.counts.messages,
                "outbox": self.counts.outbox,
                "wakeRuns": self.counts.wake_runs,
                "bots": self.counts.bots,
            },
            "bots": bots,
            "outboxByStatus": {
                "pending": self.outbox.pending,
                "sent": self.outbox.sent,
                "failed": self.outbox.failed,
            },
            "nextWakeAt": self.next_wake_at,
            "recentWakeRuns": runs,
            "lockPresent": self.lock_present,
            "llm": {
                "baseUrl": self.llm_base_url,
                "model": self.llm_model,
                "apiKeyConfigured": self.api_key_configured,
                "providers": self.providers,
                "providerOrder": self.llm_provider_order,
            },
            "node": match &self.node {
                Some(n) => json!({
                    "configured": n.configured,
                    "enabled": n.enabled,
                    "url": n.url,
                    "nodeId": n.node_id,
                    "tokenConfigured": n.token_configured,
                    "heartbeatSec": n.heartbeat_sec,
                    "protocolVersion": n.protocol_version,
                }),
                None => Value::Null,
            },
            "memory": self.memory.to_value(),
            "execSandbox": self.exec_sandbox.to_value(),
            "daemon": {
                "concurrency": self.daemon_concurrency,
                "turnBudgetSec": self.daemon_turn_budget_sec,
            },
        })
    }

    pub fn to_text(&self) -> String {
        let mut lines = Vec::new();
        lines.push(format!("schemaVersion={}", self.schema_version));
        lines.push(format!("dbPath={}", self.db_path));
        lines.push(format!("configSource={}", self.config_source));
        lines.push(format!(
            "counts: sessions={} messages={} outbox={} wakeRuns={} bots={}",
            self.counts.sessions,
            self.counts.messages,
            self.counts.outbox,
            self.counts.wake_runs,
            self.counts.bots
        ));
        lines.push(format!("bots: {}", self.bots.len()));
        for b in &self.bots {
            lines.push(format!(
                "  {} name={} enabled={} source={} nextWakeAt={} nextRetryAt={} retryCount={} sleepUntil={} lastWakeAt={}",
                b.bot_id,
                if b.name.is_empty() { "-" } else { b.name.as_str() },
                b.enabled,
                b.source,
                fmt_ts_opt(b.next_wake_at),
                fmt_ts_opt(b.next_retry_at),
                b.retry_count,
                fmt_ts_opt(b.sleep_until),
                fmt_ts_opt(b.last_wake_at),
            ));
        }
        lines.push(format!(
            "outbox: pending={} sent={} failed={}",
            self.outbox.pending, self.outbox.sent, self.outbox.failed
        ));
        lines.push(format!("nextWakeAt={}", fmt_ts_opt(self.next_wake_at)));
        lines.push(format!("lockPresent={}", self.lock_present));
        lines.push(self.exec_sandbox.to_text());
        lines.push(format!(
            "daemon: concurrency={} turnBudgetSec={}",
            self.daemon_concurrency, self.daemon_turn_budget_sec
        ));
        lines.push(format!(
            "llm: baseUrl={} model={} apiKey={} providers={} providerOrder={}",
            self.llm_base_url,
            self.llm_model,
            if self.api_key_configured {
                "configured"
            } else {
                "missing"
            },
            if self.providers.is_empty() {
                "-".to_string()
            } else {
                self.providers.join(",")
            },
            if self.llm_provider_order.is_empty() {
                "-".to_string()
            } else {
                self.llm_provider_order.join(",")
            }
        ));
        if let Some(n) = &self.node {
            lines.push(format!(
                "node: enabled={} configured={} url={} nodeId={} token={} heartbeatSec={} protocolVersion={}",
                n.enabled,
                n.configured,
                if n.url.is_empty() { "-" } else { n.url.as_str() },
                n.node_id.as_deref().unwrap_or("-"),
                if n.token_configured { "configured" } else { "missing" },
                n.heartbeat_sec,
                n.protocol_version,
            ));
        }
        lines.push(format!(
            "memory: budgetChars={} profileMaxChars={} projectsMaxChars={} episodicMaxChars={} projectsTopK={} episodicTopK={} toolsEnabled={} writePolicy={}",
            self.memory.budget_chars,
            self.memory.profile_max_chars,
            self.memory.projects_max_chars,
            self.memory.episodic_max_chars,
            self.memory.projects_top_k,
            self.memory.episodic_top_k,
            self.memory.tools_enabled,
            self.memory.write_policy,
        ));
        lines.push(format!(
            "layers: profile={} projects={} episodic={} total={}",
            self.memory.layers.profile,
            self.memory.layers.projects,
            self.memory.layers.episodic,
            self.memory.layers.total,
        ));
        lines.push(format!("recentWakeRuns: {}", self.recent_wake_runs.len()));
        for r in &self.recent_wake_runs {
            lines.push(format!(
                "  {} bot={} trigger={} status={} attempt={} startedAt={} finishedAt={}",
                r.wake_id,
                r.bot_id,
                r.trigger,
                r.status,
                r.attempt,
                fmt_ts_opt(Some(r.started_at)),
                fmt_ts_opt(r.finished_at),
            ));
        }
        lines.join("\n")
    }
}

fn fmt_ts_opt(ts: Option<i64>) -> String {
    match ts {
        Some(t) => format!("{t} ({})", format_ts(t)),
        None => "-".to_string(),
    }
}

fn lock_path(db_path: &str) -> std::path::PathBuf {
    Path::new(db_path).with_extension("lock")
}

/// R24：平台权限口径说明（doctor/status 文本附带，避免 Windows 用户按 Unix 0600 口径误判）。
pub const PLATFORM_PERM_NOTE: &str = if cfg!(windows) {
    "windows: 文件权限由 ACL 控制，0600 校验 skipped"
} else {
    "unix: 0600 权限校验生效"
};

/// R24：锁释放语义说明（Unix flock / Windows LockFileEx，均由内核在进程退出时释放）。
pub const LOCK_RELEASE_NOTE: &str = if cfg!(windows) {
    "windows LockFileEx：进程退出自动释放，残留 .lock 文件不阻塞下次启动"
} else {
    "unix flock：进程退出自动释放"
};

/// 全部启用 bot 中最早的待唤醒时刻（取 `sleepUntil`/`nextRetryAt`/`nextWakeAt` 的最小值）。
pub fn earliest_next_wake(bots: &[BotRow]) -> Option<i64> {
    bots.iter()
        .filter(|b| b.enabled)
        .flat_map(|b| [b.sleep_until, b.next_retry_at, b.next_wake_at])
        .flatten()
        .min()
}

/// 只读汇总运行态：DB 文件不存在时返回 schemaVersion=0 的空摘要（不建库）。
pub fn collect_status(config_path: &str, cfg: &V2BotConfig) -> V2Result<StatusReport> {
    let db_path = cfg.db_path.clone();
    let lock_present = db_path != ":memory:" && lock_path(&db_path).exists();
    let mut report = StatusReport {
        schema_version: 0,
        db_path: db_path.clone(),
        config_source: config_path.to_string(),
        counts: StatusCounts::default(),
        bots: Vec::new(),
        outbox: OutboxCounts::default(),
        next_wake_at: None,
        recent_wake_runs: Vec::new(),
        lock_present,
        llm_base_url: cfg.llm.base_url.clone(),
        llm_model: cfg.llm.model.clone(),
        api_key_configured: !cfg.llm.api_key.is_empty(),
        llm_provider_order: cfg.llm.provider_order.clone(),
        node: Some(NodeStatus::from_config(cfg)),
        providers: Vec::new(),
        memory: MemoryStatus::from_config(cfg),
        exec_sandbox: ExecSandboxStatus::from_config(cfg),
        daemon_concurrency: cfg.daemon.concurrency,
        daemon_turn_budget_sec: cfg.daemon.turn_budget_sec,
    };
    if db_path == ":memory:" || !Path::new(&db_path).exists() {
        return Ok(report);
    }
    let db = Db::open_readonly(&db_path)?;
    let version = db.schema_version()?;
    if version > db::SCHEMA_VERSION {
        return Err(V2Error::Db(format!(
            "db schema version {version} is newer than supported {}",
            db::SCHEMA_VERSION
        )));
    }
    if version < db::SCHEMA_VERSION {
        return Err(V2Error::Db(format!(
            "db schema version {version} needs migration to {} (run --v2-daemon or --v2-selftest)",
            db::SCHEMA_VERSION
        )));
    }
    report.schema_version = version;
    let counts = db.counts()?;
    let bots = db.list_bots()?;
    report.counts = StatusCounts {
        sessions: counts.sessions,
        messages: counts.messages,
        outbox: counts.outbox,
        wake_runs: counts.wake_runs,
        bots: bots.len() as i64,
    };
    report.next_wake_at = earliest_next_wake(&bots);
    report.bots = bots.iter().map(StatusBot::from_row).collect();
    report.outbox = db.outbox_summary()?;
    report.recent_wake_runs = db.latest_wake_runs(RECENT_WAKE_RUNS_LIMIT)?;
    report.providers = db.provider_ids(true)?;
    // R8：记忆分层计数（schema 已确认 == SCHEMA_VERSION，memories 表存在）。
    report.memory.layers = memory::layer_stats(&db)?;
    Ok(report)
}

/// `--v2-metrics` 的 Prometheus 文本（0.0.4 格式，纯手写，零依赖）。
///
/// 只输出本地库读数与配置开关，不包含任何凭据/路径；DB 未初始化时输出全 0 样本。
pub fn render_metrics(report: &StatusReport) -> String {
    fn header(out: &mut String, name: &str, help: &str, typ: &str) {
        out.push_str(&format!("# HELP {name} {help}\n# TYPE {name} {typ}\n"));
    }
    let mut out = String::new();
    header(
        &mut out,
        "autobot_v2_runtime_schema_version",
        "Local runtime sqlite schema version (0 when db not initialized).",
        "gauge",
    );
    out.push_str(&format!(
        "autobot_v2_runtime_schema_version {}\n",
        report.schema_version
    ));

    let enabled = report.bots.iter().filter(|b| b.enabled).count();
    let disabled = report.bots.len().saturating_sub(enabled);
    header(
        &mut out,
        "autobot_v2_runtime_bots",
        "Configured local bots by enabled state.",
        "gauge",
    );
    out.push_str(&format!(
        "autobot_v2_runtime_bots{{enabled=\"true\"}} {enabled}\n"
    ));
    out.push_str(&format!(
        "autobot_v2_runtime_bots{{enabled=\"false\"}} {disabled}\n"
    ));

    header(
        &mut out,
        "autobot_v2_runtime_sessions",
        "Local sessions count.",
        "gauge",
    );
    out.push_str(&format!(
        "autobot_v2_runtime_sessions {}\n",
        report.counts.sessions
    ));
    header(
        &mut out,
        "autobot_v2_runtime_messages",
        "Local messages count.",
        "gauge",
    );
    out.push_str(&format!(
        "autobot_v2_runtime_messages {}\n",
        report.counts.messages
    ));

    header(
        &mut out,
        "autobot_v2_runtime_outbox_messages",
        "Local outbox message rows by status.",
        "gauge",
    );
    for (status, value) in [
        ("pending", report.outbox.pending),
        ("sent", report.outbox.sent),
        ("failed", report.outbox.failed),
    ] {
        out.push_str(&format!(
            "autobot_v2_runtime_outbox_messages{{status=\"{status}\"}} {value}\n"
        ));
    }

    header(
        &mut out,
        "autobot_v2_runtime_wake_runs",
        "Local wake run rows.",
        "gauge",
    );
    out.push_str(&format!(
        "autobot_v2_runtime_wake_runs {}\n",
        report.counts.wake_runs
    ));

    header(
        &mut out,
        "autobot_v2_runtime_next_wake_timestamp_seconds",
        "Earliest scheduled next wake unix timestamp (0 when none).",
        "gauge",
    );
    out.push_str(&format!(
        "autobot_v2_runtime_next_wake_timestamp_seconds {}\n",
        report.next_wake_at.unwrap_or(0)
    ));

    header(
        &mut out,
        "autobot_v2_runtime_lock_present",
        "Whether the daemon lock file exists (1/0).",
        "gauge",
    );
    out.push_str(&format!(
        "autobot_v2_runtime_lock_present {}\n",
        if report.lock_present { 1 } else { 0 }
    ));
    out
}

/// 只读采集并渲染 Prometheus 文本（等价 `collect_status` + `render_metrics`）。
pub fn collect_metrics(config_path: &str, cfg: &V2BotConfig) -> V2Result<String> {
    let report = collect_status(config_path, cfg)?;
    Ok(render_metrics(&report))
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DoctorCheck {
    pub name: &'static str,
    pub ok: bool,
    pub detail: String,
}

#[derive(Debug, Clone)]
pub struct DoctorReport {
    pub checks: Vec<DoctorCheck>,
}

impl DoctorReport {
    pub fn passed(&self) -> bool {
        !self.checks.is_empty() && self.checks.iter().all(|c| c.ok)
    }

    pub fn failed_count(&self) -> usize {
        self.checks.iter().filter(|c| !c.ok).count()
    }

    pub fn to_text(&self) -> String {
        let mut lines: Vec<String> = self
            .checks
            .iter()
            .map(|c| {
                format!(
                    "[{}] {}: {}",
                    if c.ok { "PASS" } else { "FAIL" },
                    c.name,
                    c.detail
                )
            })
            .collect();
        lines.push(format!(
            "doctor: {} passed, {} failed",
            self.checks.len() - self.failed_count(),
            self.failed_count()
        ));
        lines.join("\n")
    }
}

fn valid_llm_url(url: &str) -> bool {
    let trimmed = url.trim();
    let rest = trimmed
        .strip_prefix("http://")
        .or_else(|| trimmed.strip_prefix("https://"));
    let Some(rest) = rest else {
        return false;
    };
    let host = rest.split('/').next().unwrap_or("");
    !host.is_empty() && !host.chars().any(char::is_whitespace)
}

fn check_db(db_path: &str) -> DoctorCheck {
    if db_path == ":memory:" {
        return DoctorCheck {
            name: "db",
            ok: true,
            detail: "in-memory db (nothing to inspect)".into(),
        };
    }
    if !Path::new(db_path).exists() {
        return DoctorCheck {
            name: "db",
            ok: true,
            detail: format!("{db_path} not initialized yet (created on first daemon/selftest run)"),
        };
    }
    match Db::open_readonly(db_path) {
        Ok(db) => match db.schema_version() {
            Ok(v) if v == db::SCHEMA_VERSION => DoctorCheck {
                name: "db",
                ok: true,
                detail: format!(
                    "schemaVersion={v} journal={}",
                    db.journal_mode().unwrap_or_else(|_| "?".into())
                ),
            },
            Ok(v) => DoctorCheck {
                name: "db",
                ok: false,
                detail: format!(
                    "schemaVersion={v}, expected {} (run --v2-daemon or --v2-selftest to migrate)",
                    db::SCHEMA_VERSION
                ),
            },
            Err(err) => DoctorCheck {
                name: "db",
                ok: false,
                detail: format!("read schema version failed: {err}"),
            },
        },
        Err(err) => DoctorCheck {
            name: "db",
            ok: false,
            detail: format!("open_readonly failed: {err}"),
        },
    }
}

fn check_workspace(ws: &str) -> DoctorCheck {
    let dir = Path::new(ws);
    if !dir.is_dir() {
        return DoctorCheck {
            name: "workspace",
            ok: false,
            detail: format!("not a directory: {ws}"),
        };
    }
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let probe = dir.join(format!(
        ".autobot-doctor-{}-{nanos}.tmp",
        std::process::id()
    ));
    let result = std::fs::write(&probe, b"doctor").and_then(|_| std::fs::remove_file(&probe));
    match result {
        Ok(()) => DoctorCheck {
            name: "workspace",
            ok: true,
            detail: format!("writable: {ws} ({PLATFORM_PERM_NOTE})"),
        },
        Err(err) => DoctorCheck {
            name: "workspace",
            ok: false,
            detail: format!("not writable: {ws} ({err})"),
        },
    }
}

fn check_curl() -> DoctorCheck {
    match std::process::Command::new("curl").arg("--version").output() {
        Ok(out) if out.status.success() => {
            let first = String::from_utf8_lossy(&out.stdout)
                .lines()
                .next()
                .unwrap_or("")
                .trim()
                .to_string();
            DoctorCheck {
                name: "curl",
                ok: true,
                detail: first,
            }
        }
        Ok(out) => DoctorCheck {
            name: "curl",
            ok: false,
            detail: format!("curl --version exited with {:?}", out.status.code()),
        },
        Err(err) => DoctorCheck {
            name: "curl",
            ok: false,
            detail: format!("cannot run curl: {err}"),
        },
    }
}

fn check_llm(cfg: &V2BotConfig) -> DoctorCheck {
    if !valid_llm_url(&cfg.llm.base_url) {
        return DoctorCheck {
            name: "llm",
            ok: false,
            detail: format!("invalid llm.baseUrl: {}", cfg.llm.base_url),
        };
    }
    if cfg.llm.model.trim().is_empty() {
        return DoctorCheck {
            name: "llm",
            ok: false,
            detail: "llm.model is empty".into(),
        };
    }
    DoctorCheck {
        name: "llm",
        ok: true,
        detail: format!(
            "baseUrl={} model={} apiKey={} providerOrder={}",
            cfg.llm.base_url,
            cfg.llm.model,
            if cfg.llm.api_key.is_empty() {
                "missing"
            } else {
                "configured"
            },
            if cfg.llm.provider_order.is_empty() {
                "-".to_string()
            } else {
                cfg.llm.provider_order.join(",")
            }
        ),
    }
}

fn check_lock(db_path: &str) -> DoctorCheck {
    let path = lock_path(db_path);
    let detail = if path.exists() {
        format!(
            "{} present（{LOCK_RELEASE_NOTE}；doctor 不取锁）",
            path.display()
        )
    } else {
        format!("{} absent（{LOCK_RELEASE_NOTE}）", path.display())
    };
    DoctorCheck {
        name: "lock",
        ok: true,
        detail,
    }
}

fn check_credential_expiry(cfg: &V2BotConfig, db_path: &str) -> DoctorCheck {
    let node_token = cfg.node.read_token().ok().flatten().is_some();
    let mut providers = String::from("?");
    if db_path != ":memory:" && Path::new(db_path).exists() {
        if let Ok(db) = Db::open_readonly(db_path) {
            if let Ok(ids) = db.provider_ids(false) {
                providers = ids.len().to_string();
            }
        }
    }
    // M5.3 / S1：mTLS 客户端证书有明确到期时间：到期前 14 天（TLS_WARN_DAYS）告警并让 doctor 判 FAIL。
    #[allow(unused_mut)]
    let mut ok = true;
    #[allow(unused_mut)]
    let mut provider_keys_json: Vec<Value> = Vec::new();
    // M5.4 / S6：provider key 到期状态（<14 天 WARN、已过期 EXPIRED 都让 doctor 判 FAIL）。
    // provider_store 只在 v2-node 构建里存在；没有 v2-node 的构建收不到网关注入的 provider 行，输出空数组。
    #[cfg(feature = "v2-node")]
    {
        let mut key_statuses: Vec<super::provider_store::ProviderKeyStatus> = Vec::new();
        if db_path != ":memory:" && Path::new(db_path).exists() {
            if let Ok(db) = Db::open_readonly(db_path) {
                if let Ok(list) =
                    super::provider_store::provider_key_statuses(&db, super::now_secs())
                {
                    key_statuses = list;
                }
            }
        }
        for st in &key_statuses {
            let level = match st.status.as_str() {
                "warn" => {
                    ok = false;
                    "WARN"
                }
                "expired" => {
                    ok = false;
                    "EXPIRED"
                }
                _ => "OK",
            };
            provider_keys_json.push(json!({
                "providerId": st.provider_id,
                "keyVersion": st.key_version,
                "expiresInDays": st.expires_in_days,
                "status": level,
            }));
        }
    }
    let provider_keys_detail = Value::Array(provider_keys_json).to_string();
    #[cfg(feature = "v2-node")]
    let mtls_detail = {
        let mode = normalize_mode(&cfg.node.tls.mode);
        let cert_file = cfg.node.tls.cert_file.trim();
        if mode == TLS_MODE_OFF {
            "mtls=off (no client certificate configured)".to_string()
        } else if cert_file.is_empty() {
            if mode == TLS_MODE_REQUIRED && !cfg.node.enabled {
                "mtls=required (node disabled; certFile not configured)".to_string()
            } else if mode == TLS_MODE_REQUIRED {
                ok = false;
                "mtls=required 但未配置 node.tls.certFile（certificate_required）".to_string()
            } else {
                "mtls=optional (certFile not configured; token-only)".to_string()
            }
        } else {
            match cert_expiry(cert_file) {
                Ok(expiry) => {
                    if expiry.expired || expiry.warning {
                        ok = false;
                    }
                    let status = if expiry.expired {
                        "EXPIRED"
                    } else if expiry.warning {
                        "WARN"
                    } else {
                        "OK"
                    };
                    format!(
                    "mtls={} certNodeId={} daysLeft={} expired={} warnDays={} status={} subject=\"{}\"",
                    mode,
                    expiry.node_id,
                    expiry.days_left,
                    expiry.expired,
                    super::node::tls::TLS_WARN_DAYS,
                    status,
                    expiry.subject
                )
                }
                Err(err) => {
                    ok = false;
                    format!("mtls={mode} 客户端证书不可读：{err}")
                }
            }
        }
    };
    // 未启用 v2-node feature（v0.2.x 兼容构建）时不做 mTLS 证书检查。
    #[cfg(not(feature = "v2-node"))]
    let mtls_detail = format!("mtls={} (v2-node feature disabled)", cfg.node.tls.mode);
    DoctorCheck {
        name: "credentialExpiry",
        ok,
        detail: format!(
            "nodeToken={} providers={} providerKeys={} {mtls_detail}（tokenFile 权限：{PLATFORM_PERM_NOTE}）",
            if node_token { "configured" } else { "missing" },
            providers,
            provider_keys_detail
        ),
    }
}

/// outbox 积压告警阈值（与 `docs/v2-ops.md` 告警规则「outbox pending > 100」一致）。
pub const OUTBOX_BACKLOG_THRESHOLD: i64 = 100;

fn check_outbox_backlog(db_path: &str) -> DoctorCheck {
    if db_path == ":memory:" {
        return DoctorCheck {
            name: "outboxBacklog",
            ok: true,
            detail: "in-memory db (nothing to inspect)".into(),
        };
    }
    if !Path::new(db_path).exists() {
        return DoctorCheck {
            name: "outboxBacklog",
            ok: true,
            detail: format!("{db_path} not initialized yet (backlog=0)"),
        };
    }
    match Db::open_readonly(db_path) {
        Ok(db) => match db.outbox_summary() {
            Ok(counts) => DoctorCheck {
                name: "outboxBacklog",
                ok: counts.pending <= OUTBOX_BACKLOG_THRESHOLD,
                detail: format!(
                    "pending={} sent={} failed={} threshold={}",
                    counts.pending, counts.sent, counts.failed, OUTBOX_BACKLOG_THRESHOLD
                ),
            },
            Err(err) => DoctorCheck {
                name: "outboxBacklog",
                ok: false,
                detail: format!("read outbox summary failed: {err}"),
            },
        },
        Err(err) => DoctorCheck {
            name: "outboxBacklog",
            ok: false,
            detail: format!("open_readonly failed: {err}"),
        },
    }
}

/// O5d / R20：exec 沙箱检查（exec 关闭 → PASS；启用但无可用沙箱/显式降级 → FAIL + 中文告警）。
fn check_sandbox(cfg: &V2BotConfig) -> DoctorCheck {
    if !cfg.tools.exec.enabled {
        return DoctorCheck {
            name: "sandbox",
            ok: true,
            detail: "exec 未启用（tools.exec.enabled=false），无需沙箱".into(),
        };
    }
    let probe = super::sandbox::probe_host(&cfg.tools.exec);
    let decision = super::sandbox::resolve(&cfg.tools.exec, &probe);
    if decision.refused {
        return DoctorCheck {
            name: "sandbox",
            ok: false,
            detail: format!(
                "exec 已启用但沙箱不可用：{}",
                decision
                    .refuse_reason
                    .unwrap_or_else(|| "沙箱不可用".into())
            ),
        };
    }
    if decision.effective == super::sandbox::SandboxKind::Off {
        return DoctorCheck {
            name: "sandbox",
            ok: false,
            detail: if decision.degraded {
                format!(
                    "exec 已启用但未在沙箱内运行：{}",
                    decision
                        .warning
                        .unwrap_or_else(|| "allowUnsafe=true".into())
                )
            } else {
                "exec 已启用但 tools.exec.sandbox.mode=off（无沙箱，模型可直接读写宿主文件并访问网络）；建议设 mode=auto 或 bwrap/landlock/docker".into()
            },
        };
    }
    let detail = probe
        .item(decision.effective)
        .map(|i| i.detail.clone())
        .unwrap_or_default();
    DoctorCheck {
        name: "sandbox",
        ok: true,
        detail: format!(
            "exec 沙箱：mode={} → effective={}（{}）",
            decision.requested.as_str(),
            decision.effective.as_str(),
            detail
        ),
    }
}

/// 离线自检：配置解析、DB 只读打开+迁移版本、workspace 可写、`curl --version`、
/// LLM URL/model 非空、锁文件状态、credentialExpiry（含 mTLS 证书 14 天到期告警）、outbox 积压。
/// 不取锁、不写 DB、不调用模型。
pub fn doctor(config_path: &Path) -> DoctorReport {
    let mut checks = Vec::new();
    match V2BotConfig::load_from_file_lenient(config_path, false) {
        Ok(Some(cfg)) => {
            checks.push(DoctorCheck {
                name: "config",
                ok: true,
                detail: format!("loaded {}", config_path.display()),
            });
            checks.push(check_db(&cfg.db_path));
            checks.push(check_workspace(&cfg.workspace_root));
            checks.push(check_curl());
            checks.push(check_llm(&cfg));
            checks.push(check_lock(&cfg.db_path));
            checks.push(check_credential_expiry(&cfg, &cfg.db_path));
            checks.push(check_outbox_backlog(&cfg.db_path));
            checks.push(check_sandbox(&cfg));
        }
        Ok(None) => checks.push(DoctorCheck {
            name: "config",
            ok: false,
            detail: format!("{} has no v2bot block", config_path.display()),
        }),
        Err(err) => checks.push(DoctorCheck {
            name: "config",
            ok: false,
            detail: err.to_string(),
        }),
    }
    DoctorReport { checks }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn cfg(base_url: &str, model: &str) -> V2BotConfig {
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
                base_url: base_url.into(),
                api_key: "test-key".into(),
                model: model.into(),
                timeout_sec: 60,
                provider_order: Vec::new(),
            },
        }
    }

    #[test]
    fn llm_url_validation_rules() {
        assert!(valid_llm_url("http://127.0.0.1:8080/v1"));
        assert!(valid_llm_url("https://api.example.com"));
        assert!(!valid_llm_url(""));
        assert!(!valid_llm_url("ftp://x"));
        assert!(!valid_llm_url("http://"));
        assert!(!valid_llm_url("http:///v1"));
        assert!(!valid_llm_url("http://bad host/v1"));
    }

    #[test]
    fn status_report_json_shape_never_contains_api_key() {
        let report = StatusReport {
            schema_version: 6,
            db_path: "/tmp/x.sqlite".into(),
            config_source: "/tmp/c.json".into(),
            counts: StatusCounts::default(),
            bots: Vec::new(),
            outbox: OutboxCounts::default(),
            next_wake_at: None,
            recent_wake_runs: Vec::new(),
            lock_present: false,
            llm_base_url: "http://127.0.0.1:9".into(),
            llm_model: "m".into(),
            api_key_configured: true,
            llm_provider_order: Vec::new(),
            node: None,
            providers: Vec::new(),
            memory: MemoryStatus {
                budget_chars: 4000,
                profile_max_chars: 1600,
                projects_max_chars: 1200,
                episodic_max_chars: 1200,
                projects_top_k: 3,
                episodic_top_k: 3,
                tools_enabled: false,
                write_policy: "ask".into(),
                layers: MemoryLayerStats::default(),
            },
            exec_sandbox: ExecSandboxStatus::from_config(&cfg("http://127.0.0.1:9", "m")),
            daemon_concurrency: 1,
            daemon_turn_budget_sec: 0,
        };
        let value = report.to_value();
        for key in [
            "schemaVersion",
            "dbPath",
            "counts",
            "bots",
            "outboxByStatus",
            "nextWakeAt",
            "recentWakeRuns",
            "lockPresent",
            "configSource",
            "llm",
            "memory",
        ] {
            assert!(value.get(key).is_some(), "missing key {key}");
        }
        assert_eq!(value["llm"]["apiKeyConfigured"], true);
        let text = value.to_string();
        assert!(!text.contains("test-key"));
        assert!(!text.contains("sk-"));
        assert!(!text.contains("Bearer"));
        assert!(!text.contains("enc:v1:"));
    }

    #[test]
    fn earliest_next_wake_picks_min_across_enabled() {
        let mk = |id: &str, next: Option<i64>, sleep: Option<i64>, enabled: bool| BotRow {
            bot_id: id.into(),
            name: String::new(),
            enabled,
            wake_text: String::new(),
            wake_cron: String::new(),
            next_wake_at: next,
            model: String::new(),
            config_version: 0,
            updated_at: 0,
            source: "local".into(),
            sleep_until: sleep,
            sleep_text: String::new(),
            next_retry_at: None,
            retry_count: 0,
            last_wake_at: None,
            owner_node_id: String::new(),
            lease_expires_at: None,
            lease_sec: 0,
        };
        let bots = vec![
            mk("a", Some(300), None, true),
            mk("b", Some(100), Some(50), true),
            mk("c", Some(1), None, false),
        ];
        assert_eq!(earliest_next_wake(&bots), Some(50));
        assert_eq!(earliest_next_wake(&[]), None);
    }
}
