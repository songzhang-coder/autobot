//! M2.5 会话/上下文管理：system 提示（bot/时间/workspace/记忆）、字符预算历史窗口、
//! 首轮 fallback 标题与 token 粗估（仅展示）。
//!
//! 只做确定性字符窗口裁剪：不调用 LLM 摘要、不引入 tokenizer 依赖、不删除 DB 行。
//! 字符预算不是精确 token 预算（保守默认 24000 字符，约 6k–12k token）。

use super::config::V2BotConfig;
use super::db::{BotRow, Db, MessageRow};
use super::llm::ChatMessage;
use super::memory::{self, MemoryFilter, MemoryRow};
use super::tools;
use super::{format_ts, V2Error, V2Result};
use std::time::{SystemTime, UNIX_EPOCH};

pub const DEFAULT_MAX_CHARS: usize = 24_000;
pub const DEFAULT_TOOL_RESULT_CHARS: usize = 4_000;
pub const DEFAULT_MEMORY_MAX_CHARS: usize = 4_000;
/// R8 / O3b：分层记忆注入的默认预算（profile 常驻 / projects 按需 / episodic top-k）。
pub const DEFAULT_MEMORY_PROFILE_MAX_CHARS: usize = 1_600;
pub const DEFAULT_MEMORY_PROJECTS_MAX_CHARS: usize = 1_200;
pub const DEFAULT_MEMORY_EPISODIC_MAX_CHARS: usize = 1_200;
pub const DEFAULT_MEMORY_PROJECTS_TOP_K: usize = 3;
pub const DEFAULT_MEMORY_EPISODIC_TOP_K: usize = 3;
/// 分层 top-k 上限（clamp）。
pub const LIMIT_MEMORY_TOP_K: usize = 20;
/// 从唤醒文本/工作区名提取的关键词上限。
pub const MEMORY_KEYWORDS_MAX: usize = 8;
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
    /// 记忆总注入上限（分层记忆 + 遗留 `MEMORY.md` 合计，字符）。
    pub memory_max_chars: usize,
    /// R8：profile 层注入上限（字符）。
    pub memory_profile_max_chars: usize,
    /// R8：projects 层注入上限（字符）。
    pub memory_projects_max_chars: usize,
    /// R8：episodic 层注入上限（字符）。
    pub memory_episodic_max_chars: usize,
    /// R8：projects 层按关键词命中的 top-k。
    pub memory_projects_top_k: usize,
    /// R8：episodic 层按检索命中的 top-k。
    pub memory_episodic_top_k: usize,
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
            memory_profile_max_chars: DEFAULT_MEMORY_PROFILE_MAX_CHARS,
            memory_projects_max_chars: DEFAULT_MEMORY_PROJECTS_MAX_CHARS,
            memory_episodic_max_chars: DEFAULT_MEMORY_EPISODIC_MAX_CHARS,
            memory_projects_top_k: DEFAULT_MEMORY_PROJECTS_TOP_K,
            memory_episodic_top_k: DEFAULT_MEMORY_EPISODIC_TOP_K,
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

/// R32：工作区记忆文件（`MEMORY.md`）只读状态（供 `--v2-memory file` / `--v2-check-config`）。
/// 字段：配置的 memoryFile、解析后的绝对路径、是否存在、字节数、行数、字符数、注入预算与是否截断。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct MemoryFileStatus {
    pub memory_file: String,
    pub path: String,
    pub exists: bool,
    pub bytes: u64,
    pub lines: usize,
    pub chars: usize,
    pub budget_chars: usize,
    pub truncated: bool,
}

impl MemoryFileStatus {
    pub fn to_value(&self) -> serde_json::Value {
        serde_json::json!({
            "memoryFile": self.memory_file,
            "path": self.path,
            "exists": self.exists,
            "bytes": self.bytes,
            "lines": self.lines,
            "chars": self.chars,
            "budgetChars": self.budget_chars,
            "truncated": self.truncated,
        })
    }

