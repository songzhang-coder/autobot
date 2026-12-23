//! v2bot 配置：复用 `--config PATH` 的 JSON 文件，新增可选 `v2bot` 块。
//!
//! 旧配置文件没有 `v2bot` 块时返回 `None`，调用方保持 v0.2.x 行为。
//! 模型密钥只保存在内存中，`Debug` 输出会脱敏；任何错误信息都不包含密钥值。

use std::collections::BTreeMap;
use std::fmt;
use std::path::{Path, PathBuf};

use serde_json::Value;

use super::context::{
    ContextPolicy, DEFAULT_MEMORY_FILE, LIMIT_MAX_CHARS, LIMIT_MEMORY_MAX_CHARS,
    LIMIT_MEMORY_TOP_K, LIMIT_TITLE_MAX_CHARS, LIMIT_TOOL_RESULT_CHARS,
};
use super::cron::{self, CronEntry};
use super::outbox::OutboxConfig;
use super::tools::{
    ExecPolicy, MemoryWritePolicy, ToolPolicy, LIMIT_EXEC_TIMEOUT_SEC, LIMIT_MAX_LIST_ENTRIES,
    LIMIT_MAX_OUTPUT_BYTES, LIMIT_MAX_WRITE_BYTES,
};
use super::{V2Error, V2Result};

pub const DEFAULT_DB_PATH: &str = "~/.local/share/autobot/runtime-v2.db";
pub const DEFAULT_TZ_OFFSET_MINUTES: i32 = 480;
/// M5.4 / S6：凭据轮转后旧 key 的默认过渡期（秒）。
pub const DEFAULT_KEY_ROTATION_GRACE_SEC: i64 = 3600;
/// 过渡期上限（秒，1 天）。
pub const MAX_KEY_ROTATION_GRACE_SEC: i64 = 86400;
pub const DEFAULT_HISTORY_LIMIT: i64 = 40;
pub const DEFAULT_TOOL_ROUNDS: usize = 2;
pub const DEFAULT_TIMEOUT_SEC: u64 = 60;
/// M4.4：`ask` 权限等待默认超时秒数与允许范围。
pub const DEFAULT_PERMISSION_TIMEOUT_SEC: u64 = 60;
pub const MIN_PERMISSION_TIMEOUT_SEC: u64 = 5;
/// M4.5：`sync.pull` 单轮最多拉取页数（缺省 20，clamp 1–100）。
pub const DEFAULT_SYNC_PULL_MAX_PAGES: u64 = 20;
pub const MAX_SYNC_PULL_MAX_PAGES: u64 = 100;
pub const MAX_PERMISSION_TIMEOUT_SEC: u64 = 600;
pub const DEFAULT_API_KEY_ENV: &str = "OPENAI_API_KEY";
/// v2-node 默认 token 环境变量名（M3-D1：不提供配置内联 token 字段）。
pub const DEFAULT_NODE_TOKEN_ENV: &str = "AUTOBOT_NODE_TOKEN";
/// v2-node 协议版本（M3.1 冻结）。
pub const NODE_PROTOCOL_VERSION: u8 = 2;
/// O6a / R14：预算上限（tokens 或 micro-USD；0 表示不限）。
pub const MAX_BUDGET_TOKENS: i64 = 1_000_000_000_000_000;
pub const MAX_BUDGET_MICROS: i64 = 1_000_000_000_000_000;

/// O6a / R14：每 bot 日/月预算（0 = 不限；越界收敛到 `0..=MAX_BUDGET_*`）。
#[derive(Clone, Copy, Debug, PartialEq, Eq, Default)]
pub struct BudgetPolicy {
    pub daily_tokens: i64,
    pub monthly_tokens: i64,
    pub daily_micros: i64,
    pub monthly_micros: i64,
}

impl BudgetPolicy {
    pub fn is_unlimited(&self) -> bool {
        self.daily_tokens == 0
            && self.monthly_tokens == 0
            && self.daily_micros == 0
            && self.monthly_micros == 0
    }
}

/// O6a / R14：单个模型的估算价格（**USD per 1M tokens**，可小数；`cached_per_1m` 缺省按输入价）。
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct ModelPrice {
    pub in_per_1m: f64,
    pub out_per_1m: f64,
    pub cached_per_1m: Option<f64>,
}

/// O6a / R14：模型价格表（`v2bot.pricing`；默认空 = 未配置价格，只统计 token）。
#[derive(Clone, Debug, PartialEq, Default)]
pub struct PricingConfig {
    pub models: BTreeMap<String, ModelPrice>,
}

impl PricingConfig {
    pub fn is_empty(&self) -> bool {
        self.models.is_empty()
    }

    pub fn price_for(&self, model: &str) -> Option<&ModelPrice> {
        self.models.get(model.trim())
    }
}

/// M3.5（M3-D6）/ M4.4：runtime 本地权限策略（默认拒绝；只读放行可选；allow 仅供受控调试；
/// ask 对写/执行工具向网关发 permission.request 等浏览器确认）。
#[derive(Clone, Copy, Debug, PartialEq, Eq, Default)]
pub enum PermissionPolicy {
    /// 默认：所有 permission.request 一律 deny。
    #[default]
    Deny,
    /// 只读工具（read_file / list_dir / stat）放行，其余 deny。
    ReadOnly,
    /// 全部放行（仅受控调试/测试，生产慎用）。
    Allow,
    /// M4.4：写/执行工具需网关转浏览器确认；只读工具直接放行。
    Ask,
}

impl PermissionPolicy {
    pub fn parse(raw: &str) -> Option<Self> {
        match raw.trim().to_ascii_lowercase().as_str() {
            "deny" => Some(Self::Deny),
            "readonly" | "read_only" | "read-only" => Some(Self::ReadOnly),
            "allow" => Some(Self::Allow),
            "ask" => Some(Self::Ask),
            _ => None,
        }
    }

    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Deny => "deny",
            Self::ReadOnly => "readonly",
            Self::Allow => "allow",
            Self::Ask => "ask",
        }
    }

    /// 判断某个工具请求是否放行；只读工具集合与 `tools` 模块保持一致。
    pub fn decide(&self, tool: &str) -> &'static str {
        let name = tool.trim();
        let is_readonly = matches!(name, "read_file" | "list_dir" | "stat");
        let allow = match self {
            Self::Deny => false,
            Self::ReadOnly => is_readonly,
            Self::Allow | Self::Ask => true,
        };
        if allow {
            "allow"
        } else {
            "deny"
        }
    }
}

/// M5.3 / S1：v2-node mTLS 配置（`v2bot.node.tls`）。
///
/// `mode`：`off`（默认，纯 token）| `optional` | `required`；
/// `caFile`/`certFile`/`keyFile` 均为 PEM 路径，`serverName` 为网关证书期望 SAN（诊断提示）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct NodeTlsConfig {
    pub mode: String,
    pub ca_file: String,
    pub cert_file: String,
    pub key_file: String,
    pub server_name: String,
}

impl Default for NodeTlsConfig {
    fn default() -> Self {
        Self {
            mode: "off".to_string(),
            ca_file: String::new(),
            cert_file: String::new(),
            key_file: String::new(),
            server_name: String::new(),
        }
    }
}

