//! M5.4 / S6：模型凭据轮转（手动 + 到期告警）集成测试（R1–R5，全离线）。
//!
//! 需要 `--features headless,v2-bot,v2-node`；覆盖：
//! - R1 轮转保留上一版密封副本与过渡期；
//! - R2 当前凭据解密失败在过渡期内回退旧 key，过期后不回退；
//! - R3 低 keyVersion 帧判 Stale、同版本重发幂等且不清过渡期副本；
//! - R4 provider.config 帧解析 keyExpiresAt/rotatedAt + doctor providerKeys 状态分类；
//! - R5 config.keyRotationGraceSec 默认/可配/上限 + `--v2-doctor` <14 天告警/过期 FAIL/正常 PASS。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::path::{Path, PathBuf};
use std::process::Output;
use std::time::{SystemTime, UNIX_EPOCH};

use serde_json::json;

use autoai_runtime::v2bot::config::{LlmConfig, V2BotConfig, DEFAULT_KEY_ROTATION_GRACE_SEC};
use autoai_runtime::v2bot::crypto::seal_for_node;
use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::node::apply_provider_frame_with_grace;
use autoai_runtime::v2bot::protocol::{Envelope, MessageType};
use autoai_runtime::v2bot::provider_store::{
    apply_provider_config_with_grace, decrypt_provider_credentials_at, get_provider,
    provider_key_statuses, resolve_llm_config_at, ProviderConfigInput, ProviderKeyStatus,
};

mod common;
use common::{cleanup, temp_path, workspace};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const TOKEN: &str = "test-node-token";
const PROVIDER: &str = "prov-rot-1";

fn open_db(tag: &str) -> (Db, PathBuf) {
    let path = temp_path(&format!("provider-rotate-{tag}.sqlite"));
    let db = Db::open(path.to_string_lossy().as_ref()).expect("open db");
    (db, path)
}

fn input(version: i64, api_key: &str, auth: &str, expires_at: Option<i64>) -> ProviderConfigInput {
    ProviderConfigInput {
        provider_id: PROVIDER.into(),
        protocol: "openai-chat".into(),
        base_url: "http://127.0.0.1:18090/v1".into(),
        model: "mock-b1".into(),
        api_key: api_key.into(),
        auth_token: auth.into(),
        key_version: version,
        config_version: 1,
        key_expires_at: expires_at,
    }
}

fn fallback_llm() -> LlmConfig {
    LlmConfig {
        base_url: "http://127.0.0.1:9/v1".into(),
        api_key: String::new(),
        model: "local".into(),
        timeout_sec: 20,
        provider_order: Vec::new(),
    }
}

fn raw_exec(db_path: &Path, sql: &str, params: &[(&str, i64)]) {
    let conn = rusqlite::Connection::open(db_path).expect("open raw conn");
    let dyn_params: Vec<&dyn rusqlite::ToSql> = params
        .iter()
        .map(|(_, v)| v as &dyn rusqlite::ToSql)
        .collect();
    conn.execute(sql, dyn_params.as_slice()).expect("raw exec");
}

/// R1：轮转（keyVersion 1→2）保留上一版密封副本与过渡期；新凭据可用。
#[test]
fn r1_rotation_keeps_prev_sealed_key_and_grace_window() {
    let (db, path) = open_db("r1");
    let now = 1_900_000_000i64;
    let first = apply_provider_config_with_grace(
        &db,
        TOKEN,
        &input(1, "key-v1", "auth-v1", Some(now + 90 * 86400)),
        now,
        3600,
    )
    .unwrap();
    assert_eq!(first.action.as_str(), "created");
    let out = apply_provider_config_with_grace(
        &db,
        TOKEN,
        &input(2, "key-v2", "auth-v2", Some(now + 90 * 86400)),
        now + 100,
        3600,
    )
    .unwrap();
    assert_eq!(out.action.as_str(), "updated");
    let row = get_provider(&db, PROVIDER).unwrap().unwrap();
    assert_eq!(row.key_version, 2);
    assert_eq!(row.key_version_prev, 1);
    assert!(row.sealed_api_key_prev.starts_with("nv1:"));
    assert!(row.sealed_auth_token_prev.starts_with("nv1:"));
    assert_eq!(row.prev_valid_until, Some(now + 100 + 3600));
    assert_eq!(row.key_rotated_at, Some(now + 100));
    assert_eq!(row.key_expires_at, Some(now + 90 * 86400));
    let (key, auth) = decrypt_provider_credentials_at(&db, TOKEN, PROVIDER, now + 200).unwrap();
    assert_eq!((key.as_str(), auth.as_str()), ("key-v2", "auth-v2"));
    drop(db);
    cleanup(&path);
}

