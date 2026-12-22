//! R15 / O6b：provider 失败按配置顺序回退（离线 mock）。
//!
//! 需要 `--features headless,v2-bot,v2-node`；不访问外网、不使用真实密钥。
//! 覆盖：
//! - F1 两 provider：A 500 → 回退 B 200，provider_id/attempts 留痕；
//! - F2 `providerOrder` 顺序生效（主选无匹配时先 B 后 A；全失败错误按链顺序）；
//! - F3 回退判定：429/401/超时/网络错误可回退；400 不回退；
//! - F4 离线 mock e2e：`run_turn` 完整一轮（A 500 → B 成功），usage 记 prov-b；
//! - F5 `call_with_provider` 回退 + 配置错误（未配置/已撤销）跳过；
//! - F6 `providerOrder` 配置解析 + `--v2-check-config` / `--v2-status` / `--v2-doctor` 摘要。
#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::path::{Path, PathBuf};
use std::process::Command;
use std::time::Duration;

use serde_json::{json, Value};

use autoai_runtime::v2bot::agent::{self, TurnOpts};
use autoai_runtime::v2bot::config::{LlmConfig, V2BotConfig};
use autoai_runtime::v2bot::crypto::seal_for_node;
use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::llm::{self, ChatMessage, ChatRequest};
use autoai_runtime::v2bot::node::apply_provider_frame;
use autoai_runtime::v2bot::protocol::{Envelope, MessageType};
use autoai_runtime::v2bot::provider_store::revoke_provider;
use autoai_runtime::v2bot::status;
use autoai_runtime::v2bot::turn::EventLog;

mod common;
use common::{cleanup, temp_path, workspace, MockLlm, MockReply};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const TOKEN: &str = "test-node-token-r15";
const API_KEY: &str = "test-key-r15";

fn open_db(tag: &str) -> (Db, PathBuf) {
    let path = temp_path(&format!("r15-fallback-{tag}.sqlite"));
    let db = Db::open(path.to_string_lossy().as_ref()).expect("open db");
    (db, path)
}

fn fallback_llm(order: &[&str]) -> LlmConfig {
    LlmConfig {
        base_url: "http://127.0.0.1:9/v1".into(),
        api_key: "local-fallback-key".into(),
        model: "local-model".into(),
        timeout_sec: 5,
        provider_order: order.iter().map(|s| s.to_string()).collect(),
    }
}

fn provider_env(provider_id: &str, base_url: &str, model: &str) -> Envelope {
    Envelope {
        v: 2,
        msg_type: MessageType::ProviderConfig,
        id: format!("cfg-{provider_id}"),
        ts: "2026-12-22T15:00:00Z".into(),
        node_id: NODE_ID.into(),
        bot_id: None,
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data: json!({
            "providerId": provider_id,
            "configVersion": 1,
            "protocol": "openai-chat",
            "baseUrl": base_url,
            "model": model,
            "authScheme": "bearer",
            "keyVersion": 1,
            "sealed": {
                "apiKey": seal_for_node(TOKEN, NODE_ID, provider_id, "apiKey", API_KEY)
                    .expect("seal apiKey"),
                "authToken": seal_for_node(TOKEN, NODE_ID, provider_id, "authToken", "")
                    .expect("seal authToken"),
            }
        }),
    }
}

fn add_provider(db: &Db, provider_id: &str, base_url: &str, model: &str) {
    let env = provider_env(provider_id, base_url, model);
    apply_provider_frame(db, TOKEN, NODE_ID, &env, 1_800_000_000).expect("apply provider");
}

fn ok_body(content: &str) -> Value {
    json!({"choices": [{"message": {"role": "assistant", "content": content}}]})
}

fn request(model: &str) -> ChatRequest {
    ChatRequest {
        model: model.into(),
        messages: vec![ChatMessage::text("user", "ping")],
        tools: Vec::new(),
    }
}

