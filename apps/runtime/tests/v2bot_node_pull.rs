//! M4.5：`sync.pull` 历史恢复与 runtime SQLite v8。
//!
//! 覆盖 v7→v8 迁移、分页导入 messages/上下文、跳过自身 outbox 事件、
//! 协议 fixture 与 kill -9 后的 running prompt 恢复。全程离线、无真实凭据。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::path::PathBuf;

use serde_json::{json, Value};

use autoai_runtime::v2bot::db::{
    Db, MIGRATION_V2_SQL, MIGRATION_V3_SQL, MIGRATION_V4_SQL, MIGRATION_V5_SQL, MIGRATION_V6_SQL,
    MIGRATION_V7_SQL, SCHEMA_SQL, SCHEMA_VERSION,
};
use autoai_runtime::v2bot::node::sync::{
    apply_sync_pull_result, build_sync_pull, recover_interrupted_prompts,
};
use autoai_runtime::v2bot::protocol::{Envelope, MessageType};

mod common;
use common::{cleanup, temp_path};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const BOT: &str = "bot-pull";

fn open_db(tag: &str) -> (Db, PathBuf) {
    let path = temp_path(&format!("node-pull-{tag}.sqlite"));
    let db = Db::open(path.to_string_lossy().as_ref()).expect("open db");
    (db, path)
}

fn event_payload(event_id: &str, run_id: &str, seq: i64, role: &str, content: &str) -> Value {
    json!({
        "eventId": event_id,
        "type": "turn.event",
        "seq": seq,
        "botSeq": seq,
        "payload": {
            "eventId": event_id,
            "runId": run_id,
            "seq": seq,
            "kind": "delta",
            "type": "item.completed",
            "sessionId": "sess-pull",
            "data": {"message": {"role": role, "content": content}}
        }
    })
}

fn pull_result(
    bot_id: &str,
    after_seq: i64,
    events: Vec<Value>,
    cursor: i64,
    has_more: bool,
) -> Envelope {
    Envelope {
        v: 2,
        msg_type: MessageType::SyncPullResult,
        id: "sync.pull.result-test".into(),
        ts: "2026-12-22T10:00:00Z".into(),
        node_id: NODE_ID.into(),
        bot_id: Some(bot_id.into()),
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({
            "botId": bot_id,
            "afterSeq": after_seq,
            "events": events,
            "cursor": cursor,
            "hasMore": has_more,
            "supported": true,
        }),
    }
}

