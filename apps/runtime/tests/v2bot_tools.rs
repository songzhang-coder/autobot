//! M2.4 工具集集成测试（TL1–TL3）：mock LLM 全离线，只用临时目录与无害命令。
//!
//! - TL1：write_file 写后 read_file 读回，工具结果回灌进下一次请求。
//! - TL2：exec 默认关闭——模型请求 exec 也不会执行命令，工具返回 error。
//! - TL3：越界路径 `../escape` 被拒绝，不产生文件。
//!
//! 需要 `--features headless,v2-bot`。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::tools::{ExecPolicy, ToolPolicy};
use autoai_runtime::v2bot::{now_secs, scheduler};

mod common;
use common::{bot, cleanup, config, temp_path, workspace, MockLlm};

fn tool_names(body: &Value) -> Vec<String> {
    body["tools"]
        .as_array()
        .map(|arr| {
            arr.iter()
                .filter_map(|t| t["function"]["name"].as_str().map(str::to_string))
                .collect()
        })
        .unwrap_or_default()
}

/// TL1：mock 第 1 次返回 write_file，第 2 次返回 read_file，第 3 次最终文本。
#[test]
fn tl1_write_then_read_round_trip() {
    let ws = workspace("tl1-ws");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_w", "type": "function", "function": {"name": "write_file",
             "arguments": "{\"path\":\"out.txt\",\"content\":\"hello from tl1\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_r", "type": "function", "function": {"name": "read_file",
             "arguments": "{\"path\":\"out.txt\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "已写入并读回。"}}]}),
    ]);
    let db_path = temp_path("tl1.sqlite");
    let cfg = config(&mock.base_url, &db_path, &ws);
    assert!(cfg.tools.allow_write, "write_file default enabled");
    assert!(!cfg.tools.exec.enabled, "exec default disabled");
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.ran, 1);
    assert_eq!(report.tool_calls_total, 2);
    assert_eq!(mock.request_count(), 3);

    // 第一次请求暴露 read/write/list/stat，但不暴露未启用的 exec。
    let (_, first) = mock.request(0);
    let names = tool_names(&first);
    for want in ["read_file", "write_file", "list_dir", "stat"] {
        assert!(names.iter().any(|n| n == want), "missing {want}: {names:?}");
    }
    assert!(
        !names.iter().any(|n| n == "exec"),
        "exec must be hidden: {names:?}"
    );

    // 文件已落盘。
    let content = std::fs::read_to_string(ws.join("out.txt")).expect("written file");
    assert_eq!(content, "hello from tl1");

    // 第二次请求包含 write_file 的工具结果；第三次请求包含 read_file 读回的内容。
    let (_, second) = mock.request(1);
    let second_text = second.to_string();
    assert!(second_text.contains("call_w"), "{second_text}");
    assert!(second_text.contains("wrote"), "{second_text}");
    let (_, third) = mock.request(2);
    let third_text = third.to_string();
    assert!(
        third_text.contains("hello from tl1"),
        "read_file result not fed back: {third_text}"
    );

    // 消息落库：user / assistant(write) / tool / assistant(read) / tool / assistant(final)
    let session = db
        .latest_session("bot-test")
        .expect("session")
        .expect("has session");
    let tail = db.messages_tail(&session, 20).expect("tail");
    let roles: Vec<&str> = tail.iter().map(|m| m.role.as_str()).collect();
    assert_eq!(
        roles,
        vec![
            "user",
            "assistant",
            "tool",
            "assistant",
            "tool",
            "assistant"
        ]
    );
    let last = tail.last().expect("last");
    assert_eq!(last.content, "已写入并读回。");
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// TL2：exec 默认关闭——模型返回 exec tool_call 不会执行命令，工具结果为错误。
#[test]
fn tl2_exec_disabled_by_default() {
    let ws = workspace("tl2-ws");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_x", "type": "function", "function": {"name": "exec",
             "arguments": "{\"argv\":[\"touch\",\"pwned.txt\"]}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "exec 不可用，本轮结束。"}}]}),
    ]);
    let db_path = temp_path("tl2.sqlite");
    let cfg = config(&mock.base_url, &db_path, &ws);
    assert!(!cfg.tools.exec.enabled);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.ran, 1);
    assert_eq!(mock.request_count(), 2);

    let (_, first) = mock.request(0);
    assert!(!tool_names(&first).iter().any(|n| n == "exec"));

    // 第二次请求里回灌的 tool 消息是错误，且未产生命令副作用。
    let (_, second) = mock.request(1);
    let tool_msg = second["messages"]
        .as_array()
        .expect("messages")
        .iter()
        .find(|m| m["role"] == "tool" && m["tool_call_id"] == "call_x")
        .expect("tool message");
    let text = tool_msg["content"].as_str().unwrap_or_default().to_string();
    assert!(text.starts_with("ERROR:"), "{text}");
    assert!(
        text.contains("disabled") || text.contains("unknown tool"),
        "{text}"
    );
    assert!(!ws.join("pwned.txt").exists(), "exec must not run");

    // 最终文本仍落库。
    let session = db
        .latest_session("bot-test")
        .expect("session")
        .expect("has session");
    let tail = db.messages_tail(&session, 10).expect("tail");
    assert_eq!(
        tail.last().map(|m| m.content.as_str()),
        Some("exec 不可用，本轮结束。")
    );
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// TL3：write_file 越界路径 `../escape` 被拒绝，不写文件，模型收到 tool error。
#[test]
fn tl3_write_escape_is_rejected() {
    let ws = workspace("tl3-ws");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_e", "type": "function", "function": {"name": "write_file",
             "arguments": "{\"path\":\"../escape.txt\",\"content\":\"nope\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "越界被拒绝。"}}]}),
    ]);
    let db_path = temp_path("tl3.sqlite");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.ran, 1);
    let (_, second) = mock.request(1);
    let tool_msg = second["messages"]
        .as_array()
        .expect("messages")
        .iter()
        .find(|m| m["role"] == "tool" && m["tool_call_id"] == "call_e")
        .expect("tool message");
    let text = tool_msg["content"].as_str().unwrap_or_default().to_string();
    assert!(text.starts_with("ERROR:"), "{text}");
    assert!(
        ws.parent()
            .map(|p| !p.join("escape.txt").exists())
            .unwrap_or(true),
        "escaped file must not exist"
    );
    assert!(!ws.join("escape.txt").exists());
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// CFG：tools 配置默认值与 clamp；缺失时保持 M1 行为（read 开、其它默认开、exec 关）。
#[test]
fn cfg_tools_defaults_and_clamps() {
    let root = json!({"v2bot": {"enabled": false}});
    let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
    assert_eq!(cfg.tools.exec, ExecPolicy::default());
    assert!(cfg.tools.allow_write);
    assert!(cfg.tools.allow_list_dir);
    assert!(cfg.tools.allow_stat);
    assert_eq!(cfg.tools.max_write_bytes, 256 * 1024);
    assert_eq!(cfg.tools.max_list_entries, 500);
    assert!(!cfg.tools.exec.enabled);
    assert!(cfg.tools.exec.allow.is_empty());
    assert_eq!(cfg.tools.exec.timeout_sec, 10);
    assert_eq!(cfg.tools.exec.max_output_bytes, 64 * 1024);

    let root = json!({"v2bot": {"enabled": false, "tools": {
        "allowWrite": false,
        "allowListDir": false,
        "allowStat": false,
        "maxWriteBytes": 999999999,
        "maxListEntries": 0,
        "exec": {
            "enabled": true,
            "allow": ["true", "printf"],
            "timeoutSec": 0,
            "maxOutputBytes": 999999999,
            "path": "/usr/bin"
        }
    }}});
    let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
    assert!(!cfg.tools.allow_write);
    assert!(!cfg.tools.allow_list_dir);
    assert!(!cfg.tools.allow_stat);
    assert_eq!(cfg.tools.max_write_bytes, 16 * 1024 * 1024);
    assert_eq!(cfg.tools.max_list_entries, 1);
    assert!(cfg.tools.exec.enabled);
    assert_eq!(cfg.tools.exec.allow, vec!["true", "printf"]);
    assert_eq!(cfg.tools.exec.timeout_sec, 1);
    assert_eq!(cfg.tools.exec.max_output_bytes, 10 * 1024 * 1024);
    assert_eq!(cfg.tools.exec.path.as_deref(), Some("/usr/bin"));

    // 非法 shape 报错。
    let bad = json!({"v2bot": {"enabled": false, "tools": []}});
    assert!(V2BotConfig::from_value(&bad, false).is_err());
    let bad_exec = json!({"v2bot": {"enabled": false, "tools": {"exec": []}}});
    assert!(V2BotConfig::from_value(&bad_exec, false).is_err());

    // policy 构造器默认值与配置默认一致。
    let p = ToolPolicy::new("/tmp/ws");
    assert!(p.allow_write);
    assert!(!p.exec.enabled);
}

