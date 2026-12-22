//! M5.5 / S7：老数据迁移（PG → runtime 本地 SQLite）导入器。
//!
//! 输入是 `scripts/v2-export-from-pg.sh` 产出的 JSONL，每行 `{kind:"bot"|"session"|"event"}`：
//! - `bot`：写入本地 `bots`（幂等 upsert，保留本地租约/睡眠等运行期列）；
//! - `session`：写入本地 `sessions`（按 session_id upsert）；
//! - `event`：写入 `synced_events`（`(bot_id,event_id)` 幂等），
//!   仅 `item.completed` 且 `data.message.role` 为 `user`/`assistant` 时重建 `messages`。
//!
//! 非 dry-run 时所有写入在单个 `BEGIN IMMEDIATE` 事务内完成：任何一行非法即整体回滚，
//! 可安全重入（重复导入不增加计数）。`--dry-run` 只解析/校验/统计，不打开或创建数据库文件。
//!
//! 安全：本模块只处理消息文本与元数据，不读取/输出任何密钥；错误信息不回显整行内容。

use std::collections::{BTreeMap, HashMap, HashSet};
use std::fs::File;
use std::io::{BufRead, BufReader};
use std::path::Path;

use rusqlite::{params, Transaction, TransactionBehavior};
use serde_json::{json, Value};

use super::db::{insert_messages_batch_tx, Db, ImportMessageRow};
use super::{V2Error, V2Result};

/// 每处理多少行输出一次进度（stderr）。
pub const PROGRESS_EVERY: usize = 1000;
/// 单条消息内容上限（UTF-8 字节）；超出按字符边界截断并追加标记。
pub const MAX_MESSAGE_CONTENT_BYTES: usize = 1024 * 1024;
/// 截断标记（同时用于报告与测试断言）。
pub const TRUNCATION_MARKER: &str = "\n…[v2-import 已截断]";
/// 每批写入 messages 的行数。
pub const MESSAGE_BATCH_SIZE: usize = 500;

/// 导入结果（JSON/文本输出与测试断言共用）。
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct ImportReport {
    /// 读取到的总行数（含被 `--bot` 过滤掉的行）。
    pub lines: usize,
    /// 被 `--bot` 过滤掉的行数。
    pub filtered: usize,
    pub bots: usize,
    pub sessions: usize,
    /// 新写入 `synced_events` 的事件数（重复事件不计）。
    pub events: usize,
    /// 重复事件（`(bot_id,event_id)` 已存在）跳过的条数。
    pub skipped_events: usize,
    /// 新写入 `messages` 的行数。
    pub messages: usize,
    /// 因超长被截断的消息条数。
    pub truncated_messages: usize,
    /// 事件按 `eventType` 计数（用于迁移前后比对事件类型分布）。
    pub event_types: BTreeMap<String, usize>,
    pub dry_run: bool,
    /// 非 dry-run 提交后的 `PRAGMA integrity_check` 结论（dry-run 为 None）。
    pub integrity: Option<String>,
}

impl ImportReport {
    pub fn to_value(&self) -> Value {
        json!({
            "lines": self.lines,
            "filtered": self.filtered,
            "bots": self.bots,
            "sessions": self.sessions,
            "events": self.events,
            "skippedEvents": self.skipped_events,
            "messages": self.messages,
            "truncatedMessages": self.truncated_messages,
            "eventTypes": self.event_types,
            "dryRun": self.dry_run,
            "integrity": self.integrity,
        })
    }

    pub fn to_text(&self) -> String {
        format!(
            "import: dryRun={} lines={} filtered={} bots={} sessions={} events={} skippedEvents={} messages={} truncatedMessages={} integrity={}",
            self.dry_run,
            self.lines,
            self.filtered,
            self.bots,
            self.sessions,
            self.events,
            self.skipped_events,
            self.messages,
            self.truncated_messages,
            self.integrity.as_deref().unwrap_or("-")
        )
    }
}

#[derive(Debug, Clone)]
struct BotRecord {
    bot_id: String,
    name: String,
    enabled: bool,
    source: String,
    config_version: i64,
    wake_text: String,
    wake_cron: String,
    next_wake_at: Option<i64>,
    model: String,
    updated_at: i64,
}

#[derive(Debug, Clone)]
struct SessionRecord {
    session_id: String,
    bot_id: String,
    title: String,
    title_source: String,
    kind: String,
    created_at: i64,
    updated_at: i64,
    last_turn_at: Option<i64>,
}

