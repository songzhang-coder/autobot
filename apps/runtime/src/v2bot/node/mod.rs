//! v2-node 客户端（M3.2，`v2-node` feature）：出站连接网关 `/ws/v2/node`。
//!
//! 不监听本地端口（M3-D4）、不修改 v1 `/ws/device`；token 只从 env/0600 文件读取，
//! 不进入日志、status、错误信息。

pub mod assign;
pub mod client;
pub mod provider;
pub mod state;
pub mod transport;

pub use assign::{
    apply_bot_assign, apply_bot_config, apply_bot_frame, apply_bot_revoke, ApplyOutcome,
    AssignAction, DEFAULT_LEASE_SEC, SOURCE_GATEWAY, SOURCE_LOCAL,
};
pub use client::{
    build_hello, handshake, platform_label, resolve_token, run_session, session_loop,
    session_loop_with_handler, Backoff, NodeClient, NodeConnector, NodeError, NodeRunSummary,
    NoopSessionHandler, SessionHandler, SessionOptions, SessionReport, WelcomeInfo,
};
pub use provider::{apply_provider_frame, ProviderAction, ProviderOutcome};
pub use state::{
    bot_state_data, derive_state, schedule_report_data, NodeSession, SessionStats, StateReporter,
};
pub use transport::{Transport, WsConnector, WsTransport};

/// 默认 node token 环境变量名（与 `NodeConfig` 默认值一致）。
pub use crate::v2bot::config::DEFAULT_NODE_TOKEN_ENV;
