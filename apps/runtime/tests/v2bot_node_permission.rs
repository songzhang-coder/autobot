//! M4.4：`ask` 权限策略 —— 工具执行门 + 待决表 + 浏览器答复路由 + 超时/取消拒绝。
//!
//! 需要 `--features headless,v2-bot,v2-node`；不访问外网、不读真实密钥。
//! 覆盖：
//! - P1 `ask` 本地决策分类（只读直放 / write_file+exec 待确认 / 未知工具拒绝 / 非 ask 不拦截）；
//! - P2 `authorize` 出站 `permission.request` 帧形状（requestId/tool/reason/expiresAt/argv/runId，
//!   write_file 只带路径不带 content，帧不含令牌/密钥）；
//! - P3 浏览器 allow → 放行工具执行；deny → `permission denied`；
//! - P4 超时 → `permission timeout`，取消 → `permission cancelled`，待决表清空；
//! - P5 迟到/重复答复忽略；
//! - P6 会话级端到端：`turn.prompt` → 工具调用触发 `permission.request` → 浏览器 allow/deny
//!   → 工具执行/拒绝，事件与本地消息可核对。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::{PermissionPolicy, V2BotConfig};
use autoai_runtime::v2bot::db::{BotRow, Db, OutboxRow};
use autoai_runtime::v2bot::node::{
    NodeSession, PermissionGate, PermissionVerdict, ASK_TOOLS, READONLY_TOOLS,
};
use autoai_runtime::v2bot::now_secs;
use autoai_runtime::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};

mod common;
use common::{cleanup, config, temp_path, workspace, MockLlm};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const TOKEN: &str = "test-node-token";
const API_KEY: &str = "test-key";

fn fixture_path(name: &str) -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../docs/v2-node-fixtures")
        .join(name)
}

fn fixture(name: &str) -> Envelope {
    let raw = std::fs::read_to_string(fixture_path(name)).expect("read fixture");
    Envelope::parse(&raw).expect("parse fixture")
}

fn bot_one() -> BotRow {
    let mut bot = common::bot(None, "");
    bot.bot_id = "bot-1".into();
    bot.name = "bot 1".into();
    bot.model = "mock-model".into();
    bot
}

fn ask_cfg(tag: &str) -> (MockLlm, V2BotConfig, PathBuf) {
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_1", "type": "function", "function": {"name": "write_file", "arguments": "{\"path\":\"ask-note.txt\",\"content\":\"hello ask\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "工具已完成"}}]}),
    ]);
    let db_path = temp_path(&format!("node-perm-{tag}.sqlite"));
    let ws = workspace(&format!("node-perm-{tag}-ws"));
    let mut cfg = config(&mock.base_url, &db_path, &ws);
    cfg.node.enabled = true;
    cfg.node.permission_policy = PermissionPolicy::Ask;
    cfg.node.permission_timeout_sec = 5;
    (mock, cfg, db_path)
}

fn session_for(cfg: &V2BotConfig, db_path: &Path) -> NodeSession {
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot_one()).expect("upsert bot");
    NodeSession::new(db, cfg.node.clone(), NODE_ID.into(), cfg.tz_offset_minutes)
        .with_token(TOKEN)
        .with_config(cfg.clone())
}

fn payload_of(row: &OutboxRow) -> Value {
    serde_json::from_str(&row.payload).expect("payload json")
}

fn terminal_rows(db: &Db) -> Vec<OutboxRow> {
    db.outbox_rows()
        .expect("outbox rows")
        .into_iter()
        .filter(|row| row.event_type == "turn.event")
        .filter(|row| payload_of(row)["kind"] == "terminal")
        .collect()
}

fn wait_for_terminal(db: &Db, timeout: Duration) -> Vec<OutboxRow> {
    let deadline = Instant::now() + timeout;
    loop {
        let rows = terminal_rows(db);
        if !rows.is_empty() {
            return rows;
        }
        if Instant::now() >= deadline {
            panic!("timeout waiting for turn.terminal");
        }
        std::thread::sleep(Duration::from_millis(20));
    }
}

/// 轮询等待权限门出站队列出现 `permission.request` 帧。
fn wait_for_request_frame(gate: &PermissionGate, timeout: Duration) -> Envelope {
    let deadline = Instant::now() + timeout;
    loop {
        let frames = gate.drain_outbound();
        if let Some(frame) = frames
            .into_iter()
            .find(|f| f.msg_type == MessageType::PermissionRequest)
        {
            return frame;
        }
        if Instant::now() >= deadline {
            panic!("timeout waiting for permission.request frame");
        }
        std::thread::sleep(Duration::from_millis(10));
    }
}