    pub fn to_text(&self) -> String {
        format!(
            "memoryFile={} path={} exists={} bytes={} lines={} chars={} budgetChars={} truncated={}",
            self.memory_file,
            self.path,
            self.exists,
            self.bytes,
            self.lines,
            self.chars,
            self.budget_chars,
            self.truncated,
        )
    }
}

/// R32：解析 `memoryFile`（相对 `workspaceRoot`）到绝对路径；拒绝绝对路径、`..`、
/// 父链 symlink 逃逸与工作区外路径。父目录可不存在（由调用方按读/写分别处理）。
fn memory_file_path(
    workspace_root: &str,
    memory_file: &str,
) -> V2Result<(std::path::PathBuf, std::path::PathBuf)> {
    let raw = memory_file.trim();
    let rel = tools::validate_relative(raw)
        .map_err(|e| V2Error::Config(format!("记忆文件路径非法（{raw}）: {e}")))?;
    let root = std::path::Path::new(workspace_root)
        .canonicalize()
        .map_err(|e| V2Error::Config(format!("记忆文件：workspaceRoot {workspace_root}: {e}")))?;
    let target = root.join(&rel);
    if let Some(parent) = target.parent() {
        if parent.exists() {
            let canon = parent
                .canonicalize()
                .map_err(|e| V2Error::Config(format!("记忆文件父目录非法（{raw}）: {e}")))?;
            if !canon.starts_with(&root) {
                return Err(V2Error::Config(format!("记忆文件路径越界: {raw}")));
            }
            if let Some(name) = target.file_name() {
                return Ok((root, canon.join(name)));
            }
        }
    }
    if !target.starts_with(&root) {
        return Err(V2Error::Config(format!("记忆文件路径越界: {raw}")));
    }
    Ok((root, target))
}

/// R32：只读统计工作区记忆文件（不创建文件/目录）。symlink 目标、目录与越界路径返回中文错误；
/// 文件不存在返回 `exists=false`（不报错）。
pub fn memory_file_status_in(
    workspace_root: &str,
    memory_file: &str,
    budget_chars: usize,
) -> V2Result<MemoryFileStatus> {
    let (_root, target) = memory_file_path(workspace_root, memory_file)?;
    let mut status = MemoryFileStatus {
        memory_file: memory_file.trim().to_string(),
        path: target.to_string_lossy().to_string(),
        exists: false,
        bytes: 0,
        lines: 0,
        chars: 0,
        budget_chars,
        truncated: false,
    };
    let meta = match std::fs::symlink_metadata(&target) {
        Ok(m) => m,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(status),
        Err(e) => {
            return Err(V2Error::Config(format!(
                "记忆文件元信息读取失败（{memory_file}）: {e}"
            )))
        }
    };
    if meta.file_type().is_symlink() {
        return Err(V2Error::Config(format!(
            "记忆文件不能是符号链接: {}",
            memory_file.trim()
        )));
    }
    if meta.is_dir() {
        return Err(V2Error::Config(format!(
            "记忆文件路径是目录: {}",
            memory_file.trim()
        )));
    }
    let bytes = std::fs::read(&target)
        .map_err(|e| V2Error::Config(format!("记忆文件读取失败（{memory_file}）: {e}")))?;
    let text = String::from_utf8_lossy(&bytes);
    status.exists = true;
    status.bytes = bytes.len() as u64;
    status.lines = if text.is_empty() {
        0
    } else {
        text.lines().count()
    };
    status.chars = text.chars().count();
    status.truncated = status.chars > budget_chars;
    Ok(status)
}

