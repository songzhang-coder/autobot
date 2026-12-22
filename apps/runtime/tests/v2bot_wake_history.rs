//! R11 / O4b：`wake.history.request` / `wake.history.response` 节点帧 —— Web 任务历史页的 runtime 侧。
//!
//! 离线、mock：不连网关、不访问外网。覆盖：
//! - h1 按 bot 返回 runs/queue/paused/counts，status/limit 过滤；
//! - h2 安全边界：只接受本节点已分配的 gateway bot；requestId 空不回帧；
//! - h3 参数校验（status/limit）中文错误；
//! - h4 帧形状与截断（triggerText/lastError/queue text），不含 token/密钥。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::path::Path;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::{BotRow, Db};
use autoai_runtime::v2bot::node::NodeSession;
use autoai_runtime::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};

mod common;
use common::{cleanup, config, temp_path, workspace};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const TOKEN: &str = "test-node-token";
const BOT_ID: &str = "bot-wake-history";

fn gateway_bot() -> BotRow {
    let mut bot = common::bot(None, "");
    bot.bot_id = BOT_ID.into();
    bot.name = "任务助手".into();
    bot.source = "gateway".into();
    bot.owner_node_id = NODE_ID.into();
    bot
}

fn test_cfg(tag: &str) -> (V2BotConfig, std::path::PathBuf) {
    let db_path = temp_path(&format!("node-wake-history-{tag}.sqlite"));
    let ws = workspace(&format!("node-wake-history-{tag}-ws"));
    let cfg = config("http://127.0.0.1:9", &db_path, &ws);
    (cfg, db_path)
}

fn session(cfg: &V2BotConfig, db_path: &Path, bots: Vec<BotRow>) -> NodeSession {
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    for bot in bots {
        db.upsert_bot(&bot).expect("upsert bot");
    }
    NodeSession::new(db, cfg.node.clone(), NODE_ID.into(), cfg.tz_offset_minutes)
        .with_token(TOKEN)
        .with_config(cfg.clone())
}

fn request_frame(request_id: &str, mut data: Value) -> Envelope {
    if let Some(obj) = data.as_object_mut() {
        obj.insert("requestId".into(), json!(request_id));
    }
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type: MessageType::WakeHistoryRequest,
        id: "wake-history-req-frame-1".into(),
        ts: "2026-12-23T02:00:00Z".into(),
        node_id: NODE_ID.into(),
        bot_id: data
            .get("botId")
            .and_then(Value::as_str)
            .map(|s| s.to_string()),
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data,
    }
}

fn roundtrip(session: &mut NodeSession, request_id: &str, data: Value, now: i64) -> Value {
    let frames = session
        .apply_frame(&request_frame(request_id, data), now)
        .expect("apply wake.history.request");
    assert_eq!(
        frames.len(),
        1,
        "expected exactly one wake.history.response frame"
    );
    let frame = &frames[0];
    assert_eq!(frame.msg_type, MessageType::WakeHistoryResponse);
    assert_eq!(frame.node_id, NODE_ID);
    assert_eq!(
        frame.data.get("requestId").and_then(Value::as_str),
        Some(request_id)
    );
    frame.data.clone()
}

fn seed_runs(session: &NodeSession) {
    let db = session.db();
    // 成功的定时唤醒。
    db.claim_wake_attempt(
        "wake-ok-1",
        BOT_ID,
        "s-1",
        "scheduled",
        1_800_000_000,
        1,
        1_800_000_001,
        None,
        None,
        Some("写日报"),
    )
    .expect("claim ok run");
    db.finish_wake("wake-ok-1", "ok", 1_800_000_005)
        .expect("finish ok run");
    // 失败的事件唤醒（attempt 2）。
    db.claim_wake_attempt(
        "wake-failed-1",
        BOT_ID,
        "s-1",
        "event",
        1_800_000_010,
        2,
        1_800_000_011,
        Some("evt-1"),
        None,
        Some("请总结今天的告警"),
    )
    .expect("claim failed run");
    db.finish_wake_with_error(
        "wake-failed-1",
        "failed",
        Some("模型调用失败：上游超时"),
        1_800_000_040,
    )
    .expect("finish failed run");
    // 排队中的重跑。
    db.enqueue_wake(
        "q-rerun-1",
        BOT_ID,
        "rerun",
        None,
        "请总结今天的告警",
        Some("wake-failed-1"),
        1_800_000_050,
    )
    .expect("enqueue rerun");
    db.set_bot_paused(BOT_ID, true, "手动暂停", 1_800_000_060)
        .expect("pause bot");
}

