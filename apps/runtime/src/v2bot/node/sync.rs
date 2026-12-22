//! M3.5：本地 outbox 的 `turn.event` 经 `sync.push` 批量上送，`sync.ack` 推进游标。
//!
//! - 每批最多 [`SYNC_PUSH_MAX_EVENTS`] 条，按 outbox `id` 升序，按 botId 分组；
//! - `sync.push.data = {botId, cursor, events:[{eventId, type, seq, payload, outboxId}]}`；
//! - 收到 `sync.ack{botId, cursor, ackedIds[]}` 后 `mark_outbox_sent` 并把 `node_cursor`
//!   推进到本批已确认的最大 outbox id（单调不回退）；
//! - 已发出但未收到 ack 的事件在 [`SYNC_RETRY_AFTER`] 后可重发（网关按 eventId 去重）；
//! - `node.hello.data.resumeCursor = {botId, lastAckedOutboxId}` 取自 `latest_node_cursor`。

use std::collections::HashMap;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{json, Value};

use crate::v2bot::db::{Db, OutboxRow};
use crate::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};
use crate::v2bot::{format_ts, V2Result};

use super::turn_handler::{emit_terminal_only, OUTBOX_TYPE_TURN_EVENT};

/// 单次 `sync.push` 最多上送的事件条数（协议与切片约定 50）。
pub const SYNC_PUSH_MAX_EVENTS: usize = 50;

/// 已发送未确认的重发窗口（连接断开后重连由新会话重新构建）。
pub const SYNC_RETRY_AFTER: Duration = Duration::from_secs(5);

fn next_push_id() -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = COUNTER.fetch_add(1, Ordering::SeqCst);
    format!("sync.push-{nanos:x}-{seq:x}")
}

/// 记录本会话内已发出但尚未 ack 的 outbox 行，避免同一批被重复构建。
#[derive(Debug, Default)]
pub struct SyncTracker {
    in_flight: HashMap<i64, Instant>,
}

impl SyncTracker {
    pub fn new() -> Self {
        Self::default()
    }

    /// 清空 in-flight 记录（新连接时调用，允许立即补发未 ack 的事件）。
    pub fn reset(&mut self) {
        self.in_flight.clear();
    }

    pub fn in_flight_count(&self) -> usize {
        self.in_flight.len()
    }

    fn expire(&mut self, now: Instant) {
        self.in_flight
            .retain(|_, sent_at| now.duration_since(*sent_at) < SYNC_RETRY_AFTER);
    }
}

/// 待上送的 `turn.event` 行（status='pending' 且到期）。
pub fn pending_turn_events(db: &Db, now: i64) -> V2Result<Vec<OutboxRow>> {
    db.outbox_due_by_type(OUTBOX_TYPE_TURN_EVENT, now, SYNC_PUSH_MAX_EVENTS as i64)
}

/// 构造本批 `sync.push` 帧（按 botId 分组，按 outbox id 升序）。
pub fn build_sync_pushes(
    db: &Db,
    node_id: &str,
    tracker: &mut SyncTracker,
    now: i64,
) -> V2Result<Vec<Envelope>> {
    let rows = pending_turn_events(db, now)?;
    let instant = Instant::now();
    tracker.expire(instant);
    let mut groups: Vec<(String, Vec<&OutboxRow>)> = Vec::new();
    for row in &rows {
        if tracker.in_flight.contains_key(&row.id) {
            continue;
        }
        match groups.iter_mut().find(|(bot, _)| bot == &row.bot_id) {
            Some((_, list)) => list.push(row),
            None => groups.push((row.bot_id.clone(), vec![row])),
        }
    }
    let mut frames = Vec::new();
    for (bot_id, list) in groups {
        let cursor = db.get_node_cursor(&bot_id)?;
        let mut events = Vec::with_capacity(list.len());
        for row in &list {
            let payload: Value = serde_json::from_str(&row.payload).unwrap_or_else(|_| json!({}));
            let event_id = payload
                .get("eventId")
                .and_then(Value::as_str)
                .unwrap_or(&row.event_id)
                .to_string();
            let seq = payload.get("seq").and_then(Value::as_i64).unwrap_or(0);
            events.push(json!({
                "eventId": event_id,
                "type": OUTBOX_TYPE_TURN_EVENT,
                "seq": seq,
                "payload": payload,
                "outboxId": row.id,
            }));
            tracker.in_flight.insert(row.id, instant);
        }
        frames.push(Envelope {
            v: PROTOCOL_VERSION,
            msg_type: MessageType::SyncPush,
            id: next_push_id(),
            ts: format_ts(now),
            node_id: node_id.to_string(),
            bot_id: Some(bot_id.clone()),
            session_id: None,
            seq: None,
            ack: false,
            idempotency_key: None,
            data: json!({
                "botId": bot_id,
                "cursor": cursor,
                "events": events,
            }),
        });
    }
    Ok(frames)
}