/// R2：当前凭据解密失败 → 过渡期内回退旧 key；过期后不回退。resolve_llm_config 同样回退。
#[test]
fn r2_decrypt_failure_falls_back_to_prev_within_grace_only() {
    let (db, path) = open_db("r2");
    let now = 1_900_000_000i64;
    apply_provider_config_with_grace(&db, TOKEN, &input(1, "key-v1", "auth-v1", None), now, 3600)
        .unwrap();
    apply_provider_config_with_grace(
        &db,
        TOKEN,
        &input(2, "key-v2", "auth-v2", None),
        now + 10,
        3600,
    )
    .unwrap();
    // 模拟当前密文损坏（直接改写本地密封列）；过渡期内应回退到旧副本 key-v1。
    raw_exec(
        &path,
        "UPDATE providers SET sealed_api_key = 'nv1:broken' WHERE provider_id = 'prov-rot-1'",
        &[],
    );
    let (key, auth) = decrypt_provider_credentials_at(&db, TOKEN, PROVIDER, now + 20).unwrap();
    assert_eq!(key, "key-v1");
    assert_eq!(auth, "auth-v2");
    let llm = resolve_llm_config_at(&db, TOKEN, PROVIDER, &fallback_llm(), now + 20).unwrap();
    assert_eq!(llm.api_key, "key-v1");
    // 超过过渡期 → 不回退，报错。
    let err = decrypt_provider_credentials_at(&db, TOKEN, PROVIDER, now + 10 + 3600 + 1)
        .expect_err("grace expired should fail");
    assert!(!err.is_empty());
    let err = resolve_llm_config_at(&db, TOKEN, PROVIDER, &fallback_llm(), now + 10 + 3600 + 1)
        .expect_err("grace expired should fail");
    assert!(!err.is_empty());
    drop(db);
    cleanup(&path);
}

/// R3：较低 keyVersion 的帧被忽略（Stale），同配置重发幂等，且不会清掉过渡期副本。
#[test]
fn r3_lower_key_version_is_stale_and_prev_preserved() {
    let (db, path) = open_db("r3");
    let now = 1_900_000_000i64;
    apply_provider_config_with_grace(&db, TOKEN, &input(1, "key-v1", "auth-v1", None), now, 3600)
        .unwrap();
    apply_provider_config_with_grace(
        &db,
        TOKEN,
        &input(2, "key-v2", "auth-v2", None),
        now + 10,
        3600,
    )
    .unwrap();
    let stale = apply_provider_config_with_grace(
        &db,
        TOKEN,
        &input(1, "key-v1", "auth-v1", None),
        now + 20,
        3600,
    )
    .unwrap();
    assert_eq!(stale.action.as_str(), "stale");
    let same = apply_provider_config_with_grace(
        &db,
        TOKEN,
        &input(2, "key-v2", "auth-v2", None),
        now + 30,
        3600,
    )
    .unwrap();
    assert_eq!(same.action.as_str(), "unchanged");
    let row = get_provider(&db, PROVIDER).unwrap().unwrap();
    assert_eq!(row.key_version, 2);
    assert_eq!(row.key_version_prev, 1);
    assert!(row.sealed_api_key_prev.starts_with("nv1:"));
    drop(db);
    cleanup(&path);
}

