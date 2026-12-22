//! R8 / O3b：记忆注入预算分层 + 记忆写入确认（ask 权限 gate）。
//!
//! 全部离线：mock LLM、临时 DB/工作区；DB 用当前 schema v12（memory 表 + llm_usage + 事件唤醒）。
//! 覆盖：总注入预算上限、三层各自策略、忘记后不注入、ask 被拒/获批、allow/deny、
//! 默认配置回退与 CLI/status 记忆摘要。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::Path;
#[cfg(feature = "v2-node")]
use std::time::Duration;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::context::{self, ContextPolicy};
use autoai_runtime::v2bot::db::{BotRow, Db};
use autoai_runtime::v2bot::memory::{self, MemoryFilter, NewMemory};
use autoai_runtime::v2bot::tools::{self, MemoryWritePolicy, TOOL_MEMORY_ADD, TOOL_MEMORY_FORGET};
use autoai_runtime::v2bot::{agent, now_secs};

mod common;
use common::{bot, cleanup, temp_path, workspace, MockLlm};

fn cfg_root(base_url: &str, db_path: &Path, ws: &Path) -> Value {
    json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "tzOffsetMinutes": 480,
            "historyLimit": 40,
            "toolRounds": 3,
            "llm": {
                "baseUrl": base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            }
        }
    })
}

fn parse_cfg(root: &Value) -> V2BotConfig {
    V2BotConfig::from_value(root, false)
        .expect("config parses")
        .expect("v2bot section present")
}

fn sample(bot: &str, layer: &str, key: &str, content: &str) -> NewMemory {
    NewMemory::new(bot, layer, key, content)
}

fn add(db: &Db, layer: &str, key: &str, content: &str, ts: i64) -> String {
    memory::add(
        db,
        &sample("bot-test", layer, key, content).with_source("cli"),
        ts,
    )
    .expect("add memory")
    .id
}

fn bot_row() -> BotRow {
    bot(None, "")
}

fn tool_names(policy: &tools::ToolPolicy) -> Vec<String> {
    tools::tool_specs(policy)
        .iter()
        .filter_map(|t| {
            t.get("function")
                .and_then(|f| f.get("name"))
                .and_then(Value::as_str)
                .map(str::to_string)
        })
        .collect()
}

fn run_cli(args: &[&str]) -> std::process::Output {
    std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .args(args)
        .output()
        .expect("run autoai-runtime")
}

// ---------- R1：总预算上限 + 三层各按策略 + 来源/时间标注 ----------

