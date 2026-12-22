//! M3.5：`turn.prompt` / `turn.cancel` 在 runtime 本地的处理。
//!
//! - 幂等：`processed_prompts(idempotency_key PK)` 去重；重复 prompt 不重跑，回一条
//!   `turn.terminal{status:"duplicate"}` 事件（经 outbox 上送，网关可据此 ack 原 prompt）。
//! - 执行：复用 `v2bot::turn::execute_turn_with_run_id`（内部走 `agent::run_turn`）；
//!   执行结果事件按 seq 写入本地 `outbox`（`type='turn.event'`），由 `sync.push` 批量上送。
//! - 并发：文件库时在独立线程打开第二个连接执行（不阻塞会话循环，`turn.cancel` 可置取消令牌）；
//!   `:memory:` 测试库退化为同步执行（SQLite 内存库不可跨连接共享）。
//! - 任何日志/错误都不包含 prompt 正文或节点令牌。

use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

use serde_json::{json, Value};

use crate::v2bot::config::V2BotConfig;
use crate::v2bot::db::Db;
use crate::v2bot::protocol::Envelope;
use crate::v2bot::turn::{self, EventLog, EVENT_TURN_TERMINAL, KIND_TERMINAL};
use crate::v2bot::{now_secs, V2Result};

use super::permission::PermissionGate;

/// `turn.prompt.data.text` 的最大字节数（与网关侧 64 KiB 上限一致）。
pub const MAX_PROMPT_BYTES: usize = 64 * 1024;

/// 本地 outbox 中 turn 事件的 `type`。
pub const OUTBOX_TYPE_TURN_EVENT: &str = "turn.event";

/// 正在执行的 runId → 取消令牌。
pub type ActiveRuns = Arc<Mutex<HashMap<String, Arc<AtomicBool>>>>;

/// `turn.prompt` 处理结果分类。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum PromptAction {
    /// 首次收到并已开始执行。
    Accepted,
    /// 幂等键已处理过：不重复执行。
    Duplicate,
    /// 帧非法 / 未知 bot / 无执行配置。
    Rejected,
    /// 事件已入本地队列（bot 处于暂停中），恢复后执行。
    Queued,
}

/// `turn.prompt` 处理摘要（不含 prompt 正文）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PromptOutcome {
    pub idempotency_key: String,
    pub action: PromptAction,
    pub run_id: Option<String>,
}

fn field_str(data: &Value, key: &str) -> String {
    data.get(key)
        .and_then(Value::as_str)
        .unwrap_or("")
        .trim()
        .to_string()
}

/// 从信封/载荷提取 `botId`。
pub fn prompt_bot_id(env: &Envelope) -> String {
    let from_env = env.bot_id.as_deref().unwrap_or("").trim();
    if !from_env.is_empty() {
        return from_env.to_string();
    }
    field_str(&env.data, "botId")
}

fn prompt_session_id(env: &Envelope) -> String {
    let from_env = env.session_id.as_deref().unwrap_or("").trim();
    if !from_env.is_empty() {
        return from_env.to_string();
    }
    field_str(&env.data, "sessionId")
}

/// 幂等键：优先信封 `idempotencyKey`，其次 `data.idempotencyKey`；缺省生成 `<botId>:<session|->:<uuid>`。
pub fn prompt_idempotency_key(env: &Envelope, bot_id: &str, session_id: &str) -> String {
    let from_env = env.idempotency_key.as_deref().unwrap_or("").trim();
    if !from_env.is_empty() {
        return from_env.to_string();
    }
    let from_data = field_str(&env.data, "idempotencyKey");
    if !from_data.is_empty() {
        return from_data;
    }
    let sess = if session_id.trim().is_empty() {
        "-"
    } else {
        session_id.trim()
    };
    format!("{bot_id}:{sess}:{}", turn::new_event_id())
}

fn safe_reason(err: &crate::v2bot::V2Error) -> String {
    let text = err.to_string();
    text.chars().take(300).collect()
}

/// 把一次 turn 的全部事件按 seq 顺序写入本地 outbox（`eventId` 唯一约束保证幂等）。
pub fn persist_events(
    db: &Db,
    bot_id: &str,
    fallback_session: &str,
    execution: &turn::TurnExecution,
    now: i64,
) -> V2Result<usize> {
    let sess = if execution.session_id.trim().is_empty() {
        if fallback_session.trim().is_empty() {
            "-"
        } else {
            fallback_session
        }
    } else {
        execution.session_id.as_str()
    };
    let mut inserted = 0usize;
    for event in execution.events.events() {
        let payload = event.to_data();
        if db.insert_outbox(
            &event.event_id,
            OUTBOX_TYPE_TURN_EVENT,
            bot_id,
            sess,
            &payload,
            now,
        )? {
            inserted += 1;
        }
    }
    Ok(inserted)
}