/// v2-node 配置块（M3.2）：缺省时 `enabled=false`（M2 离线行为不变）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct NodeConfig {
    pub enabled: bool,
    pub url: String,
    pub token_env: String,
    pub token_file: String,
    pub protocol_version: u8,
    pub features: Vec<String>,
    pub heartbeat_sec: u64,
    pub reconnect_min_ms: u64,
    pub reconnect_max_ms: u64,
    /// M3.3：是否向网关上报 `schedule.report`（默认 true）。
    pub report_schedule: bool,
    /// M3.3：gateway bot 租约到期后的本地宽限秒数（默认 15）。
    pub lease_grace_sec: u64,
    /// M3.5：本地权限策略（`v2bot.node.permissionPolicy`，默认 deny）。
    pub permission_policy: PermissionPolicy,
    /// M4.4：`ask` 策略等待浏览器确认的超时秒数（默认 60，clamp 5–600）。
    pub permission_timeout_sec: u64,
    /// M4.5：单轮 `sync.pull` 分页最多请求页数（默认 20，clamp 1–100）。
    pub sync_pull_max_pages: u64,
    /// M5.3 / S1：节点 mTLS 配置（默认 off，保持旧行为）。
    pub tls: NodeTlsConfig,
}

impl Default for NodeConfig {
    fn default() -> Self {
        Self {
            enabled: false,
            url: String::new(),
            token_env: DEFAULT_NODE_TOKEN_ENV.to_string(),
            token_file: String::new(),
            protocol_version: NODE_PROTOCOL_VERSION,
            features: vec![
                "bot.host".to_string(),
                "provider.push".to_string(),
                "session.sync".to_string(),
            ],
            heartbeat_sec: 20,
            reconnect_min_ms: 1000,
            reconnect_max_ms: 60_000,
            report_schedule: true,
            lease_grace_sec: 15,
            permission_policy: PermissionPolicy::Deny,
            permission_timeout_sec: DEFAULT_PERMISSION_TIMEOUT_SEC,
            sync_pull_max_pages: DEFAULT_SYNC_PULL_MAX_PAGES,
            tls: NodeTlsConfig::default(),
        }
    }
}

impl NodeConfig {
    /// 读取 node token：`tokenEnv` 环境变量优先，其次 `tokenFile`（Unix 要求 0600）。
    /// 未配置返回 `Ok(None)`；错误文本只含变量名/路径，不含 token 值。
    pub fn read_token(&self) -> Result<Option<String>, String> {
        let env_name = self.token_env.trim();
        if !env_name.is_empty() {
            if let Ok(raw) = std::env::var(env_name) {
                let token = raw.trim().to_string();
                if !token.is_empty() {
                    return Ok(Some(token));
                }
            }
        }
        let path = self.token_file.trim();
        if path.is_empty() {
            return Ok(None);
        }
        let meta = std::fs::metadata(path)
            .map_err(|_| format!("node token file is not readable: {path}"))?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = meta.permissions().mode() & 0o777;
            if mode & 0o077 != 0 {
                return Err(format!(
                    "node token file permissions must be 0600 (got {mode:o}): {path}"
                ));
            }
        }
        // R24：Windows 没有 Unix 0600 位语义，token 文件由 ACL 控制；这里不校验权限位。
        // 部署时建议用 `icacls <tokenFile> /inheritance:r /grant:r "%USERNAME%:R"` 只留读权限。
        #[cfg(not(unix))]
        let _ = meta;
        let raw = std::fs::read_to_string(path)
            .map_err(|_| format!("node token file is not readable: {path}"))?;
        let token = raw.trim().to_string();
        if token.is_empty() {
            return Err(format!("node token file is empty: {path}"));
        }
        Ok(Some(token))
    }
}

#[derive(Clone)]
pub struct LlmConfig {
    pub base_url: String,
    pub api_key: String,
    pub model: String,
    pub timeout_sec: u64,
    /// R15 / O6b：provider 失败回退顺序（`v2bot.llm.providerOrder`，只含 provider id）。
    /// 为空时保持旧行为：主选失败直接报错，不回退到其他 provider。
    pub provider_order: Vec<String>,
}

impl fmt::Debug for LlmConfig {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("LlmConfig")
            .field("base_url", &self.base_url)
            .field("api_key", &"<redacted>")
            .field("model", &self.model)
            .field("timeout_sec", &self.timeout_sec)
            .field("provider_order", &self.provider_order)
            .finish()
    }
}

/// 本地配置里的一个 bot（M2.1；M3 起网关也会下发同名结构）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct BotConfig {
    pub bot_id: String,
    pub name: String,
    pub enabled: bool,
    pub model: String,
    pub wake_text: String,
    /// 同步时若为 true 则把 next_wake_at 排到当前时刻（只跑一次）。
    pub wake_once: bool,
    pub wake_cron: Vec<CronEntry>,
}

/// daemon 调度配置（M2.2 起由调度器消费：pollSec/retryMax/retryBackoffSec/catchUpMax）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct DaemonConfig {
    pub poll_sec: u64,
    pub catch_up_max: u32,
    pub retry_max: u32,
    pub retry_backoff_sec: u64,
    /// R25：同 tick 内并行处理到期 bot 的 worker 数（默认 1 = 串行，clamp 1..=4）。
    pub concurrency: u32,
    /// R25：单个唤醒的墙钟预算（秒）；0 = 不限（默认）。
    pub turn_budget_sec: u64,
}

impl Default for DaemonConfig {
    fn default() -> Self {
        Self {
            poll_sec: 15,
            catch_up_max: 1,
            retry_max: 2,
            retry_backoff_sec: 60,
            concurrency: 1,
            turn_budget_sec: 0,
        }
    }
}

#[derive(Clone, Debug)]
pub struct V2BotConfig {
    pub enabled: bool,
    pub db_path: String,
    /// true 表示配置里显式写了 `dbPath`（selftest 用它区分临时库）。
    pub db_path_explicit: bool,
    pub workspace_root: String,
    pub tz_offset_minutes: i32,
    pub history_limit: i64,
    pub tool_rounds: usize,
    pub daemon: DaemonConfig,
    /// 离线发件箱运维参数（M2.3）：批量/裁剪/重试上限与退避。
    pub outbox: OutboxConfig,
    /// O6a / R14：每 bot 日/月预算（0/缺省 = 不限）。
    pub budget: BudgetPolicy,
    /// O6a / R14：模型估算价格表（默认空 = 不估算费用）。
    pub pricing: PricingConfig,
    /// 工具权限边界（M2.4）：路径工具开关/上限，exec 默认关闭。
    pub tools: ToolPolicy,
    /// 上下文预算（M2.5）：字符预算、工具结果上限、记忆上限、标题长度。
    pub context: ContextPolicy,
    /// 工作区记忆文件（相对 `workspaceRoot`，默认 `MEMORY.md`；只读注入）。
    pub memory_file: String,
    /// 运维日志是否输出单行 JSON（M2.6；`--v2-log-json` 强制开启）。
    pub log_json: bool,
    /// 凭据轮转过渡期（M5.4 / S6）：轮转后旧 key 仍可解密的秒数（默认 3600，上限 86400）。
    pub key_rotation_grace_sec: i64,
    /// v2-node 客户端配置（M3.2；缺省 `enabled=false`）。
    pub node: NodeConfig,
    pub bots: Vec<BotConfig>,
    pub llm: LlmConfig,
}

impl V2BotConfig {
    /// 从 `--config` 文件解析；文件不可读或没有 `v2bot` 块时返回 `Ok(None)`（与旧行为一致）。
    pub fn load_from_file(path: &Path, allow_env: bool) -> V2Result<Option<Self>> {
        Self::load_from_file_inner(path, allow_env, true)
    }

