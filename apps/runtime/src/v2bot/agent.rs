//! 最小 agentloop：唤醒/轮次 → 本地历史 + system → chat/completions →（最多 N 轮工具）→ 写回本地库。

use std::sync::atomic::{AtomicBool, Ordering};

use serde_json::{json, Value};

use super::config::V2BotConfig;
use super::context;
use super::db::{BotRow, Db, NewLlmUsage};
use super::llm::{self, ChatMessage, ChatRequest, ToolCall};
use super::tools;
use super::turn::{
    EventLog, EVENT_ITEM_COMPLETED, EVENT_ITEM_DELTA, EVENT_ITEM_STARTED, KIND_DELTA, KIND_SNAPSHOT,
};
use super::usage;
use super::{V2Error, V2Result};

/// M1 的工具结果字符上限常量（M2.5 起实际取 `v2bot.context.toolResultChars`，默认同值）。
pub const TOOL_RESULT_MAX_CHARS: usize = context::DEFAULT_TOOL_RESULT_CHARS;

/// 事件里工具结果预览的最大字符数（完整结果仍写入本地消息历史）。
const EVENT_TOOL_PREVIEW_CHARS: usize = 500;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WakeOutcome {
    pub session_id: String,
    pub assistant_message_id: i64,
    pub rounds: usize,
    pub tool_calls: usize,
    pub model: String,
}

/// 一轮执行的参数（M3.5：`run_wake` 与 `turn.prompt` 共用同一实现）。
pub struct TurnOpts<'a> {
    /// 指定的本地会话 id；`None` 时沿用「最近会话或新建」。
    pub session_id: Option<&'a str>,
    pub prompt: &'a str,
    /// 写入 `messages.wake_id` 的轮次 id（wake 用 wake_id；turn 用 run_id）。
    pub turn_id: &'a str,
    pub trigger: &'a str,
    /// v2-node 下用于解析 gateway provider 的节点令牌（仅在内存使用，不落库/日志）。
    pub node_token: Option<&'a str>,
    /// 协作式取消令牌（turn.cancel / 测试注入）。
    pub cancel: Option<&'a AtomicBool>,
    /// 是否写 M2 的 `turn.message` / `turn.terminal` outbox（wake 路径保持；节点 turn 改用 turn.event）。
    pub legacy_outbox: bool,
    /// M4.4：`ask` 权限的浏览器确认门（仅 v2-node 特性；`None` 时不拦截工具执行）。
    #[cfg(feature = "v2-node")]
    pub permission_gate: Option<&'a super::node::permission::PermissionGate>,
}

impl<'a> TurnOpts<'a> {
    pub fn wake(prompt: &'a str, turn_id: &'a str, trigger: &'a str) -> Self {
        Self {
            session_id: None,
            prompt,
            turn_id,
            trigger,
            node_token: None,
            cancel: None,
            legacy_outbox: true,
            #[cfg(feature = "v2-node")]
            permission_gate: None,
        }
    }
}

/// 跑一轮唤醒。成功返回 outcome；失败让调用方标记 `wake_runs` 并写 outbox。
pub fn run_wake(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    wake_text: &str,
    wake_id: &str,
    now: i64,
) -> V2Result<WakeOutcome> {
    run_wake_with_cancel(db, cfg, bot, wake_text, wake_id, now, None)
}

/// R25：可注入协作式取消令牌的唤醒（单轮墙钟预算用 watcher 线程置位）。
///
/// 取消只在轮次/工具边界检查（`check_cancel`），单次 curl 调用仍受 `llm.timeoutSec` 约束。
pub fn run_wake_with_cancel(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    wake_text: &str,
    wake_id: &str,
    now: i64,
    cancel: Option<&AtomicBool>,
) -> V2Result<WakeOutcome> {
    let mut opts = TurnOpts::wake(wake_text, wake_id, "wake");
    opts.cancel = cancel;
    let mut events = EventLog::new(wake_id);
    run_turn(db, cfg, bot, &opts, &mut events, now)
}

fn check_cancel(cancel: Option<&AtomicBool>) -> V2Result<()> {
    if cancel.is_some_and(|c| c.load(Ordering::SeqCst)) {
        return Err(V2Error::Config("cancelled".into()));
    }
    Ok(())
}

