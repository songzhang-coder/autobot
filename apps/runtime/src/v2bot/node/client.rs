//! v2-node 客户端（M3.2）：hello/welcome 握手、心跳、`ping`/`pong`、指数退避重连。
//!
//! 设计要点：
//! - 只出站连接（不监听本地端口，M3-D4）；token 从 env 或 0600 文件读取，绝不进入日志/status/错误；
//! - 握手/会话通过 [`Transport`] 抽象，测试可注入内存双工；
//! - 退避 1s→2s→…→60s（±20% 抖动），收到 `node.welcome` 后重置；
//! - 关闭码 4001 replaced / 4002 auth_revoked / 4003 unsupported_version 为不可重试（进程退出）。

use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{json, Map, Value};

use crate::v2bot::config::NodeConfig;
use crate::v2bot::protocol::{Envelope, MessageType, MAX_FRAME_BYTES, PROTOCOL_VERSION};

use super::transport::Transport;

/// 节点客户端错误。所有变体的 `Display` 都不包含 token 明文。
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum NodeError {
    Config(String),
    Token(String),
    Transport(String),
    Protocol(String),
    Rejected {
        reason: String,
        supported_versions: Vec<u8>,
        message: String,
    },
    Closed {
        code: Option<u16>,
        reason: String,
    },
}

/// 连接上限退避上限（S10 / M5.7）：`too_many_connections` 的指数退避固定封顶 60 秒。
pub const CONNECTION_LIMIT_BACKOFF_MAX_MS: u64 = 60_000;

/// 连接上限退避生效上限：min(配置的 reconnectMaxMs, 60s)。
pub fn connection_limit_backoff_cap(configured_max_ms: u64) -> u64 {
    configured_max_ms.min(CONNECTION_LIMIT_BACKOFF_MAX_MS)
}

impl NodeError {
    /// 是否为连接上限拒绝（S10 / M5.7）：可退避重试，不是致命错误。
    pub fn is_connection_limit(&self) -> bool {
        matches!(
            self,
            NodeError::Rejected { reason, .. } if reason == "too_many_connections"
        )
    }

    /// 不可重试错误：配置/token 错误、其他服务端明确拒绝、被替换/吊销/版本不支持。
    /// `too_many_connections` 例外：网关连接数超限是暂时状态，指数退避重连。
    pub fn is_fatal(&self) -> bool {
        match self {
            NodeError::Config(_) | NodeError::Token(_) => true,
            NodeError::Rejected { .. } => !self.is_connection_limit(),
            NodeError::Closed { code, .. } => matches!(code, Some(4001 | 4002 | 4003)),
            NodeError::Transport(_) | NodeError::Protocol(_) => false,
        }
    }
}

impl std::fmt::Display for NodeError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            NodeError::Config(msg) => write!(f, "node config: {msg}"),
            NodeError::Token(msg) => write!(f, "node token: {msg}"),
            NodeError::Transport(msg) => write!(f, "node transport: {msg}"),
            NodeError::Protocol(msg) => write!(f, "node protocol: {msg}"),
            NodeError::Rejected {
                reason,
                supported_versions,
                message,
            } => {
                let base = format!(
                    "node rejected: reason={reason} supportedVersions={supported_versions:?} message={message}"
                );
                if reason == "too_many_connections" {
                    write!(
                        f,
                        "{base}（网关节点连接数已达上限，runtime 将指数退避重连（最长 60 秒）；请检查是否有重复启动的 runtime 或减少并发节点连接）"
                    )
                } else if matches!(
                    reason.as_str(),
                    "certificate_required"
                        | "certificate_expired"
                        | "certificate_invalid"
                        | "node_mismatch"
                ) {
                    write!(
                        f,
                        "{base}（{}: {}）",
                        reason,
                        super::tls::tls_error_text(reason)
                    )
                } else {
                    write!(f, "{base}")
                }
            }
            NodeError::Closed { code, reason } => match code {
                Some(code) => write!(f, "node closed: code={code} reason={reason}"),
                None => write!(f, "node closed: reason={reason}"),
            },
        }
    }
}

impl std::error::Error for NodeError {}