/// R32：受控追加写入工作区记忆文件（`memory_append` 工具实现）。
/// - 只接受配置的 `memoryFile`（无 path 参数），同样做路径校验与 symlink/目录拒绝；
/// - 保留已有内容，必要时自动补换行，末尾追加 `content.trim_end()` + `\n`；
/// - 单次 content 与写入后总字节均不超过 `max_bytes`；同目录临时文件 + rename 原子落盘。
/// 返回 `(目标绝对路径, 写入后总字节数)`。
pub fn append_memory_file(
    workspace_root: &str,
    memory_file: &str,
    content: &str,
    max_bytes: usize,
) -> V2Result<(String, usize)> {
    let body = content.trim_end();
    if body.is_empty() {
        return Err(V2Error::Tool(
            "memory_append requires non-empty content".into(),
        ));
    }
    if body.len() > max_bytes {
        return Err(V2Error::Tool(format!(
            "memory_append content is larger than maxWriteBytes {max_bytes} ({} bytes)",
            body.len()
        )));
    }
    let (_root, target) = memory_file_path(workspace_root, memory_file)?;
    let parent = target
        .parent()
        .ok_or_else(|| V2Error::Tool(format!("记忆文件路径非法: {}", memory_file.trim())))?;
    if !parent.is_dir() {
        return Err(V2Error::Tool(format!(
            "记忆文件父目录不存在: {}",
            memory_file.trim()
        )));
    }
    let mut out: Vec<u8> = Vec::new();
    if let Ok(meta) = std::fs::symlink_metadata(&target) {
        if meta.file_type().is_symlink() {
            return Err(V2Error::Tool(format!(
                "记忆文件不能是符号链接: {}",
                memory_file.trim()
            )));
        }
        if meta.is_dir() {
            return Err(V2Error::Tool(format!(
                "记忆文件路径是目录: {}",
                memory_file.trim()
            )));
        }
        out =
            std::fs::read(&target).map_err(|e| V2Error::Tool(format!("记忆文件读取失败: {e}")))?;
    }
    if !out.is_empty() && !out.ends_with(b"\n") {
        out.push(b'\n');
    }
    out.extend_from_slice(body.as_bytes());
    out.push(b'\n');
    if out.len() > max_bytes {
        return Err(V2Error::Tool(format!(
            "memory file would exceed maxWriteBytes {max_bytes} (new {} bytes)",
            out.len()
        )));
    }
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let tmp = parent.join(format!(
        ".autobot-memory-{}-{nanos}.tmp",
        std::process::id()
    ));
    if let Err(e) = std::fs::write(&tmp, &out) {
        let _ = std::fs::remove_file(&tmp);
        return Err(V2Error::Tool(format!("记忆文件写入失败: {e}")));
    }
    if let Err(e) = std::fs::rename(&tmp, &target) {
        let _ = std::fs::remove_file(&tmp);
        return Err(V2Error::Tool(format!("记忆文件重命名失败: {e}")));
    }
    Ok((target.to_string_lossy().to_string(), out.len()))
}

/// R8：分层记忆注入统计（供测试/`--v2-status` 摘要；不含记忆正文）。
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct MemoryInjectionSummary {
    pub budget_chars: usize,
    /// 分层 DB 记忆注入字符数（含小节标题/标注）。
    pub db_chars: usize,
    /// 遗留 `MEMORY.md` 注入字符数。
    pub legacy_file_chars: usize,
    /// `db_chars + legacy_file_chars`，恒 ≤ `budget_chars`。
    pub total_chars: usize,
    pub profile_count: usize,
    pub projects_count: usize,
    pub episodic_count: usize,
    pub truncated: bool,
    pub keywords: Vec<String>,
}

/// 把文本拆成小写关键词（非字母数字/下划线视为分隔符；中文按连续字符块）。
/// 过滤 1 字符词与常见英文停用词，去重保序。
pub fn extract_keywords(text: &str) -> Vec<String> {
    const STOP: [&str; 22] = [
        "the", "and", "for", "with", "this", "that", "from", "please", "you", "your", "to", "of",
        "in", "on", "is", "are", "it", "an", "a", "be", "or", "by",
    ];
    let mut out: Vec<String> = Vec::new();
    for token in text.split(|c: char| !(c.is_alphanumeric() || c == '_')) {
        let t: String = token.chars().take(64).collect();
        let t = t.trim().trim_matches('_');
        if t.chars().count() < 2 {
            continue;
        }
        let lower = t.to_lowercase();
        if STOP.contains(&lower.as_str()) {
            continue;
        }
        if !out.iter().any(|k| k == &lower) {
            out.push(lower);
        }
        if out.len() >= MEMORY_KEYWORDS_MAX {
            break;
        }
    }
    out
}