fn call_llm(
    db: &Db,
    cfg: &V2BotConfig,
    node_token: Option<&str>,
    model: &str,
    req: &ChatRequest,
) -> V2Result<llm::ChatResponse> {
    #[cfg(feature = "v2-node")]
    {
        if let Some(token) = node_token.filter(|t| !t.trim().is_empty()) {
            return llm::call_for_model(db, token, model, &cfg.llm, req);
        }
    }
    #[cfg(not(feature = "v2-node"))]
    {
        let _ = (db, node_token, model);
    }
    llm::call(&cfg.llm, req)
}

/// O6a / R14：把一次模型响应的 usage 落 `llm_usage`（缺 usage 不记行；未配置价格 est=NULL）。
fn record_llm_usage(
    db: &Db,
    cfg: &V2BotConfig,
    bot_id: &str,
    model: &str,
    resp: &llm::ChatResponse,
    now: i64,
) -> V2Result<()> {
    let Some(usage) = resp.usage else {
        return Ok(());
    };
    let provider_id = if resp.provider_id.trim().is_empty() {
        "local"
    } else {
        resp.provider_id.trim()
    };
    let est_cost_micro = usage::estimate_cost_micro(&cfg.pricing, model, &usage);
    db.insert_llm_usage(&NewLlmUsage {
        bot_id: bot_id.to_string(),
        provider_id: provider_id.to_string(),
        model: model.to_string(),
        in_tokens: usage.prompt_tokens,
        out_tokens: usage.completion_tokens,
        cached_tokens: usage.cached_tokens,
        est_cost_micro,
        created_at: now,
    })?;
    Ok(())
}

