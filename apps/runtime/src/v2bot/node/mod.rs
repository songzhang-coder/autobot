//! v2-node 客户端（M3.2，`v2-node` feature）：出站连接网关 `/ws/v2/node`。
//!
//! 不监听本地端口（M3-D4）、不修改 v1 `/ws/device`；token 只从 env/0600 文件读取，
//! 不进入日志、status、错误信息。

pub mod assign;
pub mod client;
pub mod memory;
pub mod permission;
pub mod provider;
pub mod state;
pub mod sync;
pub mod tls;
pub mod transport;
pub mod turn_handler;
pub mod wake_history;

pub use assign::{
    apply_bot_assign, apply_bot_config, apply_bot_frame, apply_bot_revoke, ApplyOutcome,
    AssignAction, DEFAULT_LEASE_SEC, SOURCE_GATEWAY, SOURCE_LOCAL,
};
pub use client::{
    build_hello, handshake, handshake_with_hello, platform_label, resolve_token, run_session,
    session_loop, session_loop_with_handler, Backoff, NodeClient, NodeConnector, NodeError,
    NodeRunSummary, NoopSessionHandler, SessionHandler, SessionOptions, SessionReport, WelcomeInfo,
};
pub use permission::{
    permission_argv, PermissionGate, PermissionStats, PermissionVerdict, ASK_TOOLS,
    DEFAULT_ASK_TIMEOUT_SEC, READONLY_TOOLS,
};
pub use provider::{
    apply_provider_frame, apply_provider_frame_with_grace, ProviderAction, ProviderOutcome,
};
pub use state::{
    bot_state_data, derive_state, schedule_report_data, NodeSession, SessionStats, StateReporter,
};
pub use sync::{
    build_sync_pushes, handle_sync_ack, pending_turn_events, AckOutcome, SyncTracker,
    SYNC_PUSH_MAX_EVENTS, SYNC_RETRY_AFTER,
};
pub use tls::{
    build_client_config, cert_expiry, classify_tls_error, guard_transport, node_error_text,
    normalize_mode, tls_connect_error, tls_error_text, CertExpiry,
};
pub use transport::{Transport, WsConnector, WsTransport};
pub use turn_handler::{
    emit_terminal_only, handle_turn_cancel, handle_turn_prompt, persist_events, prompt_bot_id,
    prompt_idempotency_key, ActiveRuns, PromptAction, PromptOutcome, MAX_PROMPT_BYTES,
    OUTBOX_TYPE_TURN_EVENT,
};

/// 默认 node token 环境变量名（与 `NodeConfig` 默认值一致）。
pub use crate::v2bot::config::DEFAULT_NODE_TOKEN_ENV;