    /// 同 `load_from_file`，但允许启用状态下 apiKey 为空（供 `--v2-check-config` 输出「未配置」摘要）。
    pub fn load_from_file_lenient(path: &Path, allow_env: bool) -> V2Result<Option<Self>> {
        Self::load_from_file_inner(path, allow_env, false)
    }

    fn load_from_file_inner(
        path: &Path,
        allow_env: bool,
        require_api_key: bool,
    ) -> V2Result<Option<Self>> {
        let raw = match std::fs::read_to_string(path) {
            Ok(raw) => raw,
            Err(err) if err.kind() == std::io::ErrorKind::NotFound => return Ok(None),
            Err(err) => return Err(V2Error::Config(format!("read {}: {err}", path.display()))),
        };
        let raw = raw.strip_prefix('\u{feff}').unwrap_or(&raw);
        let root: Value = serde_json::from_str(raw)
            .map_err(|e| V2Error::Config(format!("parse {}: {e}", path.display())))?;
        Self::from_value_inner(&root, allow_env, require_api_key)
    }

    /// `v2bot` 块缺省 → `None`；存在但字段非法 → `Err`（错误里只出现字段名）。
    pub fn from_value(root: &Value, allow_env: bool) -> V2Result<Option<Self>> {
        Self::from_value_inner(root, allow_env, true)
    }

    /// 允许启用状态下 apiKey 为空（供 `--v2-check-config` 摘要；运行时仍用严格解析）。
    pub fn from_value_lenient(root: &Value, allow_env: bool) -> V2Result<Option<Self>> {
        Self::from_value_inner(root, allow_env, false)
    }

    fn from_value_inner(
        root: &Value,
        allow_env: bool,
        require_api_key: bool,
    ) -> V2Result<Option<Self>> {
        let section = match root.get("v2bot") {
            None | Some(Value::Null) => return Ok(None),
            Some(Value::Object(_)) => root.get("v2bot").unwrap(),
            Some(_) => return Err(V2Error::Config("v2bot must be an object".into())),
        };

        let enabled = section
            .get("enabled")
            .and_then(Value::as_bool)
            .unwrap_or(true);

        let db_path_raw = section
            .get("dbPath")
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|s| !s.is_empty());
        let db_path_explicit = db_path_raw.is_some();
        let db_path = expand_home(db_path_raw.unwrap_or(DEFAULT_DB_PATH));

        let workspace_root = section
            .get("workspaceRoot")
            .and_then(Value::as_str)
            .or_else(|| root.get("workspaceRoot").and_then(Value::as_str))
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(str::to_string)
            .or_else(home_dir)
            .ok_or_else(|| V2Error::Config("workspaceRoot is required".into()))?;

        let tz_offset_minutes = section
            .get("tzOffsetMinutes")
            .and_then(Value::as_i64)
            .map(|v| v.clamp(-14 * 60, 14 * 60) as i32)
            .unwrap_or(DEFAULT_TZ_OFFSET_MINUTES);

        let history_limit = section
            .get("historyLimit")
            .and_then(Value::as_i64)
            .map(|v| v.clamp(0, 400))
            .unwrap_or(DEFAULT_HISTORY_LIMIT);

        let tool_rounds = section
            .get("toolRounds")
            .and_then(Value::as_u64)
            .map(|v| (v as usize).min(8))
            .unwrap_or(DEFAULT_TOOL_ROUNDS);

        let daemon = parse_daemon(section.get("daemon"))?;
        let outbox = parse_outbox(section.get("outbox"))?;
        let budget = parse_budget(section.get("budget"))?;
        let pricing = parse_pricing(section.get("pricing"))?;
        let mut tools = parse_tools(section.get("tools"), &workspace_root)?;
        let context = parse_context(section.get("context"))?;
        let memory_file = section
            .get("memoryFile")
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .unwrap_or(DEFAULT_MEMORY_FILE)
            .to_string();
        // R32：`memory_append` 的目标固定为配置的 memoryFile。
        tools.memory_file = memory_file.clone();
        let log_json = section
            .get("logJson")
            .and_then(Value::as_bool)
            .unwrap_or(false);
        let key_rotation_grace_sec = section
            .get("keyRotationGraceSec")
            .and_then(Value::as_i64)
            .map(|v| v.clamp(0, MAX_KEY_ROTATION_GRACE_SEC))
            .unwrap_or(DEFAULT_KEY_ROTATION_GRACE_SEC);
        let node = parse_node(section.get("node"), allow_env)?;
        let bots = parse_bots(section.get("bots"))?;

        let llm_section = section.get("llm").cloned().unwrap_or(Value::Null);
        let llm = parse_llm(&llm_section, allow_env)?;

        if enabled {
            if llm.base_url.is_empty() {
                return Err(V2Error::Config("v2bot.llm.baseUrl is required".into()));
            }
            if llm.model.is_empty() {
                return Err(V2Error::Config("v2bot.llm.model is required".into()));
            }
            if require_api_key && llm.api_key.is_empty() {
                return Err(V2Error::Config(
                    "v2bot.llm.apiKey/apiKeyEnv resolved to empty".into(),
                ));
            }
        }

        Ok(Some(Self {
            enabled,
            db_path,
            db_path_explicit,
            workspace_root,
            tz_offset_minutes,
            history_limit,
            tool_rounds,
            daemon,
            outbox,
            budget,
            pricing,
            tools,
            context,
            memory_file,
            log_json,
            key_rotation_grace_sec,
            node,
            bots,
            llm,
        }))
    }

    /// OpenAI 兼容 chat completions URL；规则对齐网关 `llmenv.ResolveChatCompletionsURL`。
    pub fn chat_completions_url(&self) -> String {
        resolve_chat_completions_url(&self.llm.base_url)
    }
}

