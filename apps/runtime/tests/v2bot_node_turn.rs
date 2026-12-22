//! M3.5：`turn.prompt` / `turn.event` + 幂等 + 重连游标 + outbox 上送 + permission 本地策略。
//!
//! 需要 `--features headless,v2-bot,v2-node`；不访问外网、不读真实密钥。
//! 覆盖：
//! - T1 共享 fixtures 解码与事件形状（turn_prompt / turn_event_item / turn_terminal /
//!   permission_request / sync_push / sync_ack）；
//! - T2 `turn.prompt` → agent 执行（loopback mock LLM）→ 事件落 outbox → `sync.push` →
//!   `sync.ack` 清理 outbox + 推进 `node_cursor` + `node.hello.resumeCursor`；
//! - T3 幂等键去重（重复 prompt 不重复执行）、未知 bot / 非法帧拒绝、自动幂等键前缀；
//! - T4 `turn.cancel` 命中活跃 run 并取消（terminal status=cancelled）；
//! - T5 L9 方向：入站 permission.request 不再回占位响应；非 ask 三档不拦截工具执行；
//!   ask 配置四档 + permissionTimeoutSec 缺省/clamp；fixtures 不含密钥/token；
//! - T6 会话循环内 `sync.push` 上送、ack 后不重发、断开重置 in-flight 可重发、hello 带游标。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::collections::{HashMap, VecDeque};
use std::path::{Path, PathBuf};
use std::sync::{mpsc, Arc, Mutex};
use std::time::{Duration, Instant};

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::{PermissionPolicy, V2BotConfig};
use autoai_runtime::v2bot::db::{BotRow, Db, OutboxRow};
use autoai_runtime::v2bot::node::{
    build_hello, handle_turn_cancel, handle_turn_prompt, handshake_with_hello,
    prompt_idempotency_key, session_loop_with_handler, ActiveRuns, NodeError, NodeSession,
    PermissionGate, PermissionVerdict, PromptAction, SessionHandler, SessionOptions, Transport,
    WelcomeInfo,
};
use autoai_runtime::v2bot::now_secs;
use autoai_runtime::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};
use autoai_runtime::v2bot::turn::{
    EventLog, TurnEvent, EVENT_ITEM_COMPLETED, EVENT_TURN_TERMINAL, KIND_DELTA,
};

mod common;
use common::{cleanup, config, temp_path, workspace, MockLlm, MockReply};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const TOKEN: &str = "test-node-token";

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

fn setup(tag: &str, replies: Vec<MockReply>) -> (MockLlm, V2BotConfig, PathBuf) {
    let mock = MockLlm::start_script(replies);
    let db_path = temp_path(&format!("node-turn-{tag}.sqlite"));
    let ws = workspace(&format!("node-turn-{tag}-ws"));
    let mut cfg = config(&mock.base_url, &db_path, &ws);
    cfg.node.enabled = true;
    cfg.node.permission_policy = PermissionPolicy::Deny;
    (mock, cfg, db_path)
}

fn open_with_bot(_cfg: &V2BotConfig, db_path: &Path) -> Db {
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot_one()).expect("upsert bot");
    db
}

fn session_for(cfg: &V2BotConfig, db: Db) -> NodeSession {
    NodeSession::new(db, cfg.node.clone(), NODE_ID.into(), cfg.tz_offset_minutes)
        .with_token(TOKEN)
        .with_config(cfg.clone())
}

fn turn_event_rows(db: &Db) -> Vec<OutboxRow> {
    db.outbox_rows()
        .expect("outbox rows")
        .into_iter()
        .filter(|row| row.event_type == "turn.event")
        .collect()
}

fn payload_of(row: &OutboxRow) -> Value {
    serde_json::from_str(&row.payload).expect("payload json")
}

/// 轮询等待 outbox 出现 `turn.terminal` 行（文件库由后台线程写入）。
fn wait_for_terminal(db: &Db, timeout: Duration) -> Vec<OutboxRow> {
    let deadline = Instant::now() + timeout;
    loop {
        let rows = turn_event_rows(db);
        if let Some(last) = rows.last() {
            let payload = payload_of(last);
            if payload["kind"] == "terminal" {
                return rows;
            }
        }
        if Instant::now() >= deadline {
            panic!("timeout waiting for turn.terminal, rows={}", rows.len());
        }
        std::thread::sleep(Duration::from_millis(20));
    }
}

