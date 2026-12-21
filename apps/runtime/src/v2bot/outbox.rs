//! 离线发件箱状态机（M2.3）：`pending → sent` / `pending → failed`，可重试退避与裁剪。
//!
//! 本模块只操作本地 SQLite，不做任何网络传输（M3 同步层复用这里的接口）。
//! 状态只有三种：`pending`（含退避等待）、`sent`、`failed`，不新增 `retry` 状态，
//! 重试由 `attempts` 与 `next_attempt_at` 表达，避免状态爆炸。
//!
//! - 投递：`drain` 按 id 升序取到期事件（限 `batchSize`），不修改状态；
//! - 成功：`mark_sent(ids, now)` 写 `status='sent'` 与 `sent_at`；
//! - 可重试失败：`mark_retry` 递增 `attempts` 并按指数退避写 `next_attempt_at`；
//! - 永久失败：`mark_retry` 达到 `maxAttempts` 或显式 `mark_failed`，转 `failed` 终态；
//! - 裁剪：`prune` 只删 `sent`（`retentionDays` / `maxRows` 仅约束 `sent`），
//!   `pending`/`failed` 永不自动删除，避免丢事件。

use serde_json::{json, Value};

use super::db::{Db, OutboxRow};
use super::{V2Error, V2Result};

/// 单次导出/持久化错误摘要的最大字节数（按字符边界截断）。
pub const MAX_ERROR_BYTES: usize = 500;

/// 退避上限（秒）：即使 `attempts` 很大也不会把 `next_attempt_at` 推到无限远。
pub const MAX_BACKOFF_SEC: u64 = 86_400;

/// `drain` 的投递租约（秒）：窗口内重复 drain 不重复返回，未 ack 到期后重新可见。
pub const DRAIN_LEASE_SEC: u64 = 60;

/// outbox 运维参数（`v2bot.outbox`），默认值与 `docs/v2.md` 一致。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct OutboxConfig {
    pub batch_size: usize,
    pub max_rows: usize,
    pub retention_days: u64,
    pub max_attempts: i64,
    pub backoff_sec: u64,
}

impl Default for OutboxConfig {
    fn default() -> Self {
        Self {
            batch_size: 100,
            max_rows: 10_000,
            retention_days: 7,
            max_attempts: 5,
            backoff_sec: 60,
        }
    }
}

/// 一条出站事件（`payload` 已解析为 JSON）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct OutboxEvent {
    pub id: i64,
    pub event_id: String,
    pub event_type: String,
    pub bot_id: String,
    pub session_id: String,
    pub payload: Value,
    pub status: String,
    pub attempts: i64,
    pub next_attempt_at: Option<i64>,
    pub last_error: Option<String>,
    pub created_at: i64,
    pub sent_at: Option<i64>,
}

impl From<OutboxRow> for OutboxEvent {
    fn from(row: OutboxRow) -> Self {
        let payload = serde_json::from_str(&row.payload)
            .unwrap_or_else(|_| Value::String(row.payload.clone()));
        Self {
            id: row.id,
            event_id: row.event_id,
            event_type: row.event_type,
            bot_id: row.bot_id,
            session_id: row.session_id,
            payload,
            status: row.status,
            attempts: row.attempts,
            next_attempt_at: row.next_attempt_at,
            last_error: row.last_error,
            created_at: row.created_at,
            sent_at: row.sent_at,
        }
    }
}

/// `mark_retry` 的结果：要么安排了下一次退避，要么已耗尽转 `failed`。
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum RetryOutcome {
    Scheduled { attempts: i64, next_attempt_at: i64 },
    Failed { attempts: i64 },
}

/// 各状态计数与最老 pending 时间（供 `--v2-outbox status` 与诊断）。
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct OutboxSummary {
    pub pending: i64,
    pub sent: i64,
    pub failed: i64,
    pub oldest_pending_at: Option<i64>,
    /// `attempts` 分布：`(attempts, 行数)`，按 attempts 升序。
    pub attempts_histogram: Vec<(i64, i64)>,
}