/// `v2bot.node`（M3.2）：缺省/ null 时返回默认值（不回连网关）；
/// 启用时要求 `ws://` 或 `wss://` 的 url 且能力位包含 `bot.host`。
fn parse_node(section: Option<&Value>, allow_env: bool) -> V2Result<NodeConfig> {
    let mut node = NodeConfig::default();
    let Some(value) = section else {
        return Ok(node);
    };
    if value.is_null() {
        return Ok(node);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("v2bot.node must be an object".into()));
    };
    if let Some(v) = obj.get("enabled").and_then(Value::as_bool) {
        node.enabled = v;
    }
    if let Some(v) = obj.get("url").and_then(Value::as_str) {
        node.url = v.trim().to_string();
    }
    if let Some(v) = obj.get("tokenEnv").and_then(Value::as_str) {
        let trimmed = v.trim();
        if !trimmed.is_empty() {
            node.token_env = trimmed.to_string();
        }
    }
    if let Some(v) = obj.get("tokenFile").and_then(Value::as_str) {
        let trimmed = v.trim();
        if !trimmed.is_empty() {
            node.token_file = expand_home(trimmed);
        }
    }
    if let Some(v) = obj.get("protocolVersion").and_then(Value::as_i64) {
        if v != i64::from(NODE_PROTOCOL_VERSION) {
            return Err(V2Error::Config(format!(
                "v2bot.node.protocolVersion must be {NODE_PROTOCOL_VERSION}, got {v}"
            )));
        }
        node.protocol_version = NODE_PROTOCOL_VERSION;
    }
    if let Some(v) = obj.get("features") {
        let Some(items) = v.as_array() else {
            return Err(V2Error::Config(
                "v2bot.node.features must be an array of strings".into(),
            ));
        };
        let mut features: Vec<String> = Vec::new();
        for item in items {
            let Some(name) = item.as_str().map(str::trim).filter(|s| !s.is_empty()) else {
                return Err(V2Error::Config(
                    "v2bot.node.features must contain non-empty strings".into(),
                ));
            };
            // 未知能力位忽略（前向兼容）；已知能力按协议表过滤去重。
            if super::protocol::CAPABILITIES.contains(&name) && !features.iter().any(|f| f == name)
            {
                features.push(name.to_string());
            }
        }
        node.features = features;
    }
    if let Some(v) = obj.get("heartbeatSec").and_then(Value::as_u64) {
        node.heartbeat_sec = v.clamp(5, 300);
    }
    if let Some(v) = obj.get("reconnectMinMs").and_then(Value::as_u64) {
        node.reconnect_min_ms = v.clamp(100, 60_000);
    }
    if let Some(v) = obj.get("reconnectMaxMs").and_then(Value::as_u64) {
        node.reconnect_max_ms = v.clamp(1000, 600_000);
    }
    if node.reconnect_max_ms < node.reconnect_min_ms {
        node.reconnect_max_ms = node.reconnect_min_ms;
    }
    if let Some(v) = obj.get("reportSchedule").and_then(Value::as_bool) {
        node.report_schedule = v;
    }
    if let Some(v) = obj.get("leaseGraceSec").and_then(Value::as_u64) {
        node.lease_grace_sec = v.min(600);
    }
    if let Some(v) = obj.get("permissionPolicy") {
        let raw = v.as_str().ok_or_else(|| {
            V2Error::Config("v2bot.node.permissionPolicy must be a string".into())
        })?;
        node.permission_policy = PermissionPolicy::parse(raw).ok_or_else(|| {
            V2Error::Config(
                "v2bot.node.permissionPolicy must be one of deny|readonly|allow|ask".into(),
            )
        })?;
    }
    if let Some(v) = obj.get("permissionTimeoutSec") {
        let sec = v.as_u64().ok_or_else(|| {
            V2Error::Config("v2bot.node.permissionTimeoutSec must be an integer".into())
        })?;
        node.permission_timeout_sec =
            sec.clamp(MIN_PERMISSION_TIMEOUT_SEC, MAX_PERMISSION_TIMEOUT_SEC);
    }
    if let Some(v) = obj.get("syncPullMaxPages") {
        let pages = v.as_u64().ok_or_else(|| {
            V2Error::Config("v2bot.node.syncPullMaxPages must be an integer".into())
        })?;
        node.sync_pull_max_pages = pages.clamp(1, MAX_SYNC_PULL_MAX_PAGES);
    }
    // M5.3 / S1：`node.tls`（mode 缺省 off；非法 mode 归一化为 off，与网关口径一致）。
    if let Some(v) = obj.get("tls") {
        if !v.is_null() {
            let Some(tls) = v.as_object() else {
                return Err(V2Error::Config("v2bot.node.tls must be an object".into()));
            };
            if let Some(mode) = tls.get("mode").and_then(Value::as_str) {
                node.tls.mode = normalize_node_tls_mode(mode).to_string();
            }
            if let Some(path) = tls.get("caFile").and_then(Value::as_str) {
                node.tls.ca_file = expand_home(path.trim());
            }
            if let Some(path) = tls.get("certFile").and_then(Value::as_str) {
                node.tls.cert_file = expand_home(path.trim());
            }
            if let Some(path) = tls.get("keyFile").and_then(Value::as_str) {
                node.tls.key_file = expand_home(path.trim());
            }
            if let Some(name) = tls.get("serverName").and_then(Value::as_str) {
                node.tls.server_name = name.trim().to_string();
            }
        }
    }
    if let Some(mode) = obj.get("tlsMode").and_then(Value::as_str) {
        node.tls.mode = normalize_node_tls_mode(mode).to_string();
    }
    // M5.3：环境变量覆盖（`AUTOBOT_V2_NODE_TLS_*`；仅 allow_env 时读取）。
    if allow_env {
        let env_override = |key: &str, target: &mut String| {
            if let Ok(raw) = std::env::var(key) {
                let trimmed = raw.trim();
                if !trimmed.is_empty() {
                    *target = trimmed.to_string();
                }
            }
        };
        let mut env_mode = String::new();
        env_override("AUTOBOT_V2_NODE_TLS_MODE", &mut env_mode);
        if !env_mode.is_empty() {
            node.tls.mode = normalize_node_tls_mode(&env_mode).to_string();
        }
        let mut env_path = String::new();
        env_override("AUTOBOT_V2_NODE_TLS_CA_FILE", &mut env_path);
        if !env_path.is_empty() {
            node.tls.ca_file = expand_home(&env_path);
        }
        env_path.clear();
        env_override("AUTOBOT_V2_NODE_TLS_CERT_FILE", &mut env_path);
        if !env_path.is_empty() {
            node.tls.cert_file = expand_home(&env_path);
        }
        env_path.clear();
        env_override("AUTOBOT_V2_NODE_TLS_KEY_FILE", &mut env_path);
        if !env_path.is_empty() {
            node.tls.key_file = expand_home(&env_path);
        }
        let mut env_name = String::new();
        env_override("AUTOBOT_V2_NODE_TLS_SERVER_NAME", &mut env_name);
        if !env_name.is_empty() {
            node.tls.server_name = env_name;
        }
    }
    if node.enabled {
        if node.url.is_empty() {
            return Err(V2Error::Config(
                "v2bot.node.url is required when node.enabled=true".into(),
            ));
        }
        if !(node.url.starts_with("ws://") || node.url.starts_with("wss://")) {
            return Err(V2Error::Config(
                "v2bot.node.url must start with ws:// or wss://".into(),
            ));
        }
        if !node.features.iter().any(|f| f == "bot.host") {
            return Err(V2Error::Config(
                "v2bot.node.features must include bot.host".into(),
            ));
        }
    }
    Ok(node)
}

/// M5.3：node TLS mode 归一化（大小写/空白不敏感；非法值回退 `off`）。
pub fn normalize_node_tls_mode(raw: &str) -> &'static str {
    match raw.trim().to_ascii_lowercase().as_str() {
        "optional" => "optional",
        "required" => "required",
        _ => "off",
    }
}

fn parse_daemon(section: Option<&Value>) -> V2Result<DaemonConfig> {
    let mut daemon = DaemonConfig::default();
    let Some(value) = section else {
        return Ok(daemon);
    };
    if value.is_null() {
        return Ok(daemon);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("v2bot.daemon must be an object".into()));
    };
    if let Some(v) = obj.get("pollSec").and_then(Value::as_u64) {
        daemon.poll_sec = v.clamp(5, 300);
    }
    if let Some(v) = obj.get("catchUpMax").and_then(Value::as_u64) {
        daemon.catch_up_max = (v as u32).clamp(1, 10);
    }
    if let Some(v) = obj.get("retryMax").and_then(Value::as_u64) {
        daemon.retry_max = (v as u32).min(5);
    }
    if let Some(v) = obj.get("retryBackoffSec").and_then(Value::as_u64) {
        daemon.retry_backoff_sec = v.clamp(10, 3600);
    }
    // R25：并发 worker 数默认 1（保持现状）；超界收敛到 1..=4。
    if let Some(v) = obj.get("concurrency").and_then(Value::as_u64) {
        daemon.concurrency = (v as u32).clamp(1, 4);
    }
    // R25：单轮墙钟预算默认 0（不限）；>0 生效，上限 3600 秒。
    if let Some(v) = obj.get("turnBudgetSec").and_then(Value::as_u64) {
        daemon.turn_budget_sec = v.min(3600);
    }
    Ok(daemon)
}

