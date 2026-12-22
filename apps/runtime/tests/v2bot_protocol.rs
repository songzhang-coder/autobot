#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::fs;
use std::path::PathBuf;

use serde_json::json;

use autoai_runtime::v2bot::protocol::{
    negotiate_capabilities, redact_value, Envelope, MessageType, ProtocolError, CAPABILITIES,
    MAX_FRAME_BYTES, PROTOCOL_VERSION, REQUIRED_CAPABILITY,
};

fn fixtures_dir() -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR"))
        .join("..")
        .join("..")
        .join("docs")
        .join("v2-node-fixtures")
}

fn read_fixture(name: &str) -> String {
    fs::read_to_string(fixtures_dir().join(name))
        .unwrap_or_else(|e| panic!("read fixture {name}: {e}"))
}

fn fixture_names() -> Vec<String> {
    let mut names: Vec<String> = fs::read_dir(fixtures_dir())
        .expect("read fixtures dir")
        .filter_map(|e| e.ok())
        .filter(|e| e.path().extension().map(|x| x == "json").unwrap_or(false))
        .map(|e| e.file_name().to_string_lossy().into_owned())
        .collect();
    names.sort();
    names
}

#[test]
fn p1_all_fixtures_decode_on_both_sides() {
    let names = fixture_names();
    assert_eq!(names.len(), 16, "expected 16 shared fixtures: {names:?}");
    for name in &names {
        let raw = read_fixture(name);
        let env = Envelope::parse(&raw).unwrap_or_else(|e| panic!("{name}: {e}"));
        assert_eq!(env.v, PROTOCOL_VERSION, "{name}");
        assert!(!env.id.is_empty(), "{name}");
        assert_eq!(env.node_id, "rt-6c2112a44e224a4e", "{name}");
        assert!(env.data.is_object(), "{name}");
        assert!(
            MessageType::parse(env.msg_type.as_str()).is_some(),
            "{name}"
        );
        // encode -> parse must round-trip.
        let encoded = env
            .encode()
            .unwrap_or_else(|e| panic!("{name} encode: {e}"));
        let again = Envelope::parse(&encoded).unwrap_or_else(|e| panic!("{name} reparse: {e}"));
        assert_eq!(again.msg_type, env.msg_type, "{name}");
        assert_eq!(again.id, env.id, "{name}");
        assert_eq!(again.data, env.data, "{name}");
    }
}

