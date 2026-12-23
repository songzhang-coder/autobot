//! v2bot 最小唤醒闭环集成测试（T1–T5）：全部离线，模型端点用本进程内 TCP mock。
//!
//! 只读断言：请求体、消息落库、outbox、幂等、重启恢复、工具回灌、CLI 自检。
//! 需要 `--features headless,v2-bot`；T6（headless-only 兼容）由 CI 的
//! `cargo check/test --features headless` 承担。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use serde_json::{json, Value};

use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::{now_secs, scheduler};

mod common;
use common::{bot, cleanup, config, temp_path, workspace, MockLlm};

/// T1：一次到期唤醒 → 1 次模型请求、2 条消息、≥3 条 outbox、调度清空。
#[test]
fn t1_one_wake_end_to_end() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "第一轮唤醒完成。"}}]
    })]);
    let db_path = temp_path("t1.sqlite");
    let ws = workspace("t1-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.due, 1);
    assert_eq!(report.ran, 1);
    assert_eq!(report.failed, 0);
    // R29：rounds 统计 LLM 请求轮次（无工具的直接回复=1）。
    assert_eq!(report.rounds_total, 1, "direct reply is 1 LLM round");
    assert_eq!(report.tool_calls_total, 0);
    assert_eq!(mock.request_count(), 1);
    let (path, body) = mock.request(0);
    assert_eq!(path, "/v1/chat/completions");
    assert_eq!(body["model"], "mock-model");
    assert_eq!(body["stream"], false);
    let messages = body["messages"].as_array().expect("messages array");
    assert!(messages.len() >= 2, "system + user");
    assert_eq!(messages[0]["role"], "system");
    assert_eq!(messages[messages.len() - 1]["role"], "user");
    assert_eq!(body["tools"][0]["function"]["name"], "read_file");

    let counts = db.counts().expect("counts");
    assert_eq!(counts.messages, 2);
    let types = db.outbox_types().expect("outbox types");
    for want in ["bot.wake.started", "turn.message", "turn.terminal"] {
        assert!(
            types.iter().any(|t| t == want),
            "outbox missing {want}: {types:?}"
        );
    }
    let saved = db.get_bot("bot-test").expect("get bot").expect("bot row");
    assert_eq!(saved.next_wake_at, None, "one-shot wake clears schedule");
    drop(db);
    cleanup(&db_path);
}

/// T2：崩溃残留的 running 唤醒在重启时标 failed 并写 outbox，随后调度仍可推进。
#[test]
fn t2_restart_recovery_marks_orphan_run() {
    let db_path = temp_path("t2.sqlite");
    let ws = workspace("t2-ws");
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        db.upsert_bot(&bot(Some(0), "")).expect("upsert bot");
        let session = db.create_session("bot-test", 10).expect("session");
        assert!(db
            .claim_wake("bot-test:0", "bot-test", &session, "cron", 0, 10)
            .expect("claim"));
    }
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("reopen db");
    let recovered = scheduler::recover_on_start(&db, 20).expect("recover");
    assert_eq!(recovered, 1);
    let types = db.outbox_types().expect("outbox types");
    assert!(types.iter().any(|t| t == "turn.terminal"), "{types:?}");
    let counts = db.counts().expect("counts");
    assert_eq!(counts.wake_runs, 1);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// T3：工具轮 —— 第一次返回 tool_calls，第二次返回最终文本，工具结果回灌进第二次请求。
