//! M3.4 + M5.4：runtime 本地 `providers` 表读写（schema v9）。
//!
//! - 远端下发的 `provider.config` 先用会话密钥解开，再用节点 token 派生的**本地密钥**
//!   （`HKDF(token, info="autobot-v2-provider-v1")`）二次加密后落库：
//!   DB 里只出现 `nv1:` 密文与非敏感元数据（`protocol`/`base_url`/`model`/版本/时间）；
//! - token 不写 DB；没有 token 时无法解密 → 返回 `provider 未解锁`；
//! - 凭据明文只在内存短暂存在（`resolve_llm_config` 返回的 `LlmConfig`），
//!   错误信息与日志不包含 token、明文凭据或密文；
//! - M5.4 / S6：凭据轮转时把上一版密文挪到 `*_prev` 列并写入 `prev_valid_until`
//!   （`now + keyRotationGraceSec`，默认 3600s）。当前密文解不开且仍在过渡期内
//!   → 回退上一版并打一条 `phase=provider-fallback` 告警日志；过期后不回退。

use rusqlite::OptionalExtension;

use crate::v2bot::config::LlmConfig;
use crate::v2bot::crypto::{derive_local_key, local_provider_aad, open_with_key, seal_with_key};
use crate::v2bot::db::Db;
use crate::v2bot::{format_ts, now_secs, V2Error, V2Result};

/// 无 token（或 token 为空）时的固定错误文案。
pub const ERR_PROVIDER_LOCKED: &str = "provider 未解锁";

/// M5.4 / S6：key 到期前告警阈值（天），与 Go 侧 `ProviderKeyExpiryWarnDays` 一致。
pub const PROVIDER_KEY_WARN_DAYS: i64 = 14;

/// `providers` 表一行（`sealed_*` 为本地密钥加密后的 `nv1:` 密文，仅在内存出现）。
#[derive(Clone, PartialEq, Eq)]
pub struct ProviderRow {
    pub provider_id: String,
    pub protocol: String,
    pub base_url: String,
    pub model: String,
    pub sealed_api_key: String,
    pub sealed_auth_token: String,
    pub key_version: i64,
    pub config_version: i64,
    pub enabled: bool,
    pub updated_at: i64,
    /// M5.4 / S6：上一版凭据密文与过渡期（轮转时保留一个版本）。
    pub sealed_api_key_prev: String,
    pub sealed_auth_token_prev: String,
    pub key_version_prev: i64,
    pub prev_valid_until: Option<i64>,
    pub key_rotated_at: Option<i64>,
    pub key_expires_at: Option<i64>,
}

impl std::fmt::Debug for ProviderRow {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("ProviderRow")
            .field("provider_id", &self.provider_id)
            .field("protocol", &self.protocol)
            .field("base_url", &self.base_url)
            .field("model", &self.model)
            .field("sealed_api_key", &"<redacted>")
            .field("sealed_auth_token", &"<redacted>")
            .field("sealed_api_key_prev", &"<redacted>")
            .field("sealed_auth_token_prev", &"<redacted>")
            .field("key_version", &self.key_version)
            .field("key_version_prev", &self.key_version_prev)
            .field("config_version", &self.config_version)
            .field("enabled", &self.enabled)
            .field("updated_at", &self.updated_at)
            .field("prev_valid_until", &self.prev_valid_until)
            .field("key_rotated_at", &self.key_rotated_at)
            .field("key_expires_at", &self.key_expires_at)
            .finish()
    }
}

/// 一次 `provider.config` 的应用结果（幂等语义与 bot 配置对齐）。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ProviderApplyAction {
    /// 首次写入。
    Created,
    /// 更高版本或元数据变化：覆盖更新。
    Updated,
    /// 同 `configVersion` + 同 `keyVersion` + 同元数据且启用：幂等，不写库。
    Unchanged,
    /// 低于本地 `configVersion` 或低于本地 `keyVersion`：忽略。
    Stale,
}

