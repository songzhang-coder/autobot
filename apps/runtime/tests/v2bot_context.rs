//! M2.5 会话/上下文管理测试：确定性字符预算裁剪、记忆注入、会话列表与标题。
//!
//! 全部离线：模型端点用 `common::MockLlm`，DB 与工作区都在临时目录。
//! 先红后绿：本文件先于实现落地，引用 `v2bot::context` 等新 API。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::Path;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::context::{self, ContextPolicy};
use autoai_runtime::v2bot::db::{Db, MessageRow};
use autoai_runtime::v2bot::{agent, now_secs, scheduler};

mod common;
use common::{bot, cleanup, config, temp_path, workspace, MockLlm};

fn cfg_with_context(
    base_url: &str,
    db_path: &Path,
    ws: &Path,
    context: Option<Value>,
    memory_file: Option<&str>,
    history_limit: i64,
) -> V2BotConfig {
    let mut root = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "tzOffsetMinutes": 480,
            "historyLimit": history_limit,
            "toolRounds": 2,
            "llm": {
                "baseUrl": base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            }
        }
    });
    if let Some(ctx) = context {
        root["v2bot"]["context"] = ctx;
    }
    if let Some(mf) = memory_file {
        root["v2bot"]["memoryFile"] = json!(mf);
    }
    V2BotConfig::from_value(&root, false)
        .expect("config parses")
        .expect("v2bot section present")
}

fn mrow(
    id: i64,
    role: &str,
    content: &str,
    tool_calls: Option<&str>,
    tool_call_id: Option<&str>,
) -> MessageRow {
    let cost =
        content.chars().count() as i64 + tool_calls.map(|s| s.chars().count()).unwrap_or(0) as i64;
    MessageRow {
        id,
        role: role.into(),
        content: content.into(),
        tool_calls: tool_calls.map(str::to_string),
        tool_call_id: tool_call_id.map(str::to_string),
        char_count: cost,
    }
}

fn run_cli(args: &[&str]) -> std::process::Output {
    std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .args(args)
        .output()
        .expect("run autoai-runtime")
}

// ---------- 单元 ----------

#[test]
fn u1_select_history_budget_and_tool_pair_expansion() {
    // 10 条消息、预算只够 3 条 → 从最新向前选，不含更老消息。
    let history: Vec<MessageRow> = (0..10)
        .map(|i| mrow(i, "user", &format!("m{i}"), None, None))
        .collect();
    let picked = context::select_history(&history, 6);
    let ids: Vec<i64> = picked.iter().map(|m| m.id).collect();
    assert_eq!(ids, vec![7, 8, 9]);

    // 起点是 tool：自动向前扩展对应 assistant tool_calls。
    let calls =
        r#"[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{}"}}]"#;
    let seq = vec![
        mrow(1, "user", "u0", None, None),
        mrow(2, "assistant", "", Some(calls), None),
        mrow(3, "tool", "tool-result-abc", None, Some("c1")),
        mrow(4, "user", "tail", None, None),
    ];
    // 4 + 15 + 6 = 25 > 20；先选 tail(4) + tool(15)，再加 assistant(79) 会超 → 回补 assistant。
    let picked = context::select_history(&seq, 20);
    let ids: Vec<i64> = picked.iter().map(|m| m.id).collect();
    assert_eq!(
        ids,
        vec![2, 3, 4],
        "window must expand to assistant tool_calls"
    );
    assert_eq!(picked[0].role, "assistant");
    assert!(picked[0].tool_calls.is_some());
    assert_eq!(picked[1].tool_call_id.as_deref(), Some("c1"));

    // DB 窗口同样保证 tool 对完整。
    let db = Db::open_in_memory().unwrap();
    db.upsert_bot(&bot(None, "")).unwrap();
    let sid = db.create_session_with_title("bot-test", "t", 10).unwrap();
    db.insert_message(&sid, "user", "u0", None, None, None, 11)
        .unwrap();
    db.insert_message(&sid, "assistant", "", Some(calls), None, None, 12)
        .unwrap();
    db.insert_message(&sid, "tool", "tool-result-abc", None, Some("c1"), None, 13)
        .unwrap();
    db.insert_message(&sid, "user", "tail", None, None, None, 14)
        .unwrap();
    let window = db.messages_window(&sid, 20).unwrap();
    let roles: Vec<&str> = window.iter().map(|m| m.role.as_str()).collect();
    assert_eq!(roles, vec!["assistant", "tool", "user"]);
}

