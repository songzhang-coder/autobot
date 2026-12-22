//! M5.7 / S10：节点连接上限拒绝（too_many_connections）的 runtime 侧处理。
//!
//! 需要 `--features headless,v2-bot,v2-node`；离线、内存双工，不使用真实密钥。
//! 断言：拒绝码不可致命（可重试）、中文错误文本、指数退避上限 60s、welcome 后重置退避。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::collections::VecDeque;
use std::sync::mpsc;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::{NodeConfig, PermissionPolicy};
use autoai_runtime::v2bot::node::client::connection_limit_backoff_cap;
use autoai_runtime::v2bot::node::{
    run_session, Backoff, NodeClient, NodeConnector, NodeError, SessionOptions, Transport,
};
use autoai_runtime::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};

const NODE_ID: &str = "rt-m57-node";

#[derive(Debug)]
enum InItem {
    Text(String),
    Closed(Option<u16>, String),
}

struct ChannelTransport {
    in_rx: mpsc::Receiver<InItem>,
    _keepalive: mpsc::Sender<InItem>,
    sent: Arc<Mutex<Vec<String>>>,
}

impl Transport for ChannelTransport {
    fn send_text(&mut self, text: String) -> Result<(), NodeError> {
        self.sent.lock().expect("sent").push(text);
        Ok(())
    }

    fn recv_text(&mut self, timeout: Duration) -> Result<Option<String>, NodeError> {
        match self.in_rx.recv_timeout(timeout) {
            Ok(InItem::Text(text)) => Ok(Some(text)),
            Ok(InItem::Closed(code, reason)) => Err(NodeError::Closed { code, reason }),
            Err(mpsc::RecvTimeoutError::Timeout) => Ok(None),
            Err(mpsc::RecvTimeoutError::Disconnected) => Err(NodeError::Closed {
                code: None,
                reason: "closed".to_string(),
            }),
        }
    }

    fn close(&mut self, _code: u16, _reason: &str) {}
}

fn channel_transport(items: Vec<InItem>) -> (ChannelTransport, Arc<Mutex<Vec<String>>>) {
    let (tx, rx) = mpsc::channel();
    for item in items {
        tx.send(item).expect("queue inbound");
    }
    let keepalive = tx.clone();
    let sent = Arc::new(Mutex::new(Vec::new()));
    (
        ChannelTransport {
            in_rx: rx,
            _keepalive: keepalive,
            sent: Arc::clone(&sent),
        },
        sent,
    )
}

fn envelope(msg_type: MessageType, data: Value) -> Envelope {
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type,
        id: format!("srv-{}", msg_type.as_str()),
        ts: "2026-12-22T13:00:00Z".to_string(),
        node_id: NODE_ID.to_string(),
        bot_id: None,
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data,
    }
}

fn reject_too_many() -> String {
    envelope(
        MessageType::NodeReject,
        json!({
            "code": "too_many_connections",
            "reason": "too_many_connections",
            "message": "节点连接数已达上限，请稍后重试"
        }),
    )
    .encode()
    .expect("encode reject")
}

fn welcome_frame() -> String {
    envelope(
        MessageType::NodeWelcome,
        json!({
            "protocolVersion": 2,
            "heartbeatSec": 20,
            "features": ["bot.host"],
            "maxFrameBytes": 1048576,
            "rateLimitPerSec": 50,
            "assignedBots": []
        }),
    )
    .encode()
    .expect("encode welcome")
}

fn node_cfg(min_ms: u64, max_ms: u64) -> NodeConfig {
    NodeConfig {
        enabled: true,
        url: "ws://127.0.0.1:9/ws/v2/node".into(),
        token_env: "AUTOBOT_TEST_M57_NODE_TOKEN".into(),
        token_file: String::new(),
        protocol_version: 2,
        features: vec!["bot.host".into()],
        heartbeat_sec: 20,
        reconnect_min_ms: min_ms,
        reconnect_max_ms: max_ms,
        report_schedule: true,
        lease_grace_sec: 15,
        permission_policy: PermissionPolicy::Deny,
        permission_timeout_sec: 60,
        sync_pull_max_pages: 20,
        tls: Default::default(),
    }
}