impl ProviderApplyAction {
    pub fn as_str(self) -> &'static str {
        match self {
            ProviderApplyAction::Created => "created",
            ProviderApplyAction::Updated => "updated",
            ProviderApplyAction::Unchanged => "unchanged",
            ProviderApplyAction::Stale => "stale",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProviderApplyOutcome {
    pub provider_id: String,
    pub config_version: i64,
    pub action: ProviderApplyAction,
}

/// 已解密的 `provider.config` 输入（明文凭据只在内存）。
#[derive(Clone, PartialEq, Eq)]
pub struct ProviderConfigInput {
    pub provider_id: String,
    pub protocol: String,
    pub base_url: String,
    pub model: String,
    pub api_key: String,
    pub auth_token: String,
    pub key_version: i64,
    pub config_version: i64,
    /// M5.4 / S6：凭据到期时间（unix 秒；None 表示未设置）。
    pub key_expires_at: Option<i64>,
}

impl std::fmt::Debug for ProviderConfigInput {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("ProviderConfigInput")
            .field("provider_id", &self.provider_id)
            .field("protocol", &self.protocol)
            .field("base_url", &self.base_url)
            .field("model", &self.model)
            .field("api_key", &"<redacted>")
            .field("auth_token", &"<redacted>")
            .field("key_version", &self.key_version)
            .field("config_version", &self.config_version)
            .field("key_expires_at", &self.key_expires_at)
            .finish()
    }
}

/// M5.4 / S6：`--v2-doctor` 展示的单 provider key 到期状态。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProviderKeyStatus {
    pub provider_id: String,
    pub key_version: i64,
    pub expires_in_days: Option<i64>,
    /// `ok` / `warn`（<14 天）/ `expired` / `unset`（未设置到期时间）。
    pub status: String,
}

fn seal_local(
    token: &str,
    provider_id: &str,
    field: &str,
    plaintext: &str,
) -> Result<String, String> {
    if plaintext.is_empty() {
        return Ok(String::new());
    }
    let key = derive_local_key(token).map_err(|_| ERR_PROVIDER_LOCKED.to_string())?;
    seal_with_key(&key, &local_provider_aad(provider_id, field), plaintext)
}

fn open_local(token: &str, provider_id: &str, field: &str, sealed: &str) -> Result<String, String> {
    if sealed.is_empty() {
        return Ok(String::new());
    }
    if token.trim().is_empty() {
        return Err(ERR_PROVIDER_LOCKED.to_string());
    }
    let key = derive_local_key(token).map_err(|_| ERR_PROVIDER_LOCKED.to_string())?;
    open_with_key(&key, &local_provider_aad(provider_id, field), sealed)
}

/// 先解当前密文；失败且仍在过渡期内（`now <= prev_valid_until`）则回退上一版并告警。
fn open_with_fallback(
    token: &str,
    provider_id: &str,
    field: &str,
    sealed: &str,
    prev_sealed: &str,
    prev_valid_until: Option<i64>,
    now: i64,
) -> Result<String, String> {
    match open_local(token, provider_id, field, sealed) {
        Ok(value) => Ok(value),
        Err(err) => {
            if let Some(until) = prev_valid_until {
                if now <= until && !prev_sealed.is_empty() {
                    if let Ok(prev_value) = open_local(token, provider_id, field, prev_sealed) {
                        eprintln!(
                            "ts={} phase=provider-fallback provider={} field={} grace_until={} reason=current-key-undecryptable",
                            format_ts(now),
                            provider_id,
                            field,
                            format_ts(until),
                        );
                        return Ok(prev_value);
                    }
                }
            }
            Err(err)
        }
    }
}

const PROVIDER_COLS: &str = "provider_id, protocol, base_url, model, sealed_api_key, sealed_auth_token, key_version, config_version, enabled, updated_at, sealed_api_key_prev, sealed_auth_token_prev, key_version_prev, prev_valid_until, key_rotated_at, key_expires_at";

fn scan_provider_row(row: &rusqlite::Row<'_>) -> rusqlite::Result<ProviderRow> {
    Ok(ProviderRow {
        provider_id: row.get(0)?,
        protocol: row.get(1)?,
        base_url: row.get(2)?,
        model: row.get(3)?,
        sealed_api_key: row.get(4)?,
        sealed_auth_token: row.get(5)?,
        key_version: row.get(6)?,
        config_version: row.get(7)?,
        enabled: row.get::<_, i64>(8)? != 0,
        updated_at: row.get(9)?,
        sealed_api_key_prev: row.get(10)?,
        sealed_auth_token_prev: row.get(11)?,
        key_version_prev: row.get(12)?,
        prev_valid_until: row.get(13)?,
        key_rotated_at: row.get(14)?,
        key_expires_at: row.get(15)?,
    })
}

/// 按 providerId 读取本地行（不做解密）。
pub fn get_provider(db: &Db, provider_id: &str) -> V2Result<Option<ProviderRow>> {
    let sql = format!("SELECT {PROVIDER_COLS} FROM providers WHERE provider_id = ?1");
    let row = db
        .conn()
        .query_row(&sql, [provider_id], scan_provider_row)
        .optional()?;
    Ok(row)
}

/// 列出本地 provider id（只返回 id，供 status 等只读展示）。
pub fn list_provider_ids(db: &Db, only_enabled: bool) -> V2Result<Vec<String>> {
    db.provider_ids(only_enabled)
}