/// F1：主选 provider A（mock 500）失败 → 按 providerOrder 回退到 B（mock 200）。
#[test]
fn f1_two_providers_fallback_in_order() {
    let (db, db_path) = open_db("f1");
    let mock_a = MockLlm::start_script(vec![MockReply::status(
        500,
        json!({"error": {"message": "boom"}}),
    )]);
    let mock_b = MockLlm::start(vec![ok_body("from-b")]);
    add_provider(&db, "prov-a", &mock_a.base_url, "model-a");
    add_provider(&db, "prov-b", &mock_b.base_url, "model-b");

    let llm_cfg = fallback_llm(&["prov-a", "prov-b"]);
    let resp = llm::call_for_model(&db, TOKEN, "model-a", &llm_cfg, &request("model-a"))
        .expect("fallback to prov-b");
    assert_eq!(resp.content, "from-b");
    assert_eq!(resp.provider_id, "prov-b");
    assert_eq!(mock_a.request_count(), 1, "A tried once");
    assert_eq!(mock_b.request_count(), 1, "B tried once");
    assert_eq!(
        resp.attempts.len(),
        2,
        "two attempts recorded: {:?}",
        resp.attempts
    );
    assert_eq!(resp.attempts[0].provider_id, "prov-a");
    assert_eq!(resp.attempts[0].outcome, "http_500");
    assert!(resp.attempts[0].fallback_eligible);
    assert_eq!(resp.attempts[1].provider_id, "prov-b");
    assert_eq!(resp.attempts[1].outcome, "ok");
    assert!(!resp.attempts[1].fallback_eligible);
    // 留痕不包含 key。
    let rendered = format!("{:?}", resp.attempts);
    assert!(!rendered.contains(API_KEY) && !rendered.contains("local-fallback-key"));
    drop(db);
    cleanup(&db_path);
}

/// F2：主选无匹配时按 providerOrder 顺序尝试；全部失败时错误按链顺序列出。
#[test]
fn f2_provider_order_respected_and_exhausted_error_lists_chain() {
    let (db, db_path) = open_db("f2");
    let mock_b = MockLlm::start_script(vec![MockReply::status(
        503,
        json!({"error": {"message": "unavailable"}}),
    )]);
    let mock_a = MockLlm::start(vec![ok_body("a-second")]);
    add_provider(&db, "prov-a", &mock_a.base_url, "model-a");
    add_provider(&db, "prov-b", &mock_b.base_url, "model-b");

    // model 无匹配 → 先 prov-b（503）再 prov-a（200）。
    let llm_cfg = fallback_llm(&["prov-b", "prov-a"]);
    let resp = llm::call_for_model(
        &db,
        TOKEN,
        "unknown-model",
        &llm_cfg,
        &request("unknown-model"),
    )
    .expect("order [prov-b, prov-a]");
    assert_eq!(resp.content, "a-second");
    assert_eq!(resp.provider_id, "prov-a");
    assert_eq!(mock_b.request_count(), 1);
    assert_eq!(mock_a.request_count(), 1);
    assert_eq!(resp.attempts[0].provider_id, "prov-b");
    assert_eq!(resp.attempts[0].outcome, "http_503");
    assert_eq!(resp.attempts[1].provider_id, "prov-a");
    assert_eq!(resp.attempts[1].outcome, "ok");

    // 两个都失败：错误信息按链顺序列出 prov-c → prov-d。
    let mock_c = MockLlm::start_script(vec![MockReply::status(
        500,
        json!({"error": {"message": "c down"}}),
    )]);
    let mock_d = MockLlm::start_script(vec![MockReply::status(
        429,
        json!({"error": {"message": "d rate limited"}}),
    )]);
    add_provider(&db, "prov-c", &mock_c.base_url, "model-c");
    add_provider(&db, "prov-d", &mock_d.base_url, "model-d");
    let llm_cfg = fallback_llm(&["prov-c", "prov-d"]);
    let err = llm::call_for_model(
        &db,
        TOKEN,
        "unknown-model",
        &llm_cfg,
        &request("unknown-model"),
    )
    .expect_err("both fail");
    let text = format!("{err}");
    assert!(text.contains("prov-c") && text.contains("prov-d"), "{text}");
    assert_eq!(mock_c.request_count(), 1);
    assert_eq!(mock_d.request_count(), 1);
    drop(db);
    cleanup(&db_path);
}