/// 跑一轮（M3.5 抽出的公共实现）：`run_wake` 与节点 `turn.prompt` 共用。
///
/// 事件（`events`）按 item 生命周期追加：user →（assistant/tool 多轮）→ 最终 assistant；
/// 终端 `turn.terminal` 由调用方（`turn::execute_turn`）追加。
pub fn run_turn(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    opts: &TurnOpts<'_>,
    events: &mut EventLog,
    now: i64,
) -> V2Result<WakeOutcome> {
    check_cancel(opts.cancel)?;
    let wake_text = opts.prompt;
    let wake_id = opts.turn_id;
    let legacy_outbox = opts.legacy_outbox;
    // 首轮 fallback 标题：取 prompt 前 titleMaxChars 字符；为空用 bot 名 + " 会话"。
    let title = context::fallback_title(bot, wake_text, cfg.context.title_max_chars);
    let session_id = match opts.session_id.filter(|s| !s.trim().is_empty()) {
        Some(sid) => {
            db.ensure_session(&bot.bot_id, sid, &title, now)?;
            sid.to_string()
        }
        None => match db.latest_session(&bot.bot_id)? {
            Some(s) => {
                // 调度器可能已先建了空标题会话；这里只在标题为空时补上 fallback 标题。
                db.set_session_title_if_empty(&s, &title)?;
                s
            }
            None => db.create_session_with_title(&bot.bot_id, &title, now)?,
        },
    };
    db.touch_session(&session_id, now)?;

    fn next_item(item_seq: &mut usize) -> (String, usize) {
        *item_seq += 1;
        let idx = *item_seq - 1;
        (format!("item-{}", item_seq), idx)
    }

    let mut item_seq = 0usize;
    // user item：started → 写消息 → completed。
    let (user_item_id, user_index) = next_item(&mut item_seq);
    events.emit(
        KIND_SNAPSHOT,
        EVENT_ITEM_STARTED,
        json!({"itemId": user_item_id, "index": user_index, "itemKind": "user"}),
    );
    db.insert_message(
        &session_id,
        "user",
        wake_text,
        None,
        None,
        Some(wake_id),
        now,
    )?;
    events.emit(
        KIND_SNAPSHOT,
        EVENT_ITEM_COMPLETED,
        json!({
            "itemId": user_item_id,
            "index": user_index,
            "itemKind": "user",
            "message": {"role": "user", "content": wake_text},
        }),
    );

    // system 提示（R8：分层记忆注入按本轮 prompt 关键词）+ 历史窗口（显式 context → 字符预算；缺省 → M1 historyLimit）。
    let (system, history) =
        context::build_context_with_prompt(db, cfg, bot, &session_id, now, wake_text)?;
    let mut messages = Vec::with_capacity(history.len() + 1);
    messages.push(ChatMessage::text("system", &system));
    messages.extend(history);

    let model = if bot.model.trim().is_empty() {
        cfg.llm.model.clone()
    } else {
        bot.model.clone()
    };
    let tools = tools::tool_specs(&cfg.tools);
    // R29：`rounds` = 实际 LLM 请求轮次（每次 chat/completions 调用 +1，直接回复=1）；
    // `tool_rounds` 只用于 toolRounds 上限判断（一次工具轮含一次带 tools 的请求 + 下一条最终请求）。
    let mut rounds = 0usize;
    let mut tool_rounds = 0usize;
    let mut tool_calls_total = 0usize;

    fn emit_assistant(events: &mut EventLog, item_seq: &mut usize, content: &str) {
        let (item_id, index) = next_item(item_seq);
        events.emit(
            KIND_SNAPSHOT,
            EVENT_ITEM_STARTED,
            json!({"itemId": item_id, "index": index, "itemKind": "assistant"}),
        );
        if !content.is_empty() {
            events.emit(
                KIND_DELTA,
                EVENT_ITEM_DELTA,
                json!({
                    "itemId": item_id,
                    "index": index,
                    "itemKind": "assistant",
                    "delta": content,
                }),
            );
        }
        events.emit(
            KIND_SNAPSHOT,
            EVENT_ITEM_COMPLETED,
            json!({
                "itemId": item_id,
                "index": index,
                "itemKind": "assistant",
                "message": {"role": "assistant", "content": content},
            }),
        );
    }

    let final_id = loop {
        check_cancel(opts.cancel)?;
        let req = ChatRequest {
            model: model.clone(),
            messages: messages.clone(),
            tools: tools.clone(),
        };
        let resp = call_llm(db, cfg, opts.node_token, &model, &req)?;
        rounds += 1;
        record_llm_usage(db, cfg, &bot.bot_id, &model, &resp, now)?;
        check_cancel(opts.cancel)?;
        if resp.tool_calls.is_empty() {
            let content = if resp.content.trim().is_empty() {
                "（本轮模型没有返回文本）".to_string()
            } else {
                resp.content
            };
            emit_assistant(events, &mut item_seq, &content);
            break finish_turn(
                db,
                &bot.bot_id,
                &session_id,
                wake_id,
                content,
                now,
                legacy_outbox,
            )?;
        }

        if tool_rounds >= cfg.tool_rounds {
            // 超轮次：带工具再要一次最终文本（tools 为空，促使其直接回复）。
            let req = ChatRequest {
                model: model.clone(),
                messages,
                tools: Vec::new(),
            };
            let resp = call_llm(db, cfg, opts.node_token, &model, &req)?;
            rounds += 1;
            record_llm_usage(db, cfg, &bot.bot_id, &model, &resp, now)?;
            let content = if resp.content.trim().is_empty() {
                "（工具轮次用尽，模型没有给出最终文本）".to_string()
            } else {
                resp.content
            };
            emit_assistant(events, &mut item_seq, &content);
            break finish_turn(
                db,
                &bot.bot_id,
                &session_id,
                wake_id,
                content,
                now,
                legacy_outbox,
            )?;
        }

        tool_rounds += 1;
        tool_calls_total += resp.tool_calls.len();
        let calls_json = tool_calls_json(&resp.tool_calls);
        emit_assistant(events, &mut item_seq, &resp.content);
        db.insert_message(
            &session_id,
            "assistant",
            &resp.content,
            Some(&calls_json.to_string()),
            None,
            Some(wake_id),
            now,
        )?;
        let assistant = ChatMessage {
            role: "assistant".into(),
            content: resp.content.clone(),
            tool_calls: Some(calls_json.clone()),
            tool_call_id: None,
        };
        messages.push(assistant);
        for call in &resp.tool_calls {
            check_cancel(opts.cancel)?;
            let (tool_item_id, tool_index) = next_item(&mut item_seq);
            events.emit(
                KIND_SNAPSHOT,
                EVENT_ITEM_STARTED,
                json!({
                    "itemId": tool_item_id,
                    "index": tool_index,
                    "itemKind": "tool_use",
                    "toolName": call.name,
                    "callId": call.id,
                }),
            );
            // R8：记忆工具（memory_add/memory_forget）的写入确认：
            // - allow：直接放行；deny：不暴露且伪造调用被 run_tool 拒绝；
            // - ask：走 node/permission.rs 的 PermissionGate::authorize_ask（复用浏览器确认流程），
            //   未获批/无确认通道/超时/拒绝 → 不落库。
            let is_memory = tools::is_memory_tool(&call.name);
            let mut memory_approved = cfg.tools.memory.write == tools::MemoryWritePolicy::Allow;
            let denied: Option<String> = if is_memory {
                #[cfg(feature = "v2-node")]
                {
                    if cfg.tools.memory.write == tools::MemoryWritePolicy::Ask {
                        match opts.permission_gate {
                            Some(gate) => {
                                check_cancel(opts.cancel)?;
                                match gate.authorize_ask(
                                    &call.name,
                                    &call.arguments,
                                    opts.turn_id,
                                    &bot.bot_id,
                                    &session_id,
                                    opts.cancel,
                                ) {
                                    super::node::permission::PermissionVerdict::Allow => {
                                        memory_approved = true;
                                        None
                                    }
                                    super::node::permission::PermissionVerdict::Deny(reason) => {
                                        check_cancel(opts.cancel)?;
                                        Some(reason)
                                    }
                                }
                            }
                            // 无确认通道（离线唤醒/仅 v2-bot）：保持未获批，由 run_memory_tool 拒绝。
                            None => None,
                        }
                    } else {
                        None
                    }
                }
                #[cfg(not(feature = "v2-node"))]
                {
                    None
                }
            } else {
                #[cfg(feature = "v2-node")]
                {
                    match opts.permission_gate {
                        Some(gate) => {
                            check_cancel(opts.cancel)?;
                            match gate.authorize(
                                &call.name,
                                &call.arguments,
                                opts.turn_id,
                                &bot.bot_id,
                                &session_id,
                                opts.cancel,
                            ) {
                                super::node::permission::PermissionVerdict::Allow => None,
                                super::node::permission::PermissionVerdict::Deny(reason) => {
                                    // 等待期间被取消：不执行工具，直接走取消终态。
                                    check_cancel(opts.cancel)?;
                                    Some(reason)
                                }
                            }
                        }
                        None => None,
                    }
                }
                #[cfg(not(feature = "v2-node"))]
                {
                    None
                }
            };
            let (result, ok) = if let Some(reason) = denied {
                (format!("ERROR: {reason}"), false)
            } else {
                let memory_env = if is_memory {
                    Some(tools::MemoryToolEnv {
                        db,
                        bot_id: &bot.bot_id,
                        now,
                        approved: memory_approved,
                    })
                } else {
                    None
                };
                match tools::run_tool_with_memory(
                    &cfg.tools,
                    &call.name,
                    &call.arguments,
                    memory_env,
                ) {
                    Ok(s) => (truncate_chars(&s, cfg.context.tool_result_chars), true),
                    Err(e) => (format!("ERROR: {e}"), false),
                }
            };
            db.insert_message(
                &session_id,
                "tool",
                &result,
                None,
                Some(&call.id),
                Some(wake_id),
                now,
            )?;
            events.emit(
                KIND_SNAPSHOT,
                EVENT_ITEM_COMPLETED,
                json!({
                    "itemId": tool_item_id,
                    "index": tool_index,
                    "itemKind": "tool_result",
                    "toolName": call.name,
                    "callId": call.id,
                    "ok": ok,
                    "message": {
                        "role": "tool",
                        "content": truncate_chars(&result, EVENT_TOOL_PREVIEW_CHARS),
                    },
                }),
            );
            messages.push(ChatMessage {
                role: "tool".into(),
                content: result,
                tool_calls: None,
                tool_call_id: Some(call.id.clone()),
            });
        }
    };

    if legacy_outbox {
        let payload = json!({
            "status": "ok",
            "sessionId": session_id,
            "wakeId": wake_id,
            "rounds": rounds,
            "toolCalls": tool_calls_total,
            "model": model,
        });
        db.insert_outbox(
            &format!("{wake_id}:terminal"),
            "turn.terminal",
            &bot.bot_id,
            &session_id,
            &payload,
            now,
        )?;
    }

    Ok(WakeOutcome {
        session_id,
        assistant_message_id: final_id,
        rounds,
        tool_calls: tool_calls_total,
        model,
    })
}