/// 轮询等待活跃表释放（`handle_turn_cancel` 返回 `None`，最多等 `timeout`）。
///
/// 后台 turn 线程的顺序是「先 `persist_events` 写 terminal，再 `set_prompt_status`，
/// 最后才从 `active` 表移除」——terminal 落库与活跃表释放之间没有原子性保证，CI 高负载
/// 时可能在两者之间观察到终态，因此对"已结束 run 再取消不命中"必须轮询等待而不是立刻断言。
fn wait_until_active_released(active: &ActiveRuns, cancel: &Envelope, timeout: Duration) -> bool {
    let deadline = Instant::now() + timeout;
    loop {
        if handle_turn_cancel(active, cancel).is_none() {
            return true;
        }
        if Instant::now() >= deadline {
            return false;
        }
        std::thread::sleep(Duration::from_millis(10));
    }
}

fn ack_env(ids: &[i64], cursor: i64) -> Envelope {
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type: MessageType::SyncAck,
        id: "sync-ack-1".into(),
        ts: "2026-12-21T15:00:05Z".into(),
        node_id: NODE_ID.into(),
        bot_id: Some("bot-1".into()),
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({"botId": "bot-1", "cursor": cursor, "ackedIds": ids}),
    }
}

#[test]
fn t1_fixtures_decode_and_event_shape_matches() {
    let prompt = fixture("turn_prompt.json");
    assert_eq!(prompt.msg_type, MessageType::TurnPrompt);
    assert_eq!(prompt.idempotency_key.as_deref(), Some("bot-1:s-1:0001"));
    assert_eq!(prompt.data["text"], "你好，汇报一下待办");
    assert_eq!(prompt.data["botId"], "bot-1");

    let item = fixture("turn_event_item.json");
    assert_eq!(item.msg_type, MessageType::TurnEvent);
    assert_eq!(item.seq, Some(1));
    assert_eq!(item.data["eventId"], "evt-0001");
    assert_eq!(item.data["kind"], "delta");
    assert_eq!(item.data["type"], "item.completed");
    assert_eq!(item.data["seq"], 1);

    let terminal = fixture("turn_terminal.json");
    assert_eq!(terminal.msg_type, MessageType::TurnEvent);
    assert_eq!(terminal.seq, Some(2));
    assert_eq!(terminal.data["kind"], "terminal");
    assert_eq!(terminal.data["type"], "turn.terminal");

    let perm = fixture("permission_request.json");
    assert_eq!(perm.msg_type, MessageType::PermissionRequest);
    assert_eq!(perm.data["requestId"], "perm-1");
    assert_eq!(perm.data["tool"], "exec");

    let push = fixture("sync_push.json");
    assert_eq!(push.msg_type, MessageType::SyncPush);
    assert_eq!(push.data["events"].as_array().map(Vec::len), Some(2));

    let ack = fixture("sync_ack.json");
    assert_eq!(ack.msg_type, MessageType::SyncAck);
    assert_eq!(ack.data["cursor"], 2);
    assert_eq!(ack.data["ackedIds"].as_array().map(Vec::len), Some(2));

    // 我方 turn.event 载荷键集合与 fixture 一致。
    let mut log = EventLog::new("turn-0001");
    let event = log.emit(
        KIND_DELTA,
        EVENT_ITEM_COMPLETED,
        json!({"itemId": "item-1"}),
    );
    let mine = TurnEvent {
        event_id: "evt-fixed".into(),
        run_id: event.run_id.clone(),
        seq: event.seq,
        kind: event.kind.clone(),
        event_type: event.event_type.clone(),
        data: event.data.clone(),
    }
    .to_data();
    let fixture_keys: Vec<&str> = item
        .data
        .as_object()
        .expect("fixture data object")
        .keys()
        .map(String::as_str)
        .collect();
    let mine_keys: Vec<&str> = mine
        .as_object()
        .expect("mine data object")
        .keys()
        .map(String::as_str)
        .collect();
    let mut a = fixture_keys.clone();
    let mut b = mine_keys.clone();
    a.sort_unstable();
    b.sort_unstable();
    assert_eq!(a, b);
    assert_eq!(mine["runId"], "turn-0001");
    assert_eq!(mine["seq"], 1);
}

