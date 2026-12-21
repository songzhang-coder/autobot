//! M3.3：网关下发的 bot 分配/配置/撤销在 runtime 本地的应用规则。
//!
//! 规则（规划 §4.3 / M3-D5）：
//! - `bot.assign`：整包写入本地 `bots`（`source='gateway'`、`configVersion`、租约字段）；
//! - `bot.config`：按 `patch` 合并，`configVersion` 必须严格递增，旧版本忽略（`Stale`）；
//! - `bot.revoke`：停调度（`enabled=0`、`next_wake_at=NULL`），保留会话/消息/outbox；
//! - `source='local'` 的本地 bot 永远不被网关下发覆盖；
//! - 同一 `configVersion` 重发幂等（不重复写库、不清空既有运行态与历史会话）。

use serde_json::Value;

use crate::v2bot::config::DEFAULT_TZ_OFFSET_MINUTES;
use crate::v2bot::cron::{self, CronEntry};
use crate::v2bot::db::{BotRow, Db};
use crate::v2bot::onboarding::encode_wake_cron;
use crate::v2bot::protocol::Envelope;
use crate::v2bot::{V2Error, V2Result};

/// 网关未给 `leaseSec` 时的默认租约（秒）。
pub const DEFAULT_LEASE_SEC: i64 = 90;
pub const SOURCE_GATEWAY: &str = "gateway";
pub const SOURCE_LOCAL: &str = "local";

/// 一次下发的应用结果。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum AssignAction {
    /// 新建 gateway bot。
    Created,
    /// 已有 gateway bot 升级到更高 `configVersion`。
    Updated,
    /// 同一 `configVersion` 重发：幂等，不写库。
    Unchanged,
    /// 低于本地记录版本：忽略并回 `bot.state{rejected:"stale"}`。
    Stale,
    /// 同 id 本地 `source='local'` bot：不覆盖。
    SkippedLocal,
    /// `bot.revoke` 已停止调度。
    Revoked,
    /// 未知/不存在的 bot 或无效帧：忽略。
    Ignored,
}

