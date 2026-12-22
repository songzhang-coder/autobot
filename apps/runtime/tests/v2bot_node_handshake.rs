//! M3.2：v2-node 节点身份/握手集成测试（离线，内存双工 + 假 token）。
//!
//! 需要 `--features headless,v2-bot,v2-node`；不访问外网、不使用真实密钥。
//! 先红后绿：N5 退避、N6 秘密不泄露，以及 runtime node 客户端握手/心跳。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::collections::VecDeque;
use std::path::PathBuf;
use std::process::Command;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{mpsc, Arc, Mutex};
use std::time::Duration;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::{NodeConfig, V2BotConfig};
use autoai_runtime::v2bot::node::{
    resolve_token, run_session, Backoff, NodeClient, NodeConnector, NodeError, SessionOptions,
    Transport, WelcomeInfo,
};
use autoai_runtime::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};
use autoai_runtime::v2bot::status;

mod common;
use common::{cleanup, temp_path};

fn bin() -> &'static str {
    env!("CARGO_BIN_EXE_autoai-runtime")
}

fn unique_env_name(tag: &str) -> String {
    static SEQ: AtomicUsize = AtomicUsize::new(0);
    format!(
        "AUTOBOT_TEST_NODE_TOKEN_{}_{}_{}",
        tag.to_uppercase(),
        std::process::id(),
        SEQ.fetch_add(1, Ordering::SeqCst)
    )
}

fn envelope(msg_type: MessageType, node_id: &str, data: Value) -> Envelope {
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type,
        id: format!("srv-{}", msg_type.as_str()),
        ts: "2026-12-21T15:00:00Z".to_string(),
        node_id: node_id.to_string(),
        bot_id: None,
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data,
    }
}

fn welcome_frame(node_id: &str) -> String {
    envelope(
        MessageType::NodeWelcome,
        node_id,
        json!({
            "protocolVersion": 2,
            "heartbeatSec": 20,
            "features": ["bot.host", "provider.push"],
            "maxFrameBytes": 1048576,
            "rateLimitPerSec": 50,
            "assignedBots": []
        }),
    )
    .encode()
    .expect("encode welcome")
}

#[derive(Debug)]
enum InItem {
    Text(String),
    Closed(Option<u16>, String),
}

/// 内存双工传输：发送帧写入 `sent`，接收从 channel 读取（测试脚本预置）。
struct ChannelTransport {
    in_rx: mpsc::Receiver<InItem>,
    /// 保持发送端存活：队列读空后 recv 返回 Timeout（而不是 Disconnected/Closed）。
    _keepalive: mpsc::Sender<InItem>,
    sent: Arc<Mutex<Vec<String>>>,
    closed: Arc<Mutex<Option<(u16, String)>>>,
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

    fn close(&mut self, code: u16, reason: &str) {
        *self.closed.lock().expect("closed") = Some((code, reason.to_string()));
    }
}

fn channel_transport(
    items: Vec<InItem>,
) -> (
    ChannelTransport,
    Arc<Mutex<Vec<String>>>,
    Arc<Mutex<Option<(u16, String)>>>,
) {
    let (tx, rx) = mpsc::channel();
    for item in items {
        tx.send(item).expect("queue inbound");
    }
    let keepalive = tx.clone();
    let sent = Arc::new(Mutex::new(Vec::new()));
    let closed = Arc::new(Mutex::new(None));
    (
        ChannelTransport {
            in_rx: rx,
            _keepalive: keepalive,
            sent: Arc::clone(&sent),
            closed: Arc::clone(&closed),
        },
        sent,
        closed,
    )
}

enum ConnectStep {
    Fail(String),
    Conn(Vec<InItem>),
}

struct ScriptConnector {
    steps: VecDeque<ConnectStep>,
    sent: Vec<Arc<Mutex<Vec<String>>>>,
}

impl ScriptConnector {
    fn new(steps: Vec<ConnectStep>) -> Self {
        Self {
            steps: steps.into(),
            sent: Vec::new(),
        }
    }
}

