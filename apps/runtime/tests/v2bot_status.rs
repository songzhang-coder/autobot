//! v2bot M2.6 可观测性/诊断集成测试（S1–S6）：全部离线，模型端点用进程内 TCP mock。
//!
//! 覆盖 `--v2-status` / `--v2-doctor` / `--v2-selftest` 统计修正 / JSON 日志与脱敏。
//! 需要 `--features headless,v2-bot`；headless-only 兼容由 bin 单测与 CI 的
//! `cargo test --features headless` 承担。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::{Path, PathBuf};
use std::process::Output;

use serde_json::{json, Value};

use autoai_runtime::v2bot::db::{BotRow, Db};
use autoai_runtime::v2bot::now_secs;
use autoai_runtime::v2bot::scheduler::LockGuard;

mod common;
use common::{cleanup, temp_path, workspace, MockLlm};

fn config_json(base_url: &str, db_path: &Path, ws: &Path, extra: Value) -> Value {
    let mut v2 = json!({
        "enabled": true,
        "dbPath": db_path.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {
            "baseUrl": base_url,
            "apiKey": "test-key",
            "model": "mock-model",
            "timeoutSec": 20
        }
    });
    if let (Some(dst), Some(src)) = (v2.as_object_mut(), extra.as_object()) {
        for (k, v) in src {
            dst.insert(k.clone(), v.clone());
        }
    }
    json!({"v2bot": v2})
}

fn write_config(path: &Path, value: &Value) {
    std::fs::write(path, value.to_string()).expect("write config");
}

fn run_cli(args: &[&str], envs: &[(&str, &Path)]) -> Output {
    let mut cmd = std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"));
    cmd.args(args);
    for (k, v) in envs {
        cmd.env(k, v);
    }
    cmd.output().expect("run autoai-runtime")
}

fn stdout_of(out: &Output) -> String {
    String::from_utf8_lossy(&out.stdout).to_string()
}

fn stderr_of(out: &Output) -> String {
    String::from_utf8_lossy(&out.stderr).to_string()
}

fn bot_row(id: &str, next: Option<i64>, sleep: Option<i64>, enabled: bool) -> BotRow {
    BotRow {
        bot_id: id.into(),
        name: format!("name-{id}"),
        enabled,
        wake_text: "wake".into(),
        wake_cron: String::new(),
        next_wake_at: next,
        model: String::new(),
        config_version: 1,
        updated_at: 0,
        source: "local".into(),
        sleep_until: sleep,
        sleep_text: if sleep.is_some() { "sleep" } else { "" }.into(),
        next_retry_at: None,
        retry_count: 0,
        last_wake_at: None,
        owner_node_id: String::new(),
        lease_expires_at: None,
        lease_sec: 0,
    }
}

fn assert_no_secrets(text: &str) {
    for needle in ["test-key", "sk-", "Bearer", "enc:v1:"] {
        assert!(!text.contains(needle), "secret leaked ({needle}): {text}");
    }
}