/// 落盘最终 assistant 文本消息，并按需写 `turn.message` outbox；返回消息行 id。
fn finish_turn(
    db: &Db,
    bot_id: &str,
    session_id: &str,
    wake_id: &str,
    content: String,
    now: i64,
    legacy_outbox: bool,
) -> V2Result<i64> {
    let message_id = db.insert_message(
        session_id,
        "assistant",
        &content,
        None,
        None,
        Some(wake_id),
        now,
    )?;
    db.touch_session(session_id, now)?;
    if legacy_outbox {
        let payload = json!({
            "messageId": message_id,
            "sessionId": session_id,
            "wakeId": wake_id,
            "role": "assistant",
            "text": content,
        });
        db.insert_outbox(
            &format!("{wake_id}:message:{message_id}"),
            "turn.message",
            bot_id,
            session_id,
            &payload,
            now,
        )?;
    }
    Ok(message_id)
}

fn tool_calls_json(calls: &[ToolCall]) -> Value {
    Value::Array(
        calls
            .iter()
            .map(|c| {
                json!({
                    "id": c.id,
                    "type": "function",
                    "function": {
                        "name": c.name,
                        "arguments": serde_json::to_string(&c.arguments).unwrap_or_else(|_| "{}".into()),
                    }
                })
            })
            .collect(),
    )
}