/// 读取 node token：`node.tokenEnv`（默认 AUTOBOT_NODE_TOKEN）→ `node.tokenFile`（0600）。
/// 未配置返回 `Ok(None)`；文件权限/可读性错误返回 `Err`（错误文本不含 token）。
pub fn resolve_token(cfg: &NodeConfig) -> Result<Option<String>, NodeError> {
    cfg.read_token().map_err(NodeError::Token)
}

/// 节点平台标签（如 `linux-x64`、`darwin-arm64`）。
pub fn platform_label() -> String {
    let arch = match std::env::consts::ARCH {
        "x86_64" => "x64",
        "aarch64" => "arm64",
        other => other,
    };
    format!("{}-{}", std::env::consts::OS, arch)
}

fn next_id(prefix: &str) -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = COUNTER.fetch_add(1, Ordering::SeqCst);
    format!("{prefix}-{nanos:x}-{seq:x}")
}

fn now_rfc3339() -> String {
    use time::format_description::well_known::Rfc3339;
    use time::OffsetDateTime;
    OffsetDateTime::now_utc()
        .format(&Rfc3339)
        .unwrap_or_else(|_| "1970-01-01T00:00:00Z".to_string())
}

fn envelope(msg_type: MessageType, node_id: &str, data: Value) -> Envelope {
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type,
        id: next_id(msg_type.as_str()),
        ts: now_rfc3339(),
        node_id: node_id.to_string(),
        bot_id: None,
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data,
    }
}

/// 构造 `node.hello` 信封（协议版本、节点版本、平台、能力、bot 列表）。
pub fn build_hello(cfg: &NodeConfig, node_id: &str) -> Envelope {
    envelope(
        MessageType::NodeHello,
        node_id,
        json!({
            "protocolVersion": cfg.protocol_version,
            "nodeVersion": env!("CARGO_PKG_VERSION"),
            "platform": platform_label(),
            "capabilities": cfg.features,
            "bots": [],
        }),
    )
}

/// 把处理器提供的字段（如 M3.5 的 `resumeCursor`）合并进 `node.hello.data`。
fn merge_hello_data(hello: &mut Envelope, extra: Option<Value>) {
    let Some(extra) = extra else { return };
    let (Some(base), Some(add)) = (hello.data.as_object_mut(), extra.as_object()) else {
        return;
    };
    for (key, value) in add {
        base.insert(key.clone(), value.clone());
    }
}

/// `node.welcome` 解析结果。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WelcomeInfo {
    pub protocol_version: u8,
    pub heartbeat_sec: u64,
    pub features: Vec<String>,
    pub max_frame_bytes: usize,
    pub rate_limit_per_sec: u32,
    pub assigned_bots: Vec<String>,
}

fn string_array(value: Option<&Value>) -> Vec<String> {
    value
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .filter_map(Value::as_str)
                .map(str::to_string)
                .collect()
        })
        .unwrap_or_default()
}

fn parse_welcome(env: &Envelope) -> Result<WelcomeInfo, NodeError> {
    let data = &env.data;
    let protocol_version = data
        .get("protocolVersion")
        .and_then(Value::as_u64)
        .unwrap_or(0) as u8;
    if protocol_version != PROTOCOL_VERSION {
        return Err(NodeError::Protocol(format!(
            "welcome protocolVersion {protocol_version} (want {PROTOCOL_VERSION})"
        )));
    }
    let heartbeat_sec = data
        .get("heartbeatSec")
        .and_then(Value::as_u64)
        .filter(|v| *v > 0)
        .unwrap_or(20);
    let max_frame_bytes = data
        .get("maxFrameBytes")
        .and_then(Value::as_u64)
        .unwrap_or(MAX_FRAME_BYTES as u64) as usize;
    let rate_limit_per_sec = data
        .get("rateLimitPerSec")
        .and_then(Value::as_u64)
        .unwrap_or(50) as u32;
    Ok(WelcomeInfo {
        protocol_version,
        heartbeat_sec,
        features: string_array(data.get("features")),
        max_frame_bytes,
        rate_limit_per_sec,
        assigned_bots: string_array(data.get("assignedBots")),
    })
}