impl NodeConnector for ScriptConnector {
    fn connect(&mut self, _cfg: &NodeConfig) -> Result<Box<dyn Transport>, NodeError> {
        let Some(step) = self.steps.pop_front() else {
            return Err(NodeError::Transport("script exhausted".into()));
        };
        match step {
            ConnectStep::Fail(msg) => Err(NodeError::Transport(msg)),
            ConnectStep::Conn(items) => {
                let (transport, sent, _closed) = channel_transport(items);
                self.sent.push(sent);
                Ok(Box::new(transport))
            }
        }
    }
}

fn node_cfg(enabled: bool, url: &str) -> NodeConfig {
    NodeConfig {
        enabled,
        url: url.to_string(),
        token_env: unique_env_name("cfg"),
        token_file: String::new(),
        protocol_version: 2,
        features: vec!["bot.host".into(), "provider.push".into()],
        heartbeat_sec: 20,
        reconnect_min_ms: 10,
        reconnect_max_ms: 40,
        report_schedule: true,
        lease_grace_sec: 15,
        permission_policy: autoai_runtime::v2bot::config::PermissionPolicy::Deny,
        permission_timeout_sec: 60,
        sync_pull_max_pages: 20,
        tls: Default::default(),
    }
}

fn v2_config_with_node(node: NodeConfig) -> V2BotConfig {
    let mut cfg = common::config(
        "http://127.0.0.1:9/v1",
        &temp_path("node-cfg.sqlite"),
        &temp_path("node-cfg-ws"),
    );
    cfg.node = node;
    cfg
}

const NODE_ID: &str = "rt-6c2112a44e224a4e";

/// R1：node 配置解析与校验（默认关闭、enabled 必须有 url/合法 scheme/包含 bot.host）。
#[test]
fn r1_config_node_block_parse_and_validation() {
    let base = json!({
        "v2bot": {
            "enabled": false,
            "dbPath": ":memory:",
            "workspaceRoot": "/tmp",
            "llm": {"baseUrl": "http://127.0.0.1:9", "apiKey": "test-key", "model": "m"}
        }
    });
    let cfg = V2BotConfig::from_value(&base, false)
        .expect("parse")
        .expect("v2bot");
    assert!(!cfg.node.enabled);
    assert_eq!(cfg.node.protocol_version, 2);
    assert_eq!(cfg.node.heartbeat_sec, 20);
    assert_eq!(cfg.node.reconnect_min_ms, 1000);
    assert_eq!(cfg.node.reconnect_max_ms, 60000);
    assert_eq!(cfg.node.token_env, "AUTOBOT_NODE_TOKEN");
    assert!(cfg.node.features.iter().any(|c| c == "bot.host"));

    let mut ok = base.clone();
    ok["v2bot"]["node"] = json!({
        "enabled": true,
        "url": "ws://127.0.0.1:18080/ws/v2/node",
        "tokenEnv": "MY_NODE_TOKEN",
        "heartbeatSec": 9999,
        "reconnectMinMs": 1,
        "reconnectMaxMs": 999999,
        "features": ["bot.host", "bogus.cap"]
    });
    let cfg = V2BotConfig::from_value(&ok, false)
        .expect("valid node")
        .expect("v2bot");
    assert!(cfg.node.enabled);
    assert_eq!(cfg.node.url, "ws://127.0.0.1:18080/ws/v2/node");
    assert_eq!(cfg.node.token_env, "MY_NODE_TOKEN");
    assert!(cfg.node.heartbeat_sec <= 300);
    assert!(cfg.node.reconnect_min_ms >= 100);
    assert!(cfg.node.reconnect_max_ms <= 600000);
    assert_eq!(cfg.node.features, vec!["bot.host".to_string()]);

    let mut no_url = ok.clone();
    no_url["v2bot"]["node"]["url"] = json!("");
    assert!(V2BotConfig::from_value(&no_url, false).is_err());

    let mut bad_scheme = ok.clone();
    bad_scheme["v2bot"]["node"]["url"] = json!("http://example.com/ws/v2/node");
    assert!(V2BotConfig::from_value(&bad_scheme, false).is_err());

    let mut bad_version = ok.clone();
    bad_version["v2bot"]["node"]["protocolVersion"] = json!(1);
    assert!(V2BotConfig::from_value(&bad_version, false).is_err());

    let mut no_host = ok.clone();
    no_host["v2bot"]["node"]["features"] = json!(["provider.push"]);
    assert!(V2BotConfig::from_value(&no_host, false).is_err());

    // 未启用时 url 可空。
    let mut disabled = base.clone();
    disabled["v2bot"]["node"] = json!({"enabled": false});
    assert!(V2BotConfig::from_value(&disabled, false).is_ok());
}