/// 应用一次 `provider.config`（无过渡期，兼容旧调用）。
pub fn apply_provider_config(
    db: &Db,
    token: &str,
    input: &ProviderConfigInput,
    now: i64,
) -> V2Result<ProviderApplyOutcome> {
    apply_provider_config_with_grace(db, token, input, now, 0)
}

/// 应用一次 `provider.config`：本地再加密后 upsert；同版本/同密钥版本重发幂等。
///
/// `grace_sec`：凭据轮转时旧密文保留的过渡期秒数（`config.keyRotationGraceSec`）。
pub fn apply_provider_config_with_grace(
    db: &Db,
    token: &str,
    input: &ProviderConfigInput,
    now: i64,
    grace_sec: i64,
) -> V2Result<ProviderApplyOutcome> {
    let provider_id = input.provider_id.trim();
    if provider_id.is_empty() {
        return Err(V2Error::Config("providerId is empty".into()));
    }
    if token.trim().is_empty() {
        return Err(V2Error::Config(ERR_PROVIDER_LOCKED.into()));
    }
    let prev = get_provider(db, provider_id)?;
    if let Some(prev) = &prev {
        if input.config_version < prev.config_version || input.key_version < prev.key_version {
            return Ok(ProviderApplyOutcome {
                provider_id: provider_id.to_string(),
                config_version: prev.config_version,
                action: ProviderApplyAction::Stale,
            });
        }
        // 版本相同也可能只是凭据轮换：解出本地密文与本次明文比较，内容一致才幂等跳过。
        let secrets_same = open_local(token, provider_id, "apiKey", &prev.sealed_api_key)
            .map(|v| v == input.api_key)
            .unwrap_or(false)
            && open_local(token, provider_id, "authToken", &prev.sealed_auth_token)
                .map(|v| v == input.auth_token)
                .unwrap_or(false);
        let unchanged = input.config_version == prev.config_version
            && input.key_version == prev.key_version
            && input.protocol == prev.protocol
            && input.base_url == prev.base_url
            && input.model == prev.model
            && prev.enabled
            && secrets_same;
        if unchanged {
            return Ok(ProviderApplyOutcome {
                provider_id: provider_id.to_string(),
                config_version: prev.config_version,
                action: ProviderApplyAction::Unchanged,
            });
        }
    }
    let sealed_api_key =
        seal_local(token, provider_id, "apiKey", &input.api_key).map_err(V2Error::Config)?;
    let sealed_auth_token =
        seal_local(token, provider_id, "authToken", &input.auth_token).map_err(V2Error::Config)?;

    // M5.4 / S6：仅当 keyVersion 升高（轮转）时把旧密文挪到 *_prev 并开启过渡期；
    // 普通配置更新沿用既有过渡期副本（不丢旧 key）。
    let rotating = prev
        .as_ref()
        .map(|p| input.key_version > p.key_version)
        .unwrap_or(false);
    let (prev_api_key, prev_auth_token, prev_key_version, prev_valid_until) = match &prev {
        Some(p) if rotating => (
            p.sealed_api_key.clone(),
            p.sealed_auth_token.clone(),
            p.key_version,
            Some(now + grace_sec.max(0)),
        ),
        Some(p) => (
            p.sealed_api_key_prev.clone(),
            p.sealed_auth_token_prev.clone(),
            p.key_version_prev,
            p.prev_valid_until,
        ),
        None => (String::new(), String::new(), 0, None),
    };
    let key_rotated_at = match &prev {
        Some(p) if !rotating && p.key_rotated_at.is_some() => p.key_rotated_at,
        _ => Some(now),
    };
    let key_expires_at = match &prev {
        Some(p) if !rotating && input.key_expires_at.is_none() => p.key_expires_at,
        _ => input.key_expires_at,
    };

    db.conn().execute(
        r#"INSERT INTO providers
             (provider_id, protocol, base_url, model, sealed_api_key, sealed_auth_token, key_version, config_version, enabled, updated_at,
              sealed_api_key_prev, sealed_auth_token_prev, key_version_prev, prev_valid_until, key_rotated_at, key_expires_at)
           VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, 1, ?9, ?10, ?11, ?12, ?13, ?14, ?15)
           ON CONFLICT(provider_id) DO UPDATE SET
             protocol = excluded.protocol,
             base_url = excluded.base_url,
             model = excluded.model,
             sealed_api_key = excluded.sealed_api_key,
             sealed_auth_token = excluded.sealed_auth_token,
             key_version = excluded.key_version,
             config_version = excluded.config_version,
             enabled = 1,
             updated_at = excluded.updated_at,
             sealed_api_key_prev = excluded.sealed_api_key_prev,
             sealed_auth_token_prev = excluded.sealed_auth_token_prev,
             key_version_prev = excluded.key_version_prev,
             prev_valid_until = excluded.prev_valid_until,
             key_rotated_at = excluded.key_rotated_at,
             key_expires_at = excluded.key_expires_at"#,
        rusqlite::params![
            provider_id,
            input.protocol,
            input.base_url,
            input.model,
            sealed_api_key,
            sealed_auth_token,
            input.key_version,
            input.config_version,
            now,
            prev_api_key,
            prev_auth_token,
            prev_key_version,
            prev_valid_until,
            key_rotated_at,
            key_expires_at,
        ],
    )?;
    let action = match prev {
        Some(_) => ProviderApplyAction::Updated,
        None => ProviderApplyAction::Created,
    };
    Ok(ProviderApplyOutcome {
        provider_id: provider_id.to_string(),
        config_version: input.config_version,
        action,
    })
}

