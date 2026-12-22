//! M3.4：provider 配置加密下发在 runtime 侧的应用（P1–P6，离线）。
//!
//! 需要 `--features headless,v2-bot,v2-node`；不访问外网、不使用真实密钥。
//! 覆盖：
//! - P1 跨语言 fixture 解密 → 写本地 `providers` 表（DB 文件原始字节不含明文 key）；
//! - P2 错 token / 错 AAD / 篡改密文拒绝；
//! - P3 `provider.revoke` 后不可用（重复撤销幂等）；
//! - P4 同版本重发幂等、高版本更新、低版本忽略；
//! - P5 用解密得到的假 key 调 loopback mock LLM 成功（`call_with_provider` / `call_for_model`）；
//! - P6 status / Debug 输出不含明文凭据或 `nv1:` 密文。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::path::PathBuf;

use serde_json::json;

use autoai_runtime::v2bot::config::{LlmConfig, NodeConfig};
use autoai_runtime::v2bot::crypto::seal_for_node;
use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::llm::{self, ChatMessage, ChatRequest};
use autoai_runtime::v2bot::node::{apply_provider_frame, NodeSession, ProviderAction};
use autoai_runtime::v2bot::protocol::{Envelope, MessageType};
use autoai_runtime::v2bot::provider_store::{
    decrypt_provider_credentials, get_provider, resolve_llm_config, ProviderConfigInput,
};
use autoai_runtime::v2bot::status;

mod common;
use common::{cleanup, config, temp_path, workspace, MockLlm};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const TOKEN: &str = "test-node-token";
const PROVIDER: &str = "prov-1";
const API_KEY: &str = "test-key";
const AUTH_TOKEN: &str = "test-auth";

fn fixture_path() -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("../../docs/v2-node-fixtures/provider_config.json")
}

fn fixture_env() -> Envelope {
    let raw = std::fs::read_to_string(fixture_path()).expect("read fixture");
    Envelope::parse(&raw).expect("parse fixture")
}

fn node_cfg() -> NodeConfig {
    NodeConfig {
        enabled: true,
        url: "ws://127.0.0.1:9/ws/v2/node".to_string(),
        token_env: "AUTOBOT_TEST_UNUSED_TOKEN_ENV".to_string(),
        token_file: String::new(),
        protocol_version: 2,
        features: vec!["bot.host".into(), "provider.push".into()],
        heartbeat_sec: 20,
        reconnect_min_ms: 10,
        reconnect_max_ms: 40,
        report_schedule: false,
        lease_grace_sec: 15,
        permission_policy: autoai_runtime::v2bot::config::PermissionPolicy::Deny,
        permission_timeout_sec: 60,
        sync_pull_max_pages: 20,
        tls: Default::default(),
    }
}

fn open_db(tag: &str) -> (Db, PathBuf) {
    let path = temp_path(&format!("node-provider-{tag}.sqlite"));
    let db = Db::open(path.to_string_lossy().as_ref()).expect("open db");
    (db, path)
}

fn revoke_env(provider_id: &str) -> Envelope {
    Envelope {
        v: 2,
        msg_type: MessageType::ProviderRevoke,
        id: "revoke-1".into(),
        ts: "2026-12-21T15:00:00Z".into(),
        node_id: NODE_ID.into(),
        bot_id: None,
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({"providerId": provider_id, "reason": "deleted"}),
    }
}

fn config_env(
    provider_id: &str,
    config_version: i64,
    base_url: &str,
    model: &str,
    api_key: &str,
    auth_token: &str,
) -> Envelope {
    let sealed_api_key = if api_key.is_empty() {
        String::new()
    } else {
        seal_for_node(TOKEN, NODE_ID, provider_id, "apiKey", api_key).expect("seal apiKey")
    };
    let sealed_auth_token = if auth_token.is_empty() {
        String::new()
    } else {
        seal_for_node(TOKEN, NODE_ID, provider_id, "authToken", auth_token).expect("seal authToken")
    };
    Envelope {
        v: 2,
        msg_type: MessageType::ProviderConfig,
        id: format!("config-{config_version}"),
        ts: "2026-12-21T15:00:00Z".into(),
        node_id: NODE_ID.into(),
        bot_id: None,
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({
            "providerId": provider_id,
            "configVersion": config_version,
            "protocol": "openai-chat",
            "baseUrl": base_url,
            "model": model,
            "authScheme": "bearer",
            "keyVersion": 1,
            "sealed": {"apiKey": sealed_api_key, "authToken": sealed_auth_token}
        }),
    }
}