fn parse_reject(env: &Envelope) -> NodeError {
    let reason = env
        .data
        .get("reason")
        .and_then(Value::as_str)
        .unwrap_or("rejected")
        .to_string();
    let supported_versions = env
        .data
        .get("supportedVersions")
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .filter_map(|v| v.as_u64().map(|n| n as u8))
                .collect()
        })
        .unwrap_or_default();
    let message = env
        .data
        .get("message")
        .and_then(Value::as_str)
        .unwrap_or("")
        .to_string();
    NodeError::Rejected {
        reason,
        supported_versions,
        message,
    }
}

fn send_pong(
    transport: &mut dyn Transport,
    node_id: &str,
    ping: &Envelope,
) -> Result<(), NodeError> {
    let mut data = Map::new();
    if let Some(nonce) = ping.data.get("nonce") {
        data.insert("nonce".to_string(), nonce.clone());
    }
    let pong = envelope(MessageType::Pong, node_id, Value::Object(data));
    let raw = pong
        .encode()
        .map_err(|err| NodeError::Protocol(err.to_string()))?;
    transport.send_text(raw)
}

/// 握手：发送 `node.hello`，等待 `node.welcome`；收到 `node.reject` 返回 [`NodeError::Rejected`]。
pub fn handshake(
    transport: &mut dyn Transport,
    cfg: &NodeConfig,
    node_id: &str,
    timeout: Duration,
) -> Result<WelcomeInfo, NodeError> {
    let hello = build_hello(cfg, node_id);
    handshake_with_hello(transport, hello, node_id, timeout)
}

/// 与 [`handshake`] 相同，但使用调用方构造的 `node.hello`（M3.5：可带 `resumeCursor`）。
pub fn handshake_with_hello(
    transport: &mut dyn Transport,
    hello: Envelope,
    node_id: &str,
    timeout: Duration,
) -> Result<WelcomeInfo, NodeError> {
    let raw = hello
        .encode()
        .map_err(|err| NodeError::Protocol(err.to_string()))?;
    transport.send_text(raw)?;
    let deadline = Instant::now() + timeout;
    loop {
        let remaining = deadline.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            return Err(NodeError::Transport("hello timeout".to_string()));
        }
        match transport.recv_text(remaining)? {
            None => return Err(NodeError::Transport("hello timeout".to_string())),
            Some(text) => {
                let env =
                    Envelope::parse(&text).map_err(|err| NodeError::Protocol(err.to_string()))?;
                match env.msg_type {
                    MessageType::NodeWelcome => {
                        if env.node_id != node_id {
                            return Err(NodeError::Protocol(
                                "welcome nodeId does not match hello".to_string(),
                            ));
                        }
                        return parse_welcome(&env);
                    }
                    MessageType::NodeReject => return Err(parse_reject(&env)),
                    MessageType::Ping => send_pong(transport, node_id, &env)?,
                    _ => {}
                }
            }
        }
    }
}

/// 会话循环选项（默认由 [`NodeConfig`] 生成；测试可缩短心跳/轮询间隔）。
#[derive(Debug, Clone)]
pub struct SessionOptions {
    pub hello_timeout: Duration,
    pub heartbeat_interval: Duration,
    pub max_heartbeats: Option<usize>,
    pub poll_slice: Duration,
}

impl SessionOptions {
    /// 由配置生成默认会话选项：握手 10s、心跳按 `node.heartbeatSec`、无限心跳。
    pub fn from_config(cfg: &NodeConfig) -> Self {
        Self {
            hello_timeout: Duration::from_secs(10),
            heartbeat_interval: Duration::from_secs(cfg.heartbeat_sec.max(1)),
            max_heartbeats: None,
            poll_slice: Duration::from_millis(250),
        }
    }
}