/// R2：token 读取顺序 env → 0600 文件；权限不安全的文件拒绝；错误信息不含 token。
#[test]
fn r2_token_resolution_env_and_file_permissions() {
    let secret = "test-node-token-env-7f3a9c";
    let mut cfg = node_cfg(true, "ws://127.0.0.1:9/ws/v2/node");
    assert_eq!(resolve_token(&cfg).expect("missing env ok"), None);

    std::env::set_var(&cfg.token_env, secret);
    let got = resolve_token(&cfg).expect("env token");
    assert_eq!(got.as_deref(), Some(secret));
    std::env::remove_var(&cfg.token_env);

    let file = temp_path("node-token");
    std::fs::write(&file, format!("{secret}\n")).expect("write token file");
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&file, std::fs::Permissions::from_mode(0o600)).expect("chmod 600");
    }
    cfg.token_file = file.to_string_lossy().to_string();
    assert_eq!(
        resolve_token(&cfg).expect("file token").as_deref(),
        Some(secret)
    );

    // 环境变量优先于文件。
    std::env::set_var(&cfg.token_env, "env-wins-token");
    assert_eq!(
        resolve_token(&cfg).expect("env wins").as_deref(),
        Some("env-wins-token")
    );
    std::env::remove_var(&cfg.token_env);

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&file, std::fs::Permissions::from_mode(0o644)).expect("chmod 644");
        let err = resolve_token(&cfg).expect_err("0644 file must be rejected");
        let text = err.to_string();
        assert!(!text.contains(secret), "error leaks token: {text}");
    }

    let _ = std::fs::remove_file(&file);
    cleanup(&PathBuf::from(&cfg.token_file));
}

/// R3：hello → welcome 握手：hello 字段齐全，welcome 解析正确；ping→pong。
#[test]
fn r3_handshake_hello_welcome_and_ping_pong() {
    let cfg = node_cfg(true, "ws://127.0.0.1:9/ws/v2/node");
    let ping = envelope(MessageType::Ping, NODE_ID, json!({"nonce": "n-77"}))
        .encode()
        .expect("ping");
    let (mut transport, sent, _closed) = channel_transport(vec![
        InItem::Text(ping),
        InItem::Text(welcome_frame(NODE_ID)),
    ]);
    let opts = SessionOptions {
        hello_timeout: Duration::from_millis(200),
        heartbeat_interval: Duration::from_millis(20),
        max_heartbeats: Some(0),
        poll_slice: Duration::from_millis(10),
    };
    let report = run_session(&mut transport, &cfg, NODE_ID, &opts).expect("handshake ok");
    let welcome: &WelcomeInfo = &report.welcome;
    assert_eq!(welcome.protocol_version, 2);
    assert_eq!(welcome.heartbeat_sec, 20);
    assert_eq!(welcome.features, vec!["bot.host", "provider.push"]);
    assert_eq!(welcome.max_frame_bytes, 1048576);
    assert_eq!(welcome.rate_limit_per_sec, 50);

    let frames = sent.lock().expect("sent").clone();
    assert!(
        frames.len() >= 2,
        "expected hello + pong, got {}",
        frames.len()
    );
    let hello = Envelope::parse(&frames[0]).expect("hello envelope");
    assert_eq!(hello.msg_type, MessageType::NodeHello);
    assert_eq!(hello.node_id, NODE_ID);
    assert_eq!(hello.data["protocolVersion"], 2);
    assert_eq!(
        hello.data["platform"],
        autoai_runtime::v2bot::node::platform_label()
    );
    assert_eq!(hello.data["nodeVersion"], env!("CARGO_PKG_VERSION"));
    assert!(hello.data["capabilities"]
        .as_array()
        .expect("caps")
        .contains(&json!("bot.host")));
    let pong = Envelope::parse(&frames[1]).expect("pong envelope");
    assert_eq!(pong.msg_type, MessageType::Pong);
    assert_eq!(pong.data["nonce"], "n-77");
}

