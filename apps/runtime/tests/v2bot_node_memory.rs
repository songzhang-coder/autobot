//! R9 / O3c：`memory.request` / `memory.response` 节点帧 —— 网关代理记忆页的 runtime 侧。
//!
//! 离线、mock：不连网关、不访问外网。覆盖：
//! - m1 list / search / add / update / forget 全链路与响应字段（source=web、updatedAt 变化、保留 source）；
//! - m2 安全边界：只接受本节点已分配的 gateway bot；非法 action/layer/content/query/id 拒绝；
//! - m3 忘记后不再出现在 list/search/export；中文 2 字检索走 LIKE 兜底；
//! - m4 帧形状（requestId 回显、信封 nodeId/type 正确、无多余敏感字段）。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::path::Path;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::{BotRow, Db};
use autoai_runtime::v2bot::memory::{self, MemoryFilter};
use autoai_runtime::v2bot::node::NodeSession;
use autoai_runtime::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};

mod common;
use common::{cleanup, config, temp_path, workspace};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const TOKEN: &str = "test-node-token";
const BOT_ID: &str = "bot-mem-web";

fn gateway_bot() -> BotRow {
    let mut bot = common::bot(None, "");
    bot.bot_id = BOT_ID.into();
    bot.name = "记忆助手".into();
    bot.source = "gateway".into();
    bot.owner_node_id = NODE_ID.into();
    bot
}

fn test_cfg(tag: &str) -> (V2BotConfig, std::path::PathBuf) {
    let db_path = temp_path(&format!("node-memory-{tag}.sqlite"));
    let ws = workspace(&format!("node-memory-{tag}-ws"));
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
        msg_type: MessageType::MemoryRequest,
        id: "mem-req-frame-1".into(),
        ts: "2026-12-22T18:00:00Z".into(),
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
        .expect("apply memory request");
    assert_eq!(
        frames.len(),
        1,
        "expected exactly one memory.response frame"
    );
    let frame = &frames[0];
    assert_eq!(frame.msg_type, MessageType::MemoryResponse);
    assert_eq!(frame.node_id, NODE_ID);
    assert_eq!(
        frame.data.get("requestId").and_then(Value::as_str),
        Some(request_id)
    );
    frame.data.clone()
}