#[test]
fn r1_memory_injection_budget_cap_and_layer_annotations() {
    let ws = workspace("r8-r1-ws");
    let db_path = temp_path("r8-r1.sqlite");
    let ws_name = ws.file_name().unwrap().to_string_lossy().to_string();
    let root = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "historyLimit": 40,
            "llm": {"baseUrl": "http://127.0.0.1:9", "apiKey": "k", "model": "m", "timeoutSec": 5},
            "context": {
                "memoryMaxChars": 320,
                "memoryProfileMaxChars": 140,
                "memoryProjectsMaxChars": 140,
                "memoryEpisodicMaxChars": 140,
                "memoryProjectsTopK": 2,
                "memoryEpisodicTopK": 2
            }
        }
    });
    let cfg = parse_cfg(&root);
    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot_row()).unwrap();
    let now = now_secs();
    add(
        &db,
        "profile",
        "identity",
        &format!("PROFILE_TOKEN Alice 负责验收 {}", "p".repeat(120)),
        now - 30,
    );
    add(
        &db,
        "projects",
        "zebra",
        &format!("PROJECT_TOKEN zebra 项目 {}", "q".repeat(120)),
        now - 20,
    );
    add(
        &db,
        "episodic",
        "coffee",
        &format!("EPISODIC_TOKEN 咖啡 记录 {}", "r".repeat(120)),
        now - 10,
    );
    std::fs::write(
        ws.join("MEMORY.md"),
        format!("LEGACY_TOKEN {}", "L".repeat(600)),
    )
    .unwrap();

    let (prompt, summary) = context::build_system_prompt_with_memory_and_summary(
        Some(&db),
        &bot_row(),
        &cfg,
        now,
        "检查 zebra 与 咖啡 的进展",
    );
    assert!(summary.budget_chars == 320, "{summary:?}");
    assert!(
        summary.total_chars <= 320,
        "total {} > budget",
        summary.total_chars
    );
    assert_eq!(
        summary.total_chars,
        summary.db_chars + summary.legacy_file_chars,
        "{summary:?}"
    );
    assert!(
        prompt.contains("长期记忆"),
        "missing layered memory header: {}",
        &prompt[..prompt.len().min(200)]
    );
    assert!(
        prompt.contains("PROFILE_TOKEN"),
        "profile layer must be always present"
    );
    assert!(prompt.contains("source=cli"), "source annotation missing");
    assert!(prompt.contains("updatedAt="), "time annotation missing");
    assert!(prompt.contains("id="), "id annotation missing");
    assert!(summary.profile_count >= 1);
    // 总预算被严格守住：PROFILE 的 140 字符上限 + 其它层不超总预算。
    assert!(prompt.len() >= 320, "sanity: prompt has base text too");

    // DB 层单独注入（不带 MEMORY.md）的统计也不超预算。
    let (section, db_summary) =
        context::build_memory_injection(&db, &cfg, &bot_row(), "检查 zebra 与 咖啡");
    assert!(db_summary.total_chars <= 320);
    assert_eq!(section.chars().count(), db_summary.total_chars);
    let _ = ws_name;

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- R2：三层策略（profile 常驻 / projects 按需 / episodic top-k） ----------

#[test]
fn r2_layer_policies_profile_always_projects_on_demand_episodic_topk() {
    let ws = workspace("r8-r2-ws");
    let db_path = temp_path("r8-r2.sqlite");
    let root = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "historyLimit": 40,
            "llm": {"baseUrl": "http://127.0.0.1:9", "apiKey": "k", "model": "m", "timeoutSec": 5},
            "context": {
                "memoryMaxChars": 4000,
                "memoryProjectsTopK": 2,
                "memoryEpisodicTopK": 2
            }
        }
    });
    let cfg = parse_cfg(&root);
    assert_eq!(cfg.context.memory_profile_max_chars, 1_600);
    assert_eq!(cfg.context.memory_projects_max_chars, 1_200);
    assert_eq!(cfg.context.memory_episodic_max_chars, 1_200);
    assert_eq!(cfg.context.memory_projects_top_k, 2);
    assert_eq!(cfg.context.memory_episodic_top_k, 2);

    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot_row()).unwrap();
    let now = now_secs();
    add(&db, "profile", "who", "PROFILE_ALWAYS Alice", now - 50);
    add(
        &db,
        "projects",
        "zebra",
        "PROJECT_ZEBRA 关键词命中",
        now - 40,
    );
    add(&db, "projects", "other", "PROJECT_OTHER 无关项目", now - 30);
    for i in 0..4 {
        add(
            &db,
            "episodic",
            &format!("coffee-{i}"),
            &format!("EPISODIC_COFFEE_{i} 咖啡记录"),
            now - 20 + i,
        );
    }
    add(&db, "episodic", "dino", "EPISODIC_DINO 恐龙记录", now - 5);

    // 无关键词：profile 常驻；projects/episodic 不注入。
    let (plain, s_plain) = context::build_memory_injection(&db, &cfg, &bot_row(), "今天天气如何");
    assert!(
        plain.contains("PROFILE_ALWAYS"),
        "profile must always be injected"
    );
    assert!(
        !plain.contains("PROJECT_ZEBRA"),
        "projects must be on-demand: {plain}"
    );
    assert!(!plain.contains("PROJECT_OTHER"));
    assert!(!plain.contains("EPISODIC_COFFEE"));
    assert!(!plain.contains("EPISODIC_DINO"));
    assert_eq!(s_plain.profile_count, 1);
    assert_eq!(s_plain.projects_count, 0);
    assert_eq!(s_plain.episodic_count, 0);

    // 关键词命中：projects 命中 1 条、episodic top-k=2（不含无关 dino）。
    let (hit, s_hit) =
        context::build_memory_injection(&db, &cfg, &bot_row(), "请汇总 zebra 与 咖啡 的进展");
    assert!(hit.contains("PROJECT_ZEBRA"));
    assert!(
        !hit.contains("PROJECT_OTHER"),
        "non-matching projects must not be injected"
    );
    assert_eq!(s_hit.projects_count, 1);
    assert_eq!(s_hit.episodic_count, 2, "episodic top-k=2: {}", hit);
    assert!(!hit.contains("EPISODIC_DINO"));
    assert!(hit.contains("projects"), "section header missing");
    assert!(hit.contains("episodic"));
    assert_eq!(
        s_hit.keywords.iter().any(|k| k == "zebra"),
        true,
        "{:?}",
        s_hit.keywords
    );

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- R3：忘记后不再注入；allow 下 memory_add/memory_forget 工具 ----------