/// CL1：too_many_connections 不是致命错误；Display 带中文下一步；其他 reason 仍致命。
#[test]
fn cl1_too_many_connections_is_retryable_with_chinese_text() {
    let cfg = node_cfg(10, 40);
    let (mut transport, _sent) = channel_transport(vec![InItem::Text(reject_too_many())]);
    let opts = SessionOptions::from_config(&cfg);
    let err = run_session(&mut transport, &cfg, NODE_ID, &opts).expect_err("rejected");
    match &err {
        NodeError::Rejected { reason, .. } => assert_eq!(reason, "too_many_connections"),
        other => panic!("unexpected error: {other:?}"),
    }
    assert!(
        err.is_connection_limit(),
        "should be classified as connection limit"
    );
    assert!(!err.is_fatal(), "too_many_connections must be retryable");
    let text = err.to_string();
    assert!(
        text.contains("连接数已达上限"),
        "missing Chinese context: {text}"
    );
    assert!(
        text.contains("指数退避"),
        "missing Chinese retry text: {text}"
    );
    assert!(text.contains("60 秒"), "missing 60s cap text: {text}");

    let mut generic = NodeError::Rejected {
        reason: "unsupported_version".into(),
        supported_versions: vec![2],
        message: "nope".into(),
    };
    assert!(generic.is_fatal());
    assert!(!generic.is_connection_limit());
    generic = NodeError::Rejected {
        reason: "rate_limited".into(),
        supported_versions: vec![],
        message: "rate".into(),
    };
    assert!(generic.is_fatal());
}

/// CL2：连续两次 too_many_connections 按指数退避（10ms/20ms）后第 3 次握手成功并重置退避。
#[test]
fn cl2_client_backs_off_and_reconnects_after_connection_limit() {
    #[derive(Debug)]
    enum Step {
        Conn(Vec<InItem>),
    }
    struct ScriptConnector {
        steps: VecDeque<Step>,
    }
    impl NodeConnector for ScriptConnector {
        fn connect(&mut self, _cfg: &NodeConfig) -> Result<Box<dyn Transport>, NodeError> {
            match self.steps.pop_front() {
                Some(Step::Conn(items)) => {
                    let (transport, _sent) = channel_transport(items);
                    Ok(Box::new(transport))
                }
                None => Err(NodeError::Transport("script exhausted".into())),
            }
        }
    }
    let mut client = NodeClient::new(
        node_cfg(10, 40),
        NODE_ID.to_string(),
        "test-node-token-m57-secret".to_string(),
        Box::new(ScriptConnector {
            steps: VecDeque::from(vec![
                Step::Conn(vec![InItem::Text(reject_too_many())]),
                Step::Conn(vec![InItem::Text(reject_too_many())]),
                Step::Conn(vec![InItem::Text(welcome_frame())]),
            ]),
        }),
    )
    .without_jitter()
    .with_session_options(SessionOptions {
        hello_timeout: Duration::from_millis(50),
        heartbeat_interval: Duration::from_millis(15),
        max_heartbeats: Some(1),
        poll_slice: Duration::from_millis(5),
    });
    let summary = client
        .run_forever(Some(1))
        .expect("reconnect after limit succeeds");
    assert_eq!(summary.attempts, 3);
    assert_eq!(summary.welcome_count, 1);
    assert_eq!(summary.sessions, 1);
    assert_eq!(summary.backoff_delays_ms, vec![10, 20]);
    assert!(summary
        .events
        .iter()
        .any(|e| e.contains("handshake_failed")));
    assert!(summary
        .events
        .iter()
        .all(|e| !e.contains("test-node-token-m57-secret")));
}

/// CL3：连接上限退避上限固定 60s（即使配置 reconnectMaxMs 更大）；退避序列指数增长后封顶。
#[test]
fn cl3_connection_limit_backoff_caps_at_60s() {
    assert_eq!(connection_limit_backoff_cap(600_000), 60_000);
    assert_eq!(connection_limit_backoff_cap(40), 40);
    let mut backoff = Backoff::new(1000, connection_limit_backoff_cap(600_000));
    let delays: Vec<u64> = (0..8)
        .map(|_| backoff.next_delay_with(0.0).as_millis() as u64)
        .collect();
    assert_eq!(
        delays,
        vec![1000, 2000, 4000, 8000, 16000, 32000, 60000, 60000]
    );
}