#[test]
fn m1_memory_request_crud_roundtrip() {
    let (cfg, db_path) = test_cfg("crud");
    let mut s = session(&cfg, &db_path, vec![gateway_bot()]);

    // add：来源固定为 web，返回完整字段。
    let added = roundtrip(
        &mut s,
        "req-add-1",
        json!({"botId": BOT_ID, "action": "add", "layer": "projects", "key": "alpha", "content": "项目 alpha 使用 Rust"}),
        1_800_000_100,
    );
    assert_eq!(added["ok"], true);
    assert_eq!(added["action"], "add");
    let item = &added["item"];
    assert_eq!(item["botId"], BOT_ID);
    assert_eq!(item["layer"], "projects");
    assert_eq!(item["key"], "alpha");
    assert_eq!(item["content"], "项目 alpha 使用 Rust");
    assert_eq!(item["source"], "web");
    let id = item["id"].as_str().expect("memory id").to_string();
    assert!(!id.is_empty());
    assert_eq!(item["createdAt"], 1_800_000_100);
    assert_eq!(item["updatedAt"], 1_800_000_100);

    // list：按 bot + layer 过滤，条目含来源/时间。
    let listed = roundtrip(
        &mut s,
        "req-list-1",
        json!({"botId": BOT_ID, "action": "list", "layer": "projects"}),
        1_800_000_101,
    );
    assert_eq!(listed["ok"], true);
    assert_eq!(listed["action"], "list");
    assert_eq!(listed["items"].as_array().map(|a| a.len()), Some(1));
    assert_eq!(listed["items"][0]["id"], id.as_str());
    assert_eq!(listed["items"][0]["source"], "web");
    assert_eq!(listed["items"][0]["updatedAt"], 1_800_000_100);

    // update：改正文/层/key，updatedAt 刷新，source/createdAt 保留。
    let updated = roundtrip(
        &mut s,
        "req-upd-1",
        json!({"botId": BOT_ID, "action": "update", "id": id, "layer": "profile", "key": "alpha-v2", "content": "更新后的 alpha 偏好"}),
        1_800_000_200,
    );
    assert_eq!(updated["ok"], true);
    assert_eq!(updated["action"], "update");
    assert_eq!(updated["item"]["id"], id.as_str());
    assert_eq!(updated["item"]["layer"], "profile");
    assert_eq!(updated["item"]["key"], "alpha-v2");
    assert_eq!(updated["item"]["content"], "更新后的 alpha 偏好");
    assert_eq!(updated["item"]["source"], "web");
    assert_eq!(updated["item"]["createdAt"], 1_800_000_100);
    assert_eq!(updated["item"]["updatedAt"], 1_800_000_200);

    // search：按关键词命中新正文；旧关键词不再命中旧内容（已更新）。
    let found = roundtrip(
        &mut s,
        "req-search-1",
        json!({"botId": BOT_ID, "action": "search", "query": "偏好"}),
        1_800_000_201,
    );
    assert_eq!(found["ok"], true);
    assert_eq!(found["action"], "search");
    assert_eq!(found["items"].as_array().map(|a| a.len()), Some(1));
    assert_eq!(found["items"][0]["id"], id.as_str());

    // forget：软删后 list/search 均为空。
    let forgotten = roundtrip(
        &mut s,
        "req-forget-1",
        json!({"botId": BOT_ID, "action": "forget", "id": id}),
        1_800_000_300,
    );
    assert_eq!(forgotten["ok"], true);
    assert_eq!(forgotten["action"], "forget");
    assert_eq!(forgotten["forgotten"], true);
    let after = roundtrip(
        &mut s,
        "req-list-2",
        json!({"botId": BOT_ID, "action": "list"}),
        1_800_000_301,
    );
    assert_eq!(after["items"].as_array().map(|a| a.len()), Some(0));
    let after_search = roundtrip(
        &mut s,
        "req-search-2",
        json!({"botId": BOT_ID, "action": "search", "query": "偏好"}),
        1_800_000_302,
    );
    assert_eq!(after_search["items"].as_array().map(|a| a.len()), Some(0));

    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let exported = memory::export(&db, &MemoryFilter::bot(BOT_ID)).expect("export");
    assert!(exported.is_empty(), "forgotten memory must not be exported");
    drop(db);
    drop(s);
    cleanup(&db_path);
}

#[test]
fn m2_security_and_validation_boundaries() {
    let (cfg, db_path) = test_cfg("guard");
    let mut foreign = gateway_bot();
    foreign.bot_id = "bot-other-node".into();
    foreign.owner_node_id = "rt-ffffffffffffffff".into();
    let mut local = gateway_bot();
    local.bot_id = "bot-local".into();
    local.source = "local".into();
    local.owner_node_id = String::new();
    let mut s = session(&cfg, &db_path, vec![gateway_bot(), foreign, local]);

    // 非本节点分配的 bot（别的节点 / 本地 bot / 不存在）一律拒绝。
    let other = roundtrip(
        &mut s,
        "req-guard-1",
        json!({"botId": "bot-other-node", "action": "list"}),
        1_800_000_400,
    );
    assert_eq!(other["ok"], false);
    assert_eq!(other["error"]["code"], "forbidden");
    let local_resp = roundtrip(
        &mut s,
        "req-guard-2",
        json!({"botId": "bot-local", "action": "list"}),
        1_800_000_401,
    );
    assert_eq!(local_resp["ok"], false);
    assert_eq!(local_resp["error"]["code"], "forbidden");
    let missing = roundtrip(
        &mut s,
        "req-guard-3",
        json!({"botId": "bot-missing", "action": "list"}),
        1_800_000_402,
    );
    assert_eq!(missing["ok"], false);
    assert_eq!(missing["error"]["code"], "bot_not_found");

    // 非法 action / 缺 requestId / 非法 layer / 空 content / 超长 query / 空 id / 非法 key。
    for (idx, data) in [
        json!({"botId": BOT_ID, "action": "drop"}),
        json!({"botId": BOT_ID, "action": "add", "layer": "bad", "content": "x"}),
        json!({"botId": BOT_ID, "action": "add", "layer": "profile", "content": "   "}),
        json!({"botId": BOT_ID, "action": "search", "query": "   "}),
        json!({"botId": BOT_ID, "action": "search", "query": "x".repeat(201)}),
        json!({"botId": BOT_ID, "action": "forget", "id": ""}),
        json!({"botId": BOT_ID, "action": "update", "id": ""}),
    ]
    .into_iter()
    .enumerate()
    {
        let resp = roundtrip(
            &mut s,
            &format!("req-guard-bad-{idx}"),
            data,
            1_800_000_500 + idx as i64,
        );
        assert_eq!(resp["ok"], false, "case {idx}: {resp}");
        assert_eq!(resp["error"]["code"], "invalid_args", "case {idx}: {resp}");
        assert!(
            resp["error"]["message"]
                .as_str()
                .unwrap_or("")
                .contains("记忆"),
            "case {idx}: error message should be actionable Chinese: {resp}"
        );
    }

    // 目标记忆不存在：业务 not_found（而不是参数错误），提示需刷新列表。
    let miss = roundtrip(
        &mut s,
        "req-guard-missing",
        json!({"botId": BOT_ID, "action": "update", "id": "mem-missing", "content": "no"}),
        1_800_000_600,
    );
    assert_eq!(miss["ok"], false, "{miss}");
    assert_eq!(miss["error"]["code"], "not_found", "{miss}");
    assert!(
        miss["error"]["message"]
            .as_str()
            .unwrap_or("")
            .contains("记忆"),
        "{miss}"
    );

    // 空 requestId：直接丢弃（不回帧）。
    let frames = s
        .apply_frame(
            &request_frame("", json!({"botId": BOT_ID, "action": "list"})),
            1_800_000_600,
        )
        .expect("apply");
    assert!(frames.is_empty());
    drop(s);
    cleanup(&db_path);
}