/// F3：429/401/超时/网络错误可回退；400 不回退（不调用下一个 provider）。
#[test]
fn f3_fallback_eligibility_matrix() {
    let (db, db_path) = open_db("f3");

    // 401 → 回退到下一个 provider（每个 provider 独立凭据）。
    let mock_401 = MockLlm::start_script(vec![MockReply::status(
        401,
        json!({"error": {"message": "bad key"}}),
    )]);
    let mock_ok = MockLlm::start(vec![ok_body("after-401")]);
    add_provider(&db, "prov-401", &mock_401.base_url, "m-401");
    add_provider(&db, "prov-ok", &mock_ok.base_url, "m-ok");
    let llm_cfg = fallback_llm(&["prov-401", "prov-ok"]);
    let resp = llm::call_for_model(&db, TOKEN, "m-401", &llm_cfg, &request("m-401"))
        .expect("401 should fall back");
    assert_eq!(resp.provider_id, "prov-ok");
    assert_eq!(resp.attempts[0].outcome, "http_401");
    assert!(resp.attempts[0].fallback_eligible);

    // 400 → 不回退，只打第一个 provider。
    let mock_400 = MockLlm::start_script(vec![MockReply::status(
        400,
        json!({"error": {"message": "bad request"}}),
    )]);
    let mock_unused = MockLlm::start(vec![ok_body("should-not-be-called")]);
    add_provider(&db, "prov-400", &mock_400.base_url, "m-400");
    add_provider(&db, "prov-unused", &mock_unused.base_url, "m-unused");
    let llm_cfg = fallback_llm(&["prov-400", "prov-unused"]);
    let err = llm::call_for_model(&db, TOKEN, "m-400", &llm_cfg, &request("m-400"))
        .expect_err("400 must not fall back");
    let text = format!("{err}");
    assert!(text.contains("prov-400"), "{text}");
    assert!(text.contains("400"), "{text}");
    assert_eq!(mock_400.request_count(), 1);
    assert_eq!(mock_unused.request_count(), 0, "400 must stop the chain");

    // 超时（curl exit 28）→ 回退。
    let mock_slow =
        MockLlm::start_script(vec![MockReply::ok(ok_body("too-late")).with_delay(1500)]);
    let mock_fast = MockLlm::start(vec![ok_body("fast-ok")]);
    add_provider(&db, "prov-slow", &mock_slow.base_url, "m-slow");
    add_provider(&db, "prov-fast", &mock_fast.base_url, "m-fast");
    let mut llm_cfg = fallback_llm(&["prov-slow", "prov-fast"]);
    llm_cfg.timeout_sec = 1;
    let resp = llm::call_for_model(&db, TOKEN, "m-slow", &llm_cfg, &request("m-slow"))
        .expect("timeout should fall back");
    assert_eq!(resp.provider_id, "prov-fast");
    assert_eq!(resp.attempts[0].outcome, "timeout");
    assert!(resp.attempts[0].fallback_eligible);

    // 网络错误（连接被拒）→ 回退。
    let mock_net_ok = MockLlm::start(vec![ok_body("after-network")]);
    add_provider(&db, "prov-dead", "http://127.0.0.1:9/v1", "m-dead");
    add_provider(&db, "prov-net-ok", &mock_net_ok.base_url, "m-net-ok");
    let llm_cfg = fallback_llm(&["prov-dead", "prov-net-ok"]);
    let resp = llm::call_for_model(&db, TOKEN, "m-dead", &llm_cfg, &request("m-dead"))
        .expect("network error should fall back");
    assert_eq!(resp.provider_id, "prov-net-ok");
    assert_eq!(resp.attempts[0].outcome, "network");
    assert!(resp.attempts[0].fallback_eligible);

    // 429 → 回退。
    let mock_429 = MockLlm::start_script(vec![MockReply::status(
        429,
        json!({"error": {"message": "slow down"}}),
    )]);
    let mock_429_ok = MockLlm::start(vec![ok_body("after-429")]);
    add_provider(&db, "prov-429", &mock_429.base_url, "m-429");
    add_provider(&db, "prov-429-ok", &mock_429_ok.base_url, "m-429-ok");
    let llm_cfg = fallback_llm(&["prov-429", "prov-429-ok"]);
    let resp = llm::call_for_model(&db, TOKEN, "m-429", &llm_cfg, &request("m-429"))
        .expect("429 should fall back");
    assert_eq!(resp.provider_id, "prov-429-ok");
    assert_eq!(resp.attempts[0].outcome, "http_429");
    assert!(resp.attempts[0].fallback_eligible);

    drop(db);
    cleanup(&db_path);
}