#[test]
fn t3_tool_round_feeds_file_content_back() {
    let ws = workspace("t3-ws");
    std::fs::write(ws.join("note.txt"), "工作区里的待办：写报告\n").expect("write note");
    std::fs::write(ws.join("MEMORY.md"), "工作区记忆：先写报告再休息").expect("write memory");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_1", "type": "function", "function": {"name": "read_file", "arguments": "{\"path\":\"note.txt\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "已读过 note.txt，继续推进。"}}]}),
    ]);
    let db_path = temp_path("t3.sqlite");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.ran, 1);
    // R29：1 次工具轮 + 最终回复 = 2 次 LLM 请求轮次，工具调用 1 次。
    assert_eq!(
        report.rounds_total, 2,
        "tool round + final reply = 2 LLM turns"
    );
    assert_eq!(report.tool_calls_total, 1);
    assert_eq!(mock.request_count(), 2);
    let (_, second) = mock.request(1);
    let second_text = second.to_string();
    assert!(
        second_text.contains("写报告"),
        "tool result not fed back: {second_text}"
    );
    // M2.5：system 提示含 bot 名/ID、workspace 与 MEMORY.md 记忆。
    let (_, first) = mock.request(0);
    let system = first["messages"][0]["content"]
        .as_str()
        .expect("system prompt");
    for want in [
        "test bot",
        "bot-test",
        ws.to_string_lossy().as_ref(),
        "工作区记忆：先写报告再休息",
    ] {
        assert!(system.contains(want), "system missing {want:?}: {system}");
    }
    // M2.4：默认策略暴露 read/write/list/stat，不暴露默认关闭的 exec。
    let tool_names: Vec<&str> = first["tools"]
        .as_array()
        .expect("tools")
        .iter()
        .filter_map(|t| t["function"]["name"].as_str())
        .collect();
    for want in ["read_file", "write_file", "list_dir", "stat"] {
        assert!(tool_names.contains(&want), "missing {want}: {tool_names:?}");
    }
    assert!(!tool_names.contains(&"exec"), "{tool_names:?}");
    let messages = second["messages"].as_array().expect("messages");
    assert!(
        messages
            .iter()
            .any(|m| m["role"] == "tool" && m["tool_call_id"] == "call_1"),
        "{messages:?}"
    );
    // 落库：user / assistant(tool_calls) / tool / assistant
    let session = db
        .latest_session("bot-test")
        .expect("session")
        .expect("has session");
    let tail = db.messages_tail(&session, 10).expect("tail");
    let roles: Vec<&str> = tail.iter().map(|m| m.role.as_str()).collect();
    assert_eq!(roles, vec!["user", "assistant", "tool", "assistant"]);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// T4：同一 scheduled_at 重复调度只跑一次（wake_runs 主键幂等）。
#[test]
fn t4_same_scheduled_at_runs_once() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "幂等轮"}}]
    })]);
    let db_path = temp_path("t4.sqlite");
    let ws = workspace("t4-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot(Some(now), "")).expect("upsert bot");

    let first = scheduler::run_due_wakes_once(&db, &cfg, now).expect("first run");
    assert_eq!(first.ran, 1);
    // 模拟另一进程/重入把同一到期时间又写了回来。
    db.set_next_wake("bot-test", Some(now), now)
        .expect("reset schedule");
    let second = scheduler::run_due_wakes_once(&db, &cfg, now).expect("second run");
    assert_eq!(second.due, 1);
    assert_eq!(second.ran, 0);
    assert_eq!(second.skipped, 1);
    assert_eq!(
        mock.request_count(),
        1,
        "same wake_id must not call the model twice"
    );
    let counts = db.counts().expect("counts");
    assert_eq!(counts.wake_runs, 1);
    assert_eq!(counts.messages, 2);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// T5：`--v2-selftest --config <临时配置>` 走真实二进制，输出 JSON 且退出码 0。
#[test]
fn t5_cli_selftest_reports_ok() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "自检通过"}}]
    })]);
    let ws = workspace("t5-ws");
    let db_path = temp_path("t5.sqlite");
    let cfg_path = temp_path("t5.json");
    let cfg = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "llm": {
                "baseUrl": mock.base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            }
        }
    });
    std::fs::write(&cfg_path, cfg.to_string()).expect("write config");

    let out = std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .arg("--v2-selftest")
        .arg("--config")
        .arg(&cfg_path)
        .output()
        .expect("run selftest");
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let stderr = String::from_utf8_lossy(&out.stderr).to_string();
    assert!(
        out.status.success(),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    let report: Value = serde_json::from_str(stdout.trim()).expect("json report");
    assert_eq!(report["ok"], true, "{report}");
    assert!(report["messages"].as_i64().unwrap_or(0) >= 2, "{report}");
    assert_eq!(report["model"], "mock-model");
    assert_eq!(mock.request_count(), 1);
    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}