fn keywords_for_prompt(prompt_hint: &str, workspace_root: &str) -> Vec<String> {
    let mut keywords = extract_keywords(prompt_hint);
    // 当前 workspace 目录名也作为 projects 层的按需关键词（如 zebra-flow → zebra/flow）。
    let ws_name = std::path::Path::new(workspace_root)
        .file_name()
        .map(|s| s.to_string_lossy().to_string())
        .unwrap_or_default();
    for kw in extract_keywords(&ws_name) {
        if !keywords.iter().any(|k| k == &kw) {
            keywords.push(kw);
        }
        if keywords.len() >= MEMORY_KEYWORDS_MAX {
            break;
        }
    }
    keywords
}

fn one_line(text: &str) -> String {
    text.split_whitespace().collect::<Vec<_>>().join(" ")
}

/// 单条记忆注入行：带 `id`/层/`source`/更新时间标注（正文压成单行）。
fn memory_line(row: &MemoryRow, content: &str) -> String {
    let key = if row.key.is_empty() {
        "-"
    } else {
        row.key.as_str()
    };
    let prov = if row.provenance.trim().is_empty() {
        String::new()
    } else {
        format!(" provenance={}", one_line(&row.provenance))
    };
    format!(
        "- id={} layer={} key={} source={}{} updatedAt={}: {}",
        row.id,
        row.layer,
        key,
        row.source,
        prov,
        format_ts(row.updated_at),
        content
    )
}

/// 在剩余预算内放一行；必要时截断正文并加 `…`。返回 `(行文本, 是否截断)`。
fn fit_memory_line(row: &MemoryRow, remaining: usize) -> Option<(String, bool)> {
    if remaining < 24 {
        return None;
    }
    let raw = one_line(&row.content);
    let full = memory_line(row, &raw);
    if full.chars().count() <= remaining {
        return Some((full, false));
    }
    // 先估算不含正文的前缀长度：构造带占位空正文的行再减 2（": " 与 … 的余量）。
    let prefix_len = memory_line(row, "").chars().count();
    let room = remaining.saturating_sub(prefix_len + 1);
    if room < 4 {
        return None;
    }
    let cut: String = raw.chars().take(room).collect();
    let line = memory_line(row, &format!("{cut}…"));
    if line.chars().count() <= remaining {
        Some((line, true))
    } else {
        None
    }
}

fn render_memory_section(
    title: &str,
    rows: &[MemoryRow],
    cap: usize,
    remaining: &mut usize,
    count: &mut usize,
    truncated: &mut bool,
) -> String {
    if rows.is_empty() || *remaining == 0 || cap == 0 {
        return String::new();
    }
    let avail = cap.min(*remaining);
    let header = format!("{title}\n");
    let header_len = header.chars().count();
    if avail <= header_len + 24 {
        return String::new();
    }
    let mut lines: Vec<String> = Vec::new();
    let mut used = header_len;
    for row in rows {
        let Some((line, cut)) = fit_memory_line(row, avail - used) else {
            *truncated = true;
            break;
        };
        let line_len = line.chars().count();
        used += line_len + 1; // 含换行
        lines.push(line);
        *count += 1;
        if cut {
            *truncated = true;
            break;
        }
    }
    if lines.is_empty() {
        return String::new();
    }
    let mut out = header;
    for line in &lines {
        out.push_str(line);
        out.push('\n');
    }
    // 重新按实际字符数结算剩余预算（行间换行也计入）。
    let consumed = out.chars().count();
    if consumed > *remaining {
        return String::new();
    }
    *remaining -= consumed;
    out
}