#[derive(Debug, Clone)]
struct EventRecord {
    event_id: String,
    session_id: String,
    bot_id: String,
    event_type: String,
    bot_seq: i64,
    created_at: i64,
    payload: Value,
}

#[derive(Debug, Clone)]
enum Record {
    Bot(BotRecord),
    Session(SessionRecord),
    Event(EventRecord),
}

fn invalid(msg: impl Into<String>) -> V2Error {
    V2Error::Json(msg.into())
}

fn require_str(value: &Value, key: &str) -> V2Result<String> {
    value
        .get(key)
        .and_then(Value::as_str)
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .ok_or_else(|| invalid(format!("缺少字段 {key}")))
}

fn optional_str(value: &Value, key: &str) -> String {
    value
        .get(key)
        .and_then(Value::as_str)
        .unwrap_or("")
        .to_string()
}

fn optional_i64(value: &Value, key: &str, default: i64) -> i64 {
    value.get(key).and_then(Value::as_i64).unwrap_or(default)
}

fn parse_record(value: &Value) -> V2Result<Record> {
    match value.get("kind").and_then(Value::as_str).unwrap_or("") {
        "bot" => Ok(Record::Bot(BotRecord {
            bot_id: require_str(value, "botId")?,
            name: optional_str(value, "name"),
            enabled: value
                .get("enabled")
                .and_then(Value::as_bool)
                .unwrap_or(true),
            source: {
                let source = optional_str(value, "source");
                if source.is_empty() {
                    "local".to_string()
                } else {
                    source
                }
            },
            config_version: optional_i64(value, "configVersion", 0),
            wake_text: optional_str(value, "wakeText"),
            wake_cron: optional_str(value, "wakeCron"),
            next_wake_at: value.get("nextWakeAt").and_then(Value::as_i64),
            model: optional_str(value, "model"),
            updated_at: optional_i64(value, "updatedAt", 0),
        })),
        "session" => Ok(Record::Session(SessionRecord {
            session_id: require_str(value, "sessionId")?,
            bot_id: require_str(value, "botId")?,
            title: optional_str(value, "title"),
            title_source: {
                let source = optional_str(value, "titleSource");
                if source.is_empty() {
                    "fallback".to_string()
                } else {
                    source
                }
            },
            kind: {
                // 注意：顶层 `kind` 是记录类型（session），本地会话类型放在 `sessionKind`。
                let kind = optional_str(value, "sessionKind");
                if kind.is_empty() {
                    "bot".to_string()
                } else {
                    kind
                }
            },
            created_at: optional_i64(value, "createdAt", 0),
            updated_at: optional_i64(value, "updatedAt", 0),
            last_turn_at: value.get("lastTurnAt").and_then(Value::as_i64),
        })),
        "event" => Ok(Record::Event(EventRecord {
            event_id: require_str(value, "eventId")?,
            session_id: require_str(value, "sessionId")?,
            bot_id: optional_str(value, "botId"),
            event_type: require_str(value, "eventType")?,
            bot_seq: optional_i64(value, "botSeq", 0).max(0),
            created_at: optional_i64(value, "createdAt", 0),
            payload: value
                .get("payload")
                .cloned()
                .ok_or_else(|| invalid("缺少字段 payload"))?,
        })),
        other => Err(invalid(format!("未知记录类型 {other}"))),
    }
}

/// 从 `item.completed` 载荷提取可重建消息的 `(role, content, tool_calls, tool_call_id)`。
fn extract_message(payload: &Value) -> Option<(String, String, Option<String>, Option<String>)> {
    if payload.get("type").and_then(Value::as_str) != Some("item.completed") {
        return None;
    }
    let message = payload.get("data")?.get("message")?;
    let role = message.get("role").and_then(Value::as_str).unwrap_or("");
    if role != "user" && role != "assistant" {
        return None;
    }
    let content = message.get("content").and_then(Value::as_str)?.to_string();
    let tool_calls = message
        .get("tool_calls")
        .filter(|v| !v.is_null())
        .map(|v| v.to_string());
    let tool_call_id = message
        .get("tool_call_id")
        .and_then(Value::as_str)
        .map(|s| s.to_string());
    Some((role.to_string(), content, tool_calls, tool_call_id))
}