#[test]
fn u2_char_count_counts_chars_and_legacy_fallback() {
    let db = Db::open_in_memory().unwrap();
    db.upsert_bot(&bot(None, "")).unwrap();
    let sid = db.create_session_with_title("bot-test", "t", 10).unwrap();
    db.insert_message(&sid, "user", "中文😀abc", None, None, None, 11)
        .unwrap();
    let calls =
        r#"[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{}"}}]"#;
    db.insert_message(&sid, "assistant", "", Some(calls), None, None, 12)
        .unwrap();
    let tail = db.messages_tail(&sid, 10).unwrap();
    assert_eq!(tail[0].char_count, 6, "中文/emoji 按字符计");
    assert_eq!(tail[1].char_count, calls.chars().count() as i64);

    // 旧行 char_count=0 回退到 content 字符数。
    let legacy = MessageRow {
        id: 99,
        role: "user".into(),
        content: "中文😀".into(),
        tool_calls: None,
        tool_call_id: None,
        char_count: 0,
    };
    assert_eq!(context::effective_char_count(&legacy), 3);
    // 旧行 char_count=0 的窗口计算按 content 字符数回退（DB 层回退见 db.rs 迁移测试）。
    let legacy_rows = vec![
        mrow(1, "user", "旧消息一", None, None),
        mrow(2, "user", "旧消息二", None, None),
        mrow(3, "user", "旧消息三", None, None),
    ]
    .into_iter()
    .map(|mut m| {
        m.char_count = 0;
        m
    })
    .collect::<Vec<_>>();
    let picked = context::select_history(&legacy_rows, 8);
    let ids: Vec<i64> = picked.iter().map(|m| m.id).collect();
    assert_eq!(ids, vec![2, 3], "old rows fall back to content chars");
}

#[test]
fn u3_system_prompt_includes_bot_workspace_time_and_memory() {
    let ws = workspace("u3-ws");
    let db_path = temp_path("u3.sqlite");
    let cfg = config("http://127.0.0.1:1", &db_path, &ws);
    std::fs::write(ws.join("MEMORY.md"), "记忆：喜欢简洁回答。").unwrap();

    let b = bot(None, "");
    let prompt = context::build_system_prompt(&b, &cfg, 1_797_814_800);
    assert!(prompt.contains("test bot"), "{prompt}");
    assert!(prompt.contains("bot-test"), "{prompt}");
    assert!(prompt.contains(ws.to_string_lossy().as_ref()), "{prompt}");
    assert!(prompt.contains("2026-12-21"), "{prompt}");
    assert!(prompt.contains("记忆：喜欢简洁回答。"), "{prompt}");

    // MEMORY.md 不存在不报错。
    let ws2 = workspace("u3-ws-empty");
    let cfg2 = config("http://127.0.0.1:1", &db_path, &ws2);
    let prompt2 = context::build_system_prompt(&b, &cfg2, 1_797_814_800);
    assert!(prompt2.contains("test bot"));
    assert!(!prompt2.contains("记忆：喜欢简洁回答。"));

    // 按 memoryMaxChars 截断。
    std::fs::write(ws.join("MEMORY.md"), "0123456789ABCDEF").unwrap();
    let cfg3 = cfg_with_context(
        "http://127.0.0.1:1",
        &db_path,
        &ws,
        Some(json!({"memoryMaxChars": 10})),
        None,
        40,
    );
    let prompt3 = context::build_system_prompt(&b, &cfg3, 1_797_814_800);
    assert!(prompt3.contains("0123456789"), "{prompt3}");
    assert!(!prompt3.contains("ABCDEF"), "{prompt3}");

    let _ = std::fs::remove_dir_all(&ws);
    let _ = std::fs::remove_dir_all(&ws2);
}