#[test]
fn r3_forget_stops_injection_and_allow_memory_tools_roundtrip() {
    let ws = workspace("r8-r3-ws");
    let db_path = temp_path("r8-r3.sqlite");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_add", "type": "function", "function": {"name": "memory_add",
             "arguments": "{\"layer\":\"projects\",\"key\":\"newproj\",\"content\":\"PROJ_NEW_TOKEN 新项目记忆\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "已记住"}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_forget", "type": "function", "function": {"name": "memory_forget",
             "arguments": "{\"layer\":\"projects\",\"key\":\"newproj\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "已忘记"}}]}),
    ]);
    let mut root = cfg_root(&mock.base_url, &db_path, &ws);
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "allow"}});
    root["v2bot"]["context"] =
        json!({"memoryMaxChars": 4000, "memoryProjectsTopK": 3, "memoryEpisodicTopK": 3});
    let cfg = parse_cfg(&root);

    assert_eq!(cfg.tools.memory.enabled, true);
    assert_eq!(cfg.tools.memory.write, MemoryWritePolicy::Allow);
    let names = tool_names(&cfg.tools);
    assert!(names.contains(&TOOL_MEMORY_ADD.to_string()), "{names:?}");
    assert!(names.contains(&TOOL_MEMORY_FORGET.to_string()), "{names:?}");

    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot_row()).unwrap();
    let now = now_secs();
    let seeded = add(
        &db,
        "profile",
        "seed",
        "SEED_FORGET_TOKEN 稍后忘记",
        now - 10,
    );
    let (before, _) = context::build_memory_injection(&db, &cfg, &bot_row(), "看看");
    assert!(before.contains("SEED_FORGET_TOKEN"));

    agent::run_wake(&db, &cfg, &bot_row(), "记住新项目", "wake-add-1", now).expect("wake add");
    let rows = memory::list(&db, &MemoryFilter::bot("bot-test"), 50).unwrap();
    let added = rows
        .iter()
        .find(|r| r.key == "newproj")
        .expect("memory_add stored row");
    assert!(added.content.contains("PROJ_NEW_TOKEN"));
    assert_eq!(added.source, "agent");
    let (after_add, _) =
        context::build_memory_injection(&db, &cfg, &bot_row(), "newproj PROJ_NEW_TOKEN");
    assert!(after_add.contains("PROJ_NEW_TOKEN"), "{after_add}");

    // memory_forget 工具按 layer+key 软删；之后不再注入。
    agent::run_wake(&db, &cfg, &bot_row(), "忘记新项目", "wake-forget-1", now)
        .expect("wake forget");
    let rows = memory::list(&db, &MemoryFilter::bot("bot-test"), 50).unwrap();
    assert!(
        rows.iter().all(|r| r.key != "newproj"),
        "forgotten row still live"
    );
    let (after_forget, _) =
        context::build_memory_injection(&db, &cfg, &bot_row(), "newproj PROJ_NEW_TOKEN");
    assert!(!after_forget.contains("PROJ_NEW_TOKEN"), "{after_forget}");
    assert!(after_forget.contains("profile") || after_forget.is_empty());

    // memory::forget 按 id：忘记 seeded 后也不注入。
    assert!(memory::forget(&db, &seeded, now + 1).unwrap());
    let (after_id, _) = context::build_memory_injection(&db, &cfg, &bot_row(), "看看");
    assert!(!after_id.contains("SEED_FORGET_TOKEN"));

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- R4：默认 ask 策略无 gate → 拒绝且不落库（伪造/未批） ----------