fn truncate_message(content: String, truncated: &mut usize) -> String {
    if content.len() <= MAX_MESSAGE_CONTENT_BYTES {
        return content;
    }
    let mut end = MAX_MESSAGE_CONTENT_BYTES;
    while end > 0 && !content.is_char_boundary(end) {
        end -= 1;
    }
    *truncated += 1;
    format!("{}{TRUNCATION_MARKER}", &content[..end])
}

struct Importer<'a> {
    tx: Transaction<'a>,
    report: ImportReport,
    seen_bots: HashSet<String>,
    seen_sessions: HashMap<String, String>,
    max_seq: HashMap<String, i64>,
    pending_messages: Vec<ImportMessageRow>,
}

impl<'a> Importer<'a> {
    fn new(tx: Transaction<'a>) -> Self {
        Self {
            tx,
            report: ImportReport::default(),
            seen_bots: HashSet::new(),
            seen_sessions: HashMap::new(),
            max_seq: HashMap::new(),
            pending_messages: Vec::new(),
        }
    }

    fn flush_messages(&mut self) -> V2Result<()> {
        if self.pending_messages.is_empty() {
            return Ok(());
        }
        let inserted = insert_messages_batch_tx(&self.tx, &self.pending_messages)?;
        self.report.messages += inserted;
        self.pending_messages.clear();
        Ok(())
    }

    fn apply(&mut self, record: Record, line_no: usize) -> V2Result<()> {
        match record {
            Record::Bot(bot) => {
                self.seen_bots.insert(bot.bot_id.clone());
                self.tx.execute(
                    "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source, sleep_until, sleep_text, next_retry_at, retry_count, last_wake_at, owner_node_id, lease_expires_at, lease_sec)
                     VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, NULL, '', NULL, 0, NULL, '', NULL, 0)
                     ON CONFLICT(bot_id) DO UPDATE SET
                       name = excluded.name, enabled = excluded.enabled,
                       wake_text = excluded.wake_text, wake_cron = excluded.wake_cron,
                       next_wake_at = excluded.next_wake_at, model = excluded.model,
                       config_version = excluded.config_version, updated_at = excluded.updated_at,
                       source = excluded.source",
                    params![
                        bot.bot_id,
                        bot.name,
                        if bot.enabled { 1 } else { 0 },
                        bot.wake_text,
                        bot.wake_cron,
                        bot.next_wake_at,
                        bot.model,
                        bot.config_version,
                        bot.updated_at,
                        bot.source,
                    ],
                )?;
                self.report.bots += 1;
            }
            Record::Session(session) => {
                if !self.seen_bots.contains(&session.bot_id) {
                    return Err(invalid(format!(
                        "第 {line_no} 行会话 {} 的 botId={} 未在文件中定义",
                        session.session_id, session.bot_id
                    )));
                }
                self.seen_sessions
                    .insert(session.session_id.clone(), session.bot_id.clone());
                self.tx.execute(
                    "INSERT INTO sessions (session_id, bot_id, title, title_source, kind, created_at, updated_at, last_turn_at)
                     VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)
                     ON CONFLICT(session_id) DO UPDATE SET
                       bot_id = excluded.bot_id, title = excluded.title,
                       title_source = excluded.title_source, kind = excluded.kind,
                       created_at = excluded.created_at, updated_at = excluded.updated_at,
                       last_turn_at = excluded.last_turn_at",
                    params![
                        session.session_id,
                        session.bot_id,
                        session.title,
                        session.title_source,
                        session.kind,
                        session.created_at,
                        session.updated_at,
                        session.last_turn_at,
                    ],
                )?;
                self.report.sessions += 1;
            }
            Record::Event(event) => {
                *self
                    .report
                    .event_types
                    .entry(event.event_type.clone())
                    .or_insert(0) += 1;
                let bot_id = if event.bot_id.trim().is_empty() {
                    self.seen_sessions
                        .get(&event.session_id)
                        .cloned()
                        .ok_or_else(|| {
                            invalid(format!(
                                "第 {line_no} 行事件 {} 的 sessionId={} 未在文件中定义",
                                event.event_id, event.session_id
                            ))
                        })?
                } else {
                    event.bot_id.clone()
                };
                if !self.seen_sessions.contains_key(&event.session_id) {
                    return Err(invalid(format!(
                        "第 {line_no} 行事件 {} 的 sessionId={} 未在文件中定义",
                        event.event_id, event.session_id
                    )));
                }
                let changed = self.tx.execute(
                    "INSERT OR IGNORE INTO synced_events (bot_id, event_id, bot_seq, applied_at)
                     VALUES (?1, ?2, ?3, ?4)",
                    params![bot_id, event.event_id, event.bot_seq, event.created_at],
                )?;
                if changed == 0 {
                    self.report.skipped_events += 1;
                } else {
                    self.report.events += 1;
                    let max = self.max_seq.entry(bot_id.clone()).or_insert(0);
                    if event.bot_seq > *max {
                        *max = event.bot_seq;
                    }
                    if let Some((role, content, tool_calls, tool_call_id)) =
                        extract_message(&event.payload)
                    {
                        let content =
                            truncate_message(content, &mut self.report.truncated_messages);
                        self.pending_messages.push(ImportMessageRow {
                            session_id: event.session_id,
                            role,
                            content,
                            tool_calls,
                            tool_call_id,
                            event_id: event.event_id,
                            created_at: event.created_at,
                        });
                        if self.pending_messages.len() >= MESSAGE_BATCH_SIZE {
                            self.flush_messages()?;
                        }
                    }
                }
            }
        }
        Ok(())
    }

    fn finish(mut self) -> V2Result<ImportReport> {
        self.flush_messages()?;
        for (bot_id, seq) in &self.max_seq {
            if *seq <= 0 {
                continue;
            }
            self.tx.execute(
                "INSERT INTO synced_cursor (bot_id, cursor, updated_at)
                 VALUES (?1, ?2, ?2)
                 ON CONFLICT(bot_id) DO UPDATE SET
                   cursor = MAX(synced_cursor.cursor, excluded.cursor),
                   updated_at = excluded.updated_at",
                params![bot_id, seq],
            )?;
        }
        self.tx.commit()?;
        self.report.integrity = Some("ok".to_string());
        Ok(self.report)
    }
}