#[test]
fn u4_title_truncates_or_uses_bot_name() {
    let b = bot(None, "");
    assert_eq!(
        context::fallback_title(&b, "  检查待办事项并简短汇报  ", 4),
        "检查待办"
    );
    assert_eq!(context::fallback_title(&b, "   ", 24), "test bot 会话");
    let mut unnamed = bot(None, "");
    unnamed.name = String::new();
    assert_eq!(context::fallback_title(&unnamed, "", 24), "bot-test 会话");

    let db = Db::open_in_memory().unwrap();
    db.upsert_bot(&b).unwrap();
    let title = context::fallback_title(&b, "第一轮：检查待办", 24);
    let sid = db
        .create_session_with_title("bot-test", &title, 100)
        .unwrap();
    let rows = db.list_sessions(Some("bot-test"), 10).unwrap();
    assert_eq!(rows.len(), 1);
    assert_eq!(rows[0].session_id, sid);
    assert_eq!(rows[0].title, "第一轮：检查待办");
    assert_eq!(rows[0].title_source, "fallback");
    // title 只在空时填。
    db.set_session_title_if_empty(&sid, "不会覆盖").unwrap();
    assert_eq!(
        db.list_sessions(Some("bot-test"), 10).unwrap()[0].title,
        "第一轮：检查待办"
    );
}

#[test]
fn u5_list_sessions_isolates_bots_orders_and_limits() {
    let db = Db::open_in_memory().unwrap();
    let mut b1 = bot(None, "");
    b1.bot_id = "bot-a".into();
    let mut b2 = bot(None, "");
    b2.bot_id = "bot-b".into();
    db.upsert_bot(&b1).unwrap();
    db.upsert_bot(&b2).unwrap();

    let a1 = db.create_session_with_title("bot-a", "a-old", 100).unwrap();
    let a2 = db.create_session_with_title("bot-a", "a-new", 300).unwrap();
    let a3 = db.create_session_with_title("bot-a", "a-mid", 200).unwrap();
    let b_1 = db.create_session_with_title("bot-b", "b-1", 400).unwrap();
    db.insert_message(&a2, "user", "hi", None, None, None, 301)
        .unwrap();

    let rows = db.list_sessions(Some("bot-a"), 10).unwrap();
    let ids: Vec<&str> = rows.iter().map(|r| r.session_id.as_str()).collect();
    assert_eq!(ids, vec![a2.as_str(), a3.as_str(), a1.as_str()]);
    assert_eq!(rows[0].message_count, 1);
    assert_eq!(rows[0].title, "a-new");

    let limited = db.list_sessions(Some("bot-a"), 2).unwrap();
    assert_eq!(limited.len(), 2);
    let all = db.list_sessions(None, 10).unwrap();
    assert_eq!(all.len(), 4);
    assert_eq!(all[0].session_id, b_1);
    assert!(all.iter().any(|r| r.bot_id == "bot-a"));
    let _ = a1;
    let _ = a2;
    let _ = a3;
}

#[test]
fn cfg_context_defaults_and_clamps() {
    let root = json!({"v2bot": {"enabled": false}});
    let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
    assert_eq!(cfg.context, ContextPolicy::default());
    assert_eq!(cfg.context.max_chars, 24_000);
    assert_eq!(cfg.context.tool_result_chars, 4_000);
    assert_eq!(cfg.context.memory_max_chars, 4_000);
    assert_eq!(cfg.context.title_max_chars, 24);
    assert!(!cfg.context.explicit);
    assert_eq!(cfg.memory_file, "MEMORY.md");

    let root = json!({"v2bot": {"enabled": false,
        "context": {"maxChars": 99999999, "toolResultChars": 0, "memoryMaxChars": 0, "titleMaxChars": 999},
        "memoryFile": "notes/MEMORY.md"
    }});
    let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
    assert!(cfg.context.explicit);
    assert_eq!(cfg.context.max_chars, context::LIMIT_MAX_CHARS);
    assert_eq!(cfg.context.tool_result_chars, 1);
    assert_eq!(cfg.context.memory_max_chars, 0);
    assert_eq!(cfg.context.title_max_chars, context::LIMIT_TITLE_MAX_CHARS);
    assert_eq!(cfg.memory_file, "notes/MEMORY.md");

    let root =
        json!({"v2bot": {"enabled": false, "context": {"maxChars": 1000, "titleMaxChars": 8}}});
    let cfg = V2BotConfig::from_value(&root, false).unwrap().unwrap();
    assert_eq!(cfg.context.max_chars, 1000);
    assert_eq!(cfg.context.title_max_chars, 8);
    assert_eq!(cfg.context.tool_result_chars, 4_000);

    let bad = json!({"v2bot": {"enabled": false, "context": []}});
    assert!(V2BotConfig::from_value(&bad, false).is_err());
}

// ---------- 集成（mock LLM 全离线） ----------

