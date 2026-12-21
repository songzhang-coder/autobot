//! v2-node 客户端（M3.2，`v2-node` feature）：出站连接网关 `/ws/v2/node`。
//!
//! 不监听本地端口（M3-D4）、不修改 v1 `/ws/device`；token 只从 env/0600 文件读取，
//! 不进入日志、status、错误信息。

pub mod client;
pub mod transport;

pub use client::{
    build_hello, handshake, platform_label, resolve_token, run_session, session_loop, Backoff,
    NodeClient, NodeConnector, NodeError, NodeRunSummary, SessionOptions, SessionReport,
    WelcomeInfo,
};
pub use transport::{Transport, WsConnector, WsTransport};

/// 默认 node token 环境变量名（与 `NodeConfig` 默认值一致）。
pub use crate::v2bot::config::DEFAULT_NODE_TOKEN_ENV;