/// R8：三层记忆按预算注入。
///
/// 顺序：profile（常驻，最新在前）→ projects（关键词命中 top-k，按需）→ episodic（检索合并去重 top-k）。
/// 仅返回 DB 分层块；遗留 `MEMORY.md` 由 [`build_system_prompt_with_memory_and_summary`] 用剩余预算注入。
/// 注入总量（DB 块）恒 ≤ `cfg.context.memory_max_chars`；无命中时返回空串（不输出空标题）。
pub fn build_memory_injection(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    prompt_hint: &str,
) -> (String, MemoryInjectionSummary) {
    let budget = cfg.context.memory_max_chars;
    let mut summary = MemoryInjectionSummary {
        budget_chars: budget,
        ..Default::default()
    };
    if budget == 0 {
        return (String::new(), summary);
    }
    let keywords = keywords_for_prompt(prompt_hint, &cfg.workspace_root);
    summary.keywords = keywords.clone();

    let profile_rows = memory::list(
        db,
        &MemoryFilter::new(Some(&bot.bot_id), Some("profile")),
        100,
    )
    .unwrap_or_default();
    let project_rows: Vec<MemoryRow> = {
        let top_k = cfg.context.memory_projects_top_k;
        if top_k == 0 || keywords.is_empty() {
            Vec::new()
        } else {
            let mut rows: Vec<(usize, MemoryRow)> = memory::list(
                db,
                &MemoryFilter::new(Some(&bot.bot_id), Some("projects")),
                200,
            )
            .unwrap_or_default()
            .into_iter()
            .filter_map(|row| {
                let hay = format!("{} {}", row.key, row.content).to_lowercase();
                let hits = keywords.iter().filter(|k| hay.contains(k.as_str())).count();
                (hits > 0).then_some((hits, row))
            })
            .collect();
            rows.sort_by(|a, b| {
                b.0.cmp(&a.0)
                    .then_with(|| b.1.updated_at.cmp(&a.1.updated_at))
                    .then_with(|| a.1.id.cmp(&b.1.id))
            });
            rows.truncate(top_k);
            rows.into_iter().map(|(_, r)| r).collect()
        }
    };
    let episodic_rows: Vec<MemoryRow> = {
        let top_k = cfg.context.memory_episodic_top_k;
        if top_k == 0 || keywords.is_empty() {
            Vec::new()
        } else {
            let filter = MemoryFilter::new(Some(&bot.bot_id), Some("episodic"));
            let mut picked: Vec<MemoryRow> = Vec::new();
            for kw in &keywords {
                if picked.len() >= top_k {
                    break;
                }
                for row in memory::search(db, &filter, kw, top_k).unwrap_or_default() {
                    if picked.len() >= top_k {
                        break;
                    }
                    if !picked.iter().any(|p| p.id == row.id) {
                        picked.push(row);
                    }
                }
            }
            picked
        }
    };

    if profile_rows.is_empty() && project_rows.is_empty() && episodic_rows.is_empty() {
        return (String::new(), summary);
    }

    let header = format!("长期记忆（分层注入；预算 memoryMaxChars={budget} 字符）：\n");
    let header_len = header.chars().count();
    if budget <= header_len + 24 {
        summary.truncated = true;
        return (String::new(), summary);
    }
    let mut remaining = budget - header_len;
    let mut body = String::new();

    let profile_cap = cfg.context.memory_profile_max_chars.min(budget);
    body.push_str(&render_memory_section(
        "### profile（常驻）",
        &profile_rows,
        profile_cap,
        &mut remaining,
        &mut summary.profile_count,
        &mut summary.truncated,
    ));
    let projects_cap = cfg.context.memory_projects_max_chars.min(budget);
    // 标题保持紧凑：关键词清单写入统计（summary.keywords），标题只给数量，避免挤占正文预算。
    let proj_title = if summary.keywords.is_empty() {
        "### projects（按需；本次无关键词）".to_string()
    } else {
        format!(
            "### projects（按需；关键词 {} 个；top-k={}）",
            summary.keywords.len(),
            cfg.context.memory_projects_top_k
        )
    };
    body.push_str(&render_memory_section(
        &proj_title,
        &project_rows,
        projects_cap,
        &mut remaining,
        &mut summary.projects_count,
        &mut summary.truncated,
    ));
    let episodic_cap = cfg.context.memory_episodic_max_chars.min(budget);
    let ep_title = if summary.keywords.is_empty() {
        "### episodic（检索 top-k；本次无关键词）".to_string()
    } else {
        format!(
            "### episodic（检索 top-k={}；关键词 {} 个）",
            cfg.context.memory_episodic_top_k,
            summary.keywords.len()
        )
    };
    body.push_str(&render_memory_section(
        &ep_title,
        &episodic_rows,
        episodic_cap,
        &mut remaining,
        &mut summary.episodic_count,
        &mut summary.truncated,
    ));

    if body.is_empty() {
        summary.truncated = true;
        return (String::new(), summary);
    }
    let mut out = header;
    out.push_str(&body);
    let db_chars = out.chars().count();
    if db_chars > budget {
        // 兜底（理论不可达）：返回空，不越过预算。
        summary.truncated = true;
        return (String::new(), summary);
    }
    summary.db_chars = db_chars;
    summary.total_chars = db_chars;
    (out, summary)
}