/// 取到期事件（`pending` 且无退避或已到点），按 id 升序、最多 `cfg.batch_size` 条。
///
/// 返回的事件会被打上 [`DRAIN_LEASE_SEC`] 的投递租约（写 `next_attempt_at`），
/// 因此同一租约窗口内重复 `drain` 不会拿到同一批事件；租约到期仍未 `mark_sent`
/// 的事件会重新可见（至少一次投递）。调用方必须在投递成功后显式 `mark_sent`，
/// 失败时调用 `mark_retry`（重置为退避时刻）/ `mark_failed`。
pub fn drain(db: &Db, cfg: &OutboxConfig, now: i64) -> V2Result<Vec<OutboxEvent>> {
    let limit = cfg.batch_size.min(i64::MAX as usize) as i64;
    let rows = db.outbox_due(now, limit)?;
    let lease_until = now + DRAIN_LEASE_SEC as i64;
    for row in &rows {
        db.lease_outbox(row.id, lease_until)?;
    }
    Ok(rows
        .into_iter()
        .map(|mut row| {
            row.next_attempt_at = Some(lease_until);
            OutboxEvent::from(row)
        })
        .collect())
}

/// 标记已投递；只对 `pending` 行生效，重复 ack 幂等（返回本次变更条数）。
pub fn mark_sent(db: &Db, ids: &[i64], now: i64) -> V2Result<usize> {
    db.mark_outbox_sent(ids, now)
}

/// 记录一次可重试失败。
///
/// - `attempts = 当前 attempts + 1`；
/// - 达到 `maxAttempts` → 转 `failed`（`last_error` 截断、清空 `next_attempt_at`）；
/// - 否则保持 `pending`，`next_attempt_at = now + min(backoffSec * 2^(attempts-1), 24h)`。
pub fn mark_retry(
    db: &Db,
    cfg: &OutboxConfig,
    id: i64,
    last_error: &str,
    now: i64,
) -> V2Result<RetryOutcome> {
    let row = db
        .outbox_get(id)?
        .ok_or_else(|| V2Error::Db(format!("outbox row {id} not found")))?;
    if row.status != "pending" {
        return Err(V2Error::Db(format!(
            "outbox row {id} is {}, only pending can retry",
            row.status
        )));
    }
    let attempts = row.attempts + 1;
    let error = truncate_error(last_error);
    if attempts >= cfg.max_attempts {
        db.mark_outbox_failed(id, attempts, &error)?;
        return Ok(RetryOutcome::Failed { attempts });
    }
    let next_attempt_at = now + backoff_secs(cfg.backoff_sec, attempts);
    db.mark_outbox_retry(id, attempts, next_attempt_at, &error)?;
    Ok(RetryOutcome::Scheduled {
        attempts,
        next_attempt_at,
    })
}

/// 直接标记永久失败（供人工排障/不可重试错误）；`attempts` 保持不变。
pub fn mark_failed(db: &Db, id: i64, last_error: &str, _now: i64) -> V2Result<usize> {
    let attempts = db.outbox_get(id)?.map(|r| r.attempts).unwrap_or(0);
    db.mark_outbox_failed(id, attempts, &truncate_error(last_error))
}

/// 只裁剪已投递事件：`sent_at < now - retentionDays*86400`，且只保留最新 `maxRows` 条。
/// `pending`/`failed` 永不删除；返回删除条数。
pub fn prune(db: &Db, cfg: &OutboxConfig, now: i64) -> V2Result<usize> {
    let retention_secs = cfg.retention_days.min(i64::MAX as u64 / 86_400) as i64 * 86_400;
    let cutoff = now - retention_secs;
    let max_rows = cfg.max_rows.min(i64::MAX as usize) as i64;
    db.prune_outbox_sent(cutoff, max_rows)
}