/// 一次 `sync.ack` 的应用结果。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct AckOutcome {
    pub bot_id: String,
    /// 本次被标记为 sent 的 outbox 行数。
    pub acked: usize,
    /// 网关回的游标（同 run 事件 seq 的最大值；仅供记录）。
    pub gateway_cursor: i64,
    /// 运行时本地 `node_cursor`（最后确认的 outbox id，单调）。
    pub local_cursor: i64,
}

fn acked_ids(data: &Value) -> Vec<i64> {
    let mut ids: Vec<i64> = data
        .get("ackedIds")
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .filter_map(Value::as_i64)
                .filter(|id| *id > 0)
                .collect()
        })
        .unwrap_or_default();
    ids.sort_unstable();
    ids.dedup();
    ids
}

/// 处理 `sync.ack`：`mark_outbox_sent` + 单调推进 `node_cursor`。
pub fn handle_sync_ack(
    db: &Db,
    tracker: &mut SyncTracker,
    env: &Envelope,
    now: i64,
) -> V2Result<AckOutcome> {
    let data = &env.data;
    let mut bot_id = data
        .get("botId")
        .and_then(Value::as_str)
        .map(str::trim)
        .unwrap_or("")
        .to_string();
    if bot_id.is_empty() {
        bot_id = env.bot_id.as_deref().unwrap_or("").trim().to_string();
    }
    let gateway_cursor = data.get("cursor").and_then(Value::as_i64).unwrap_or(0);
    let ids = acked_ids(data);
    let mut acked = 0usize;
    let mut local_cursor = 0i64;
    if !ids.is_empty() {
        acked = db.mark_outbox_sent(&ids, now)?;
        for id in &ids {
            tracker.in_flight.remove(id);
        }
        let max_id = *ids.iter().max().unwrap_or(&0);
        if bot_id.is_empty() {
            if let Some(row) = db.outbox_get(max_id)? {
                bot_id = row.bot_id;
            }
        }
        if !bot_id.is_empty() {
            db.set_node_cursor(&bot_id, max_id, now)?;
            local_cursor = db.get_node_cursor(&bot_id)?;
        }
    } else if !bot_id.is_empty() {
        local_cursor = db.get_node_cursor(&bot_id)?;
    }
    Ok(AckOutcome {
        bot_id,
        acked,
        gateway_cursor,
        local_cursor,
    })
}

/// M4.5：单次 `sync.pull` 默认请求条数（网关缺省 50，上限 100）。
pub const SYNC_PULL_LIMIT_DEFAULT: i64 = 50;
pub const SYNC_PULL_LIMIT_MAX: i64 = 100;
/// M4.5：单轮分页同步最多请求页数（缺省 20，可由 `v2bot.node.syncPullMaxPages` 调整）。
pub const SYNC_PULL_MAX_PAGES_DEFAULT: usize = 20;
/// M4.5：相邻两页 `sync.pull` 的最小间隔。
pub const SYNC_PULL_PAGE_DELAY: Duration = Duration::from_millis(50);

fn next_pull_id() -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = COUNTER.fetch_add(1, Ordering::SeqCst);
    format!("sync.pull-{nanos:x}-{seq:x}")
}

/// M4.5：构造一帧 `sync.pull`（runtime→gw，向网关拉取 `botSeq > afterSeq` 的历史事件）。
///
/// `limit` 取值 1..=100（<=0 用缺省 50，超过 100 截断为 100）。
pub fn build_sync_pull(node_id: &str, bot_id: &str, after_seq: i64, limit: i64) -> Envelope {
    let limit = if limit <= 0 {
        SYNC_PULL_LIMIT_DEFAULT
    } else {
        limit.min(SYNC_PULL_LIMIT_MAX)
    };
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type: MessageType::SyncPull,
        id: next_pull_id(),
        ts: format_ts(crate::v2bot::now_secs()),
        node_id: node_id.to_string(),
        bot_id: Some(bot_id.to_string()),
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({
            "botId": bot_id,
            "afterSeq": after_seq.max(0),
            "limit": limit,
        }),
    }
}

/// M4.5：`sync.pull.result` / 单页应用结果。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct PullApplyOutcome {
    /// 网关是否支持该 bot 的拉取（否则为 false，本页不落库）。
    pub supported: bool,
    /// 网关是否还有下一页（`botSeq` 继续递增）。
    pub has_more: bool,
    /// 本页首次应用（写入 `synced_events`）的事件数（含被跳过的自身 outbox 事件）。
    pub imported: usize,
    /// 其中命中本地 outbox（自身产生、已/待上送）而跳过重建的事件数。
    pub skipped_own: usize,
    /// 本页由历史事件重建出的 `messages` 行数。
    pub messages_created: usize,
    /// 应用后该 bot 的网关历史游标（`synced_cursor`，单调不回退）。
    pub cursor: i64,
}