#[test]
fn t2_prompt_events_outbox_sync_push_ack_cursor_and_resume() {
    let (mock, cfg, db_path) = setup(
        "t2",
        vec![MockReply::ok(json!({
            "choices": [{"message": {"role": "assistant", "content": "MOCK-OK"}}]
        }))],
    );
    let db = open_with_bot(&cfg, &db_path);
    let mut session = session_for(&cfg, db);
    let now = now_secs();

    let prompt = fixture("turn_prompt.json");
    let immediate = session.apply_frame(&prompt, now).expect("apply prompt");
    assert!(immediate.is_empty());
    assert_eq!(session.stats().prompts_accepted, 1);
    assert_eq!(session.stats().prompt_duplicates, 0);

    let rows = wait_for_terminal(session.db(), Duration::from_secs(5));
    assert!(
        rows.len() >= 3,
        "expected item + terminal events, got {}",
        rows.len()
    );

    // 事件 seq 严格递增、eventId 唯一、terminal 在最后。
    let mut last_seq = 0i64;
    let mut ids = Vec::new();
    let mut seen_event_ids = std::collections::HashSet::new();
    let mut all_payload_text = String::new();
    for row in &rows {
        let payload = payload_of(row);
        let seq = payload["seq"].as_i64().expect("seq");
        assert!(seq > last_seq, "seq must be monotonic: {seq} <= {last_seq}");
        last_seq = seq;
        assert!(seen_event_ids.insert(payload["eventId"].as_str().unwrap().to_string()));
        assert_eq!(payload["runId"].as_str().is_some(), true);
        all_payload_text.push_str(&row.payload);
        ids.push(row.id);
    }
    let last = payload_of(rows.last().expect("rows"));
    assert_eq!(last["kind"], "terminal");
    assert_eq!(last["type"], EVENT_TURN_TERMINAL);
    assert_eq!(last["data"]["status"], "ok");
    assert_eq!(last["data"]["promptIdempotencyKey"], "bot-1:s-1:0001");
    assert_eq!(last["data"]["sessionId"], "s-1");
    assert!(
        !all_payload_text.contains(TOKEN),
        "outbox must not leak token"
    );
    assert!(
        !all_payload_text.contains("test-key"),
        "outbox must not leak api key"
    );

    // agent 真实跑了一轮：mock LLM 被调用 1 次，本地消息 2 条（user + assistant）。
    assert_eq!(mock.request_count(), 1);
    let (_, body) = mock.request(0);
    assert!(body.to_string().contains("你好，汇报一下待办"));
    let counts = session.db().counts().expect("counts");
    assert_eq!(counts.messages, 2);
    assert!(session.db().is_prompt_processed("bot-1:s-1:0001").unwrap());

    // sync.push 上送：按 bot 分组，事件携带 outboxId，seq 单调。
    let frames = session.build_sync_frames(now).expect("sync frames");
    assert_eq!(frames.len(), 1);
    let push = &frames[0];
    assert_eq!(push.msg_type, MessageType::SyncPush);
    assert_eq!(push.node_id, NODE_ID);
    assert_eq!(push.data["botId"], "bot-1");
    assert_eq!(push.data["cursor"], 0);
    let events = push.data["events"].as_array().expect("events");
    assert_eq!(events.len(), ids.len());
    for (idx, ev) in events.iter().enumerate() {
        assert_eq!(ev["type"], "turn.event");
        assert_eq!(ev["outboxId"].as_i64(), Some(ids[idx]));
        assert_eq!(ev["payload"]["eventId"], ev["eventId"]);
        assert!(ev["payload"]["kind"].is_string());
    }
    let raw_push = push.encode().expect("encode push");
    assert!(!raw_push.contains(TOKEN));
    assert!(!raw_push.contains("test-key"));
    assert_eq!(
        events
            .iter()
            .map(|e| e["seq"].as_i64().unwrap())
            .collect::<Vec<_>>(),
        {
            let mut seqs: Vec<i64> = rows
                .iter()
                .map(|r| payload_of(r)["seq"].as_i64().unwrap())
                .collect();
            seqs.sort_unstable();
            seqs
        }
    );
    // 同一批在未 ack 前不会重复构建。
    assert!(session.build_sync_frames(now).expect("again").is_empty());
    assert_eq!(session.stats().sync_pushes, 1);
    assert_eq!(session.stats().sync_events_sent, ids.len());

    // sync.ack：标记 sent、推进 node_cursor、hello resumeCursor 带上最后 ack 的 outbox id。
    let ack = ack_env(&ids, last_seq);
    session.apply_frame(&ack, now + 1).expect("apply ack");
    assert_eq!(session.stats().sync_acks, 1);
    assert_eq!(session.stats().sync_acked, ids.len());
    let pending = session
        .db()
        .outbox_listing(Some("pending"), 100)
        .expect("pending");
    assert!(pending.is_empty(), "all acked rows should be sent");
    let max_id = *ids.iter().max().unwrap();
    assert_eq!(session.db().get_node_cursor("bot-1").unwrap(), max_id);
    let hello = session.hello_data().expect("hello data");
    assert_eq!(
        hello,
        json!({"resumeCursor": {"botId": "bot-1", "lastAckedOutboxId": max_id}})
    );
    assert!(session
        .build_sync_frames(now)
        .expect("after ack")
        .is_empty());
    // 重复 ack 幂等：不再增加 acked 计数。
    session.apply_frame(&ack, now + 2).expect("dup ack");
    assert_eq!(session.stats().sync_acked, ids.len());
}