/// 导出 JSONL（每行一个事件，按 id 升序，最多 `limit` 条），可选按状态过滤。
///
/// 输出直接写 stdout 由调用方决定，不落文件；payload 由 M1 起就不含模型密钥。
pub fn export_jsonl(db: &Db, status: Option<&str>, limit: usize) -> V2Result<String> {
    let limit = limit.min(i64::MAX as usize) as i64;
    let rows = db.outbox_listing(status, limit)?;
    let mut out = String::new();
    for row in rows {
        let event = OutboxEvent::from(row);
        let payload = match &event.payload {
            Value::String(raw) => {
                serde_json::from_str(raw).unwrap_or_else(|_| Value::String(raw.clone()))
            }
            other => other.clone(),
        };
        let mut line = json!({
            "id": event.id,
            "eventId": event.event_id,
            "type": event.event_type,
            "botId": event.bot_id,
            "sessionId": event.session_id,
            "payload": payload,
            "status": event.status,
            "attempts": event.attempts,
            "createdAt": event.created_at,
        });
        if let Some(next) = event.next_attempt_at {
            line["nextAttemptAt"] = json!(next);
        }
        if let Some(err) = &event.last_error {
            line["lastError"] = json!(err);
        }
        if let Some(sent) = event.sent_at {
            line["sentAt"] = json!(sent);
        }
        out.push_str(&line.to_string());
        out.push('\n');
    }
    Ok(out)
}

/// 各状态计数、最老 pending 时间与 attempts 分布。
pub fn summary(db: &Db) -> V2Result<OutboxSummary> {
    let mut pending = 0i64;
    let mut sent = 0i64;
    let mut failed = 0i64;
    let mut oldest_pending_at: Option<i64> = None;
    let mut histogram: Vec<(i64, i64)> = Vec::new();
    for row in db.outbox_rows()? {
        match row.status.as_str() {
            "pending" => {
                pending += 1;
                oldest_pending_at = Some(match oldest_pending_at {
                    Some(prev) => prev.min(row.created_at),
                    None => row.created_at,
                });
            }
            "sent" => sent += 1,
            "failed" => failed += 1,
            _ => {}
        }
        match histogram.iter_mut().find(|(a, _)| *a == row.attempts) {
            Some((_, count)) => *count += 1,
            None => histogram.push((row.attempts, 1)),
        }
    }
    histogram.sort_by_key(|(attempts, _)| *attempts);
    Ok(OutboxSummary {
        pending,
        sent,
        failed,
        oldest_pending_at,
        attempts_histogram: histogram,
    })
}

/// 截断错误摘要到 [`MAX_ERROR_BYTES`] 字节以内（不切坏 UTF-8 字符）。
pub fn truncate_error(text: &str) -> String {
    if text.len() <= MAX_ERROR_BYTES {
        return text.to_string();
    }
    let mut end = 0usize;
    for (idx, ch) in text.char_indices() {
        if idx + ch.len_utf8() > MAX_ERROR_BYTES {
            break;
        }
        end = idx + ch.len_utf8();
    }
    text[..end].to_string()
}

/// 指数退避秒数：`backoffSec * 2^(attempts-1)`，上限 [`MAX_BACKOFF_SEC`]。
fn backoff_secs(backoff_sec: u64, attempts: i64) -> i64 {
    let shift = (attempts - 1).clamp(0, 20) as u32;
    let base = backoff_sec.min(MAX_BACKOFF_SEC);
    base.saturating_mul(1u64 << shift).min(MAX_BACKOFF_SEC) as i64
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn truncate_keeps_utf8_boundary() {
        let text = "错".repeat(400);
        let cut = truncate_error(&text);
        assert!(cut.len() <= MAX_ERROR_BYTES);
        assert!(cut.is_char_boundary(cut.len()));
        assert_eq!(truncate_error("short"), "short");
    }

    #[test]
    fn backoff_doubles_and_caps() {
        assert_eq!(backoff_secs(30, 1), 30);
        assert_eq!(backoff_secs(30, 2), 60);
        assert_eq!(backoff_secs(30, 3), 120);
        assert_eq!(backoff_secs(3600, 10), MAX_BACKOFF_SEC as i64);
        assert_eq!(backoff_secs(MAX_BACKOFF_SEC, 1), MAX_BACKOFF_SEC as i64);
    }

    #[test]
    fn default_config_matches_docs() {
        let cfg = OutboxConfig::default();
        assert_eq!(cfg.batch_size, 100);
        assert_eq!(cfg.max_rows, 10_000);
        assert_eq!(cfg.retention_days, 7);
        assert_eq!(cfg.max_attempts, 5);
        assert_eq!(cfg.backoff_sec, 60);
    }
}