/// F4：离线 mock e2e —— `run_turn`（node_token）完整一轮：A 500 → B 成功，消息落库、usage 记 prov-b。
#[test]
fn f4_turn_e2e_falls_back_and_records_provider() {
    let db_path = temp_path("r15-e2e.sqlite");
    let ws = workspace("r15-e2e-ws");
    let mock_a = MockLlm::start_script(vec![MockReply::status(
        502,
        json!({"error": {"message": "bad gateway"}}),
    )]);
    let mock_b = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "fallback-ok"}}],
        "usage": {"prompt_tokens": 10, "completion_tokens": 5}
    })]);

    let root = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "tzOffsetMinutes": 480,
            "llm": {
                "baseUrl": "http://127.0.0.1:9/v1",
                "apiKey": "local-key-e2e",
                "model": "mock-model",
                "timeoutSec": 5,
                "providerOrder": ["prov-a", "prov-b"]
            }
        }
    });
    let cfg = V2BotConfig::from_value(&root, false)
        .expect("config parse")
        .expect("v2bot section");
    assert_eq!(cfg.llm.provider_order, vec!["prov-a", "prov-b"]);

    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    add_provider(&db, "prov-a", &mock_a.base_url, "model-a");
    add_provider(&db, "prov-b", &mock_b.base_url, "model-b");
    let bot = common::bot(None, "");
    db.upsert_bot(&bot).expect("upsert bot");
    let now = autoai_runtime::v2bot::now_secs();
    let mut events = EventLog::new("r15-e2e-run");
    let opts = TurnOpts {
        session_id: None,
        prompt: "ping",
        turn_id: "r15-e2e-run",
        trigger: "test",
        node_token: Some(TOKEN),
        cancel: None,
        legacy_outbox: false,
        permission_gate: None,
    };
    let outcome = agent::run_turn(&db, &cfg, &bot, &opts, &mut events, now).expect("turn succeeds");
    assert_eq!(outcome.model, "mock-model");
    assert_eq!(mock_a.request_count(), 1);
    assert_eq!(mock_b.request_count(), 1);

    // assistant 消息落库为 prov-b 的回复。
    let messages = db
        .messages_tail(&outcome.session_id, 10)
        .expect("messages tail");
    assert!(
        messages
            .iter()
            .any(|m| m.role == "assistant" && m.content == "fallback-ok"),
        "assistant message missing: {messages:?}"
    );
    // usage 记到最终成功的 provider（prov-b）。
    let rows = db
        .llm_usage_rows(Some("bot-test"), 0, now + 10)
        .expect("usage rows");
    assert_eq!(rows.len(), 1, "usage rows: {rows:?}");
    assert_eq!(rows[0].provider_id, "prov-b");
    assert_eq!(rows[0].model, "mock-model");
    assert_eq!((rows[0].in_tokens, rows[0].out_tokens), (10, 5));

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// F5：`call_with_provider` 失败按 providerOrder 回退；未配置/已撤销 provider 记 config 后跳过。
#[test]
fn f5_call_with_provider_fallback_and_config_errors_skip() {
    let (db, db_path) = open_db("f5");
    let mock_a = MockLlm::start_script(vec![MockReply::status(
        500,
        json!({"error": {"message": "down"}}),
    )]);
    let mock_b = MockLlm::start(vec![ok_body("via-b")]);
    add_provider(&db, "prov-a", &mock_a.base_url, "model-a");
    add_provider(&db, "prov-b", &mock_b.base_url, "model-b");

    // 显式 prov-a 失败 → 回退 prov-b。
    let llm_cfg = fallback_llm(&["prov-b"]);
    let resp = llm::call_with_provider(&db, TOKEN, "prov-a", &llm_cfg, &request("model-a"))
        .expect("call_with_provider fallback");
    assert_eq!(resp.provider_id, "prov-b");
    assert_eq!(resp.content, "via-b");
    assert_eq!(resp.attempts.len(), 2);
    assert_eq!(resp.attempts[0].provider_id, "prov-a");
    assert_eq!(resp.attempts[0].outcome, "http_500");
    assert_eq!(resp.attempts[1].provider_id, "prov-b");

    // 未配置 provider → config 尝试后继续到 prov-b。
    let resp = llm::call_with_provider(&db, TOKEN, "prov-missing", &llm_cfg, &request("model-b"))
        .expect("missing provider skipped");
    assert_eq!(resp.provider_id, "prov-b");
    assert_eq!(resp.attempts.len(), 2);
    assert_eq!(resp.attempts[0].provider_id, "prov-missing");
    assert_eq!(resp.attempts[0].outcome, "config");
    assert!(resp.attempts[0].fallback_eligible);

    // 已撤销 provider → config 尝试后继续。
    revoke_provider(&db, "prov-a", 1_800_000_100).expect("revoke prov-a");
    let mock_b2 = MockLlm::start(vec![ok_body("after-revoked")]);
    add_provider(&db, "prov-b2", &mock_b2.base_url, "model-b2");
    let llm_cfg = fallback_llm(&["prov-b2"]);
    let resp = llm::call_with_provider(&db, TOKEN, "prov-a", &llm_cfg, &request("model-a"))
        .expect("revoked provider skipped");
    assert_eq!(resp.provider_id, "prov-b2");
    assert_eq!(resp.attempts[0].outcome, "config");

    drop(db);
    cleanup(&db_path);
}