#[test]
fn h1_returns_runs_queue_pause_and_filters() {
    let (cfg, db_path) = test_cfg("shape");
    let mut s = session(&cfg, &db_path, vec![gateway_bot()]);
    seed_runs(&s);

    let data = roundtrip(
        &mut s,
        "req-h1-all",
        json!({"botId": BOT_ID}),
        1_800_000_100,
    );
    assert_eq!(data["ok"], true);
    assert_eq!(data["botId"], BOT_ID);
    assert_eq!(data["paused"], true);
    assert_eq!(data["pausedAt"], 1_800_000_060);
    assert_eq!(data["counts"]["runs"], 2);
    assert_eq!(data["counts"]["queue"], 1);
    assert_eq!(data["counts"]["failed"], 1);
    let runs = data["runs"].as_array().expect("runs array");
    assert_eq!(runs.len(), 2);
    // 最近优先：wake-failed-1（started_at 更大）在前。
    assert_eq!(runs[0]["wakeId"], "wake-failed-1");
    assert_eq!(runs[0]["status"], "failed");
    assert_eq!(runs[0]["attempt"], 2);
    assert_eq!(runs[0]["eventId"], "evt-1");
    assert_eq!(runs[0]["lastError"], "模型调用失败：上游超时");
    assert_eq!(runs[0]["triggerText"], "请总结今天的告警");
    assert_eq!(runs[1]["wakeId"], "wake-ok-1");
    assert_eq!(runs[1]["status"], "ok");
    assert_eq!(runs[1]["trigger"], "scheduled");
    let queue = data["queue"].as_array().expect("queue array");
    assert_eq!(queue.len(), 1);
    assert_eq!(queue[0]["queueId"], "q-rerun-1");
    assert_eq!(queue[0]["status"], "pending");
    assert_eq!(queue[0]["rerunOf"], "wake-failed-1");
    assert_eq!(queue[0]["text"], "请总结今天的告警");

    // status 过滤：只剩失败 run。
    let failed = roundtrip(
        &mut s,
        "req-h1-failed",
        json!({"botId": BOT_ID, "status": "failed"}),
        1_800_000_101,
    );
    let rows = failed["runs"].as_array().expect("failed runs");
    assert_eq!(rows.len(), 1);
    assert_eq!(rows[0]["wakeId"], "wake-failed-1");

    // limit 取最近 N 条（按 startedAt 降序）。
    let one = roundtrip(
        &mut s,
        "req-h1-limit",
        json!({"botId": BOT_ID, "limit": 1}),
        1_800_000_102,
    );
    let rows = one["runs"].as_array().expect("limited runs");
    assert_eq!(rows.len(), 1);
    assert_eq!(rows[0]["wakeId"], "wake-failed-1");
    drop(s);
    cleanup(&db_path);
}