#[test]
fn t3_idempotency_reject_and_auto_key() {
    let (mock, cfg, db_path) = setup(
        "t3",
        vec![MockReply::ok(json!({
            "choices": [{"message": {"role": "assistant", "content": "幂等轮"}}]
        }))],
    );
    let db = open_with_bot(&cfg, &db_path);
    let mut session = session_for(&cfg, db);
    let now = now_secs();

    let prompt = fixture("turn_prompt.json");
    session.apply_frame(&prompt, now).expect("first prompt");
    let first_rows = wait_for_terminal(session.db(), Duration::from_secs(5));
    assert_eq!(
        first_rows.len(),
        6,
        "user/assistant started+delta+completed + terminal"
    );

    // 同幂等键重发：不重复执行、不新增消息，只落一条 duplicate terminal。
    session.apply_frame(&prompt, now + 1).expect("dup prompt");
    assert_eq!(session.stats().prompts_accepted, 1);
    assert_eq!(session.stats().prompt_duplicates, 1);
    std::thread::sleep(Duration::from_millis(120));
    assert_eq!(mock.request_count(), 1);
    assert_eq!(session.db().counts().unwrap().messages, 2);
    let rows = turn_event_rows(session.db());
    assert_eq!(rows.len(), first_rows.len() + 1);
    let dup = payload_of(rows.last().unwrap());
    assert_eq!(dup["kind"], "terminal");
    assert_eq!(dup["data"]["status"], "duplicate");
    assert_eq!(dup["data"]["reason"], "already_processed");
    assert_eq!(dup["data"]["promptIdempotencyKey"], "bot-1:s-1:0001");

    // 未知 bot → rejected + failed terminal（unknown_bot）。
    let mut unknown = fixture("turn_prompt.json");
    unknown.bot_id = Some("bot-404".into());
    unknown.idempotency_key = Some("bot-404:s-1:0001".into());
    unknown.data["botId"] = json!("bot-404");
    unknown.data["idempotencyKey"] = json!("bot-404:s-1:0001");
    session.apply_frame(&unknown, now + 2).expect("unknown bot");
    assert_eq!(session.stats().prompt_rejected, 1);
    let rows = turn_event_rows(session.db());
    let failed = payload_of(rows.last().unwrap());
    assert_eq!(failed["data"]["status"], "failed");
    assert_eq!(failed["data"]["reason"], "unknown_bot");

    // 空文本 → rejected，不落新事件。
    let mut empty = fixture("turn_prompt.json");
    empty.idempotency_key = Some("bot-1:s-1:empty".into());
    empty.data["idempotencyKey"] = json!("bot-1:s-1:empty");
    empty.data["text"] = json!("   ");
    let before = turn_event_rows(session.db()).len();
    session.apply_frame(&empty, now + 3).expect("empty text");
    assert_eq!(session.stats().prompt_rejected, 2);
    assert_eq!(turn_event_rows(session.db()).len(), before);

    // 自动键前缀：缺省 idempotencyKey 生成 `<botId>:<sessionId|->:<id>`。
    let mut auto = fixture("turn_prompt.json");
    auto.idempotency_key = None;
    auto.data.as_object_mut().unwrap().remove("idempotencyKey");
    let key = prompt_idempotency_key(&auto, "bot-1", "s-1");
    assert!(key.starts_with("bot-1:s-1:"), "key={key}");
    let key_no_sess = prompt_idempotency_key(&auto, "bot-1", "");
    assert!(key_no_sess.starts_with("bot-1:-:"), "key={key_no_sess}");

    // 文件库里的幂等表只留一条主键行（重复未插入）。
    assert!(session.db().is_prompt_processed("bot-1:s-1:0001").unwrap());
    cleanup(&db_path);
}