#[test]
fn r4_ask_policy_without_gate_denies_and_does_not_store() {
    let ws = workspace("r8-r4-ws");
    let db_path = temp_path("r8-r4.sqlite");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_add", "type": "function", "function": {"name": "memory_add",
             "arguments": "{\"layer\":\"profile\",\"key\":\"secret\",\"content\":\"ASK_DENIED_TOKEN 不应落库\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "未获批，没有写入"}}]}),
    ]);
    let mut root = cfg_root(&mock.base_url, &db_path, &ws);
    // write 缺省 = ask；enabled=true。
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true}});
    let cfg = parse_cfg(&root);
    assert_eq!(cfg.tools.memory.write, MemoryWritePolicy::Ask);

    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot_row()).unwrap();
    let now = now_secs();
    let out = agent::run_wake(&db, &cfg, &bot_row(), "记住秘密", "wake-ask-deny", now)
        .expect("wake runs");
    assert_eq!(out.tool_calls, 1);
    let rows = memory::list(&db, &MemoryFilter::bot("bot-test"), 50).unwrap();
    assert!(rows.is_empty(), "ask not approved must NOT store: {rows:?}");
    let (injected, _) = context::build_memory_injection(&db, &cfg, &bot_row(), "ASK_DENIED_TOKEN");
    assert!(!injected.contains("ASK_DENIED_TOKEN"));
    // 工具结果文本里应说明 ask 未获批/未落库。
    let msgs = db
        .messages_tail(&db.latest_session("bot-test").unwrap().unwrap(), 10)
        .unwrap();
    let tool_text: String = msgs
        .iter()
        .filter(|m| m.role == "tool")
        .map(|m| m.content.clone())
        .collect::<Vec<_>>()
        .join("\n");
    assert!(
        tool_text.contains("ERROR"),
        "tool result should be error: {tool_text}"
    );
    assert!(
        tool_text.to_lowercase().contains("ask") || tool_text.contains("confirmation"),
        "tool result should mention ask/confirmation: {tool_text}"
    );
    assert!(
        !tool_text.contains("ASK_DENIED_TOKEN 不应落库") || !tool_text.contains("stored"),
        "{tool_text}"
    );

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- R5：ask + v2-node 权限 gate 的 deny/allow/timeout 三条路径 ----------