/// 会话帧处理器（M3.3 起）：处理入站业务帧并在心跳/轮询时生成回发帧。
pub trait SessionHandler {
    /// 处理一帧入站消息（bot.assign/bot.config/bot.revoke/...），返回要立即回发的帧。
    fn handle_frame(&mut self, env: &Envelope, now: i64) -> Result<Vec<Envelope>, NodeError>;
    /// 心跳/周期钩子：续租本地租约、上报去抖后的 `bot.state`/`schedule.report` 帧。
    fn on_tick(&mut self, now: i64) -> Result<Vec<Envelope>, NodeError>;
    /// 握手附加字段（M3.5：`resumeCursor{botId,lastAckedOutboxId}`）；默认无。
    fn hello_data(&mut self) -> Option<Value> {
        None
    }
    /// 会话轮询钩子（M3.5）：把本地待上送事件构造成 `sync.push` 等帧（默认无）。
    fn poll_outbound(&mut self, _now: i64) -> Result<Vec<Envelope>, NodeError> {
        Ok(Vec::new())
    }
    /// 连接结束/断开钩子（M3.5）：清空本连接 in-flight 跟踪等，便于重连立即补发。
    fn on_disconnect(&mut self) {}
}

/// 默认空处理器（M3.2 握手/心跳测试保持原行为）。
pub struct NoopSessionHandler;

impl SessionHandler for NoopSessionHandler {
    fn handle_frame(&mut self, _env: &Envelope, _now: i64) -> Result<Vec<Envelope>, NodeError> {
        Ok(Vec::new())
    }

    fn on_tick(&mut self, _now: i64) -> Result<Vec<Envelope>, NodeError> {
        Ok(Vec::new())
    }
}

fn send_handler_frames(
    transport: &mut dyn Transport,
    frames: Vec<Envelope>,
    report: &mut SessionReport,
) -> Result<(), NodeError> {
    for frame in frames {
        let raw = frame
            .encode()
            .map_err(|err| NodeError::Protocol(err.to_string()))?;
        transport.send_text(raw)?;
        report.handler_frames_sent += 1;
    }
    Ok(())
}

/// 一次连接的会话摘要。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SessionReport {
    pub welcome: WelcomeInfo,
    pub heartbeats_sent: usize,
    pub pongs_sent: usize,
    pub frames_received: usize,
    pub handler_frames_sent: usize,
    pub close_code: Option<u16>,
    pub close_reason: String,
}

/// 已完成握手后的会话循环：按间隔发 `node.heartbeat`、响应 `ping`、处理服务端关闭。
pub fn session_loop(
    transport: &mut dyn Transport,
    node_id: &str,
    welcome: &WelcomeInfo,
    opts: &SessionOptions,
    stop: &dyn Fn() -> bool,
) -> Result<SessionReport, NodeError> {
    session_loop_with_handler(
        transport,
        node_id,
        welcome,
        opts,
        stop,
        &mut NoopSessionHandler,
    )
}