#[test]
fn t4_turn_cancel_marks_active_run_cancelled() {
    let (mock, cfg, db_path) = setup(
        "t4",
        vec![MockReply::ok(json!({
            "choices": [{"message": {"role": "assistant", "content": "不应完成"}}]
        }))
        .with_delay(400)],
    );
    let db = open_with_bot(&cfg, &db_path);
    let active: ActiveRuns = Arc::new(Mutex::new(HashMap::new()));
    let now = now_secs();
    let prompt = fixture("turn_prompt.json");

    let outcome =
        handle_turn_prompt(&db, &cfg, TOKEN, &active, None, &prompt, now).expect("prompt");
    assert_eq!(outcome.action, PromptAction::Accepted);
    let run_id = outcome.run_id.expect("run id");

    let cancel = Envelope {
        v: PROTOCOL_VERSION,
        msg_type: MessageType::TurnCancel,
        id: "cancel-1".into(),
        ts: "2026-12-21T15:00:01Z".into(),
        node_id: NODE_ID.into(),
        bot_id: Some("bot-1".into()),
        session_id: Some("s-1".into()),
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({"botId": "bot-1", "sessionId": "s-1", "runId": run_id}),
    };
    assert_eq!(handle_turn_cancel(&active, &cancel), Some(run_id.clone()));

    let rows = wait_for_terminal(&db, Duration::from_secs(5));
    let last = payload_of(rows.last().unwrap());
    assert_eq!(last["kind"], "terminal");
    assert_eq!(last["runId"], run_id);
    assert_eq!(last["data"]["status"], "cancelled");
    assert_eq!(last["data"]["reason"], "cancelled");
    // 取消后活跃表清空；对已结束 run 再取消不命中（terminal 落库早于活跃表移除，轮询等待释放）。
    assert!(
        wait_until_active_released(&active, &cancel, Duration::from_secs(2)),
        "active run 应在 turn.terminal 落库后释放"
    );
    // 释放后再次取消稳定返回 None。
    assert_eq!(handle_turn_cancel(&active, &cancel), None);
    assert!(mock.request_count() <= 1);
    cleanup(&db_path);
}

#[test]
fn t5_permission_l9_inbound_ignored_and_ask_config() {
    let mut cfg = config(
        "http://127.0.0.1:9",
        &temp_path("node-turn-perm.sqlite"),
        &workspace("node-turn-perm-ws"),
    );
    cfg.node.enabled = true;

    // L9（M4.4）：`permission.request` 方向改为 runtime→gw；网关误发的入站
    // permission.request 不再产生占位 permission.response，也不计入统计。
    cfg.node.permission_policy = PermissionPolicy::Deny;
    let mut deny = NodeSession::new(
        Db::open_in_memory().unwrap(),
        cfg.node.clone(),
        NODE_ID.into(),
        480,
    )
    .with_config(cfg.clone());
    let frames = deny
        .apply_frame(&fixture("permission_request.json"), 100)
        .expect("perm inbound ignored");
    assert!(
        frames.is_empty(),
        "L9: inbound permission.request must not answer: {frames:?}"
    );
    assert_eq!(deny.stats().permission_requests, 0);
    assert_eq!(deny.stats().permission_allowed, 0);
    assert_eq!(deny.stats().permission_denied, 0);
    assert_eq!(deny.permission_gate().pending_count(), 0);
    assert!(deny.permission_gate().drain_outbound().is_empty());

    // 未知 permission.response（无对应待决）路由后被忽略，不回帧、不改统计。
    let resp = fixture("permission_response.json");
    assert_eq!(resp.msg_type, MessageType::PermissionResponse);
    assert_eq!(resp.data["requestId"], "perm-1");
    assert_eq!(resp.data["decision"], "allow");
    let out = deny.apply_frame(&resp, 101).expect("perm response ignored");
    assert!(out.is_empty());
    assert_eq!(deny.stats().permission_requests, 0);

    // 非 ask 三档（deny / readonly / allow）：工具执行门不拦截（保持 M3 行为），无出站帧。
    for policy in [
        PermissionPolicy::Deny,
        PermissionPolicy::ReadOnly,
        PermissionPolicy::Allow,
    ] {
        let gate = PermissionGate::new(NODE_ID, policy, Duration::from_secs(5));
        let verdict = gate.authorize(
            "exec",
            &json!({"argv": ["echo", "hi"]}),
            "run-1",
            "bot-1",
            "s-1",
            None,
        );
        assert_eq!(verdict, PermissionVerdict::Allow, "policy={policy:?}");
        assert!(gate.drain_outbound().is_empty());
        assert_eq!(gate.pending_count(), 0);
    }

    // 配置解析：permissionPolicy 四档（M4.4 增 ask）+ 非法值报错。
    for (raw, expected) in [
        ("deny", PermissionPolicy::Deny),
        ("readonly", PermissionPolicy::ReadOnly),
        ("read-only", PermissionPolicy::ReadOnly),
        ("allow", PermissionPolicy::Allow),
        ("ask", PermissionPolicy::Ask),
    ] {
        let root = json!({"v2bot": {
            "enabled": true,
            "workspaceRoot": "/tmp/node-turn-config-ws",
            "llm": {"baseUrl": "http://127.0.0.1:1/v1", "apiKey": "test-key", "model": "mock-model"},
            "node": {"enabled": true, "url": "ws://127.0.0.1:1/ws/v2/node", "permissionPolicy": raw}
        }});
        let parsed = V2BotConfig::from_value(&root, false)
            .expect("parse")
            .expect("v2bot section");
        assert_eq!(parsed.node.permission_policy, expected, "raw={raw}");
    }
    let bad = json!({"v2bot": {
        "enabled": true,
        "workspaceRoot": "/tmp/node-turn-config-ws",
        "llm": {"baseUrl": "http://127.0.0.1:1/v1", "apiKey": "test-key", "model": "mock-model"},
        "node": {"enabled": true, "url": "ws://127.0.0.1:1/ws/v2/node", "permissionPolicy": "yolo"}
    }});
    assert!(V2BotConfig::from_value(&bad, false).is_err());

    // M4.4：permissionTimeoutSec 缺省 60，越界 clamp 到 5–600。
    for (raw, expected) in [
        (None, 60u64),
        (Some(1), 5),
        (Some(5), 5),
        (Some(60), 60),
        (Some(600), 600),
        (Some(9999), 600),
    ] {
        let mut node = json!({"enabled": true, "url": "ws://127.0.0.1:1/ws/v2/node", "permissionPolicy": "ask"});
        if let Some(sec) = raw {
            node["permissionTimeoutSec"] = json!(sec);
        }
        let root = json!({"v2bot": {
            "enabled": true,
            "workspaceRoot": "/tmp/node-turn-config-ws",
            "llm": {"baseUrl": "http://127.0.0.1:1/v1", "apiKey": "test-key", "model": "mock-model"},
            "node": node
        }});
        let parsed = V2BotConfig::from_value(&root, false)
            .expect("parse timeout")
            .expect("v2bot section");
        assert_eq!(parsed.node.permission_timeout_sec, expected, "raw={raw:?}");
    }

    // permission.request / permission.response fixture 不含任何密钥/token。
    for env in [fixture("permission_request.json"), resp] {
        let encoded = env.encode().expect("encode fixture");
        assert!(!encoded.contains("test-key"));
        assert!(!encoded.contains(TOKEN));
    }
}

