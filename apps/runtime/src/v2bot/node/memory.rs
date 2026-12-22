//! R9 / O3c：`memory.request` / `memory.response` —— 网关代理 Web 记忆页的 runtime 侧处理。
//!
//! 安全边界（与 `docs/v2.md` §27 / `docs/ws-v2-node-protocol.md` §2 一致）：
//! - 只接受已分配给本节点的 gateway bot（`bots.owner_node_id == 自身 nodeId` 且 `source='gateway'`）；
//!   其它节点/本地/不存在的 bot 一律拒绝，避免网关横向读取本地数据；
//! - `action` 白名单 `list|search|add|update|forget`；layer 走 `normalize_layer`；content/key/query/id
//!   走 `memory.rs` 既有上限校验；`limit` clamp 1..200（缺省 50）；
//! - Web 新建固定 `source="web"`、`provenance="gateway-web"`；编辑保留原 source/provenance/created_at；
//! - 忘记是软删（`deleted_at`），检索/列表/导出均不再命中；
//! - 响应 live-only（不写 outbox），不回显节点 token / 任何密文。
//!
//! 帧格式：
//! - 入站 `memory.request.data`：`{requestId, botId, action, layer?, key?, id?, query?, content?, limit?}`；
//! - 出站 `memory.response.data`：`{requestId, ok, action?, items?, item?, forgotten?, error?:{code,message}}`。

use serde_json::{json, Value};

use crate::v2bot::db::Db;
use crate::v2bot::memory::{
    self, MemoryFilter, NewMemory, MAX_CONTENT_CHARS, MAX_KEY_CHARS, MAX_QUERY_CHARS,
};
use crate::v2bot::protocol::{Envelope, MessageType};
use crate::v2bot::{V2Error, V2Result};

use super::state::make_frame;

/// 记忆代理动作白名单。
pub const MEMORY_ACTIONS: [&str; 5] = ["list", "search", "add", "update", "forget"];
/// 单次返回上限（与网关 events 的 200 上限对齐；memory.rs 硬上限 500）。
pub const MEMORY_REQUEST_LIMIT_MAX: usize = 200;
/// 缺省返回条数。
pub const MEMORY_REQUEST_LIMIT_DEFAULT: usize = 50;

fn data_str<'a>(data: &'a Value, key: &str) -> Option<&'a str> {
    data.get(key).and_then(Value::as_str)
}

fn error_data(request_id: &str, action: &str, code: &str, message: &str) -> Value {
    json!({
        "requestId": request_id,
        "ok": false,
        "action": action,
        "error": {"code": code, "message": message},
    })
}

fn ok_data(request_id: &str, action: &str) -> serde_json::Map<String, Value> {
    let mut map = serde_json::Map::new();
    map.insert("requestId".into(), json!(request_id));
    map.insert("ok".into(), json!(true));
    map.insert("action".into(), json!(action));
    map
}

fn invalid(message: impl Into<String>) -> V2Error {
    V2Error::Config(message.into())
}

fn parse_limit(data: &Value) -> V2Result<usize> {
    match data.get("limit") {
        None | Some(Value::Null) => Ok(MEMORY_REQUEST_LIMIT_DEFAULT),
        Some(v) => {
            let n = v
                .as_i64()
                .or_else(|| v.as_u64().map(|u| u.min(i64::MAX as u64) as i64))
                .ok_or_else(|| invalid("记忆 limit 必须是整数（1–200）"))?;
            if n <= 0 {
                return Err(invalid("记忆 limit 必须大于 0（1–200）"));
            }
            Ok((n as usize).min(MEMORY_REQUEST_LIMIT_MAX))
        }
    }
}

fn parse_layer(data: &Value) -> V2Result<Option<&'static str>> {
    match data_str(data, "layer")
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        None => Ok(None),
        Some(raw) => Ok(Some(memory::normalize_layer(raw)?)),
    }
}