/// 与 [`session_loop`] 相同，但接入业务帧处理器（M3.3 runtime 应用 bot 分配）。
pub fn session_loop_with_handler(
    transport: &mut dyn Transport,
    node_id: &str,
    welcome: &WelcomeInfo,
    opts: &SessionOptions,
    stop: &dyn Fn() -> bool,
    handler: &mut dyn SessionHandler,
) -> Result<SessionReport, NodeError> {
    let interval = if opts.heartbeat_interval.is_zero() {
        Duration::from_millis(1)
    } else {
        opts.heartbeat_interval
    };
    let poll_slice = opts.poll_slice.max(Duration::from_millis(1));
    let mut report = SessionReport {
        welcome: welcome.clone(),
        heartbeats_sent: 0,
        pongs_sent: 0,
        frames_received: 0,
        handler_frames_sent: 0,
        close_code: None,
        close_reason: String::new(),
    };
    if opts.max_heartbeats == Some(0) {
        transport.close(1000, "client_done");
        report.close_code = Some(1000);
        report.close_reason = "client_done".to_string();
        return Ok(report);
    }
    let initial_frames = handler.on_tick(crate::v2bot::now_secs())?;
    send_handler_frames(transport, initial_frames, &mut report)?;
    let initial_sync = handler.poll_outbound(crate::v2bot::now_secs())?;
    send_handler_frames(transport, initial_sync, &mut report)?;
    let mut next_heartbeat = Instant::now() + interval;
    loop {
        if stop() {
            transport.close(1000, "client_done");
            report.close_code = Some(1000);
            report.close_reason = "client_done".to_string();
            return Ok(report);
        }
        let now = Instant::now();
        if now >= next_heartbeat {
            let heartbeat = envelope(
                MessageType::NodeHeartbeat,
                node_id,
                json!({"lastSeenAt": now_rfc3339()}),
            );
            let raw = heartbeat
                .encode()
                .map_err(|err| NodeError::Protocol(err.to_string()))?;
            transport.send_text(raw)?;
            report.heartbeats_sent += 1;
            let tick_frames = handler.on_tick(crate::v2bot::now_secs())?;
            send_handler_frames(transport, tick_frames, &mut report)?;
            let sync_frames = handler.poll_outbound(crate::v2bot::now_secs())?;
            send_handler_frames(transport, sync_frames, &mut report)?;
            if let Some(max) = opts.max_heartbeats {
                if report.heartbeats_sent >= max {
                    transport.close(1000, "client_done");
                    report.close_code = Some(1000);
                    report.close_reason = "client_done".to_string();
                    return Ok(report);
                }
            }
            next_heartbeat = Instant::now() + interval;
            continue;
        }
        let wait = (next_heartbeat - now).min(poll_slice);
        match transport.recv_text(wait) {
            Ok(None) => {
                let sync_frames = handler.poll_outbound(crate::v2bot::now_secs())?;
                send_handler_frames(transport, sync_frames, &mut report)?;
                continue;
            }
            Ok(Some(text)) => {
                let env =
                    Envelope::parse(&text).map_err(|err| NodeError::Protocol(err.to_string()))?;
                if env.node_id != node_id {
                    return Err(NodeError::Protocol(
                        "frame nodeId does not match connection".to_string(),
                    ));
                }
                report.frames_received += 1;
                match env.msg_type {
                    MessageType::Ping => {
                        send_pong(transport, node_id, &env)?;
                        report.pongs_sent += 1;
                    }
                    MessageType::Pong => {}
                    MessageType::NodeReject => return Err(parse_reject(&env)),
                    MessageType::NodeWelcome => {}
                    _ => {}
                }
                let response = handler.handle_frame(&env, crate::v2bot::now_secs())?;
                send_handler_frames(transport, response, &mut report)?;
                let sync_frames = handler.poll_outbound(crate::v2bot::now_secs())?;
                send_handler_frames(transport, sync_frames, &mut report)?;
            }
            Err(NodeError::Closed { code, reason }) => {
                if code == Some(1000) {
                    report.close_code = code;
                    report.close_reason = reason;
                    return Ok(report);
                }
                return Err(NodeError::Closed { code, reason });
            }
            Err(other) => return Err(other),
        }
    }
}

/// 握手 + 会话循环（测试/单次连接用）。
pub fn run_session(
    transport: &mut dyn Transport,
    cfg: &NodeConfig,
    node_id: &str,
    opts: &SessionOptions,
) -> Result<SessionReport, NodeError> {
    let welcome = handshake(transport, cfg, node_id, opts.hello_timeout)?;
    session_loop(transport, node_id, &welcome, opts, &|| false)
}

/// 指数退避：`min_ms * 2^attempt` 封顶 `max_ms`，抖动按 ±20% 缩放。
#[derive(Debug, Clone)]
pub struct Backoff {
    min_ms: u64,
    max_ms: u64,
    attempt: u32,
}

impl Backoff {
    pub fn new(min_ms: u64, max_ms: u64) -> Self {
        let min_ms = min_ms.max(1);
        let max_ms = max_ms.max(min_ms);
        Self {
            min_ms,
            max_ms,
            attempt: 0,
        }
    }

    pub fn reset(&mut self) {
        self.attempt = 0;
    }

    pub fn attempts(&self) -> u32 {
        self.attempt
    }