/// R4：provider.config 帧解析 keyExpiresAt + grace；provider_key_statuses 状态分类。
#[test]
fn r4_frame_rotation_and_key_status_classification() {
    let (db, path) = open_db("r4");
    let now = 1_900_000_000i64;
    let exp = now + 90 * 86400;
    let exp_rfc = autoai_runtime::v2bot::format_ts(exp);
    let mk_frame = |key_version: i64, key: &str, auth: &str, expires: &str| Envelope {
        v: 2,
        msg_type: MessageType::ProviderConfig,
        id: format!("rot-{key_version}"),
        ts: "2026-12-22T15:00:00Z".into(),
        node_id: NODE_ID.into(),
        bot_id: None,
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({
            "providerId": PROVIDER,
            "configVersion": 1,
            "protocol": "openai-chat",
            "baseUrl": "http://127.0.0.1:18090/v1",
            "model": "mock-b1",
            "authScheme": "bearer",
            "keyVersion": key_version,
            "keyExpiresAt": expires,
            "sealed": {
                "apiKey": seal_for_node(TOKEN, NODE_ID, PROVIDER, "apiKey", key).unwrap(),
                "authToken": seal_for_node(TOKEN, NODE_ID, PROVIDER, "authToken", auth).unwrap()
            }
        }),
    };
    apply_provider_frame_with_grace(
        &db,
        TOKEN,
        NODE_ID,
        &mk_frame(1, "k1", "a1", &exp_rfc),
        now,
        3600,
    )
    .unwrap();
    let out = apply_provider_frame_with_grace(
        &db,
        TOKEN,
        NODE_ID,
        &mk_frame(2, "k2", "a2", &exp_rfc),
        now + 5,
        3600,
    )
    .unwrap()
    .unwrap();
    assert_eq!(out.action.as_str(), "updated");
    let row = get_provider(&db, PROVIDER).unwrap().unwrap();
    assert_eq!(row.key_version, 2);
    assert_eq!(row.key_version_prev, 1);
    assert_eq!(row.key_expires_at, Some(exp));
    assert_eq!(row.key_rotated_at, Some(now + 5));
    let (k, _) = decrypt_provider_credentials_at(&db, TOKEN, PROVIDER, now + 6).unwrap();
    assert_eq!(k, "k2");

    // provider_key_statuses：ok / warn / expired / unset。
    raw_exec(
        &path,
        "UPDATE providers SET key_expires_at = ?1 WHERE provider_id = 'prov-rot-1'",
        &[("exp", now + 30 * 86400)],
    );
    let ok = provider_key_statuses(&db, now).unwrap();
    assert_eq!(
        ok,
        vec![ProviderKeyStatus {
            provider_id: PROVIDER.into(),
            key_version: 2,
            expires_in_days: Some(30),
            status: "ok".into(),
        }]
    );
    raw_exec(
        &path,
        "UPDATE providers SET key_expires_at = ?1 WHERE provider_id = 'prov-rot-1'",
        &[("exp", now + 10 * 86400)],
    );
    let warn = provider_key_statuses(&db, now).unwrap();
    assert_eq!(warn[0].status, "warn");
    assert_eq!(warn[0].expires_in_days, Some(10));
    raw_exec(
        &path,
        "UPDATE providers SET key_expires_at = ?1 WHERE provider_id = 'prov-rot-1'",
        &[("exp", now - 3600)],
    );
    let expired = provider_key_statuses(&db, now).unwrap();
    assert_eq!(expired[0].status, "expired");
    raw_exec(
        &path,
        "UPDATE providers SET key_expires_at = NULL WHERE provider_id = 'prov-rot-1'",
        &[],
    );
    let unset = provider_key_statuses(&db, now).unwrap();
    assert_eq!(unset[0].status, "unset");
    assert_eq!(unset[0].expires_in_days, None);
    drop(db);
    cleanup(&path);
}