fn bin() -> &'static str {
    env!("CARGO_BIN_EXE_autoai-runtime")
}

/// F6：providerOrder 配置解析（trim/去重/非法报错）+ check-config / status / doctor 摘要。
#[test]
fn f6_config_and_summaries_report_provider_order() {
    // 解析：trim、忽略空项、保序去重。
    let root = json!({"v2bot": {
        "enabled": true,
        "llm": {
            "baseUrl": "http://127.0.0.1:9/v1",
            "model": "m",
            "apiKey": "test-key",
            "providerOrder": [" prov-b ", "prov-a", "prov-b", ""]
        }
    }});
    let cfg = V2BotConfig::from_value(&root, false)
        .expect("parse")
        .expect("section");
    assert_eq!(cfg.llm.provider_order, vec!["prov-b", "prov-a"]);

    // 缺省为空数组。
    let root = json!({"v2bot": {"enabled": false, "llm": {"baseUrl": "http://127.0.0.1:9", "model": "m", "apiKey": "k"}}});
    let cfg_default = V2BotConfig::from_value(&root, false).unwrap().unwrap();
    assert!(cfg_default.llm.provider_order.is_empty());

    // 非法：非数组 / 非字符串元素 → 中文配置错误。
    let bad = json!({"v2bot": {"enabled": false, "llm": {"baseUrl": "http://127.0.0.1:9", "model": "m", "apiKey": "k", "providerOrder": "prov-a"}}});
    let err = V2BotConfig::from_value(&bad, false).unwrap_err();
    assert!(format!("{err}").contains("providerOrder"), "{err}");
    let bad_elem = json!({"v2bot": {"enabled": false, "llm": {"baseUrl": "http://127.0.0.1:9", "model": "m", "apiKey": "k", "providerOrder": ["prov-a", 42]}}});
    let err = V2BotConfig::from_value(&bad_elem, false).unwrap_err();
    assert!(format!("{err}").contains("providerOrder"), "{err}");

    // --v2-check-config 输出 providerOrder。
    let cfg_path = temp_path("r15-check.json");
    let ws = workspace("r15-check-ws");
    let file_cfg = json!({"v2bot": {
        "enabled": true,
        "dbPath": ":memory:",
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {
            "baseUrl": "http://127.0.0.1:9/v1",
            "model": "m",
            "apiKey": "test-key",
            "providerOrder": ["prov-a", "prov-b"]
        }
    }});
    std::fs::write(&cfg_path, file_cfg.to_string()).expect("write cfg");
    let out = Command::new(bin())
        .args(["--v2-check-config", "--config"])
        .arg(&cfg_path)
        .output()
        .expect("run v2-check-config");
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let stderr = String::from_utf8_lossy(&out.stderr).to_string();
    assert!(
        out.status.success(),
        "check-config failed: {stdout} {stderr}"
    );
    assert!(
        stdout.contains("providerOrder=prov-a,prov-b"),
        "check-config stdout: {stdout}"
    );
    assert!(!stdout.contains("test-key"), "leaked key: {stdout}");

    // --v2-status（JSON + 文本）包含 providerOrder。
    let cfg_parsed = V2BotConfig::from_value(&file_cfg, false).unwrap().unwrap();
    let report =
        status::collect_status(&cfg_path.to_string_lossy(), &cfg_parsed).expect("collect status");
    let value = report.to_value();
    assert_eq!(value["llm"]["providerOrder"], json!(["prov-a", "prov-b"]));
    let text = report.to_text();
    assert!(
        text.contains("providerOrder=prov-a,prov-b"),
        "status text: {text}"
    );

    // --v2-doctor 的 llm 检查包含 providerOrder。
    let out = Command::new(bin())
        .args(["--v2-doctor", "--config"])
        .arg(&cfg_path)
        .output()
        .expect("run v2-doctor");
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let stderr = String::from_utf8_lossy(&out.stderr).to_string();
    assert!(
        stdout.contains("providerOrder=prov-a,prov-b"),
        "doctor stdout: {stdout}\nstderr: {stderr}"
    );

    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
    let _ = Path::new(&cfg_path);
    // 避免未使用导入告警（Duration 在 slow mock 中以 ms 使用）。
    let _ = Duration::from_millis(1);
}