/// R4：node.reject 解析为 Rejected 且属于不可重试错误。
#[test]
fn r4_reject_is_fatal_and_redacted() {
    let cfg = node_cfg(true, "ws://127.0.0.1:9/ws/v2/node");
    let reject = envelope(
        MessageType::NodeReject,
        NODE_ID,
        json!({
            "reason": "unsupported_version",
            "supportedVersions": [2],
            "message": "protocolVersion 1 not supported"
        }),
    )
    .encode()
    .expect("reject");
    let (mut transport, _sent, _closed) = channel_transport(vec![InItem::Text(reject)]);
    let opts = SessionOptions::from_config(&cfg);
    let err = run_session(&mut transport, &cfg, NODE_ID, &opts).expect_err("rejected");
    match &err {
        NodeError::Rejected {
            reason,
            supported_versions,
            message,
        } => {
            assert_eq!(reason, "unsupported_version");
            assert_eq!(supported_versions, &vec![2u8]);
            assert!(message.contains("protocolVersion 1"));
        }
        other => panic!("unexpected error: {other:?}"),
    }
    assert!(err.is_fatal());
    assert!(!err.to_string().contains("token"));
}

/// R5：会话循环按间隔发送 node.heartbeat，并响应 ping；max_heartbeats 到达后正常退出。
#[test]
fn r5_heartbeat_frames_sent_and_pong_reply() {
    let cfg = node_cfg(true, "ws://127.0.0.1:9/ws/v2/node");
    let ping = envelope(MessageType::Ping, NODE_ID, json!({"nonce": "hb-ping"}))
        .encode()
        .expect("ping");
    let (mut transport, sent, closed) = channel_transport(vec![
        InItem::Text(welcome_frame(NODE_ID)),
        InItem::Text(ping),
    ]);
    let opts = SessionOptions {
        hello_timeout: Duration::from_millis(200),
        heartbeat_interval: Duration::from_millis(15),
        max_heartbeats: Some(2),
        poll_slice: Duration::from_millis(5),
    };
    let report = run_session(&mut transport, &cfg, NODE_ID, &opts).expect("session ok");
    assert_eq!(report.heartbeats_sent, 2);
    assert_eq!(report.pongs_sent, 1);
    // welcome 在握手阶段已被消费，frames_received 只统计会话循环里读到的后续帧（此处置信 1 个 ping）。
    assert_eq!(report.frames_received, 1);

    let frames = sent.lock().expect("sent").clone();
    let mut heartbeats = 0;
    let mut pongs = 0;
    for raw in &frames {
        let env = Envelope::parse(raw).expect("sent frame parses");
        assert_eq!(env.node_id, NODE_ID);
        match env.msg_type {
            MessageType::NodeHello => {}
            MessageType::NodeHeartbeat => heartbeats += 1,
            MessageType::Pong => {
                pongs += 1;
                assert_eq!(env.data["nonce"], "hb-ping");
            }
            other => panic!("unexpected outbound frame {other:?}"),
        }
    }
    assert_eq!(heartbeats, 2);
    assert_eq!(pongs, 1);
    assert!(
        closed.lock().expect("closed").is_some(),
        "client should close on exit"
    );
}