pub fn truncate_chars(s: &str, max: usize) -> String {
    if s.chars().count() <= max {
        s.to_string()
    } else {
        s.chars().take(max).collect::<String>() + "…"
    }
}

/// 让 `V2Error` 在 agent 侧也有一次显式引用，便于调用方统一处理。
pub fn wake_failure_payload(bot: &BotRow, session_id: &str, wake_id: &str, err: &V2Error) -> Value {
    json!({
        "status": "failed",
        "sessionId": session_id,
        "wakeId": wake_id,
        "botId": bot.bot_id,
        "reason": err.to_string(),
    })
}

#[cfg(test)]
mod tests {
    use super::super::db::MessageRow;
    use super::*;

    fn bot() -> BotRow {
        BotRow {
            bot_id: "bot-1".into(),
            name: "小助手".into(),
            enabled: true,
            wake_text: "wake".into(),
            wake_cron: String::new(),
            next_wake_at: None,
            model: String::new(),
            config_version: 0,
            updated_at: 0,
            source: "local".into(),
            sleep_until: None,
            sleep_text: String::new(),
            next_retry_at: None,
            retry_count: 0,
            last_wake_at: None,
            owner_node_id: String::new(),
            lease_expires_at: None,
            lease_sec: 0,
        }
    }

    #[test]
    fn system_prompt_has_bot_name_workspace_and_time() {
        let cfg = V2BotConfig {
            enabled: true,
            db_path: ":memory:".into(),
            db_path_explicit: false,
            workspace_root: "/tmp/ws".into(),
            tz_offset_minutes: 480,
            history_limit: 40,
            tool_rounds: 2,
            daemon: super::super::config::DaemonConfig::default(),
            outbox: super::super::outbox::OutboxConfig::default(),
            budget: super::super::config::BudgetPolicy::default(),
            pricing: super::super::config::PricingConfig::default(),
            tools: super::super::tools::ToolPolicy::new("/tmp/ws"),
            context: context::ContextPolicy::default(),
            memory_file: "MEMORY.md".into(),
            log_json: false,
            key_rotation_grace_sec: 3600,
            node: super::super::config::NodeConfig::default(),
            bots: Vec::new(),
            llm: super::super::config::LlmConfig {
                base_url: "https://a".into(),
                api_key: "k".into(),
                model: "m".into(),
                timeout_sec: 60,
                provider_order: Vec::new(),
            },
        };
        let prompt = context::build_system_prompt(&bot(), &cfg, 1_797_814_800);
        assert!(prompt.contains("小助手"));
        assert!(prompt.contains("bot-1"));
        assert!(prompt.contains("/tmp/ws"));
        assert!(prompt.contains("2026-12-21"));
    }

    #[test]
    fn history_maps_roles_and_tool_fields() {
        let history = vec![
            MessageRow {
                id: 1,
                role: "user".into(),
                content: "hi".into(),
                tool_calls: None,
                tool_call_id: None,
                char_count: 2,
            },
            MessageRow {
                id: 2,
                role: "tool".into(),
                content: "file".into(),
                tool_calls: None,
                tool_call_id: Some("call_1".into()),
                char_count: 4,
            },
        ];
        let msgs = context::messages_from_history(&history);
        assert_eq!(msgs[0].role, "user");
        assert_eq!(msgs[1].tool_call_id.as_deref(), Some("call_1"));
    }

    #[test]
    fn truncate_keeps_utf8_chars() {
        assert_eq!(truncate_chars("中文abc", 3), "中文a…");
        assert_eq!(truncate_chars("abc", 3), "abc");
    }
}
