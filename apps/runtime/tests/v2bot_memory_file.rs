//! R32：v2bot 工作区记忆文件（MEMORY.md）读写闭环 + `--v2-memory file` 只读 CLI。
//!
//! 覆盖：
//! - F1 system 提示注入 MEMORY.md 与截断标记、`memory_file_status_in` 统计；
//! - F2 `memory_append` 工具默认隐藏 / ask 拒绝 / allow 追加（原子写、无临时残留）/ 超限拒绝；
//! - F3 路径越界（绝对路径、`..`、symlink 目标、目录）拒绝且工作区外文件不变；
//! - F4 `--v2-memory file` 只读 JSON/文本、缺文件 exists=false、不建库不写文件、坏配置 exit 2 中文；
//! - F5 agent 经 mock LLM 调 `memory_append` 写入，下一轮 system 提示读回（闭环）。
//!
//! 所有数据均为合成内容，不含任何真实凭据。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::{Path, PathBuf};
use std::process::Output;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::context;
use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::tools::{
    self, MemoryToolEnv, MemoryWritePolicy, TOOL_MEMORY_ADD, TOOL_MEMORY_APPEND, TOOL_MEMORY_FORGET,
};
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

fn run_cli(args: &[&str]) -> Output {
    std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .args(args)
        .output()
        .expect("run autoai-runtime")
}

fn stdout_of(out: &Output) -> String {
    String::from_utf8_lossy(&out.stdout).to_string()
}

fn stderr_of(out: &Output) -> String {
    String::from_utf8_lossy(&out.stderr).to_string()
}

fn write_cfg(path: &Path, root: &Value) {
    std::fs::write(path, serde_json::to_string_pretty(root).unwrap()).unwrap();
}

// ---------- F1：注入 + 截断 + 状态统计 ----------

