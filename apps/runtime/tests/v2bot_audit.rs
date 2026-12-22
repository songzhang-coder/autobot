//! v2bot R3 / O5a：`--v2-security-audit` 分级安全检查集成测试（A1–A6，全部离线）。
//!
//! 需要 `--features headless,v2-bot`；headless-only 兼容由 bin 单测承担。
//! 每个用例只写临时目录，不连接网关/模型/数据库，且断言审计本身不创建 DB 或锁文件。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::{Path, PathBuf};
use std::process::Output;

use serde_json::{json, Value};

mod common;
use common::{temp_path, workspace};

const AUDIT_IDS: [&str; 8] = [
    "tokenFilePermissions",
    "execEnabled",
    "permissionPolicy",
    "nodeChannel",
    "wsLocalLogin",
    "workspaceWriteScope",
    "execPathAllowlist",
    "execSandbox",
];

fn base_config(db_path: &Path, ws: &Path, extra: Value) -> Value {
    let mut v2 = json!({
        "enabled": true,
        "dbPath": db_path.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {
            "baseUrl": "http://127.0.0.1:9",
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

fn run_cli(args: &[&str], envs: &[(&str, &str)]) -> Output {
    let mut cmd = std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"));
    cmd.args(args);
    // 避免宿主/CI 环境污染审计结果；测试需要时再显式设置。
    for key in [
        "WS_LOCAL_LOGIN",
        "WS_V2_NODE",
        "AUTOBOT_NODE_TOKEN",
        "WS_V2_NODE_TLS_MODE",
        "WS_V2_NODE_TLS_CA_FILE",
        "WS_V2_NODE_TLS_CERT_FILE",
        "WS_V2_NODE_TLS_KEY_FILE",
    ] {
        cmd.env_remove(key);
    }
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

fn audit_args(cfg_path: &Path, json_out: bool) -> Vec<String> {
    let mut args = vec!["--v2-security-audit".to_string()];
    if json_out {
        args.push("--json".to_string());
    }
    args.push("--config".to_string());
    args.push(cfg_path.to_string_lossy().to_string());
    args
}

fn run_audit(cfg_path: &Path, json_out: bool, envs: &[(&str, &str)]) -> Output {
    let args = audit_args(cfg_path, json_out);
    let refs: Vec<&str> = args.iter().map(String::as_str).collect();
    run_cli(&refs, envs)
}

fn assert_no_secrets(text: &str) {
    for needle in ["test-key", "test-token-secret", "sk-", "Bearer", "enc:v1:"] {
        assert!(!text.contains(needle), "secret leaked ({needle}): {text}");
    }
}

fn json_checks(value: &Value) -> Vec<Value> {
    value
        .get("checks")
        .and_then(Value::as_array)
        .cloned()
        .expect("checks array")
}

#[cfg(unix)]
fn set_mode(path: &Path, mode: u32) {
    use std::os::unix::fs::PermissionsExt;
    std::fs::set_permissions(path, std::fs::Permissions::from_mode(mode)).expect("chmod");
}

#[cfg(unix)]
fn write_token_file(path: &Path, mode: u32) {
    std::fs::write(path, "test-token-secret\n").expect("write token file");
    set_mode(path, mode);
}

fn cleanup_all(paths: &[PathBuf]) {
    for p in paths {
        let _ = std::fs::remove_file(p);
    }
}

/// A1：全默认配置输出 ≥3 条可操作 WARN（无 FAIL，退出 0），只读不创建 DB/锁。
#[test]
fn a1_default_config_reports_actionable_warnings() {
    let ws = workspace("a1-ws");
    let db_path = temp_path("a1.sqlite");
    let cfg_path = temp_path("a1.json");
    write_config(&cfg_path, &base_config(&db_path, &ws, json!({})));

    let out = run_audit(&cfg_path, false, &[]);
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert_eq!(
        out.status.code(),
        Some(0),
        "exit={:?} stdout={stdout} stderr={stderr}",
        out.status
    );
    assert!(!stdout.contains("[FAIL]"), "unexpected FAIL: {stdout}");
    let warns = stdout.lines().filter(|l| l.starts_with("[WARN]")).count();
    assert!(warns >= 3, "expected >=3 WARN, got {warns}: {stdout}");
    for expected in [
        "[WARN] permissionPolicy",
        "[WARN] workspaceWriteScope",
        "[WARN] execPathAllowlist",
    ] {
        assert!(stdout.contains(expected), "missing {expected}: {stdout}");
    }
    assert!(stdout.contains("问题："), "{stdout}");
    assert!(stdout.contains("修法："), "{stdout}");
    assert!(
        stdout.contains("readonly") || stdout.contains("ask"),
        "{stdout}"
    );
    assert!(stdout.contains("allowWrite=false"), "{stdout}");
    assert!(stdout.contains("/usr/bin:/bin"), "{stdout}");
    assert_no_secrets(&stdout);
    assert_no_secrets(&stderr);
    assert!(!db_path.exists(), "audit must not create db");
    assert!(
        !db_path.with_extension("lock").exists(),
        "audit must not create lock file"
    );

    cleanup_all(&[cfg_path, db_path]);
    let _ = std::fs::remove_dir_all(&ws);
}

/// A2：`--json` 结构稳定（ok / summary / checks 固定键与顺序）。
#[test]
fn a2_json_structure_is_stable() {
    let ws = workspace("a2-ws");
    let db_path = temp_path("a2.sqlite");
    let cfg_path = temp_path("a2.json");
    write_config(&cfg_path, &base_config(&db_path, &ws, json!({})));

    let out = run_audit(&cfg_path, true, &[]);
    let stdout = stdout_of(&out);
    assert_eq!(out.status.code(), Some(0), "stdout={stdout}");
    let value: Value = serde_json::from_str(&stdout).expect("audit json");
    assert_eq!(value["ok"], json!(true));
    let summary = value["summary"].as_object().expect("summary");
    for key in ["pass", "warn", "fail", "total"] {
        assert!(
            summary.get(key).and_then(Value::as_u64).is_some(),
            "summary missing {key}: {value}"
        );
    }
    let checks = json_checks(&value);
    assert_eq!(checks.len(), AUDIT_IDS.len(), "{value}");
    let mut pass = 0_u64;
    let mut warn = 0_u64;
    let mut fail = 0_u64;
    for (idx, check) in checks.iter().enumerate() {
        let obj = check.as_object().expect("check object");
        for key in ["id", "title", "level", "detail", "problem", "fix"] {
            assert!(
                obj.get(key).and_then(Value::as_str).is_some(),
                "check {idx} missing string key {key}: {check}"
            );
        }
        assert_eq!(obj["id"], json!(AUDIT_IDS[idx]), "{check}");
        let level = obj["level"].as_str().expect("level");
        match level {
            "PASS" => pass += 1,
            "WARN" => warn += 1,
            "FAIL" => fail += 1,
            other => panic!("unexpected level {other}"),
        }
    }
    assert_eq!(summary["pass"], json!(pass));
    assert_eq!(summary["warn"], json!(warn));
    assert_eq!(summary["fail"], json!(fail));
    assert_eq!(summary["total"], json!(checks.len()));
    assert_eq!(warn, 3, "default config expected 3 WARN: {value}");
    assert_eq!(fail, 0);
    assert_no_secrets(&stdout);

    cleanup_all(&[cfg_path, db_path]);
    let _ = std::fs::remove_dir_all(&ws);
}

/// A3：权限过宽 token 文件 / allow 策略 / WS_LOCAL_LOGIN=1 → FAIL 且退出 1。
#[test]
fn a3_violations_fail_and_exit_nonzero() {
    let ws = workspace("a3-ws");
    let db_path = temp_path("a3.sqlite");
    let cfg_path = temp_path("a3.json");
    let token_path = temp_path("a3.token");
    #[cfg(unix)]
    write_token_file(&token_path, 0o644);
    #[cfg(not(unix))]
    let _ = std::fs::write(&token_path, "test-token-secret\n");

    let extra = json!({
        "node": {
            "tokenFile": token_path.to_string_lossy(),
            "permissionPolicy": "allow"
        },
        "tools": {
            "exec": {"enabled": true, "allow": ["echo", "ls"]}
        }
    });
    write_config(&cfg_path, &base_config(&db_path, &ws, extra));

    let envs = [("WS_LOCAL_LOGIN", "1")];
    let out = run_audit(&cfg_path, false, &envs);
    let stdout = stdout_of(&out);
    let stderr = stderr_of(&out);
    assert_eq!(
        out.status.code(),
        Some(1),
        "stdout={stdout} stderr={stderr}"
    );
    // R24：tokenFilePermissions 仅在 Unix 检查 0600；Windows 走 ACL，报 PASS + 非 Unix 提示。
    #[cfg(unix)]
    let token_expectation = "[FAIL] tokenFilePermissions";
    #[cfg(not(unix))]
    let token_expectation = "[PASS] tokenFilePermissions";
    for expected in [
        token_expectation,
        "[FAIL] permissionPolicy",
        "[FAIL] wsLocalLogin",
        "[WARN] execEnabled",
    ] {
        assert!(stdout.contains(expected), "missing {expected}: {stdout}");
    }
    #[cfg(unix)]
    assert!(stdout.contains("chmod 600"), "{stdout}");
    #[cfg(not(unix))]
    assert!(stdout.contains("非 Unix 平台跳过 mode 检查"), "{stdout}");
    assert_no_secrets(&stdout);
    assert_no_secrets(&stderr);

    let out_json = run_audit(&cfg_path, true, &envs);
    let stdout_json = stdout_of(&out_json);
    assert_eq!(out_json.status.code(), Some(1), "stdout={stdout_json}");
    let value: Value = serde_json::from_str(&stdout_json).expect("audit json");
    assert_eq!(value["ok"], json!(false));
    assert!(
        value["summary"]["fail"].as_u64().unwrap_or(0) >= 3,
        "{value}"
    );
    assert_no_secrets(&stdout_json);
    assert!(!db_path.exists(), "audit must not create db");

    cleanup_all(&[cfg_path, token_path, db_path]);
    let _ = std::fs::remove_dir_all(&ws);
}

/// A4：修好各项后降级为全 PASS（退出 0、无 WARN/FAIL）。
#[test]
fn a4_fixes_downgrade_to_pass() {
    let ws = workspace("a4-ws");
    let db_path = temp_path("a4.sqlite");
    let cfg_path = temp_path("a4.json");
    let token_path = temp_path("a4.token");
    #[cfg(unix)]
    write_token_file(&token_path, 0o600);
    #[cfg(not(unix))]
    let _ = std::fs::write(&token_path, "test-token-secret\n");

    let extra = json!({
        "node": {
            "tokenFile": token_path.to_string_lossy(),
            "permissionPolicy": "readonly"
        },
        "tools": {
            "allowWrite": false,
            "exec": {
                "enabled": false,
                "path": "/usr/bin:/bin"
            }
        }
    });
    write_config(&cfg_path, &base_config(&db_path, &ws, extra));

    let out = run_audit(&cfg_path, false, &[]);
    let stdout = stdout_of(&out);
    assert_eq!(out.status.code(), Some(0), "stdout={stdout}");
    assert!(!stdout.contains("[FAIL]"), "{stdout}");
    assert!(!stdout.contains("[WARN]"), "{stdout}");
    for id in AUDIT_IDS {
        assert!(
            stdout.contains(&format!("[PASS] {id}")),
            "missing PASS {id}: {stdout}"
        );
    }
    assert_no_secrets(&stdout);

    let out_json = run_audit(&cfg_path, true, &[]);
    let stdout_json = stdout_of(&out_json);
    assert_eq!(out_json.status.code(), Some(0), "stdout={stdout_json}");
    let value: Value = serde_json::from_str(&stdout_json).expect("audit json");
    assert_eq!(value["ok"], json!(true));
    assert_eq!(value["summary"]["fail"], json!(0));
    assert_eq!(value["summary"]["warn"], json!(0));
    assert_eq!(value["summary"]["pass"], json!(AUDIT_IDS.len()));
    assert_no_secrets(&stdout_json);

    // permissionPolicy=ask 同样是 PASS。
    let ask_cfg = temp_path("a4-ask.json");
    let ask_extra = json!({
        "node": {
            "tokenFile": token_path.to_string_lossy(),
            "permissionPolicy": "ask"
        },
        "tools": {
            "allowWrite": false,
            "exec": {"enabled": false, "path": "/usr/bin:/bin"}
        }
    });
    write_config(&ask_cfg, &base_config(&db_path, &ws, ask_extra));
    let out_ask = run_audit(&ask_cfg, false, &[]);
    let stdout_ask = stdout_of(&out_ask);
    assert_eq!(out_ask.status.code(), Some(0), "stdout={stdout_ask}");
    assert!(
        stdout_ask.contains("[PASS] permissionPolicy"),
        "{stdout_ask}"
    );
    assert!(!stdout_ask.contains("[WARN]"), "{stdout_ask}");

    cleanup_all(&[cfg_path, ask_cfg, token_path, db_path]);
    let _ = std::fs::remove_dir_all(&ws);
}

/// A5：WS_V2_NODE / mTLS 分级——明文 ws://+off → WARN；required 缺证书 → FAIL；WS_V2_NODE=0 不一致 → WARN。
#[test]
fn a5_node_channel_and_mtls_grades() {
    let ws = workspace("a5-ws");
    let db_path = temp_path("a5.sqlite");
    let cfg_warn = temp_path("a5-warn.json");
    let token_path = temp_path("a5.token");
    #[cfg(unix)]
    write_token_file(&token_path, 0o600);
    #[cfg(not(unix))]
    let _ = std::fs::write(&token_path, "test-token-secret\n");
    let node_on_plain = json!({
        "node": {
            "enabled": true,
            "url": "ws://127.0.0.1:19443",
            "tokenFile": token_path.to_string_lossy(),
            "tls": {"mode": "off"}
        }
    });
    write_config(
        &cfg_warn,
        &base_config(&db_path, &ws, node_on_plain.clone()),
    );
    let out = run_audit(&cfg_warn, false, &[]);
    let stdout = stdout_of(&out);
    assert_eq!(out.status.code(), Some(0), "stdout={stdout}");
    assert!(stdout.contains("[WARN] nodeChannel"), "{stdout}");
    assert!(!stdout.contains("[FAIL] nodeChannel"), "{stdout}");
    assert!(stdout.contains("wss://"), "{stdout}");
    assert!(stdout.contains("mTLS"), "{stdout}");

    // required 但缺 caFile/certFile/keyFile → FAIL，退出 1。
    let cfg_fail = temp_path("a5-fail.json");
    let node_required_missing = json!({
        "node": {
            "enabled": true,
            "url": "wss://127.0.0.1:19443",
            "tokenFile": token_path.to_string_lossy(),
            "tls": {"mode": "required"}
        }
    });
    write_config(
        &cfg_fail,
        &base_config(&db_path, &ws, node_required_missing),
    );
    let out_fail = run_audit(&cfg_fail, false, &[]);
    let stdout_fail = stdout_of(&out_fail);
    assert_eq!(out_fail.status.code(), Some(1), "stdout={stdout_fail}");
    assert!(stdout_fail.contains("[FAIL] nodeChannel"), "{stdout_fail}");
    assert!(stdout_fail.contains("caFile"), "{stdout_fail}");
    assert!(stdout_fail.contains("certFile"), "{stdout_fail}");
    assert!(stdout_fail.contains("keyFile"), "{stdout_fail}");

    // 网关 WS_V2_NODE=0 与 runtime node.enabled=true 不一致 → WARN。
    let cfg_mismatch = temp_path("a5-mismatch.json");
    write_config(&cfg_mismatch, &base_config(&db_path, &ws, node_on_plain));
    let out_mismatch = run_audit(&cfg_mismatch, false, &[("WS_V2_NODE", "0")]);
    let stdout_mismatch = stdout_of(&out_mismatch);
    assert_eq!(
        out_mismatch.status.code(),
        Some(0),
        "stdout={stdout_mismatch}"
    );
    assert!(
        stdout_mismatch.contains("[WARN] nodeChannel"),
        "{stdout_mismatch}"
    );
    assert!(stdout_mismatch.contains("WS_V2_NODE"), "{stdout_mismatch}");

    cleanup_all(&[cfg_warn, cfg_fail, cfg_mismatch, token_path, db_path]);
    let _ = std::fs::remove_dir_all(&ws);
}

/// A6：配置缺失/无 v2bot 段 → 中文 stderr + 退出码 2（与 FAIL=1 区分）。
#[test]
fn a6_config_errors_exit_2() {
    let missing = temp_path("a6-missing.json");
    let out = run_audit(&missing, false, &[]);
    let stderr = stderr_of(&out);
    assert_eq!(out.status.code(), Some(2), "stderr={stderr}");
    assert!(stderr.contains("--v2-security-audit"), "{stderr}");
    assert!(stderr.contains("配置"), "{stderr}");

    let empty = temp_path("a6-empty.json");
    write_config(&empty, &json!({"other": 1}));
    let out2 = run_audit(&empty, false, &[]);
    let stderr2 = stderr_of(&out2);
    assert_eq!(out2.status.code(), Some(2), "stderr={stderr2}");
    assert!(stderr2.contains("v2bot"), "{stderr2}");

    cleanup_all(&[missing, empty]);
}
