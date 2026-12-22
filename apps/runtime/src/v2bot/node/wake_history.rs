//! R11 / O4b：`wake.history.request` / `wake.history.response` —— Web 任务历史页的 runtime 侧。
//!
//! 安全边界（与 `docs/v2.md` §31 / `docs/ws-v2-node-protocol.md` §18 一致）：
//! - 只接受已分配给本节点的 gateway bot（`source='gateway'` 且 `owner_node_id == 自身 nodeId`）；
//! - `status` / `queueStatus` 白名单，`limit` 1..200（缺省 50，超出按 200）；
//! - 响应只含任务元数据与截断后的文案（`triggerText` ≤ 500、`lastError` ≤ 4000、队列 `text` ≤ 500），
//!   不含节点 token/密钥；live-only，不写 outbox、不写日志。

use serde_json::{json, Value};

use crate::v2bot::db::Db;
use crate::v2bot::protocol::{Envelope, MessageType};
use crate::v2bot::{V2Error, V2Result};

use super::state::make_frame;

/// run 状态白名单。
pub const WAKE_RUN_STATUSES: [&str; 4] = ["running", "ok", "failed", "cancelled"];
/// 队列状态白名单。
pub const WAKE_QUEUE_STATUSES: [&str; 5] = ["pending", "paused", "consumed", "done", "failed"];
/// 单次返回上限。
pub const WAKE_HISTORY_LIMIT_MAX: usize = 200;
/// 缺省返回条数。
pub const WAKE_HISTORY_LIMIT_DEFAULT: usize = 50;
const TRIGGER_TEXT_MAX: usize = 500;
const LAST_ERROR_MAX: usize = 4000;
const QUEUE_TEXT_MAX: usize = 500;

fn data_str<'a>(data: &'a Value, key: &str) -> Option<&'a str> {
    data.get(key).and_then(Value::as_str)
}

fn invalid(message: impl Into<String>) -> V2Error {
    V2Error::Config(message.into())
}

/// 截断到「最多 `max` 个字符」（含省略号本身），保证响应帧大小可预期。
fn truncate_chars(raw: &str, max: usize) -> String {
    let trimmed = raw.trim();
    if trimmed.chars().count() <= max {
        return trimmed.to_string();
    }
    let mut out: String = trimmed.chars().take(max.saturating_sub(1)).collect();
    out.push('…');
    out
}

fn parse_limit(data: &Value) -> V2Result<usize> {
    match data.get("limit") {
        None | Some(Value::Null) => Ok(WAKE_HISTORY_LIMIT_DEFAULT),
        Some(v) => {
            let n = v
                .as_i64()
                .or_else(|| v.as_u64().map(|u| u.min(i64::MAX as u64) as i64))
                .ok_or_else(|| invalid("任务历史 limit 必须是整数（1–200）"))?;
            if n <= 0 {
                return Err(invalid("任务历史 limit 必须大于 0（1–200）"));
            }
            Ok((n as usize).min(WAKE_HISTORY_LIMIT_MAX))
        }
    }
}

fn parse_status<'a>(
    data: &'a Value,
    key: &str,
    allowed: &[&str],
    label: &str,
) -> V2Result<Option<&'a str>> {
    match data_str(data, key).map(str::trim).filter(|s| !s.is_empty()) {
        None => Ok(None),
        Some(raw) if allowed.contains(&raw) => Ok(Some(raw)),
        Some(raw) => Err(invalid(format!(
            "{label} 非法：{raw}（只支持 {}）",
            allowed.join("|")
        ))),
    }
}

fn run_value(run: &crate::v2bot::db::WakeRunRow) -> Value {
    json!({
        "wakeId": run.wake_id,
        "botId": run.bot_id,
        "sessionId": run.session_id,
        "trigger": run.trigger,
        "eventId": run.event_id,
        "rerunOf": run.rerun_of,
        "status": run.status,
        "attempt": run.attempt,
        "lastError": run.last_error.as_deref().map(|e| truncate_chars(e, LAST_ERROR_MAX)),
        "triggerText": run.trigger_text.as_deref().map(|t| truncate_chars(t, TRIGGER_TEXT_MAX)),
        "scheduledAt": run.scheduled_at,
        "startedAt": run.started_at,
        "finishedAt": run.finished_at,
    })
}

fn queue_value(row: &crate::v2bot::db::WakeQueueRow) -> Value {
    json!({
        "queueId": row.queue_id,
        "botId": row.bot_id,
        "trigger": row.trigger,
        "eventId": row.event_id,
        "rerunOf": row.rerun_of,
        "status": row.status,
        "text": truncate_chars(&row.text, QUEUE_TEXT_MAX),
        "createdAt": row.created_at,
        "consumedAt": row.consumed_at,
    })
}

