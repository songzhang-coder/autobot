//! M3.4：`provider.config` / `provider.revoke` 帧在 runtime 本地的应用规则。
//!
//! - `provider.config`：用节点 token 派生的会话密钥解开 `sealed.apiKey` / `sealed.authToken`，
//!   再经 `provider_store` 用本地密钥二次加密写入 `providers` 表；
//! - `provider.revoke`：标记禁用，幂等；保留本地密文行便于审计（解密入口拒绝禁用项）；
//! - 同 `configVersion` + 同 `keyVersion` 重发幂等；低版本忽略（`Stale`）；
//! - 任何错误/日志都不包含 token、明文凭据或 `nv1:` 密文。

use serde_json::Value;

use crate::v2bot::config::DEFAULT_KEY_ROTATION_GRACE_SEC;
use crate::v2bot::crypto::open_from_node;
use crate::v2bot::db::Db;
use crate::v2bot::protocol::{Envelope, MessageType};
use crate::v2bot::provider_store::{
    apply_provider_config_with_grace, revoke_provider, ProviderApplyAction, ProviderConfigInput,
    ERR_PROVIDER_LOCKED,
};
use crate::v2bot::{V2Error, V2Result};

/// 一次 provider 帧的应用结果。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ProviderAction {
    Created,
    Updated,
    Unchanged,
    Stale,
    Revoked,
    Ignored,
}

impl ProviderAction {
    pub fn as_str(self) -> &'static str {
        match self {
            ProviderAction::Created => "created",
            ProviderAction::Updated => "updated",
            ProviderAction::Unchanged => "unchanged",
            ProviderAction::Stale => "stale",
            ProviderAction::Revoked => "revoked",
            ProviderAction::Ignored => "ignored",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ProviderOutcome {
    pub provider_id: String,
    pub config_version: i64,
    pub action: ProviderAction,
}

fn data_str(data: &Value, key: &str) -> String {
    data.get(key)
        .and_then(Value::as_str)
        .unwrap_or("")
        .trim()
        .to_string()
}

fn data_i64(data: &Value, key: &str) -> i64 {
    data.get(key).and_then(Value::as_i64).unwrap_or(0)
}

/// M5.4 / S6：解析 RFC3339 时间字段为 unix 秒；空串/非法/缺失 → None。
fn data_opt_ts(data: &Value, key: &str) -> Option<i64> {
    match data.get(key) {
        Some(Value::String(s)) => {
            let s = s.trim();
            if s.is_empty() {
                return None;
            }
            time::OffsetDateTime::parse(s, &time::format_description::well_known::Rfc3339)
                .ok()
                .map(|t| t.unix_timestamp())
        }
        Some(Value::Number(n)) => n.as_i64(),
        _ => None,
    }
}

fn data_provider_id(env: &Envelope) -> String {
    let id = data_str(&env.data, "providerId");
    if !id.is_empty() {
        return id;
    }
    env.bot_id.as_deref().unwrap_or("").trim().to_string()
}

fn sealed_field(env: &Envelope, field: &str) -> Result<String, V2Error> {
    let Some(obj) = env.data.get("sealed").and_then(Value::as_object) else {
        return Ok(String::new());
    };
    Ok(obj
        .get(field)
        .and_then(Value::as_str)
        .unwrap_or("")
        .to_string())
}

/// 解密 `provider.config` 的密文字段（空密文 → 空明文）。
fn open_field(
    token: &str,
    node_id: &str,
    provider_id: &str,
    field: &str,
    sealed: &str,
) -> V2Result<String> {
    if sealed.is_empty() {
        return Ok(String::new());
    }
    if token.trim().is_empty() {
        return Err(V2Error::Config(ERR_PROVIDER_LOCKED.into()));
    }
    open_from_node(token, node_id, provider_id, field, sealed)
        .map_err(|_| V2Error::Config(format!("provider.config 解密失败: {provider_id}/{field}")))
}

/// 处理一帧 `provider.config` / `provider.revoke`；其它帧返回 `Ok(None)`。
///
/// 使用默认凭据轮转过渡期（`DEFAULT_KEY_ROTATION_GRACE_SEC`）。
pub fn apply_provider_frame(
    db: &Db,
    token: &str,
    node_id: &str,
    env: &Envelope,
    now: i64,
) -> V2Result<Option<ProviderOutcome>> {
    apply_provider_frame_with_grace(db, token, node_id, env, now, DEFAULT_KEY_ROTATION_GRACE_SEC)
}

/// M5.4 / S6：同 `apply_provider_frame`，显式指定轮转过渡期秒数（`config.keyRotationGraceSec`）。
pub fn apply_provider_frame_with_grace(
    db: &Db,
    token: &str,
    node_id: &str,
    env: &Envelope,
    now: i64,
    grace_sec: i64,
) -> V2Result<Option<ProviderOutcome>> {
    match env.msg_type {
        MessageType::ProviderConfig => {
            apply_config_frame(db, token, node_id, env, now, grace_sec).map(Some)
        }
        MessageType::ProviderRevoke => apply_revoke_frame(db, env, now).map(Some),
        _ => Ok(None),
    }
}

fn apply_config_frame(
    db: &Db,
    token: &str,
    node_id: &str,
    env: &Envelope,
    now: i64,
    grace_sec: i64,
) -> V2Result<ProviderOutcome> {
    let provider_id = data_provider_id(env);
    if provider_id.is_empty() {
        return Err(V2Error::Config("provider.config missing providerId".into()));
    }
    if token.trim().is_empty() {
        return Err(V2Error::Config(ERR_PROVIDER_LOCKED.into()));
    }
    let sealed_api_key = sealed_field(env, "apiKey")?;
    let sealed_auth_token = sealed_field(env, "authToken")?;
    let api_key = open_field(token, node_id, &provider_id, "apiKey", &sealed_api_key)?;
    let auth_token = open_field(
        token,
        node_id,
        &provider_id,
        "authToken",
        &sealed_auth_token,
    )?;
    let input = ProviderConfigInput {
        provider_id: provider_id.clone(),
        protocol: data_str(&env.data, "protocol"),
        base_url: data_str(&env.data, "baseUrl"),
        model: data_str(&env.data, "model"),
        api_key,
        auth_token,
        key_version: data_i64(&env.data, "keyVersion"),
        config_version: data_i64(&env.data, "configVersion"),
        key_expires_at: data_opt_ts(&env.data, "keyExpiresAt"),
    };
    let outcome = apply_provider_config_with_grace(db, token, &input, now, grace_sec)?;
    let action = match outcome.action {
        ProviderApplyAction::Created => ProviderAction::Created,
        ProviderApplyAction::Updated => ProviderAction::Updated,
        ProviderApplyAction::Unchanged => ProviderAction::Unchanged,
        ProviderApplyAction::Stale => ProviderAction::Stale,
    };
    Ok(ProviderOutcome {
        provider_id: outcome.provider_id,
        config_version: outcome.config_version,
        action,
    })
}

fn apply_revoke_frame(db: &Db, env: &Envelope, now: i64) -> V2Result<ProviderOutcome> {
    let provider_id = data_provider_id(env);
    if provider_id.is_empty() {
        return Ok(ProviderOutcome {
            provider_id: String::new(),
            config_version: 0,
            action: ProviderAction::Ignored,
        });
    }
    let changed = revoke_provider(db, &provider_id, now)?;
    Ok(ProviderOutcome {
        provider_id,
        config_version: 0,
        action: if changed {
            ProviderAction::Revoked
        } else {
            ProviderAction::Unchanged
        },
    })
}
