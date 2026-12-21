//! M2.5 会话/上下文管理：system 提示（bot/时间/workspace/记忆）、字符预算历史窗口、
//! 首轮 fallback 标题与 token 粗估（仅展示）。
//!
//! 只做确定性字符窗口裁剪：不调用 LLM 摘要、不引入 tokenizer 依赖、不删除 DB 行。
//! 字符预算不是精确 token 预算（保守默认 24000 字符，约 6k–12k token）。

use super::config::V2BotConfig;
use super::db::{BotRow, Db, MessageRow};
use super::llm::ChatMessage;
use super::tools;
use super::{format_ts, V2Result};

pub const DEFAULT_MAX_CHARS: usize = 24_000;
pub const DEFAULT_TOOL_RESULT_CHARS: usize = 4_000;
pub const DEFAULT_MEMORY_MAX_CHARS: usize = 4_000;
pub const DEFAULT_TITLE_MAX_CHARS: usize = 24;
pub const DEFAULT_MEMORY_FILE: &str = "MEMORY.md";
pub const LIMIT_MAX_CHARS: usize = 1_000_000;
pub const LIMIT_TOOL_RESULT_CHARS: usize = 1_000_000;
pub const LIMIT_MEMORY_MAX_CHARS: usize = 1_000_000;
pub const LIMIT_TITLE_MAX_CHARS: usize = 200;

/// 上下文预算策略（`v2bot.context`）。字段均为**字符数**，不是 token。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ContextPolicy {
    /// 发给模型的历史消息总字符预算（不含 system）。
    pub max_chars: usize,
    /// 单个工具结果回灌上限（M1 的 4000 字符常量在此可配）。
    pub tool_result_chars: usize,
    /// `MEMORY.md` 注入 system 的上限。
    pub memory_max_chars: usize,
    /// 首轮 fallback 标题最大字符数。
    pub title_max_chars: usize,
    /// 配置里是否显式写了 `v2bot.context`；false 时回退 M1 `historyLimit` 按条数取历史。
    pub explicit: bool,
}

impl Default for ContextPolicy {
    fn default() -> Self {
        Self {
            max_chars: DEFAULT_MAX_CHARS,
            tool_result_chars: DEFAULT_TOOL_RESULT_CHARS,
            memory_max_chars: DEFAULT_MEMORY_MAX_CHARS,
            title_max_chars: DEFAULT_TITLE_MAX_CHARS,
            explicit: false,
        }
    }
}

/// 消息的计费字符数：优先用写入时的 `char_count`（content + tool_calls JSON），
/// 旧行 `char_count=0` 回退到 `content` 字符数。
pub fn effective_char_count(m: &MessageRow) -> usize {
    if m.char_count > 0 {
        m.char_count as usize
    } else {
        m.content.chars().count()
    }
}

/// 粗估 token（仅展示，不是 tokenizer）：约 4 字符 ≈ 1 token。
pub fn estimate_tokens(chars: usize) -> usize {
    chars.div_ceil(4)
}

/// 按字符预算从最新消息向前选历史窗口（输入/输出均为 oldest-first）。
///
/// - 总是至少保留最新一条（本轮 user 消息一定在窗口内）；
/// - 若窗口起点是 `tool` 消息，向前扩展其对应的 assistant `tool_calls`（可略微超出预算），
///   保证 OpenAI 协议 tool 对完整；更老消息不删除、只是不发送。
pub fn select_history(history: &[MessageRow], max_chars: usize) -> Vec<MessageRow> {
    if history.is_empty() {
        return Vec::new();
    }
    let mut picked: Vec<MessageRow> = Vec::new();
    let mut used = 0usize;
    // 因预算被拒绝的下一条（比窗口更老）下标；用于 tool 对回补。
    let mut rejected: Option<usize> = None;
    let mut idx = history.len();
    while idx > 0 {
        idx -= 1;
        let m = &history[idx];
        let cost = effective_char_count(m);
        if !picked.is_empty() && used + cost > max_chars {
            rejected = Some(idx);
            break;
        }
        used += cost;
        picked.push(m.clone());
    }
    if picked.last().map(|m| m.role == "tool").unwrap_or(false) {
        if let Some(mut cursor) = rejected {
            loop {
                let m = &history[cursor];
                if m.role == "tool" {
                    picked.push(m.clone());
                } else if m.role == "assistant" && m.tool_calls.is_some() {
                    picked.push(m.clone());
                    break;
                } else {
                    break;
                }
                if cursor == 0 {
                    break;
                }
                cursor -= 1;
            }
        }
    }
    picked.reverse();
    picked
}