#[test]
fn p1_fixture_details() {
    let hello = Envelope::parse(&read_fixture("hello_ok.json")).unwrap();
    assert_eq!(hello.msg_type, MessageType::NodeHello);
    assert_eq!(hello.data["protocolVersion"], json!(2));
    assert_eq!(
        hello.data["capabilities"][0],
        json!("bot.host"),
        "capabilities order"
    );

    let welcome = Envelope::parse(&read_fixture("welcome_ok.json")).unwrap();
    assert_eq!(welcome.msg_type, MessageType::NodeWelcome);
    assert_eq!(welcome.data["heartbeatSec"], json!(20));

    let reject = Envelope::parse(&read_fixture("reject_version.json")).unwrap();
    assert_eq!(reject.msg_type, MessageType::NodeReject);
    assert_eq!(reject.data["reason"], json!("unsupported_version"));

    let assign = Envelope::parse(&read_fixture("bot_assign.json")).unwrap();
    assert_eq!(assign.msg_type, MessageType::BotAssign);
    assert_eq!(assign.bot_id.as_deref(), Some("bot-1"));
    assert_eq!(assign.data["configVersion"], json!(1));
    assert!(assign.data["bot"].is_object());

    let cfg = Envelope::parse(&read_fixture("bot_config.json")).unwrap();
    assert_eq!(cfg.msg_type, MessageType::BotConfig);
    assert_eq!(cfg.data["patch"]["model"], json!("mock-b2"));

    let prov = Envelope::parse(&read_fixture("provider_config.json")).unwrap();
    assert_eq!(prov.msg_type, MessageType::ProviderConfig);
    for key in ["apiKey", "authToken"] {
        let v = prov.data["sealed"][key].as_str().expect("sealed field");
        assert!(v.starts_with("nv1:"), "sealed.{key} not nv1: {v}");
    }

    let prompt = Envelope::parse(&read_fixture("turn_prompt.json")).unwrap();
    assert_eq!(prompt.msg_type, MessageType::TurnPrompt);
    assert_eq!(prompt.bot_id.as_deref(), Some("bot-1"));
    assert_eq!(prompt.idempotency_key.as_deref(), Some("bot-1:s-1:0001"));

    let item = Envelope::parse(&read_fixture("turn_event_item.json")).unwrap();
    assert_eq!(item.msg_type, MessageType::TurnEvent);
    assert_eq!(item.seq, Some(1));
    assert_eq!(item.data["kind"], json!("delta"));
    assert_eq!(item.data["eventId"], json!("evt-0001"));

    let terminal = Envelope::parse(&read_fixture("turn_terminal.json")).unwrap();
    assert_eq!(terminal.msg_type, MessageType::TurnEvent);
    assert_eq!(terminal.data["kind"], json!("terminal"));
    assert_eq!(terminal.data["type"], json!("turn.terminal"));

    let perm = Envelope::parse(&read_fixture("permission_request.json")).unwrap();
    assert_eq!(perm.msg_type, MessageType::PermissionRequest);
    assert_eq!(perm.data["tool"], json!("exec"));
    assert_eq!(perm.data["expiresAt"], json!("2026-12-21T15:01:00Z"));
    assert_eq!(perm.data["runId"], json!("gw-run-fixture-1"));

    let perm_resp = Envelope::parse(&read_fixture("permission_response.json")).unwrap();
    assert_eq!(perm_resp.msg_type, MessageType::PermissionResponse);
    assert_eq!(perm_resp.data["requestId"], json!("perm-1"));
    assert_eq!(perm_resp.data["decision"], json!("allow"));

    let push = Envelope::parse(&read_fixture("sync_push.json")).unwrap();
    assert_eq!(push.msg_type, MessageType::SyncPush);
    assert_eq!(push.data["events"].as_array().map(|a| a.len()), Some(2));

    let ack = Envelope::parse(&read_fixture("sync_ack.json")).unwrap();
    assert_eq!(ack.msg_type, MessageType::SyncAck);
    assert_eq!(ack.data["cursor"], json!(2));

    let mem_req = Envelope::parse(&read_fixture("memory_request.json")).unwrap();
    assert_eq!(mem_req.msg_type, MessageType::MemoryRequest);
    assert_eq!(mem_req.bot_id.as_deref(), Some("bot-1"));
    assert_eq!(mem_req.data["requestId"], json!("mem-req-1"));
    assert_eq!(mem_req.data["action"], json!("add"));
    assert_eq!(mem_req.data["layer"], json!("profile"));

    let mem_resp = Envelope::parse(&read_fixture("memory_response.json")).unwrap();
    assert_eq!(mem_resp.msg_type, MessageType::MemoryResponse);
    assert_eq!(mem_resp.data["requestId"], json!("mem-req-1"));
    assert_eq!(mem_resp.data["ok"], json!(true));
    assert_eq!(mem_resp.data["item"]["source"], json!("web"));
}

#[test]
fn p2_reject_matrix() {
    let long = "x".repeat(MAX_FRAME_BYTES + 16);
    let cases: Vec<(&str, String, &str)> = vec![
        (
            "too_large",
            format!(
                r#"{{"v":2,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":{{"pad":"{long}"}}}}"#
            ),
            "frame_too_large",
        ),
        ("invalid_json", "{not json".into(), "invalid_json"),
        (
            "bad_version",
            r#"{"v":1,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":{}}"#.into(),
            "unsupported_version",
        ),
        (
            "unknown_type",
            r#"{"v":2,"type":"node.bogus","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":{}}"#.into(),
            "unknown_type",
        ),
        (
            "missing_id",
            r#"{"v":2,"type":"node.hello","id":"","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":{}}"#.into(),
            "missing_id",
        ),
        (
            "missing_node",
            r#"{"v":2,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","data":{}}"#.into(),
            "missing_node_id",
        ),
        (
            "missing_data",
            r#"{"v":2,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1"}"#.into(),
            "invalid_data",
        ),
        (
            "array_data",
            r#"{"v":2,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":[]}"#.into(),
            "invalid_data",
        ),
        (
            "bad_ts",
            r#"{"v":2,"type":"node.hello","id":"1","ts":"yesterday","nodeId":"rt-1","data":{}}"#.into(),
            "invalid_ts",
        ),
        (
            "negative_seq",
            r#"{"v":2,"type":"turn.event","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","seq":-1,"data":{}}"#.into(),
            "invalid_seq",
        ),
    ];
    for (name, raw, want_code) in cases {
        let err = Envelope::parse(&raw).expect_err(name);
        assert_eq!(err.code(), want_code, "{name}: {err}");
    }
    let _ = ProtocolError::MissingCapability(REQUIRED_CAPABILITY.to_string());
    assert_eq!(CAPABILITIES.len(), 5);
}

