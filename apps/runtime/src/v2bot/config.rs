//! v2bot 配置：复用 `--config PATH` 的 JSON 文件，新增可选 `v2bot` 块。
//!
//! 旧配置文件没有 `v2bot` 块时返回 `None`，调用方保持 v0.2.x 行为。
//! 模型密钥只保存在内存中，`Debug` 输出会脱敏；任何错误信息都不包含密钥值。

use std::fmt;
use std::path::{Path, PathBuf};

use serde_json::Value;

use super::{V2Error, V2Result};

pub const DEFAULT_DB_PATH: &str = "~/.local/share/autobot/runtime-v2.db";
pub const DEFAULT_TZ_OFFSET_MINUTES: i32 = 480;
pub const DEFAULT_HISTORY_LIMIT: i64 = 40;
pub const DEFAULT_TOOL_ROUNDS: usize = 2;
pub const DEFAULT_TIMEOUT_SEC: u64 = 60;
pub const DEFAULT_API_KEY_ENV: &str = "OPENAI_API_KEY";

#[derive(Clone)]
pub struct LlmConfig {
    pub base_url: String,
    pub api_key: String,
    pub model: String,
    pub timeout_sec: u64,
}

impl fmt::Debug for LlmConfig {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("LlmConfig")
            .field("base_url", &self.base_url)
            .field("api_key", &"<redacted>")
            .field("model", &self.model)
            .field("timeout_sec", &self.timeout_sec)
            .finish()
    }
}

#[derive(Clone, Debug)]
pub struct V2BotConfig {
    pub enabled: bool,
    pub db_path: String,
    /// true 表示配置里显式写了 `dbPath`（selftest 用它区分临时库）。
    pub db_path_explicit: bool,
    pub workspace_root: String,
    pub tz_offset_minutes: i32,
    pub history_limit: i64,
    pub tool_rounds: usize,
    pub llm: LlmConfig,
}

impl V2BotConfig {
    /// 从 `--config` 文件解析；文件不可读或没有 `v2bot` 块时返回 `Ok(None)`（与旧行为一致）。
    pub fn load_from_file(path: &Path, allow_env: bool) -> V2Result<Option<Self>> {
        let raw = match std::fs::read_to_string(path) {
            Ok(raw) => raw,
            Err(err) if err.kind() == std::io::ErrorKind::NotFound => return Ok(None),
            Err(err) => return Err(V2Error::Config(format!("read {}: {err}", path.display()))),
        };
        let raw = raw.strip_prefix('\u{feff}').unwrap_or(&raw);
        let root: Value = serde_json::from_str(raw)
            .map_err(|e| V2Error::Config(format!("parse {}: {e}", path.display())))?;
        Self::from_value(&root, allow_env)
    }

    /// `v2bot` 块缺省 → `None`；存在但字段非法 → `Err`（错误里只出现字段名）。
    pub fn from_value(root: &Value, allow_env: bool) -> V2Result<Option<Self>> {
        let section = match root.get("v2bot") {
            None | Some(Value::Null) => return Ok(None),
            Some(Value::Object(_)) => root.get("v2bot").unwrap(),
            Some(_) => return Err(V2Error::Config("v2bot must be an object".into())),
        };

        let enabled = section
            .get("enabled")
            .and_then(Value::as_bool)
            .unwrap_or(true);

        let db_path_raw = section
            .get("dbPath")
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|s| !s.is_empty());
        let db_path_explicit = db_path_raw.is_some();
        let db_path = expand_home(db_path_raw.unwrap_or(DEFAULT_DB_PATH));

        let workspace_root = section
            .get("workspaceRoot")
            .and_then(Value::as_str)
            .or_else(|| root.get("workspaceRoot").and_then(Value::as_str))
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(str::to_string)
            .or_else(home_dir)
            .ok_or_else(|| V2Error::Config("workspaceRoot is required".into()))?;

        let tz_offset_minutes = section
            .get("tzOffsetMinutes")
            .and_then(Value::as_i64)
            .map(|v| v.clamp(-14 * 60, 14 * 60) as i32)
            .unwrap_or(DEFAULT_TZ_OFFSET_MINUTES);

        let history_limit = section
            .get("historyLimit")
            .and_then(Value::as_i64)
            .map(|v| v.clamp(0, 400))
            .unwrap_or(DEFAULT_HISTORY_LIMIT);

        let tool_rounds = section
            .get("toolRounds")
            .and_then(Value::as_u64)
            .map(|v| (v as usize).min(8))
            .unwrap_or(DEFAULT_TOOL_ROUNDS);

        let llm_section = section.get("llm").cloned().unwrap_or(Value::Null);
        let llm = parse_llm(&llm_section, allow_env)?;

        if enabled {
            if llm.base_url.is_empty() {
                return Err(V2Error::Config("v2bot.llm.baseUrl is required".into()));
            }
            if llm.model.is_empty() {
                return Err(V2Error::Config("v2bot.llm.model is required".into()));
            }
            if llm.api_key.is_empty() {
                return Err(V2Error::Config(
                    "v2bot.llm.apiKey/apiKeyEnv resolved to empty".into(),
                ));
            }
        }

        Ok(Some(Self {
            enabled,
            db_path,
            db_path_explicit,
            workspace_root,
            tz_offset_minutes,
            history_limit,
            tool_rounds,
            llm,
        }))
    }

    /// OpenAI 兼容 chat completions URL；规则对齐网关 `llmenv.ResolveChatCompletionsURL`。
    pub fn chat_completions_url(&self) -> String {
        resolve_chat_completions_url(&self.llm.base_url)
    }
}

