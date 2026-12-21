//! M3.4：runtime 本地 `providers` 表读写（schema v6）。
//!
//! - 远端下发的 `provider.config` 先用会话密钥解开，再用节点 token 派生的**本地密钥**
//!   （`HKDF(token, info="autobot-v2-provider-v1")`）二次加密后落库：
//!   DB 里只出现 `nv1:` 密文与非敏感元数据（`protocol`/`base_url`/`model`/版本/时间）；
//! - token 不写 DB；没有 token 时无法解密 → 返回 `provider 未解锁`；
//! - 凭据明文只在内存短暂存在（`resolve_llm_config` 返回的 `LlmConfig`），
//!   错误信息与日志不包含 token、明文凭据或密文。

use rusqlite::OptionalExtension;

use crate::v2bot::config::LlmConfig;
use crate::v2bot::crypto::{derive_local_key, local_provider_aad, open_with_key, seal_with_key};
use crate::v2bot::db::Db;
use crate::v2bot::{V2Error, V2Result};

/// 无 token（或 token 为空）时的固定错误文案。
pub const ERR_PROVIDER_LOCKED: &str = "provider 未解锁";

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
            .field("key_version", &self.key_version)
            .field("config_version", &self.config_version)
            .field("enabled", &self.enabled)
            .field("updated_at", &self.updated_at)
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
    /// 低于本地 `configVersion`：忽略。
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
            .finish()
    }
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

const PROVIDER_COLS: &str = "provider_id, protocol, base_url, model, sealed_api_key, sealed_auth_token, key_version, config_version, enabled, updated_at";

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

/// 应用一次 `provider.config`：本地再加密后 upsert；同版本/同密钥版本重发幂等。
pub fn apply_provider_config(
    db: &Db,
    token: &str,
    input: &ProviderConfigInput,
    now: i64,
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
        if input.config_version < prev.config_version {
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
    db.conn().execute(
        r#"INSERT INTO providers
             (provider_id, protocol, base_url, model, sealed_api_key, sealed_auth_token, key_version, config_version, enabled, updated_at)
           VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, 1, ?9)
           ON CONFLICT(provider_id) DO UPDATE SET
             protocol = excluded.protocol,
             base_url = excluded.base_url,
             model = excluded.model,
             sealed_api_key = excluded.sealed_api_key,
             sealed_auth_token = excluded.sealed_auth_token,
             key_version = excluded.key_version,
             config_version = excluded.config_version,
             enabled = 1,
             updated_at = excluded.updated_at"#,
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
    let Some(row) = get_provider(db, provider_id).map_err(|e| e.to_string())? else {
        return Err(format!("provider 未配置: {provider_id}"));
    };
    if !row.enabled {
        return Err(format!("provider 已撤销: {provider_id}"));
    }
    if token.trim().is_empty() {
        return Err(ERR_PROVIDER_LOCKED.to_string());
    }
    let api_key = open_local(token, provider_id, "apiKey", &row.sealed_api_key)?;
    let auth_token = open_local(token, provider_id, "authToken", &row.sealed_auth_token)?;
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
    let row = get_provider(db, provider_id)
        .map_err(|e| e.to_string())?
        .ok_or_else(|| format!("provider 未配置: {provider_id}"))?;
    if !row.enabled {
        return Err(format!("provider 已撤销: {provider_id}"));
    }
    if token.trim().is_empty() {
        return Err(ERR_PROVIDER_LOCKED.to_string());
    }
    let api_key = open_local(token, provider_id, "apiKey", &row.sealed_api_key)?;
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
    })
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
    let model = model.trim();
    if model.is_empty() {
        return Ok(fallback.clone());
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
            if token.trim().is_empty() {
                return Err(ERR_PROVIDER_LOCKED.to_string());
            }
            let api_key = open_local(token, &row.provider_id, "apiKey", &row.sealed_api_key)?;
            return Ok(LlmConfig {
                base_url: if row.base_url.is_empty() {
                    fallback.base_url.clone()
                } else {
                    row.base_url.clone()
                },
                api_key,
                model: if model.is_empty() {
                    fallback.model.clone()
                } else {
                    row.model.clone()
                },
                timeout_sec: fallback.timeout_sec,
            });
        }
    }
    Ok(fallback.clone())
}