/// 只发一条 `turn.terminal` 事件（未知 bot / 重复幂等键 / 无配置等场景）。
pub fn emit_terminal_only(
    db: &Db,
    bot_id: &str,
    session_id: &str,
    idempotency_key: &str,
    status: &str,
    reason: &str,
    now: i64,
) -> V2Result<Option<i64>> {
    let run_id = turn::new_run_id();
    let mut log = EventLog::new(run_id);
    let event = log.emit(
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
    let sess = if session_id.trim().is_empty() {
        "-"
    } else {
        session_id
    };
    db.insert_outbox(
        &event.event_id,
        OUTBOX_TYPE_TURN_EVENT,
        bot_id,
        sess,
        &event.to_data(),
        now,
    )?;
    Ok(db.outbox_id_by_event_id(&event.event_id)?)
}

/// 处理一帧 `turn.prompt`：幂等占位 → 执行（文件库异步线程 / 内存库同步）→ 事件落 outbox。
pub fn handle_turn_prompt(
    db: &Db,
    cfg: &V2BotConfig,
    node_token: &str,
    active: &ActiveRuns,
    gate: Option<Arc<PermissionGate>>,
    env: &Envelope,
    now: i64,
) -> V2Result<PromptOutcome> {
    let bot_id = prompt_bot_id(env);
    let session_id = prompt_session_id(env);
    let text = field_str(&env.data, "text");
    let key = prompt_idempotency_key(env, &bot_id, &session_id);
    if bot_id.is_empty() || text.is_empty() || text.len() > MAX_PROMPT_BYTES {
        return Ok(PromptOutcome {
            idempotency_key: key,
            action: PromptAction::Rejected,
            run_id: None,
        });
    }
    let Some(bot) = db.get_bot(&bot_id)? else {
        emit_terminal_only(db, &bot_id, &session_id, &key, "failed", "unknown_bot", now)?;
        return Ok(PromptOutcome {
            idempotency_key: key,
            action: PromptAction::Rejected,
            run_id: None,
        });
    };
    if !db.mark_prompt_processed(&key, &bot_id, now)? {
        emit_terminal_only(
            db,
            &bot_id,
            &session_id,
            &key,
            "duplicate",
            "already_processed",
            now,
        )?;
        return Ok(PromptOutcome {
            idempotency_key: key,
            action: PromptAction::Duplicate,
            run_id: None,
        });
    }
    // R10：签名 webhook 事件（`trigger:"event"` + `eventId`）统一落本地 `wake_queue` /
    // `wake_runs(event_id)`：暂停中只入队，恢复后由 events::run_queued_wakes_once drain。
    let trigger = field_str(&env.data, "trigger");
    let event_id = field_str(&env.data, "eventId");
    let mut event_wake_id: Option<String> = None;
    if trigger == "event" && !event_id.is_empty() {
        if db.bot_paused_at(&bot_id)?.is_some() {
            let queue_id = format!("{bot_id}:q:{key}");
            let inserted = db.enqueue_wake(
                &queue_id,
                &bot_id,
                "event",
                Some(&event_id),
                &text,
                None,
                now,
            )?;
            emit_terminal_only(
                db,
                &bot_id,
                &session_id,
                &key,
                "queued",
                if inserted {
                    "bot_paused"
                } else {
                    "already_queued"
                },
                now,
            )?;
            return Ok(PromptOutcome {
                idempotency_key: key,
                action: PromptAction::Queued,
                run_id: None,
            });
        }
        let run_session = if session_id.trim().is_empty() {
            "-"
        } else {
            session_id.as_str()
        };
        let wake_id = format!("{bot_id}:event:{event_id}");
        if !db.claim_wake_attempt(
            &wake_id,
            &bot_id,
            run_session,
            "event",
            now,
            1,
            now,
            Some(&event_id),
            None,
            Some(&text),
        )? {
            emit_terminal_only(
                db,
                &bot_id,
                &session_id,
                &key,
                "duplicate",
                "event_already_ran",
                now,
            )?;
            return Ok(PromptOutcome {
                idempotency_key: key,
                action: PromptAction::Duplicate,
                run_id: None,
            });
        }
        event_wake_id = Some(wake_id);
    }

    // 调用方可下发 runId（网关派发 turn.prompt 时生成并随 data.runId 下发，供浏览器 abort 精确命中）；
    // 缺省或为空时保持随机生成。
    let provided_run_id = field_str(&env.data, "runId");
    let run_id = if provided_run_id.is_empty() {
        turn::new_run_id()
    } else {
        provided_run_id
    };
    // M4.5：标记该 prompt 正在执行（status='running' + runId），崩溃/重启后由
    // recover_interrupted_prompts 置 failed 并补发 terminal。
    db.set_prompt_run_id(&key, &run_id, now)?;
    let cancel = Arc::new(AtomicBool::new(false));
    active
        .lock()
        .map_err(|_| crate::v2bot::V2Error::Lock("active runs poisoned".into()))?
        .insert(run_id.clone(), Arc::clone(&cancel));
    let requested_session = if session_id.trim().is_empty() {
        None
    } else {
        Some(session_id.clone())
    };
    let mut threaded = false;
    if db.path() != ":memory:" {
        let db_path = db.path().to_string();
        let cfg2 = cfg.clone();
        let bot2 = bot.clone();
        let token2 = node_token.to_string();
        let key2 = key.clone();
        let bot_id2 = bot_id.clone();
        let session_id2 = session_id.clone();
        let run_id2 = run_id.clone();
        let active2 = Arc::clone(active);
        let cancel2 = Arc::clone(&cancel);
        let req_session2 = requested_session.clone();
        let text2 = text.clone();
        let gate2 = gate.clone();
        let event_wake2 = event_wake_id.clone();
        let spawned = std::thread::Builder::new()
            .name("v2-node-turn".to_string())
            .spawn(move || {
                let outcome = Db::open(&db_path).and_then(|tdb| {
                    let execution = turn::execute_turn_with_run_id(
                        &tdb,
                        &cfg2,
                        &bot2,
                        Some(&token2),
                        req_session2.as_deref(),
                        &text2,
                        &key2,
                        &run_id2,
                        &cancel2,
                        gate2.as_deref(),
                    );
                    let persisted =
                        persist_events(&tdb, &bot_id2, &session_id2, &execution, now_secs());
                    let _ = tdb.set_prompt_status(
                        &key2,
                        if persisted.is_ok() { "done" } else { "failed" },
                    );
                    if let Some(id) = event_wake2.as_deref() {
                        match &persisted {
                            Ok(_) => {
                                let _ = tdb.finish_wake_with_error(id, "ok", None, now_secs());
                            }
                            Err(err) => {
                                let msg: String = err.to_string().chars().take(500).collect();
                                let _ = tdb.finish_wake_with_error(
                                    id,
                                    "failed",
                                    Some(&msg),
                                    now_secs(),
                                );
                            }
                        }
                    }
                    persisted
                });
                if let Err(err) = outcome {
                    eprintln!(
                        "v2-node turn failed run={run_id2} error={}",
                        safe_reason(&err)
                    );
                }
                if let Ok(mut map) = active2.lock() {
                    map.remove(&run_id2);
                }
            });
        threaded = spawned.is_ok();
        if !threaded {
            if let Ok(mut map) = active.lock() {
                map.remove(&run_id);
            }
        }
    }
    if !threaded {
        let execution = turn::execute_turn_with_run_id(
            db,
            cfg,
            &bot,
            Some(node_token),
            requested_session.as_deref(),
            &text,
            &key,
            &run_id,
            &cancel,
            gate.as_deref(),
        );
        let persisted = persist_events(db, &bot_id, &session_id, &execution, now_secs());
        let _ = db.set_prompt_status(&key, if persisted.is_ok() { "done" } else { "failed" });
        if let Some(id) = event_wake_id.as_deref() {
            match &persisted {
                Ok(_) => db.finish_wake_with_error(id, "ok", None, now_secs())?,
                Err(err) => {
                    let msg: String = err.to_string().chars().take(500).collect();
                    db.finish_wake_with_error(id, "failed", Some(&msg), now_secs())?;
                }
            }
        }
        persisted?;
        if let Ok(mut map) = active.lock() {
            map.remove(&run_id);
        }
    }
    Ok(PromptOutcome {
        idempotency_key: key,
        action: PromptAction::Accepted,
        run_id: Some(run_id),
    })
}

/// 处理 `turn.cancel`：在当前活跃 run 中查找并置取消令牌；返回命中的 runId。
pub fn handle_turn_cancel(active: &ActiveRuns, env: &Envelope) -> Option<String> {
    let run_id = field_str(&env.data, "runId");
    if run_id.is_empty() {
        return None;
    }
    let map = active.lock().ok()?;
    let flag = map.get(&run_id)?;
    flag.store(true, Ordering::SeqCst);
    Some(run_id)
}