fn session_with(db: Db, token: &str) -> NodeSession {
    NodeSession::new(db, node_cfg(), NODE_ID.to_string(), 480).with_token(token)
}

fn contains_bytes(haystack: &[u8], needle: &[u8]) -> bool {
    haystack.windows(needle.len()).any(|w| w == needle)
}

/// P1：跨语言 fixture（Go 生成的固定 nonce 密文）能被 runtime 解开并落本地加密表。
#[test]
fn p1_fixture_decrypts_and_local_db_has_no_plaintext() {
    let (db, db_path) = open_db("p1");
    let mut sess = session_with(db, TOKEN);
    let now = 1_800_000_000i64;
    let frames = sess
        .apply_frame(&fixture_env(), now)
        .expect("apply fixture");
    assert!(frames.is_empty(), "provider.config 不需要回帧");
    assert_eq!(sess.stats().providers_applied, 1);

    let row = get_provider(sess.db(), PROVIDER)
        .expect("get provider")
        .expect("provider row");
    assert_eq!(row.protocol, "openai-chat");
    assert_eq!(row.base_url, "http://127.0.0.1:18090/v1");
    assert_eq!(row.model, "mock-b1");
    assert_eq!(row.config_version, 1);
    assert_eq!(row.key_version, 1);
    assert!(row.enabled);
    assert!(row.sealed_api_key.starts_with("nv1:"));
    assert!(row.sealed_auth_token.starts_with("nv1:"));
    assert!(!row.sealed_api_key.contains(API_KEY));

    let (api_key, auth_token) =
        decrypt_provider_credentials(sess.db(), TOKEN, PROVIDER).expect("decrypt credentials");
    assert_eq!(api_key, API_KEY);
    assert_eq!(auth_token, AUTH_TOKEN);

    // DB 原始字节（主库 + WAL）不含明文 key / token。
    drop(sess);
    for suffix in ["", "-wal"] {
        let path = format!("{}{suffix}", db_path.display());
        if let Ok(bytes) = std::fs::read(&path) {
            assert!(
                !contains_bytes(&bytes, API_KEY.as_bytes()),
                "plaintext key leaked into {path}"
            );
            assert!(
                !contains_bytes(&bytes, AUTH_TOKEN.as_bytes()),
                "plaintext authToken leaked into {path}"
            );
        }
    }
    cleanup(&db_path);
}

/// P2：错 token / 错 AAD（跨节点、跨字段）/ 篡改密文全部拒绝，且不写库。
#[test]
fn p2_wrong_token_aad_and_tampered_ciphertext_rejected() {
    let (db, db_path) = open_db("p2");
    let now = 1_800_000_000i64;

    // 错 token：解不开，不写库。
    let mut bad = session_with(Db::open(":memory:").expect("mem db"), "wrong-token");
    let err = bad
        .apply_frame(&fixture_env(), now)
        .expect_err("wrong token must fail");
    assert!(
        format!("{err}").contains("provider.config 解密失败"),
        "{err}"
    );
    assert!(get_provider(bad.db(), PROVIDER).unwrap().is_none());

    // 错 AAD：密文绑定的是别的 nodeId。
    let cross_node = seal_for_node(TOKEN, "rt-0000000000000000", PROVIDER, "apiKey", API_KEY)
        .expect("seal cross node");
    let mut env = config_env(PROVIDER, 1, "http://127.0.0.1:18090/v1", "mock-b1", "", "");
    env.data["sealed"] = json!({"apiKey": cross_node});
    let err = apply_provider_frame(&db, TOKEN, NODE_ID, &env, now).expect_err("cross node aad");
    assert!(format!("{err}").contains("解密失败"), "{err}");

    // 错 AAD：apiKey 密文放到 authToken 字段。
    let api_sealed = seal_for_node(TOKEN, NODE_ID, PROVIDER, "apiKey", API_KEY).expect("seal");
    let mut env = config_env(PROVIDER, 1, "http://127.0.0.1:18090/v1", "mock-b1", "", "");
    env.data["sealed"] = json!({"authToken": api_sealed});
    let err = apply_provider_frame(&db, TOKEN, NODE_ID, &env, now).expect_err("cross field aad");
    assert!(format!("{err}").contains("解密失败"), "{err}");

    // 篡改密文（改最后一个 base64 字符）。
    let sealed = seal_for_node(TOKEN, NODE_ID, PROVIDER, "apiKey", API_KEY).expect("seal");
    let mut tampered = sealed.clone();
    let last = tampered.pop().expect("sealed nonempty");
    tampered.push(if last == 'A' { 'B' } else { 'A' });
    let mut env = config_env(PROVIDER, 1, "http://127.0.0.1:18090/v1", "mock-b1", "", "");
    env.data["sealed"] = json!({"apiKey": tampered});
    let err = apply_provider_frame(&db, TOKEN, NODE_ID, &env, now).expect_err("tampered");
    assert!(format!("{err}").contains("解密失败"), "{err}");

    assert!(get_provider(&db, PROVIDER).unwrap().is_none());
    cleanup(&db_path);
}