/// `v2bot.outbox`（M2.3）：缺省用默认值；越界值按固定范围收敛并保持可用。
fn parse_outbox(section: Option<&Value>) -> V2Result<OutboxConfig> {
    let mut outbox = OutboxConfig::default();
    let Some(value) = section else {
        return Ok(outbox);
    };
    if value.is_null() {
        return Ok(outbox);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("v2bot.outbox must be an object".into()));
    };
    if let Some(v) = obj.get("batchSize").and_then(Value::as_u64) {
        outbox.batch_size = (v as usize).clamp(1, 1000);
    }
    if let Some(v) = obj.get("maxRows").and_then(Value::as_u64) {
        outbox.max_rows = (v as usize).min(1_000_000);
    }
    if let Some(v) = obj.get("retentionDays").and_then(Value::as_u64) {
        outbox.retention_days = v.clamp(1, 3650);
    }
    if let Some(v) = obj.get("maxAttempts").and_then(Value::as_u64) {
        outbox.max_attempts = (v as i64).clamp(1, 20);
    }
    if let Some(v) = obj.get("backoffSec").and_then(Value::as_u64) {
        outbox.backoff_sec = v.clamp(1, 86_400);
    }
    Ok(outbox)
}

/// `v2bot.budget`（O6a / R14）：每 bot 日/月预算；0/缺省 = 不限，负数/超界按 clamp 收敛。
fn parse_budget(section: Option<&Value>) -> V2Result<BudgetPolicy> {
    let mut budget = BudgetPolicy::default();
    let Some(value) = section else {
        return Ok(budget);
    };
    if value.is_null() {
        return Ok(budget);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("v2bot.budget must be an object".into()));
    };
    let read = |field: &str, max: i64| -> V2Result<i64> {
        match obj.get(field) {
            None | Some(Value::Null) => Ok(0),
            Some(v) => v
                .as_i64()
                .map(|n| n.clamp(0, max))
                .ok_or_else(|| V2Error::Config(format!("v2bot.budget.{field} must be an integer"))),
        }
    };
    budget.daily_tokens = read("dailyTokens", MAX_BUDGET_TOKENS)?;
    budget.monthly_tokens = read("monthlyTokens", MAX_BUDGET_TOKENS)?;
    budget.daily_micros = read("dailyMicros", MAX_BUDGET_MICROS)?;
    budget.monthly_micros = read("monthlyMicros", MAX_BUDGET_MICROS)?;
    Ok(budget)
}

/// `v2bot.pricing`（O6a / R14）：`{ "<model>": { inPer1M, outPer1M, cachedPer1M? } }`。
///
/// 价格为 **USD per 1M tokens**（可小数，非负）；`cachedPer1M` 可省略（缺省按输入价）。
/// 默认空表：不估算费用，仅统计 token。
fn parse_pricing(section: Option<&Value>) -> V2Result<PricingConfig> {
    let mut pricing = PricingConfig::default();
    let Some(value) = section else {
        return Ok(pricing);
    };
    if value.is_null() {
        return Ok(pricing);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("v2bot.pricing must be an object".into()));
    };
    for (model, raw) in obj {
        let model_name = model.trim();
        if model_name.is_empty() {
            return Err(V2Error::Config("v2bot.pricing model name is empty".into()));
        }
        let Some(fields) = raw.as_object() else {
            return Err(V2Error::Config(format!(
                "v2bot.pricing.{model_name} must be an object"
            )));
        };
        let number = |field: &str, required: bool| -> V2Result<Option<f64>> {
            match fields.get(field) {
                None | Some(Value::Null) if !required => Ok(None),
                Some(v) => match v.as_f64() {
                    Some(n) if n.is_finite() && n >= 0.0 => Ok(Some(n)),
                    _ => Err(V2Error::Config(format!(
                        "v2bot.pricing.{model_name}.{field} must be a non-negative number"
                    ))),
                },
                None => Err(V2Error::Config(format!(
                    "v2bot.pricing.{model_name}.{field} is required"
                ))),
            }
        };
        let in_per_1m = number("inPer1M", true)?.unwrap_or(0.0);
        let out_per_1m = number("outPer1M", true)?.unwrap_or(0.0);
        let cached_per_1m = number("cachedPer1M", false)?;
        pricing.models.insert(
            model_name.to_string(),
            ModelPrice {
                in_per_1m,
                out_per_1m,
                cached_per_1m,
            },
        );
    }
    Ok(pricing)
}

/// `v2bot.tools`（M2.4）：缺省保持 M1 行为（read 开、其它默认开、exec 关）；
/// 越界值收敛到固定范围。
fn parse_tools(section: Option<&Value>, workspace_root: &str) -> V2Result<ToolPolicy> {
    let mut policy = ToolPolicy::new(workspace_root);
    let Some(value) = section else {
        return Ok(policy);
    };
    if value.is_null() {
        return Ok(policy);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("v2bot.tools must be an object".into()));
    };
    if let Some(v) = obj.get("allowWrite").and_then(Value::as_bool) {
        policy.allow_write = v;
    }
    if let Some(v) = obj.get("allowListDir").and_then(Value::as_bool) {
        policy.allow_list_dir = v;
    }
    if let Some(v) = obj.get("allowStat").and_then(Value::as_bool) {
        policy.allow_stat = v;
    }
    if let Some(v) = obj.get("maxWriteBytes").and_then(Value::as_u64) {
        policy.max_write_bytes = (v as usize).clamp(1, LIMIT_MAX_WRITE_BYTES);
    }
    if let Some(v) = obj.get("maxListEntries").and_then(Value::as_u64) {
        policy.max_list_entries = (v as usize).clamp(1, LIMIT_MAX_LIST_ENTRIES);
    }
    policy.exec = parse_exec(obj.get("exec"))?;
    if let Some(v) = obj.get("memory") {
        policy.memory = parse_memory_tools(v)?;
    }
    Ok(policy)
}

/// `v2bot.tools.memory`（R8）：`enabled`（默认 false，保持既有默认工具清单）与
/// `write`（`ask|allow|deny`，默认 `ask`）。非法值 → 中文配置错误。
fn parse_memory_tools(value: &Value) -> V2Result<super::tools::MemoryToolPolicy> {
    let mut mem = super::tools::MemoryToolPolicy::default();
    if value.is_null() {
        return Ok(mem);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config(
            "v2bot.tools.memory must be an object".into(),
        ));
    };
    if let Some(v) = obj.get("enabled").and_then(Value::as_bool) {
        mem.enabled = v;
    }
    if let Some(v) = obj.get("write") {
        let Some(raw) = v.as_str() else {
            return Err(V2Error::Config(
                "v2bot.tools.memory.write must be a string (ask|allow|deny)".into(),
            ));
        };
        let Some(policy) = MemoryWritePolicy::parse(raw) else {
            return Err(V2Error::Config(
                "v2bot.tools.memory.write must be one of ask|allow|deny".into(),
            ));
        };
        mem.write = policy;
    }
    Ok(mem)
}

