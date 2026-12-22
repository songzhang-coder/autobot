//! 本地 SQLite（`rusqlite` + bundled）：表结构、DAO、幂等与重启恢复。
//!
//! M1 只写本地库，不上报网关；`outbox` 是离线发件箱，M3 起由同步层消费。

use rusqlite::{
    params, Connection, OpenFlags, OptionalExtension, Transaction, TransactionBehavior,
};
use serde_json::Value;

use super::{V2Error, V2Result};

pub const SCHEMA_VERSION: i64 = 12;

pub const SCHEMA_SQL: &str = r#"
CREATE TABLE IF NOT EXISTS meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

-- bot 本地副本（M1 手工/配置写入；M3 起由网关下发覆盖）
CREATE TABLE IF NOT EXISTS bots (
  bot_id           TEXT PRIMARY KEY,
  name             TEXT NOT NULL DEFAULT '',
  enabled          INTEGER NOT NULL DEFAULT 1,
  wake_text        TEXT NOT NULL DEFAULT '',
  wake_cron        TEXT NOT NULL DEFAULT '',
  next_wake_at     INTEGER,
  model            TEXT NOT NULL DEFAULT '',
  config_version   INTEGER NOT NULL DEFAULT 0,
  updated_at       INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
  session_id  TEXT PRIMARY KEY,
  bot_id      TEXT NOT NULL REFERENCES bots(bot_id) ON DELETE CASCADE,
  title       TEXT NOT NULL DEFAULT '',
  kind        TEXT NOT NULL DEFAULT 'bot',
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS messages (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id   TEXT NOT NULL REFERENCES sessions(session_id) ON DELETE CASCADE,
  role         TEXT NOT NULL,
  content      TEXT NOT NULL DEFAULT '',
  tool_calls   TEXT,
  tool_call_id TEXT,
  wake_id      TEXT,
  created_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_session ON messages(session_id, id);

-- 每次唤醒一行：幂等（同一 wake_id 只跑一次）与重启恢复
CREATE TABLE IF NOT EXISTS wake_runs (
  wake_id       TEXT PRIMARY KEY,
  bot_id        TEXT NOT NULL,
  session_id    TEXT NOT NULL,
  trigger       TEXT NOT NULL,
  scheduled_at  INTEGER NOT NULL,
  started_at    INTEGER NOT NULL,
  finished_at   INTEGER,
  status        TEXT NOT NULL DEFAULT 'running'
);

-- 离线发件箱（M1 只写不送；M3 起由网关同步上报）
CREATE TABLE IF NOT EXISTS outbox (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id    TEXT NOT NULL UNIQUE,
  type        TEXT NOT NULL,
  bot_id      TEXT NOT NULL,
  session_id  TEXT NOT NULL,
  payload     TEXT NOT NULL,
  status      TEXT NOT NULL DEFAULT 'pending',
  created_at  INTEGER NOT NULL,
  sent_at     INTEGER
);
CREATE INDEX IF NOT EXISTS idx_outbox_status ON outbox(status, id);
"#;

/// M2.1：schema v1 → v2，只加 `bots.source`（local | gateway）。
pub const MIGRATION_V2_SQL: &str = r#"
ALTER TABLE bots ADD COLUMN source TEXT NOT NULL DEFAULT 'local';
"#;

/// M2.2：schema v2 → v3，睡眠/失败重试字段与 wake_runs 的 attempt/last_error，加 due/retry 索引。
pub const MIGRATION_V3_SQL: &str = r#"
ALTER TABLE bots ADD COLUMN sleep_until INTEGER;
ALTER TABLE bots ADD COLUMN sleep_text TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN next_retry_at INTEGER;
ALTER TABLE bots ADD COLUMN retry_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE bots ADD COLUMN last_wake_at INTEGER;
ALTER TABLE wake_runs ADD COLUMN attempt INTEGER NOT NULL DEFAULT 1;
ALTER TABLE wake_runs ADD COLUMN last_error TEXT;
CREATE INDEX IF NOT EXISTS idx_bots_due ON bots(enabled, next_wake_at);
CREATE INDEX IF NOT EXISTS idx_bots_retry ON bots(enabled, next_retry_at);
"#;

/// M2.3：schema v3 → v4，outbox 增加投递尝试/退避/错误摘要，加到期索引。
///
/// 旧行按默认值 `attempts=0`、`next_attempt_at=NULL`、`last_error=NULL` 保留，`status` 不变。
pub const MIGRATION_V4_SQL: &str = r#"
ALTER TABLE outbox ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE outbox ADD COLUMN next_attempt_at INTEGER;
ALTER TABLE outbox ADD COLUMN last_error TEXT;
CREATE INDEX IF NOT EXISTS idx_outbox_due ON outbox(status, next_attempt_at, id);
"#;

/// M2.5：schema v4 → v5，会话标题来源/最近轮次时间、消息字符数与按 bot 的会话索引。
///
/// 迁移时用 SQLite `length()` 回填旧行 `messages.char_count = length(content)`；
/// 查询侧对仍为 0 的旧行继续回退 `content` 字符数。
pub const MIGRATION_V5_SQL: &str = r#"
ALTER TABLE sessions ADD COLUMN title_source TEXT NOT NULL DEFAULT 'fallback';
ALTER TABLE sessions ADD COLUMN last_turn_at INTEGER;
ALTER TABLE messages ADD COLUMN char_count INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_sessions_bot ON sessions(bot_id, updated_at DESC);
UPDATE messages SET char_count = length(content);
"#;

/// M3.3 + M3.4 合并：schema v5 → v6。
///
/// - M3.3：`bots` 增加网关归属与租约列（`owner_node_id` / `lease_expires_at` / `lease_sec`），
///   旧行按默认值 `owner_node_id=''`、`lease_expires_at=NULL`、`lease_sec=0` 保留；
/// - M3.4：新建 `providers` 表（本地只存 `nv1:` 密文与非敏感元数据，M3.4 启用读写）。
///   M3.5 才升 v7。
pub const MIGRATION_V6_SQL: &str = r#"
ALTER TABLE bots ADD COLUMN owner_node_id TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN lease_expires_at INTEGER;
ALTER TABLE bots ADD COLUMN lease_sec INTEGER NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS providers (
  provider_id      TEXT PRIMARY KEY,
  protocol         TEXT NOT NULL DEFAULT '',
  base_url         TEXT NOT NULL DEFAULT '',
  model            TEXT NOT NULL DEFAULT '',
  sealed_api_key   TEXT NOT NULL DEFAULT '',
  sealed_auth_token TEXT NOT NULL DEFAULT '',
  key_version      INTEGER NOT NULL DEFAULT 0,
  config_version   INTEGER NOT NULL DEFAULT 0,
  enabled          INTEGER NOT NULL DEFAULT 1,
  updated_at       INTEGER NOT NULL
);
"#;

/// M3.5：schema v6 → v7，新增 prompt 幂等去重表与节点同步游标表。
///
/// - `processed_prompts`：按 `idempotency_key` 去重 `turn.prompt`（保留期由 `prune_processed_prompts` 清理）；
/// - `node_cursor`：按 bot 记录最近被网关 ack 的本地 outbox 行 id（重连 hello `resumeCursor` 与 sync.push 游标）。
pub const MIGRATION_V7_SQL: &str = r#"
CREATE TABLE IF NOT EXISTS processed_prompts (
  idempotency_key TEXT PRIMARY KEY,
  bot_id          TEXT NOT NULL,
  created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_processed_prompts_created ON processed_prompts(created_at);
CREATE TABLE IF NOT EXISTS node_cursor (
  bot_id        TEXT PRIMARY KEY,
  last_sent_id  INTEGER NOT NULL DEFAULT 0,
  updated_at    INTEGER NOT NULL
);
"#;

/// M4.5：schema v7 → v8，新增网关历史同步表与消息事件去重，prompt 状态跟踪。
///
/// - `messages.event_id`：由 `sync.pull` 恢复的消息记录网关事件 id；本地产生消息保持 `''`；
///   部分唯一索引 `(session_id, event_id) WHERE event_id <> ''` 保证重复拉取幂等；
/// - `synced_events`：按 `(bot_id, event_id)` 记录已应用的网关 `turn.event`（跳过自身 outbox 判定）；
/// - `synced_cursor`：按 bot 记录已应用的网关 `botSeq` 游标（单调递增）；
/// - `processed_prompts.status`/`run_id`：`running` 的 prompt 在 runtime 重启时置 failed 并经 outbox
///   补发 terminal `{status:"failed",reason:"interrupted"}`；迁移时旧行为 `'done'`。
pub const MIGRATION_V8_SQL: &str = r#"
ALTER TABLE messages ADD COLUMN event_id TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_messages_session_event
  ON messages(session_id, event_id) WHERE event_id <> '';
CREATE TABLE IF NOT EXISTS synced_events (
  bot_id     TEXT NOT NULL,
  event_id   TEXT NOT NULL,
  bot_seq    INTEGER NOT NULL DEFAULT 0,
  applied_at INTEGER NOT NULL,
  PRIMARY KEY (bot_id, event_id)
);
CREATE INDEX IF NOT EXISTS idx_synced_events_bot ON synced_events(bot_id, bot_seq);
CREATE TABLE IF NOT EXISTS synced_cursor (
  bot_id     TEXT PRIMARY KEY,
  cursor     INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL
);
ALTER TABLE processed_prompts ADD COLUMN status TEXT NOT NULL DEFAULT 'done';
ALTER TABLE processed_prompts ADD COLUMN run_id TEXT NOT NULL DEFAULT '';
"#;

/// 按版本顺序执行的迁移表；新库执行 1+2+3+4+5+6+7+8，旧库只执行缺的版本。
/// M5.4 / S6：schema v8 → v9，`providers` 增加凭据轮转过渡期列。
///
/// - 旧行 `key_version_prev=0`、`prev_valid_until=NULL`（无过渡期，行为不变）；
/// - `key_rotated_at` / `key_expires_at` 为空表示「未轮转过 / 无到期时间」；
/// - 只加列，不改既有密文与配置版本语义。
pub const MIGRATION_V9_SQL: &str = r#"
ALTER TABLE providers ADD COLUMN sealed_api_key_prev TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN sealed_auth_token_prev TEXT NOT NULL DEFAULT '';
ALTER TABLE providers ADD COLUMN key_version_prev INTEGER NOT NULL DEFAULT 0;
ALTER TABLE providers ADD COLUMN prev_valid_until INTEGER;
ALTER TABLE providers ADD COLUMN key_rotated_at INTEGER;
ALTER TABLE providers ADD COLUMN key_expires_at INTEGER;
"#;

/// R6 / O3a：schema v9 → v10，新增三层记忆表与 FTS5 全文索引（含同步触发器）。
///
/// - `memories`：`layer` 只允许 `profile|projects|episodic`（CHECK 约束）；
///   `deleted_at` 非空表示已「忘记」（软删除，保留历史，不进检索/导出）；
/// - `idx_memories_live_key`：同一 `(bot_id, layer, key)` 只允许一条活记忆（`key=''` 不参与）；
/// - `memories_fts`：FTS5 虚表 `fts5(content, key, mem_id UNINDEXED, tokenize='trigram')`；
///   trigram 让 ≥3 字符的子串（含中文）可 `MATCH` 命中，1–2 字中文由 `memory::search` 的 LIKE 兜底；
/// - 触发器 `memories_fts_ai/_au/_ad` 保持索引同步：软删除（`deleted_at` 由 NULL 变非空）时从 FTS 移除；
/// - 只新增表/索引/触发器，不改既有表与数据；旧库迁移后原有 bots/sessions/messages 原样可读写。
pub const MIGRATION_V10_SQL: &str = r#"
CREATE TABLE IF NOT EXISTS memories (
  id          TEXT PRIMARY KEY,
  bot_id      TEXT NOT NULL,
  layer       TEXT NOT NULL CHECK (layer IN ('profile', 'projects', 'episodic')),
  key         TEXT NOT NULL DEFAULT '',
  content     TEXT NOT NULL,
  source      TEXT NOT NULL DEFAULT 'api',
  provenance  TEXT NOT NULL DEFAULT '',
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  deleted_at  INTEGER
);
CREATE INDEX IF NOT EXISTS idx_memories_bot_layer ON memories(bot_id, layer, updated_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_memories_live_key ON memories(bot_id, layer, key)
  WHERE deleted_at IS NULL AND key <> '';
CREATE VIRTUAL TABLE IF NOT EXISTS memories_fts USING fts5(
  content,
  key,
  mem_id UNINDEXED,
  tokenize = 'trigram'
);
CREATE TRIGGER IF NOT EXISTS memories_fts_ai AFTER INSERT ON memories BEGIN
  INSERT INTO memories_fts(rowid, content, key, mem_id)
  VALUES (new.rowid, new.content, new.key, new.id);
END;
CREATE TRIGGER IF NOT EXISTS memories_fts_au AFTER UPDATE ON memories BEGIN
  DELETE FROM memories_fts WHERE rowid = old.rowid;
  INSERT INTO memories_fts(rowid, content, key, mem_id)
  SELECT new.rowid, new.content, new.key, new.id WHERE new.deleted_at IS NULL;
END;
CREATE TRIGGER IF NOT EXISTS memories_fts_ad AFTER DELETE ON memories BEGIN
  DELETE FROM memories_fts WHERE rowid = old.rowid;
END;
"#;

/// O6a / R14：schema v10 → v11，新增本地 `llm_usage` 表（每次模型调用一行 token 用量与估算费用）。
///
/// - `est_cost_micro` 为 NULL 表示该行未配置价格（只统计 token，不估算费用）；
/// - 单位为 micro-USD（1e-6 USD）；索引支持按 bot + 时间窗口与全量时间窗口汇总。
pub const MIGRATION_V11_SQL: &str = r#"
CREATE TABLE IF NOT EXISTS llm_usage (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  bot_id         TEXT NOT NULL,
  provider_id    TEXT NOT NULL DEFAULT '',
  model          TEXT NOT NULL DEFAULT '',
  in_tokens      INTEGER NOT NULL DEFAULT 0,
  out_tokens     INTEGER NOT NULL DEFAULT 0,
  cached_tokens  INTEGER NOT NULL DEFAULT 0,
  est_cost_micro INTEGER,
  created_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_llm_usage_bot_time ON llm_usage(bot_id, created_at);
CREATE INDEX IF NOT EXISTS idx_llm_usage_time ON llm_usage(created_at);
"#;

/// M5.8 / R10（O4a）：事件唤醒与任务历史。
///
/// - `wake_runs` 增 `event_id`（事件来源幂等键）、`rerun_of`（重跑指向原 run）、`trigger_text`
///   （本次唤醒实际使用的文本，供历史展示与本地重跑；与 messages 一样属于本机数据，不写日志）。
/// - 新表 `wake_queue`：本地事件/手动唤醒队列（离线可用；`--v2-event` 与网关 `turn.prompt{trigger:"event"}` 落这里）。
/// - 新表 `bot_pauses`：`--v2-pause` / `--v2-resume` 的 bot 级暂停位（不占用 `enabled`，恢复后原调度保留）。
pub const MIGRATION_V12_SQL: &str = r#"
ALTER TABLE wake_runs ADD COLUMN event_id TEXT;
ALTER TABLE wake_runs ADD COLUMN rerun_of TEXT;
ALTER TABLE wake_runs ADD COLUMN trigger_text TEXT;
CREATE TABLE IF NOT EXISTS wake_queue (
  queue_id    TEXT PRIMARY KEY,
  bot_id      TEXT NOT NULL,
  trigger     TEXT NOT NULL,
  event_id    TEXT,
  text        TEXT NOT NULL DEFAULT '',
  status      TEXT NOT NULL DEFAULT 'pending',
  rerun_of    TEXT,
  created_at  INTEGER NOT NULL,
  consumed_at INTEGER
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_wake_queue_event
  ON wake_queue(bot_id, event_id) WHERE event_id IS NOT NULL AND event_id <> '';
CREATE INDEX IF NOT EXISTS idx_wake_queue_pending ON wake_queue(status, created_at);
CREATE TABLE IF NOT EXISTS bot_pauses (
  bot_id    TEXT PRIMARY KEY,
  paused_at INTEGER NOT NULL,
  reason    TEXT NOT NULL DEFAULT ''
);
"#;

pub const MIGRATIONS: &[(i64, &str)] = &[
    (1, SCHEMA_SQL),
    (2, MIGRATION_V2_SQL),
    (3, MIGRATION_V3_SQL),
    (4, MIGRATION_V4_SQL),
    (5, MIGRATION_V5_SQL),
    (6, MIGRATION_V6_SQL),
    (7, MIGRATION_V7_SQL),
    (8, MIGRATION_V8_SQL),
    (9, MIGRATION_V9_SQL),
    (10, MIGRATION_V10_SQL),
    (11, MIGRATION_V11_SQL),
    (12, MIGRATION_V12_SQL),
];

const BOT_COLUMNS: &str = "bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source, sleep_until, sleep_text, next_retry_at, retry_count, last_wake_at, owner_node_id, lease_expires_at, lease_sec";

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct BotRow {
    pub bot_id: String,
    pub name: String,
    pub enabled: bool,
    pub wake_text: String,
    pub wake_cron: String,
    pub next_wake_at: Option<i64>,
    pub model: String,
    pub config_version: i64,
    pub updated_at: i64,
    /// 本地配置来源：`local`（本地配置同步）或 `gateway`（M3 起网关下发）。
    pub source: String,
    /// 睡眠到期（UTC epoch 秒）；到期优先于 cron/一次性计划。
    pub sleep_until: Option<i64>,
    /// 睡眠唤醒文本（空则回退 `wake_text`）。
    pub sleep_text: String,
    /// 失败后的下次重试时刻（与 `next_wake_at` 分开保存）。
    pub next_retry_at: Option<i64>,
    /// 已安排的失败重试次数（0 表示无重试）。
    pub retry_count: i64,
    /// 最近一次唤醒开始时间（成功/失败都记录）。
    pub last_wake_at: Option<i64>,
    /// 网关归属节点（M3.3；仅 `source='gateway'` 有值）。
    pub owner_node_id: String,
    /// 网关租约到期（UTC epoch 秒）；过期后暂停 gateway bot 调度。
    pub lease_expires_at: Option<i64>,
    /// 网关下发的租约时长（秒，默认 0 表示未设置）。
    pub lease_sec: i64,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WakeRunRow {
    pub wake_id: String,
    pub bot_id: String,
    pub session_id: String,
    pub trigger: String,
    pub scheduled_at: i64,
    pub started_at: i64,
    pub finished_at: Option<i64>,
    pub status: String,
    pub attempt: i64,
    pub last_error: Option<String>,
    /// 事件来源幂等键（`trigger='event'` 时非空）。
    pub event_id: Option<String>,
    /// 重跑来源 run 的 wake_id（`--v2-rerun` 产生）。
    pub rerun_of: Option<String>,
    /// 本次唤醒实际使用的文本（历史展示与本地重跑用，不写日志）。
    pub trigger_text: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WakeQueueRow {
    pub queue_id: String,
    pub bot_id: String,
    pub trigger: String,
    pub event_id: Option<String>,
    pub text: String,
    pub status: String,
    pub rerun_of: Option<String>,
    pub created_at: i64,
    pub consumed_at: Option<i64>,
}

fn map_wake_queue(r: &rusqlite::Row<'_>) -> rusqlite::Result<WakeQueueRow> {
    Ok(WakeQueueRow {
        queue_id: r.get(0)?,
        bot_id: r.get(1)?,
        trigger: r.get(2)?,
        event_id: r.get(3)?,
        text: r.get(4)?,
        status: r.get(5)?,
        rerun_of: r.get(6)?,
        created_at: r.get(7)?,
        consumed_at: r.get(8)?,
    })
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct OutboxRow {
    pub id: i64,
    pub event_id: String,
    pub event_type: String,
    pub bot_id: String,
    pub session_id: String,
    pub payload: String,
    pub status: String,
    /// 已尝试投递次数（`pending` 重试与 `sent`/`failed` 终态都保留）。
    pub attempts: i64,
    /// 下次可投递时刻（仅 `pending` 退避期间有值）。
    pub next_attempt_at: Option<i64>,
    /// 最近一次失败摘要（截断，不含密钥）。
    pub last_error: Option<String>,
    pub created_at: i64,
    pub sent_at: Option<i64>,
}

const OUTBOX_COLUMNS: &str =
    "id, event_id, type, bot_id, session_id, payload, status, attempts, next_attempt_at, last_error, created_at, sent_at";

fn map_outbox_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<OutboxRow> {
    Ok(OutboxRow {
        id: r.get(0)?,
        event_id: r.get(1)?,
        event_type: r.get(2)?,
        bot_id: r.get(3)?,
        session_id: r.get(4)?,
        payload: r.get(5)?,
        status: r.get(6)?,
        attempts: r.get(7)?,
        next_attempt_at: r.get(8)?,
        last_error: r.get(9)?,
        created_at: r.get(10)?,
        sent_at: r.get(11)?,
    })
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct MessageRow {
    pub id: i64,
    pub role: String,
    pub content: String,
    pub tool_calls: Option<String>,
    pub tool_call_id: Option<String>,
    /// 写入时的字符数（content + tool_calls JSON）；旧行迁移回填，仍为 0 时查询回退 content 字符数。
    pub char_count: i64,
}

/// 会话行（M2.5）：标题来源、最近一轮时间与消息条数（供 `--v2-sessions` 展示）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SessionRow {
    pub session_id: String,
    pub bot_id: String,
    pub title: String,
    pub title_source: String,
    pub kind: String,
    pub created_at: i64,
    pub updated_at: i64,
    pub last_turn_at: Option<i64>,
    pub message_count: i64,
}

pub struct Db {
    conn: Connection,
    path: String,
}

impl Db {
    pub fn open(path: &str) -> V2Result<Self> {
        if let Some(parent) = std::path::Path::new(path).parent() {
            if !parent.as_os_str().is_empty() {
                std::fs::create_dir_all(parent)?;
            }
        }
        let conn = Connection::open(path)?;
        Self::init(conn, path.to_string())
    }

    pub fn open_in_memory() -> V2Result<Self> {
        let conn = Connection::open_in_memory()?;
        Self::init(conn, ":memory:".to_string())
    }

    /// 只读打开（M2.6）：`SQLITE_OPEN_READ_ONLY`，不建库、不建目录、不跑迁移、不取排他锁。
    ///
    /// 供 `--v2-status` / `--v2-doctor` 在 daemon 运行时读取（WAL 下与写连接并发安全）。
    pub fn open_readonly(path: &str) -> V2Result<Self> {
        let conn = Connection::open_with_flags(
            path,
            OpenFlags::SQLITE_OPEN_READ_ONLY | OpenFlags::SQLITE_OPEN_NO_MUTEX,
        )?;
        conn.busy_timeout(std::time::Duration::from_millis(5000))?;
        conn.execute_batch("PRAGMA query_only = ON;")?;
        Ok(Self {
            conn,
            path: path.to_string(),
        })
    }

    fn init(conn: Connection, path: String) -> V2Result<Self> {
        conn.execute_batch("PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;")?;
        if path != ":memory:" {
            // WAL 只对文件库有意义；内存库返回 "memory"。
            let _mode: String = conn.query_row("PRAGMA journal_mode = WAL", [], |r| r.get(0))?;
        }
        apply_migrations(&conn)?;
        Ok(Self { conn, path })
    }

    pub fn path(&self) -> &str {
        &self.path
    }

    pub fn schema_version(&self) -> V2Result<i64> {
        Ok(self
            .conn
            .query_row("PRAGMA user_version", [], |r| r.get::<_, i64>(0))?)
    }

    pub fn journal_mode(&self) -> V2Result<String> {
        Ok(self
            .conn
            .query_row("PRAGMA journal_mode", [], |r| r.get::<_, String>(0))?)
    }

    /// 内部只读连接访问（M3.4：`provider_store` 读写 `providers` 表）。
    pub(crate) fn conn(&self) -> &Connection {
        &self.conn
    }

    /// M3.4：列出本地 `providers` 表 id（按 provider_id 升序；只返回 id，不含密文/凭据）。
    pub fn provider_ids(&self, only_enabled: bool) -> V2Result<Vec<String>> {
        let sql = if only_enabled {
            "SELECT provider_id FROM providers WHERE enabled = 1 ORDER BY provider_id ASC"
        } else {
            "SELECT provider_id FROM providers ORDER BY provider_id ASC"
        };
        let mut stmt = self.conn.prepare(sql)?;
        let rows = stmt.query_map([], |r| r.get::<_, String>(0))?;
        let mut out = Vec::new();
        for row in rows {
            out.push(row?);
        }
        Ok(out)
    }

    /// M3.5：登记已处理的 prompt 幂等键（INSERT OR IGNORE）；首次登记返回 true，重复返回 false。
    pub fn mark_prompt_processed(&self, key: &str, bot_id: &str, now: i64) -> V2Result<bool> {
        let changed = self.conn.execute(
            "INSERT OR IGNORE INTO processed_prompts (idempotency_key, bot_id, created_at)
             VALUES (?1, ?2, ?3)",
            params![key, bot_id, now],
        )?;
        Ok(changed > 0)
    }

    /// M4.5：标记 prompt 正在执行（`status='running'`，记录 runId），供重启后恢复为 interrupted。
    pub fn set_prompt_run_id(&self, key: &str, run_id: &str, _now: i64) -> V2Result<usize> {
        Ok(self.conn.execute(
            "UPDATE processed_prompts SET status = 'running', run_id = ?2
             WHERE idempotency_key = ?1",
            params![key, run_id],
        )?)
    }

    /// M4.5：更新 prompt 状态（`done`/`failed`），返回影响行数。
    pub fn set_prompt_status(&self, key: &str, status: &str) -> V2Result<usize> {
        Ok(self.conn.execute(
            "UPDATE processed_prompts SET status = ?2 WHERE idempotency_key = ?1",
            params![key, status],
        )?)
    }

    /// M4.5：读取 prompt 状态（不存在返回空串）。
    pub fn prompt_status(&self, key: &str) -> V2Result<String> {
        Ok(self
            .conn
            .query_row(
                "SELECT status FROM processed_prompts WHERE idempotency_key = ?1",
                params![key],
                |r| r.get::<_, String>(0),
            )
            .optional()?
            .unwrap_or_default())
    }

    /// M4.5：列出仍为 `running` 的 prompt（key, bot_id, run_id）。
    pub fn running_prompts(&self) -> V2Result<Vec<(String, String, String)>> {
        let mut stmt = self.conn.prepare(
            "SELECT idempotency_key, bot_id, run_id FROM processed_prompts
             WHERE status = 'running' ORDER BY created_at ASC, idempotency_key ASC",
        )?;
        let rows = stmt
            .query_map([], |r| {
                Ok((
                    r.get::<_, String>(0)?,
                    r.get::<_, String>(1)?,
                    r.get::<_, String>(2)?,
                ))
            })?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 幂等键是否已处理。
    pub fn is_prompt_processed(&self, key: &str) -> V2Result<bool> {
        let n: i64 = self.conn.query_row(
            "SELECT COUNT(*) FROM processed_prompts WHERE idempotency_key = ?1",
            params![key],
            |r| r.get(0),
        )?;
        Ok(n > 0)
    }

    /// 清理早于 `before` 的 prompt 幂等记录（保留窗口由调用方按配置计算）。
    pub fn prune_processed_prompts(&self, before: i64) -> V2Result<usize> {
        Ok(self.conn.execute(
            "DELETE FROM processed_prompts WHERE created_at < ?1",
            params![before],
        )?)
    }

    /// 读取某 bot 的同步游标（最近被网关 ack 的 outbox 行 id；无记录为 0）。
    pub fn get_node_cursor(&self, bot_id: &str) -> V2Result<i64> {
        let value: Option<i64> = self
            .conn
            .query_row(
                "SELECT last_sent_id FROM node_cursor WHERE bot_id = ?1",
                params![bot_id],
                |r| r.get(0),
            )
            .optional()?;
        Ok(value.unwrap_or(0))
    }

    /// 单调推进某 bot 的同步游标（只增不减）。
    pub fn set_node_cursor(&self, bot_id: &str, last_sent_id: i64, now: i64) -> V2Result<()> {
        self.conn.execute(
            "INSERT INTO node_cursor (bot_id, last_sent_id, updated_at) VALUES (?1, ?2, ?3)
             ON CONFLICT(bot_id) DO UPDATE SET
               last_sent_id = MAX(node_cursor.last_sent_id, excluded.last_sent_id),
               updated_at = excluded.updated_at",
            params![bot_id, last_sent_id, now],
        )?;
        Ok(())
    }

    /// 最近推进过的游标（供 hello `resumeCursor{botId,lastAckedOutboxId}`）。
    pub fn latest_node_cursor(&self) -> V2Result<Option<(String, i64)>> {
        let row = self
            .conn
            .query_row(
                "SELECT bot_id, last_sent_id FROM node_cursor
                 WHERE last_sent_id > 0 ORDER BY last_sent_id DESC, updated_at DESC LIMIT 1",
                [],
                |r| Ok((r.get::<_, String>(0)?, r.get::<_, i64>(1)?)),
            )
            .optional()?;
        Ok(row)
    }

    /// M4.5：读取某 bot 的网关历史游标（已应用的网关 `botSeq`；无记录为 0）。
    pub fn synced_cursor(&self, bot_id: &str) -> V2Result<i64> {
        let value: Option<i64> = self
            .conn
            .query_row(
                "SELECT cursor FROM synced_cursor WHERE bot_id = ?1",
                params![bot_id],
                |r| r.get(0),
            )
            .optional()?;
        Ok(value.unwrap_or(0))
    }

    /// M4.5：单调推进网关历史游标（只增不减）。
    pub fn set_synced_cursor(&self, bot_id: &str, cursor: i64, now: i64) -> V2Result<()> {
        self.conn.execute(
            "INSERT INTO synced_cursor (bot_id, cursor, updated_at) VALUES (?1, ?2, ?3)
             ON CONFLICT(bot_id) DO UPDATE SET
               cursor = MAX(synced_cursor.cursor, excluded.cursor),
               updated_at = excluded.updated_at",
            params![bot_id, cursor.max(0), now],
        )?;
        Ok(())
    }

    /// M4.5：某 bot 已应用的网关事件数（供 e2e/诊断断言）。
    pub fn synced_event_count(&self, bot_id: &str) -> V2Result<i64> {
        Ok(self.conn.query_row(
            "SELECT COUNT(*) FROM synced_events WHERE bot_id = ?1",
            params![bot_id],
            |r| r.get(0),
        )?)
    }

    /// M4.5：记录已应用的网关事件（`INSERT OR IGNORE`）；首次应用返回 true。
    pub fn insert_synced_event(
        &self,
        bot_id: &str,
        event_id: &str,
        bot_seq: i64,
        now: i64,
    ) -> V2Result<bool> {
        let changed = self.conn.execute(
            "INSERT OR IGNORE INTO synced_events (bot_id, event_id, bot_seq, applied_at)
             VALUES (?1, ?2, ?3, ?4)",
            params![bot_id, event_id, bot_seq, now],
        )?;
        Ok(changed > 0)
    }

    /// M4.5：按网关事件 id 幂等插入恢复消息（重复 `(session_id, event_id)` 忽略）。
    pub fn insert_message_with_event(
        &self,
        session_id: &str,
        role: &str,
        content: &str,
        event_id: &str,
        now: i64,
    ) -> V2Result<bool> {
        let char_count = content.chars().count() as i64;
        let changed = self.conn.execute(
            "INSERT INTO messages (session_id, role, content, char_count, event_id, created_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6)
             ON CONFLICT(session_id, event_id) WHERE event_id <> '' DO NOTHING",
            params![session_id, role, content, char_count, event_id, now],
        )?;
        Ok(changed > 0)
    }

    /// M3.5：按事件类型取到期的 pending outbox 行（供 sync.push 上送 turn.event）。
    pub fn outbox_due_by_type(
        &self,
        event_type: &str,
        now: i64,
        limit: i64,
    ) -> V2Result<Vec<OutboxRow>> {
        let limit = limit.max(0);
        if limit == 0 {
            return Ok(Vec::new());
        }
        let mut stmt = self.conn.prepare(&format!(
            "SELECT {OUTBOX_COLUMNS} FROM outbox
             WHERE type = ?1 AND status = 'pending'
               AND (next_attempt_at IS NULL OR next_attempt_at <= ?2)
             ORDER BY id ASC LIMIT ?3"
        ))?;
        let rows = stmt
            .query_map(params![event_type, now, limit], map_outbox_row)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// M3.5：确保会话存在且归属该 bot（turn.prompt 显式带 sessionId 时使用）。
    pub fn ensure_session(
        &self,
        bot_id: &str,
        session_id: &str,
        title: &str,
        now: i64,
    ) -> V2Result<()> {
        if session_id.trim().is_empty() {
            return Err(V2Error::Db("session_id is empty".into()));
        }
        let owner: Option<String> = self
            .conn
            .query_row(
                "SELECT bot_id FROM sessions WHERE session_id = ?1",
                params![session_id],
                |r| r.get(0),
            )
            .optional()?;
        match owner {
            Some(existing) if existing != bot_id => Err(V2Error::Db(format!(
                "session {session_id} belongs to another bot"
            ))),
            Some(_) => Ok(()),
            None => {
                self.conn.execute(
                    "INSERT INTO sessions (session_id, bot_id, title, title_source, kind, created_at, updated_at, last_turn_at)
                     VALUES (?1, ?2, ?3, 'fallback', 'bot', ?4, ?4, ?4)",
                    params![session_id, bot_id, title, now],
                )?;
                Ok(())
            }
        }
    }

    pub fn upsert_bot(&self, bot: &BotRow) -> V2Result<()> {
        self.conn.execute(
            r#"INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source, sleep_until, sleep_text, next_retry_at, retry_count, last_wake_at, owner_node_id, lease_expires_at, lease_sec)
               VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18)
               ON CONFLICT(bot_id) DO UPDATE SET
                 name = excluded.name, enabled = excluded.enabled,
                 wake_text = excluded.wake_text, wake_cron = excluded.wake_cron,
                 next_wake_at = excluded.next_wake_at, model = excluded.model,
                 config_version = excluded.config_version, updated_at = excluded.updated_at,
                 source = excluded.source, sleep_until = excluded.sleep_until,
                 sleep_text = excluded.sleep_text, next_retry_at = excluded.next_retry_at,
                 retry_count = excluded.retry_count, last_wake_at = excluded.last_wake_at,
                 owner_node_id = excluded.owner_node_id,
                 lease_expires_at = excluded.lease_expires_at,
                 lease_sec = excluded.lease_sec"#,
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
                bot.sleep_until,
                bot.sleep_text,
                bot.next_retry_at,
                bot.retry_count,
                bot.last_wake_at,
                bot.owner_node_id,
                bot.lease_expires_at,
                bot.lease_sec,
            ],
        )?;
        Ok(())
    }

    pub fn get_bot(&self, bot_id: &str) -> V2Result<Option<BotRow>> {
        let mut stmt = self
            .conn
            .prepare(&format!("SELECT {BOT_COLUMNS} FROM bots WHERE bot_id = ?1"))?;
        let row = stmt.query_row(params![bot_id], map_bot).optional()?;
        Ok(row)
    }

    /// 到期 bot：睡眠到期，或重试到期，或（无待处理重试时）计划到期；仅 enabled=1。
    pub fn due_bots(&self, now: i64) -> V2Result<Vec<BotRow>> {
        let mut stmt = self.conn.prepare(&format!(
            "SELECT {BOT_COLUMNS}
             FROM bots
             WHERE enabled = 1 AND (
               (sleep_until IS NOT NULL AND sleep_until <= ?1)
               OR (next_retry_at IS NOT NULL AND next_retry_at <= ?1)
               OR (next_retry_at IS NULL AND next_wake_at IS NOT NULL AND next_wake_at <= ?1)
             )
             ORDER BY MIN(
               COALESCE(sleep_until, 9223372036854775807),
               COALESCE(next_retry_at, 9223372036854775807),
               COALESCE(next_wake_at, 9223372036854775807)
             ) ASC, bot_id ASC"
        ))?;
        let rows = stmt
            .query_map(params![now], map_bot)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 列出全部本地 bot（按 bot_id 升序），供引导/诊断使用。
    pub fn list_bots(&self) -> V2Result<Vec<BotRow>> {
        let mut stmt = self.conn.prepare(&format!(
            "SELECT {BOT_COLUMNS} FROM bots ORDER BY bot_id ASC"
        ))?;
        let rows = stmt
            .query_map([], map_bot)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 列出某节点名下的 gateway bot（M3.3 状态上报/续租使用），按 bot_id 升序。
    pub fn list_node_gateway_bots(&self, node_id: &str) -> V2Result<Vec<BotRow>> {
        let mut stmt = self.conn.prepare(&format!(
            "SELECT {BOT_COLUMNS} FROM bots WHERE source = 'gateway' AND owner_node_id = ?1 ORDER BY bot_id ASC"
        ))?;
        let rows = stmt
            .query_map(params![node_id], map_bot)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 心跳续租（M3.3）：把该节点名下仍未过期的 gateway bot 租约续到 `now + lease_sec`。
    ///
    /// 只续 `lease_expires_at > now - grace_sec` 的行：已离线超过租约（含宽限）的 bot
    /// 不会因本地乐观续租被错误复活，必须等网关重新下发 `bot.assign/config`。
    pub fn renew_node_leases(&self, node_id: &str, now: i64, grace_sec: i64) -> V2Result<usize> {
        let grace = grace_sec.max(0);
        let changed = self.conn.execute(
            "UPDATE bots
             SET lease_expires_at = ?2 + CASE WHEN lease_sec > 0 THEN lease_sec ELSE 90 END
             WHERE source = 'gateway' AND owner_node_id = ?1 AND enabled = 1
               AND lease_expires_at IS NOT NULL AND lease_expires_at > ?3",
            params![node_id, now, now.saturating_sub(grace)],
        )?;
        Ok(changed)
    }

    /// 是否有进行中的唤醒（`wake_runs.status='running'` 且未结束），供 `bot.state=running`。
    pub fn has_running_wake(&self, bot_id: &str) -> V2Result<bool> {
        let count: i64 = self.conn.query_row(
            "SELECT COUNT(*) FROM wake_runs WHERE bot_id = ?1 AND status = 'running' AND finished_at IS NULL",
            params![bot_id],
            |r| r.get(0),
        )?;
        Ok(count > 0)
    }

    pub fn set_meta(&self, key: &str, value: &str) -> V2Result<()> {
        self.conn.execute(
            "INSERT INTO meta (key, value) VALUES (?1, ?2)
             ON CONFLICT(key) DO UPDATE SET value = excluded.value",
            params![key, value],
        )?;
        Ok(())
    }

    pub fn meta_value(&self, key: &str) -> V2Result<Option<String>> {
        let mut stmt = self.conn.prepare("SELECT value FROM meta WHERE key = ?1")?;
        Ok(stmt
            .query_row(params![key], |r| r.get::<_, String>(0))
            .optional()?)
    }

    pub fn set_next_wake(&self, bot_id: &str, next: Option<i64>, now: i64) -> V2Result<()> {
        self.conn.execute(
            "UPDATE bots SET next_wake_at = ?2, updated_at = ?3 WHERE bot_id = ?1",
            params![bot_id, next, now],
        )?;
        Ok(())
    }

    /// 设置/清空睡眠状态；`sleep_until=None` 时同时清空 `sleep_text`。
    pub fn set_sleep(
        &self,
        bot_id: &str,
        sleep_until: Option<i64>,
        sleep_text: &str,
        now: i64,
    ) -> V2Result<()> {
        let text = if sleep_until.is_some() {
            sleep_text
        } else {
            ""
        };
        self.conn.execute(
            "UPDATE bots SET sleep_until = ?2, sleep_text = ?3, updated_at = ?4 WHERE bot_id = ?1",
            params![bot_id, sleep_until, text, now],
        )?;
        Ok(())
    }

    /// 设置/清空失败重试状态（`next_retry_at` 与 `retry_count` 一起更新）。
    pub fn set_retry_state(
        &self,
        bot_id: &str,
        next_retry_at: Option<i64>,
        retry_count: i64,
        now: i64,
    ) -> V2Result<()> {
        self.conn.execute(
            "UPDATE bots SET next_retry_at = ?2, retry_count = ?3, updated_at = ?4 WHERE bot_id = ?1",
            params![bot_id, next_retry_at, retry_count, now],
        )?;
        Ok(())
    }

    pub fn set_last_wake(&self, bot_id: &str, last_wake_at: Option<i64>, now: i64) -> V2Result<()> {
        self.conn.execute(
            "UPDATE bots SET last_wake_at = ?2, updated_at = ?3 WHERE bot_id = ?1",
            params![bot_id, last_wake_at, now],
        )?;
        Ok(())
    }

    /// 抢占一次唤醒；已跑过（主键冲突）返回 false。
    pub fn claim_wake(
        &self,
        wake_id: &str,
        bot_id: &str,
        session_id: &str,
        trigger: &str,
        scheduled_at: i64,
        now: i64,
    ) -> V2Result<bool> {
        self.claim_wake_attempt(
            wake_id,
            bot_id,
            session_id,
            trigger,
            scheduled_at,
            1,
            now,
            None,
            None,
            None,
        )
    }

    /// 同 `claim_wake`，同时记录这是第几次尝试（`wake_runs.attempt`）。
    #[allow(clippy::too_many_arguments)]
    pub fn claim_wake_attempt(
        &self,
        wake_id: &str,
        bot_id: &str,
        session_id: &str,
        trigger: &str,
        scheduled_at: i64,
        attempt: i64,
        now: i64,
        event_id: Option<&str>,
        rerun_of: Option<&str>,
        trigger_text: Option<&str>,
    ) -> V2Result<bool> {
        let changed = self.conn.execute(
            "INSERT OR IGNORE INTO wake_runs
               (wake_id, bot_id, session_id, trigger, scheduled_at, started_at, status, attempt, event_id, rerun_of, trigger_text)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, 'running', ?7, ?8, ?9, ?10)",
            params![
                wake_id,
                bot_id,
                session_id,
                trigger,
                scheduled_at,
                now,
                attempt,
                event_id,
                rerun_of,
                trigger_text
            ],
        )?;
        Ok(changed > 0)
    }

    pub fn finish_wake(&self, wake_id: &str, status: &str, now: i64) -> V2Result<()> {
        self.finish_wake_with_error(wake_id, status, None, now)
    }

    /// 结束唤醒并记录（截断后的）错误摘要；成功时传 `None`。
    pub fn finish_wake_with_error(
        &self,
        wake_id: &str,
        status: &str,
        last_error: Option<&str>,
        now: i64,
    ) -> V2Result<()> {
        self.conn.execute(
            "UPDATE wake_runs SET status = ?2, finished_at = ?3, last_error = ?4 WHERE wake_id = ?1",
            params![wake_id, status, now, last_error],
        )?;
        Ok(())
    }

    /// 启动时把崩溃残留的 running 行标 failed 并写 outbox 告警；返回处理条数。
    pub fn recover_orphan_runs(&self, now: i64) -> V2Result<usize> {
        let mut stmt = self.conn.prepare(
            "SELECT wake_id, bot_id, session_id FROM wake_runs WHERE status = 'running' AND finished_at IS NULL",
        )?;
        let orphans: Vec<(String, String, String)> = stmt
            .query_map([], |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)))?
            .collect::<Result<Vec<_>, _>>()?;
        drop(stmt);
        for (wake_id, bot_id, session_id) in &orphans {
            self.conn.execute(
                "UPDATE wake_runs SET status = 'failed', finished_at = ?2, last_error = 'orphan_run' WHERE wake_id = ?1",
                params![wake_id, now],
            )?;
            let payload = serde_json::json!({
                "status": "failed",
                "reason": "orphan_run",
                "wakeId": wake_id,
            });
            self.insert_outbox(
                &format!("orphan:{wake_id}"),
                "turn.terminal",
                bot_id,
                session_id,
                &payload,
                now,
            )?;
        }
        Ok(orphans.len())
    }

    pub fn get_wake_run(&self, wake_id: &str) -> V2Result<Option<WakeRunRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT wake_id, bot_id, session_id, trigger, scheduled_at, started_at, finished_at, status, attempt, last_error, event_id, rerun_of, trigger_text
             FROM wake_runs WHERE wake_id = ?1",
        )?;
        Ok(stmt.query_row(params![wake_id], map_wake_run).optional()?)
    }

    /// 列出某个 bot 的唤醒记录（按开始时间、插入顺序升序）。
    pub fn list_wake_runs(&self, bot_id: &str) -> V2Result<Vec<WakeRunRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT wake_id, bot_id, session_id, trigger, scheduled_at, started_at, finished_at, status, attempt, last_error, event_id, rerun_of, trigger_text
             FROM wake_runs WHERE bot_id = ?1 ORDER BY started_at ASC, rowid ASC",
        )?;
        let rows = stmt
            .query_map(params![bot_id], map_wake_run)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 最近的唤醒记录（M2.6）：按 `started_at` 降序、同秒按写入顺序降序，最多 `limit` 条。
    pub fn latest_wake_runs(&self, limit: usize) -> V2Result<Vec<WakeRunRow>> {
        let limit = limit.clamp(1, 1000) as i64;
        let mut stmt = self.conn.prepare(
            "SELECT wake_id, bot_id, session_id, trigger, scheduled_at, started_at, finished_at, status, attempt, last_error, event_id, rerun_of, trigger_text
             FROM wake_runs ORDER BY started_at DESC, rowid DESC LIMIT ?1",
        )?;
        let rows = stmt
            .query_map(params![limit], map_wake_run)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 事件/手动唤醒入队（本地离线可用）；同 `(bot_id,event_id)` 已存在时返回 false（幂等）。
    pub fn enqueue_wake(
        &self,
        queue_id: &str,
        bot_id: &str,
        trigger: &str,
        event_id: Option<&str>,
        text: &str,
        rerun_of: Option<&str>,
        now: i64,
    ) -> V2Result<bool> {
        let changed = self.conn.execute(
            "INSERT OR IGNORE INTO wake_queue
               (queue_id, bot_id, trigger, event_id, text, status, rerun_of, created_at)
             VALUES (?1, ?2, ?3, ?4, ?5, 'pending', ?6, ?7)",
            params![queue_id, bot_id, trigger, event_id, text, rerun_of, now],
        )?;
        Ok(changed > 0)
    }

    /// 认领队首的 pending 事件唤醒（置为 running 占位 `consumed`）；已被别的循环认领返回 None。
    pub fn claim_next_wake(&self, bot_id: &str, now: i64) -> V2Result<Option<WakeQueueRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT queue_id, bot_id, trigger, event_id, text, status, rerun_of, created_at, consumed_at
             FROM wake_queue WHERE bot_id = ?1 AND status = 'pending'
             ORDER BY created_at ASC, rowid ASC LIMIT 1",
        )?;
        let row = stmt.query_row(params![bot_id], map_wake_queue).optional()?;
        let Some(row) = row else { return Ok(None) };
        let changed = self.conn.execute(
            "UPDATE wake_queue SET status = 'consumed', consumed_at = ?2 WHERE queue_id = ?1 AND status = 'pending'",
            params![row.queue_id, now],
        )?;
        if changed == 0 {
            return Ok(None);
        }
        Ok(Some(row))
    }

    /// 列出唤醒队列行（默认全部；`status` 非空时过滤）。
    pub fn list_wake_queue(
        &self,
        bot_id: &str,
        status: Option<&str>,
        limit: usize,
    ) -> V2Result<Vec<WakeQueueRow>> {
        let limit = limit.clamp(1, 500) as i64;
        let mut stmt = self.conn.prepare(
            "SELECT queue_id, bot_id, trigger, event_id, text, status, rerun_of, created_at, consumed_at
             FROM wake_queue
             WHERE bot_id = ?1 AND (?2 IS NULL OR status = ?2)
             ORDER BY created_at ASC, rowid ASC LIMIT ?3",
        )?;
        let rows = stmt
            .query_map(params![bot_id, status, limit], map_wake_queue)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 暂停/取消一条排队唤醒（只对 pending 生效）；返回是否命中。
    pub fn pause_queue_entry(&self, queue_id: &str, now: i64) -> V2Result<bool> {
        let changed = self.conn.execute(
            "UPDATE wake_queue SET status = 'paused', consumed_at = ?2 WHERE queue_id = ?1 AND status = 'pending'",
            params![queue_id, now],
        )?;
        Ok(changed > 0)
    }

    /// 恢复一条被暂停的排队唤醒（paused → pending）。
    pub fn resume_queue_entry(&self, queue_id: &str) -> V2Result<bool> {
        let changed = self.conn.execute(
            "UPDATE wake_queue SET status = 'pending', consumed_at = NULL WHERE queue_id = ?1 AND status = 'paused'",
            params![queue_id],
        )?;
        Ok(changed > 0)
    }

    /// 结束一条排队唤醒（consumed → done/failed）。
    pub fn finish_queue_entry(&self, queue_id: &str, status: &str, now: i64) -> V2Result<bool> {
        let changed = self.conn.execute(
            "UPDATE wake_queue SET status = ?2, consumed_at = COALESCE(consumed_at, ?3) WHERE queue_id = ?1",
            params![queue_id, status, now],
        )?;
        Ok(changed > 0)
    }

    /// 按状态列出所有 bot 的排队唤醒（`--v2-events` 无 `--bot` 时使用）。
    pub fn list_wake_queue_all(
        &self,
        status: Option<&str>,
        limit: usize,
    ) -> V2Result<Vec<WakeQueueRow>> {
        let limit = limit.clamp(1, 500) as i64;
        let mut stmt = self.conn.prepare(
            "SELECT queue_id, bot_id, trigger, event_id, text, status, rerun_of, created_at, consumed_at
             FROM wake_queue
             WHERE (?1 IS NULL OR status = ?1)
             ORDER BY created_at DESC, rowid DESC LIMIT ?2",
        )?;
        let rows = stmt
            .query_map(params![status, limit], map_wake_queue)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 有 pending 排队唤醒的 bot（R10 事件队列 drain 用）。
    pub fn pending_queue_bots(&self) -> V2Result<Vec<String>> {
        let mut stmt = self.conn.prepare(
            "SELECT DISTINCT bot_id FROM wake_queue WHERE status = 'pending' ORDER BY bot_id ASC",
        )?;
        let rows = stmt
            .query_map([], |r| r.get::<_, String>(0))?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 暂停/恢复某个 bot 的调度（不动 `enabled`，恢复后原 next_wake_at/cron 保留）。
    pub fn set_bot_paused(
        &self,
        bot_id: &str,
        paused: bool,
        reason: &str,
        now: i64,
    ) -> V2Result<bool> {
        if paused {
            self.conn.execute(
                "INSERT INTO bot_pauses (bot_id, paused_at, reason) VALUES (?1, ?2, ?3)
                 ON CONFLICT(bot_id) DO UPDATE SET paused_at = excluded.paused_at, reason = excluded.reason",
                params![bot_id, now, reason],
            )?;
            return Ok(true);
        }
        let changed = self
            .conn
            .execute("DELETE FROM bot_pauses WHERE bot_id = ?1", params![bot_id])?;
        Ok(changed > 0)
    }

    /// 读取 bot 是否被暂停（含暂停时间）。
    pub fn bot_paused_at(&self, bot_id: &str) -> V2Result<Option<i64>> {
        let mut stmt = self
            .conn
            .prepare("SELECT paused_at FROM bot_pauses WHERE bot_id = ?1")?;
        Ok(stmt
            .query_row(params![bot_id], |r| r.get::<_, i64>(0))
            .optional()?)
    }

    /// 按写入顺序列出 outbox 行（供测试与 outbox 状态机使用）。
    pub fn outbox_rows(&self) -> V2Result<Vec<OutboxRow>> {
        let mut stmt = self.conn.prepare(&format!(
            "SELECT {OUTBOX_COLUMNS} FROM outbox ORDER BY id ASC"
        ))?;
        let rows = stmt
            .query_map([], map_outbox_row)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 取单行（不存在返回 `None`）。
    pub fn outbox_get(&self, id: i64) -> V2Result<Option<OutboxRow>> {
        let mut stmt = self.conn.prepare(&format!(
            "SELECT {OUTBOX_COLUMNS} FROM outbox WHERE id = ?1"
        ))?;
        Ok(stmt.query_row(params![id], map_outbox_row).optional()?)
    }

    /// 到期可投递事件：`pending` 且（无退避或退避到点），按 id 升序，最多 `limit` 条。
    pub fn outbox_due(&self, now: i64, limit: i64) -> V2Result<Vec<OutboxRow>> {
        let limit = limit.max(0);
        if limit == 0 {
            return Ok(Vec::new());
        }
        let mut stmt = self.conn.prepare(&format!(
            "SELECT {OUTBOX_COLUMNS} FROM outbox
             WHERE status = 'pending' AND (next_attempt_at IS NULL OR next_attempt_at <= ?1)
             ORDER BY id ASC LIMIT ?2"
        ))?;
        let rows = stmt
            .query_map(params![now, limit], map_outbox_row)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 按状态（可选）列出事件，按 id 升序，最多 `limit` 条；供 CLI dump 使用。
    pub fn outbox_listing(&self, status: Option<&str>, limit: i64) -> V2Result<Vec<OutboxRow>> {
        let limit = limit.max(0);
        if limit == 0 {
            return Ok(Vec::new());
        }
        let rows: Vec<OutboxRow> = match status {
            Some(status) => {
                let mut stmt = self.conn.prepare(&format!(
                    "SELECT {OUTBOX_COLUMNS} FROM outbox WHERE status = ?1 ORDER BY id ASC LIMIT ?2"
                ))?;
                let rows = stmt.query_map(params![status, limit], map_outbox_row)?;
                rows.collect::<Result<Vec<_>, _>>()?
            }
            None => {
                let mut stmt = self.conn.prepare(&format!(
                    "SELECT {OUTBOX_COLUMNS} FROM outbox ORDER BY id ASC LIMIT ?1"
                ))?;
                let rows = stmt.query_map(params![limit], map_outbox_row)?;
                rows.collect::<Result<Vec<_>, _>>()?
            }
        };
        Ok(rows)
    }

    /// 投递租约：把 `pending` 行的 `next_attempt_at` 推到 `lease_until`，
    /// 避免同一租约窗口内重复 drain（租约到期仍未 ack 会重新可见）。
    pub fn lease_outbox(&self, id: i64, lease_until: i64) -> V2Result<usize> {
        Ok(self.conn.execute(
            "UPDATE outbox SET next_attempt_at = ?2 WHERE id = ?1 AND status = 'pending'",
            params![id, lease_until],
        )?)
    }

    /// 标记已投递（只接受 `pending` 行），返回实际变更条数；重复 ack 返回 0。
    pub fn mark_outbox_sent(&self, ids: &[i64], now: i64) -> V2Result<usize> {
        let mut changed = 0usize;
        for id in ids {
            changed += self.conn.execute(
                "UPDATE outbox SET status = 'sent', sent_at = ?2, next_attempt_at = NULL
                 WHERE id = ?1 AND status = 'pending'",
                params![id, now],
            )?;
        }
        Ok(changed)
    }

    /// 记录一次可重试失败：`attempts` 与退避到点时间（`status` 保持 `pending`）。
    pub fn mark_outbox_retry(
        &self,
        id: i64,
        attempts: i64,
        next_attempt_at: i64,
        last_error: &str,
    ) -> V2Result<usize> {
        Ok(self.conn.execute(
            "UPDATE outbox SET attempts = ?2, next_attempt_at = ?3, last_error = ?4
             WHERE id = ?1 AND status = 'pending'",
            params![id, attempts, next_attempt_at, last_error],
        )?)
    }

    /// 标记永久失败（终态，不再参与 drain）。
    pub fn mark_outbox_failed(&self, id: i64, attempts: i64, last_error: &str) -> V2Result<usize> {
        Ok(self.conn.execute(
            "UPDATE outbox SET status = 'failed', attempts = ?2, next_attempt_at = NULL, last_error = ?3
             WHERE id = ?1",
            params![id, attempts, last_error],
        )?)
    }

    /// 裁剪已投递行：先按 `sent_at < cutoff`，再按最多保留 `max_rows` 条（按 sent_at 新→旧）。
    /// `pending`/`failed` 永不被裁剪，返回删除条数。
    pub fn prune_outbox_sent(&self, cutoff: i64, max_rows: i64) -> V2Result<usize> {
        let mut removed = self.conn.execute(
            "DELETE FROM outbox WHERE status = 'sent' AND sent_at IS NOT NULL AND sent_at < ?1",
            params![cutoff],
        )?;
        let max_rows = max_rows.max(0);
        removed += self.conn.execute(
            "DELETE FROM outbox WHERE status = 'sent' AND id NOT IN (
               SELECT id FROM outbox WHERE status = 'sent'
               ORDER BY COALESCE(sent_at, 0) DESC, id DESC LIMIT ?1
             )",
            params![max_rows],
        )?;
        Ok(removed)
    }

    pub fn latest_session(&self, bot_id: &str) -> V2Result<Option<String>> {
        let mut stmt = self.conn.prepare(
            "SELECT session_id FROM sessions WHERE bot_id = ?1 ORDER BY updated_at DESC, created_at DESC LIMIT 1",
        )?;
        Ok(stmt
            .query_row(params![bot_id], |r| r.get::<_, String>(0))
            .optional()?)
    }

    pub fn create_session(&self, bot_id: &str, now: i64) -> V2Result<String> {
        self.create_session_with_title(bot_id, "", now)
    }

    /// 新建会话并写入首轮 fallback 标题（`title_source='fallback'`，同时记录 `last_turn_at`）。
    pub fn create_session_with_title(
        &self,
        bot_id: &str,
        title: &str,
        now: i64,
    ) -> V2Result<String> {
        for attempt in 0..4 {
            let session_id = next_session_id(now, attempt);
            let changed = self.conn.execute(
                "INSERT OR IGNORE INTO sessions (session_id, bot_id, title, title_source, kind, created_at, updated_at, last_turn_at)
                 VALUES (?1, ?2, ?3, 'fallback', 'bot', ?4, ?4, ?4)",
                params![session_id, bot_id, title, now],
            )?;
            if changed > 0 {
                return Ok(session_id);
            }
        }
        Err(V2Error::Db("could not allocate a session id".into()))
    }

    /// 标题只在为空时填充（不覆盖已有标题），返回实际更新行数。
    pub fn set_session_title_if_empty(&self, session_id: &str, title: &str) -> V2Result<usize> {
        Ok(self.conn.execute(
            "UPDATE sessions SET title = ?2 WHERE session_id = ?1 AND title = ''",
            params![session_id, title],
        )?)
    }

    pub fn touch_session(&self, session_id: &str, now: i64) -> V2Result<()> {
        self.conn.execute(
            "UPDATE sessions SET updated_at = ?2, last_turn_at = ?2 WHERE session_id = ?1",
            params![session_id, now],
        )?;
        Ok(())
    }

    /// 列出会话（可按 bot 过滤），按 `updated_at` 降序、`created_at`/`session_id` 降序，最多 `limit` 条。
    pub fn list_sessions(&self, bot_id: Option<&str>, limit: i64) -> V2Result<Vec<SessionRow>> {
        let limit = limit.max(0);
        if limit == 0 {
            return Ok(Vec::new());
        }
        let base = "SELECT s.session_id, s.bot_id, s.title, s.title_source, s.kind, s.created_at, s.updated_at, s.last_turn_at,
                    (SELECT COUNT(*) FROM messages m WHERE m.session_id = s.session_id)
                    FROM sessions s";
        let order = " ORDER BY s.updated_at DESC, s.created_at DESC, s.session_id DESC LIMIT ?";
        let rows: Vec<SessionRow> = match bot_id {
            Some(bot_id) => {
                let mut stmt = self
                    .conn
                    .prepare(&format!("{base} WHERE s.bot_id = ?1{order}2"))?;
                let rows = stmt.query_map(params![bot_id, limit], map_session_row)?;
                rows.collect::<Result<Vec<_>, _>>()?
            }
            None => {
                let mut stmt = self.conn.prepare(&format!("{base}{order}1"))?;
                let rows = stmt.query_map(params![limit], map_session_row)?;
                rows.collect::<Result<Vec<_>, _>>()?
            }
        };
        Ok(rows)
    }

    #[allow(clippy::too_many_arguments)]
    pub fn insert_message(
        &self,
        session_id: &str,
        role: &str,
        content: &str,
        tool_calls: Option<&str>,
        tool_call_id: Option<&str>,
        wake_id: Option<&str>,
        now: i64,
    ) -> V2Result<i64> {
        let char_count =
            content.chars().count() + tool_calls.map(|s| s.chars().count()).unwrap_or(0);
        self.conn.execute(
            "INSERT INTO messages (session_id, role, content, tool_calls, tool_call_id, wake_id, char_count, created_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)",
            params![
                session_id,
                role,
                content,
                tool_calls,
                tool_call_id,
                wake_id,
                char_count as i64,
                now
            ],
        )?;
        Ok(self.conn.last_insert_rowid())
    }

    pub fn messages_tail(&self, session_id: &str, limit: i64) -> V2Result<Vec<MessageRow>> {
        let limit = limit.max(0);
        if limit == 0 {
            return Ok(Vec::new());
        }
        let mut stmt = self.conn.prepare(
            "SELECT id, role, content, tool_calls, tool_call_id, char_count FROM messages
             WHERE session_id = ?1 ORDER BY id DESC LIMIT ?2",
        )?;
        let mut rows: Vec<MessageRow> = stmt
            .query_map(params![session_id, limit], map_message_row)?
            .collect::<Result<Vec<_>, _>>()?;
        rows.reverse();
        Ok(rows)
    }

    /// 按字符预算取历史窗口（oldest-first）：从最新向前累计 `char_count`（旧行回退 `content` 字符数），
    /// 到预算后停止；若窗口起点是 `tool`，向前扩展对应 assistant `tool_calls`（tool 对完整）。
    /// 不删除任何消息；详见 `context::select_history`。
    pub fn messages_window(&self, session_id: &str, max_chars: usize) -> V2Result<Vec<MessageRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT id, role, content, tool_calls, tool_call_id, char_count FROM messages
             WHERE session_id = ?1 ORDER BY id ASC",
        )?;
        let rows: Vec<MessageRow> = stmt
            .query_map(params![session_id], map_message_row)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(super::context::select_history(&rows, max_chars))
    }

    pub fn insert_outbox(
        &self,
        event_id: &str,
        typ: &str,
        bot_id: &str,
        session_id: &str,
        payload: &Value,
        now: i64,
    ) -> V2Result<bool> {
        let payload = serde_json::to_string(payload)?;
        let changed = self.conn.execute(
            "INSERT OR IGNORE INTO outbox (event_id, type, bot_id, session_id, payload, status, created_at)
             VALUES (?1, ?2, ?3, ?4, ?5, 'pending', ?6)",
            params![event_id, typ, bot_id, session_id, payload, now],
        )?;
        Ok(changed > 0)
    }

    /// 按业务 `event_id` 查 outbox 行 id（不存在返回 `None`）。
    pub fn outbox_id_by_event_id(&self, event_id: &str) -> V2Result<Option<i64>> {
        let mut stmt = self
            .conn
            .prepare("SELECT id FROM outbox WHERE event_id = ?1")?;
        let mut rows = stmt.query(params![event_id])?;
        match rows.next()? {
            Some(row) => Ok(Some(row.get(0)?)),
            None => Ok(None),
        }
    }

    pub fn outbox_types(&self) -> V2Result<Vec<String>> {
        let mut stmt = self
            .conn
            .prepare("SELECT type FROM outbox ORDER BY id ASC")?;
        let rows = stmt
            .query_map([], |r| r.get::<_, String>(0))?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// outbox 状态计数（M2.6，供 `--v2-status` 只读展示）；未知状态不计入。
    pub fn outbox_summary(&self) -> V2Result<OutboxCounts> {
        let mut out = OutboxCounts::default();
        let mut stmt = self
            .conn
            .prepare("SELECT status, COUNT(*) FROM outbox GROUP BY status")?;
        let rows = stmt.query_map([], |r| Ok((r.get::<_, String>(0)?, r.get::<_, i64>(1)?)))?;
        for row in rows {
            let (status, n) = row?;
            match status.as_str() {
                "pending" => out.pending = n,
                "sent" => out.sent = n,
                "failed" => out.failed = n,
                _ => {}
            }
        }
        Ok(out)
    }

    /// M5.5 / S7：批量插入迁移消息（单事务；`event_id` 冲突忽略，返回实际插入行数）。
    ///
    /// 供 `--v2-import` 使用；调用方若已有外层事务，应改用 [`insert_messages_batch_tx`]。
    pub fn insert_messages_batch(&self, rows: &[ImportMessageRow]) -> V2Result<usize> {
        let tx = Transaction::new_unchecked(&self.conn, TransactionBehavior::Immediate)?;
        let inserted = insert_messages_batch_tx(&tx, rows)?;
        tx.commit()?;
        Ok(inserted)
    }

    /// M5.5 / S7：`PRAGMA integrity_check` 封装（迁移后校验，返回 SQLite 原始结论）。
    pub fn integrity_check(&self) -> V2Result<String> {
        Ok(self
            .conn
            .query_row("PRAGMA integrity_check", [], |r| r.get::<_, String>(0))?)
    }

    pub fn counts(&self) -> V2Result<Counts> {
        let count = |sql: &str| -> V2Result<i64> {
            Ok(self.conn.query_row(sql, [], |r| r.get::<_, i64>(0))?)
        };
        Ok(Counts {
            messages: count("SELECT COUNT(*) FROM messages")?,
            outbox: count("SELECT COUNT(*) FROM outbox")?,
            wake_runs: count("SELECT COUNT(*) FROM wake_runs")?,
            sessions: count("SELECT COUNT(*) FROM sessions")?,
        })
    }

    /// O6a / R14：写入一条模型用量，返回自增 id。
    pub fn insert_llm_usage(&self, row: &NewLlmUsage) -> V2Result<i64> {
        self.conn.execute(
            "INSERT INTO llm_usage (bot_id, provider_id, model, in_tokens, out_tokens, cached_tokens, est_cost_micro, created_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)",
            params![
                row.bot_id,
                row.provider_id,
                row.model,
                row.in_tokens,
                row.out_tokens,
                row.cached_tokens,
                row.est_cost_micro,
                row.created_at,
            ],
        )?;
        Ok(self.conn.last_insert_rowid())
    }

    /// O6a / R14：按 bot/时间窗口（`[from, to)`，epoch 秒）列出用量行。
    pub fn llm_usage_rows(
        &self,
        bot: Option<&str>,
        from: i64,
        to: i64,
    ) -> V2Result<Vec<LlmUsageRow>> {
        let mut sql = String::from(
            "SELECT id, bot_id, provider_id, model, in_tokens, out_tokens, cached_tokens, est_cost_micro, created_at
             FROM llm_usage WHERE created_at >= ? AND created_at < ?",
        );
        let mut vals: Vec<rusqlite::types::Value> = vec![from.into(), to.into()];
        if let Some(bot_id) = bot.map(str::trim).filter(|s| !s.is_empty()) {
            sql.push_str(" AND bot_id = ?");
            vals.push(bot_id.to_string().into());
        }
        sql.push_str(" ORDER BY created_at ASC, id ASC");
        let mut stmt = self.conn.prepare(&sql)?;
        let rows = stmt.query_map(rusqlite::params_from_iter(vals), |r| {
            Ok(LlmUsageRow {
                id: r.get(0)?,
                bot_id: r.get(1)?,
                provider_id: r.get(2)?,
                model: r.get(3)?,
                in_tokens: r.get(4)?,
                out_tokens: r.get(5)?,
                cached_tokens: r.get(6)?,
                est_cost_micro: r.get(7)?,
                created_at: r.get(8)?,
            })
        })?;
        let mut out = Vec::new();
        for row in rows {
            out.push(row?);
        }
        Ok(out)
    }

    /// O6a / R14：窗口内已配置价格行的估算费用合计（micro-USD；未配置价格的行不计入）。
    pub fn llm_usage_cost_micro_sum(&self, bot: Option<&str>, from: i64, to: i64) -> V2Result<i64> {
        let mut sql = String::from(
            "SELECT COALESCE(SUM(est_cost_micro), 0) FROM llm_usage WHERE created_at >= ? AND created_at < ?",
        );
        let mut vals: Vec<rusqlite::types::Value> = vec![from.into(), to.into()];
        if let Some(bot_id) = bot.map(str::trim).filter(|s| !s.is_empty()) {
            sql.push_str(" AND bot_id = ?");
            vals.push(bot_id.to_string().into());
        }
        let sum: i64 = self
            .conn
            .query_row(&sql, rusqlite::params_from_iter(vals), |r| r.get(0))?;
        Ok(sum)
    }

    /// O6a / R14：按 bot/模型/时间窗口汇总 tokens 与估算费用。
    pub fn llm_usage_totals(
        &self,
        bot: Option<&str>,
        model: Option<&str>,
        from: i64,
        to: i64,
    ) -> V2Result<LlmUsageTotals> {
        let mut sql = String::from(
            "SELECT COUNT(*), COALESCE(SUM(in_tokens), 0), COALESCE(SUM(out_tokens), 0),
                    COALESCE(SUM(cached_tokens), 0),
                    COALESCE(SUM(CASE WHEN est_cost_micro IS NULL THEN 1 ELSE 0 END), 0),
                    COALESCE(SUM(est_cost_micro), 0)
             FROM llm_usage WHERE created_at >= ? AND created_at < ?",
        );
        let mut vals: Vec<rusqlite::types::Value> = vec![from.into(), to.into()];
        if let Some(bot_id) = bot.map(str::trim).filter(|s| !s.is_empty()) {
            sql.push_str(" AND bot_id = ?");
            vals.push(bot_id.to_string().into());
        }
        if let Some(model_name) = model.map(str::trim).filter(|s| !s.is_empty()) {
            sql.push_str(" AND model = ?");
            vals.push(model_name.to_string().into());
        }
        let (rows, in_tokens, out_tokens, cached_tokens, unpriced_rows, cost_sum): (
            i64,
            i64,
            i64,
            i64,
            i64,
            i64,
        ) = self
            .conn
            .query_row(&sql, rusqlite::params_from_iter(vals), |r| {
                Ok((
                    r.get(0)?,
                    r.get(1)?,
                    r.get(2)?,
                    r.get(3)?,
                    r.get(4)?,
                    r.get(5)?,
                ))
            })?;
        Ok(LlmUsageTotals {
            rows,
            in_tokens,
            out_tokens,
            cached_tokens,
            est_cost_micro: if unpriced_rows > 0 {
                None
            } else {
                Some(cost_sum)
            },
            unpriced_rows,
        })
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Counts {
    pub messages: i64,
    pub outbox: i64,
    pub wake_runs: i64,
    pub sessions: i64,
}

/// M5.5 / S7：迁移导入的消息行（本地库 `messages` 表；`event_id` 来自源端 session_events.id）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ImportMessageRow {
    pub session_id: String,
    pub role: String,
    pub content: String,
    pub tool_calls: Option<String>,
    pub tool_call_id: Option<String>,
    pub event_id: String,
    pub created_at: i64,
}

/// M5.5 / S7：在调用方事务内批量插入迁移消息（按 `(session_id, event_id)` 幂等）。
pub fn insert_messages_batch_tx(
    tx: &Transaction<'_>,
    rows: &[ImportMessageRow],
) -> V2Result<usize> {
    if rows.is_empty() {
        return Ok(0);
    }
    let mut stmt = tx.prepare(
        "INSERT INTO messages (session_id, role, content, tool_calls, tool_call_id, event_id, char_count, created_at)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)
         ON CONFLICT(session_id, event_id) WHERE event_id <> '' DO NOTHING",
    )?;
    let mut inserted = 0usize;
    for row in rows {
        let char_count = row.content.chars().count()
            + row
                .tool_calls
                .as_deref()
                .map(|s| s.chars().count())
                .unwrap_or(0);
        let changed = stmt.execute(params![
            row.session_id,
            row.role,
            row.content,
            row.tool_calls,
            row.tool_call_id,
            row.event_id,
            char_count as i64,
            row.created_at,
        ])?;
        inserted += changed;
    }
    Ok(inserted)
}

/// outbox 三种状态计数（M2.6）。
#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct OutboxCounts {
    pub pending: i64,
    pub sent: i64,
    pub failed: i64,
}

/// O6a / R14：一次模型调用的用量输入（写 `llm_usage`）。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct NewLlmUsage {
    pub bot_id: String,
    pub provider_id: String,
    pub model: String,
    pub in_tokens: i64,
    pub out_tokens: i64,
    pub cached_tokens: i64,
    pub est_cost_micro: Option<i64>,
    pub created_at: i64,
}

/// O6a / R14：`llm_usage` 一行。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct LlmUsageRow {
    pub id: i64,
    pub bot_id: String,
    pub provider_id: String,
    pub model: String,
    pub in_tokens: i64,
    pub out_tokens: i64,
    pub cached_tokens: i64,
    pub est_cost_micro: Option<i64>,
    pub created_at: i64,
}

/// O6a / R14：时间窗口内的用量汇总；`est_cost_micro=None` 表示窗口内存在未配置价格的行。
#[derive(Debug, Clone, PartialEq, Eq, Default)]
pub struct LlmUsageTotals {
    pub rows: i64,
    pub in_tokens: i64,
    pub out_tokens: i64,
    pub cached_tokens: i64,
    pub est_cost_micro: Option<i64>,
    pub unpriced_rows: i64,
}

impl LlmUsageTotals {
    pub fn total_tokens(&self) -> i64 {
        self.in_tokens + self.out_tokens
    }
}

/// 读取 `PRAGMA user_version`，按顺序执行缺失迁移；失败回滚且不写新版本号。
pub fn apply_migrations(conn: &Connection) -> V2Result<i64> {
    let mut current: i64 = conn.query_row("PRAGMA user_version", [], |r| r.get(0))?;
    if current > SCHEMA_VERSION {
        return Err(V2Error::Db(format!(
            "db schema version {current} is newer than supported {SCHEMA_VERSION}"
        )));
    }
    for (version, sql) in MIGRATIONS {
        if *version <= current {
            continue;
        }
        conn.execute_batch("BEGIN IMMEDIATE")?;
        let result = (|| -> V2Result<()> {
            conn.execute_batch(sql)?;
            conn.pragma_update(None, "user_version", *version)?;
            Ok(())
        })();
        match result {
            Ok(()) => {
                conn.execute_batch("COMMIT")?;
                current = *version;
            }
            Err(err) => {
                let _ = conn.execute_batch("ROLLBACK");
                return Err(err);
            }
        }
    }
    Ok(current)
}

fn map_bot(r: &rusqlite::Row<'_>) -> rusqlite::Result<BotRow> {
    Ok(BotRow {
        bot_id: r.get(0)?,
        name: r.get(1)?,
        enabled: r.get::<_, i64>(2)? != 0,
        wake_text: r.get(3)?,
        wake_cron: r.get(4)?,
        next_wake_at: r.get(5)?,
        model: r.get(6)?,
        config_version: r.get(7)?,
        updated_at: r.get(8)?,
        source: r.get(9)?,
        sleep_until: r.get(10)?,
        sleep_text: r.get(11)?,
        next_retry_at: r.get(12)?,
        retry_count: r.get(13)?,
        last_wake_at: r.get(14)?,
        owner_node_id: r.get(15)?,
        lease_expires_at: r.get(16)?,
        lease_sec: r.get(17)?,
    })
}

fn map_wake_run(r: &rusqlite::Row<'_>) -> rusqlite::Result<WakeRunRow> {
    Ok(WakeRunRow {
        wake_id: r.get(0)?,
        bot_id: r.get(1)?,
        session_id: r.get(2)?,
        trigger: r.get(3)?,
        scheduled_at: r.get(4)?,
        started_at: r.get(5)?,
        finished_at: r.get(6)?,
        status: r.get(7)?,
        attempt: r.get(8)?,
        last_error: r.get(9)?,
        event_id: r.get(10)?,
        rerun_of: r.get(11)?,
        trigger_text: r.get(12)?,
    })
}

fn map_message_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<MessageRow> {
    Ok(MessageRow {
        id: r.get(0)?,
        role: r.get(1)?,
        content: r.get(2)?,
        tool_calls: r.get(3)?,
        tool_call_id: r.get(4)?,
        char_count: r.get(5)?,
    })
}

fn map_session_row(r: &rusqlite::Row<'_>) -> rusqlite::Result<SessionRow> {
    Ok(SessionRow {
        session_id: r.get(0)?,
        bot_id: r.get(1)?,
        title: r.get(2)?,
        title_source: r.get(3)?,
        kind: r.get(4)?,
        created_at: r.get(5)?,
        updated_at: r.get(6)?,
        last_turn_at: r.get(7)?,
        message_count: r.get(8)?,
    })
}

fn next_session_id(now: i64, attempt: u32) -> String {
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.subsec_nanos())
        .unwrap_or(0);
    format!("s-{now}-{nanos}-{attempt}")
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_db_path(tag: &str) -> String {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir()
            .join(format!("autobot-v2-db-{tag}-{nanos}.sqlite"))
            .to_string_lossy()
            .to_string()
    }

    fn sample_bot(now: i64) -> BotRow {
        BotRow {
            bot_id: "bot-1".into(),
            name: "测试 bot".into(),
            enabled: true,
            wake_text: "wake".into(),
            wake_cron: String::new(),
            next_wake_at: Some(now),
            model: String::new(),
            config_version: 0,
            updated_at: now,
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
    fn schema_is_idempotent_and_wal_on_file_db() {
        let path = temp_db_path("schema");
        {
            let db = Db::open(&path).unwrap();
            assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
            assert_eq!(db.journal_mode().unwrap().to_lowercase(), "wal");
            let again = Db::open(&path).unwrap();
            assert_eq!(again.schema_version().unwrap(), SCHEMA_VERSION);
            assert_eq!(again.counts().unwrap().messages, 0);
        }
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn v1_database_migrates_to_current_with_all_columns() {
        let path = temp_db_path("migrate");
        {
            let conn = Connection::open(&path).unwrap();
            conn.execute_batch(SCHEMA_SQL).unwrap();
            conn.pragma_update(None, "user_version", 1).unwrap();
            conn.execute(
                "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at)
                 VALUES ('legacy', 'old', 1, 'w', '', NULL, '', 0, 7)",
                [],
            )
            .unwrap();
        }
        let db = Db::open(&path).unwrap();
        assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
        let bot = db.get_bot("legacy").unwrap().unwrap();
        assert_eq!(bot.name, "old");
        assert_eq!(bot.source, "local");
        assert_eq!(bot.sleep_until, None);
        assert_eq!(bot.sleep_text, "");
        assert_eq!(bot.next_retry_at, None);
        assert_eq!(bot.retry_count, 0);
        assert_eq!(bot.last_wake_at, None);
        assert_eq!(db.list_bots().unwrap().len(), 1);
        // 新表列可用：wake_runs 带 attempt/last_error 默认值。
        assert!(db
            .claim_wake("legacy:1", "legacy", "s1", "cron", 1, 10)
            .unwrap());
        let run = db.get_wake_run("legacy:1").unwrap().unwrap();
        assert_eq!(run.attempt, 1);
        assert_eq!(run.last_error, None);
        drop(db);
        // 幂等：再次打开不重复执行迁移，也不报错。
        let again = Db::open(&path).unwrap();
        assert_eq!(again.schema_version().unwrap(), SCHEMA_VERSION);
        drop(again);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn v2_database_migrates_to_v3_preserving_rows_and_indexes() {
        let path = temp_db_path("migrate-v2");
        {
            let conn = Connection::open(&path).unwrap();
            conn.execute_batch(SCHEMA_SQL).unwrap();
            conn.execute_batch(MIGRATION_V2_SQL).unwrap();
            conn.pragma_update(None, "user_version", 2).unwrap();
            conn.execute(
                "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source)
                 VALUES ('gw-bot', 'gw', 1, 'w', '', 123, '', 3, 7, 'gateway')",
                [],
            )
            .unwrap();
        }
        let db = Db::open(&path).unwrap();
        assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
        assert_eq!(SCHEMA_VERSION, 12);
        let bot = db.get_bot("gw-bot").unwrap().unwrap();
        assert_eq!(bot.source, "gateway");
        assert_eq!(bot.name, "gw");
        assert_eq!(bot.config_version, 3);
        assert_eq!(bot.next_wake_at, Some(123));
        assert_eq!(bot.sleep_until, None);
        assert_eq!(bot.sleep_text, "");
        assert_eq!(bot.next_retry_at, None);
        assert_eq!(bot.retry_count, 0);
        assert_eq!(bot.last_wake_at, None);
        let indexes: Vec<String> = db
            .conn
            .prepare("SELECT name FROM sqlite_master WHERE type = 'index' AND name IN ('idx_bots_due','idx_bots_retry') ORDER BY name")
            .unwrap()
            .query_map([], |r| r.get::<_, String>(0))
            .unwrap()
            .collect::<Result<Vec<_>, _>>()
            .unwrap();
        assert_eq!(indexes, vec!["idx_bots_due", "idx_bots_retry"]);
        drop(db);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn v3_database_migrates_to_v4_preserving_outbox_rows() {
        let path = temp_db_path("migrate-v3-outbox");
        {
            let conn = Connection::open(&path).unwrap();
            conn.execute_batch(SCHEMA_SQL).unwrap();
            conn.execute_batch(MIGRATION_V2_SQL).unwrap();
            conn.execute_batch(MIGRATION_V3_SQL).unwrap();
            conn.pragma_update(None, "user_version", 3).unwrap();
            conn.execute(
                "INSERT INTO outbox (event_id, type, bot_id, session_id, payload, status, created_at)
                 VALUES ('e1', 'turn.message', 'b', 's', '{}', 'pending', 7)",
                [],
            )
            .unwrap();
        }
        let db = Db::open(&path).unwrap();
        assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
        let rows = db.outbox_rows().unwrap();
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].event_id, "e1");
        assert_eq!(rows[0].status, "pending");
        assert_eq!(rows[0].attempts, 0);
        assert_eq!(rows[0].next_attempt_at, None);
        assert_eq!(rows[0].last_error, None);
        assert_eq!(rows[0].sent_at, None);
        let indexes: Vec<String> = db
            .conn
            .prepare(
                "SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'idx_outbox_due'",
            )
            .unwrap()
            .query_map([], |r| r.get::<_, String>(0))
            .unwrap()
            .collect::<Result<Vec<_>, _>>()
            .unwrap();
        assert_eq!(indexes, vec!["idx_outbox_due"]);
        db.lease_outbox(rows[0].id, 99).unwrap();
        assert_eq!(
            db.outbox_get(rows[0].id).unwrap().unwrap().next_attempt_at,
            Some(99)
        );
        drop(db);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn schedule_dao_roundtrip_and_wake_run_attempt() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        db.upsert_bot(&sample_bot(now)).unwrap();
        db.set_sleep("bot-1", Some(now + 30), "睡一会", now)
            .unwrap();
        let b = db.get_bot("bot-1").unwrap().unwrap();
        assert_eq!(b.sleep_until, Some(now + 30));
        assert_eq!(b.sleep_text, "睡一会");
        db.set_sleep("bot-1", None, "ignored", now + 1).unwrap();
        let b = db.get_bot("bot-1").unwrap().unwrap();
        assert_eq!(b.sleep_until, None);
        assert_eq!(b.sleep_text, "");
        db.set_retry_state("bot-1", Some(now + 60), 1, now).unwrap();
        let b = db.get_bot("bot-1").unwrap().unwrap();
        assert_eq!(b.next_retry_at, Some(now + 60));
        assert_eq!(b.retry_count, 1);
        db.set_last_wake("bot-1", Some(now), now).unwrap();
        assert_eq!(
            db.get_bot("bot-1").unwrap().unwrap().last_wake_at,
            Some(now)
        );

        assert!(db
            .claim_wake_attempt("bot-1:r2", "bot-1", "s1", "retry", now, 2, now, None, None, None)
            .unwrap());
        db.finish_wake_with_error("bot-1:r2", "failed", Some("boom"), now + 1)
            .unwrap();
        let run = db.get_wake_run("bot-1:r2").unwrap().unwrap();
        assert_eq!(run.attempt, 2);
        assert_eq!(run.status, "failed");
        assert_eq!(run.last_error.as_deref(), Some("boom"));
        assert_eq!(run.trigger, "retry");
        let runs = db.list_wake_runs("bot-1").unwrap();
        assert_eq!(runs.len(), 1);
        assert_eq!(runs[0].wake_id, "bot-1:r2");

        let payload = serde_json::json!({"status": "ok", "wakeId": "w"});
        assert!(db
            .insert_outbox("w:terminal", "turn.terminal", "bot-1", "s1", &payload, now)
            .unwrap());
        let rows = db.outbox_rows().unwrap();
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].event_id, "w:terminal");
        assert_eq!(rows[0].event_type, "turn.terminal");
        assert_eq!(rows[0].status, "pending");
        assert!(rows[0].payload.contains("\"ok\""));
    }

    #[test]
    fn meta_roundtrip_and_list_bots_order() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        db.set_meta("config_file", "/tmp/x.json").unwrap();
        db.set_meta("config_file", "/tmp/y.json").unwrap();
        assert_eq!(
            db.meta_value("config_file").unwrap().as_deref(),
            Some("/tmp/y.json")
        );
        assert_eq!(db.meta_value("missing").unwrap(), None);
        let mut b = sample_bot(now);
        b.bot_id = "b-2".into();
        db.upsert_bot(&b).unwrap();
        let mut a = sample_bot(now);
        a.bot_id = "b-1".into();
        db.upsert_bot(&a).unwrap();
        let ids: Vec<String> = db
            .list_bots()
            .unwrap()
            .into_iter()
            .map(|b| b.bot_id)
            .collect();
        assert_eq!(ids, vec!["b-1", "b-2"]);
    }

    #[test]
    fn cascade_delete_session_removes_messages() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        db.upsert_bot(&sample_bot(now)).unwrap();
        let sid = db.create_session("bot-1", now).unwrap();
        db.insert_message(&sid, "user", "hi", None, None, None, now)
            .unwrap();
        db.conn
            .execute("DELETE FROM sessions WHERE session_id = ?1", params![sid])
            .unwrap();
        assert_eq!(db.counts().unwrap().messages, 0);
    }

    #[test]
    fn claim_wake_is_idempotent() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        assert!(db
            .claim_wake("bot-1:1", "bot-1", "s1", "cron", 1, now)
            .unwrap());
        assert!(!db
            .claim_wake("bot-1:1", "bot-1", "s1", "cron", 1, now)
            .unwrap());
        assert_eq!(db.counts().unwrap().wake_runs, 1);
    }

    #[test]
    fn messages_tail_returns_oldest_first_and_truncates() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        db.upsert_bot(&sample_bot(now)).unwrap();
        let sid = db.create_session("bot-1", now).unwrap();
        for i in 0..5 {
            db.insert_message(&sid, "user", &format!("m{i}"), None, None, None, now + i)
                .unwrap();
        }
        let tail = db.messages_tail(&sid, 3).unwrap();
        assert_eq!(tail.len(), 3);
        assert_eq!(tail[0].content, "m2");
        assert_eq!(tail[2].content, "m4");
    }

    #[test]
    fn orphan_running_rows_are_marked_failed() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        assert!(db
            .claim_wake("w1", "bot-1", "s1", "cron", now, now)
            .unwrap());
        let n = db.recover_orphan_runs(now + 10).unwrap();
        assert_eq!(n, 1);
        let (status, finished): (String, Option<i64>) = db
            .conn
            .query_row(
                "SELECT status, finished_at FROM wake_runs WHERE wake_id = 'w1'",
                [],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )
            .unwrap();
        assert_eq!(status, "failed");
        assert_eq!(finished, Some(now + 10));
        let run = db.get_wake_run("w1").unwrap().unwrap();
        assert_eq!(run.last_error.as_deref(), Some("orphan_run"));
        assert_eq!(db.outbox_types().unwrap(), vec!["turn.terminal"]);
    }

    #[test]
    fn due_bots_filters_enabled_and_future() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        db.upsert_bot(&sample_bot(now)).unwrap();
        let mut future = sample_bot(now);
        future.bot_id = "bot-2".into();
        future.next_wake_at = Some(now + 3600);
        db.upsert_bot(&future).unwrap();
        let due = db.due_bots(now + 1).unwrap();
        assert_eq!(due.len(), 1);
        assert_eq!(due[0].bot_id, "bot-1");
    }

    #[test]
    fn due_bots_covers_sleep_retry_and_suppresses_schedule_while_retrying() {
        let db = Db::open_in_memory().unwrap();
        let now = 1_797_814_800;
        let mut sleep_due = sample_bot(now + 3600);
        sleep_due.bot_id = "sleep-due".into();
        sleep_due.next_wake_at = Some(now + 3600);
        sleep_due.sleep_until = Some(now);
        db.upsert_bot(&sleep_due).unwrap();

        let mut retry_due = sample_bot(now - 100);
        retry_due.bot_id = "retry-due".into();
        retry_due.next_retry_at = Some(now);
        retry_due.retry_count = 1;
        db.upsert_bot(&retry_due).unwrap();

        // 计划已过期但仍在等下一次重试 → 不应算作到期（避免绕过退避立即重跑）。
        let mut retry_pending = sample_bot(now - 100);
        retry_pending.bot_id = "retry-pending".into();
        retry_pending.next_retry_at = Some(now + 30);
        retry_pending.retry_count = 1;
        db.upsert_bot(&retry_pending).unwrap();

        let mut disabled = sample_bot(now);
        disabled.bot_id = "disabled".into();
        disabled.enabled = false;
        db.upsert_bot(&disabled).unwrap();

        let mut future = sample_bot(now);
        future.bot_id = "future".into();
        future.next_wake_at = Some(now + 10);
        db.upsert_bot(&future).unwrap();

        let ids: Vec<String> = db
            .due_bots(now)
            .unwrap()
            .into_iter()
            .map(|b| b.bot_id)
            .collect();
        assert_eq!(ids, vec!["retry-due", "sleep-due"]);

        // 到点后重试机器人出现；未到点前不出现。
        let later: Vec<String> = db
            .due_bots(now + 30)
            .unwrap()
            .into_iter()
            .map(|b| b.bot_id)
            .collect();
        assert!(later.contains(&"retry-pending".to_string()), "{later:?}");
        assert!(!later.contains(&"disabled".to_string()), "{later:?}");
    }

    #[test]
    fn v4_database_migrates_to_v5_backfills_char_count_and_title_source() {
        let path = temp_db_path("migrate-v4-context");
        {
            let conn = Connection::open(&path).unwrap();
            conn.execute_batch(SCHEMA_SQL).unwrap();
            conn.execute_batch(MIGRATION_V2_SQL).unwrap();
            conn.execute_batch(MIGRATION_V3_SQL).unwrap();
            conn.execute_batch(MIGRATION_V4_SQL).unwrap();
            conn.pragma_update(None, "user_version", 4).unwrap();
            conn.execute(
                "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source)
                 VALUES ('legacy', 'old', 1, 'w', '', NULL, '', 0, 7, 'local')",
                [],
            )
            .unwrap();
            conn.execute(
                "INSERT INTO sessions (session_id, bot_id, title, kind, created_at, updated_at)
                 VALUES ('s1', 'legacy', 't', 'bot', 1, 2)",
                [],
            )
            .unwrap();
            conn.execute(
                "INSERT INTO messages (session_id, role, content, created_at) VALUES ('s1', 'user', '中文😀ab', 3)",
                [],
            )
            .unwrap();
            conn.execute(
                "INSERT INTO messages (session_id, role, content, created_at) VALUES ('s1', 'user', 'second', 4)",
                [],
            )
            .unwrap();
        }
        let db = Db::open(&path).unwrap();
        assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
        let rows = db.list_sessions(Some("legacy"), 10).unwrap();
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].title_source, "fallback");
        assert_eq!(rows[0].last_turn_at, None);
        assert_eq!(rows[0].message_count, 2);
        let tail = db.messages_tail("s1", 10).unwrap();
        assert_eq!(tail[0].char_count, 5, "SQLite length() 按字符回填");
        assert_eq!(tail[1].char_count, 6);
        let index: String = db
            .conn
            .query_row(
                "SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'idx_sessions_bot'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(index, "idx_sessions_bot");

        // 手工把 char_count 置 0 模拟未回填的旧行：窗口按 content 字符数回退（5+6=11 全部纳入）。
        db.conn
            .execute("UPDATE messages SET char_count = 0", [])
            .unwrap();
        let window = db.messages_window("s1", 11).unwrap();
        assert_eq!(window.len(), 2, "fallback must count chars, not bytes");
        assert_eq!(window[0].content, "中文😀ab");
        drop(db);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn v5_database_migrates_to_v6_with_lease_columns_and_providers_table() {
        let path = temp_db_path("migrate-v5-v6");
        {
            let conn = Connection::open(&path).unwrap();
            conn.execute_batch(SCHEMA_SQL).unwrap();
            conn.execute_batch(MIGRATION_V2_SQL).unwrap();
            conn.execute_batch(MIGRATION_V3_SQL).unwrap();
            conn.execute_batch(MIGRATION_V4_SQL).unwrap();
            conn.execute_batch(MIGRATION_V5_SQL).unwrap();
            conn.pragma_update(None, "user_version", 5).unwrap();
            conn.execute(
                "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source)
                 VALUES ('legacy', 'old', 1, 'w', '', 123, '', 2, 7, 'local')",
                [],
            )
            .unwrap();
            conn.execute(
                "INSERT INTO sessions (session_id, bot_id, title, kind, created_at, updated_at)
                 VALUES ('s1', 'legacy', 't', 'bot', 1, 2)",
                [],
            )
            .unwrap();
            conn.execute(
                "INSERT INTO messages (session_id, role, content, created_at) VALUES ('s1', 'user', 'hi', 3)",
                [],
            )
            .unwrap();
        }
        let db = Db::open(&path).unwrap();
        assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
        assert_eq!(SCHEMA_VERSION, 12);
        let bot = db.get_bot("legacy").unwrap().unwrap();
        assert_eq!(bot.name, "old");
        assert_eq!(bot.config_version, 2);
        assert_eq!(bot.owner_node_id, "");
        assert_eq!(bot.lease_expires_at, None);
        assert_eq!(bot.lease_sec, 0);
        assert_eq!(bot.source, "local");
        assert_eq!(db.list_sessions(Some("legacy"), 10).unwrap().len(), 1);
        assert_eq!(db.messages_tail("s1", 10).unwrap().len(), 1);
        // providers 表已建（M3.4 启用读写），列齐全且初始为空。
        let cols: Vec<String> = db
            .conn
            .prepare("SELECT name FROM pragma_table_info('providers') ORDER BY cid")
            .unwrap()
            .query_map([], |r| r.get::<_, String>(0))
            .unwrap()
            .collect::<Result<Vec<_>, _>>()
            .unwrap();
        assert!(cols.contains(&"sealed_api_key".to_string()));
        let count: i64 = db
            .conn
            .query_row("SELECT COUNT(*) FROM providers", [], |r| r.get(0))
            .unwrap();
        assert_eq!(count, 0);
        drop(db);
        // 幂等：再次打开保持最新 schema。
        let again = Db::open(&path).unwrap();
        assert_eq!(again.schema_version().unwrap(), SCHEMA_VERSION);
        drop(again);
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn v6_database_migrates_to_v7_with_processed_prompts_and_node_cursor() {
        let path = temp_db_path("migrate-v6-v7");
        {
            let conn = Connection::open(&path).unwrap();
            conn.execute_batch(SCHEMA_SQL).unwrap();
            conn.execute_batch(MIGRATION_V2_SQL).unwrap();
            conn.execute_batch(MIGRATION_V3_SQL).unwrap();
            conn.execute_batch(MIGRATION_V4_SQL).unwrap();
            conn.execute_batch(MIGRATION_V5_SQL).unwrap();
            conn.execute_batch(MIGRATION_V6_SQL).unwrap();
            conn.pragma_update(None, "user_version", 6).unwrap();
            conn.execute(
                "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source, owner_node_id, lease_sec)
                 VALUES ('legacy', 'old', 1, 'w', '', NULL, '', 4, 7, 'gateway', 'rt-legacy', 90)",
                [],
            )
            .unwrap();
            conn.execute(
                "INSERT INTO providers (provider_id, protocol, base_url, model, sealed_api_key, sealed_auth_token, key_version, config_version, enabled, updated_at)
                 VALUES ('prov-1', 'openai-chat', 'http://127.0.0.1/v1', 'm', 'nv1:a:b', '', 1, 1, 1, 7)",
                [],
            )
            .unwrap();
        }
        let db = Db::open(&path).unwrap();
        assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
        assert_eq!(SCHEMA_VERSION, 12);
        // 旧数据保留。
        let bot = db.get_bot("legacy").unwrap().unwrap();
        assert_eq!(bot.owner_node_id, "rt-legacy");
        assert_eq!(bot.config_version, 4);
        assert_eq!(db.provider_ids(false).unwrap(), vec!["prov-1".to_string()]);
        // 新表可用：processed_prompts 去重。
        assert!(db.mark_prompt_processed("k1", "legacy", 100).unwrap());
        assert!(!db.mark_prompt_processed("k1", "legacy", 101).unwrap());
        assert!(db.is_prompt_processed("k1").unwrap());
        assert_eq!(db.prune_processed_prompts(200).unwrap(), 1);
        assert!(!db.is_prompt_processed("k1").unwrap());
        // node_cursor 只增不减。
        assert_eq!(db.get_node_cursor("bot-x").unwrap(), 0);
        db.set_node_cursor("bot-x", 5, 10).unwrap();
        db.set_node_cursor("bot-x", 3, 11).unwrap();
        assert_eq!(db.get_node_cursor("bot-x").unwrap(), 5);
        assert_eq!(
            db.latest_node_cursor().unwrap(),
            Some(("bot-x".to_string(), 5))
        );
        let cols: Vec<String> = db
            .conn
            .prepare("SELECT name FROM pragma_table_info('node_cursor') ORDER BY cid")
            .unwrap()
            .query_map([], |r| r.get::<_, String>(0))
            .unwrap()
            .collect::<Result<Vec<_>, _>>()
            .unwrap();
        assert_eq!(cols, vec!["bot_id", "last_sent_id", "updated_at"]);
        drop(db);
        let again = Db::open(&path).unwrap();
        assert_eq!(again.schema_version().unwrap(), SCHEMA_VERSION);
        drop(again);
        let _ = std::fs::remove_file(&path);
    }
    #[test]
    fn v8_database_migrates_to_v9_with_provider_rotation_columns() {
        let path = temp_db_path("migrate-v8-v9");
        {
            let conn = Connection::open(&path).unwrap();
            conn.execute_batch(SCHEMA_SQL).unwrap();
            for sql in [
                MIGRATION_V2_SQL,
                MIGRATION_V3_SQL,
                MIGRATION_V4_SQL,
                MIGRATION_V5_SQL,
                MIGRATION_V6_SQL,
                MIGRATION_V7_SQL,
                MIGRATION_V8_SQL,
            ] {
                conn.execute_batch(sql).unwrap();
            }
            conn.pragma_update(None, "user_version", 8).unwrap();
            conn.execute(
                "INSERT INTO providers (provider_id, protocol, base_url, model, sealed_api_key, sealed_auth_token, key_version, config_version, enabled, updated_at)
                 VALUES ('prov-legacy', 'openai-chat', 'http://127.0.0.1/v1', 'm', 'nv1:a:b', 'nv1:c:d', 2, 3, 1, 7)",
                [],
            )
            .unwrap();
        }
        let db = Db::open(&path).unwrap();
        assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
        assert_eq!(SCHEMA_VERSION, 12);
        let cols: Vec<String> = db
            .conn
            .prepare("SELECT name FROM pragma_table_info('providers') ORDER BY cid")
            .unwrap()
            .query_map([], |r| r.get::<_, String>(0))
            .unwrap()
            .collect::<Result<Vec<_>, _>>()
            .unwrap();
        for want in [
            "sealed_api_key_prev",
            "sealed_auth_token_prev",
            "key_version_prev",
            "prev_valid_until",
            "key_rotated_at",
            "key_expires_at",
        ] {
            assert!(cols.contains(&want.to_string()), "missing column {want}");
        }
        // 旧行保留密文/版本，轮转过渡期列取默认值（无过渡期）。
        let (kv, kv_prev, prev_until, rotated, expires): (i64, i64, Option<i64>, Option<i64>, Option<i64>) = db
            .conn
            .query_row(
                "SELECT key_version, key_version_prev, prev_valid_until, key_rotated_at, key_expires_at
                 FROM providers WHERE provider_id = 'prov-legacy'",
                [],
                |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?, r.get(3)?, r.get(4)?)),
            )
            .unwrap();
        assert_eq!(
            (kv, kv_prev, prev_until, rotated, expires),
            (2, 0, None, None, None)
        );
        drop(db);
        let again = Db::open(&path).unwrap();
        assert_eq!(again.schema_version().unwrap(), SCHEMA_VERSION);
        drop(again);
        let _ = std::fs::remove_file(&path);
    }

    /// R6 / O3a + O6a / R14：v9 旧库升级到当前 schema（含记忆表/FTS5 与 llm_usage），旧数据原样可读写。
    #[test]
    fn v9_database_migrates_with_memories_and_fts() {
        use crate::v2bot::memory;

        let path = temp_db_path("migrate-v9-v10");
        {
            let conn = Connection::open(&path).unwrap();
            conn.execute_batch(SCHEMA_SQL).unwrap();
            for sql in [
                MIGRATION_V2_SQL,
                MIGRATION_V3_SQL,
                MIGRATION_V4_SQL,
                MIGRATION_V5_SQL,
                MIGRATION_V6_SQL,
                MIGRATION_V7_SQL,
                MIGRATION_V8_SQL,
                MIGRATION_V9_SQL,
            ] {
                conn.execute_batch(sql).unwrap();
            }
            conn.pragma_update(None, "user_version", 9).unwrap();
            conn.execute(
                "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source)
                 VALUES ('legacy-v9', 'v9 老 bot', 1, 'w', '', 10, 'm', 2, 1700000000, 'local')",
                [],
            )
            .unwrap();
        }
        let db = Db::open(&path).unwrap();
        assert_eq!(db.schema_version().unwrap(), SCHEMA_VERSION);
        assert_eq!(SCHEMA_VERSION, 12);
        // 旧数据在。
        let bot = db.get_bot("legacy-v9").unwrap().unwrap();
        assert_eq!(bot.name, "v9 老 bot");
        assert_eq!(bot.source, "local");
        // 新对象就位：表 + FTS5 虚表 + 两个索引 + 三个触发器。
        let objs: Vec<String> = db
            .conn
            .prepare(
                "SELECT name FROM sqlite_master
                 WHERE name IN ('memories','memories_fts','idx_memories_bot_layer','idx_memories_live_key',
                                'memories_fts_ai','memories_fts_au','memories_fts_ad')
                 ORDER BY name",
            )
            .unwrap()
            .query_map([], |r| r.get::<_, String>(0))
            .unwrap()
            .collect::<Result<Vec<_>, _>>()
            .unwrap();
        assert_eq!(
            objs,
            vec![
                "idx_memories_bot_layer",
                "idx_memories_live_key",
                "memories",
                "memories_fts",
                "memories_fts_ad",
                "memories_fts_ai",
                "memories_fts_au",
            ]
        );
        let fts_sql: String = db
            .conn
            .query_row(
                "SELECT sql FROM sqlite_master WHERE name = 'memories_fts'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert!(fts_sql.contains("USING fts5"), "{fts_sql}");
        assert!(fts_sql.contains("trigram"), "{fts_sql}");

        // 新表可写、触发器同步到 FTS、软删除后从 FTS 移除。
        let row = memory::add(
            &db,
            &memory::NewMemory::new("legacy-v9", "projects", "k", "迁移后写入的记忆 alpha"),
            1_700_000_100,
        )
        .unwrap();
        let diag = memory::diagnose(&db).unwrap();
        assert!(diag.fts_present);
        assert_eq!(diag.fts_rows, 1);
        assert_eq!(diag.live_rows, 1);
        assert!(diag.integrity_ok);
        assert_eq!(
            memory::fts_match_ids(&db, "alpha").unwrap(),
            vec![row.id.clone()]
        );
        assert!(memory::forget(&db, &row.id, 1_700_000_200).unwrap());
        let diag = memory::diagnose(&db).unwrap();
        assert_eq!(diag.fts_rows, 0);
        assert_eq!(diag.deleted_rows, 1);
        assert!(memory::fts_match_ids(&db, "alpha").unwrap().is_empty());

        // CHECK 约束拒绝非法层；活 key 唯一索引拒绝重复。
        let bad_layer = db.conn.execute(
            "INSERT INTO memories (id, bot_id, layer, key, content, source, provenance, created_at, updated_at)
             VALUES ('m-bad', 'legacy-v9', 'facts', '', 'x', 'api', '', 1, 1)",
            [],
        );
        assert!(bad_layer.is_err(), "layer CHECK 应拒绝 facts");
        db.conn
            .execute(
                "INSERT INTO memories (id, bot_id, layer, key, content, source, provenance, created_at, updated_at)
                 VALUES ('m-1', 'legacy-v9', 'profile', 'dup', 'x', 'api', '', 2, 2)",
                [],
            )
            .unwrap();
        // 第二条同名活 key 被唯一索引拦住。
        let dup_err = db.conn.execute(
            "INSERT INTO memories (id, bot_id, layer, key, content, source, provenance, created_at, updated_at)
             VALUES ('m-2', 'legacy-v9', 'profile', 'dup', 'x', 'api', '', 3, 3)",
            [],
        );
        assert!(dup_err.is_err(), "idx_memories_live_key 应拒绝重复活 key");
        // 软删后可复用同 key。
        db.conn
            .execute("UPDATE memories SET deleted_at = 9 WHERE id = 'm-1'", [])
            .unwrap();
        db.conn
            .execute(
                "INSERT INTO memories (id, bot_id, layer, key, content, source, provenance, created_at, updated_at)
                 VALUES ('m-4', 'legacy-v9', 'profile', 'dup', 'y', 'api', '', 4, 4)",
                [],
            )
            .unwrap();

        drop(db);
        let again = Db::open(&path).unwrap();
        assert_eq!(again.schema_version().unwrap(), SCHEMA_VERSION);
        assert!(memory::diagnose(&again).unwrap().integrity_ok);
        drop(again);
        let _ = std::fs::remove_file(&path);
    }
}