#[test]
fn f1_memory_file_injection_truncation_and_status() {
    let ws = workspace("r32-f1-ws");
    let db_path = temp_path("r32-f1.sqlite");
    let content = "偏好：先给结论再给证据\n- 记住 R32 闭环\n";
    std::fs::write(ws.join("MEMORY.md"), content).unwrap();

    let mock = MockLlm::start(vec![]);
    let mut root = cfg_root(&mock.base_url, &db_path, &ws);
    let cfg = parse_cfg(&root);
    let prompt = context::build_system_prompt(&bot(None, ""), &cfg, 1_700_000_000);
    assert!(prompt.contains("工作区记忆（MEMORY.md）："), "{prompt}");
    assert!(prompt.contains("记住 R32 闭环"), "{prompt}");

    let st = context::memory_file_status_in(&ws.to_string_lossy(), "MEMORY.md", 4000).unwrap();
    assert_eq!(st.memory_file, "MEMORY.md");
    assert!(st.exists);
    assert_eq!(st.bytes, content.len() as u64);
    assert_eq!(st.lines, 2);
    assert_eq!(st.chars, content.chars().count());
    assert_eq!(st.budget_chars, 4000);
    assert!(!st.truncated);
    let v = st.to_value();
    for key in [
        "memoryFile",
        "path",
        "exists",
        "bytes",
        "lines",
        "chars",
        "budgetChars",
        "truncated",
    ] {
        assert!(v.get(key).is_some(), "missing {key}: {v}");
    }

    // 预算小于文件字符数 → 注入带截断标记；状态 truncated=true。
    root["v2bot"]["context"] = json!({"memoryMaxChars": 8});
    let small = parse_cfg(&root);
    let (prompt2, summary) =
        context::build_system_prompt_with_memory_and_summary(None, &bot(None, ""), &small, 1, "");
    assert!(
        prompt2.contains("记忆已截断到 memoryMaxChars=8"),
        "{prompt2}"
    );
    assert!(summary.truncated);
    assert!(summary.legacy_file_chars <= 8, "{summary:?}");
    let st2 = context::memory_file_status_in(&ws.to_string_lossy(), "MEMORY.md", 8).unwrap();
    assert!(st2.truncated);

    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- F2：memory_append 工具策略 / 追加 / 原子写 / 上限 ----------

#[test]
fn f2_memory_append_tool_policy_append_and_limit() {
    let ws = workspace("r32-f2-ws");
    let db_path = temp_path("r32-f2.sqlite");
    let mock = MockLlm::start(vec![]);
    let mut root = cfg_root(&mock.base_url, &db_path, &ws);

    // 默认：不暴露、调用被拒。
    let cfg = parse_cfg(&root);
    let names = tool_names(&cfg.tools);
    assert!(
        !names.contains(&TOOL_MEMORY_APPEND.to_string()),
        "{names:?}"
    );
    assert_eq!(names, vec!["read_file", "write_file", "list_dir", "stat"]);
    let err = tools::run_tool(&cfg.tools, TOOL_MEMORY_APPEND, &json!({"content": "x"}))
        .unwrap_err()
        .to_string();
    assert!(err.contains("disabled"), "{err}");

    // deny：隐藏 + 伪造调用拒绝。
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "deny"}});
    let deny = parse_cfg(&root);
    assert_eq!(
        tool_names(&deny.tools),
        vec!["read_file", "write_file", "list_dir", "stat"]
    );
    let err = tools::run_tool(&deny.tools, TOOL_MEMORY_APPEND, &json!({"content": "x"}))
        .unwrap_err()
        .to_string();
    assert!(err.contains("deny"), "{err}");

    // ask：无确认/未获批不写；获批后才写。
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "ask"}});
    let ask = parse_cfg(&root);
    assert_eq!(ask.tools.memory.write, MemoryWritePolicy::Ask);
    let names = tool_names(&ask.tools);
    for want in [TOOL_MEMORY_ADD, TOOL_MEMORY_FORGET, TOOL_MEMORY_APPEND] {
        assert!(
            names.contains(&want.to_string()),
            "missing {want}: {names:?}"
        );
    }
    let err = tools::run_tool(
        &ask.tools,
        TOOL_MEMORY_APPEND,
        &json!({"content": "未获批内容"}),
    )
    .unwrap_err()
    .to_string();
    assert!(err.contains("confirmation"), "{err}");
    assert!(
        !ws.join("MEMORY.md").exists(),
        "must not write without approval"
    );
    let db = Db::open(":memory:").unwrap();
    let env = MemoryToolEnv {
        db: &db,
        bot_id: "bot-test",
        now: 1,
        approved: true,
    };
    let ok = tools::run_tool_with_memory(
        &ask.tools,
        TOOL_MEMORY_APPEND,
        &json!({"content": "获批内容"}),
        Some(env),
    )
    .expect("approved append");
    assert!(ok.contains("memory_append OK"), "{ok}");
    assert_eq!(
        std::fs::read_to_string(ws.join("MEMORY.md")).unwrap(),
        "获批内容\n"
    );
    drop(db);
    std::fs::remove_file(ws.join("MEMORY.md")).unwrap();

    // allow：追加保留旧内容、自动补换行、无临时文件残留。
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "allow"}});
    let allow = parse_cfg(&root);
    let ok = tools::run_tool(
        &allow.tools,
        TOOL_MEMORY_APPEND,
        &json!({"content": "第一条"}),
    )
    .expect("append 1");
    assert!(ok.contains("memory_append OK"), "{ok}");
    std::fs::write(ws.join("MEMORY.md"), "已有内容无换行").unwrap();
    let ok = tools::run_tool(
        &allow.tools,
        TOOL_MEMORY_APPEND,
        &json!({"content": "追加第二条\n"}),
    )
    .expect("append 2");
    assert!(ok.contains("memory_append OK"), "{ok}");
    let text = std::fs::read_to_string(ws.join("MEMORY.md")).unwrap();
    assert_eq!(text, "已有内容无换行\n追加第二条\n");
    let leftovers: Vec<String> = std::fs::read_dir(&ws)
        .unwrap()
        .filter_map(|e| e.ok())
        .map(|e| e.file_name().to_string_lossy().to_string())
        .filter(|n| n != "MEMORY.md")
        .collect();
    assert!(leftovers.is_empty(), "temp leftovers: {leftovers:?}");

    // 空内容拒绝。
    let err = tools::run_tool(
        &allow.tools,
        TOOL_MEMORY_APPEND,
        &json!({"content": "  \n"}),
    )
    .unwrap_err()
    .to_string();
    assert!(err.contains("content"), "{err}");

    // 上限：单次 content 超 maxWriteBytes；累计超 maxWriteBytes 也拒绝。
    root["v2bot"]["tools"] =
        json!({"memory": {"enabled": true, "write": "allow"}, "maxWriteBytes": 32});
    let small = parse_cfg(&root);
    std::fs::remove_file(ws.join("MEMORY.md")).unwrap();
    let err = tools::run_tool(
        &small.tools,
        TOOL_MEMORY_APPEND,
        &json!({"content": "x".repeat(40)}),
    )
    .unwrap_err()
    .to_string();
    assert!(err.contains("maxWriteBytes"), "{err}");
    let big = "y".repeat(20);
    tools::run_tool(
        &small.tools,
        TOOL_MEMORY_APPEND,
        &json!({"content": big.clone()}),
    )
    .expect("first 20 bytes fits");
    let err = tools::run_tool(
        &small.tools,
        TOOL_MEMORY_APPEND,
        &json!({"content": "z".repeat(15)}),
    )
    .unwrap_err()
    .to_string();
    assert!(err.contains("maxWriteBytes"), "{err}");
    let text = std::fs::read_to_string(ws.join("MEMORY.md")).unwrap();
    assert_eq!(
        text.matches('y').count(),
        20,
        "failed write must not change file"
    );

    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- F3：路径越界 / symlink / 目录 ----------

