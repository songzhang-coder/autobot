//! v2 bot 宿主（M1 首刀）：本地 SQLite、定时唤醒、最小 agentloop。
//!
//! 只在 `v2-bot` feature 下编译；不启用该 feature 时 v0.2.x 的构建与行为完全不变。
//! 本模块不连接网关、不修改 `/ws/device` 协议，也不读写 PostgreSQL。

pub mod agent;
pub mod audit;
pub mod config;
pub mod context;
pub mod cron;
#[cfg(feature = "v2-node")]
pub mod crypto;
pub mod db;
pub mod events;
pub mod llm;
pub mod memory;
pub mod migrate;
#[cfg(feature = "v2-node")]
pub mod node;
pub mod onboarding;
pub mod outbox;
pub mod protocol;
#[cfg(feature = "v2-node")]
pub mod provider_store;
pub mod sandbox;
pub mod scheduler;
pub mod selftest;
pub mod status;
pub mod tools;
pub mod turn;
pub mod usage;

use std::fmt;
use std::time::{SystemTime, UNIX_EPOCH};

/// v2 bot 子系统错误。所有变体的 `Display` 都不包含模型密钥。
#[derive(Debug)]
pub enum V2Error {
    Config(String),
    Db(String),
    Llm(String),
    Cron(String),
    Tool(String),
    Io(String),
    Json(String),
    Lock(String),
}

impl fmt::Display for V2Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            V2Error::Config(s) => write!(f, "config: {s}"),
            V2Error::Db(s) => write!(f, "db: {s}"),
            V2Error::Llm(s) => write!(f, "llm: {s}"),
            V2Error::Cron(s) => write!(f, "cron: {s}"),
            V2Error::Tool(s) => write!(f, "tool: {s}"),
            V2Error::Io(s) => write!(f, "io: {s}"),
            V2Error::Json(s) => write!(f, "json: {s}"),
            V2Error::Lock(s) => write!(f, "lock: {s}"),
        }
    }
}

impl std::error::Error for V2Error {}

impl From<rusqlite::Error> for V2Error {
    fn from(err: rusqlite::Error) -> Self {
        V2Error::Db(err.to_string())
    }
}

impl From<std::io::Error> for V2Error {
    fn from(err: std::io::Error) -> Self {
        V2Error::Io(err.to_string())
    }
}

impl From<serde_json::Error> for V2Error {
    fn from(err: serde_json::Error) -> Self {
        V2Error::Json(err.to_string())
    }
}

pub type V2Result<T> = Result<T, V2Error>;

/// 当前 Unix 秒（UTC）。
pub fn now_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

/// epoch 秒 → RFC3339（UTC），用于日志与 selftest 输出。
pub fn format_ts(secs: i64) -> String {
    use time::format_description::well_known::Rfc3339;
    use time::OffsetDateTime;
    OffsetDateTime::from_unix_timestamp(secs)
        .ok()
        .and_then(|t| t.format(&Rfc3339).ok())
        .unwrap_or_else(|| format!("@{secs}"))
}
