//! R24：Windows 平台差异验收（跨平台锁 / 权限口径 / doctor 文本）。
//!
//! 需要 `--features headless,v2-bot`；`v2-node` 关闭时 mTLS 项打印 feature disabled，本文件不依赖它。
//! 平台条件断言：Unix 校验 0600（非 0600 拒绝）；Windows 无 0600 语义（ACL 控制，doctor 判 skipped 而非 FAIL）。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::Path;

use serde_json::json;

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::scheduler::LockGuard;
use autoai_runtime::v2bot::status::{self, DoctorReport, LOCK_RELEASE_NOTE, PLATFORM_PERM_NOTE};

mod common;
use common::{cleanup, temp_path, workspace};

/// W1：崩溃残留的 `.lock` 文件不阻塞启动（R24 的核心 Windows 修复；Unix 同样成立）。
#[test]
fn w1_leftover_lock_file_does_not_block_acquire() {
    let db_path = temp_path("w1.sqlite");
    let lock_path = db_path.with_extension("lock");
    std::fs::write(&lock_path, b"stale-from-previous-crash").expect("write stale lock");

    let first = LockGuard::acquire(db_path.to_string_lossy().as_ref())
        .expect("acquire over leftover lock file");
    assert!(first.path().exists());

    // 已有 guard 持锁时第二次必须失败，且错误文案给中文下一步（不是英文 "already holds"）。
    let second = LockGuard::acquire(db_path.to_string_lossy().as_ref());
    assert!(second.is_err(), "second acquire must fail while locked");
    let msg = second.err().unwrap().to_string();
    assert!(msg.contains("另一个 v2 daemon"), "msg={msg}");
    assert!(msg.contains(".lock"), "msg={msg}");

    drop(first);
    let third =
        LockGuard::acquire(db_path.to_string_lossy().as_ref()).expect("re-acquire after release");
    drop(third);

    let _ = std::fs::remove_file(&lock_path);
    cleanup(&db_path);
}

/// W2：node token 文件权限口径按平台分流。
#[cfg(unix)]
#[test]
fn w2_unix_token_file_requires_0600() {
    use std::os::unix::fs::PermissionsExt;

    let path = temp_path("w2-token-unix.txt");
    std::fs::write(&path, b"tok-abc\n").expect("write token");
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o644)).expect("chmod 0644");

    let cfg = token_cfg(&path);
    let err = cfg.node.read_token().expect_err("0644 must be rejected");
    assert!(err.contains("0600"), "err={err}");

    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600)).expect("chmod 0600");
    let token = cfg.node.read_token().expect("0600 accepted");
    assert_eq!(token.as_deref(), Some("tok-abc"));

    let _ = std::fs::remove_file(&path);
}

/// W2（Windows）：ACL 由系统控制，无 0600 语义 → 不因权限位拒绝读取。
#[cfg(windows)]
#[test]
fn w2_windows_token_file_skips_mode_check() {
    let path = temp_path("w2-token-windows.txt");
    std::fs::write(&path, b"tok-abc\n").expect("write token");

    let cfg = token_cfg(&path);
    let token = cfg
        .node
        .read_token()
        .expect("windows must not enforce 0600");
    assert_eq!(token.as_deref(), Some("tok-abc"));

    let _ = std::fs::remove_file(&path);
}

/// W3：doctor 的平台项不判 FAIL，并附带平台权限/锁释放说明。
#[test]
fn w3_doctor_reports_platform_notes_without_platform_failures() {
    let ws = workspace("w3-ws");
    let db_path = temp_path("w3.sqlite"); // 故意不建库：doctor 应判 "not initialized yet"（PASS）
    let cfg_path = temp_path("w3.json");
    let cfg_json = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "llm": {
                "baseUrl": "http://127.0.0.1:9",
                "apiKey": "",
                "model": "mock-model"
            }
        }
    });
    std::fs::write(&cfg_path, serde_json::to_string_pretty(&cfg_json).unwrap())
        .expect("write config");

    let report: DoctorReport = status::doctor(&cfg_path);
    let text = report.to_text();

    assert!(
        text.contains(PLATFORM_PERM_NOTE),
        "doctor text must state platform permission policy: {text}"
    );
    assert!(
        text.contains(LOCK_RELEASE_NOTE),
        "doctor text must state lock release policy: {text}"
    );
    // 平台相关项（workspace / lock）必须 PASS；Windows 上不得因缺少 0600 语义判 FAIL。
    for name in ["workspace", "lock"] {
        let check = report
            .checks
            .iter()
            .find(|c| c.name == name)
            .unwrap_or_else(|| panic!("doctor missing check {name}: {text}"));
        assert!(check.ok, "check {name} must pass on this platform: {text}");
    }

    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// W4：`--v2-status` 的 lockPresent 在残留锁文件存在时为 true（反映文件事实，不取锁）。
#[test]
fn w4_status_lock_present_reflects_file_only() {
    let ws = workspace("w4-ws");
    let db_path = temp_path("w4.sqlite"); // 不建库 → schemaVersion 0 路径
    let lock_path = db_path.with_extension("lock");
    std::fs::write(&lock_path, b"stale").expect("write lock file");
    let cfg = common::config("http://127.0.0.1:9", &db_path, &ws);

    let cfg_path = temp_path("w4.json");
    let report =
        status::collect_status(cfg_path.to_string_lossy().as_ref(), &cfg).expect("collect status");
    assert_eq!(report.schema_version, 0);
    assert!(
        report.lock_present,
        "lockPresent must reflect the .lock file"
    );

    let _ = std::fs::remove_file(&lock_path);
    let _ = std::fs::remove_dir_all(&ws);
}

fn token_cfg(path: &Path) -> V2BotConfig {
    let root = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": ":memory:",
            "workspaceRoot": "/tmp",
            "node": { "tokenFile": path.to_string_lossy() },
            "llm": { "baseUrl": "http://127.0.0.1:9", "apiKey": "k", "model": "m" }
        }
    });
    V2BotConfig::from_value(&root, false)
        .expect("config parses")
        .expect("v2bot section present")
}