    /// 取下一次退避时长（`jitter_ratio` 钳制在 ±0.2）。
    pub fn next_delay_with(&mut self, jitter_ratio: f64) -> Duration {
        let factor = 1u64 << self.attempt.min(30);
        let base = self.min_ms.saturating_mul(factor).min(self.max_ms);
        let jitter = jitter_ratio.clamp(-0.2, 0.2);
        let ms = ((base as f64) * (1.0 + jitter)).round().max(1.0) as u64;
        self.attempt = self.attempt.saturating_add(1);
        Duration::from_millis(ms)
    }

    /// 使用进程内时间源生成 ±20% 抖动。
    pub fn next_delay(&mut self) -> Duration {
        self.next_delay_with(pseudo_jitter())
    }
}

fn pseudo_jitter() -> f64 {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.subsec_nanos())
        .unwrap_or(0);
    (nanos % 1000) as f64 / 1000.0 * 0.4 - 0.2
}

/// 连接器抽象：真实实现 [`super::transport::WsConnector`]，测试注入脚本连接器。
pub trait NodeConnector {
    fn connect(&mut self, cfg: &NodeConfig) -> Result<Box<dyn Transport>, NodeError>;
}

/// 客户端运行摘要（日志事件已脱敏，不含 token）。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct NodeRunSummary {
    pub attempts: u32,
    pub sessions: u32,
    pub welcome_count: u32,
    pub connect_failures: u32,
    pub backoff_delays_ms: Vec<u64>,
    pub events: Vec<String>,
    pub last_error: Option<String>,
}

/// 常驻 node 客户端：连接失败/断线按退避重连；不可重试错误直接返回。
pub struct NodeClient {
    cfg: NodeConfig,
    node_id: String,
    token: String,
    connector: Box<dyn NodeConnector>,
    backoff: Backoff,
    // conn_limit_backoff 专用于 too_many_connections（上限固定 60s，避免连接风暴）。
    conn_limit_backoff: Backoff,
    session_opts: SessionOptions,
    jitter: bool,
    handler: Option<Box<dyn SessionHandler>>,
    summary: NodeRunSummary,
}

impl NodeClient {
    pub fn new(
        cfg: NodeConfig,
        node_id: String,
        token: String,
        connector: Box<dyn NodeConnector>,
    ) -> Self {
        let backoff = Backoff::new(cfg.reconnect_min_ms, cfg.reconnect_max_ms);
        let conn_limit_backoff = Backoff::new(
            cfg.reconnect_min_ms,
            connection_limit_backoff_cap(cfg.reconnect_max_ms),
        );
        let session_opts = SessionOptions::from_config(&cfg);
        Self {
            cfg,
            node_id,
            token,
            connector,
            backoff,
            conn_limit_backoff,
            session_opts,
            jitter: true,
            handler: None,
            summary: NodeRunSummary::default(),
        }
    }

    /// 覆盖会话选项（测试用短心跳/握手超时）。
    pub fn with_session_options(mut self, opts: SessionOptions) -> Self {
        self.session_opts = opts;
        self
    }

    /// 关闭退避抖动（测试断言精确退避序列）。
    pub fn without_jitter(mut self) -> Self {
        self.jitter = false;
        self
    }

    /// 接入会话帧处理器（M3.3 runtime 应用 gateway 下发的 bot 配置/状态上报）。
    pub fn with_handler(mut self, handler: Box<dyn SessionHandler>) -> Self {
        self.handler = Some(handler);
        self
    }

    pub fn summary(&self) -> &NodeRunSummary {
        &self.summary
    }

    fn log_event(&mut self, msg: String) {
        let safe = if self.token.is_empty() {
            msg
        } else {
            msg.replace(&self.token, "***")
        };
        self.summary.events.push(safe);
    }

    fn sleep_backoff(&mut self) {
        let delay = if self.jitter {
            self.backoff.next_delay()
        } else {
            self.backoff.next_delay_with(0.0)
        };
        self.summary
            .backoff_delays_ms
            .push(delay.as_millis() as u64);
        std::thread::sleep(delay);
    }

    /// 按错误类型退避：too_many_connections 走专用退避（封顶 60s），其余走通用退避。
    fn sleep_backoff_for(&mut self, err: &NodeError) {
        if !err.is_connection_limit() {
            self.sleep_backoff();
            return;
        }
        let delay = if self.jitter {
            self.conn_limit_backoff.next_delay()
        } else {
            self.conn_limit_backoff.next_delay_with(0.0)
        };
        self.summary
            .backoff_delays_ms
            .push(delay.as_millis() as u64);
        std::thread::sleep(delay);
    }