/// M4.5：应用一页 `sync.pull.result`。
///
/// 规则：
/// - 逐条按 `(bot_id, eventId)` 写入 `synced_events`（`INSERT OR IGNORE`），重复事件不重复应用；
/// - 命中本地 `outbox` 已有 `eventId` 的事件（自身产生）只计数 `skipped_own`，不重建消息；
/// - 仅 `payload.type == "item.completed"` 且 `payload.data.message.role` 为 `user`/`assistant`
///   且 `content` 为字符串时重建消息（`ON CONFLICT(session_id, event_id) DO NOTHING` 幂等）；
/// - tool / delta / terminal 等其他事件不重建为消息（网关仍是权威事件日志），但会记录在
///   `synced_events` 并推进游标；
/// - `cursor` 取网关返回值与事件 `botSeq` 的较大者，并单调写入 `synced_cursor`。
pub fn apply_sync_pull_result(
    db: &Db,
    bot_id: &str,
    env: &Envelope,
    now: i64,
) -> V2Result<PullApplyOutcome> {
    let data = &env.data;
    let supported = data
        .get("supported")
        .and_then(Value::as_bool)
        .unwrap_or(true);
    let has_more = data
        .get("hasMore")
        .and_then(Value::as_bool)
        .unwrap_or(false);
    let mut out = PullApplyOutcome {
        supported,
        has_more,
        ..PullApplyOutcome::default()
    };
    if !supported {
        out.cursor = db.synced_cursor(bot_id)?;
        return Ok(out);
    }
    let gateway_cursor = data
        .get("cursor")
        .and_then(Value::as_i64)
        .unwrap_or(0)
        .max(0);
    let mut max_seq = gateway_cursor;
    let empty = Vec::new();
    let events = data
        .get("events")
        .and_then(Value::as_array)
        .unwrap_or(&empty);
    for item in events {
        let payload = item
            .get("payload")
            .cloned()
            .unwrap_or_else(|| Value::Object(Default::default()));
        let event_id = item
            .get("eventId")
            .and_then(Value::as_str)
            .or_else(|| payload.get("eventId").and_then(Value::as_str))
            .unwrap_or("")
            .trim()
            .to_string();
        if event_id.is_empty() {
            continue;
        }
        let bot_seq = item
            .get("botSeq")
            .and_then(Value::as_i64)
            .or_else(|| item.get("seq").and_then(Value::as_i64))
            .unwrap_or(0)
            .max(0);
        if bot_seq > max_seq {
            max_seq = bot_seq;
        }
        if !db.insert_synced_event(bot_id, &event_id, bot_seq, now)? {
            continue;
        }
        out.imported += 1;
        if db.outbox_id_by_event_id(&event_id)?.is_some() {
            out.skipped_own += 1;
            continue;
        }
        if payload.get("type").and_then(Value::as_str) != Some("item.completed") {
            continue;
        }
        let Some(message) = payload.get("data").and_then(|d| d.get("message")) else {
            continue;
        };
        let role = message.get("role").and_then(Value::as_str).unwrap_or("");
        if role != "user" && role != "assistant" {
            continue;
        }
        let Some(content) = message.get("content").and_then(Value::as_str) else {
            continue;
        };
        let session_id = payload
            .get("sessionId")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim();
        if session_id.is_empty() {
            continue;
        }
        db.ensure_session(bot_id, session_id, "", now)?;
        if db.insert_message_with_event(session_id, role, content, &event_id, now)? {
            out.messages_created += 1;
        }
    }
    db.set_synced_cursor(bot_id, max_seq, now)?;
    out.cursor = db.synced_cursor(bot_id)?;
    Ok(out)
}

/// M4.5：`--v2-node` 启动时恢复被中断的 prompt（kill -9 / 崩溃遗留 `status='running'`）。
///
/// 把每个 `running` 的 prompt 置为 `failed`，并经 outbox 补发 terminal 事件
/// `{status:"failed", reason:"interrupted", promptIdempotencyKey}`；幂等（再次调用返回 0）。
pub fn recover_interrupted_prompts(db: &Db, now: i64) -> V2Result<usize> {
    let rows = db.running_prompts()?;
    let mut restored = 0usize;
    for (key, bot_id, _run_id) in rows {
        if db.set_prompt_status(&key, "failed")? > 0 {
            emit_terminal_only(db, &bot_id, "", &key, "failed", "interrupted", now)?;
            restored += 1;
        }
    }
    Ok(restored)
}