/// `provider.revoke`：标记禁用；重复撤销幂等（返回本次是否有行变化）。
pub fn revoke_provider(db: &Db, provider_id: &str, now: i64) -> V2Result<bool> {
    let provider_id = provider_id.trim();
    if provider_id.is_empty() {
        return Ok(false);
    }
    let changed = db.conn().execute(
        "UPDATE providers SET enabled = 0, updated_at = ?2 WHERE provider_id = ?1 AND enabled = 1",
        rusqlite::params![provider_id, now],
    )?;
    Ok(changed > 0)
}

/// 解密某 provider 的 `(apiKey, authToken)`（仅内存明文；缺失/禁用/未解锁报错）。
pub fn decrypt_provider_credentials(
    db: &Db,
    token: &str,
    provider_id: &str,
) -> Result<(String, String), String> {
    decrypt_provider_credentials_at(db, token, provider_id, now_secs())
}

/// 同 `decrypt_provider_credentials`，显式传入当前时刻（过渡期判断用）。
pub fn decrypt_provider_credentials_at(
    db: &Db,
    token: &str,
    provider_id: &str,
    now: i64,
) -> Result<(String, String), String> {
    let Some(row) = get_provider(db, provider_id).map_err(|e| e.to_string())? else {
        return Err(format!("provider 未配置: {provider_id}"));
    };
    if !row.enabled {
        return Err(format!("provider 已撤销: {provider_id}"));
    }
    if token.trim().is_empty() {
        return Err(ERR_PROVIDER_LOCKED.to_string());
    }
    let api_key = open_with_fallback(
        token,
        provider_id,
        "apiKey",
        &row.sealed_api_key,
        &row.sealed_api_key_prev,
        row.prev_valid_until,
        now,
    )?;
    let auth_token = open_with_fallback(
        token,
        provider_id,
        "authToken",
        &row.sealed_auth_token,
        &row.sealed_auth_token_prev,
        row.prev_valid_until,
        now,
    )?;
    Ok((api_key, auth_token))
}

/// 按 providerId 解析调用用 `LlmConfig`（明文只在内存）。
///
/// 本地配的 `fallback.timeout_sec` 沿用；`base_url`/`model` 取本地表值，空则回退 `fallback`。
pub fn resolve_llm_config(
    db: &Db,
    token: &str,
    provider_id: &str,
    fallback: &LlmConfig,
) -> Result<LlmConfig, String> {
    resolve_llm_config_at(db, token, provider_id, fallback, now_secs())
}

/// 同 `resolve_llm_config`，显式传入当前时刻（过渡期判断用）。
pub fn resolve_llm_config_at(
    db: &Db,
    token: &str,
    provider_id: &str,
    fallback: &LlmConfig,
    now: i64,
) -> Result<LlmConfig, String> {
    let row = get_provider(db, provider_id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("provider 未配置: {provider_id}"))?;
    if !row.enabled {
        return Err(format!("provider 已撤销: {provider_id}"));
    }
    if token.trim().is_empty() {
        return Err(ERR_PROVIDER_LOCKED.to_string());
    }
    let api_key = open_with_fallback(
        token,
        provider_id,
        "apiKey",
        &row.sealed_api_key,
        &row.sealed_api_key_prev,
        row.prev_valid_until,
        now,
    )?;
    Ok(LlmConfig {
        base_url: if row.base_url.is_empty() {
            fallback.base_url.clone()
        } else {
            row.base_url.clone()
        },
        api_key,
        model: if row.model.is_empty() {
            fallback.model.clone()
        } else {
            row.model.clone()
        },
        timeout_sec: fallback.timeout_sec,
        provider_order: fallback.provider_order.clone(),
    })
}