#[test]
fn v8_migrates_v7_database() {
    let path = temp_path("node-pull-v8.sqlite");
    {
        let conn = rusqlite::Connection::open(&path).expect("open raw");
        conn.execute_batch(SCHEMA_SQL).expect("v1 schema");
        for sql in [
            MIGRATION_V2_SQL,
            MIGRATION_V3_SQL,
            MIGRATION_V4_SQL,
            MIGRATION_V5_SQL,
            MIGRATION_V6_SQL,
            MIGRATION_V7_SQL,
        ] {
            conn.execute_batch(sql).expect("migration");
        }
        conn.pragma_update(None, "user_version", 7).expect("set v7");
        conn.execute(
            "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, model, config_version, updated_at, source)
             VALUES ('bot-old','old',1,'','','',0,1,'local')",
            [],
        )
        .expect("old bot");
        conn.execute(
            "INSERT INTO sessions (session_id, bot_id, title, kind, created_at, updated_at)
             VALUES ('sess-old','bot-old','old','bot',1,1)",
            [],
        )
        .expect("old session");
        conn.execute(
            "INSERT INTO messages (session_id, role, content, created_at) VALUES ('sess-old','user','legacy text',1)",
            [],
        )
        .expect("old message");
        conn.execute(
            "INSERT INTO processed_prompts (idempotency_key, bot_id, created_at) VALUES ('old-key','bot-old',1)",
            [],
        )
        .expect("old prompt");
    }
    let db = Db::open(path.to_string_lossy().as_ref()).expect("upgrade to v8");
    assert_eq!(db.schema_version().expect("schema"), 11);
    assert_eq!(SCHEMA_VERSION, 11);
    let messages = db.messages_tail("sess-old", 10).expect("messages");
    assert_eq!(messages.len(), 1);
    assert_eq!(messages[0].content, "legacy text");
    drop(db);
    let conn = rusqlite::Connection::open(&path).expect("reopen raw");
    let event_id: String = conn
        .query_row(
            "SELECT event_id FROM messages WHERE session_id='sess-old'",
            [],
            |r| r.get(0),
        )
        .expect("event_id default");
    assert_eq!(event_id, "");
    let tables: i64 = conn
        .query_row(
            "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('synced_events','synced_cursor')",
            [],
            |r| r.get(0),
        )
        .expect("tables");
    assert_eq!(tables, 2);
    let status: String = conn
        .query_row(
            "SELECT status FROM processed_prompts WHERE idempotency_key='old-key'",
            [],
            |r| r.get(0),
        )
        .expect("prompt status default");
    assert_eq!(status, "done");
    let cols: i64 = conn
        .query_row(
            "SELECT COUNT(*) FROM pragma_table_info('processed_prompts') WHERE name IN ('status','run_id')",
            [],
            |r| r.get(0),
        )
        .expect("prompt cols");
    assert_eq!(cols, 2);
    cleanup(&path);
}

#[test]
fn t7_pull_pages_import_to_messages_and_context() {
    let (db, path) = open_db("t7");
    let mut b = common::bot(None, "");
    b.bot_id = BOT.into();
    b.source = "gateway".into();
    b.owner_node_id = NODE_ID.into();
    db.upsert_bot(&b).expect("seed bot");
    let page1 = pull_result(
        BOT,
        0,
        vec![
            event_payload("evt-p1-1", "run-1", 1, "user", "first question"),
            event_payload("evt-p1-2", "run-1", 2, "assistant", "first answer"),
        ],
        2,
        true,
    );
    let out1 = apply_sync_pull_result(&db, BOT, &page1, 100).expect("apply page1");
    assert!(out1.supported && out1.has_more && out1.imported == 2);
    assert_eq!(db.synced_cursor(BOT).expect("cursor"), 2);

    let page2 = pull_result(
        BOT,
        2,
        vec![
            event_payload("evt-p2-1", "run-2", 1, "user", "second question"),
            event_payload("evt-p2-2", "run-2", 2, "assistant", "second answer"),
        ],
        4,
        false,
    );
    let out2 = apply_sync_pull_result(&db, BOT, &page2, 101).expect("apply page2");
    assert!(!out2.has_more && out2.imported == 2);
    assert_eq!(db.synced_cursor(BOT).expect("cursor"), 4);
    assert_eq!(db.synced_event_count(BOT).expect("count"), 4);

    let messages = db.messages_tail("sess-pull", 10).expect("messages");
    let roles: Vec<&str> = messages.iter().map(|m| m.role.as_str()).collect();
    let contents: Vec<&str> = messages.iter().map(|m| m.content.as_str()).collect();
    assert_eq!(roles, vec!["user", "assistant", "user", "assistant"]);
    assert!(contents.contains(&"first answer"));
    assert!(contents.contains(&"second question"));

    // 上下文窗口读取到恢复的 assistant 文本。
    let window = db.messages_window("sess-pull", 10_000).expect("window");
    assert!(window.iter().any(|m| m.content == "second answer"));

    // 重复拉取幂等：不重复写 synced_events/messages，游标不回退。
    let again = apply_sync_pull_result(&db, BOT, &page2, 102).expect("apply again");
    assert_eq!(again.imported, 0);
    assert_eq!(db.synced_cursor(BOT).expect("cursor"), 4);
    assert_eq!(
        db.messages_tail("sess-pull", 10).expect("messages").len(),
        4
    );

    // 分页构造帧：limit clamp 与 afterSeq 字段。
    let frame = build_sync_pull(NODE_ID, BOT, 4, 500);
    assert_eq!(frame.msg_type, MessageType::SyncPull);
    assert_eq!(frame.data["botId"], json!(BOT));
    assert_eq!(frame.data["afterSeq"], json!(4));
    assert_eq!(frame.data["limit"], json!(100));
    cleanup(&path);
}