fn validate_dry_run(record: Record, report: &mut ImportReport, line_no: usize) -> V2Result<()> {
    match record {
        Record::Bot(bot) => {
            report.bots += 1;
            let _ = bot;
        }
        Record::Session(session) => {
            let _ = session;
            report.sessions += 1;
        }
        Record::Event(event) => {
            *report
                .event_types
                .entry(event.event_type.clone())
                .or_insert(0) += 1;
            report.events += 1;
            if let Some((_role, content, _tool_calls, _tool_call_id)) =
                extract_message(&event.payload)
            {
                if content.len() > MAX_MESSAGE_CONTENT_BYTES {
                    report.truncated_messages += 1;
                }
                report.messages += 1;
            }
        }
    }
    let _ = line_no;
    Ok(())
}

fn normalize_bot_filter(bot: Option<&str>) -> Option<String> {
    bot.map(|s| s.trim().to_string()).filter(|s| !s.is_empty())
}

fn record_bot_id(record: &Record) -> &str {
    match record {
        Record::Bot(bot) => &bot.bot_id,
        Record::Session(session) => &session.bot_id,
        Record::Event(event) => &event.bot_id,
    }
}

/// 导入 JSONL 到本地库（`dry_run=true` 时只解析/统计，不写库）。
pub fn import_jsonl(
    db: &Db,
    path: &str,
    bot: Option<&str>,
    dry_run: bool,
) -> V2Result<ImportReport> {
    if path.trim().is_empty() {
        return Err(V2Error::Config("--from 需要 JSONL 文件路径".into()));
    }
    let file =
        File::open(path).map_err(|err| V2Error::Io(format!("打开迁移文件失败 {path}: {err}")))?;
    let reader = BufReader::new(file);
    let filter = normalize_bot_filter(bot);

    if dry_run {
        let mut report = ImportReport {
            dry_run: true,
            ..ImportReport::default()
        };
        let mut seen_bots = HashSet::new();
        let mut seen_sessions = HashSet::new();
        for (idx, line) in reader.lines().enumerate() {
            let line_no = idx + 1;
            let line =
                line.map_err(|err| V2Error::Io(format!("读取第 {line_no} 行失败: {err}")))?;
            if line.trim().is_empty() {
                continue;
            }
            report.lines += 1;
            let value: Value = serde_json::from_str(&line)
                .map_err(|err| invalid(format!("第 {line_no} 行不是合法 JSON: {err}")))?;
            let record = parse_record(&value)
                .map_err(|err| invalid(format!("第 {line_no} 行记录非法: {err}")))?;
            if let Some(filter) = &filter {
                if record_bot_id(&record) != filter {
                    report.filtered += 1;
                    continue;
                }
            }
            match &record {
                Record::Bot(bot) => {
                    seen_bots.insert(bot.bot_id.clone());
                }
                Record::Session(session) => {
                    if !seen_bots.contains(&session.bot_id) {
                        return Err(invalid(format!(
                            "第 {line_no} 行会话 {} 的 botId={} 未在文件中定义",
                            session.session_id, session.bot_id
                        )));
                    }
                    seen_sessions.insert(session.session_id.clone());
                }
                Record::Event(event) => {
                    if !seen_sessions.contains(&event.session_id) {
                        return Err(invalid(format!(
                            "第 {line_no} 行事件 {} 的 sessionId={} 未在文件中定义",
                            event.event_id, event.session_id
                        )));
                    }
                }
            }
            validate_dry_run(record, &mut report, line_no)?;
        }
        return Ok(report);
    }

    let tx = Transaction::new_unchecked(db.conn(), TransactionBehavior::Immediate)?;
    let mut importer = Importer::new(tx);
    for (idx, line) in reader.lines().enumerate() {
        let line_no = idx + 1;
        let line = line.map_err(|err| V2Error::Io(format!("读取第 {line_no} 行失败: {err}")))?;
        if line.trim().is_empty() {
            continue;
        }
        importer.report.lines += 1;
        let value: Value = serde_json::from_str(&line)
            .map_err(|err| invalid(format!("第 {line_no} 行不是合法 JSON: {err}")))?;
        let record = parse_record(&value)
            .map_err(|err| invalid(format!("第 {line_no} 行记录非法: {err}")))?;
        if let Some(filter) = &filter {
            if record_bot_id(&record) != filter {
                importer.report.filtered += 1;
                continue;
            }
        }
        importer.apply(record, line_no)?;
        if importer.report.lines % PROGRESS_EVERY == 0 {
            eprintln!(
                "[v2-import] 已处理 {} 行：bots={} sessions={} events={} messages={}",
                importer.report.lines,
                importer.report.bots,
                importer.report.sessions,
                importer.report.events,
                importer.report.messages
            );
        }
    }
    let report = importer.finish()?;
    let integrity = db.integrity_check()?;
    if integrity != "ok" {
        return Err(V2Error::Db(format!(
            "迁移后 integrity_check 失败: {integrity}"
        )));
    }
    Ok(ImportReport {
        integrity: Some(integrity),
        ..report
    })
}