/// 轮询会话 `poll_outbound`，等到 `permission.request` 帧（走真实会话出站路径）。
fn wait_for_session_request(session: &mut NodeSession, timeout: Duration) -> Envelope {
    let deadline = Instant::now() + timeout;
    loop {
        let frames = session
            .build_sync_frames(now_secs())
            .expect("session poll frames");
        if let Some(frame) = frames
            .into_iter()
            .find(|f| f.msg_type == MessageType::PermissionRequest)
        {
            return frame;
        }
        if Instant::now() >= deadline {
            panic!("timeout waiting for session permission.request frame");
        }
        std::thread::sleep(Duration::from_millis(10));
    }
}

fn response_env(request_id: &str, decision: &str) -> Envelope {
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type: MessageType::PermissionResponse,
        id: "perm-resp-1".into(),
        ts: "2026-12-22T01:00:00Z".into(),
        node_id: NODE_ID.into(),
        bot_id: Some("bot-1".into()),
        session_id: Some("s-1".into()),
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({"requestId": request_id, "decision": decision, "by": "browser-user"}),
    }
}

fn write_args() -> Value {
    json!({"path": "ask-note.txt", "content": "hello ask"})
}

/// P1：`ask` 决策分类与非 ask 不拦截。
#[test]
fn p1_ask_decide_matrix_and_non_ask_passthrough() {
    let mut cfg = config(
        "http://127.0.0.1:9",
        &temp_path("node-perm-decide.sqlite"),
        &workspace("node-perm-decide-ws"),
    );
    cfg.node.enabled = true;
    cfg.node.permission_policy = PermissionPolicy::Ask;
    cfg.node.permission_timeout_sec = 5;
    let gate = PermissionGate::from_config(NODE_ID, &cfg.node);
    assert_eq!(gate.policy(), PermissionPolicy::Ask);
    assert_eq!(gate.timeout(), Duration::from_secs(5));

    for tool in READONLY_TOOLS {
        assert_eq!(gate.decide(tool), Some(true), "readonly tool {tool}");
    }
    for tool in ASK_TOOLS {
        assert_eq!(gate.decide(tool), None, "ask tool {tool}");
    }
    assert_eq!(gate.decide("unknown_tool"), Some(false));
    assert_eq!(gate.decide(""), Some(false));

    // 非 ask：工具执行不被拦截（保持 M3 行为）。
    for policy in [
        PermissionPolicy::Deny,
        PermissionPolicy::ReadOnly,
        PermissionPolicy::Allow,
    ] {
        let other = PermissionGate::new(NODE_ID, policy, Duration::from_secs(5));
        let verdict = other.authorize("write_file", &write_args(), "run-1", "bot-1", "s-1", None);
        assert_eq!(verdict, PermissionVerdict::Allow, "policy={policy:?}");
        assert_eq!(other.pending_count(), 0);
        assert!(other.drain_outbound().is_empty());
    }
}

/// P2：`permission.request` 帧形状 + argv 截断（write_file 只带路径）。
#[test]
fn p2_authorize_emits_permission_request_frame() {
    let gate = Arc::new(PermissionGate::new(
        NODE_ID,
        PermissionPolicy::Ask,
        Duration::from_secs(5),
    ));
    let gate2 = Arc::clone(&gate);
    let handle = std::thread::spawn(move || {
        gate2.authorize(
            "write_file",
            &write_args(),
            "run-ask-1",
            "bot-1",
            "s-1",
            None,
        )
    });

    let frame = wait_for_request_frame(&gate, Duration::from_secs(3));
    assert_eq!(frame.msg_type, MessageType::PermissionRequest);
    assert_eq!(frame.v, PROTOCOL_VERSION);
    assert_eq!(frame.node_id, NODE_ID);
    assert_eq!(frame.bot_id.as_deref(), Some("bot-1"));
    assert_eq!(frame.session_id.as_deref(), Some("s-1"));
    assert_eq!(frame.data["tool"], "write_file");
    assert_eq!(frame.data["runId"], "run-ask-1");
    assert_eq!(
        frame.data["reason"],
        "ask policy requires browser confirmation"
    );
    let request_id = frame.data["requestId"]
        .as_str()
        .expect("requestId")
        .to_string();
    assert!(request_id.starts_with("perm-"), "requestId={request_id}");
    let expires_at = frame.data["expiresAt"]
        .as_str()
        .expect("expiresAt")
        .to_string();
    assert!(expires_at.ends_with('Z'), "expiresAt={expires_at}");
    // write_file 的 argv 只含路径，绝不包含 content。
    assert_eq!(frame.data["argv"], json!(["ask-note.txt"]));
    let encoded = frame.encode().expect("encode request");
    assert!(
        !encoded.contains("hello ask"),
        "argv must omit write content"
    );
    assert!(!encoded.contains(TOKEN), "frame must not leak node token");
    assert!(!encoded.contains(API_KEY), "frame must not leak api key");

    assert!(gate.route_response(&request_id, "deny", "browser-user"));
    let verdict = handle.join().expect("join authorize");
    assert_eq!(
        verdict,
        PermissionVerdict::Deny("permission denied".to_string())
    );
    let stats = gate.stats();
    assert_eq!(stats.requests, 1);
    assert_eq!(stats.denied, 1);
    assert_eq!(stats.allowed, 0);
    assert_eq!(gate.pending_count(), 0);
}