enum InItem {
    Text(String),
}

struct MemTransport {
    in_rx: mpsc::Receiver<InItem>,
    _keep: mpsc::Sender<InItem>,
    sent: Arc<Mutex<Vec<String>>>,
}

impl Transport for MemTransport {
    fn send_text(&mut self, text: String) -> Result<(), NodeError> {
        self.sent.lock().expect("sent").push(text);
        Ok(())
    }

    fn recv_text(&mut self, timeout: Duration) -> Result<Option<String>, NodeError> {
        match self.in_rx.recv_timeout(timeout) {
            Ok(InItem::Text(text)) => Ok(Some(text)),
            Err(mpsc::RecvTimeoutError::Timeout) => Ok(None),
            Err(mpsc::RecvTimeoutError::Disconnected) => Err(NodeError::Closed {
                code: None,
                reason: "closed".to_string(),
            }),
        }
    }

    fn close(&mut self, _code: u16, _reason: &str) {}
}

fn mem_transport(items: Vec<InItem>) -> (MemTransport, Arc<Mutex<Vec<String>>>) {
    let (tx, rx) = mpsc::channel();
    let mut queue: VecDeque<InItem> = items.into();
    while let Some(item) = queue.pop_front() {
        tx.send(item).expect("seed transport");
    }
    let sent = Arc::new(Mutex::new(Vec::new()));
    (
        MemTransport {
            in_rx: rx,
            _keep: tx,
            sent: Arc::clone(&sent),
        },
        sent,
    )
}

fn welcome_info() -> WelcomeInfo {
    let env = fixture("welcome_ok.json");
    WelcomeInfo {
        protocol_version: env.data["protocolVersion"].as_u64().unwrap() as u8,
        heartbeat_sec: env.data["heartbeatSec"].as_u64().unwrap(),
        features: env.data["features"]
            .as_array()
            .unwrap()
            .iter()
            .map(|v| v.as_str().unwrap().to_string())
            .collect(),
        max_frame_bytes: env.data["maxFrameBytes"].as_u64().unwrap() as usize,
        rate_limit_per_sec: env.data["rateLimitPerSec"].as_u64().unwrap() as u32,
        assigned_bots: env.data["assignedBots"]
            .as_array()
            .unwrap()
            .iter()
            .map(|v| v.as_str().unwrap().to_string())
            .collect(),
    }
}