#[cfg(feature = "v2-node")]
#[test]
fn r5_ask_policy_with_permission_gate_allow_deny_timeout() {
    use autoai_runtime::v2bot::config::PermissionPolicy;
    use autoai_runtime::v2bot::node::permission::PermissionGate;
    use autoai_runtime::v2bot::turn::EventLog;

    fn one_case(tag: &str, decision: Option<&'static str>, timeout_ms: u64) -> (usize, String) {
        let ws = workspace(&format!("r8-r5-{tag}-ws"));
        let db_path = temp_path(&format!("r8-r5-{tag}.sqlite"));
        let mock = MockLlm::start(vec![
            json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
                {"id": "call_add", "type": "function", "function": {"name": "memory_add",
                 "arguments": "{\"layer\":\"profile\",\"key\":\"gated\",\"content\":\"GATE_TOKEN 经确认写入\"}"}}
            ]}}]}),
            json!({"choices": [{"message": {"role": "assistant", "content": "完成"}}]}),
        ]);
        let mut root = cfg_root(&mock.base_url, &db_path, &ws);
        root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "ask"}});
        let cfg = parse_cfg(&root);
        let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
        db.upsert_bot(&bot_row()).unwrap();
        let gate = std::sync::Arc::new(PermissionGate::new(
            "rt-r8",
            PermissionPolicy::Ask,
            Duration::from_millis(timeout_ms),
        ));
        if let Some(decision) = decision {
            let g = std::sync::Arc::clone(&gate);
            std::thread::spawn(move || {
                let deadline = std::time::Instant::now() + Duration::from_secs(3);
                while std::time::Instant::now() < deadline {
                    let frames = g.drain_outbound();
                    if let Some(frame) = frames.first() {
                        let req_id = frame.data["requestId"].as_str().unwrap_or("").to_string();
                        assert_eq!(frame.data["tool"], "memory_add");
                        g.route_response(&req_id, decision, "tester");
                        return;
                    }
                    std::thread::sleep(Duration::from_millis(10));
                }
            });
        }
        let opts = agent::TurnOpts {
            session_id: None,
            prompt: "记住 GATE_TOKEN",
            turn_id: &format!("wake-r5-{tag}"),
            trigger: "wake",
            node_token: None,
            cancel: None,
            legacy_outbox: true,
            permission_gate: Some(&gate),
        };
        let mut events = EventLog::new(&format!("wake-r5-{tag}"));
        let now = now_secs();
        agent::run_turn(&db, &cfg, &bot_row(), &opts, &mut events, now).expect("run_turn");
        let rows = memory::list(&db, &MemoryFilter::bot("bot-test"), 50).unwrap();
        let tool_text = rows.is_empty();
        let msgs = db
            .messages_tail(&db.latest_session("bot-test").unwrap().unwrap(), 10)
            .unwrap();
        let tool: String = msgs
            .iter()
            .filter(|m| m.role == "tool")
            .map(|m| m.content.clone())
            .collect::<Vec<_>>()
            .join("\n");
        let _ = tool_text;
        drop(db);
        cleanup(&db_path);
        let _ = std::fs::remove_dir_all(&ws);
        (rows.len(), tool)
    }

    let (n_allow, _) = one_case("allow", Some("allow"), 2000);
    assert_eq!(n_allow, 1, "approved ask must store");
    let (n_deny, tool_deny) = one_case("deny", Some("deny"), 2000);
    assert_eq!(n_deny, 0, "denied ask must not store");
    assert!(tool_deny.contains("permission denied"), "{tool_deny}");
    let (n_timeout, tool_timeout) = one_case("timeout", None, 120);
    assert_eq!(n_timeout, 0, "timeout ask must not store");
    assert!(
        tool_timeout.contains("permission timeout"),
        "{tool_timeout}"
    );
}

// ---------- R6：deny 策略、默认配置回退与 clamp ----------