/// X1：预置 200 条大消息 + 一对 tool 调用 → 请求体只含预算内窗口，tool 对完整，DB 全量保留。
#[test]
fn x1_long_history_is_trimmed_to_budget_with_complete_tool_pair() {
    let ws = workspace("x1-ws");
    let db_path = temp_path("x1.sqlite");
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "长历史轮完成"}}]
    })]);
    let max_chars = 1200usize;
    let cfg = cfg_with_context(
        &mock.base_url,
        &db_path,
        &ws,
        Some(
            json!({"maxChars": max_chars, "toolResultChars": 400, "memoryMaxChars": 100, "titleMaxChars": 16}),
        ),
        None,
        40,
    );
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot(Some(now), "")).unwrap();
    let sid = db
        .create_session_with_title("bot-test", "长历史", now - 1000)
        .unwrap();
    db.touch_session(&sid, now - 500).unwrap();

    let calls = r#"[{"id":"call_pair","type":"function","function":{"name":"read_file","arguments":"{}"}}]"#;
    let mut ts = now - 400;
    for i in 0..196 {
        let content = format!("old-{i:03}-{}", "x".repeat(90));
        db.insert_message(&sid, "user", &content, None, None, None, ts)
            .unwrap();
        ts += 1;
    }
    db.insert_message(&sid, "assistant", "", Some(calls), None, None, ts)
        .unwrap();
    ts += 1;
    db.insert_message(
        &sid,
        "tool",
        &format!("PAIR_RESULT-{}", "y".repeat(40)),
        None,
        Some("call_pair"),
        None,
        ts,
    )
    .unwrap();
    ts += 1;
    db.insert_message(
        &sid,
        "user",
        &format!("recent-1-{}", "z".repeat(50)),
        None,
        None,
        None,
        ts,
    )
    .unwrap();
    ts += 1;
    db.insert_message(
        &sid,
        "user",
        &format!("recent-2-{}", "w".repeat(50)),
        None,
        None,
        None,
        ts,
    )
    .unwrap();

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).unwrap();
    assert_eq!(report.ran, 1);
    assert_eq!(mock.request_count(), 1);
    let (_, body) = mock.request(0);
    let messages = body["messages"].as_array().expect("messages");
    assert_eq!(messages[0]["role"], "system");
    let non_system = &messages[1..];
    assert!(
        non_system.len() < 40,
        "window too large: {}",
        non_system.len()
    );
    assert!(
        non_system.len() >= 5,
        "window too small: {}",
        non_system.len()
    );

    // 以 JSON 字符近似断言：非 system 消息 content + tool_calls 字符数不超 maxChars（允许 system 不计）。
    let mut used = 0usize;
    for m in non_system {
        if let Some(s) = m.get("content").and_then(Value::as_str) {
            used += s.chars().count();
        }
        if let Some(tc) = m.get("tool_calls") {
            used += tc.to_string().chars().count();
        }
    }
    assert!(used <= max_chars, "used={used} > max_chars={max_chars}");

    // tool 对完整且顺序正确（assistant tool_calls 在前、tool 结果在后）。
    let assistant_idx = non_system
        .iter()
        .position(|m| m["role"] == "assistant" && m.get("tool_calls").is_some())
        .expect("assistant tool_calls in window");
    let tool_idx = non_system
        .iter()
        .position(|m| m["role"] == "tool" && m["tool_call_id"] == "call_pair")
        .expect("tool result in window");
    assert!(assistant_idx < tool_idx);
    let flat = serde_json::to_string(non_system).expect("serialize window");
    assert!(flat.contains("PAIR_RESULT"));

    // 更老消息未发送但 DB 全量保留：200 预置 + 本轮 user + 最终 assistant = 202。
    assert_eq!(db.counts().unwrap().messages, 202);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// 缺 context 配置时回退 M1 historyLimit 按条数取历史的旧逻辑。
