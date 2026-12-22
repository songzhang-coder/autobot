//! v2-node 协议信封（M3.1）。
//!
//! 与 Go 侧 `apps/server/internal/common/v2proto/envelope.go`、协议文档
//! `docs/ws-v2-node-protocol.md` 以及共享 fixtures `docs/v2-node-fixtures/*.json`
//! 保持同一组字段、校验规则与错误码。浏览器 v4 协议（`ws-v4-protocol.md`）不变。

use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use time::format_description::well_known::Rfc3339;
use time::OffsetDateTime;

/// v2-node 协议主版本。
pub const PROTOCOL_VERSION: u8 = 2;
/// 单帧上限（1 MiB，含编码后的 JSON 字节）。
pub const MAX_FRAME_BYTES: usize = 1024 * 1024;
/// 协议能力位（规范顺序，协商结果按此顺序输出）。
pub const CAPABILITIES: [&str; 5] = [
    "bot.host",
    "bot.offline",
    "provider.push",
    "channel.relay",
    "session.sync",
];
/// 双方都必须支持的能力位。
pub const REQUIRED_CAPABILITY: &str = "bot.host";

const MAX_FIELD_LEN: usize = 128;

/// v2-node 消息类型。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub enum MessageType {
    #[serde(rename = "node.hello")]
    NodeHello,
    #[serde(rename = "node.heartbeat")]
    NodeHeartbeat,
    #[serde(rename = "node.welcome")]
    NodeWelcome,
    #[serde(rename = "node.reject")]
    NodeReject,
    #[serde(rename = "bot.assign")]
    BotAssign,
    #[serde(rename = "bot.revoke")]
    BotRevoke,
    #[serde(rename = "bot.config")]
    BotConfig,
    #[serde(rename = "provider.config")]
    ProviderConfig,
    #[serde(rename = "provider.revoke")]
    ProviderRevoke,
    #[serde(rename = "turn.prompt")]
    TurnPrompt,
    #[serde(rename = "turn.cancel")]
    TurnCancel,
    #[serde(rename = "wake.control")]
    WakeControl,
    #[serde(rename = "permission.response")]
    PermissionResponse,
    #[serde(rename = "turn.event")]
    TurnEvent,
    #[serde(rename = "permission.request")]
    PermissionRequest,
    #[serde(rename = "bot.state")]
    BotState,
    #[serde(rename = "schedule.report")]
    ScheduleReport,
    #[serde(rename = "sync.push")]
    SyncPush,
    #[serde(rename = "sync.pull")]
    SyncPull,
    #[serde(rename = "sync.pull.result")]
    SyncPullResult,
    #[serde(rename = "sync.ack")]
    SyncAck,
    #[serde(rename = "ping")]
    Ping,
    #[serde(rename = "pong")]
    Pong,
    #[serde(rename = "memory.request")]
    MemoryRequest,
    #[serde(rename = "memory.response")]
    MemoryResponse,
    #[serde(rename = "wake.history.request")]
    WakeHistoryRequest,
    #[serde(rename = "wake.history.response")]
    WakeHistoryResponse,
}

/// 全部已知消息类型（规范顺序）。
pub const ALL_MESSAGE_TYPES: [MessageType; 27] = [
    MessageType::NodeHello,
    MessageType::NodeHeartbeat,
    MessageType::NodeWelcome,
    MessageType::NodeReject,
    MessageType::BotAssign,
    MessageType::BotRevoke,
    MessageType::BotConfig,
    MessageType::ProviderConfig,
    MessageType::ProviderRevoke,
    MessageType::TurnPrompt,
    MessageType::TurnCancel,
    MessageType::WakeControl,
    MessageType::PermissionResponse,
    MessageType::TurnEvent,
    MessageType::PermissionRequest,
    MessageType::BotState,
    MessageType::ScheduleReport,
    MessageType::SyncPush,
    MessageType::SyncPull,
    MessageType::SyncPullResult,
    MessageType::SyncAck,
    MessageType::Ping,
    MessageType::Pong,
    MessageType::MemoryRequest,
    MessageType::MemoryResponse,
    MessageType::WakeHistoryRequest,
    MessageType::WakeHistoryResponse,
];

