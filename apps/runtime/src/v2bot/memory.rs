//! R6 / O3a：长期记忆 v1 存储层——三层记忆（profile / projects / episodic）+ FTS5 检索 + 写/查/删 API。
//!
//! 表结构见 [`crate::v2bot::db::MIGRATION_V10_SQL`]（schema v9 → v10）：`memories` 存三层记忆，
//! `memories_fts` 是 FTS5 虚表（`tokenize='trigram'`），由触发器保持同步。
//!
//! 边界（本批不做，留给 R8/R9）：
//! - 不改 `context.rs` 的注入预算（仍只读 `MEMORY.md`）；
//! - 不给 agent 挂记忆工具、不做写入确认（`ask` 策略）；不做 Web 记忆页；
//! - 不连网关、不读写 PostgreSQL。
//!
//! 检索策略（中文可用）：FTS5 `MATCH`（trigram，≥3 字符子串，含中文）+ `LIKE '%q%'` 兜底（1–2 字中文、
//! 大小写不敏感），单条 SQL 合并去重。软删除（`deleted_at` 非空）的行既不进检索也不进导出。

use std::sync::atomic::{AtomicU64, Ordering};

use rusqlite::{params, OptionalExtension};

use super::db::Db;
use super::{V2Error, V2Result};

/// 三层记忆的合法层名（顺序固定：常驻 → 项目 → 情景）。
pub const LAYERS: [&str; 3] = ["profile", "projects", "episodic"];

/// 单条记忆正文上限（字符）。超出直接拒绝，避免把整段日志塞进记忆。
pub const MAX_CONTENT_CHARS: usize = 64 * 1024;
/// 记忆 key 上限（字符）。
pub const MAX_KEY_CHARS: usize = 200;
/// 检索词上限（字符）。
pub const MAX_QUERY_CHARS: usize = 200;
/// `list` / `search` 单次返回上限。
pub const MAX_LIMIT: usize = 500;
/// `export` 单次导出上限（超过要求缩小过滤条件）。
pub const MAX_EXPORT_ROWS: usize = 10_000;
/// FTS5 虚表名。
pub const FTS_TABLE: &str = "memories_fts";

const SELECT_COLUMNS: &str =
    "SELECT m.id, m.bot_id, m.layer, m.key, m.content, m.source, m.provenance, \
     m.created_at, m.updated_at, m.deleted_at FROM memories m";

/// 查询过滤条件：`bot_id` 为空表示不过滤 bot，`layer` 为空表示不过滤层。
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct MemoryFilter {
    pub bot_id: Option<String>,
    pub layer: Option<String>,
}

impl MemoryFilter {
    pub fn new(bot_id: Option<&str>, layer: Option<&str>) -> Self {
        Self {
            bot_id: bot_id
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty()),
            layer: layer
                .map(|s| s.trim().to_string())
                .filter(|s| !s.is_empty()),
        }
    }

    pub fn bot(bot_id: &str) -> Self {
        Self::new(Some(bot_id), None)
    }

    pub fn layer(layer: &str) -> Self {
        Self::new(None, Some(layer))
    }
}

/// 待写入的记忆（`add` 的入参）。`source` 缺省 `api`，`key` 为空表示「无 key 的追加型记忆」。
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct NewMemory {
    pub bot_id: String,
    pub layer: String,
    pub key: String,
    pub content: String,
    pub source: String,
    pub provenance: String,
}

impl NewMemory {
    pub fn new(bot_id: &str, layer: &str, key: &str, content: &str) -> Self {
        Self {
            bot_id: bot_id.to_string(),
            layer: layer.to_string(),
            key: key.to_string(),
            content: content.to_string(),
            source: "api".to_string(),
            provenance: String::new(),
        }
    }

    pub fn with_source(mut self, source: &str) -> Self {
        self.source = source.to_string();
        self
    }

    pub fn with_provenance(mut self, provenance: &str) -> Self {
        self.provenance = provenance.to_string();
        self
    }
}

/// 一条记忆（只会返回未删除的行；软删除历史只用于审计/排障）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct MemoryRow {
    pub id: String,
    pub bot_id: String,
    pub layer: String,
    pub key: String,
    pub content: String,
    pub source: String,
    pub provenance: String,
    pub created_at: i64,
    pub updated_at: i64,
    pub deleted_at: Option<i64>,
}