fn parse_exec(section: Option<&Value>) -> V2Result<ExecPolicy> {
    let mut exec = ExecPolicy::default();
    let Some(value) = section else {
        return Ok(exec);
    };
    if value.is_null() {
        return Ok(exec);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("v2bot.tools.exec must be an object".into()));
    };
    if let Some(v) = obj.get("enabled").and_then(Value::as_bool) {
        exec.enabled = v;
    }
    if let Some(v) = obj.get("allow") {
        let Some(items) = v.as_array() else {
            return Err(V2Error::Config(
                "v2bot.tools.exec.allow must be an array of command names".into(),
            ));
        };
        let mut allow: Vec<String> = Vec::new();
        for item in items {
            let Some(name) = item.as_str().map(str::trim).filter(|s| !s.is_empty()) else {
                return Err(V2Error::Config(
                    "v2bot.tools.exec.allow must contain non-empty strings".into(),
                ));
            };
            if !allow.iter().any(|a| a == name) {
                allow.push(name.to_string());
            }
        }
        exec.allow = allow;
    }
    if let Some(v) = obj.get("timeoutSec").and_then(Value::as_u64) {
        exec.timeout_sec = v.clamp(1, LIMIT_EXEC_TIMEOUT_SEC);
    }
    if let Some(v) = obj.get("maxOutputBytes").and_then(Value::as_u64) {
        exec.max_output_bytes = (v as usize).clamp(1, LIMIT_MAX_OUTPUT_BYTES);
    }
    if let Some(v) = obj.get("path").and_then(Value::as_str) {
        let trimmed = v.trim();
        if !trimmed.is_empty() {
            exec.path = Some(trimmed.to_string());
        }
    }
    if let Some(v) = obj.get("sandbox") {
        exec.sandbox = parse_exec_sandbox(v)?;
    }
    Ok(exec)
}

/// O5d / R20：`v2bot.tools.exec.sandbox`（`mode` 默认 `off`，`allowUnsafe` 默认 false，
/// `dockerImage` 默认 `debian:stable-slim`）；非法值 → 中文配置错误。
fn parse_exec_sandbox(value: &Value) -> V2Result<super::sandbox::ExecSandboxPolicy> {
    use super::sandbox::{ExecSandboxPolicy, SandboxMode};
    let mut sandbox = ExecSandboxPolicy::default();
    if value.is_null() {
        return Ok(sandbox);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config(
            "v2bot.tools.exec.sandbox must be an object".into(),
        ));
    };
    if let Some(v) = obj.get("mode") {
        let Some(raw) = v.as_str() else {
            return Err(V2Error::Config(
                "v2bot.tools.exec.sandbox.mode must be a string (off|auto|bwrap|landlock|docker)"
                    .into(),
            ));
        };
        let Some(mode) = SandboxMode::parse(raw) else {
            return Err(V2Error::Config(
                "v2bot.tools.exec.sandbox.mode must be one of off|auto|bwrap|landlock|docker"
                    .into(),
            ));
        };
        sandbox.mode = mode;
    }
    if let Some(v) = obj.get("allowUnsafe") {
        let Some(flag) = v.as_bool() else {
            return Err(V2Error::Config(
                "v2bot.tools.exec.sandbox.allowUnsafe must be a boolean".into(),
            ));
        };
        sandbox.allow_unsafe = flag;
    }
    if let Some(v) = obj.get("dockerImage") {
        let Some(raw) = v.as_str().map(str::trim).filter(|s| !s.is_empty()) else {
            return Err(V2Error::Config(
                "v2bot.tools.exec.sandbox.dockerImage must be a non-empty string".into(),
            ));
        };
        sandbox.docker_image = raw.to_string();
    }
    Ok(sandbox)
}

/// `v2bot.context`（M2.5）：缺省/null 时返回默认值且 `explicit=false`（回退 M1 `historyLimit`）；
/// 显式提供对象时 `explicit=true` 并按字符预算裁剪；越界值收敛到固定范围。
fn parse_context(section: Option<&Value>) -> V2Result<ContextPolicy> {
    let mut ctx = ContextPolicy::default();
    let Some(value) = section else {
        return Ok(ctx);
    };
    if value.is_null() {
        return Ok(ctx);
    }
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("v2bot.context must be an object".into()));
    };
    ctx.explicit = true;
    if let Some(v) = obj.get("maxChars").and_then(Value::as_u64) {
        ctx.max_chars = (v as usize).clamp(100, LIMIT_MAX_CHARS);
    }
    if let Some(v) = obj.get("toolResultChars").and_then(Value::as_u64) {
        ctx.tool_result_chars = (v as usize).clamp(1, LIMIT_TOOL_RESULT_CHARS);
    }
    if let Some(v) = obj.get("memoryMaxChars").and_then(Value::as_u64) {
        ctx.memory_max_chars = (v as usize).min(LIMIT_MEMORY_MAX_CHARS);
    }
    if let Some(v) = obj.get("memoryProfileMaxChars").and_then(Value::as_u64) {
        ctx.memory_profile_max_chars = (v as usize).min(LIMIT_MEMORY_MAX_CHARS);
    }
    if let Some(v) = obj.get("memoryProjectsMaxChars").and_then(Value::as_u64) {
        ctx.memory_projects_max_chars = (v as usize).min(LIMIT_MEMORY_MAX_CHARS);
    }
    if let Some(v) = obj.get("memoryEpisodicMaxChars").and_then(Value::as_u64) {
        ctx.memory_episodic_max_chars = (v as usize).min(LIMIT_MEMORY_MAX_CHARS);
    }
    if let Some(v) = obj.get("memoryProjectsTopK").and_then(Value::as_u64) {
        ctx.memory_projects_top_k = (v as usize).min(LIMIT_MEMORY_TOP_K);
    }
    if let Some(v) = obj.get("memoryEpisodicTopK").and_then(Value::as_u64) {
        ctx.memory_episodic_top_k = (v as usize).min(LIMIT_MEMORY_TOP_K);
    }
    if let Some(v) = obj.get("titleMaxChars").and_then(Value::as_u64) {
        ctx.title_max_chars = (v as usize).clamp(1, LIMIT_TITLE_MAX_CHARS);
    }
    Ok(ctx)
}

fn parse_bots(section: Option<&Value>) -> V2Result<Vec<BotConfig>> {
    let Some(value) = section else {
        return Ok(Vec::new());
    };
    if value.is_null() {
        return Ok(Vec::new());
    }
    let Some(items) = value.as_array() else {
        return Err(V2Error::Config("v2bot.bots must be an array".into()));
    };
    if items.len() > 100 {
        return Err(V2Error::Config(
            "v2bot.bots supports at most 100 bots".into(),
        ));
    }
    let mut out: Vec<BotConfig> = Vec::with_capacity(items.len());
    for (idx, item) in items.iter().enumerate() {
        let Some(obj) = item.as_object() else {
            return Err(V2Error::Config(format!(
                "v2bot.bots[{idx}] must be an object"
            )));
        };
        let bot_id = obj
            .get("botId")
            .and_then(Value::as_str)
            .map(str::trim)
            .unwrap_or("")
            .to_string();
        validate_bot_id(&bot_id).map_err(|e| V2Error::Config(format!("v2bot.bots[{idx}]: {e}")))?;
        if out.iter().any(|b| b.bot_id == bot_id) {
            return Err(V2Error::Config(format!(
                "duplicate botId in v2bot.bots: {bot_id}"
            )));
        }
        let name = obj
            .get("name")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .to_string();
        let enabled = obj.get("enabled").and_then(Value::as_bool).unwrap_or(true);
        let model = obj
            .get("model")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .to_string();
        let wake_text = obj
            .get("wakeText")
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_string();
        let wake_once = obj
            .get("wakeOnce")
            .and_then(Value::as_bool)
            .unwrap_or(false);
        let wake_cron = parse_cron_entries(obj.get("wakeCron"), &bot_id)?;
        out.push(BotConfig {
            bot_id,
            name,
            enabled,
            model,
            wake_text,
            wake_once,
            wake_cron,
        });
    }
    Ok(out)
}

