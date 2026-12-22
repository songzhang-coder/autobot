//! M3.5：turn 事件模型（`turn.event` 载荷与 run 内序号）。
//!
//! 事件形状对齐 `docs/ws-v2-node-protocol.md` §8 与 `docs/v2-node-fixtures/turn_*.json`：
//! `data = {eventId, runId, seq, kind, type, data}`，`kind ∈ snapshot|delta|terminal`，
//! `type` 取 v4 事件名（`item.started`/`item.delta`/`item.completed`/`turn.terminal`）。

use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{SystemTime, UNIX_EPOCH};

use serde_json::{json, Value};

use super::protocol::{Envelope, MessageType, PROTOCOL_VERSION};
use super::{format_ts, now_secs};

/// 事件 `kind` 取值。
pub const KIND_SNAPSHOT: &str = "snapshot";
pub const KIND_DELTA: &str = "delta";
pub const KIND_TERMINAL: &str = "terminal";

/// 事件 `type` 取值。
pub const EVENT_ITEM_STARTED: &str = "item.started";
pub const EVENT_ITEM_DELTA: &str = "item.delta";
pub const EVENT_ITEM_COMPLETED: &str = "item.completed";
pub const EVENT_TURN_TERMINAL: &str = "turn.terminal";

fn next_local_id(prefix: &str) -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = COUNTER.fetch_add(1, Ordering::SeqCst);
    format!("{prefix}-{nanos:x}-{seq:x}")
}

/// 生成新的 turn runId（进程内唯一）。
pub fn new_run_id() -> String {
    next_local_id("turn")
}

/// 生成新的 turn eventId（进程内唯一）。
pub fn new_event_id() -> String {
    next_local_id("evt")
}

/// 一条 turn.event（尚未绑定 nodeId/botId/sessionId 信封层字段）。
#[derive(Debug, Clone, PartialEq)]
pub struct TurnEvent {
    pub event_id: String,
    pub run_id: String,
    pub seq: i64,
    pub kind: String,
    pub event_type: String,
    pub data: Value,
}

impl TurnEvent {
    /// 事件载荷（`turn.event.data`）：`{eventId, runId, seq, kind, type, data}`。
    pub fn to_data(&self) -> Value {
        json!({
            "eventId": self.event_id,
            "runId": self.run_id,
            "seq": self.seq,
            "kind": self.kind,
            "type": self.event_type,
            "data": self.data,
        })
    }

    /// 构造 `turn.event` 协议信封（信封 `seq` 镜像同一 run 的序号）。
    pub fn to_envelope(
        &self,
        node_id: &str,
        bot_id: &str,
        session_id: &str,
        idempotency_key: Option<&str>,
    ) -> Envelope {
        Envelope {
            v: PROTOCOL_VERSION,
            msg_type: MessageType::TurnEvent,
            id: next_local_id("turn.event"),
            ts: format_ts(now_secs()),
            node_id: node_id.to_string(),
            bot_id: Some(bot_id.to_string()),
            session_id: Some(session_id.to_string()),
            seq: Some(self.seq),
            ack: false,
            idempotency_key: idempotency_key.map(str::to_string),
            data: self.to_data(),
        }
    }
}

/// 一次 turn 的事件日志：按序分配 `seq`（从 1 起）与 `eventId`。
#[derive(Debug, Clone)]
pub struct EventLog {
    run_id: String,
    seq: i64,
    events: Vec<TurnEvent>,
}

impl EventLog {
    pub fn new(run_id: impl Into<String>) -> Self {
        Self {
            run_id: run_id.into(),
            seq: 0,
            events: Vec::new(),
        }
    }

    pub fn run_id(&self) -> &str {
        &self.run_id
    }

    pub fn seq(&self) -> i64 {
        self.seq
    }

    pub fn events(&self) -> &[TurnEvent] {
        &self.events
    }

    pub fn is_empty(&self) -> bool {
        self.events.is_empty()
    }

    /// 追加一条事件并分配递增 seq；返回克隆以方便调用方读取。
    pub fn emit(&mut self, kind: &str, event_type: &str, data: Value) -> TurnEvent {
        self.seq += 1;
        let event = TurnEvent {
            event_id: new_event_id(),
            run_id: self.run_id.clone(),
            seq: self.seq,
            kind: kind.to_string(),
            event_type: event_type.to_string(),
            data,
        };
        self.events.push(event.clone());
        event
    }
}

/// 一次 turn 执行结果（供节点 turn 处理器落 outbox 与回发）。
#[cfg(feature = "v2-node")]
#[derive(Debug, Clone)]
pub struct TurnExecution {
    pub run_id: String,
    pub session_id: String,
    pub status: String,
    pub reason: String,
    pub events: EventLog,
    pub outcome: Option<super::agent::WakeOutcome>,
}

/// 执行一轮 prompt：复用 `agent::run_turn`，并始终追加 `turn.terminal` 事件。
#[cfg(feature = "v2-node")]
pub fn execute_turn(
    db: &super::db::Db,
    cfg: &super::config::V2BotConfig,
    bot: &super::db::BotRow,
    node_token: Option<&str>,
    requested_session: Option<&str>,
    prompt: &str,
    idempotency_key: &str,
    cancel: &std::sync::atomic::AtomicBool,
) -> TurnExecution {
    let run_id = new_run_id();
    execute_turn_with_run_id(
        db,
        cfg,
        bot,
        node_token,
        requested_session,
        prompt,
        idempotency_key,
        &run_id,
        cancel,
        None,
    )
}

/// 与 [`execute_turn`] 相同，但由调用方指定 `run_id`（节点处理器需按 runId 登记取消令牌）。
#[cfg(feature = "v2-node")]
#[allow(clippy::too_many_arguments)]
pub fn execute_turn_with_run_id(
    db: &super::db::Db,
    cfg: &super::config::V2BotConfig,
    bot: &super::db::BotRow,
    node_token: Option<&str>,
    requested_session: Option<&str>,
    prompt: &str,
    idempotency_key: &str,
    run_id: &str,
    cancel: &std::sync::atomic::AtomicBool,
    permission_gate: Option<&super::node::permission::PermissionGate>,
) -> TurnExecution {
    let run_id = run_id.to_string();
    let mut events = EventLog::new(run_id.clone());
    let opts = super::agent::TurnOpts {
        session_id: requested_session.filter(|s| !s.trim().is_empty()),
        prompt,
        turn_id: &run_id,
        trigger: "turn.prompt",
        node_token,
        cancel: Some(cancel),
        legacy_outbox: false,
        permission_gate,
    };
    let result = super::agent::run_turn(db, cfg, bot, &opts, &mut events, now_secs());
    let (status, reason, session_id, outcome) = match result {
        Ok(out) => ("ok", String::new(), out.session_id.clone(), Some(out)),
        Err(err) => {
            let cancelled = cancel.load(Ordering::SeqCst);
            let (status, reason) = if cancelled {
                ("cancelled", "cancelled".to_string())
            } else {
                ("failed", err.to_string())
            };
            (
                status,
                reason,
                requested_session.unwrap_or("").to_string(),
                None,
            )
        }
    };
    events.emit(
        KIND_TERMINAL,
        EVENT_TURN_TERMINAL,
        json!({
            "status": status,
            "reason": reason,
            "sessionId": session_id,
            "idempotencyKey": idempotency_key,
            "promptIdempotencyKey": idempotency_key,
        }),
    );
    TurnExecution {
        run_id,
        session_id,
        status: status.to_string(),
        reason,
        events,
        outcome,
    }
}