impl MemoryRow {
    /// CLI `--json` 用的稳定字段名（camelCase，与 `--v2-sessions`/`--v2-status` 一致）。
    pub fn to_json(&self) -> serde_json::Value {
        serde_json::json!({
            "id": self.id,
            "botId": self.bot_id,
            "layer": self.layer,
            "key": self.key,
            "content": self.content,
            "source": self.source,
            "provenance": self.provenance,
            "createdAt": self.created_at,
            "updatedAt": self.updated_at,
            "deletedAt": self.deleted_at,
        })
    }
}

/// 记忆层诊断摘要（`--v2-memory` 与后续 doctor/status 复用）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct MemoryDiagnostics {
    /// FTS5 虚表是否存在（`sqlite_master` 里有 `USING fts5`）。
    pub fts_present: bool,
    /// FTS 索引里的行数（应等于活记忆数）。
    pub fts_rows: i64,
    pub live_rows: i64,
    pub deleted_rows: i64,
    /// `PRAGMA integrity_check` 是否返回 `ok`。
    pub integrity_ok: bool,
    pub integrity_message: String,
}

/// 层名规范化：`profile|projects|episodic`（大小写不敏感，首尾空白忽略）。
pub fn normalize_layer(raw: &str) -> V2Result<&'static str> {
    let trimmed = raw.trim();
    let lower = trimmed.to_ascii_lowercase();
    LAYERS
        .iter()
        .find(|layer| **layer == lower)
        .copied()
        .ok_or_else(|| {
            V2Error::Config(format!(
                "记忆层非法：{trimmed}（只支持 profile|projects|episodic）"
            ))
        })
}

fn normalize_bot(raw: &str) -> V2Result<String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err(V2Error::Config(
            "记忆缺少 bot id（用 --bot ID 指定）".into(),
        ));
    }
    if trimmed.chars().count() > 200 {
        return Err(V2Error::Config("bot id 过长（上限 200 字符）".into()));
    }
    Ok(trimmed.to_string())
}

fn normalize_key(raw: &str) -> V2Result<String> {
    let trimmed = raw.trim();
    if trimmed.chars().count() > MAX_KEY_CHARS {
        return Err(V2Error::Config(format!(
            "记忆 key 过长（上限 {MAX_KEY_CHARS} 字符）"
        )));
    }
    Ok(trimmed.to_string())
}

fn normalize_content(raw: &str) -> V2Result<String> {
    if raw.trim().is_empty() {
        return Err(V2Error::Config(
            "记忆内容不能为空（用 --content 指定）".into(),
        ));
    }
    if raw.chars().count() > MAX_CONTENT_CHARS {
        return Err(V2Error::Config(format!(
            "记忆内容过长（上限 {MAX_CONTENT_CHARS} 字符）"
        )));
    }
    Ok(raw.to_string())
}

fn normalize_source(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        "api".to_string()
    } else {
        trimmed.chars().take(50).collect()
    }
}

fn normalize_provenance(raw: &str) -> String {
    raw.trim().chars().take(500).collect()
}

fn normalize_limit(limit: usize) -> i64 {
    let limit = if limit == 0 { 50 } else { limit };
    limit.min(MAX_LIMIT) as i64
}

static ID_SEQ: AtomicU64 = AtomicU64::new(0);

fn new_id(now: i64) -> String {
    let seq = ID_SEQ.fetch_add(1, Ordering::Relaxed);
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.subsec_nanos())
        .unwrap_or(0);
    format!("mem-{now}-{nanos}-{seq}")
}

fn map_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<MemoryRow> {
    Ok(MemoryRow {
        id: r.get(0)?,
        bot_id: r.get(1)?,
        layer: r.get(2)?,
        key: r.get(3)?,
        content: r.get(4)?,
        source: r.get(5)?,
        provenance: r.get(6)?,
        created_at: r.get(7)?,
        updated_at: r.get(8)?,
        deleted_at: r.get(9)?,
    })
}