#[test]
fn r6_deny_policy_default_config_fallback_and_clamps() {
    let ws = workspace("r8-r6-ws");
    let db_path = temp_path("r8-r6.sqlite");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_forged", "type": "function", "function": {"name": "memory_add",
             "arguments": "{\"layer\":\"profile\",\"key\":\"x\",\"content\":\"DENY_TOKEN\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "拒绝"}}]}),
    ]);
    let mut root = cfg_root(&mock.base_url, &db_path, &ws);
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "deny"}});
    let cfg = parse_cfg(&root);
    assert_eq!(cfg.tools.memory.write, MemoryWritePolicy::Deny);
    let names = tool_names(&cfg.tools);
    assert!(
        !names.contains(&TOOL_MEMORY_ADD.to_string()),
        "deny must hide memory tools: {names:?}"
    );
    assert_eq!(names, vec!["read_file", "write_file", "list_dir", "stat"]);

    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot_row()).unwrap();
    let now = now_secs();
    agent::run_wake(&db, &cfg, &bot_row(), "伪造调用", "wake-deny", now).expect("wake deny");
    assert!(memory::list(&db, &MemoryFilter::bot("bot-test"), 50)
        .unwrap()
        .is_empty());
    let msgs = db
        .messages_tail(&db.latest_session("bot-test").unwrap().unwrap(), 10)
        .unwrap();
    let tool: String = msgs
        .iter()
        .filter(|m| m.role == "tool")
        .map(|m| m.content.clone())
        .collect::<Vec<_>>()
        .join("\n");
    assert!(
        tool.contains("disabled"),
        "forged call must be rejected: {tool}"
    );

    // 默认配置（无 tools.memory / 无 context）：工具清单与 M2.4 一致；记忆策略默认 ask+禁用；
    // context 新字段取默认值。
    let default_cfg = common::config(&mock.base_url, &db_path, &ws);
    assert_eq!(default_cfg.tools.memory.enabled, false);
    assert_eq!(default_cfg.tools.memory.write, MemoryWritePolicy::Ask);
    assert_eq!(
        tool_names(&default_cfg.tools),
        vec!["read_file", "write_file", "list_dir", "stat"],
        "default tool list must stay backward compatible"
    );
    let d = ContextPolicy::default();
    assert_eq!(d.memory_max_chars, 4_000);
    assert_eq!(d.memory_profile_max_chars, 1_600);
    assert_eq!(d.memory_projects_max_chars, 1_200);
    assert_eq!(d.memory_episodic_max_chars, 1_200);
    assert_eq!(d.memory_projects_top_k, 3);
    assert_eq!(d.memory_episodic_top_k, 3);

    // clamp：越界值收敛。
    let mut clamp_root = root.clone();
    clamp_root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "allow"}});
    clamp_root["v2bot"]["context"] = json!({
        "memoryMaxChars": 9999999,
        "memoryProfileMaxChars": 9999999,
        "memoryProjectsMaxChars": 9999999,
        "memoryEpisodicMaxChars": 9999999,
        "memoryProjectsTopK": 9999,
        "memoryEpisodicTopK": 9999
    });
    let clamped = parse_cfg(&clamp_root);
    assert_eq!(
        clamped.context.memory_max_chars,
        context::LIMIT_MEMORY_MAX_CHARS
    );
    assert_eq!(
        clamped.context.memory_profile_max_chars,
        context::LIMIT_MEMORY_MAX_CHARS
    );
    assert_eq!(
        clamped.context.memory_projects_max_chars,
        context::LIMIT_MEMORY_MAX_CHARS
    );
    assert_eq!(
        clamped.context.memory_episodic_max_chars,
        context::LIMIT_MEMORY_MAX_CHARS
    );
    assert_eq!(
        clamped.context.memory_projects_top_k,
        context::LIMIT_MEMORY_TOP_K
    );
    assert_eq!(
        clamped.context.memory_episodic_top_k,
        context::LIMIT_MEMORY_TOP_K
    );

    // 非法 write 值 → 配置错误（中文提示）。
    let mut bad = root.clone();
    bad["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "maybe"}});
    let err = V2BotConfig::from_value(&bad, false)
        .unwrap_err()
        .to_string();
    assert!(
        err.contains("tools.memory.write") && err.contains("ask|allow|deny"),
        "{err}"
    );

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- R7：CLI --v2-memory stats 与 --v2-status memory 摘要 ----------

#[test]
fn r7_cli_memory_stats_and_status_memory_summary() {
    let ws = workspace("r8-r7-ws");
    let db_path = temp_path("r8-r7.sqlite");
    let cfg_path = temp_path("r8-r7.json");
    let mut root = cfg_root("http://127.0.0.1:9", &db_path, &ws);
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "ask"}});
    root["v2bot"]["context"] = json!({"memoryMaxChars": 4000, "memoryEpisodicTopK": 4});
    std::fs::write(&cfg_path, serde_json::to_string_pretty(&root).unwrap()).unwrap();

    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    db.upsert_bot(&bot_row()).unwrap();
    let now = now_secs();
    add(&db, "profile", "p1", "profile one", now - 3);
    add(&db, "projects", "proj", "project one", now - 2);
    add(&db, "episodic", "e1", "episodic one", now - 1);
    add(&db, "episodic", "e2", "episodic two", now);
    drop(db);

    let out = run_cli(&[
        "--v2-memory",
        "stats",
        "--json",
        "--config",
        cfg_path.to_str().unwrap(),
    ]);
    assert!(
        out.status.success(),
        "stats json failed: {}",
        String::from_utf8_lossy(&out.stderr)
    );
    let stats: Value = serde_json::from_slice(&out.stdout).expect("stats json");
    assert_eq!(stats["schemaVersion"], 12, "{stats}");
    assert_eq!(stats["budgetChars"], 4000, "{stats}");
    assert_eq!(stats["profileMaxChars"], 1600);
    assert_eq!(stats["projectsMaxChars"], 1200);
    assert_eq!(stats["episodicMaxChars"], 1200);
    assert_eq!(stats["projectsTopK"], 3);
    assert_eq!(stats["episodicTopK"], 4);
    assert_eq!(stats["toolsEnabled"], true);
    assert_eq!(stats["writePolicy"], "ask");
    assert_eq!(stats["layers"]["profile"], 1);
    assert_eq!(stats["layers"]["projects"], 1);
    assert_eq!(stats["layers"]["episodic"], 2);
    assert_eq!(stats["total"], 4);

    let text_out = run_cli(&[
        "--v2-memory",
        "stats",
        "--config",
        cfg_path.to_str().unwrap(),
    ]);
    assert!(text_out.status.success());
    let text = String::from_utf8_lossy(&text_out.stdout).to_string();
    assert!(text.contains("budgetChars=4000"), "{text}");
    assert!(
        text.contains("profile=1") && text.contains("episodic=2"),
        "{text}"
    );
    assert!(text.contains("writePolicy=ask"), "{text}");

    let status = run_cli(&[
        "--v2-status",
        "--json",
        "--config",
        cfg_path.to_str().unwrap(),
    ]);
    assert!(
        status.status.success(),
        "{}",
        String::from_utf8_lossy(&status.stderr)
    );
    let report: Value = serde_json::from_slice(&status.stdout).expect("status json");
    assert_eq!(report["memory"]["budgetChars"], 4000, "{report}");
    assert_eq!(report["memory"]["toolsEnabled"], true);
    assert_eq!(report["memory"]["writePolicy"], "ask");
    assert_eq!(report["memory"]["layers"]["profile"], 1);
    assert_eq!(report["memory"]["layers"]["projects"], 1);
    assert_eq!(report["memory"]["layers"]["episodic"], 2);
    assert_eq!(report["memory"]["total"], 4);
    // 既有键语义不变。
    assert_eq!(report["schemaVersion"], 12);
    assert!(report["counts"]["sessions"].is_number());

    let status_text = run_cli(&["--v2-status", "--config", cfg_path.to_str().unwrap()]);
    assert!(status_text.status.success());
    let st = String::from_utf8_lossy(&status_text.stdout).to_string();
    assert!(st.contains("memory: budgetChars=4000"), "{st}");
    assert!(
        st.contains("layers: profile=1 projects=1 episodic=2"),
        "{st}"
    );

    // 只读：不存在的 DB 路径 → stats 输出 0、exit 0、不建库。
    let missing_path = temp_path("r8-r7-missing.sqlite");
    let mut missing_root = root.clone();
    missing_root["v2bot"]["dbPath"] = json!(missing_path.to_string_lossy());
    let missing_cfg = temp_path("r8-r7-missing.json");
    std::fs::write(&missing_cfg, serde_json::to_string(&missing_root).unwrap()).unwrap();
    let m = run_cli(&[
        "--v2-memory",
        "stats",
        "--json",
        "--config",
        missing_cfg.to_str().unwrap(),
    ]);
    assert!(m.status.success(), "{}", String::from_utf8_lossy(&m.stderr));
    let mv: Value = serde_json::from_slice(&m.stdout).expect("missing stats json");
    assert_eq!(mv["layers"]["profile"], 0);
    assert_eq!(mv["total"], 0);
    assert!(!missing_path.exists(), "stats must not create db");

    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_file(&missing_cfg);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}