/// 便捷入口：dry-run 时用一个内存库承接（不会创建文件、不会写数据）。
pub fn dry_run_jsonl(path: &str, bot: Option<&str>) -> V2Result<ImportReport> {
    let db = Db::open_in_memory()?;
    import_jsonl(&db, path, bot, true)
}

/// 判断路径是否存在（供 CLI 在 dry-run 时提示）。
pub fn file_exists(path: &str) -> bool {
    Path::new(path).is_file()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn truncates_at_char_boundary() {
        let mut truncated = 0;
        let content = "中".repeat(MAX_MESSAGE_CONTENT_BYTES);
        let out = truncate_message(content, &mut truncated);
        assert_eq!(truncated, 1);
        assert!(out.ends_with(TRUNCATION_MARKER));
        assert!(out.len() <= MAX_MESSAGE_CONTENT_BYTES + TRUNCATION_MARKER.len());
        assert!(out.is_char_boundary(out.len()));
    }

    #[test]
    fn extracts_user_and_assistant_only() {
        let payload = json!({
            "type": "item.completed",
            "data": {"message": {"role": "assistant", "content": "hi"}}
        });
        assert!(extract_message(&payload).is_some());
        let payload = json!({
            "type": "item.started",
            "data": {"message": {"role": "assistant", "content": "hi"}}
        });
        assert!(extract_message(&payload).is_none());
        let payload = json!({
            "type": "item.completed",
            "data": {"message": {"role": "system", "content": "hi"}}
        });
        assert!(extract_message(&payload).is_none());
    }

    #[test]
    fn parses_records_and_rejects_unknown_kind() {
        let record = parse_record(&json!({"kind":"bot","botId":"b1"})).expect("bot");
        assert!(matches!(record, Record::Bot(_)));
        let record = parse_record(&json!({
            "kind":"event","eventId":"e1","sessionId":"s1","eventType":"item.completed","payload":{}
        }))
        .expect("event");
        assert!(matches!(record, Record::Event(_)));
        assert!(parse_record(&json!({"kind":"nope"})).is_err());
        assert!(parse_record(&json!({"kind":"bot"})).is_err());
    }
}