#[test]
fn f3_memory_file_path_validation_and_symlink_rejection() {
    let ws = workspace("r32-f3-ws");
    let outside = temp_path("r32-f3-outside");
    std::fs::create_dir_all(&outside).unwrap();
    let outside_file = outside.join("secret.md");
    std::fs::write(&outside_file, "OUTSIDE_UNCHANGED\n").unwrap();
    let db_path = temp_path("r32-f3.sqlite");
    let mock = MockLlm::start(vec![]);
    let mut root = cfg_root(&mock.base_url, &db_path, &ws);
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "allow"}});

    // memoryFile 绝对路径 / .. 越界 → 拒绝、外部文件不变。
    for bad in [
        outside_file.to_string_lossy().to_string(),
        "../outside.md".to_string(),
        "sub/../../outside.md".to_string(),
    ] {
        root["v2bot"]["memoryFile"] = json!(bad);
        let cfg = parse_cfg(&root);
        let err = tools::run_tool(&cfg.tools, TOOL_MEMORY_APPEND, &json!({"content": "x"}))
            .unwrap_err()
            .to_string();
        assert!(err.contains("记忆文件"), "bad={bad} err={err}");
        let err = context::memory_file_status_in(&cfg.workspace_root, &cfg.memory_file, 4000)
            .unwrap_err()
            .to_string();
        assert!(err.contains("记忆文件"), "bad={bad} err={err}");
    }
    root["v2bot"]["memoryFile"] = json!("MEMORY.md");
    let cfg = parse_cfg(&root);

    // 目标 symlink（即使指向文件）→ 拒绝，符号链接指向的外部文件不变（仅 unix）。
    #[cfg(unix)]
    {
        std::os::unix::fs::symlink(&outside_file, ws.join("MEMORY.md")).unwrap();
        let err = tools::run_tool(&cfg.tools, TOOL_MEMORY_APPEND, &json!({"content": "x"}))
            .unwrap_err()
            .to_string();
        assert!(err.contains("符号链接"), "{err}");
        let err = context::memory_file_status_in(&cfg.workspace_root, &cfg.memory_file, 4000)
            .unwrap_err()
            .to_string();
        assert!(err.contains("符号链接"), "{err}");
        std::fs::remove_file(ws.join("MEMORY.md")).unwrap();
    }

    // 目标是目录 → 拒绝。
    std::fs::create_dir(ws.join("MEMORY.md")).unwrap();
    let err = tools::run_tool(&cfg.tools, TOOL_MEMORY_APPEND, &json!({"content": "x"}))
        .unwrap_err()
        .to_string();
    assert!(err.contains("目录"), "{err}");
    std::fs::remove_dir(ws.join("MEMORY.md")).unwrap();

    // 父目录不存在 → 不创建目录并报错。
    root["v2bot"]["memoryFile"] = json!("missing-dir/MEMORY.md");
    let cfg2 = parse_cfg(&root);
    let err = tools::run_tool(&cfg2.tools, TOOL_MEMORY_APPEND, &json!({"content": "x"}))
        .unwrap_err()
        .to_string();
    assert!(err.contains("记忆文件"), "{err}");
    assert!(!ws.join("missing-dir").exists());

    assert_eq!(
        std::fs::read_to_string(&outside_file).unwrap(),
        "OUTSIDE_UNCHANGED\n"
    );
    let _ = std::fs::remove_dir_all(&ws);
    let _ = std::fs::remove_dir_all(&outside);
}