/// 写一条记忆；同 `(bot_id, layer, key)` 的**活**记忆会被覆盖（`created_at` 不变，`updated_at` 更新）。
///
/// `key` 为空的记忆每条都新建；被软删除过的同 key 记忆不影响新写入（新写入是新行，历史保留）。
pub fn add(db: &Db, input: &NewMemory, now: i64) -> V2Result<MemoryRow> {
    let bot_id = normalize_bot(&input.bot_id)?;
    let layer = normalize_layer(&input.layer)?;
    let key = normalize_key(&input.key)?;
    let content = normalize_content(&input.content)?;
    let source = normalize_source(&input.source);
    let provenance = normalize_provenance(&input.provenance);

    let tx = db.conn().unchecked_transaction()?;
    let existing: Option<String> = tx
        .query_row(
            "SELECT id FROM memories
             WHERE bot_id = ?1 AND layer = ?2 AND key = ?3 AND deleted_at IS NULL",
            params![bot_id, layer, key],
            |r| r.get(0),
        )
        .optional()?;
    let id = match existing {
        Some(id) => {
            tx.execute(
                "UPDATE memories SET content = ?2, source = ?3, provenance = ?4, updated_at = ?5
                 WHERE id = ?1",
                params![id, content, source, provenance, now],
            )?;
            id
        }
        None => {
            let id = new_id(now);
            tx.execute(
                "INSERT INTO memories
                   (id, bot_id, layer, key, content, source, provenance, created_at, updated_at, deleted_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?8, NULL)",
                params![id, bot_id, layer, key, content, source, provenance, now],
            )?;
            id
        }
    };
    tx.commit()?;
    get(db, &id)?.ok_or_else(|| V2Error::Db(format!("记忆写入后回读失败：{id}")))
}

/// R9 / O3c：编辑一条未删除的记忆（content/layer/key 可只改其中一项）。
///
/// 规则：保留 `source` / `provenance` / `created_at`（不伪造来源），刷新 `updated_at`；
/// 同 `(bot_id, layer, key)` 的其它活记忆冲突时拒绝（`V2Error::Config`，含「已存在」提示）；
/// 目标 id 不存在（或已忘记）返回 `Ok(None)`。`key=Some("")` 表示清空 key（允许）。
pub fn update(
    db: &Db,
    id: &str,
    layer: Option<&str>,
    key: Option<&str>,
    content: Option<&str>,
    now: i64,
) -> V2Result<Option<MemoryRow>> {
    let id = id.trim();
    if id.is_empty() {
        return Err(V2Error::Config(
            "更新记忆需要 id（先刷新记忆列表获取 id）".into(),
        ));
    }
    let Some(existing) = get(db, id)? else {
        return Ok(None);
    };
    let new_layer = match layer.map(str::trim).filter(|s| !s.is_empty()) {
        Some(raw) => normalize_layer(raw)?.to_string(),
        None => existing.layer.clone(),
    };
    let new_key = match key {
        Some(raw) => normalize_key(raw)?,
        None => existing.key.clone(),
    };
    let new_content = match content {
        Some(raw) => normalize_content(raw)?,
        None => existing.content.clone(),
    };
    if new_key != existing.key || new_layer != existing.layer {
        if !new_key.is_empty() {
            let conflict: Option<String> = db
                .conn()
                .query_row(
                    "SELECT id FROM memories
                     WHERE bot_id = ?1 AND layer = ?2 AND key = ?3 AND deleted_at IS NULL AND id <> ?4",
                    params![existing.bot_id, new_layer, new_key, id],
                    |r| r.get(0),
                )
                .optional()?;
            if conflict.is_some() {
                return Err(V2Error::Config(format!(
                    "同层同 key 的记忆已存在（layer={new_layer}, key={new_key}），请换一个 key 或先合并旧记忆"
                )));
            }
        }
    }
    db.conn().execute(
        "UPDATE memories SET layer = ?2, key = ?3, content = ?4, updated_at = ?5
         WHERE id = ?1 AND deleted_at IS NULL",
        params![id, new_layer, new_key, new_content, now],
    )?;
    get(db, id)
}