fn parse_llm(section: &Value, allow_env: bool) -> V2Result<LlmConfig> {
    let base_url = section
        .get("baseUrl")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .unwrap_or_default();

    let model = section
        .get("model")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .unwrap_or_default();

    let inline_key = section
        .get("apiKey")
        .and_then(Value::as_str)
        .map(str::to_string)
        .filter(|s| !s.is_empty());

    let key_env = section
        .get("apiKeyEnv")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or(DEFAULT_API_KEY_ENV);

    let timeout_sec = section
        .get("timeoutSec")
        .and_then(Value::as_u64)
        .map(|v| v.clamp(5, 600))
        .unwrap_or(DEFAULT_TIMEOUT_SEC);

    let mut api_key = inline_key.unwrap_or_default();
    let env_base = if allow_env {
        env_value("OPENAI_BASE_URL")
    } else {
        None
    };
    let env_model = if allow_env {
        env_value("OPENAI_MODEL")
    } else {
        None
    };
    let env_key = if allow_env {
        env_value("OPENAI_API_KEY")
    } else {
        None
    };

    if allow_env {
        if let Some(v) = env_base {
            return Ok(LlmConfig {
                base_url: v,
                api_key: env_key
                    .or_else(|| {
                        if api_key.is_empty() {
                            env_value(key_env)
                        } else {
                            Some(api_key)
                        }
                    })
                    .unwrap_or_default(),
                model: env_model.unwrap_or(model),
                timeout_sec,
            });
        }
    }
    if api_key.is_empty() {
        api_key = env_value(key_env).unwrap_or_default();
    }
    Ok(LlmConfig {
        base_url,
        api_key,
        model,
        timeout_sec,
    })
}

fn env_value(key: &str) -> Option<String> {
    std::env::var(key)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
}

fn home_dir() -> Option<String> {
    ["HOME", "USERPROFILE"].iter().find_map(|k| env_value(k))
}

fn expand_home(path: &str) -> String {
    if let Some(rest) = path.strip_prefix("~/").or_else(|| path.strip_prefix("~\\")) {
        if let Some(home) = home_dir() {
            return PathBuf::from(home).join(rest).to_string_lossy().to_string();
        }
    }
    path.to_string()
}

/// 对齐网关 `llmenv.ResolveChatCompletionsURL` 的三条规则。
pub fn resolve_chat_completions_url(base_url: &str) -> String {
    let normalized = base_url.trim().trim_end_matches('/');
    if normalized.is_empty() {
        return String::new();
    }
    if normalized.contains("/chat/completions") {
        return normalized.to_string();
    }
    if normalized.ends_with("/v1") {
        return format!("{normalized}/chat/completions");
    }
    format!("{normalized}/v1/chat/completions")
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn no_section_means_none() {
        let root = json!({"url": "wss://gw/ws/device", "token": "t"});
        assert!(V2BotConfig::from_value(&root, true).unwrap().is_none());
    }

    #[test]
    fn section_disabled_does_not_require_llm() {
        let root = json!({"v2bot": {"enabled": false}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert!(!cfg.enabled);
        assert!(cfg.db_path.ends_with("runtime-v2.db"));
    }

    #[test]
    fn section_enabled_requires_llm_fields() {
        let root = json!({"v2bot": {"llm": {"baseUrl": "https://api.example.com/v1"}}});
        let err = V2BotConfig::from_value(&root, false)
            .unwrap_err()
            .to_string();
        assert!(err.contains("model") || err.contains("apiKey"), "{err}");
        assert!(!err.contains("sk-"));
    }

    #[test]
    fn env_overrides_only_when_allowed() {
        let root = json!({"v2bot": {"llm": {"baseUrl": "https://a/v1", "model": "m", "apiKey": "inline"}}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.llm.base_url, "https://a/v1");
        assert_eq!(cfg.llm.model, "m");
        // 不读环境：即使外面有 OPENAI_BASE_URL 也不影响
        assert_eq!(cfg.chat_completions_url(), "https://a/v1/chat/completions");
    }

    #[test]
    fn resolve_rules_match_gateway() {
        assert_eq!(
            resolve_chat_completions_url("https://x/v1/chat/completions"),
            "https://x/v1/chat/completions"
        );
        assert_eq!(
            resolve_chat_completions_url("https://x/v1/"),
            "https://x/v1/chat/completions"
        );
        assert_eq!(
            resolve_chat_completions_url("https://x/api"),
            "https://x/api/v1/chat/completions"
        );
        assert_eq!(resolve_chat_completions_url("  "), "");
    }

    #[test]
    fn tz_and_limits_are_clamped() {
        let root = json!({"v2bot": {"tzOffsetMinutes": 9999, "historyLimit": 9999, "toolRounds": 99,
            "llm": {"baseUrl": "https://a", "model": "m", "apiKey": "k"}}});
        let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
        assert_eq!(cfg.tz_offset_minutes, 14 * 60);
        assert_eq!(cfg.history_limit, 400);
        assert_eq!(cfg.tool_rounds, 8);
    }

    #[test]
    fn debug_redacts_api_key() {
        let cfg = LlmConfig {
            base_url: "https://a".into(),
            api_key: "super-secret".into(),
            model: "m".into(),
            timeout_sec: 60,
        };
        let dbg = format!("{cfg:?}");
        assert!(!dbg.contains("super-secret"));
        assert!(dbg.contains("<redacted>"));
    }
}