/// P3：浏览器 allow / deny 两种答复。
#[test]
fn p3_browser_allow_and_deny_verdicts() {
    for (decision, expected) in [
        ("allow", PermissionVerdict::Allow),
        ("ALLOW", PermissionVerdict::Allow),
        (
            "deny",
            PermissionVerdict::Deny("permission denied".to_string()),
        ),
        (
            "maybe",
            PermissionVerdict::Deny("permission denied".to_string()),
        ),
    ] {
        let gate = Arc::new(PermissionGate::new(
            NODE_ID,
            PermissionPolicy::Ask,
            Duration::from_secs(5),
        ));
        let gate2 = Arc::clone(&gate);
        let handle = std::thread::spawn(move || {
            gate2.authorize(
                "exec",
                &json!({"argv": ["echo", "hi"]}),
                "run-2",
                "bot-1",
                "s-1",
                None,
            )
        });
        let frame = wait_for_request_frame(&gate, Duration::from_secs(3));
        // exec 的 argv 只保留前 16 项、每项 256 字符。
        assert_eq!(frame.data["argv"], json!(["echo", "hi"]));
        let request_id = frame.data["requestId"].as_str().unwrap().to_string();
        assert!(gate.route_response(&request_id, decision, "browser-user"));
        let verdict = handle.join().expect("join");
        assert_eq!(verdict, expected, "decision={decision}");
        let stats = gate.stats();
        assert_eq!(stats.requests, 1);
        assert_eq!(gate.pending_count(), 0);
        // 迟到/重复答复一律忽略。
        assert!(!gate.route_response(&request_id, "allow", "browser-user"));
    }
}

/// P4：超时与取消都拒绝且清空待决表。
#[test]
fn p4_timeout_and_cancel_deny() {
    // 超时：300ms 内无答复 → permission timeout。
    let gate = PermissionGate::new(NODE_ID, PermissionPolicy::Ask, Duration::from_millis(300));
    let started = Instant::now();
    let verdict = gate.authorize("write_file", &write_args(), "run-3", "bot-1", "s-1", None);
    assert_eq!(
        verdict,
        PermissionVerdict::Deny("permission timeout".to_string())
    );
    assert!(started.elapsed() >= Duration::from_millis(280));
    let stats = gate.stats();
    assert_eq!(stats.requests, 1);
    assert_eq!(stats.timeouts, 1);
    assert_eq!(gate.pending_count(), 0);

    // 取消：置取消令牌后等待方尽快返回 permission cancelled，工具不执行。
    let gate = Arc::new(PermissionGate::new(
        NODE_ID,
        PermissionPolicy::Ask,
        Duration::from_secs(5),
    ));
    let cancel = Arc::new(AtomicBool::new(false));
    let gate2 = Arc::clone(&gate);
    let cancel2 = Arc::clone(&cancel);
    let handle = std::thread::spawn(move || {
        gate2.authorize(
            "exec",
            &json!({"argv": ["true"]}),
            "run-4",
            "bot-1",
            "s-1",
            Some(cancel2.as_ref()),
        )
    });
    let _frame = wait_for_request_frame(&gate, Duration::from_secs(3));
    cancel.store(true, Ordering::SeqCst);
    let verdict = handle.join().expect("join cancel");
    assert_eq!(
        verdict,
        PermissionVerdict::Deny("permission cancelled".to_string())
    );
    let stats = gate.stats();
    assert_eq!(stats.cancelled, 1);
    assert_eq!(gate.pending_count(), 0);
}

/// P5：未知/空 requestId 的答复不唤醒任何等待方。
#[test]
fn p5_unknown_response_is_ignored() {
    let gate = PermissionGate::new(NODE_ID, PermissionPolicy::Ask, Duration::from_secs(1));
    assert!(!gate.route_response("perm-unknown", "allow", "browser-user"));
    assert!(!gate.route_response("", "allow", "browser-user"));
    assert_eq!(gate.pending_count(), 0);
    assert!(gate.drain_outbound().is_empty());
}