#[test]
fn h2_security_boundaries() {
    let (cfg, db_path) = test_cfg("security");
    let mut local = common::bot(None, "");
    local.bot_id = "bot-local".into();
    local.source = "local".into();
    local.owner_node_id = NODE_ID.into();
    let mut other = gateway_bot();
    other.bot_id = "bot-other-node".into();
    other.owner_node_id = "rt-other-node".into();
    let mut s = session(&cfg, &db_path, vec![gateway_bot(), local, other]);

    let data = roundtrip(
        &mut s,
        "req-h2-local",
        json!({"botId": "bot-local"}),
        1_800_000_200,
    );
    assert_eq!(data["ok"], false);
    assert_eq!(data["error"]["code"], "forbidden");
    assert!(
        data["error"]["message"]
            .as_str()
            .unwrap_or("")
            .contains("不属于当前节点"),
        "message = {}",
        data["error"]["message"]
    );

    let data = roundtrip(
        &mut s,
        "req-h2-other",
        json!({"botId": "bot-other-node"}),
        1_800_000_201,
    );
    assert_eq!(data["error"]["code"], "forbidden");

    let data = roundtrip(
        &mut s,
        "req-h2-missing",
        json!({"botId": "bot-nope"}),
        1_800_000_202,
    );
    assert_eq!(data["error"]["code"], "bot_not_found");
    assert!(data["error"]["message"]
        .as_str()
        .unwrap_or("")
        .contains("未找到该助手"));

    let data = roundtrip(&mut s, "req-h2-empty-bot", json!({}), 1_800_000_203);
    assert_eq!(data["error"]["code"], "invalid_args");

    // requestId 为空：不回帧。
    let frames = s
        .apply_frame(&request_frame("", json!({"botId": BOT_ID})), 1_800_000_204)
        .expect("apply empty requestId");
    assert!(frames.is_empty());
    drop(s);
    cleanup(&db_path);
}

#[test]
fn h3_validation_messages_are_chinese() {
    let (cfg, db_path) = test_cfg("validation");
    let mut s = session(&cfg, &db_path, vec![gateway_bot()]);

    let data = roundtrip(
        &mut s,
        "req-h3-status",
        json!({"botId": BOT_ID, "status": "bogus"}),
        1_800_000_300,
    );
    assert_eq!(data["error"]["code"], "invalid_args");
    assert!(
        data["error"]["message"]
            .as_str()
            .unwrap_or("")
            .contains("status"),
        "message = {}",
        data["error"]["message"]
    );

    let data = roundtrip(
        &mut s,
        "req-h3-limit",
        json!({"botId": BOT_ID, "limit": 0}),
        1_800_000_301,
    );
    assert_eq!(data["error"]["code"], "invalid_args");
    assert!(
        data["error"]["message"]
            .as_str()
            .unwrap_or("")
            .contains("limit"),
        "message = {}",
        data["error"]["message"]
    );

    // 超长 limit clamp 到 200，不报错。
    let data = roundtrip(
        &mut s,
        "req-h3-clamp",
        json!({"botId": BOT_ID, "limit": 9999}),
        1_800_000_302,
    );
    assert_eq!(data["ok"], true);
    drop(s);
    cleanup(&db_path);
}

#[test]
fn h4_frame_shape_truncates_and_has_no_secrets() {
    let (cfg, db_path) = test_cfg("shape2");
    let mut s = session(&cfg, &db_path, vec![gateway_bot()]);
    let long_text = "长".repeat(600);
    let long_error = "错".repeat(5000);
    s.db()
        .claim_wake_attempt(
            "wake-long-1",
            BOT_ID,
            "s-1",
            "manual",
            1_800_000_400,
            1,
            1_800_000_401,
            None,
            None,
            Some(&long_text),
        )
        .expect("claim long run");
    s.db()
        .finish_wake_with_error("wake-long-1", "failed", Some(&long_error), 1_800_000_440)
        .expect("finish long run");
    s.db()
        .enqueue_wake(
            "q-long-1",
            BOT_ID,
            "event",
            Some("evt-long"),
            &long_text,
            None,
            1_800_000_450,
        )
        .expect("enqueue long");

    let data = roundtrip(&mut s, "req-h4", json!({"botId": BOT_ID}), 1_800_000_500);
    let text = data.to_string();
    assert!(!text.contains(TOKEN), "response must not echo node token");
    assert!(
        !text.contains("nv1:"),
        "response must not contain sealed secrets"
    );
    assert!(
        !text.contains("apiKey"),
        "response must not contain api key fields"
    );
    let run = &data["runs"][0];
    assert_eq!(run["triggerText"].as_str().unwrap().chars().count(), 500);
    assert_eq!(run["lastError"].as_str().unwrap().chars().count(), 4000);
    assert_eq!(
        data["queue"][0]["text"].as_str().unwrap().chars().count(),
        500
    );
    assert_eq!(data["ok"], true);
    drop(s);
    cleanup(&db_path);
}