/// S1：空库（刚迁移到当前版本）`--v2-status --json` 与文本输出均可读。
#[test]
fn s1_status_empty_db_json_and_text() {
    let db_path = temp_path("s1.sqlite");
    let ws = workspace("s1-ws");
    let cfg_path = temp_path("s1.json");
    drop(Db::open(db_path.to_string_lossy().as_ref()).expect("open db"));
    write_config(
        &cfg_path,
        &config_json("http://127.0.0.1:9", &db_path, &ws, json!({})),
    );

    let out = run_cli(
        &[
            "--v2-status",
            "--json",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert!(
        out.status.success(),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    assert_no_secrets(&stdout);
    let report: Value = serde_json::from_str(stdout.trim()).expect("json status");
    assert_eq!(report["schemaVersion"], 12, "{report}");
    assert_eq!(report["dbPath"], db_path.to_string_lossy().as_ref());
    assert_eq!(report["configSource"], cfg_path.to_string_lossy().as_ref());
    assert_eq!(report["counts"]["sessions"], 0);
    assert_eq!(report["counts"]["messages"], 0);
    assert_eq!(report["counts"]["outbox"], 0);
    assert_eq!(report["counts"]["wakeRuns"], 0);
    assert_eq!(report["bots"], json!([]));
    assert_eq!(report["outboxByStatus"]["pending"], 0);
    assert_eq!(report["outboxByStatus"]["sent"], 0);
    assert_eq!(report["outboxByStatus"]["failed"], 0);
    assert!(report["nextWakeAt"].is_null(), "{report}");
    assert_eq!(report["recentWakeRuns"], json!([]));
    assert_eq!(report["lockPresent"], false);
    assert_eq!(report["llm"]["baseUrl"], "http://127.0.0.1:9");
    assert_eq!(report["llm"]["model"], "mock-model");
    assert_eq!(report["llm"]["apiKeyConfigured"], true);
    assert!(report["llm"].get("apiKey").is_none(), "{report}");

    let text_out = run_cli(
        &[
            "--v2-status",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let text = stdout_of(&text_out);
    assert!(
        text_out.status.success(),
        "exit={:?} stderr={}",
        text_out.status,
        stderr_of(&text_out)
    );
    assert_no_secrets(&text);
    for want in [
        "schemaVersion=12",
        "counts: sessions=0 messages=0 outbox=0 wakeRuns=0",
        "bots: 0",
        "outbox: pending=0 sent=0 failed=0",
        "nextWakeAt=-",
        "lockPresent=false",
    ] {
        assert!(text.contains(want), "text missing {want:?}: {text}");
    }

    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S2：预置 bots/messages/outbox/wake_runs → 计数、nextWakeAt、recentWakeRuns 排序与 limit。
#[test]
fn s2_status_counts_next_wake_and_recent_wake_runs() {
    let db_path = temp_path("s2.sqlite");
    let ws = workspace("s2-ws");
    let cfg_path = temp_path("s2.json");
    write_config(
        &cfg_path,
        &config_json("http://127.0.0.1:9", &db_path, &ws, json!({})),
    );
    let now = now_secs();
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        db.upsert_bot(&bot_row("b1", Some(now + 300), None, true))
            .expect("bot b1");
        db.upsert_bot(&bot_row("b2", Some(now + 100), Some(now + 50), true))
            .expect("bot b2");
        // 已禁用 bot 不应影响 nextWakeAt
        db.upsert_bot(&bot_row("b3", Some(now + 1), None, false))
            .expect("bot b3");
        let session = db.create_session("b1", now).expect("session");
        db.insert_message(&session, "user", "hi", None, None, None, now)
            .expect("msg 1");
        db.insert_message(&session, "assistant", "hello", None, None, None, now)
            .expect("msg 2");

        for i in 0..4 {
            db.insert_outbox(
                &format!("ev-{i}"),
                "turn.message",
                "b1",
                &session,
                &json!({"i": i}),
                now,
            )
            .expect("insert outbox");
        }
        let rows = db.outbox_rows().expect("outbox rows");
        db.mark_outbox_sent(&[rows[0].id], now).expect("sent");
        db.mark_outbox_failed(rows[1].id, 2, "boom")
            .expect("failed");

        // 12 条 wake_runs（started_at 递增），最新一条 failed 带 last_error。
        for i in 0..12i64 {
            let started = now - (12 - i);
            let wake_id = format!("w-{i:02}");
            assert!(db
                .claim_wake_attempt(
                    &wake_id, "b1", &session, "cron", started, 1, started, None, None, None
                )
                .expect("claim"));
            if i == 11 {
                db.finish_wake_with_error(&wake_id, "failed", Some("boom"), started + 1)
                    .expect("finish failed");
            } else {
                db.finish_wake(&wake_id, "ok", started + 1).expect("finish");
            }
        }
    }

    let out = run_cli(
        &[
            "--v2-status",
            "--json",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert!(
        out.status.success(),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    assert_no_secrets(&stdout);
    let report: Value = serde_json::from_str(stdout.trim()).expect("json status");
    assert_eq!(report["schemaVersion"], 12, "{report}");
    assert_eq!(report["counts"]["sessions"], 1);
    assert_eq!(report["counts"]["messages"], 2);
    assert_eq!(report["counts"]["outbox"], 4);
    assert_eq!(report["counts"]["wakeRuns"], 12);
    assert_eq!(report["outboxByStatus"]["pending"], 2);
    assert_eq!(report["outboxByStatus"]["sent"], 1);
    assert_eq!(report["outboxByStatus"]["failed"], 1);
    // b2 还有更早的 sleep_until(now+50)，优先于 nextWakeAt；b3 已禁用不计。
    assert_eq!(report["nextWakeAt"], now + 50, "{report}");
    let bots = report["bots"].as_array().expect("bots array");
    assert_eq!(bots.len(), 3);
    assert_eq!(bots[0]["botId"], "b1");
    assert_eq!(bots[0]["nextWakeAt"], now + 300);
    assert_eq!(bots[1]["botId"], "b2");
    assert_eq!(bots[1]["sleepUntil"], now + 50);
    assert_eq!(bots[2]["botId"], "b3");
    assert_eq!(bots[2]["enabled"], false);

    let runs = report["recentWakeRuns"].as_array().expect("runs array");
    assert_eq!(runs.len(), 10, "recentWakeRuns limit");
    assert_eq!(runs[0]["wakeId"], "w-11");
    assert_eq!(runs[0]["status"], "failed");
    assert_eq!(runs[0]["lastError"], "boom");
    assert_eq!(runs[0]["attempt"], 1);
    assert_eq!(runs[0]["trigger"], "cron");
    assert_eq!(runs[0]["botId"], "b1");
    assert_eq!(runs[9]["wakeId"], "w-02");
    assert_eq!(runs[1]["status"], "ok");

    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S3：daemon 持锁（flock）且 DB 有写连接时，`--v2-status` 仍可只读（不取锁）。
#[test]
fn s3_status_readable_while_daemon_lock_held() {
    let db_path = temp_path("s3.sqlite");
    let ws = workspace("s3-ws");
    let cfg_path = temp_path("s3.json");
    write_config(
        &cfg_path,
        &config_json("http://127.0.0.1:9", &db_path, &ws, json!({})),
    );
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&bot_row("b1", Some(1), None, true))
        .expect("bot b1");
    let _lock = LockGuard::acquire(db_path.to_string_lossy().as_ref()).expect("hold lock");

    let out = run_cli(
        &[
            "--v2-status",
            "--json",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert!(
        out.status.success(),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    let report: Value = serde_json::from_str(stdout.trim()).expect("json status");
    assert_eq!(report["lockPresent"], true, "{report}");
    assert_eq!(report["counts"]["bots"], 1);
    assert_eq!(report["bots"][0]["botId"], "b1");
    assert_eq!(report["bots"][0]["nextWakeAt"], 1);

    drop(_lock);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}

fn assert_doctor_pass(stdout: &str) {
    for name in [
        "config",
        "db",
        "workspace",
        "curl",
        "llm",
        "lock",
        "credentialExpiry",
        "outboxBacklog",
    ] {
        assert!(
            stdout.contains(&format!("[PASS] {name}")),
            "doctor missing PASS {name}: {stdout}"
        );
    }
    assert!(!stdout.contains("[FAIL]"), "unexpected FAIL: {stdout}");
}

/// S4：`--v2-doctor` 全 PASS / workspace 不存在 / workspace 只读 / curl 缺失 / 缺 llm.model。
#[test]
fn s4_doctor_pass_and_fail_cases() {
    let ws = workspace("s4-ws");
    let db_path = temp_path("s4.sqlite");
    let cfg_path = temp_path("s4.json");
    drop(Db::open(db_path.to_string_lossy().as_ref()).expect("open db"));

    // 4a) 全 PASS
    write_config(
        &cfg_path,
        &config_json("http://127.0.0.1:9", &db_path, &ws, json!({})),
    );
    let out = run_cli(
        &[
            "--v2-doctor",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert!(
        out.status.success(),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    assert_doctor_pass(&stdout);
    assert_no_secrets(&stdout);

    // 4b) workspace 不存在 → FAIL，退出 1
    let missing_ws = temp_path("s4-missing-ws");
    let mut missing_cfg = config_json("http://127.0.0.1:9", &db_path, &missing_ws, json!({}));
    missing_cfg["v2bot"]["llm"]["baseUrl"] = json!("http://127.0.0.1:9");
    let missing_cfg_path = temp_path("s4-missing.json");
    write_config(&missing_cfg_path, &missing_cfg);
    let out = run_cli(
        &[
            "--v2-doctor",
            "--config",
            missing_cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    assert_eq!(out.status.code(), Some(1), "stdout={stdout}");
    assert!(stdout.contains("[FAIL] workspace"), "{stdout}");

    // 4c) workspace 只读 → FAIL（root 下只读目录仍可写，跳过断言并注明）
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let ro_ws = workspace("s4-ro-ws");
        std::fs::set_permissions(&ro_ws, std::fs::Permissions::from_mode(0o555))
            .expect("chmod 555");
        let probe = ro_ws.join(".probe");
        let writable = std::fs::write(&probe, "x").is_ok();
        if writable {
            let _ = std::fs::remove_file(&probe);
            eprintln!(
                "s4: running as root or read-only not enforced; skipping read-only FAIL assertion"
            );
        } else {
            let ro_cfg_path = temp_path("s4-ro.json");
            write_config(
                &ro_cfg_path,
                &config_json("http://127.0.0.1:9", &db_path, &ro_ws, json!({})),
            );
            let out = run_cli(
                &[
                    "--v2-doctor",
                    "--config",
                    ro_cfg_path.to_string_lossy().as_ref(),
                ],
                &[],
            );
            let stdout = stdout_of(&out);
            assert_eq!(out.status.code(), Some(1), "stdout={stdout}");
            assert!(stdout.contains("[FAIL] workspace"), "{stdout}");
            let _ = std::fs::remove_file(&ro_cfg_path);
        }
        let _ = std::fs::set_permissions(&ro_ws, std::fs::Permissions::from_mode(0o755));
        let _ = std::fs::remove_dir_all(&ro_ws);
    }

    // 4d) PATH 移除 curl → FAIL（仅 Unix 可借此隐藏 curl；Windows CreateProcess 仍会搜索 System32）
    let empty_bin = workspace("s4-empty-bin");
    #[cfg(unix)]
    {
        let out = run_cli(
            &[
                "--v2-doctor",
                "--config",
                cfg_path.to_string_lossy().as_ref(),
            ],
            &[("PATH", empty_bin.as_path())],
        );
        let stdout = stdout_of(&out);
        assert_eq!(out.status.code(), Some(1), "stdout={stdout}");
        assert!(stdout.contains("[FAIL] curl"), "{stdout}");
    }
    #[cfg(not(unix))]
    {
        eprintln!("s4 4d skip: Windows CreateProcess 对缺省搜索目录（System32）不受 PATH 影响，curl.exe 仍可找到");
    }

    // 4e) 配置缺 llm.model → config FAIL，退出 1
    let bad_cfg_path = temp_path("s4-nomodel.json");
    let bad_cfg = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "llm": {
                "baseUrl": "http://127.0.0.1:9",
                "apiKey": "test-key",
                "timeoutSec": 20
            }
        }
    });
    write_config(&bad_cfg_path, &bad_cfg);
    let out = run_cli(
        &[
            "--v2-doctor",
            "--config",
            bad_cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert_eq!(
        out.status.code(),
        Some(1),
        "stdout={stdout} stderr={stderr}"
    );
    assert!(stdout.contains("[FAIL] config"), "{stdout}");
    assert!(stdout.to_lowercase().contains("model"), "{stdout}");

    cleanup(&db_path);
    for p in [
        cfg_path,
        missing_cfg_path,
        bad_cfg_path,
        empty_bin,
        missing_ws,
    ] {
        let _ = std::fs::remove_file(&p);
        let _ = std::fs::remove_dir_all(&p);
    }
    let _ = std::fs::remove_dir_all(&ws);
}

/// S5：`--v2-selftest` 返回真实 rounds/toolCalls，并新增 outboxPending/lastWakeStatus。
#[test]
fn s5_selftest_reports_rounds_tool_calls_and_outbox_fields() {
    let ws = workspace("s5-ws");
    std::fs::write(ws.join("note.txt"), "selftest note\n").expect("write note");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": null, "tool_calls": [
            {"id": "call_1", "type": "function", "function": {"name": "read_file", "arguments": "{\"path\":\"note.txt\"}"}}
        ]}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "自检通过"}}]}),
    ]);
    let db_path = temp_path("s5.sqlite");
    let cfg_path = temp_path("s5.json");
    write_config(
        &cfg_path,
        &config_json(&mock.base_url, &db_path, &ws, json!({})),
    );

    let out = run_cli(
        &[
            "--v2-selftest",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert!(
        out.status.success(),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    assert_no_secrets(&stdout);
    let report: Value = serde_json::from_str(stdout.trim()).expect("json report");
    assert_eq!(report["ok"], true, "{report}");
    assert_eq!(report["messages"], 4, "{report}");
    assert!(
        report["rounds"].as_u64().unwrap_or(0) >= 1,
        "rounds must be real: {report}"
    );
    assert!(
        report["toolCalls"].as_u64().unwrap_or(0) >= 1,
        "toolCalls must be real: {report}"
    );
    assert!(
        report["outboxPending"].as_i64().unwrap_or(-1) >= 3,
        "outboxPending missing: {report}"
    );
    assert_eq!(report["lastWakeStatus"], "ok", "{report}");
    assert_eq!(report["wakeRuns"], 1, "{report}");
    assert_eq!(mock.request_count(), 2);

    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}

fn json_log_lines(stderr: &str) -> Vec<Value> {
    stderr
        .lines()
        .filter_map(|line| {
            let t = line.trim();
            if t.starts_with('{') {
                Some(serde_json::from_str::<Value>(t).expect("stderr line is not valid JSON"))
            } else {
                None
            }
        })
        .collect()
}

/// S6：`--v2-log-json` 与 `v2bot.logJson` 输出单行 JSON 日志（字段齐全、不含密钥）；
/// 默认仍是 key=value。
#[test]
fn s6_log_json_flag_and_config_and_default() {
    let ws = workspace("s6-ws");
    let mock = MockLlm::start(vec![
        json!({"choices": [{"message": {"role": "assistant", "content": "第一次"}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "第二次"}}]}),
        json!({"choices": [{"message": {"role": "assistant", "content": "第三次"}}]}),
    ]);
    let cfg = |name: &str, extra: Value| -> (PathBuf, PathBuf) {
        let db = temp_path(&format!("s6-{name}.sqlite"));
        let p = temp_path(&format!("s6-{name}.json"));
        write_config(&p, &config_json(&mock.base_url, &db, &ws, extra));
        (p, db)
    };

    // 6a) CLI --v2-log-json
    let (cfg_a, db_a) = cfg("a", json!({}));
    let out = run_cli(
        &[
            "--v2-selftest",
            "--config",
            cfg_a.to_string_lossy().as_ref(),
            "--v2-log-json",
        ],
        &[],
    );
    let stderr = stderr_of(&out);
    assert!(
        out.status.success(),
        "exit={:?} stderr={stderr}",
        out.status
    );
    assert_no_secrets(&stderr);
    let logs = json_log_lines(&stderr);
    assert!(logs.len() >= 2, "expected json log lines: {stderr}");
    for log in &logs {
        for key in ["ts", "level", "phase", "bot", "wake", "durMs", "errorCode"] {
            assert!(log.get(key).is_some(), "log missing {key}: {log}");
        }
        assert_eq!(log["bot"], "selftest", "{log}");
        assert!(log["ts"].as_str().is_some_and(|s| s.contains('T')), "{log}");
    }
    assert!(
        logs.iter().any(|l| l["phase"] == "start"),
        "missing start phase: {logs:?}"
    );
    assert!(
        logs.iter().any(|l| l["phase"] == "done"),
        "missing done phase: {logs:?}"
    );

    // 6b) 配置 logJson=true
    let (cfg_b, db_b) = cfg("b", json!({"logJson": true}));
    let out = run_cli(
        &[
            "--v2-selftest",
            "--config",
            cfg_b.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stderr = stderr_of(&out);
    assert!(out.status.success(), "stderr={stderr}");
    assert_no_secrets(&stderr);
    let logs = json_log_lines(&stderr);
    assert!(
        logs.iter().any(|l| l["phase"] == "start"),
        "config logJson not applied: {stderr}"
    );

    // 6c) 默认 key=value（logJson=false）
    let (cfg_c, db_c) = cfg("c", json!({"logJson": false}));
    let out = run_cli(
        &[
            "--v2-selftest",
            "--config",
            cfg_c.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stderr = stderr_of(&out);
    assert!(out.status.success(), "stderr={stderr}");
    assert!(
        stderr.contains("phase=start") && stderr.contains("ts="),
        "default log format changed: {stderr}"
    );
    assert!(
        json_log_lines(&stderr).is_empty(),
        "unexpected JSON lines in default mode: {stderr}"
    );

    for p in [cfg_a, cfg_b, cfg_c] {
        let _ = std::fs::remove_file(&p);
    }
    for db in [db_a, db_b, db_c] {
        cleanup(&db);
    }
    let _ = std::fs::remove_dir_all(&ws);
}

/// S7：`--v2-metrics` 输出 Prometheus 0.0.4 文本（含 8 个 runtime 指标），不泄露凭据。
#[test]
fn s7_metrics_text_contains_expected_metrics() {
    let db_path = temp_path("s7.sqlite");
    let ws = workspace("s7-ws");
    let cfg_path = temp_path("s7.json");
    write_config(
        &cfg_path,
        &config_json("http://127.0.0.1:9", &db_path, &ws, json!({})),
    );
    let now = now_secs();
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        db.upsert_bot(&bot_row("b1", Some(now + 300), None, true))
            .expect("bot b1");
        db.upsert_bot(&bot_row("b2", Some(now + 400), None, false))
            .expect("bot b2");
        let session = db.create_session("b1", now).expect("session");
        db.insert_message(&session, "user", "hi", None, None, None, now)
            .expect("msg");
        db.insert_outbox("ev-1", "turn.message", "b1", &session, &json!({}), now)
            .expect("outbox");
    }
    let out = run_cli(
        &[
            "--v2-metrics",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert!(
        out.status.success(),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    assert_no_secrets(&stdout);
    for name in [
        "autobot_v2_runtime_schema_version",
        "autobot_v2_runtime_bots",
        "autobot_v2_runtime_sessions",
        "autobot_v2_runtime_messages",
        "autobot_v2_runtime_outbox_messages",
        "autobot_v2_runtime_wake_runs",
        "autobot_v2_runtime_next_wake_timestamp_seconds",
        "autobot_v2_runtime_lock_present",
    ] {
        assert!(
            stdout.contains(&format!("# TYPE {name} gauge")),
            "missing metric {name}: {stdout}"
        );
    }
    assert!(
        stdout.contains("autobot_v2_runtime_schema_version 12"),
        "{stdout}"
    );
    assert!(
        stdout.contains("autobot_v2_runtime_bots{enabled=\"true\"} 1"),
        "{stdout}"
    );
    assert!(
        stdout.contains("autobot_v2_runtime_bots{enabled=\"false\"} 1"),
        "{stdout}"
    );
    assert!(stdout.contains("autobot_v2_runtime_sessions 1"), "{stdout}");
    assert!(stdout.contains("autobot_v2_runtime_messages 1"), "{stdout}");
    assert!(
        stdout.contains("autobot_v2_runtime_outbox_messages{status=\"pending\"} 1"),
        "{stdout}"
    );
    assert!(
        stdout.contains("autobot_v2_runtime_next_wake_timestamp_seconds "),
        "{stdout}"
    );

    // 库不存在时输出全 0 样本且退出 0（不建库）。
    let missing_db = temp_path("s7-missing.sqlite");
    let cfg2 = temp_path("s7-missing.json");
    write_config(
        &cfg2,
        &config_json("http://127.0.0.1:9", &missing_db, &ws, json!({})),
    );
    let out2 = run_cli(
        &["--v2-metrics", "--config", cfg2.to_string_lossy().as_ref()],
        &[],
    );
    let stdout2 = stdout_of(&out2);
    assert!(
        out2.status.success(),
        "stdout={stdout2} stderr={}",
        stderr_of(&out2)
    );
    assert!(
        stdout2.contains("autobot_v2_runtime_schema_version 0"),
        "{stdout2}"
    );
    assert!(!missing_db.exists(), "metrics must not create db");

    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_file(&cfg2);
    let _ = std::fs::remove_dir_all(&ws);
}

/// S8：`--v2-doctor` outboxBacklog 超过阈值（>100 pending）FAIL 且退出 1。
#[test]
fn s8_doctor_outbox_backlog_fails_above_threshold() {
    let db_path = temp_path("s8.sqlite");
    let ws = workspace("s8-ws");
    let cfg_path = temp_path("s8.json");
    write_config(
        &cfg_path,
        &config_json("http://127.0.0.1:9", &db_path, &ws, json!({})),
    );
    let now = now_secs();
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        db.upsert_bot(&bot_row("b1", Some(now + 300), None, true))
            .expect("bot b1");
        let session = db.create_session("b1", now).expect("session");
        for i in 0..101 {
            db.insert_outbox(
                &format!("ev-{i}"),
                "turn.message",
                "b1",
                &session,
                &json!({"i": i}),
                now,
            )
            .expect("insert outbox");
        }
    }
    let out = run_cli(
        &[
            "--v2-doctor",
            "--config",
            cfg_path.to_string_lossy().as_ref(),
        ],
        &[],
    );
    let stdout = stdout_of(&out);
    assert_eq!(out.status.code(), Some(1), "stdout={stdout}");
    assert!(stdout.contains("[FAIL] outboxBacklog"), "{stdout}");
    assert!(stdout.contains("pending=101"), "{stdout}");
    assert!(stdout.contains("[PASS] credentialExpiry"), "{stdout}");

    cleanup(&db_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}