impl AssignAction {
    pub fn as_str(self) -> &'static str {
        match self {
            AssignAction::Created => "created",
            AssignAction::Updated => "updated",
            AssignAction::Unchanged => "unchanged",
            AssignAction::Stale => "stale",
            AssignAction::SkippedLocal => "skipped_local",
            AssignAction::Revoked => "revoked",
            AssignAction::Ignored => "ignored",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ApplyOutcome {
    pub bot_id: String,
    pub config_version: i64,
    pub action: AssignAction,
}

impl ApplyOutcome {
    pub fn is_stale(&self) -> bool {
        self.action == AssignAction::Stale
    }
}

/// 下发帧中可选的 bot 配置字段（缺省表示沿用本地现有值）。
#[derive(Debug, Default, Clone)]
struct BotFields {
    name: Option<String>,
    enabled: Option<bool>,
    model: Option<String>,
    wake_text: Option<String>,
    wake_cron: Option<(String, Vec<CronEntry>)>,
}

fn parse_wake_cron_value(value: &Value) -> V2Result<Option<(String, Vec<CronEntry>)>> {
    let raw = match value {
        Value::Array(_) => value.to_string(),
        Value::String(s) => s.clone(),
        _ => return Ok(None),
    };
    let entries = cron::parse_wake_cron(&raw);
    let encoded = encode_wake_cron(&entries)?;
    Ok(Some((encoded, entries)))
}

fn parse_bot_fields(value: &Value) -> V2Result<BotFields> {
    let Some(obj) = value.as_object() else {
        return Err(V2Error::Config("bot fields must be an object".into()));
    };
    let mut fields = BotFields::default();
    if let Some(v) = obj.get("name").and_then(Value::as_str) {
        fields.name = Some(v.to_string());
    }
    if let Some(v) = obj.get("enabled").and_then(Value::as_bool) {
        fields.enabled = Some(v);
    }
    if let Some(v) = obj.get("model").and_then(Value::as_str) {
        fields.model = Some(v.to_string());
    }
    if let Some(v) = obj.get("wakeText").and_then(Value::as_str) {
        fields.wake_text = Some(v.to_string());
    }
    if let Some(v) = obj.get("wakeCron") {
        fields.wake_cron = parse_wake_cron_value(v)?;
    }
    Ok(fields)
}

fn data_bot_id(env: &Envelope) -> String {
    let from_data = env
        .data
        .get("botId")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string);
    match from_data {
        Some(id) => id,
        None => env.bot_id.as_deref().unwrap_or("").trim().to_string(),
    }
}

fn data_version(env: &Envelope, msg: &str) -> V2Result<i64> {
    env.data
        .get("configVersion")
        .and_then(Value::as_i64)
        .ok_or_else(|| V2Error::Config(format!("{msg} missing configVersion")))
}

fn data_lease_sec(env: &Envelope) -> i64 {
    env.data
        .get("leaseSec")
        .and_then(Value::as_i64)
        .filter(|v| *v > 0)
        .unwrap_or(DEFAULT_LEASE_SEC)
        .clamp(1, 3600)
}

fn build_row(
    bot_id: String,
    prev: Option<&BotRow>,
    fields: &BotFields,
    version: i64,
    node_id: &str,
    lease_sec: i64,
    now: i64,
    tz_offset_minutes: i32,
) -> V2Result<BotRow> {
    let name = fields
        .name
        .clone()
        .unwrap_or_else(|| prev.map(|p| p.name.clone()).unwrap_or_default());
    let enabled = fields
        .enabled
        .unwrap_or_else(|| prev.map(|p| p.enabled).unwrap_or(true));
    let model = fields
        .model
        .clone()
        .unwrap_or_else(|| prev.map(|p| p.model.clone()).unwrap_or_default());
    let wake_text = fields
        .wake_text
        .clone()
        .unwrap_or_else(|| prev.map(|p| p.wake_text.clone()).unwrap_or_default());
    let (wake_cron, entries, cron_changed) = match &fields.wake_cron {
        Some((encoded, entries)) => {
            let changed = prev.map(|p| p.wake_cron != *encoded).unwrap_or(true);
            (encoded.clone(), entries.clone(), changed)
        }
        None => {
            let raw = prev.map(|p| p.wake_cron.clone()).unwrap_or_default();
            let entries = cron::parse_wake_cron(&raw);
            (raw, entries, false)
        }
    };
    let enabled_changed = prev.map(|p| p.enabled != enabled).unwrap_or(true);
    let schedule_changed = enabled_changed || cron_changed;
    let prev_next = prev.and_then(|p| p.next_wake_at);
    let next_wake_at = if !enabled {
        None
    } else if entries.is_empty() {
        if prev.is_some() && !schedule_changed {
            prev_next
        } else {
            None
        }
    } else if schedule_changed || prev_next.is_none() {
        cron::next_due(&entries, now, tz_offset_minutes)
    } else {
        prev_next
    };
    Ok(BotRow {
        bot_id,
        name,
        enabled,
        wake_text,
        wake_cron,
        next_wake_at,
        model,
        config_version: version,
        updated_at: now,
        source: SOURCE_GATEWAY.to_string(),
        sleep_until: prev.and_then(|p| p.sleep_until),
        sleep_text: prev.map(|p| p.sleep_text.clone()).unwrap_or_default(),
        next_retry_at: prev.and_then(|p| p.next_retry_at),
        retry_count: prev.map(|p| p.retry_count).unwrap_or(0),
        last_wake_at: prev.and_then(|p| p.last_wake_at),
        owner_node_id: node_id.to_string(),
        lease_expires_at: Some(now + lease_sec),
        lease_sec,
    })
}

/// 应用 `bot.assign`：整包写入本地 `bots`（`source='gateway'`）。
pub fn apply_bot_assign(
    db: &Db,
    node_id: &str,
    env: &Envelope,
    now: i64,
    tz_offset_minutes: i32,
) -> V2Result<ApplyOutcome> {
    let bot_id = data_bot_id(env);
    if bot_id.is_empty() {
        return Err(V2Error::Config("bot.assign missing botId".into()));
    }
    let version = data_version(env, "bot.assign")?;
    let lease_sec = data_lease_sec(env);
    let bot_value = env
        .data
        .get("bot")
        .ok_or_else(|| V2Error::Config("bot.assign missing bot".into()))?;
    let fields = parse_bot_fields(bot_value)?;
    let existing = db.get_bot(&bot_id)?;
    if let Some(prev) = &existing {
        if prev.source == SOURCE_LOCAL {
            return Ok(ApplyOutcome {
                bot_id,
                config_version: prev.config_version,
                action: AssignAction::SkippedLocal,
            });
        }
        if prev.config_version > version {
            return Ok(ApplyOutcome {
                bot_id,
                config_version: prev.config_version,
                action: AssignAction::Stale,
            });
        }
        if prev.config_version == version {
            return Ok(ApplyOutcome {
                bot_id,
                config_version: prev.config_version,
                action: AssignAction::Unchanged,
            });
        }
    }
    let row = build_row(
        bot_id.clone(),
        existing.as_ref(),
        &fields,
        version,
        node_id,
        lease_sec,
        now,
        tz_offset_minutes,
    )?;
    db.upsert_bot(&row)?;
    Ok(ApplyOutcome {
        bot_id,
        config_version: version,
        action: if existing.is_some() {
            AssignAction::Updated
        } else {
            AssignAction::Created
        },
    })
}

/// 应用 `bot.config`：按 `patch` 合并到已有 gateway bot（`configVersion` 严格递增）。
pub fn apply_bot_config(
    db: &Db,
    node_id: &str,
    env: &Envelope,
    now: i64,
    tz_offset_minutes: i32,
) -> V2Result<ApplyOutcome> {
    let bot_id = data_bot_id(env);
    if bot_id.is_empty() {
        return Err(V2Error::Config("bot.config missing botId".into()));
    }
    let version = data_version(env, "bot.config")?;
    let lease_sec = data_lease_sec(env);
    let patch = env
        .data
        .get("patch")
        .ok_or_else(|| V2Error::Config("bot.config missing patch".into()))?;
    let fields = parse_bot_fields(patch)?;
    let Some(prev) = db.get_bot(&bot_id)? else {
        return Ok(ApplyOutcome {
            bot_id,
            config_version: 0,
            action: AssignAction::Ignored,
        });
    };
    if prev.source == SOURCE_LOCAL {
        return Ok(ApplyOutcome {
            bot_id,
            config_version: prev.config_version,
            action: AssignAction::SkippedLocal,
        });
    }
    if prev.config_version > version {
        return Ok(ApplyOutcome {
            bot_id,
            config_version: prev.config_version,
            action: AssignAction::Stale,
        });
    }
    if prev.config_version == version {
        return Ok(ApplyOutcome {
            bot_id,
            config_version: prev.config_version,
            action: AssignAction::Unchanged,
        });
    }
    let row = build_row(
        bot_id.clone(),
        Some(&prev),
        &fields,
        version,
        node_id,
        lease_sec,
        now,
        tz_offset_minutes,
    )?;
    db.upsert_bot(&row)?;
    Ok(ApplyOutcome {
        bot_id,
        config_version: version,
        action: AssignAction::Updated,
    })
}

/// 应用 `bot.revoke`：立即停止调度（`enabled=0`、`next_wake_at=NULL`、清租约），保留数据。
pub fn apply_bot_revoke(db: &Db, env: &Envelope, now: i64) -> V2Result<ApplyOutcome> {
    let bot_id = data_bot_id(env);
    if bot_id.is_empty() {
        return Ok(ApplyOutcome {
            bot_id,
            config_version: 0,
            action: AssignAction::Ignored,
        });
    }
    let Some(mut prev) = db.get_bot(&bot_id)? else {
        return Ok(ApplyOutcome {
            bot_id,
            config_version: 0,
            action: AssignAction::Ignored,
        });
    };
    if prev.source == SOURCE_LOCAL {
        return Ok(ApplyOutcome {
            bot_id,
            config_version: prev.config_version,
            action: AssignAction::SkippedLocal,
        });
    }
    if !prev.enabled
        && prev.next_wake_at.is_none()
        && prev.owner_node_id.is_empty()
        && prev.lease_expires_at.is_none()
    {
        return Ok(ApplyOutcome {
            bot_id,
            config_version: prev.config_version,
            action: AssignAction::Unchanged,
        });
    }
    prev.enabled = false;
    prev.next_wake_at = None;
    prev.owner_node_id.clear();
    prev.lease_expires_at = None;
    prev.updated_at = now;
    db.upsert_bot(&prev)?;
    Ok(ApplyOutcome {
        bot_id,
        config_version: prev.config_version,
        action: AssignAction::Revoked,
    })
}

/// 按消息类型分发 `bot.assign` / `bot.config` / `bot.revoke`；其它类型返回 `None`。
pub fn apply_bot_frame(
    db: &Db,
    node_id: &str,
    env: &Envelope,
    now: i64,
    tz_offset_minutes: i32,
) -> V2Result<Option<ApplyOutcome>> {
    let outcome = match env.msg_type {
        crate::v2bot::protocol::MessageType::BotAssign => {
            apply_bot_assign(db, node_id, env, now, tz_offset_minutes)?
        }
        crate::v2bot::protocol::MessageType::BotConfig => {
            apply_bot_config(db, node_id, env, now, tz_offset_minutes)?
        }
        crate::v2bot::protocol::MessageType::BotRevoke => apply_bot_revoke(db, env, now)?,
        _ => return Ok(None),
    };
    Ok(Some(outcome))
}

/// 默认时区（供测试/默认 NodeSession 使用）。
pub fn default_tz_offset() -> i32 {
    DEFAULT_TZ_OFFSET_MINUTES
}