/// 按 id 读取一条**未删除**的记忆。
pub fn get(db: &Db, id: &str) -> V2Result<Option<MemoryRow>> {
    let id = id.trim();
    if id.is_empty() {
        return Ok(None);
    }
    let sql = format!("{SELECT_COLUMNS} WHERE m.id = ?1 AND m.deleted_at IS NULL");
    Ok(db.conn().query_row(&sql, params![id], map_row).optional()?)
}

fn filter_parts(filter: &MemoryFilter) -> V2Result<(String, String)> {
    let bot_id = filter
        .bot_id
        .as_deref()
        .map(str::trim)
        .unwrap_or_default()
        .to_string();
    if bot_id.chars().count() > 200 {
        return Err(V2Error::Config("bot id 过长（上限 200 字符）".into()));
    }
    let layer = match filter
        .layer
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        Some(raw) => normalize_layer(raw)?.to_string(),
        None => String::new(),
    };
    Ok((bot_id, layer))
}

/// 列出未删除的记忆（`updated_at` 降序，同时间按 id 升序）。
pub fn list(db: &Db, filter: &MemoryFilter, limit: usize) -> V2Result<Vec<MemoryRow>> {
    let (bot_id, layer) = filter_parts(filter)?;
    let sql = format!(
        "{SELECT_COLUMNS} WHERE m.deleted_at IS NULL
           AND (?1 = '' OR m.bot_id = ?1)
           AND (?2 = '' OR m.layer = ?2)
         ORDER BY m.updated_at DESC, m.id ASC LIMIT ?3"
    );
    let mut stmt = db.conn().prepare(&sql)?;
    let rows = stmt.query_map(params![bot_id, layer, normalize_limit(limit)], map_row)?;
    let mut out = Vec::new();
    for row in rows {
        out.push(row?);
    }
    Ok(out)
}

/// 导出未删除的记忆（JSON/JSONL 的源数据；上限 [`MAX_EXPORT_ROWS`]）。
pub fn export(db: &Db, filter: &MemoryFilter) -> V2Result<Vec<MemoryRow>> {
    let (bot_id, layer) = filter_parts(filter)?;
    let sql = format!(
        "{SELECT_COLUMNS} WHERE m.deleted_at IS NULL
           AND (?1 = '' OR m.bot_id = ?1)
           AND (?2 = '' OR m.layer = ?2)
         ORDER BY m.bot_id ASC, m.layer ASC, m.updated_at DESC, m.id ASC LIMIT ?3"
    );
    let mut stmt = db.conn().prepare(&sql)?;
    let rows = stmt.query_map(params![bot_id, layer, MAX_EXPORT_ROWS as i64], map_row)?;
    let mut out = Vec::new();
    for row in rows {
        out.push(row?);
    }
    Ok(out)
}

/// 检索未删除的记忆：FTS5 `MATCH`（≥3 字符字面子串）+ `LIKE` 兜底，合并去重。
///
/// 空检索词是参数错误（要看全部用 [`list`]）。
pub fn search(
    db: &Db,
    filter: &MemoryFilter,
    query: &str,
    limit: usize,
) -> V2Result<Vec<MemoryRow>> {
    let q = query.trim();
    if q.is_empty() {
        return Err(V2Error::Config(
            "检索词不能为空（要看全部用 --v2-memory list）".into(),
        ));
    }
    if q.chars().count() > MAX_QUERY_CHARS {
        return Err(V2Error::Config(format!(
            "检索词过长（上限 {MAX_QUERY_CHARS} 字符）"
        )));
    }
    let (bot_id, layer) = filter_parts(filter)?;
    let like = format!("%{}%", escape_like(q));
    let use_fts = q.chars().count() >= 3;
    let sql = if use_fts {
        format!(
            "{SELECT_COLUMNS} WHERE m.deleted_at IS NULL
               AND (?1 = '' OR m.bot_id = ?1)
               AND (?2 = '' OR m.layer = ?2)
               AND (m.rowid IN (SELECT rowid FROM {FTS_TABLE} WHERE {FTS_TABLE} MATCH ?3)
                    OR m.content LIKE ?4 ESCAPE '\\'
                    OR m.key LIKE ?4 ESCAPE '\\')
             ORDER BY m.updated_at DESC, m.id ASC LIMIT ?5"
        )
    } else {
        format!(
            "{SELECT_COLUMNS} WHERE m.deleted_at IS NULL
               AND (?1 = '' OR m.bot_id = ?1)
               AND (?2 = '' OR m.layer = ?2)
               AND (m.content LIKE ?3 ESCAPE '\\' OR m.key LIKE ?3 ESCAPE '\\')
             ORDER BY m.updated_at DESC, m.id ASC LIMIT ?4"
        )
    };
    let mut stmt = db.conn().prepare(&sql)?;
    let mut out = Vec::new();
    if use_fts {
        let rows = stmt.query_map(
            params![bot_id, layer, fts_phrase(q), like, normalize_limit(limit)],
            map_row,
        )?;
        for row in rows {
            out.push(row?);
        }
    } else {
        let rows = stmt.query_map(
            params![bot_id, layer, like, normalize_limit(limit)],
            map_row,
        )?;
        for row in rows {
            out.push(row?);
        }
    }
    Ok(out)
}