/// 首轮 fallback 标题：取 `wake_text` 前 `title_max_chars` 字符；为空用 `bot 名 + " 会话"`。
/// 不调用模型，`title_source='fallback'`。
pub fn fallback_title(bot: &BotRow, wake_text: &str, max_chars: usize) -> String {
    let max = max_chars.max(1);
    let text = wake_text.trim();
    if !text.is_empty() {
        let title: String = text.chars().take(max).collect();
        let title = title.trim().to_string();
        if !title.is_empty() {
            return title;
        }
    }
    let name = if bot.name.trim().is_empty() {
        bot.bot_id.as_str()
    } else {
        bot.name.trim()
    };
    format!("{name} 会话")
}

/// 读取 workspace 内的记忆文件（默认 `MEMORY.md`，相对 workspaceRoot；只读）。
/// 返回 `(截断后内容, 是否截断)`；不存在/为空/越界/不可读/超限 0 字符时返回 `None`（不报错）。
pub fn read_memory_file(
    workspace_root: &str,
    memory_file: &str,
    max_chars: usize,
) -> Option<(String, bool)> {
    if max_chars == 0 {
        return None;
    }
    let path = tools::resolve_workspace_path(workspace_root, memory_file).ok()?;
    let raw = std::fs::read_to_string(path).ok()?;
    let text = raw.trim();
    if text.is_empty() {
        return None;
    }
    let total = text.chars().count();
    if total <= max_chars {
        Some((text.to_string(), false))
    } else {
        Some((text.chars().take(max_chars).collect(), true))
    }
}

/// system 提示：bot 名/ID、当前唤醒时间、workspaceRoot、已启用工具名、`MEMORY.md`（截断）。
/// 不包含模型密钥。
pub fn build_system_prompt(bot: &BotRow, cfg: &V2BotConfig, now: i64) -> String {
    let name = if bot.name.trim().is_empty() {
        bot.bot_id.as_str()
    } else {
        bot.name.trim()
    };
    let tool_names: Vec<String> = tools::tool_specs(&cfg.tools)
        .iter()
        .filter_map(|t| {
            t.get("function")
                .and_then(|f| f.get("name"))
                .and_then(|v| v.as_str())
                .map(str::to_string)
        })
        .collect();
    let tools_line = if tool_names.is_empty() {
        "（无）".to_string()
    } else {
        tool_names.join("、")
    };
    let mut prompt = format!(
        "你是常驻 autobot（bot「{}」，ID: {}），不是一次性助手。\n当前是定时唤醒（{}）。\n工作区：{}\n可用工具：{}（参数与说明见 tools 定义）。\n",
        name,
        bot.bot_id,
        format_ts(now),
        cfg.workspace_root,
        tools_line
    );
    if let Some((mem, truncated)) = read_memory_file(
        &cfg.workspace_root,
        &cfg.memory_file,
        cfg.context.memory_max_chars,
    ) {
        prompt.push_str(&format!("工作区记忆（{}）：\n{}\n", cfg.memory_file, mem));
        if truncated {
            prompt.push_str(&format!(
                "（记忆已截断到 memoryMaxChars={} 字符）\n",
                cfg.context.memory_max_chars
            ));
        }
    }
    prompt.push_str("没有可做的事就简短说明本轮做了什么，不要编造。");
    prompt
}

/// `MessageRow` → `ChatMessage`（解析 `tool_calls` JSON）。
pub fn messages_from_history(history: &[MessageRow]) -> Vec<ChatMessage> {
    let mut out = Vec::with_capacity(history.len());
    for m in history {
        let calls = m
            .tool_calls
            .as_deref()
            .and_then(|raw| serde_json::from_str::<serde_json::Value>(raw).ok());
        out.push(ChatMessage {
            role: m.role.clone(),
            content: m.content.clone(),
            tool_calls: calls,
            tool_call_id: m.tool_call_id.clone(),
        });
    }
    out
}

/// 组装一轮唤醒的 system 提示与历史消息（不含 system）：
/// - 显式配置了 `context` → `messages_window` 按字符预算裁剪；
/// - 缺 `context` → 回退 M1 `historyLimit` 按条数取历史（保持旧行为）。
pub fn build_context(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    session_id: &str,
    now: i64,
) -> V2Result<(String, Vec<ChatMessage>)> {
    let system = build_system_prompt(bot, cfg, now);
    let history = if cfg.context.explicit {
        db.messages_window(session_id, cfg.context.max_chars)?
    } else {
        db.messages_tail(session_id, cfg.history_limit)?
    };
    Ok((system, messages_from_history(&history)))
}