impl MessageType {
    /// 线缆上的字符串名。
    pub fn as_str(&self) -> &'static str {
        match self {
            MessageType::NodeHello => "node.hello",
            MessageType::NodeHeartbeat => "node.heartbeat",
            MessageType::NodeWelcome => "node.welcome",
            MessageType::NodeReject => "node.reject",
            MessageType::BotAssign => "bot.assign",
            MessageType::BotRevoke => "bot.revoke",
            MessageType::BotConfig => "bot.config",
            MessageType::ProviderConfig => "provider.config",
            MessageType::ProviderRevoke => "provider.revoke",
            MessageType::TurnPrompt => "turn.prompt",
            MessageType::TurnCancel => "turn.cancel",
            MessageType::WakeControl => "wake.control",
            MessageType::PermissionResponse => "permission.response",
            MessageType::TurnEvent => "turn.event",
            MessageType::PermissionRequest => "permission.request",
            MessageType::BotState => "bot.state",
            MessageType::ScheduleReport => "schedule.report",
            MessageType::SyncPush => "sync.push",
            MessageType::SyncPull => "sync.pull",
            MessageType::SyncPullResult => "sync.pull.result",
            MessageType::SyncAck => "sync.ack",
            MessageType::Ping => "ping",
            MessageType::Pong => "pong",
            MessageType::MemoryRequest => "memory.request",
            MessageType::MemoryResponse => "memory.response",
            MessageType::WakeHistoryRequest => "wake.history.request",
            MessageType::WakeHistoryResponse => "wake.history.response",
        }
    }

    /// 从线缆字符串解析已知类型；未知返回 None。
    pub fn parse(s: &str) -> Option<Self> {
        ALL_MESSAGE_TYPES.iter().copied().find(|t| t.as_str() == s)
    }
}

/// 协议校验错误（`code()` 与 Go 侧 `ValidationError.Code` 一一对应）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ProtocolError {
    FrameTooLarge(usize),
    InvalidJson(String),
    UnsupportedVersion(i64),
    UnknownType(String),
    MissingId,
    MissingNodeId,
    InvalidField(&'static str),
    InvalidData,
    InvalidTs(String),
    InvalidSeq(i64),
    MissingCapability(String),
}

impl ProtocolError {
    /// 稳定错误码（与 Go 侧一致）。
    pub fn code(&self) -> &'static str {
        match self {
            ProtocolError::FrameTooLarge(_) => "frame_too_large",
            ProtocolError::InvalidJson(_) => "invalid_json",
            ProtocolError::UnsupportedVersion(_) => "unsupported_version",
            ProtocolError::UnknownType(_) => "unknown_type",
            ProtocolError::MissingId => "missing_id",
            ProtocolError::MissingNodeId => "missing_node_id",
            ProtocolError::InvalidField(_) => "invalid_field",
            ProtocolError::InvalidData => "invalid_data",
            ProtocolError::InvalidTs(_) => "invalid_ts",
            ProtocolError::InvalidSeq(_) => "invalid_seq",
            ProtocolError::MissingCapability(_) => "missing_capability",
        }
    }
}

impl std::fmt::Display for ProtocolError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            ProtocolError::FrameTooLarge(n) => {
                write!(f, "frame_too_large: {n} bytes exceeds {MAX_FRAME_BYTES}")
            }
            ProtocolError::InvalidJson(msg) => write!(f, "invalid_json: {msg}"),
            ProtocolError::UnsupportedVersion(v) => {
                write!(f, "unsupported_version: {v} (want {PROTOCOL_VERSION})")
            }
            ProtocolError::UnknownType(t) => write!(f, "unknown_type: {t}"),
            ProtocolError::MissingId => write!(f, "missing_id: id is required"),
            ProtocolError::MissingNodeId => write!(f, "missing_node_id: nodeId is required"),
            ProtocolError::InvalidField(name) => write!(f, "invalid_field: {name}"),
            ProtocolError::InvalidData => write!(f, "invalid_data: data must be a JSON object"),
            ProtocolError::InvalidTs(ts) => write!(f, "invalid_ts: {ts}"),
            ProtocolError::InvalidSeq(seq) => write!(f, "invalid_seq: {seq}"),
            ProtocolError::MissingCapability(c) => write!(f, "missing_capability: {c}"),
        }
    }
}