#[test]
fn m3_chinese_two_char_search_fallback_and_layer_filter() {
    let (cfg, db_path) = test_cfg("search");
    let mut s = session(&cfg, &db_path, vec![gateway_bot()]);
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let add = |layer: &str, key: &str, content: &str, now: i64| {
        memory::add(
            &db,
            &memory::NewMemory::new(BOT_ID, layer, key, content).with_source("agent"),
            now,
        )
        .expect("add memory")
    };
    add("projects", "coffee", "咖啡项目每周五复盘", 1_800_000_700);
    add("episodic", "zebra", "zebra 讨论记录", 1_800_000_701);
    drop(db);

    // 2 字中文走 LIKE 兜底。
    let hit = roundtrip(
        &mut s,
        "req-search-cn",
        json!({"botId": BOT_ID, "action": "search", "query": "咖啡"}),
        1_800_000_710,
    );
    assert_eq!(hit["ok"], true);
    assert_eq!(hit["items"].as_array().map(|a| a.len()), Some(1));
    assert_eq!(hit["items"][0]["key"], "coffee");
    assert_eq!(hit["items"][0]["source"], "agent");

    // layer 过滤：episodic 里搜不到 projects 的咖啡。
    let filtered = roundtrip(
        &mut s,
        "req-search-layer",
        json!({"botId": BOT_ID, "action": "search", "query": "咖啡", "layer": "episodic"}),
        1_800_000_711,
    );
    assert_eq!(filtered["items"].as_array().map(|a| a.len()), Some(0));

    // list 支持 limit/层过滤。
    let only_episodic = roundtrip(
        &mut s,
        "req-list-ep",
        json!({"botId": BOT_ID, "action": "list", "layer": "episodic", "limit": 5}),
        1_800_000_712,
    );
    assert_eq!(only_episodic["items"].as_array().map(|a| a.len()), Some(1));
    assert_eq!(only_episodic["items"][0]["layer"], "episodic");
    drop(s);
    cleanup(&db_path);
}

#[test]
fn m4_response_frame_has_no_secret_or_extra_fields() {
    let (cfg, db_path) = test_cfg("shape");
    let mut s = session(&cfg, &db_path, vec![gateway_bot()]);
    roundtrip(
        &mut s,
        "req-shape-add",
        json!({"botId": BOT_ID, "action": "add", "layer": "profile", "content": "用户偏好中文回复"}),
        1_800_000_800,
    );
    let resp = roundtrip(
        &mut s,
        "req-shape-list",
        json!({"botId": BOT_ID, "action": "list"}),
        1_800_000_801,
    );
    let text = resp.to_string();
    assert!(
        !text.contains("nv1:"),
        "response must not contain sealed secrets"
    );
    assert!(!text.contains(TOKEN), "response must not echo node token");
    assert_eq!(resp["action"], "list");
    assert!(
        resp.get("error").is_none(),
        "success response has no error field"
    );
    drop(s);
    cleanup(&db_path);
}