/// CLI：`--v2-check-config` 输出工具策略摘要；exec.enabled=true 时打印警告。
#[test]
fn cli_check_config_tools_summary_and_exec_warning() {
    let ws = workspace("cli-ws");
    let cfg_path = temp_path("cli-tools.json");
    let cfg = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": temp_path("cli.sqlite").to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "tools": {
                "allowWrite": false,
                "maxWriteBytes": 1024,
                "exec": {"enabled": true, "allow": ["true", "printf"], "timeoutSec": 3, "maxOutputBytes": 4096}
            },
            "llm": {"baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k", "model": "m"}
        }
    });
    std::fs::write(&cfg_path, cfg.to_string()).expect("write config");
    let out = std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .args(["--v2-check-config", "--config"])
        .arg(&cfg_path)
        .output()
        .expect("run check-config");
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let stderr = String::from_utf8_lossy(&out.stderr).to_string();
    assert!(out.status.success(), "stdout={stdout} stderr={stderr}");
    assert!(stdout.contains("tools.read=true"), "{stdout}");
    assert!(stdout.contains("write=false"), "{stdout}");
    assert!(stdout.contains("maxWriteBytes=1024"), "{stdout}");
    assert!(stdout.contains("tools.exec.enabled=true"), "{stdout}");
    assert!(stdout.contains("allow=[true,printf]"), "{stdout}");
    assert!(stdout.contains("timeoutSec=3"), "{stdout}");
    assert!(stdout.contains("maxOutputBytes=4096"), "{stdout}");
    assert!(stdout.contains("WARNING"), "{stdout}");
    assert!(stdout.contains("不是安全沙箱"), "{stdout}");

    // 默认配置（无 tools 块）：exec 关，不打印警告。
    let cfg_path2 = temp_path("cli-tools-default.json");
    let cfg2 = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": temp_path("cli2.sqlite").to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "llm": {"baseUrl": "http://127.0.0.1:9/v1", "apiKey": "k", "model": "m"}
        }
    });
    std::fs::write(&cfg_path2, cfg2.to_string()).expect("write config2");
    let out2 = std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .args(["--v2-check-config", "--config"])
        .arg(&cfg_path2)
        .output()
        .expect("run check-config default");
    let stdout2 = String::from_utf8_lossy(&out2.stdout).to_string();
    assert!(out2.status.success(), "{stdout2}");
    assert!(stdout2.contains("tools.exec.enabled=false"), "{stdout2}");
    assert!(!stdout2.contains("WARNING"), "{stdout2}");
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_file(&cfg_path2);
    let _ = std::fs::remove_dir_all(&ws);
}