/// P6：会话级端到端 —— `turn.prompt` 工具调用经浏览器 allow/deny 才执行。
#[test]
fn p6_session_turn_ask_allow_executes_tool() {
    let (_mock, cfg, db_path) = ask_cfg("allow");
    let mut session = session_for(&cfg, &db_path);
    let prompt = fixture("turn_prompt.json");
    let now = now_secs();
    assert!(session
        .apply_frame(&prompt, now)
        .expect("prompt")
        .is_empty());

    let frame = wait_for_session_request(&mut session, Duration::from_secs(5));
    let request_id = frame.data["requestId"].as_str().unwrap().to_string();
    assert_eq!(frame.idempotency_key, None);
    assert_eq!(frame.data["tool"], "write_file");
    // live-only：请求帧不写 outbox。
    assert!(terminal_rows(session.db()).is_empty());
    session
        .apply_frame(&response_env(&request_id, "allow"), now)
        .expect("apply allow");

    let rows = wait_for_terminal(session.db(), Duration::from_secs(5));
    let last = payload_of(rows.last().unwrap());
    assert_eq!(last["data"]["status"], "ok");
    let perm_stats = session.permission_gate().stats();
    assert_eq!(perm_stats.requests, 1);
    assert_eq!(perm_stats.allowed, 1);
    // 会话统计在出站轮询时与权限门同步（turn 线程随后更新 gate）。
    let _ = session
        .build_sync_frames(now_secs())
        .expect("refresh stats");
    assert_eq!(session.stats().permission_requests, 1);
    assert_eq!(session.stats().permission_allowed, 1);
    assert_eq!(session.stats().permission_denied, 0);

    // 工具实际执行：工作区文件写入，工具消息不含 ERROR。
    let ws = PathBuf::from(&cfg.tools.workspace_root);
    let written = std::fs::read_to_string(ws.join("ask-note.txt")).expect("file written");
    assert_eq!(written, "hello ask");
    let session_id = session
        .db()
        .latest_session("bot-1")
        .unwrap()
        .expect("session");
    let tail = session.db().messages_tail(&session_id, 10).expect("tail");
    let roles: Vec<&str> = tail.iter().map(|m| m.role.as_str()).collect();
    assert_eq!(roles, vec!["user", "assistant", "tool", "assistant"]);
    let tool_msg = tail
        .iter()
        .find(|m| m.role == "tool")
        .expect("tool message");
    assert!(
        !tool_msg.content.contains("ERROR:"),
        "tool should have run: {}",
        tool_msg.content
    );
    // 重复答复（已消费）不影响结果。
    assert!(!session
        .permission_gate()
        .route_response(&request_id, "deny", "browser-user"));
    cleanup(&db_path);
}

#[test]
fn p6_session_turn_ask_deny_blocks_tool() {
    let (_mock, cfg, db_path) = ask_cfg("deny");
    let mut session = session_for(&cfg, &db_path);
    let prompt = fixture("turn_prompt.json");
    let now = now_secs();
    assert!(session
        .apply_frame(&prompt, now)
        .expect("prompt")
        .is_empty());

    let frame = wait_for_session_request(&mut session, Duration::from_secs(5));
    let request_id = frame.data["requestId"].as_str().unwrap().to_string();
    session
        .apply_frame(&response_env(&request_id, "deny"), now)
        .expect("apply deny");

    let rows = wait_for_terminal(session.db(), Duration::from_secs(5));
    let last = payload_of(rows.last().unwrap());
    assert_eq!(last["data"]["status"], "ok");
    let perm_stats = session.permission_gate().stats();
    assert_eq!(perm_stats.requests, 1);
    assert_eq!(perm_stats.denied, 1);
    let _ = session
        .build_sync_frames(now_secs())
        .expect("refresh stats");
    assert_eq!(session.stats().permission_requests, 1);
    assert_eq!(session.stats().permission_denied, 1);
    assert_eq!(session.stats().permission_allowed, 0);

    // 工具被拒绝：文件不存在，工具消息为 ERROR: permission denied。
    let ws = PathBuf::from(&cfg.tools.workspace_root);
    assert!(
        !ws.join("ask-note.txt").exists(),
        "denied tool must not write"
    );
    let session_id = session
        .db()
        .latest_session("bot-1")
        .unwrap()
        .expect("session");
    let tail = session.db().messages_tail(&session_id, 10).expect("tail");
    let tool_msg = tail
        .iter()
        .find(|m| m.role == "tool")
        .expect("tool message");
    assert_eq!(tool_msg.content, "ERROR: permission denied");
    cleanup(&db_path);
}