/// 只走 FTS5 的命中 id（诊断/排障用；证明虚表真的能 `MATCH`，不参与业务过滤）。
pub fn fts_match_ids(db: &Db, query: &str) -> V2Result<Vec<String>> {
    let q = query.trim();
    if q.is_empty() {
        return Ok(Vec::new());
    }
    let sql = format!(
        "SELECT mem_id FROM {FTS_TABLE} WHERE {FTS_TABLE} MATCH ?1 ORDER BY rank ASC, mem_id ASC"
    );
    let mut stmt = db.conn().prepare(&sql)?;
    let rows = stmt.query_map(params![fts_phrase(q)], |r| r.get::<_, String>(0))?;
    let mut out = Vec::new();
    for row in rows {
        out.push(row?);
    }
    Ok(out)
}

/// 忘记一条记忆（软删除：置 `deleted_at` 并从 FTS 索引移除）。返回是否命中。
pub fn forget(db: &Db, id: &str, now: i64) -> V2Result<bool> {
    let id = id.trim();
    if id.is_empty() {
        return Err(V2Error::Config(
            "忘记记忆需要 id（先用 list/search 查 id）".into(),
        ));
    }
    let changed = db.conn().execute(
        "UPDATE memories SET deleted_at = ?2, updated_at = ?2
         WHERE id = ?1 AND deleted_at IS NULL",
        params![id, now],
    )?;
    Ok(changed > 0)
}

/// 按 `(bot_id, layer, key)` 忘记（返回影响行数；通常 0 或 1）。
pub fn forget_by_key(db: &Db, bot_id: &str, layer: &str, key: &str, now: i64) -> V2Result<usize> {
    let bot_id = normalize_bot(bot_id)?;
    let layer = normalize_layer(layer)?;
    let key = normalize_key(key)?;
    if key.is_empty() {
        return Err(V2Error::Config(
            "按 key 忘记需要非空 key（无 key 的记忆请用 id 忘记）".into(),
        ));
    }
    Ok(db.conn().execute(
        "UPDATE memories SET deleted_at = ?4, updated_at = ?4
         WHERE bot_id = ?1 AND layer = ?2 AND key = ?3 AND deleted_at IS NULL",
        params![bot_id, layer, key, now],
    )?)
}

/// 记忆层诊断：FTS 虚表是否存在、索引行数、活/删行数、`integrity_check`。
pub fn diagnose(db: &Db) -> V2Result<MemoryDiagnostics> {
    let conn = db.conn();
    let fts_present: bool = conn.query_row(
        "SELECT COUNT(*) FROM sqlite_master
         WHERE type = 'table' AND name = ?1 AND lower(sql) LIKE '%using fts5%'",
        params![FTS_TABLE],
        |r| r.get::<_, i64>(0),
    )? > 0;
    let fts_rows: i64 = if fts_present {
        conn.query_row(&format!("SELECT COUNT(*) FROM {FTS_TABLE}"), [], |r| {
            r.get(0)
        })?
    } else {
        0
    };
    let live_rows: i64 = conn.query_row(
        "SELECT COUNT(*) FROM memories WHERE deleted_at IS NULL",
        [],
        |r| r.get(0),
    )?;
    let deleted_rows: i64 = conn.query_row(
        "SELECT COUNT(*) FROM memories WHERE deleted_at IS NOT NULL",
        [],
        |r| r.get(0),
    )?;
    let integrity_message: String =
        conn.query_row("PRAGMA integrity_check", [], |r| r.get::<_, String>(0))?;
    Ok(MemoryDiagnostics {
        fts_present,
        fts_rows,
        live_rows,
        deleted_rows,
        integrity_ok: integrity_message == "ok",
        integrity_message,
    })
}

