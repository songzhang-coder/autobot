//! 最小 agentloop：唤醒 → 本地历史 + system → chat/completions →（最多 N 轮工具）→ 写回本地库。

use serde_json::{json, Value};

use super::config::V2BotConfig;
use super::db::{BotRow, Db, MessageRow};
use super::llm::{self, ChatMessage, ChatRequest, ToolCall};
use super::tools;
use super::{format_ts, V2Error, V2Result};

pub const TOOL_RESULT_MAX_CHARS: usize = 4_000;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WakeOutcome {
    pub session_id: String,
    pub assistant_message_id: i64,
    pub rounds: usize,
    pub tool_calls: usize,
    pub model: String,
}

pub fn build_system_prompt(bot: &BotRow, cfg: &V2BotConfig, now: i64) -> String {
    format!(
        "你是常驻 autobot（bot「{}」），不是一次性助手。\n当前是定时唤醒（{}）。\n工作区：{}\n\
         需要查看文件时调用 read_file；没有可做的事就简短说明本轮做了什么，不要编造。",
        if bot.name.is_empty() {
            &bot.bot_id
        } else {
            &bot.name
        },
        format_ts(now),
        cfg.workspace_root
    )
}

pub fn messages_from_history(history: &[MessageRow]) -> Vec<ChatMessage> {
    let mut out = Vec::with_capacity(history.len());
    for m in history {
        let calls = m
            .tool_calls
            .as_deref()
            .and_then(|raw| serde_json::from_str::<Value>(raw).ok());
        out.push(ChatMessage {
            role: m.role.clone(),
            content: m.content.clone(),
            tool_calls: calls,
            tool_call_id: m.tool_call_id.clone(),
        });
    }
    out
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
    let session_id = match db.latest_session(&bot.bot_id)? {
        Some(s) => s,
        None => db.create_session(&bot.bot_id, now)?,
    };
    db.touch_session(&session_id, now)?;
    db.insert_message(
        &session_id,
        "user",
        wake_text,
        None,
        None,
        Some(wake_id),
        now,
    )?;

    let history = db.messages_tail(&session_id, cfg.history_limit)?;
    let mut messages = Vec::with_capacity(history.len() + 1);
    messages.push(ChatMessage::text(
        "system",
        &build_system_prompt(bot, cfg, now),
    ));
    messages.extend(messages_from_history(&history));

    let model = if bot.model.trim().is_empty() {
        cfg.llm.model.clone()
    } else {
        bot.model.clone()
    };
    let tools = tools::tool_specs(&cfg.tools);
    let mut rounds = 0usize;
    let mut tool_calls_total = 0usize;

    let final_id = loop {
        let req = ChatRequest {
            model: model.clone(),
            messages: messages.clone(),
            tools: tools.clone(),
        };
        let resp = llm::call(&cfg.llm, &req)?;
        if resp.tool_calls.is_empty() {
            let content = if resp.content.trim().is_empty() {
                "（本轮模型没有返回文本）".to_string()
            } else {
                resp.content
            };
            break finish_turn(db, &bot.bot_id, &session_id, wake_id, content, now)?;
        }

        if rounds >= cfg.tool_rounds {
            // 超轮次：带工具再要一次最终文本（tools 为空，促使其直接回复）。
            let req = ChatRequest {
                model: model.clone(),
                messages,
                tools: Vec::new(),
            };
            let resp = llm::call(&cfg.llm, &req)?;
            let content = if resp.content.trim().is_empty() {
                "（工具轮次用尽，模型没有给出最终文本）".to_string()
            } else {
                resp.content
            };
            break finish_turn(db, &bot.bot_id, &session_id, wake_id, content, now)?;
        }

        rounds += 1;
        tool_calls_total += resp.tool_calls.len();
        let calls_json = tool_calls_json(&resp.tool_calls);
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
            let result = tools::run_tool(&cfg.tools, &call.name, &call.arguments)
                .map(|s| truncate_chars(&s, TOOL_RESULT_MAX_CHARS))
                .unwrap_or_else(|e| format!("ERROR: {e}"));
            db.insert_message(
                &session_id,
                "tool",
                &result,
                None,
                Some(&call.id),
                Some(wake_id),
                now,
            )?;
            messages.push(ChatMessage {
                role: "tool".into(),
                content: result,
                tool_calls: None,
                tool_call_id: Some(call.id.clone()),
            });
        }
    };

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

    Ok(WakeOutcome {
        session_id,
        assistant_message_id: final_id,
        rounds,
        tool_calls: tool_calls_total,
        model,
    })
}

/// 落盘最终 assistant 文本消息，并写 `turn.message` outbox；返回消息行 id。
fn finish_turn(
    db: &Db,
    bot_id: &str,
    session_id: &str,
    wake_id: &str,
    content: String,
    now: i64,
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
            tools: super::super::tools::ToolPolicy::new("/tmp/ws"),
            bots: Vec::new(),
            llm: super::super::config::LlmConfig {
                base_url: "https://a".into(),
                api_key: "k".into(),
                model: "m".into(),
                timeout_sec: 60,
            },
        };
        let prompt = build_system_prompt(&bot(), &cfg, 1_797_814_800);
        assert!(prompt.contains("小助手"));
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
            },
            MessageRow {
                id: 2,
                role: "tool".into(),
                content: "file".into(),
                tool_calls: None,
                tool_call_id: Some("call_1".into()),
            },
        ];
        let msgs = messages_from_history(&history);
        assert_eq!(msgs[0].role, "user");
        assert_eq!(msgs[1].tool_call_id.as_deref(), Some("call_1"));
    }

    #[test]
    fn truncate_keeps_utf8_chars() {
        assert_eq!(truncate_chars("中文abc", 3), "中文a…");
        assert_eq!(truncate_chars("abc", 3), "abc");
    }
}