/// R6：退避序列 1s,2s,4s,…,60s 上限，±20% 抖动范围，收到 welcome 后 reset。
#[test]
fn r6_backoff_sequence_and_jitter_bounds() {
    let mut backoff = Backoff::new(1000, 60000);
    let seq: Vec<u64> = (0..9)
        .map(|_| backoff.next_delay_with(0.0).as_millis() as u64)
        .collect();
    assert_eq!(
        seq,
        vec![1000, 2000, 4000, 8000, 16000, 32000, 60000, 60000, 60000]
    );

    backoff.reset();
    assert_eq!(backoff.attempts(), 0);
    let base = backoff.next_delay_with(0.0).as_millis() as f64;
    assert_eq!(base, 1000.0);

    backoff.reset();
    let hi = backoff.next_delay_with(0.2).as_millis() as f64;
    assert!(hi >= 1200.0 - 1.0 && hi <= 1200.0 + 1.0, "hi={hi}");
    backoff.reset();
    let lo = backoff.next_delay_with(-0.2).as_millis() as f64;
    assert!(lo >= 800.0 - 1.0 && lo <= 800.0 + 1.0, "lo={lo}");
    // 越界抖动被钳制在 ±20%。
    backoff.reset();
    assert!(backoff.next_delay_with(9.0).as_millis() as u64 <= 1200);
    backoff.reset();
    assert!(backoff.next_delay_with(-9.0).as_millis() as u64 >= 800);

    // 默认随机源也在 ±20% 范围内（每次从起点观察 1000ms 的抖动）。
    for _ in 0..20 {
        let mut rand_backoff = Backoff::new(1000, 60000);
        let ms = rand_backoff.next_delay().as_millis() as u64;
        assert!(
            (800..=1200).contains(&ms),
            "jittered delay {ms}ms out of range"
        );
    }
}

/// R7：连接失败/断线按退避重连；收到 welcome 后重置退避；4001 replaced 为不可重试错误。
#[test]
fn r7_client_reconnects_with_backoff_and_stops_on_replaced() {
    let cfg = node_cfg(true, "ws://127.0.0.1:9/ws/v2/node");
    let mut client = NodeClient::new(
        cfg.clone(),
        NODE_ID.to_string(),
        "test-node-token-secret-xyz".to_string(),
        Box::new(ScriptConnector::new(vec![
            ConnectStep::Fail("connection refused".into()),
            ConnectStep::Fail("connection refused".into()),
            ConnectStep::Conn(vec![
                InItem::Text(welcome_frame(NODE_ID)),
                InItem::Closed(Some(4004), "heartbeat_timeout".into()),
            ]),
            ConnectStep::Conn(vec![
                InItem::Text(welcome_frame(NODE_ID)),
                InItem::Closed(Some(4001), "replaced".into()),
            ]),
        ])),
    )
    .without_jitter()
    .with_session_options(SessionOptions {
        hello_timeout: Duration::from_millis(50),
        heartbeat_interval: Duration::from_millis(20),
        max_heartbeats: None,
        poll_slice: Duration::from_millis(5),
    });
    let err = client.run_forever(None).expect_err("replaced is fatal");
    match err {
        NodeError::Closed { code, reason } => {
            assert_eq!(code, Some(4001));
            assert_eq!(reason, "replaced");
        }
        other => panic!("unexpected error: {other:?}"),
    }
    let summary = client.summary();
    assert_eq!(summary.attempts, 4);
    assert_eq!(summary.connect_failures, 2);
    assert_eq!(summary.welcome_count, 2);
    // 1st fail: 10ms; 2nd fail: 20ms; 3rd got welcome → reset → 10ms.
    assert_eq!(summary.backoff_delays_ms, vec![10, 20, 10]);
    for event in &summary.events {
        assert!(
            !event.contains("test-node-token-secret-xyz"),
            "event leaks token: {event}"
        );
        assert!(
            !event.contains("Bearer"),
            "event leaks auth header: {event}"
        );
    }
}

/// R7b：正常会话（welcome + 1 次心跳后按 max_heartbeats 退出）run_forever 返回 Ok。
#[test]
fn r7b_client_normal_session_returns_ok() {
    let cfg = node_cfg(true, "ws://127.0.0.1:9/ws/v2/node");
    let mut client = NodeClient::new(
        cfg,
        NODE_ID.to_string(),
        "test-node-token-secret-xyz".to_string(),
        Box::new(ScriptConnector::new(vec![ConnectStep::Conn(vec![
            InItem::Text(welcome_frame(NODE_ID)),
        ])])),
    )
    .without_jitter()
    .with_session_options(SessionOptions {
        hello_timeout: Duration::from_millis(50),
        heartbeat_interval: Duration::from_millis(15),
        max_heartbeats: Some(1),
        poll_slice: Duration::from_millis(5),
    });
    let summary = client.run_forever(Some(1)).expect("normal session ok");
    assert_eq!(summary.sessions, 1);
    assert_eq!(summary.welcome_count, 1);
    assert!(summary.backoff_delays_ms.is_empty());
}