#[test]
fn p3_round_trip_stable_and_omits_empty_optional() {
    let raw = read_fixture("sync_ack.json");
    let env = Envelope::parse(&raw).unwrap();
    let out1 = env.encode().unwrap();
    let env2 = Envelope::parse(&out1).unwrap();
    let out2 = env2.encode().unwrap();
    assert_eq!(out1, out2, "encode must be stable");
    assert!(
        !out1.contains("sessionId"),
        "empty optional emitted: {out1}"
    );
    assert!(
        !out1.contains("sessionId"),
        "empty optional emitted: {out1}"
    );
    assert!(!out1.contains("\"ack\":true"), "false ack emitted: {out1}");

    let prompt = Envelope::parse(&read_fixture("turn_prompt.json")).unwrap();
    let round = Envelope::parse(&prompt.encode().unwrap()).unwrap();
    assert_eq!(round.bot_id, prompt.bot_id);
    assert_eq!(round.session_id, prompt.session_id);
    assert_eq!(round.idempotency_key, prompt.idempotency_key);
    assert_eq!(round.data, prompt.data);
}

#[test]
fn p4_capability_negotiation_matrix() {
    let server: Vec<String> = vec![
        "bot.host".into(),
        "bot.offline".into(),
        "provider.push".into(),
        "session.sync".into(),
    ];
    let client: Vec<String> = vec![
        "session.sync".into(),
        "bot.host".into(),
        "provider.push".into(),
        "unknown.feature".into(),
    ];
    let got = negotiate_capabilities(&server, &client).unwrap();
    assert_eq!(
        got,
        vec![
            "bot.host".to_string(),
            "provider.push".to_string(),
            "session.sync".to_string()
        ]
    );
    // Unknown capabilities are ignored; required bot.host missing is an error.
    let err = negotiate_capabilities(&vec!["provider.push".into()], &vec!["bot.host".into()])
        .unwrap_err();
    assert_eq!(err.code(), "missing_capability");
    // Order of input does not affect canonical output order.
    let a = negotiate_capabilities(&server, &client).unwrap();
    let b = negotiate_capabilities(
        &vec![
            "session.sync".into(),
            "provider.push".into(),
            "bot.host".into(),
        ],
        &vec![
            "provider.push".into(),
            "bot.host".into(),
            "session.sync".into(),
        ],
    )
    .unwrap();
    assert_eq!(a, b);
}

#[test]
fn p5_redaction_masks_plaintext_but_keeps_nv1() {
    let env = Envelope::parse(&read_fixture("provider_config.json")).unwrap();
    let red = env.redacted();
    let s = serde_json::to_string(&red).unwrap();
    assert!(!s.contains("test-key"), "plaintext leaked: {s}");
    // nv1: sealed values are kept so protocol debugging remains possible.
    assert!(s.contains("nv1:AAAAAAAAAAAAAAAA:"), "sealed lost: {s}");

    let value = json!({
        "apiKey": "test-key",
        "authToken": "Bearer abcdef",
        "nested": [{"token": "abc", "sealed": "nv1:x:y", "ok": "hello"}]
    });
    let out = redact_value(&value);
    let out_s = serde_json::to_string(&out).unwrap();
    for bad in ["test-key", "Bearer abcdef", "\"abc\""] {
        assert!(!out_s.contains(bad), "missed {bad}: {out_s}");
    }
    assert!(out_s.contains("hello"));
    assert!(out_s.contains("nv1:x:y"));
}