#[test]
fn x1b_missing_context_falls_back_to_history_limit() {
    let ws = workspace("x1b-ws");
    let db_path = temp_path("x1b.sqlite");
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "旧逻辑完成"}}]
    })]);
    let cfg = config(&mock.base_url, &db_path, &ws); // 无 context 块；historyLimit=40
    assert!(!cfg.context.explicit);
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot(Some(now), "")).unwrap();
    let sid = db.create_session("bot-test", now - 100).unwrap();
    for i in 0..10 {
        db.insert_message(
            &sid,
            "user",
            &format!("hist-{i}"),
            None,
            None,
            None,
            now - 10 + i,
        )
        .unwrap();
    }
    let report = scheduler::run_due_wakes_once(&db, &cfg, now).unwrap();
    assert_eq!(report.ran, 1);
    let (_, body) = mock.request(0);
    let messages = body["messages"].as_array().unwrap();
    // system + 全部 10 条历史 + 本轮 user（historyLimit=40 足够）。
    assert_eq!(messages.len(), 12);
    assert_eq!(messages[1]["content"], "hist-0");
    assert_eq!(messages[messages.len() - 1]["role"], "user");
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// X2：workspace 的 MEMORY.md 注入 system；超过 memoryMaxChars 截断。
#[test]
fn x2_memory_file_is_injected_and_truncated() {
    let ws = workspace("x2-ws");
    let db_path = temp_path("x2.sqlite");
    std::fs::write(ws.join("MEMORY.md"), "记住：喜欢简洁回答。KEY_FULL_MEMORY").unwrap();

    // 完整注入
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "已记住"}}]
    })]);
    let cfg = cfg_with_context(
        &mock.base_url,
        &db_path,
        &ws,
        Some(json!({"maxChars": 24000, "memoryMaxChars": 4000})),
        None,
        40,
    );
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot(Some(now), "")).unwrap();
    let report = scheduler::run_due_wakes_once(&db, &cfg, now).unwrap();
    assert_eq!(report.ran, 1);
    let (_, body) = mock.request(0);
    let system = body["messages"][0]["content"]
        .as_str()
        .expect("system text");
    assert!(
        system.contains("记住：喜欢简洁回答。KEY_FULL_MEMORY"),
        "{system}"
    );

    // 截断到 memoryMaxChars=8
    std::fs::write(
        ws.join("MEMORY.md"),
        "记住：喜欢简洁回答。TAIL_SHOULD_NOT_APPEAR",
    )
    .unwrap();
    let mock2 = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "截断轮"}}]
    })]);
    let cfg2 = cfg_with_context(
        &mock2.base_url,
        &db_path,
        &ws,
        Some(json!({"maxChars": 24000, "memoryMaxChars": 8})),
        None,
        40,
    );
    db.set_next_wake("bot-test", Some(now + 1), now).unwrap();
    let report2 = scheduler::run_due_wakes_once(&db, &cfg2, now + 1).unwrap();
    assert_eq!(report2.ran, 1);
    let (_, body2) = mock2.request(0);
    let system2 = body2["messages"][0]["content"]
        .as_str()
        .expect("system text");
    assert!(system2.contains("记住：喜欢简洁"), "{system2}");
    assert!(!system2.contains("TAIL_SHOULD_NOT_APPEAR"), "{system2}");

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// X3：`--v2-sessions --json [--bot ID]` 只读临时库；缺库输出空数组且退出 0。
#[test]
fn x3_cli_sessions_lists_filtered_sorted_sessions() {
    let ws = workspace("x3-ws");
    let db_path = temp_path("x3.sqlite");
    let cfg_path = temp_path("x3.json");
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
        let mut b1 = bot(None, "");
        b1.bot_id = "bot-a".into();
        let mut b2 = bot(None, "");
        b2.bot_id = "bot-b".into();
        db.upsert_bot(&b1).unwrap();
        db.upsert_bot(&b2).unwrap();
        let a1 = db.create_session_with_title("bot-a", "a-old", 100).unwrap();
        let a2 = db.create_session_with_title("bot-a", "a-new", 300).unwrap();
        let _b1 = db.create_session_with_title("bot-b", "b-old", 200).unwrap();
        let _b2 = db.create_session_with_title("bot-b", "b-new", 400).unwrap();
        db.insert_message(&a2, "user", "hello", None, None, None, 301)
            .unwrap();
        db.insert_message(&a1, "user", "hi", None, None, None, 101)
            .unwrap();
    }
    let cfg = json!({
        "v2bot": {
            "enabled": false,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy()
        }
    });
    std::fs::write(&cfg_path, cfg.to_string()).unwrap();

    let cfg_arg = cfg_path.to_string_lossy().to_string();
    let out = run_cli(&[
        "--v2-sessions",
        "--config",
        &cfg_arg,
        "--json",
        "--bot",
        "bot-a",
    ]);
    assert!(
        out.status.success(),
        "exit={:?} stderr={}",
        out.status,
        String::from_utf8_lossy(&out.stderr)
    );
    let stdout = String::from_utf8_lossy(&out.stdout).to_string();
    let arr: Value = serde_json::from_str(stdout.trim()).expect("json array");
    let items = arr.as_array().expect("array");
    assert_eq!(items.len(), 2, "{stdout}");
    assert!(items.iter().all(|s| s["botId"] == "bot-a"), "{stdout}");
    assert_eq!(items[0]["title"], "a-new");
    assert_eq!(items[1]["title"], "a-old");
    assert_eq!(items[0]["titleSource"], "fallback");
    assert_eq!(items[0]["messages"], 1);
    assert_eq!(items[0]["updatedAt"], 300);
    assert!(items[0]["sessionId"].as_str().is_some());

    let out = run_cli(&["--v2-sessions", "--config", &cfg_arg, "--json"]);
    assert!(out.status.success());
    let all: Value = serde_json::from_slice(&out.stdout).expect("all json");
    assert_eq!(all.as_array().unwrap().len(), 4);
    assert_eq!(all[0]["botId"], "bot-b");
    assert_eq!(all[0]["updatedAt"], 400);

    // 文本模式包含标题与 shell 可读字段。
    let out = run_cli(&["--v2-sessions", "--config", &cfg_arg, "--bot", "bot-b"]);
    assert!(out.status.success());
    let text = String::from_utf8_lossy(&out.stdout).to_string();
    assert!(text.contains("b-new"), "{text}");
    assert!(text.contains("bot-b"), "{text}");

    // DB 不存在：输出空数组且退出 0。
    let missing_db = temp_path("x3-missing.sqlite");
    let missing_cfg = temp_path("x3-missing.json");
    let cfg = json!({
        "v2bot": {
            "enabled": false,
            "dbPath": missing_db.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy()
        }
    });
    std::fs::write(&missing_cfg, cfg.to_string()).unwrap();
    let out = run_cli(&[
        "--v2-sessions",
        "--config",
        &missing_cfg.to_string_lossy(),
        "--json",
    ]);
    assert!(
        out.status.success(),
        "stderr={}",
        String::from_utf8_lossy(&out.stderr)
    );
    let empty: Value = serde_json::from_slice(&out.stdout).expect("empty json");
    assert_eq!(empty, json!([]));
    assert!(
        !missing_db.exists(),
        "readonly sessions must not create the db"
    );

    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_file(&missing_cfg);
    let _ = std::fs::remove_dir_all(&ws);
}