/// R15 / O6b：仅按模型名找已启用的 provider id（不解密、不需要 token）。
/// 匹配规则同 `resolve_llm_config_by_model`（`provider_id == model` 或 `providers.model == model`，
/// 按 provider_id 升序取第一个）；无匹配返回 `None`。
pub fn find_provider_id_by_model(db: &Db, model: &str) -> Result<Option<String>, String> {
    let model = model.trim();
    if model.is_empty() {
        return Ok(None);
    }
    let ids = db.provider_ids(true).map_err(|e| e.to_string())?;
    for id in ids {
        let Some(row) = get_provider(db, &id).map_err(|e| e.to_string())? else {
            continue;
        };
        if !row.enabled {
            continue;
        }
        if row.provider_id == model || row.model == model {
            return Ok(Some(row.provider_id));
        }
    }
    Ok(None)
}

/// 按模型名/providerId 选择已启用 provider（M3-D2：gateway provider 优先，匹配不到回退本地配置）。
///
/// 匹配规则：`provider_id == model` 或 `providers.model == model`；多个匹配取 `provider_id`
/// 升序第一个；无匹配返回 `fallback.clone()`；匹配到但 token 为空 → `ERR_PROVIDER_LOCKED`。
pub fn resolve_llm_config_by_model(
    db: &Db,
    token: &str,
    model: &str,
    fallback: &LlmConfig,
) -> Result<LlmConfig, String> {
    resolve_llm_config_by_model_with_id(db, token, model, fallback).map(|(cfg, _)| cfg)
}

/// 同 `resolve_llm_config_by_model`，并返回命中的 `provider_id`（未命中回退本地时为空串）。
pub fn resolve_llm_config_by_model_with_id(
    db: &Db,
    token: &str,
    model: &str,
    fallback: &LlmConfig,
) -> Result<(LlmConfig, String), String> {
    let model = model.trim();
    if model.is_empty() {
        return Ok((fallback.clone(), String::new()));
    }
    let now = now_secs();
    let ids = db.provider_ids(true).map_err(|e| e.to_string())?;
    for id in ids {
        let Some(row) = get_provider(db, &id).map_err(|e| e.to_string())? else {
            continue;
        };
        if !row.enabled {
            continue;
        }
        if row.provider_id == model || row.model == model {
            if token.trim().is_empty() {
                return Err(ERR_PROVIDER_LOCKED.to_string());
            }
            let api_key = open_with_fallback(
                token,
                &row.provider_id,
                "apiKey",
                &row.sealed_api_key,
                &row.sealed_api_key_prev,
                row.prev_valid_until,
                now,
            )?;
            let cfg = LlmConfig {
                base_url: if row.base_url.is_empty() {
                    fallback.base_url.clone()
                } else {
                    row.base_url.clone()
                },
                api_key,
                model: if row.model.is_empty() {
                    fallback.model.clone()
                } else {
                    row.model.clone()
                },
                timeout_sec: fallback.timeout_sec,
                provider_order: fallback.provider_order.clone(),
            };
            return Ok((cfg, row.provider_id));
        }
    }
    Ok((fallback.clone(), String::new()))
}

/// M5.4 / S6：列出已启用 provider 的 key 到期状态（`--v2-doctor` 用）。
pub fn provider_key_statuses(db: &Db, now: i64) -> V2Result<Vec<ProviderKeyStatus>> {
    let mut stmt = db.conn().prepare(
        "SELECT provider_id, key_version, key_expires_at FROM providers WHERE enabled = 1 ORDER BY provider_id ASC",
    )?;
    let rows = stmt.query_map([], |row| {
        let provider_id: String = row.get(0)?;
        let key_version: i64 = row.get(1)?;
        let key_expires_at: Option<i64> = row.get(2)?;
        Ok((provider_id, key_version, key_expires_at))
    })?;
    let mut out = Vec::new();
    for row in rows {
        let (provider_id, key_version, key_expires_at) = row?;
        let (status, expires_in_days) = match key_expires_at {
            None => ("unset", None),
            Some(exp) => {
                let remaining = exp - now;
                let days = remaining.div_euclid(86400);
                let status = if remaining <= 0 {
                    "expired"
                } else if days < PROVIDER_KEY_WARN_DAYS {
                    "warn"
                } else {
                    "ok"
                };
                (status, Some(days))
            }
        };
        out.push(ProviderKeyStatus {
            provider_id,
            key_version,
            expires_in_days,
            status: status.to_string(),
        });
    }
    Ok(out)
}