impl std::error::Error for ProtocolError {}

fn is_false(v: &bool) -> bool {
    !*v
}

/// v2-node 统一 JSON 信封。
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct Envelope {
    pub v: u8,
    #[serde(rename = "type")]
    pub msg_type: MessageType,
    pub id: String,
    pub ts: String,
    #[serde(rename = "nodeId")]
    pub node_id: String,
    #[serde(rename = "botId", default, skip_serializing_if = "Option::is_none")]
    pub bot_id: Option<String>,
    #[serde(rename = "sessionId", default, skip_serializing_if = "Option::is_none")]
    pub session_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub seq: Option<i64>,
    #[serde(default, skip_serializing_if = "is_false")]
    pub ack: bool,
    #[serde(
        rename = "idempotencyKey",
        default,
        skip_serializing_if = "Option::is_none"
    )]
    pub idempotency_key: Option<String>,
    pub data: Value,
}

fn validate_field(
    name: &'static str,
    value: &str,
    missing: ProtocolError,
) -> Result<(), ProtocolError> {
    if value.trim().is_empty() {
        return Err(missing);
    }
    if value.chars().count() > MAX_FIELD_LEN
        || value
            .chars()
            .any(|c| c == ' ' || c == '\t' || c == '\r' || c == '\n')
    {
        return Err(ProtocolError::InvalidField(name));
    }
    Ok(())
}

fn optional_string(root: &Value, key: &str) -> Result<Option<String>, ProtocolError> {
    match root.get(key) {
        None | Some(Value::Null) => Ok(None),
        Some(Value::String(s)) => {
            if s.is_empty() {
                Ok(None)
            } else {
                Ok(Some(s.clone()))
            }
        }
        Some(_) => Err(ProtocolError::InvalidField(match key {
            "botId" => "botId",
            "sessionId" => "sessionId",
            "idempotencyKey" => "idempotencyKey",
            _ => "optional",
        })),
    }
}

impl Envelope {
    /// 解析并严格校验一帧 envelope。
    pub fn parse(raw: &str) -> Result<Self, ProtocolError> {
        if raw.len() > MAX_FRAME_BYTES {
            return Err(ProtocolError::FrameTooLarge(raw.len()));
        }
        let root: Value =
            serde_json::from_str(raw).map_err(|e| ProtocolError::InvalidJson(e.to_string()))?;
        if !root.is_object() {
            return Err(ProtocolError::InvalidJson(
                "root must be a JSON object".to_string(),
            ));
        }
        let v = root.get("v").and_then(Value::as_i64).unwrap_or(0);
        if v != i64::from(PROTOCOL_VERSION) {
            return Err(ProtocolError::UnsupportedVersion(v));
        }
        let ty_str = root
            .get("type")
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_string();
        let msg_type = MessageType::parse(&ty_str)
            .ok_or_else(|| ProtocolError::UnknownType(ty_str.clone()))?;
        let id = root
            .get("id")
            .and_then(Value::as_str)
            .ok_or(ProtocolError::MissingId)?;
        validate_field("id", id, ProtocolError::MissingId)?;
        let node_id = root
            .get("nodeId")
            .and_then(Value::as_str)
            .ok_or(ProtocolError::MissingNodeId)?;
        validate_field("nodeId", node_id, ProtocolError::MissingNodeId)?;
        let ts = root
            .get("ts")
            .and_then(Value::as_str)
            .ok_or_else(|| ProtocolError::InvalidTs(String::new()))?;
        if ts.is_empty() || OffsetDateTime::parse(ts, &Rfc3339).is_err() {
            return Err(ProtocolError::InvalidTs(ts.to_string()));
        }
        let data = match root.get("data") {
            Some(Value::Object(obj)) => Value::Object(obj.clone()),
            _ => return Err(ProtocolError::InvalidData),
        };
        let seq = match root.get("seq") {
            None | Some(Value::Null) => None,
            Some(v) => {
                let n = v.as_i64().ok_or(ProtocolError::InvalidField("seq"))?;
                if n < 0 {
                    return Err(ProtocolError::InvalidSeq(n));
                }
                Some(n)
            }
        };
        let ack = match root.get("ack") {
            None | Some(Value::Null) => false,
            Some(Value::Bool(b)) => *b,
            Some(_) => return Err(ProtocolError::InvalidField("ack")),
        };
        Ok(Envelope {
            v: PROTOCOL_VERSION,
            msg_type,
            id: id.to_string(),
            ts: ts.to_string(),
            node_id: node_id.to_string(),
            bot_id: optional_string(&root, "botId")?,
            session_id: optional_string(&root, "sessionId")?,
            seq,
            ack,
            idempotency_key: optional_string(&root, "idempotencyKey")?,
            data,
        })
    }