/// P3：`provider.revoke` 后不可用；重复撤销幂等、行仍在（可审计）。
#[test]
fn p3_revoke_disables_provider_and_is_idempotent() {
    let (db, db_path) = open_db("p3");
    let mut sess = session_with(db, TOKEN);
    let now = 1_800_000_000i64;
    sess.apply_frame(&fixture_env(), now)
        .expect("apply fixture");

    let frames = sess
        .apply_frame(&revoke_env(PROVIDER), now)
        .expect("revoke");
    assert!(frames.is_empty());
    assert_eq!(sess.stats().provider_revokes, 1);

    let row = get_provider(sess.db(), PROVIDER)
        .expect("get")
        .expect("row");
    assert!(!row.enabled);
    let err = resolve_llm_config(sess.db(), TOKEN, PROVIDER, &fallback_llm())
        .expect_err("revoked provider must not resolve");
    assert!(err.contains("已撤销"), "{err}");
    let err = decrypt_provider_credentials(sess.db(), TOKEN, PROVIDER).expect_err("revoked");
    assert!(err.contains("已撤销"), "{err}");

    // 重复撤销：Unchanged，不报错。
    sess.apply_frame(&revoke_env(PROVIDER), now)
        .expect("revoke twice");
    assert_eq!(sess.stats().provider_duplicates, 1);
    assert!(get_provider(sess.db(), PROVIDER).unwrap().is_some());
    cleanup(&db_path);
}

/// P4：同版本+同 keyVersion 重发幂等；高版本更新；低版本 Stale。
#[test]
fn p4_reapply_is_idempotent_and_versions_ordered() {
    let (db, db_path) = open_db("p4");
    let mut sess = session_with(db, TOKEN);
    let now = 1_800_000_000i64;

    let first = sess.apply_frame(&fixture_env(), now).expect("first");
    assert!(first.is_empty());
    let row = get_provider(sess.db(), PROVIDER).unwrap().unwrap();
    assert_eq!(row.updated_at, now);

    // 同一 fixture 再发：Unchanged，updated_at 不变。
    sess.apply_frame(&fixture_env(), now + 10).expect("dup");
    assert_eq!(sess.stats().provider_duplicates, 1);
    let row = get_provider(sess.db(), PROVIDER).unwrap().unwrap();
    assert_eq!(row.updated_at, now);

    // 高版本：Updated。
    let v2 = config_env(
        PROVIDER,
        2,
        "http://127.0.0.1:18090/v1",
        "mock-b2",
        API_KEY,
        AUTH_TOKEN,
    );
    let out = apply_provider_frame(sess.db(), TOKEN, NODE_ID, &v2, now + 20)
        .expect("v2")
        .expect("outcome");
    assert_eq!(out.action, ProviderAction::Updated);
    let row = get_provider(sess.db(), PROVIDER).unwrap().unwrap();
    assert_eq!(row.config_version, 2);
    assert_eq!(row.model, "mock-b2");
    assert_eq!(row.updated_at, now + 20);

    // 低版本：Stale，不覆盖。
    let v1 = config_env(
        PROVIDER,
        1,
        "http://127.0.0.1:18090/v1",
        "mock-b1",
        API_KEY,
        AUTH_TOKEN,
    );
    sess.apply_frame(&v1, now + 30).expect("stale");
    assert_eq!(sess.stats().provider_stale, 1);
    let row = get_provider(sess.db(), PROVIDER).unwrap().unwrap();
    assert_eq!(row.config_version, 2);
    cleanup(&db_path);
}