#[test]
fn t8_skip_own_outbox_events() {
    let (db, path) = open_db("t8");
    let payload = json!({"eventId": "evt-own-1", "runId": "run-own", "seq": 1, "kind": "delta", "type": "item.completed", "sessionId": "sess-pull", "data": {"message": {"role": "assistant", "content": "own reply"}}});
    assert!(db
        .insert_outbox("evt-own-1", "turn.event", BOT, "sess-pull", &payload, 100)
        .expect("outbox"));
    let result = pull_result(
        BOT,
        0,
        vec![event_payload(
            "evt-own-1",
            "run-own",
            1,
            "assistant",
            "own reply",
        )],
        1,
        false,
    );
    let out = apply_sync_pull_result(&db, BOT, &result, 101).expect("apply");
    assert_eq!(out.imported, 1);
    assert_eq!(out.skipped_own, 1);
    assert_eq!(out.messages_created, 0);
    assert_eq!(db.synced_event_count(BOT).expect("count"), 1);
    assert_eq!(
        db.messages_tail("sess-pull", 10).expect("messages").len(),
        0
    );
    cleanup(&path);
}

#[test]
fn t9_protocol_fixture_sync_pull_result() {
    let path = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../docs/v2-node-fixtures/sync_pull_result.json");
    let raw = std::fs::read_to_string(&path).expect("read fixture");
    let env = Envelope::parse(&raw).expect("parse fixture");
    assert_eq!(env.msg_type, MessageType::SyncPullResult);
    assert_eq!(env.data["supported"], json!(true));
    assert_eq!(env.data["hasMore"], json!(false));
    assert_eq!(env.data["events"][0]["type"], json!("turn.event"));
    assert_eq!(
        env.data["events"][0]["payload"]["type"],
        json!("item.completed")
    );
    assert!(MessageType::parse("sync.pull.result").is_some());
}

#[test]
fn t10_recover_interrupted_prompts() {
    let (db, path) = open_db("t10");
    let bot = common::bot(None, "");
    db.upsert_bot(&bot).expect("bot");
    db.ensure_session(&bot.bot_id, "sess-recover", "", 100)
        .expect("session");
    assert!(db
        .mark_prompt_processed("recover-key", &bot.bot_id, 100)
        .expect("mark"));
    db.set_prompt_run_id("recover-key", "run-recover", 100)
        .expect("run id");
    let restored = recover_interrupted_prompts(&db, 200).expect("recover");
    assert_eq!(restored, 1);
    assert_eq!(db.prompt_status("recover-key").expect("status"), "failed");
    let rows = db.outbox_rows().expect("outbox");
    let terminal = rows
        .iter()
        .find(|r| {
            let p: Value = serde_json::from_str(&r.payload).unwrap_or(Value::Null);
            p.get("kind").and_then(Value::as_str) == Some("terminal")
        })
        .expect("terminal outbox");
    let payload: Value = serde_json::from_str(&terminal.payload).expect("payload");
    assert_eq!(payload["data"]["status"], json!("failed"));
    assert_eq!(payload["data"]["reason"], json!("interrupted"));
    assert_eq!(
        payload["data"]["promptIdempotencyKey"],
        json!("recover-key")
    );
    // 再次恢复不重复生成 terminal（status 已 failed）。
    assert_eq!(
        recover_interrupted_prompts(&db, 201).expect("recover again"),
        0
    );
    cleanup(&path);
}
