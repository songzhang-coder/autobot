//! 本地 SQLite（`rusqlite` + bundled）：表结构、DAO、幂等与重启恢复。
//!
//! M1 只写本地库，不上报网关；`outbox` 是离线发件箱，M3 起由同步层消费。

use rusqlite::{params, Connection, OptionalExtension};
use serde_json::Value;

use super::{V2Error, V2Result};

pub const SCHEMA_VERSION: i64 = 2;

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

/// 按版本顺序执行的迁移表；新库执行 1+2，旧 v1 库只执行 2。
pub const MIGRATIONS: &[(i64, &str)] = &[(1, SCHEMA_SQL), (2, MIGRATION_V2_SQL)];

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
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct MessageRow {
    pub id: i64,
    pub role: String,
    pub content: String,
    pub tool_calls: Option<String>,
    pub tool_call_id: Option<String>,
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

    pub fn upsert_bot(&self, bot: &BotRow) -> V2Result<()> {
        self.conn.execute(
            r#"INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source)
               VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)
               ON CONFLICT(bot_id) DO UPDATE SET
                 name = excluded.name, enabled = excluded.enabled,
                 wake_text = excluded.wake_text, wake_cron = excluded.wake_cron,
                 next_wake_at = excluded.next_wake_at, model = excluded.model,
                 config_version = excluded.config_version, updated_at = excluded.updated_at,
                 source = excluded.source"#,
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
        Ok(())
    }

    pub fn get_bot(&self, bot_id: &str) -> V2Result<Option<BotRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source
             FROM bots WHERE bot_id = ?1",
        )?;
        let row = stmt.query_row(params![bot_id], map_bot).optional()?;
        Ok(row)
    }

    pub fn due_bots(&self, now: i64) -> V2Result<Vec<BotRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source
             FROM bots
             WHERE enabled = 1 AND next_wake_at IS NOT NULL AND next_wake_at <= ?1
             ORDER BY next_wake_at ASC",
        )?;
        let rows = stmt
            .query_map(params![now], map_bot)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
    }

    /// 列出全部本地 bot（按 bot_id 升序），供引导/诊断使用。
    pub fn list_bots(&self) -> V2Result<Vec<BotRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source
             FROM bots ORDER BY bot_id ASC",
        )?;
        let rows = stmt
            .query_map([], map_bot)?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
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
        let changed = self.conn.execute(
            "INSERT OR IGNORE INTO wake_runs (wake_id, bot_id, session_id, trigger, scheduled_at, started_at, status)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, 'running')",
            params![wake_id, bot_id, session_id, trigger, scheduled_at, now],
        )?;
        Ok(changed > 0)
    }

    pub fn finish_wake(&self, wake_id: &str, status: &str, now: i64) -> V2Result<()> {
        self.conn.execute(
            "UPDATE wake_runs SET status = ?2, finished_at = ?3 WHERE wake_id = ?1",
            params![wake_id, status, now],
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
                "UPDATE wake_runs SET status = 'failed', finished_at = ?2 WHERE wake_id = ?1",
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

    pub fn latest_session(&self, bot_id: &str) -> V2Result<Option<String>> {
        let mut stmt = self.conn.prepare(
            "SELECT session_id FROM sessions WHERE bot_id = ?1 ORDER BY updated_at DESC, created_at DESC LIMIT 1",
        )?;
        Ok(stmt
            .query_row(params![bot_id], |r| r.get::<_, String>(0))
            .optional()?)
    }

    pub fn create_session(&self, bot_id: &str, now: i64) -> V2Result<String> {
        for attempt in 0..4 {
            let session_id = next_session_id(now, attempt);
            let changed = self.conn.execute(
                "INSERT OR IGNORE INTO sessions (session_id, bot_id, title, kind, created_at, updated_at)
                 VALUES (?1, ?2, '', 'bot', ?3, ?3)",
                params![session_id, bot_id, now],
            )?;
            if changed > 0 {
                return Ok(session_id);
            }
        }
        Err(V2Error::Db("could not allocate a session id".into()))
    }

    pub fn touch_session(&self, session_id: &str, now: i64) -> V2Result<()> {
        self.conn.execute(
            "UPDATE sessions SET updated_at = ?2 WHERE session_id = ?1",
            params![session_id, now],
        )?;
        Ok(())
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
        self.conn.execute(
            "INSERT INTO messages (session_id, role, content, tool_calls, tool_call_id, wake_id, created_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)",
            params![session_id, role, content, tool_calls, tool_call_id, wake_id, now],
        )?;
        Ok(self.conn.last_insert_rowid())
    }

    pub fn messages_tail(&self, session_id: &str, limit: i64) -> V2Result<Vec<MessageRow>> {
        let limit = limit.max(0);
        if limit == 0 {
            return Ok(Vec::new());
        }
        let mut stmt = self.conn.prepare(
            "SELECT id, role, content, tool_calls, tool_call_id FROM messages
             WHERE session_id = ?1 ORDER BY id DESC LIMIT ?2",
        )?;
        let mut rows: Vec<MessageRow> = stmt
            .query_map(params![session_id, limit], |r| {
                Ok(MessageRow {
                    id: r.get(0)?,
                    role: r.get(1)?,
                    content: r.get(2)?,
                    tool_calls: r.get(3)?,
                    tool_call_id: r.get(4)?,
                })
            })?
            .collect::<Result<Vec<_>, _>>()?;
        rows.reverse();
        Ok(rows)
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

    pub fn outbox_types(&self) -> V2Result<Vec<String>> {
        let mut stmt = self
            .conn
            .prepare("SELECT type FROM outbox ORDER BY id ASC")?;
        let rows = stmt
            .query_map([], |r| r.get::<_, String>(0))?
            .collect::<Result<Vec<_>, _>>()?;
        Ok(rows)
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
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Counts {
    pub messages: i64,
    pub outbox: i64,
    pub wake_runs: i64,
    pub sessions: i64,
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
    fn v1_database_migrates_to_v2_with_source_column() {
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
        assert_eq!(db.list_bots().unwrap().len(), 1);
        drop(db);
        // 幂等：再次打开不重复执行迁移，也不报错。
        let again = Db::open(&path).unwrap();
        assert_eq!(again.schema_version().unwrap(), SCHEMA_VERSION);
        drop(again);
        let _ = std::fs::remove_file(&path);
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
}