/// 检索词 → FTS5 短语字面量（`"` 双写转义），保证任意用户输入都不会被当成 FTS 语法。
fn fts_phrase(query: &str) -> String {
    format!("\"{}\"", query.replace('"', "\"\""))
}

/// LIKE 模式转义：`\`、`%`、`_` 前置反斜杠（配合 `ESCAPE '\'`）。
fn escape_like(query: &str) -> String {
    let mut out = String::with_capacity(query.len());
    for ch in query.chars() {
        if matches!(ch, '\\' | '%' | '_') {
            out.push('\\');
        }
        out.push(ch);
    }
    out
}

fn char_lower(c: char) -> char {
    c.to_ascii_lowercase()
}

/// 内容片段：以首个命中为中心取 `width` 字符窗口（ASCII 大小写不敏感），两端截断处加 `…`。
/// R8：活记忆按层统计（`--v2-memory stats` 与 `--v2-status` 记忆摘要用；不含正文）。
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct MemoryLayerStats {
    pub profile: i64,
    pub projects: i64,
    pub episodic: i64,
    pub total: i64,
    /// 活记忆正文字符数合计（SQLite `LENGTH(content)`，按字符计）。
    pub total_chars: i64,
}

pub fn layer_stats(db: &Db) -> V2Result<MemoryLayerStats> {
    let mut stats = MemoryLayerStats::default();
    let mut stmt = db.conn().prepare(
        "SELECT layer, COUNT(*), COALESCE(SUM(LENGTH(content)), 0) FROM memories
         WHERE deleted_at IS NULL GROUP BY layer",
    )?;
    let rows = stmt.query_map([], |r| {
        Ok((
            r.get::<_, String>(0)?,
            r.get::<_, i64>(1)?,
            r.get::<_, i64>(2)?,
        ))
    })?;
    for row in rows {
        let (layer, count, chars) = row?;
        match layer.as_str() {
            "profile" => stats.profile = count,
            "projects" => stats.projects = count,
            "episodic" => stats.episodic = count,
            _ => {}
        }
        stats.total += count;
        stats.total_chars += chars;
    }
    Ok(stats)
}