    /// 单次连接：connect → handshake → session（返回会话摘要）。
    pub fn run_once(&mut self) -> Result<SessionReport, NodeError> {
        let mut transport = self.connector.connect(&self.cfg)?;
        let mut noop = NoopSessionHandler;
        let handler: &mut dyn SessionHandler = match self.handler.as_deref_mut() {
            Some(h) => h,
            None => &mut noop,
        };
        let mut hello = build_hello(&self.cfg, &self.node_id);
        merge_hello_data(&mut hello, handler.hello_data());
        let welcome = handshake_with_hello(
            transport.as_mut(),
            hello,
            &self.node_id,
            self.session_opts.hello_timeout,
        )?;
        session_loop_with_handler(
            transport.as_mut(),
            &self.node_id,
            &welcome,
            &self.session_opts,
            &|| false,
            handler,
        )
    }

    /// 常驻循环：失败退避重连；致命错误返回 `Err`；`max_sessions` 达到后返回 `Ok`。
    pub fn run_forever(&mut self, max_sessions: Option<u32>) -> Result<NodeRunSummary, NodeError> {
        loop {
            self.summary.attempts += 1;
            let connected = self.connector.connect(&self.cfg);
            let mut transport = match connected {
                Ok(transport) => transport,
                Err(err) => {
                    self.summary.last_error = Some(err.to_string());
                    self.log_event(format!(
                        "event=connect_failed attempt={} error={err}",
                        self.summary.attempts
                    ));
                    if err.is_fatal() {
                        return Err(err);
                    }
                    self.summary.connect_failures += 1;
                    self.sleep_backoff_for(&err);
                    continue;
                }
            };
            let extra = self.handler.as_deref_mut().and_then(|h| h.hello_data());
            let mut hello = build_hello(&self.cfg, &self.node_id);
            merge_hello_data(&mut hello, extra);
            let welcome = match handshake_with_hello(
                transport.as_mut(),
                hello,
                &self.node_id,
                self.session_opts.hello_timeout,
            ) {
                Ok(welcome) => welcome,
                Err(err) => {
                    self.summary.last_error = Some(err.to_string());
                    self.log_event(format!(
                        "event=handshake_failed attempt={} error={err}",
                        self.summary.attempts
                    ));
                    if err.is_fatal() {
                        return Err(err);
                    }
                    self.sleep_backoff_for(&err);
                    continue;
                }
            };
            self.summary.welcome_count += 1;
            self.backoff.reset();
            self.conn_limit_backoff.reset();
            self.log_event(format!(
                "event=welcome node={} heartbeatSec={} features={}",
                self.node_id,
                welcome.heartbeat_sec,
                welcome.features.join(",")
            ));
            let mut noop = NoopSessionHandler;
            let handler: &mut dyn SessionHandler = match self.handler.as_deref_mut() {
                Some(h) => h,
                None => &mut noop,
            };
            let loop_result = session_loop_with_handler(
                transport.as_mut(),
                &self.node_id,
                &welcome,
                &self.session_opts,
                &|| false,
                handler,
            );
            handler.on_disconnect();
            match loop_result {
                Ok(report) => {
                    self.summary.sessions += 1;
                    self.log_event(format!(
                        "event=session_closed heartbeats={} pongs={}",
                        report.heartbeats_sent, report.pongs_sent
                    ));
                    if max_sessions
                        .map(|limit| self.summary.sessions >= limit)
                        .unwrap_or(false)
                    {
                        return Ok(self.summary.clone());
                    }
                    self.sleep_backoff();
                }
                Err(err) => {
                    self.summary.last_error = Some(err.to_string());
                    self.log_event(format!(
                        "event=session_failed attempt={} error={err}",
                        self.summary.attempts
                    ));
                    if err.is_fatal() {
                        return Err(err);
                    }
                    self.sleep_backoff_for(&err);
                }
            }
        }
    }
}