#[test]
fn t6_session_loop_sync_push_ack_resend_and_hello_cursor() {
    // 内存库：turn 同步执行，事件立即落 outbox。
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "会话循环"}}]
    })]);
    let cfg_path = temp_path("node-turn-t6.sqlite");
    let ws = workspace("node-turn-t6-ws");
    let mut cfg = config(&mock.base_url, &cfg_path, &ws);
    cfg.node.enabled = true;
    cfg.node.permission_policy = PermissionPolicy::Deny;
    let db = Db::open_in_memory().expect("mem db");
    db.upsert_bot(&bot_one()).expect("bot");
    let mut session = session_for(&cfg, db);
    let now = now_secs();
    session
        .apply_frame(&fixture("turn_prompt.json"), now)
        .expect("prompt");
    let rows = turn_event_rows(session.db());
    assert_eq!(rows.len(), 6, "full turn event sequence");
    let ids: Vec<i64> = rows.iter().map(|r| r.id).collect();
    let last_seq = payload_of(rows.last().unwrap())["seq"].as_i64().unwrap();
    let max_id = *ids.iter().max().unwrap();

    // 先验证断开重连可重置 in-flight：构造过一次 push 后再重置可再次构造。
    let first = session.build_sync_frames(now).expect("pre push");
    assert_eq!(first.len(), 1);
    assert!(session.build_sync_frames(now).expect("blocked").is_empty());
    session.on_disconnect();
    let resend = session.build_sync_frames(now).expect("resend");
    assert_eq!(resend.len(), 1, "reconnect should resend unacked events");
    session.on_disconnect();

    // 会话循环：初始 poll 发 sync.push；随后收到 sync.ack（预置于入站队列），
    // 心跳 2 次后正常退出。断言只发出 1 个 sync.push 且 ack 后不再重发。
    let ack = ack_env(&ids, last_seq);
    let ack_raw = ack.encode().expect("encode ack");
    let (transport, sent) = mem_transport(vec![InItem::Text(ack_raw)]);
    let mut transport = transport;
    let opts = SessionOptions {
        hello_timeout: Duration::from_secs(1),
        heartbeat_interval: Duration::from_millis(25),
        max_heartbeats: Some(2),
        poll_slice: Duration::from_millis(5),
    };
    let welcome = welcome_info();
    let pushes_before = session.stats().sync_pushes;
    let events_before = session.stats().sync_events_sent;
    let report = session_loop_with_handler(
        &mut transport,
        NODE_ID,
        &welcome,
        &opts,
        &|| false,
        &mut session,
    )
    .expect("session loop");
    assert_eq!(report.close_code, Some(1000));

    let sent_texts = sent.lock().expect("sent").clone();
    let mut pushes = Vec::new();
    for raw in &sent_texts {
        assert!(!raw.contains(TOKEN), "frames must not leak token");
        assert!(!raw.contains("test-key"));
        let env = Envelope::parse(raw).expect("frame parses");
        if env.msg_type == MessageType::SyncPush {
            pushes.push(env);
        }
    }
    assert_eq!(pushes.len(), 1, "only one sync.push should be sent");
    let events = pushes[0].data["events"].as_array().unwrap();
    assert_eq!(events.len(), ids.len());
    assert_eq!(events[0]["eventId"], rows[0].event_id);
    // 循环前的手工 build_sync_frames 也计入累计计数；只断言本轮循环新增 1 次上送。
    assert_eq!(session.stats().sync_pushes, pushes_before + 1);
    assert_eq!(session.stats().sync_events_sent, events_before + ids.len());
    assert_eq!(session.stats().sync_acks, 1);
    assert_eq!(session.stats().sync_acked, ids.len());
    assert!(session
        .db()
        .outbox_listing(Some("pending"), 100)
        .unwrap()
        .is_empty());
    assert_eq!(session.db().get_node_cursor("bot-1").unwrap(), max_id);
    assert_eq!(
        session.hello_data().unwrap(),
        json!({"resumeCursor": {"botId": "bot-1", "lastAckedOutboxId": max_id}})
    );

    // hello 携带 resumeCursor 经 handshake_with_hello 发出并被网关解析。
    let mut hello = build_hello(&cfg.node, NODE_ID);
    if let (Some(base), Some(extra)) = (
        hello.data.as_object_mut(),
        session.hello_data().unwrap().as_object().cloned(),
    ) {
        for (k, v) in extra {
            base.insert(k, v);
        }
    }
    let welcome_raw = std::fs::read_to_string(fixture_path("welcome_ok.json")).unwrap();
    let (mut hs_transport, hs_sent) = mem_transport(vec![InItem::Text(welcome_raw)]);
    let info = handshake_with_hello(
        &mut hs_transport,
        hello,
        NODE_ID,
        Duration::from_millis(500),
    )
    .expect("handshake with resumeCursor");
    assert_eq!(info.protocol_version, 2);
    let sent_hello = hs_sent.lock().expect("sent").clone();
    let hello_env = Envelope::parse(&sent_hello[0]).expect("hello parses");
    assert_eq!(hello_env.msg_type, MessageType::NodeHello);
    assert_eq!(
        hello_env.data["resumeCursor"],
        json!({"botId": "bot-1", "lastAckedOutboxId": max_id})
    );

    // 无待发事件时 poll_outbound 返回空。
    assert!(session.on_tick(now).is_ok());
    assert!(session.poll_outbound(now).expect("poll").is_empty());

    cleanup(&cfg_path);
}