pub fn snippet(content: &str, needle: &str, width: usize) -> String {
    let chars: Vec<char> = content.chars().collect();
    let needle_chars: Vec<char> = needle.trim().chars().collect();
    let mut hit: Option<usize> = None;
    if !needle_chars.is_empty() && needle_chars.len() <= chars.len() {
        for start in 0..=(chars.len() - needle_chars.len()) {
            let matched = chars[start..start + needle_chars.len()]
                .iter()
                .zip(needle_chars.iter())
                .all(|(a, b)| char_lower(*a) == char_lower(*b));
            if matched {
                hit = Some(start);
                break;
            }
        }
    }
    let center = hit.unwrap_or(0);
    let half = width.max(1);
    let start = center.saturating_sub(half);
    let end = (center + needle_chars.len().max(1) + half).min(chars.len());
    let mut out = String::new();
    if start > 0 {
        out.push('…');
    }
    out.extend(chars[start..end].iter());
    if end < chars.len() {
        out.push('…');
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::v2bot::db::Db;

    #[test]
    fn layers_and_validation_messages_are_chinese() {
        assert_eq!(normalize_layer("profile").unwrap(), "profile");
        assert_eq!(normalize_layer("  PROJECTS ").unwrap(), "projects");
        assert_eq!(normalize_layer("Episodic").unwrap(), "episodic");
        let err = normalize_layer("facts").unwrap_err().to_string();
        assert!(err.contains("记忆层非法"), "{err}");
        assert!(err.contains("profile|projects|episodic"), "{err}");

        assert!(normalize_bot("  ")
            .unwrap_err()
            .to_string()
            .contains("bot id"));
        assert!(normalize_key(&"k".repeat(MAX_KEY_CHARS + 1))
            .unwrap_err()
            .to_string()
            .contains("key 过长"));
        assert!(normalize_content("   ")
            .unwrap_err()
            .to_string()
            .contains("内容不能为空"));
        assert!(normalize_content(&"字".repeat(MAX_CONTENT_CHARS + 1))
            .unwrap_err()
            .to_string()
            .contains("内容过长"));
        assert_eq!(normalize_source("  "), "api");
        assert_eq!(normalize_source(" cli "), "cli");
        assert_eq!(normalize_limit(0), 50);
        assert_eq!(normalize_limit(MAX_LIMIT + 10), MAX_LIMIT as i64);
    }

    #[test]
    fn fts_phrase_and_like_escaping() {
        assert_eq!(fts_phrase("长期 记忆"), "\"长期 记忆\"");
        assert_eq!(fts_phrase("say \"hi\""), "\"say \"\"hi\"\"\"");
        assert_eq!(escape_like("100%_a\\b"), "100\\%\\_a\\\\b");
    }

    #[test]
    fn snippet_centers_on_hit_and_marks_truncation() {
        let content = "长期记忆存储层用 kubernetes 部署，检索走 fts5 虚表";
        let snip = snippet(content, "KUBERNETES", 12);
        assert!(snip.contains("kubernetes"), "{snip}");
        assert!(snip.starts_with('…') || snip.ends_with('…'), "{snip}");
        // 无命中：从头截取并加尾省略号。
        let head = snippet(content, "不存在", 4);
        assert!(head.starts_with('长'), "{head}");
        assert!(head.ends_with('…'), "{head}");
        // 全量窗口：不加省略号。
        assert_eq!(snippet("短内容", "", 50), "短内容");
    }

    #[test]
    fn new_ids_are_unique_within_same_second() {
        let a = new_id(1_700_000_000);
        let b = new_id(1_700_000_000);
        assert_ne!(a, b);
        assert!(a.starts_with("mem-1700000000-"), "{a}");
    }

    #[test]
    fn filter_constructors_trim_and_drop_empty() {
        assert_eq!(MemoryFilter::bot(" b1 ").bot_id.as_deref(), Some("b1"));
        assert_eq!(
            MemoryFilter::layer(" profile ").layer.as_deref(),
            Some("profile")
        );
        assert_eq!(MemoryFilter::new(Some("  "), Some("")).bot_id, None);
        assert_eq!(MemoryFilter::new(None, None), MemoryFilter::default());
        let err = filter_parts(&MemoryFilter::layer("facts"))
            .unwrap_err()
            .to_string();
        assert!(err.contains("记忆层非法"), "{err}");
    }

    #[test]
    fn add_and_search_work_on_memory_db() {
        let db = Db::open_in_memory().expect("open db");
        let row = add(
            &db,
            &NewMemory::new("bot-x", "profile", "identity", "Alice 用中文交流"),
            10,
        )
        .expect("add");
        assert_eq!(row.bot_id, "bot-x");
        assert_eq!(row.source, "api");
        assert_eq!(row.provenance, "");
        let hits = search(&db, &MemoryFilter::bot("bot-x"), "中文", 10).expect("search");
        assert_eq!(hits.len(), 1);
        assert_eq!(hits[0].id, row.id);
        let json = hits[0].to_json();
        assert_eq!(json["botId"], "bot-x");
        assert_eq!(json["layer"], "profile");
        assert!(json["deletedAt"].is_null());
        assert!(snippet(&row.content, "alice", 6).contains("Alice"));
    }

    #[test]
    fn get_and_forget_edge_cases() {
        let db = Db::open_in_memory().expect("open db");
        assert!(get(&db, "  ").unwrap().is_none());
        assert!(forget(&db, "  ", 1).is_err());
        let row = add(&db, &NewMemory::new("b", "episodic", "", "x"), 5).expect("add");
        assert!(forget(&db, &row.id, 6).unwrap());
        assert!(get(&db, &row.id).unwrap().is_none());
        assert!(forget_by_key(&db, "b", "episodic", "", 7).is_err());
    }
}