/// X4：首次唤醒后 DB 标题非空、title_source='fallback'；空 wake_text 用 bot 名 + " 会话"。
#[test]
fn x4_first_wake_sets_fallback_title() {
    let ws = workspace("x4-ws");
    let db_path = temp_path("x4.sqlite");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": "标题轮"}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "空文本轮"}}]}),
    ]);
    let cfg = cfg_with_context(
        &mock.base_url,
        &db_path,
        &ws,
        Some(json!({"titleMaxChars": 6, "maxChars": 24000})),
        None,
        40,
    );
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    let mut b = bot(Some(now), "");
    b.wake_text = "检查待办事项并简短汇报".into();
    db.upsert_bot(&b).unwrap();
    let report = scheduler::run_due_wakes_once(&db, &cfg, now).unwrap();
    assert_eq!(report.ran, 1);
    let rows = db.list_sessions(Some("bot-test"), 10).unwrap();
    assert_eq!(rows.len(), 1);
    assert_eq!(rows[0].title, "检查待办事项");
    assert_eq!(rows[0].title_source, "fallback");
    assert_eq!(rows[0].last_turn_at, Some(now));

    // 空 wake_text → bot 名 + " 会话"
    let empty_bot = autoai_runtime::v2bot::db::BotRow {
        bot_id: "bot-empty".into(),
        name: "小助手".into(),
        wake_text: String::new(),
        ..bot(None, "")
    };
    db.upsert_bot(&empty_bot).unwrap();
    let out = agent::run_wake(&db, &cfg, &empty_bot, "", "bot-empty:w1", now + 5).unwrap();
    let rows = db.list_sessions(Some("bot-empty"), 10).unwrap();
    assert_eq!(rows.len(), 1);
    assert_eq!(rows[0].session_id, out.session_id);
    assert_eq!(rows[0].title, "小助手 会话");
    assert_eq!(rows[0].title_source, "fallback");

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}