fn error_data(request_id: &str, code: &str, message: &str) -> Value {
    json!({
        "requestId": request_id,
        "ok": false,
        "error": {"code": code, "message": message},
    })
}

/// 处理一帧 `wake.history.request`，返回要回发的 `wake.history.response`（requestId 空则丢弃）。
pub fn handle_wake_history_request(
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
    let frame = |data: Value, bot_id: Option<&str>| {
        make_frame(
            MessageType::WakeHistoryResponse,
            self_node_id,
            bot_id,
            data,
            now,
        )
    };
    let bot_id = data_str(&env.data, "botId").map(str::trim).unwrap_or("");
    if bot_id.is_empty() {
        return Ok(vec![frame(
            error_data(
                request_id,
                "invalid_args",
                "任务历史请求缺少 botId（需要助手 ID）",
            ),
            None,
        )]);
    }
    if bot_id.chars().count() > 200 {
        return Ok(vec![frame(
            error_data(request_id, "invalid_args", "botId 过长（上限 200 字符）"),
            None,
        )]);
    }
    let bot = match db.get_bot(bot_id) {
        Ok(Some(bot)) => bot,
        Ok(None) => {
            return Ok(vec![frame(
                error_data(
                    request_id,
                    "bot_not_found",
                    "未找到该助手：它可能尚未分配给当前节点，请在节点页改派后重试",
                ),
                Some(bot_id),
            )])
        }
        Err(err) => return Err(err),
    };
    if bot.source != "gateway" || bot.owner_node_id.trim() != self_node_id.trim() {
        return Ok(vec![frame(
            error_data(
                request_id,
                "forbidden",
                "该助手不属于当前节点，禁止查看本机任务历史；请检查节点改派或登录账号",
            ),
            Some(bot_id),
        )]);
    }

    let run_status = match parse_status(&env.data, "status", &WAKE_RUN_STATUSES, "任务状态 status")
    {
        Ok(v) => v,
        Err(V2Error::Config(message)) => {
            return Ok(vec![frame(
                error_data(request_id, "invalid_args", &message),
                Some(bot_id),
            )])
        }
        Err(err) => return Err(err),
    };
    let queue_status = match parse_status(
        &env.data,
        "queueStatus",
        &WAKE_QUEUE_STATUSES,
        "队列状态 queueStatus",
    ) {
        Ok(v) => v,
        Err(V2Error::Config(message)) => {
            return Ok(vec![frame(
                error_data(request_id, "invalid_args", &message),
                Some(bot_id),
            )])
        }
        Err(err) => return Err(err),
    };
    let limit = match parse_limit(&env.data) {
        Ok(v) => v,
        Err(V2Error::Config(message)) => {
            return Ok(vec![frame(
                error_data(request_id, "invalid_args", &message),
                Some(bot_id),
            )])
        }
        Err(err) => return Err(err),
    };

    let mut runs = match db.list_wake_runs(bot_id) {
        Ok(rows) => rows,
        Err(err) => return internal_frame(frame, request_id, bot_id, err),
    };
    if let Some(status) = run_status {
        runs.retain(|r| r.status == status);
    }
    // 最近优先（同秒按写入顺序倒序），再取前 limit 条。
    runs.reverse();
    runs.truncate(limit);
    let failed = runs.iter().filter(|r| r.status == "failed").count();
    let queue = match db.list_wake_queue(bot_id, queue_status, limit) {
        Ok(rows) => rows,
        Err(err) => return internal_frame(frame, request_id, bot_id, err),
    };
    let paused_at = match db.bot_paused_at(bot_id) {
        Ok(v) => v,
        Err(err) => return internal_frame(frame, request_id, bot_id, err),
    };
    let data = json!({
        "requestId": request_id,
        "ok": true,
        "botId": bot_id,
        "paused": paused_at.is_some(),
        "pausedAt": paused_at,
        "nextWakeAt": bot.next_wake_at,
        "runs": runs.iter().map(run_value).collect::<Vec<_>>(),
        "queue": queue.iter().map(queue_value).collect::<Vec<_>>(),
        "counts": {"runs": runs.len(), "queue": queue.len(), "failed": failed},
    });
    Ok(vec![frame(data, Some(bot_id))])
}

fn internal_frame(
    frame: impl Fn(Value, Option<&str>) -> Envelope,
    request_id: &str,
    bot_id: &str,
    err: V2Error,
) -> V2Result<Vec<Envelope>> {
    Ok(vec![frame(
        error_data(
            request_id,
            "internal",
            &format!("读取任务历史失败，请稍后重试（内部错误：{err}）"),
        ),
        Some(bot_id),
    )])
}