/// system 提示（兼容旧签名）：无 DB 分层注入，仅读 `MEMORY.md`（截断到 `memoryMaxChars`）。
/// 不包含模型密钥。
pub fn build_system_prompt(bot: &BotRow, cfg: &V2BotConfig, now: i64) -> String {
    build_system_prompt_with_memory_and_summary(None, bot, cfg, now, "").0
}

/// R8：system 提示 + 分层记忆注入 + 遗留 `MEMORY.md`（共享同一 `memoryMaxChars` 预算）。
/// 返回 `(system 文本, 注入统计)`；不含模型密钥。
pub fn build_system_prompt_with_memory_and_summary(
    db: Option<&Db>,
    bot: &BotRow,
    cfg: &V2BotConfig,
    now: i64,
    prompt_hint: &str,
) -> (String, MemoryInjectionSummary) {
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
    let budget = cfg.context.memory_max_chars;
    let mut summary = MemoryInjectionSummary {
        budget_chars: budget,
        ..Default::default()
    };
    let mut db_block = String::new();
    if let Some(db) = db {
        let (block, s) = build_memory_injection(db, cfg, bot, prompt_hint);
        summary.profile_count = s.profile_count;
        summary.projects_count = s.projects_count;
        summary.episodic_count = s.episodic_count;
        summary.keywords = s.keywords;
        summary.truncated = s.truncated;
        summary.db_chars = s.db_chars;
        db_block = block;
    }
    if !db_block.is_empty() {
        prompt.push_str(&db_block);
    }
    let legacy_budget = budget.saturating_sub(db_block.chars().count());
    if legacy_budget > 0 {
        if let Some((mem, truncated)) =
            read_memory_file(&cfg.workspace_root, &cfg.memory_file, legacy_budget)
        {
            prompt.push_str(&format!("工作区记忆（{}）：\n{}\n", cfg.memory_file, mem));
            summary.legacy_file_chars = mem.chars().count();
            if truncated {
                summary.truncated = true;
                prompt.push_str(&format!(
                    "（记忆已截断到 memoryMaxChars={} 字符）\n",
                    cfg.context.memory_max_chars
                ));
            }
        }
    }
    summary.total_chars = summary.db_chars + summary.legacy_file_chars;
    prompt.push_str("没有可做的事就简短说明本轮做了什么，不要编造。");
    (prompt, summary)
}

/// 兼容包装：同 [`build_system_prompt_with_memory_and_summary`]，只返回 system 文本。
pub fn build_system_prompt_with_memory(
    db: Option<&Db>,
    bot: &BotRow,
    cfg: &V2BotConfig,
    now: i64,
    prompt_hint: &str,
) -> String {
    build_system_prompt_with_memory_and_summary(db, bot, cfg, now, prompt_hint).0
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
    build_context_with_prompt(db, cfg, bot, session_id, now, "")
}

/// R8：同 [`build_context`]，并带入本轮 prompt 作为记忆分层注入的关键词来源。
pub fn build_context_with_prompt(
    db: &Db,
    cfg: &V2BotConfig,
    bot: &BotRow,
    session_id: &str,
    now: i64,
    prompt_hint: &str,
) -> V2Result<(String, Vec<ChatMessage>)> {
    let system = build_system_prompt_with_memory(Some(db), bot, cfg, now, prompt_hint);
    let history = if cfg.context.explicit {
        db.messages_window(session_id, cfg.context.max_chars)?
    } else {
        db.messages_tail(session_id, cfg.history_limit)?
    };
    Ok((system, messages_from_history(&history)))
}