// ---------- F4：只读 CLI `--v2-memory file` ----------

#[test]
fn f4_memory_file_cli_readonly_and_bad_config() {
    let ws = workspace("r32-f4-ws");
    let db_path = temp_path("r32-f4.sqlite");
    let cfg_path = temp_path("r32-f4.json");
    let content = "记忆第一行\n记忆第二行\n";
    std::fs::write(ws.join("MEMORY.md"), content).unwrap();
    let root = cfg_root("http://127.0.0.1:9", &db_path, &ws);
    write_cfg(&cfg_path, &root);
    let cfg_s = cfg_path.to_string_lossy().to_string();

    let out = run_cli(&["--v2-memory", "file", "--json", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    let v: Value = serde_json::from_str(&stdout_of(&out)).expect("json");
    assert_eq!(v["memoryFile"], "MEMORY.md");
    assert!(v["path"].as_str().unwrap().ends_with("MEMORY.md"), "{v}");
    assert_eq!(v["exists"], true);
    assert_eq!(v["bytes"], content.len());
    assert_eq!(v["lines"], 2);
    assert_eq!(v["chars"], content.chars().count());
    assert_eq!(v["budgetChars"], 4000);
    assert_eq!(v["truncated"], false);
    assert_eq!(v["appendToolEnabled"], false);
    assert_eq!(v["writePolicy"], "ask");
    assert!(!db_path.exists(), "read-only CLI must not create DB");

    let out = run_cli(&["--v2-memory", "file", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    let text = stdout_of(&out);
    for want in [
        "memoryFile=MEMORY.md",
        "exists=true",
        "bytes=32",
        "lines=2",
        "budgetChars=4000",
        "truncated=false",
        "appendToolEnabled=false",
    ] {
        assert!(text.contains(want), "missing {want}: {text}");
    }

    // 文件不存在：exists=false、退出 0、不创建文件、不建库。
    std::fs::remove_file(ws.join("MEMORY.md")).unwrap();
    let out = run_cli(&["--v2-memory", "file", "--json", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    let v: Value = serde_json::from_str(&stdout_of(&out)).expect("json");
    assert_eq!(v["exists"], false);
    assert_eq!(v["bytes"], 0);
    assert_eq!(v["lines"], 0);
    assert!(!ws.join("MEMORY.md").exists());
    assert!(!db_path.exists());

    // 截断预算：memoryMaxChars=8 → truncated=true。
    std::fs::write(ws.join("MEMORY.md"), content).unwrap();
    let mut small = root.clone();
    small["v2bot"]["context"] = json!({"memoryMaxChars": 8});
    let small_cfg = temp_path("r32-f4-small.json");
    write_cfg(&small_cfg, &small);
    let out = run_cli(&[
        "--v2-memory",
        "file",
        "--json",
        "--config",
        &small_cfg.to_string_lossy(),
    ]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    let v: Value = serde_json::from_str(&stdout_of(&out)).expect("json");
    assert_eq!(v["budgetChars"], 8);
    assert_eq!(v["truncated"], true);

    // 缺配置 / 坏配置 / memoryFile 越界 / symlink → exit 2 中文。
    let out = run_cli(&[
        "--v2-memory",
        "file",
        "--config",
        &temp_path("r32-no-such.json").to_string_lossy(),
    ]);
    assert_eq!(out.status.code(), Some(2), "stderr={}", stderr_of(&out));
    assert!(stderr_of(&out).contains("v2bot"), "{}", stderr_of(&out));

    let bad_cfg = temp_path("r32-bad.json");
    std::fs::write(&bad_cfg, "{ not json").unwrap();
    let out = run_cli(&[
        "--v2-memory",
        "file",
        "--config",
        &bad_cfg.to_string_lossy(),
    ]);
    assert_eq!(out.status.code(), Some(2), "stderr={}", stderr_of(&out));
    assert!(
        stderr_of(&out).contains("读取配置失败"),
        "{}",
        stderr_of(&out)
    );

    let mut escape = root.clone();
    escape["v2bot"]["memoryFile"] = json!("../escape.md");
    let escape_cfg = temp_path("r32-f4-escape.json");
    write_cfg(&escape_cfg, &escape);
    let out = run_cli(&[
        "--v2-memory",
        "file",
        "--config",
        &escape_cfg.to_string_lossy(),
    ]);
    assert_eq!(out.status.code(), Some(2), "stderr={}", stderr_of(&out));
    assert!(stderr_of(&out).contains("记忆文件"), "{}", stderr_of(&out));

    #[cfg(unix)]
    let outside = {
        let outside = temp_path("r32-f4-link-target.md");
        std::fs::write(&outside, "x").unwrap();
        std::fs::remove_file(ws.join("MEMORY.md")).unwrap();
        std::os::unix::fs::symlink(&outside, ws.join("MEMORY.md")).unwrap();
        let out = run_cli(&["--v2-memory", "file", "--config", &cfg_s]);
        assert_eq!(out.status.code(), Some(2), "stderr={}", stderr_of(&out));
        assert!(stderr_of(&out).contains("符号链接"), "{}", stderr_of(&out));
        outside
    };

    for p in [&cfg_path, &small_cfg, &bad_cfg, &escape_cfg] {
        let _ = std::fs::remove_file(p);
    }
    #[cfg(unix)]
    let _ = std::fs::remove_file(&outside);
    let _ = std::fs::remove_dir_all(&ws);
}

// ---------- F5：agent 写入 MEMORY.md → 下一轮读回（闭环） ----------

#[test]
fn f5_agent_memory_append_roundtrip_and_reinjection() {
    let ws = workspace("r32-f5-ws");
    let db_path = temp_path("r32-f5.sqlite");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_mem", "type": "function", "function": {"name": "memory_append",
             "arguments": "{\"content\":\"R32 闭环标记：偏好中文回答\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "已写入长期记忆"}}]}),
    ]);
    let mut root = cfg_root(&mock.base_url, &db_path, &ws);
    root["v2bot"]["tools"] = json!({"memory": {"enabled": true, "write": "allow"}});
    let cfg = parse_cfg(&root);
    let db = Db::open(db_path.to_string_lossy().as_ref()).unwrap();
    let b = bot(None, "");
    db.upsert_bot(&b).unwrap();
    let now = now_secs();
    let report = agent::run_wake(&db, &cfg, &b, "请记住偏好", "wake-r32-1", now).expect("wake");
    assert_eq!(report.tool_calls, 1, "{report:?}");
    let text = std::fs::read_to_string(ws.join("MEMORY.md")).unwrap();
    assert!(text.contains("R32 闭环标记：偏好中文回答"), "{text}");

    // 下一轮 system 提示读回；DB 三层记忆未新增（写的是 MEMORY.md）。
    let prompt = context::build_system_prompt_with_memory(Some(&db), &b, &cfg, now + 1, "");
    assert!(prompt.contains("工作区记忆（MEMORY.md）："), "{prompt}");
    assert!(prompt.contains("R32 闭环标记：偏好中文回答"), "{prompt}");
    let rows = autoai_runtime::v2bot::memory::list(
        &db,
        &autoai_runtime::v2bot::memory::MemoryFilter::bot("bot-test"),
        50,
    )
    .unwrap();
    assert!(
        rows.is_empty(),
        "memory_append must not touch DB memories: {rows:?}"
    );

    // tool 结果回灌给模型（第二次请求含 tool 消息）。
    let (_, second) = mock.request(1);
    let msgs = second["messages"].as_array().expect("messages");
    assert!(
        msgs.iter().any(|m| m["role"] == "tool"
            && m["content"]
                .as_str()
                .unwrap_or("")
                .contains("memory_append OK")),
        "tool result not fed back: {second}"
    );

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

// 保持 PathBuf 导入用于类型标注（避免 windows 下未使用告警）。
#[allow(dead_code)]
fn _unused(_p: PathBuf) {}