/// R8：status（JSON/文本）与运行事件都不包含 token 明文。
#[test]
fn r8_status_and_events_never_contain_token() {
    let secret = "test-node-token-status-secret-55aa";
    let node = node_cfg(true, "wss://gateway.example/ws/v2/node");
    std::env::set_var(&node.token_env, secret);
    let cfg = v2_config_with_node(node.clone());
    let report = status::collect_status("/tmp/node-status.json", &cfg).expect("collect status");
    let value = report.to_value();
    let node_json = value.get("node").expect("status.node summary");
    assert_eq!(node_json["configured"], true);
    assert_eq!(node_json["enabled"], true);
    assert_eq!(node_json["tokenConfigured"], true);
    assert_eq!(node_json["url"], "wss://gateway.example/ws/v2/node");
    assert_eq!(node_json["protocolVersion"], 2);
    assert_eq!(node_json["heartbeatSec"], 20);
    let text = report.to_text();
    assert!(text.contains("node: enabled=true"), "text={text}");
    assert!(text.contains("token=configured"), "text={text}");
    for output in [value.to_string(), text] {
        assert!(!output.contains(secret), "status leaks token");
        assert!(
            !output.contains("test-node-token"),
            "status leaks token marker"
        );
    }
    std::env::remove_var(&node.token_env);

    // 无 token 时 status 显示 missing 且不报错。
    let cfg_missing = v2_config_with_node(node);
    let report_missing = status::collect_status("/tmp/node-status.json", &cfg_missing)
        .expect("collect status missing token");
    let value_missing = report_missing.to_value();
    assert_eq!(value_missing["node"]["tokenConfigured"], false);
}

/// R9：--v2-init 模板包含默认关闭的 node 块；--v2-check-config 输出 node 摘要且不泄露 token。
#[test]
fn r9_cli_init_template_and_check_config_node_summary() {
    let cfg_path = temp_path("r9-node.json");
    let _ = std::fs::remove_file(&cfg_path);
    let init = Command::new(bin())
        .args(["--v2-init", "--config"])
        .arg(&cfg_path)
        .args(["--bot-id", "nodebot", "--model", "mock-model"])
        .output()
        .expect("run v2-init");
    assert!(
        init.status.success(),
        "init failed: {}",
        String::from_utf8_lossy(&init.stderr)
    );
    let raw = std::fs::read_to_string(&cfg_path).expect("read template");
    let mut parsed: Value = serde_json::from_str(&raw).expect("template json");
    assert_eq!(parsed["v2bot"]["node"]["enabled"], false);
    assert_eq!(parsed["v2bot"]["node"]["protocolVersion"], 2);
    assert_eq!(parsed["v2bot"]["node"]["heartbeatSec"], 20);
    assert!(parsed["v2bot"]["node"].get("token").is_none());
    assert!(parsed["v2bot"]["node"].get("tokenFile").is_some());
    assert!(!raw.contains("sk-"));

    let token = "test-node-token-cli-secret-9911";
    let env_name = unique_env_name("cli");
    parsed["v2bot"]["node"]["enabled"] = json!(true);
    parsed["v2bot"]["node"]["url"] = json!("ws://127.0.0.1:9/ws/v2/node");
    parsed["v2bot"]["node"]["tokenEnv"] = json!(env_name);
    std::fs::write(&cfg_path, serde_json::to_string_pretty(&parsed).unwrap()).expect("rewrite");

    let check = Command::new(bin())
        .args(["--v2-check-config", "--config"])
        .arg(&cfg_path)
        .env("OPENAI_API_KEY", "test-key")
        .env(&env_name, token)
        .output()
        .expect("run v2-check-config");
    let stdout = String::from_utf8_lossy(&check.stdout);
    let stderr = String::from_utf8_lossy(&check.stderr);
    assert!(
        check.status.success(),
        "check-config failed: stdout={stdout} stderr={stderr}"
    );
    assert!(stdout.contains("node: enabled=true"), "stdout={stdout}");
    assert!(stdout.contains("token=configured"), "stdout={stdout}");
    assert!(
        !stdout.contains(token) && !stderr.contains(token),
        "leaked token"
    );
    let _ = std::fs::remove_file(&cfg_path);
}