fn fallback_llm() -> LlmConfig {
    LlmConfig {
        base_url: "http://127.0.0.1:9/v1".into(),
        api_key: String::new(),
        model: "local-model".into(),
        timeout_sec: 20,
        provider_order: Vec::new(),
    }
}

/// P5：本地解密出的假 key 走 loopback mock LLM 成功（providerId 指定与按模型匹配）。
#[test]
fn p5_resolved_provider_key_calls_mock_llm() {
    let (db, db_path) = open_db("p5");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": "pong-1"}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "pong-2"}}]}),
    ]);
    let mut sess = session_with(db, TOKEN);
    let now = 1_800_000_000i64;
    let env = config_env(PROVIDER, 1, &mock.base_url, "mock-b1", API_KEY, AUTH_TOKEN);
    sess.apply_frame(&env, now).expect("apply custom provider");

    let req = ChatRequest {
        model: "mock-b1".into(),
        messages: vec![ChatMessage::text("user", "ping")],
        tools: Vec::new(),
    };
    let resp = llm::call_with_provider(sess.db(), TOKEN, PROVIDER, &fallback_llm(), &req)
        .expect("call with provider");
    assert_eq!(resp.content, "pong-1");
    let (path, body) = mock.request(0);
    assert_eq!(path, "/v1/chat/completions");
    assert_eq!(body["model"], "mock-b1");

    let resp2 = llm::call_for_model(sess.db(), TOKEN, "mock-b1", &fallback_llm(), &req)
        .expect("call for model");
    assert_eq!(resp2.content, "pong-2");
    assert_eq!(mock.request_count(), 2);

    // 未匹配任何 provider 的模型回退本地配置（local 端点不可达 → 连接错误，但走的是 local baseUrl）。
    let err = llm::call_for_model(sess.db(), TOKEN, "unknown-model", &fallback_llm(), &req)
        .expect_err("local fallback unreachable");
    assert!(
        format!("{err}").contains("http://127.0.0.1:9") || format!("{err}").contains("curl"),
        "{err}"
    );
    cleanup(&db_path);
}

/// P6：status 只列 provider id；Debug / status JSON/text 不含明文凭据或 `nv1:` 密文。
#[test]
fn p6_status_and_debug_do_not_leak_credentials_or_ciphertext() {
    let (db, db_path) = open_db("p6");
    let ws = workspace("p6-ws");
    let mut sess = session_with(db, TOKEN);
    let now = 1_800_000_000i64;
    sess.apply_frame(&fixture_env(), now)
        .expect("apply fixture");

    let cfg = config("http://127.0.0.1:9", &db_path, &ws);
    let report = status::collect_status("test-config.json", &cfg).expect("collect status");
    assert_eq!(report.schema_version, 11);
    assert_eq!(report.providers, vec![PROVIDER.to_string()]);
    let json_text = report.to_value().to_string();
    let text = report.to_text();
    for rendered in [&json_text, &text] {
        assert!(!rendered.contains(API_KEY), "status leaks key: {rendered}");
        assert!(
            !rendered.contains(AUTH_TOKEN),
            "status leaks auth: {rendered}"
        );
        assert!(
            !rendered.contains("nv1:"),
            "status leaks cipher: {rendered}"
        );
    }
    assert!(json_text.contains(PROVIDER), "status lists provider id");
    assert!(text.contains("providers=prov-1"), "{text}");

    // Debug 输出也不打印密文/明文。
    let row = get_provider(sess.db(), PROVIDER).unwrap().unwrap();
    let row_debug = format!("{row:?}");
    assert!(!row_debug.contains("nv1:"), "{row_debug}");
    assert!(!row_debug.contains(API_KEY), "{row_debug}");
    let input = ProviderConfigInput {
        provider_id: PROVIDER.into(),
        protocol: "openai-chat".into(),
        base_url: "http://127.0.0.1:9/v1".into(),
        model: "m".into(),
        api_key: API_KEY.into(),
        auth_token: AUTH_TOKEN.into(),
        key_version: 1,
        config_version: 1,
        key_expires_at: None,
    };
    let input_debug = format!("{input:?}");
    assert!(!input_debug.contains(API_KEY), "{input_debug}");
    assert!(!input_debug.contains(AUTH_TOKEN), "{input_debug}");

    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}