fn parse_cron_entries(section: Option<&Value>, bot_id: &str) -> V2Result<Vec<CronEntry>> {
    let Some(value) = section else {
        return Ok(Vec::new());
    };
    if value.is_null() {
        return Ok(Vec::new());
    }
    let Some(items) = value.as_array() else {
        return Err(V2Error::Config(format!(
            "v2bot bot {bot_id}: wakeCron must be an array"
        )));
    };
    let mut out: Vec<CronEntry> = Vec::with_capacity(items.len());
    for (idx, item) in items.iter().enumerate() {
        let Some(obj) = item.as_object() else {
            return Err(V2Error::Config(format!(
                "v2bot bot {bot_id}: wakeCron[{idx}] must be an object"
            )));
        };
        let mut id = obj
            .get("id")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .to_string();
        if id.is_empty() {
            id = "default".to_string();
        }
        let expr = obj
            .get("expr")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .to_string();
        let tz = obj
            .get("tz")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .to_string();
        let text = obj
            .get("text")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .to_string();
        let entry = CronEntry { id, expr, tz, text };
        cron::validate_entry(&entry)
            .map_err(|e| V2Error::Config(format!("v2bot bot {bot_id}: wakeCron[{idx}]: {e}")))?;
        if out.iter().any(|e| e.id == entry.id) {
            return Err(V2Error::Config(format!(
                "v2bot bot {bot_id}: duplicate wakeCron id {}",
                entry.id
            )));
        }
        out.push(entry);
    }
    Ok(out)
}

pub(crate) fn validate_bot_id(bot_id: &str) -> Result<(), String> {
    if bot_id.is_empty() {
        return Err("botId is required".into());
    }
    if bot_id.len() > 128 {
        return Err("botId is longer than 128 bytes".into());
    }
    if !bot_id
        .bytes()
        .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-'))
    {
        return Err("botId may only contain [A-Za-z0-9._-]".into());
    }
    Ok(())
}

fn parse_llm(section: &Value, allow_env: bool) -> V2Result<LlmConfig> {
    let base_url = section
        .get("baseUrl")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .unwrap_or_default();

    let model = section
        .get("model")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .unwrap_or_default();

    let inline_key = section
        .get("apiKey")
        .and_then(Value::as_str)
        .map(str::to_string)
        .filter(|s| !s.is_empty());

    let key_env = section
        .get("apiKeyEnv")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(DEFAULT_API_KEY_ENV);

    let timeout_sec = section
        .get("timeoutSec")
        .and_then(Value::as_u64)
        .map(|v| v.clamp(5, 600))
        .unwrap_or(DEFAULT_TIMEOUT_SEC);

    let provider_order = parse_provider_order(section)?;

    let mut api_key = inline_key.unwrap_or_default();
    let env_base = if allow_env {
        env_value("OPENAI_BASE_URL")
    } else {
        None
    };
    let env_model = if allow_env {
        env_value("OPENAI_MODEL")
    } else {
        None
    };
    let env_key = if allow_env {
        env_value("OPENAI_API_KEY")
    } else {
        None
    };

    if allow_env {
        if let Some(v) = env_base {
            return Ok(LlmConfig {
                base_url: v,
                api_key: env_key
                    .or_else(|| {
                        if api_key.is_empty() {
                            env_value(key_env)
                        } else {
                            Some(api_key)
                        }
                    })
                    .unwrap_or_default(),
                model: env_model.unwrap_or(model),
                timeout_sec,
                provider_order: provider_order.clone(),
            });
        }
    }
    if api_key.is_empty() {
        api_key = env_value(key_env).unwrap_or_default();
    }
    Ok(LlmConfig {
        base_url,
        api_key,
        model,
        timeout_sec,
        provider_order,
    })
}

/// R15 / O6b：解析 `v2bot.llm.providerOrder`（provider id 数组；trim、忽略空项、保序去重）。
/// 字段缺省/null = 空数组；类型不对返回带字段名的配置错误。
fn parse_provider_order(section: &Value) -> V2Result<Vec<String>> {
    let Some(raw) = section.get("providerOrder") else {
        return Ok(Vec::new());
    };
    if raw.is_null() {
        return Ok(Vec::new());
    }
    let Some(items) = raw.as_array() else {
        return Err(V2Error::Config(
            "v2bot.llm.providerOrder must be an array of provider ids".into(),
        ));
    };
    let mut order: Vec<String> = Vec::with_capacity(items.len());
    for item in items {
        let Some(id) = item.as_str() else {
            return Err(V2Error::Config(
                "v2bot.llm.providerOrder entries must be strings".into(),
            ));
        };
        let id = id.trim();
        if id.is_empty() {
            continue;
        }
        if !order.iter().any(|existing| existing == id) {
            order.push(id.to_string());
        }
    }
    Ok(order)
}

fn env_value(key: &str) -> Option<String> {
    std::env::var(key)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
}

fn home_dir() -> Option<String> {
    // R24：Windows 上优先 USERPROFILE。Git Bash 的 HOME 常是 `/c/Users/...`（MSYS 形态），
    // 交给 Windows API 会解析成「当前盘符下的 \c\Users\...」，导致 `~/` 展开失败。
    #[cfg(windows)]
    {
        return ["USERPROFILE", "HOME"].iter().find_map(|k| env_value(k));
    }
    #[cfg(not(windows))]
    {
        ["HOME", "USERPROFILE"].iter().find_map(|k| env_value(k))
    }
}

fn expand_home(path: &str) -> String {
    if let Some(rest) = path.strip_prefix("~/").or_else(|| path.strip_prefix("~\\")) {
        if let Some(home) = home_dir() {
            return PathBuf::from(home).join(rest).to_string_lossy().to_string();
        }
    }
    path.to_string()
}