fn parse_required_str<'a>(data: &'a Value, key: &str, message: &str) -> V2Result<&'a str> {
    let raw = data_str(data, key).map(str::trim).unwrap_or("");
    if raw.is_empty() {
        return Err(invalid(message));
    }
    Ok(raw)
}

/// 处理一帧 `memory.request`，返回要回发的 `memory.response` 帧（requestId 为空则丢弃不回帧）。
pub fn handle_memory_request(
    db: &Db,
    self_node_id: &str,
    env: &Envelope,
    now: i64,
) -> V2Result<Vec<Envelope>> {
    let request_id = data_str(&env.data, "requestId")
        .map(str::trim)
        .unwrap_or("");
    if request_id.is_empty() {
        return Ok(Vec::new());
    }
    let action_raw = data_str(&env.data, "action").map(str::trim).unwrap_or("");
    let bot_id = data_str(&env.data, "botId").map(str::trim).unwrap_or("");

    let frame = |data: Value, bot_id: Option<&str>| {
        make_frame(MessageType::MemoryResponse, self_node_id, bot_id, data, now)
    };

    // 动作先做白名单校验（错误响应里 action 只回显白名单内的值，避免原样反射任意输入）。
    let action = if MEMORY_ACTIONS.contains(&action_raw) {
        action_raw
    } else {
        let msg = format!(
            "记忆 action 非法：{}（只支持 list|search|add|update|forget）",
            if action_raw.is_empty() {
                "(空)"
            } else {
                action_raw
            }
        );
        return Ok(vec![frame(
            error_data(request_id, "unknown", "invalid_args", &msg),
            None,
        )]);
    };

    let fail = |code: &str, message: &str, bot_id: Option<&str>| {
        Ok(vec![frame(
            error_data(request_id, action, code, message),
            bot_id,
        )])
    };

    if bot_id.is_empty() {
        return fail("invalid_args", "记忆请求缺少 botId（需要助手 ID）", None);
    }
    if bot_id.chars().count() > 200 {
        return fail("invalid_args", "botId 过长（上限 200 字符）", None);
    }

    // 只接受分配给本节点的 gateway bot。
    let bot = match db.get_bot(bot_id) {
        Ok(Some(bot)) => bot,
        Ok(None) => {
            return fail(
                "bot_not_found",
                "未找到该助手：它可能尚未分配给当前节点，请在节点页改派后重试",
                Some(bot_id),
            )
        }
        Err(err) => return Err(err),
    };
    if bot.source != "gateway" || bot.owner_node_id.trim() != self_node_id.trim() {
        return fail(
            "forbidden",
            "该助手不属于当前节点，禁止访问本机记忆；请检查节点改派或登录账号",
            Some(bot_id),
        );
    }

    let result: Result<Value, V2Error> = match action {
        "list" => (|| {
            let layer = parse_layer(&env.data)?;
            let limit = parse_limit(&env.data)?;
            let rows = memory::list(db, &MemoryFilter::new(Some(bot_id), layer), limit)?;
            let mut map = ok_data(request_id, "list");
            map.insert("count".into(), json!(rows.len()));
            map.insert(
                "items".into(),
                json!(rows.iter().map(|r| r.to_json()).collect::<Vec<_>>()),
            );
            Ok(Value::Object(map))
        })(),
        "search" => (|| {
            let layer = parse_layer(&env.data)?;
            let limit = parse_limit(&env.data)?;
            let query = parse_required_str(&env.data, "query", "记忆搜索缺少关键词（q/query）")?;
            if query.chars().count() > MAX_QUERY_CHARS {
                return Err(invalid(format!(
                    "记忆搜索词过长（上限 {MAX_QUERY_CHARS} 字符）"
                )));
            }
            let rows = memory::search(db, &MemoryFilter::new(Some(bot_id), layer), query, limit)?;
            let mut map = ok_data(request_id, "search");
            map.insert("count".into(), json!(rows.len()));
            map.insert(
                "items".into(),
                json!(rows.iter().map(|r| r.to_json()).collect::<Vec<_>>()),
            );
            Ok(Value::Object(map))
        })(),
        "add" => (|| {
            let layer = match parse_layer(&env.data)? {
                Some(layer) => layer,
                None => return Err(invalid("新建记忆需要 layer（profile|projects|episodic）")),
            };
            let content = parse_required_str(
                &env.data,
                "content",
                &format!("记忆内容不能为空（上限 {MAX_CONTENT_CHARS} 字符）"),
            )?;
            let key = data_str(&env.data, "key").map(str::trim).unwrap_or("");
            if key.chars().count() > MAX_KEY_CHARS {
                return Err(invalid(format!(
                    "记忆 key 过长（上限 {MAX_KEY_CHARS} 字符）"
                )));
            }
            let row = memory::add(
                db,
                &NewMemory::new(bot_id, layer, key, content)
                    .with_source("web")
                    .with_provenance("gateway-web"),
                now,
            )?;
            let mut map = ok_data(request_id, "add");
            map.insert("item".into(), row.to_json());
            Ok(Value::Object(map))
        })(),
        "update" => (|| {
            let id = parse_required_str(&env.data, "id", "更新记忆需要 id（请刷新列表后重试）")?;
            let layer = data_str(&env.data, "layer");
            let key = data_str(&env.data, "key");
            let content = data_str(&env.data, "content");
            if layer.is_none() && key.is_none() && content.is_none() {
                return Err(invalid("更新记忆至少需要 content/layer/key 之一"));
            }
            let existing = match memory::get(db, id)? {
                Some(row) => row,
                None => {
                    return Ok(json!({
                        "requestId": request_id, "ok": false, "action": "update",
                        "error": {"code": "not_found", "message": "记忆不存在或已被忘记，请刷新列表后重试"},
                    }))
                }
            };
            if existing.bot_id != bot_id {
                return Err(invalid(
                    "该记忆不属于当前助手（botId 不匹配），请刷新列表后重试",
                ));
            }
            match memory::update(db, id, layer, key, content, now)? {
                Some(row) => {
                    let mut map = ok_data(request_id, "update");
                    map.insert("item".into(), row.to_json());
                    Ok(Value::Object(map))
                }
                None => Ok(json!({
                    "requestId": request_id, "ok": false, "action": "update",
                    "error": {"code": "not_found", "message": "记忆不存在或已被忘记，请刷新列表后重试"},
                })),
            }
        })(),
        "forget" => (|| {
            let id = parse_required_str(&env.data, "id", "忘记记忆需要 id（请刷新列表后重试）")?;
            let existing = match memory::get(db, id)? {
                Some(row) => row,
                None => {
                    return Ok(json!({
                        "requestId": request_id, "ok": true, "action": "forget",
                        "forgotten": false, "id": id,
                    }))
                }
            };
            if existing.bot_id != bot_id {
                return Err(invalid(
                    "该记忆不属于当前助手（botId 不匹配），请刷新列表后重试",
                ));
            }
            let forgotten = memory::forget(db, id, now)?;
            Ok(json!({
                "requestId": request_id, "ok": true, "action": "forget",
                "forgotten": forgotten, "id": id,
            }))
        })(),
        _ => unreachable!("action whitelist checked above"),
    };

    match result {
        // 成功与业务失败（not_found 等）由各 action 直接组装，原样回传。
        Ok(data) => Ok(vec![frame(data, Some(bot_id))]),
        Err(V2Error::Config(message)) => {
            // 参数/冲突类 Config 错误映射为稳定 code；实现细节（条目不存在）走 action 内的 not_found。
            let code = if message.contains("已存在") {
                "conflict"
            } else {
                "invalid_args"
            };
            Ok(vec![frame(
                error_data(request_id, action, code, &message),
                Some(bot_id),
            )])
        }
        Err(err) => Ok(vec![frame(
            error_data(
                request_id,
                action,
                "internal",
                &format!("记忆操作失败，请稍后重试（内部错误：{err}）"),
            ),
            Some(bot_id),
        )]),
    }
}