#[test]
fn t7_prompt_honors_caller_run_id() {
    let (_mock, cfg, db_path) = setup(
        "t7",
        vec![MockReply::ok(json!({
            "choices": [{"message": {"role": "assistant", "content": "已按指定 runId 完成"}}]
        }))],
    );
    let db = open_with_bot(&cfg, &db_path);
    let active: ActiveRuns = Arc::new(Mutex::new(HashMap::new()));
    let mut prompt = fixture("turn_prompt.json");
    prompt.data["runId"] = json!("gw-run-fixed-1");
    let outcome =
        handle_turn_prompt(&db, &cfg, TOKEN, &active, None, &prompt, now_secs()).expect("prompt");
    assert_eq!(outcome.action, PromptAction::Accepted);
    assert_eq!(outcome.run_id.as_deref(), Some("gw-run-fixed-1"));
    let rows = wait_for_terminal(&db, Duration::from_secs(5));
    let last = payload_of(rows.last().unwrap());
    assert_eq!(last["kind"], "terminal");
    assert_eq!(last["runId"], "gw-run-fixed-1");
    assert_eq!(last["data"]["status"], "ok");
    assert!(rows
        .iter()
        .all(|r| payload_of(r)["runId"] == "gw-run-fixed-1"));
    cleanup(&db_path);
}

/// R10：`wake.control`（pause/resume）——暂停后事件只入本地队列、不执行；恢复清除暂停。
#[test]
fn r10_wake_control_pauses_and_queues_events() {
    let (mock, cfg, db_path) = setup(
        "r10-ctl",
        vec![MockReply::ok(json!({
            "choices": [{"message": {"role": "assistant", "content": "不应在暂停期间执行"}}]
        }))],
    );
    let db = open_with_bot(&cfg, &db_path);
    let mut session = session_for(&cfg, db);
    let now = now_secs();

    let control = |action: &str, at: &str| Envelope {
        v: PROTOCOL_VERSION,
        msg_type: MessageType::WakeControl,
        id: format!("ctl-{action}-{at}"),
        ts: "2026-12-23T01:00:00Z".into(),
        node_id: NODE_ID.into(),
        bot_id: Some("bot-1".into()),
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({"botId": "bot-1", "action": action, "reason": "测试暂停"}),
    };

    session
        .apply_frame(&control("pause", "1"), now)
        .expect("pause frame");
    assert_eq!(session.stats().wake_controls, 1);
    assert!(session.db().bot_paused_at("bot-1").unwrap().is_some());

    let mut prompt = fixture("turn_prompt.json");
    prompt.idempotency_key = Some("bot-1:s-1:evt-ctl-1".into());
    prompt.data["idempotencyKey"] = json!("bot-1:s-1:evt-ctl-1");
    prompt.data["trigger"] = json!("event");
    prompt.data["eventId"] = json!("evt-ctl-1");
    prompt.data["text"] = json!("处理事件 evt-ctl-1");
    session
        .apply_frame(&prompt, now + 1)
        .expect("event prompt while paused");
    assert_eq!(session.stats().prompt_queued, 1);
    assert_eq!(session.stats().prompts_accepted, 0);
    assert_eq!(mock.request_count(), 0, "暂停期间不调模型");
    let pending = session
        .db()
        .list_wake_queue("bot-1", Some("pending"), 10)
        .expect("queue");
    assert_eq!(pending.len(), 1);
    assert_eq!(pending[0].event_id.as_deref(), Some("evt-ctl-1"));

    session
        .apply_frame(&control("resume", "2"), now + 2)
        .expect("resume frame");
    assert_eq!(session.stats().wake_controls, 2);
    assert!(session.db().bot_paused_at("bot-1").unwrap().is_none());
    cleanup(&db_path);
}