/// 对齐网关 `llmenv.ResolveChatCompletionsURL` 的三条规则。
pub fn resolve_chat_completions_url(base_url: &str) -> String {
    let normalized = base_url.trim().trim_end_matches('/');
    if normalized.is_empty() {
        return String::new();
    }
    if normalized.contains("/chat/completions") {
        return normalized.to_string();
    }
    if normalized.ends_with("/v1") {
        return format!("{normalized}/chat/completions");
    }
    format!("{normalized}/v1/chat/completions")
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn no_section_means_none() {
        let root = json!({"url": "wss://gw/ws/device", "token": "t"});
        assert!(V2BotConfig::from_value(&root, true).unwrap().is_none());
    }

    #[test]
    fn section_disabled_does_not_require_llm() {
        let root = json!({"v2bot": {"enabled": false}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert!(!cfg.enabled);
        assert!(cfg.db_path.ends_with("runtime-v2.db"));
    }

    #[test]
    fn section_enabled_requires_llm_fields() {
        let root = json!({"v2bot": {"llm": {"baseUrl": "https://api.example.com/v1"}}});
        let err = V2BotConfig::from_value(&root, false)
            .unwrap_err()
            .to_string();
        assert!(err.contains("model") || err.contains("apiKey"), "{err}");
        assert!(!err.contains("sk-"));
    }

    #[test]
    fn outbox_defaults_and_clamps() {
        let root = json!({"v2bot": {"enabled": false}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.outbox, OutboxConfig::default());
        assert_eq!(cfg.outbox.retention_days, 7);
        assert_eq!(cfg.outbox.max_rows, 10_000);

        let root = json!({"v2bot": {"enabled": false, "outbox": {
            "batchSize": 0, "maxRows": 9_999_999, "retentionDays": 0,
            "maxAttempts": 99, "backoffSec": 0
        }}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.outbox.batch_size, 1);
        assert_eq!(cfg.outbox.max_rows, 1_000_000);
        assert_eq!(cfg.outbox.retention_days, 1);
        assert_eq!(cfg.outbox.max_attempts, 20);
        assert_eq!(cfg.outbox.backoff_sec, 1);

        let root = json!({"v2bot": {"enabled": false, "outbox": {
            "batchSize": 2, "maxAttempts": 3, "backoffSec": 45
        }}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.outbox.batch_size, 2);
        assert_eq!(cfg.outbox.max_attempts, 3);
        assert_eq!(cfg.outbox.backoff_sec, 45);

        let root = json!({"v2bot": {"enabled": false, "outbox": []}});
        assert!(V2BotConfig::from_value(&root, false).is_err());
    }

    #[test]
    fn env_overrides_only_when_allowed() {
        let root = json!({"v2bot": {"llm": {"baseUrl": "https://a/v1", "model": "m", "apiKey": "inline"}}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.llm.base_url, "https://a/v1");
        assert_eq!(cfg.llm.model, "m");
        // 不读环境：即使外面有 OPENAI_BASE_URL 也不影响
        assert_eq!(cfg.chat_completions_url(), "https://a/v1/chat/completions");
    }

    #[test]
    fn resolve_rules_match_gateway() {
        assert_eq!(
            resolve_chat_completions_url("https://x/v1/chat/completions"),
            "https://x/v1/chat/completions"
        );
        assert_eq!(
            resolve_chat_completions_url("https://x/v1/"),
            "https://x/v1/chat/completions"
        );
        assert_eq!(
            resolve_chat_completions_url("https://x/api"),
            "https://x/api/v1/chat/completions"
        );
        assert_eq!(resolve_chat_completions_url("  "), "");
    }

    #[test]
    fn tz_and_limits_are_clamped() {
        let root = json!({"v2bot": {"tzOffsetMinutes": 9999, "historyLimit": 9999, "toolRounds": 99,
            "llm": {"baseUrl": "https://a", "model": "m", "apiKey": "k"}}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.tz_offset_minutes, 14 * 60);
        assert_eq!(cfg.history_limit, 400);
        assert_eq!(cfg.tool_rounds, 8);
    }

    #[test]
    fn bots_and_daemon_parse_with_defaults() {
        let root = json!({
            "v2bot": {
                "llm": {"baseUrl": "https://x/v1", "model": "m", "apiKey": "k"},
                "bots": [
                    {"botId": "b1", "name": "One", "wakeText": "w", "wakeOnce": true,
                     "wakeCron": [{"id": "m", "expr": "0 9 * * *", "tz": "Asia/Shanghai", "text": "早"}]}
                ],
                "daemon": {"pollSec": 9999, "catchUpMax": 99, "retryMax": 99, "retryBackoffSec": 1}
            }
        });
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.bots.len(), 1);
        assert_eq!(cfg.bots[0].bot_id, "b1");
        assert!(cfg.bots[0].wake_once);
        assert_eq!(cfg.bots[0].wake_cron[0].tz, "Asia/Shanghai");
        assert_eq!(cfg.daemon.poll_sec, 300);
        assert_eq!(cfg.daemon.catch_up_max, 10);
        assert_eq!(cfg.daemon.retry_max, 5);
        assert_eq!(cfg.daemon.retry_backoff_sec, 10);
        // R25：缺省保持现状（串行、预算不限）。
        assert_eq!(cfg.daemon.concurrency, 1);
        assert_eq!(cfg.daemon.turn_budget_sec, 0);
    }

    #[test]
    fn daemon_concurrency_and_turn_budget_clamp() {
        let root = json!({
            "v2bot": {
                "llm": {"baseUrl": "https://x/v1", "model": "m", "apiKey": "k"},
                "daemon": {"concurrency": 99, "turnBudgetSec": 99999}
            }
        });
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.daemon.concurrency, 4);
        assert_eq!(cfg.daemon.turn_budget_sec, 3600);

        let zero = json!({
            "v2bot": {
                "llm": {"baseUrl": "https://x/v1", "model": "m", "apiKey": "k"},
                "daemon": {"concurrency": 0, "turnBudgetSec": 0}
            }
        });
        let cfg = V2BotConfig::from_value(&zero, false).unwrap().unwrap();
        assert_eq!(cfg.daemon.concurrency, 1);
        assert_eq!(cfg.daemon.turn_budget_sec, 0);

        let three = json!({
            "v2bot": {
                "llm": {"baseUrl": "https://x/v1", "model": "m", "apiKey": "k"},
                "daemon": {"concurrency": 3, "turnBudgetSec": 5}
            }
        });
        let cfg = V2BotConfig::from_value(&three, false).unwrap().unwrap();
        assert_eq!(cfg.daemon.concurrency, 3);
        assert_eq!(cfg.daemon.turn_budget_sec, 5);
    }

    #[test]
    fn daemon_retry_bounds_allow_zero_and_cap_backoff() {
        let root = json!({
            "v2bot": {
                "llm": {"baseUrl": "https://x/v1", "model": "m", "apiKey": "k"},
                "daemon": {"retryMax": 0, "retryBackoffSec": 99999}
            }
        });
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.daemon.retry_max, 0);
        assert_eq!(cfg.daemon.retry_backoff_sec, 3600);
        assert_eq!(cfg.daemon.poll_sec, 15);
        assert_eq!(cfg.daemon.catch_up_max, 1);
    }

    #[test]
    fn bots_default_empty_and_bad_shapes_error() {
        let root =
            json!({"v2bot": {"llm": {"baseUrl": "https://x/v1", "model": "m", "apiKey": "k"}}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert!(cfg.bots.is_empty());
        assert_eq!(cfg.daemon, DaemonConfig::default());

        let bad = json!({"v2bot": {"llm": {"baseUrl": "https://x", "model": "m", "apiKey": "k"}, "bots": {}}});
        assert!(V2BotConfig::from_value(&bad, false).is_err());
        let bad_id = json!({"v2bot": {"llm": {"baseUrl": "https://x", "model": "m", "apiKey": "k"},
            "bots": [{"botId": "bad id"}]}});
        assert!(V2BotConfig::from_value(&bad_id, false).is_err());
    }

    #[test]
    fn config_errors_never_contain_api_key() {
        let root =
            json!({"v2bot": {"llm": {"baseUrl": "", "model": "", "apiKey": "super-secret-key"}}});
        let err = V2BotConfig::from_value(&root, false)
            .unwrap_err()
            .to_string();
        assert!(!err.contains("super-secret-key"), "{err}");
    }

    #[test]
    fn lenient_parse_reports_missing_key_without_error() {
        let root = json!({"v2bot": {"llm": {"baseUrl": "https://x/v1", "model": "m"}}});
        assert!(V2BotConfig::from_value(&root, false).is_err());
        let cfg = V2BotConfig::from_value_lenient(&root, false)
            .unwrap()
            .unwrap();
        assert!(cfg.llm.api_key.is_empty());
    }

    #[test]
    fn debug_redacts_api_key() {
        let cfg = LlmConfig {
            base_url: "https://a".into(),
            api_key: "super-secret".into(),
            model: "m".into(),
            timeout_sec: 60,
            provider_order: Vec::new(),
        };
        let dbg = format!("{cfg:?}");
        assert!(!dbg.contains("super-secret"));
        assert!(dbg.contains("<redacted>"));
    }
}