/// R5：config 的 keyRotationGraceSec 默认 3600、可配并有上限；doctor 输出 providerKeys（<14 天告警/过期 FAIL）。
#[test]
fn r5_config_grace_and_doctor_provider_keys() {
    let root = json!({"v2bot": {"enabled": false, "llm": {"baseUrl": "http://127.0.0.1:9", "model": "m", "apiKey": "k"}}});
    let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
    assert_eq!(cfg.key_rotation_grace_sec, DEFAULT_KEY_ROTATION_GRACE_SEC);
    assert_eq!(DEFAULT_KEY_ROTATION_GRACE_SEC, 3600);
    let root = json!({"v2bot": {"enabled": false, "keyRotationGraceSec": 120, "llm": {"baseUrl": "http://127.0.0.1:9", "model": "m", "apiKey": "k"}}});
    assert_eq!(
        V2BotConfig::from_value(&root, false)
            .unwrap()
            .unwrap()
            .key_rotation_grace_sec,
        120
    );
    let root = json!({"v2bot": {"enabled": false, "keyRotationGraceSec": 99999999, "llm": {"baseUrl": "http://127.0.0.1:9", "model": "m", "apiKey": "k"}}});
    assert_eq!(
        V2BotConfig::from_value(&root, false)
            .unwrap()
            .unwrap()
            .key_rotation_grace_sec,
        86400
    );

    // doctor：providers.key_expires_at = now+10d → credentialExpiry FAIL 且 detail 含 providerKeys。
    let ws = workspace("m54-doctor-ws");
    let db_path = temp_path("m54-doctor.sqlite");
    let cfg_path = temp_path("m54-doctor.json");
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let now = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap()
        .as_secs() as i64;
    apply_provider_config_with_grace(
        &db,
        TOKEN,
        &input(2, "k2", "a2", Some(now + 10 * 86400)),
        now,
        3600,
    )
    .unwrap();
    drop(db);
    let cfg = json!({"v2bot": {
        "enabled": true,
        "dbPath": db_path.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {"baseUrl": "http://127.0.0.1:9", "apiKey": "test-key", "model": "mock", "timeoutSec": 20}
    }});
    std::fs::write(&cfg_path, cfg.to_string()).unwrap();
    let out = run_doctor(&cfg_path);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let stderr = String::from_utf8_lossy(&out.stderr).to_string();
    assert!(
        !out.status.success(),
        "doctor should FAIL on <14d key expiry: stdout={stdout} stderr={stderr}"
    );
    assert!(stdout.contains("[FAIL] credentialExpiry"), "{stdout}");
    assert!(stdout.contains("providerKeys"), "{stdout}");
    assert!(stdout.contains(PROVIDER), "{stdout}");
    assert!(stdout.contains("WARN"), "{stdout}");

    // 过期 → FAIL 且 EXPIRED。
    raw_exec(
        &db_path,
        "UPDATE providers SET key_expires_at = ?1 WHERE provider_id = 'prov-rot-1'",
        &[("exp", now - 3600)],
    );
    let out = run_doctor(&cfg_path);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    assert!(!out.status.success(), "{stdout}");
    assert!(stdout.contains("EXPIRED"), "{stdout}");

    // 30 天后到期 → PASS。
    raw_exec(
        &db_path,
        "UPDATE providers SET key_expires_at = ?1 WHERE provider_id = 'prov-rot-1'",
        &[("exp", now + 30 * 86400)],
    );
    let out = run_doctor(&cfg_path);
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    assert!(
        out.status.success(),
        "doctor should PASS on 30d key expiry: {stdout}"
    );
    assert!(stdout.contains("[PASS] credentialExpiry"), "{stdout}");
    assert!(stdout.contains("providerKeys"), "{stdout}");
    let _ = std::fs::remove_file(&cfg_path);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

fn run_doctor(cfg_path: &Path) -> Output {
    std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .args([
            "--v2-doctor",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ])
        .output()
        .expect("run autoai-runtime")
}