    /// 编码为 JSON 字符串（可选字段缺省不输出；稳定输出）。
    pub fn encode(&self) -> Result<String, ProtocolError> {
        if !self.data.is_object() {
            return Err(ProtocolError::InvalidData);
        }
        serde_json::to_string(self).map_err(|e| ProtocolError::InvalidJson(e.to_string()))
    }

    /// 返回脱敏副本（Data 经 [`redact_value`]）。
    pub fn redacted(&self) -> Self {
        let mut cp = self.clone();
        cp.data = redact_value(&self.data);
        cp
    }
}

/// 协商能力位：返回双方都支持且在 [`CAPABILITIES`] 白名单内的能力（规范顺序）；
/// 必须包含 `bot.host`，否则返回 `missing_capability`。
pub fn negotiate_capabilities(
    server: &[String],
    client: &[String],
) -> Result<Vec<String>, ProtocolError> {
    let has = |list: &[String], want: &str| list.iter().any(|s| s == want);
    let mut out = Vec::new();
    for cap in CAPABILITIES {
        if has(server, cap) && has(client, cap) {
            out.push(cap.to_string());
        }
    }
    if !has(&out, REQUIRED_CAPABILITY) {
        return Err(ProtocolError::MissingCapability(
            REQUIRED_CAPABILITY.to_string(),
        ));
    }
    Ok(out)
}

fn is_sensitive_key(key: &str) -> bool {
    let normalized: String = key
        .chars()
        .filter(|c| *c != '_' && *c != '-')
        .flat_map(|c| c.to_lowercase())
        .collect();
    matches!(
        normalized.as_str(),
        "apikey" | "authtoken" | "token" | "key" | "secret" | "password" | "authorization"
    )
}

/// 递归脱敏疑似明文凭据：敏感键下的值若不是 `nv1:` 密文则替换为 `"***"`；
/// 非敏感字段原样保留。不修改入参。
pub fn redact_value(value: &Value) -> Value {
    match value {
        Value::Object(map) => {
            let mut out = Map::new();
            for (k, v) in map {
                if is_sensitive_key(k) {
                    let keep = match v {
                        Value::String(s) if s.starts_with("nv1:") => Some(Value::String(s.clone())),
                        _ => None,
                    };
                    out.insert(
                        k.clone(),
                        keep.unwrap_or_else(|| Value::String("***".into())),
                    );
                } else {
                    out.insert(k.clone(), redact_value(v));
                }
            }
            Value::Object(out)
        }
        Value::Array(items) => Value::Array(items.iter().map(redact_value).collect()),
        other => other.clone(),
    }
}
