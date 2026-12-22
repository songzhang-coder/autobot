//! M2.1：本地配置/首次引导/daemon 锁/schema 迁移 集成测试（离线 mock）。
//!
//! 需要 `--features headless,v2-bot`；需要 `--features headless` 的兼容由 CI 另行覆盖。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::Path;
use std::process::{Command, Stdio};
use std::time::Duration;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::{Db, SCHEMA_SQL, SCHEMA_VERSION};
use autoai_runtime::v2bot::onboarding::sync_bots_from_config;
use autoai_runtime::v2bot::{now_secs, scheduler};

mod common;
use common::{cleanup, temp_path, workspace, MockLlm};

fn bin() -> &'static str {
    env!("CARGO_BIN_EXE_autoai-runtime")
}

/// C1：配置里的 `bots[]` + `wakeOnce=true` → 同步入库（source=local、排期）→ 跑一轮 → 清空排期。
#[test]
fn c1_config_driven_wake_once() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "配置驱动唤醒完成。"}}]
    })]);
    let db_path = temp_path("c1.sqlite");
    let ws = workspace("c1-ws");
    let root = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "tzOffsetMinutes": 480,
            "llm": {
                "baseUrl": mock.base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            },
            "bots": [{
                "botId": "bot-c1",
                "name": "C1 bot",
                "enabled": true,
                "model": "",
                "wakeText": "配置唤醒：检查待办",
                "wakeOnce": true,
                "wakeCron": []
            }]
        }
    });
    let cfg = V2BotConfig::from_value(&root, false)
        .expect("config parses")
        .expect("v2bot section present");
    assert_eq!(cfg.bots.len(), 1);
    assert_eq!(cfg.bots[0].bot_id, "bot-c1");
    assert_eq!(cfg.daemon.poll_sec, 15);

    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let sync = sync_bots_from_config(&db, &cfg, now, Some(Path::new("/tmp/c1-config.json")))
        .expect("sync bots");
    assert_eq!(sync.inserted, 1);
    let saved = db.get_bot("bot-c1").expect("get bot").expect("bot row");
    assert_eq!(saved.source, "local");
    assert!(saved.next_wake_at.is_some(), "wakeOnce should schedule now");
    assert_eq!(
        db.meta_value("config_file").expect("meta").as_deref(),
        Some("/tmp/c1-config.json")
    );

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.due, 1);
    assert_eq!(report.ran, 1);
    assert_eq!(mock.request_count(), 1);
    let after = db.get_bot("bot-c1").expect("get bot").expect("bot row");
    assert_eq!(after.next_wake_at, None, "one-shot wake clears schedule");
    let counts = db.counts().expect("counts");
    assert!(counts.messages >= 2, "{counts:?}");
    assert!(counts.outbox >= 3, "{counts:?}");

    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// C2：`--v2-init` 生成不含密钥的模板；`--v2-check-config` 可解析且不泄露 key；重复 init 无 --force 退出 2。
#[test]
fn c2_cli_init_and_check_config() {
    let cfg_path = temp_path("c2-init.json");
    let _ = std::fs::remove_file(&cfg_path);

    let init = Command::new(bin())
        .args(["--v2-init", "--config"])
        .arg(&cfg_path)
        .args(["--bot-id", "demo", "--model", "test-model"])
        .output()
        .expect("run v2-init");
    assert!(
        init.status.success(),
        "init failed: {}",
        String::from_utf8_lossy(&init.stderr)
    );
    let raw = std::fs::read_to_string(&cfg_path).expect("read template");
    let parsed: Value = serde_json::from_str(&raw).expect("template json");
    assert_eq!(parsed["v2bot"]["enabled"], true);
    assert_eq!(parsed["v2bot"]["bots"][0]["botId"], "demo");
    assert_eq!(parsed["v2bot"]["llm"]["model"], "test-model");
    assert_eq!(parsed["v2bot"]["context"]["maxChars"], 24000);
    assert_eq!(parsed["v2bot"]["memoryFile"], "MEMORY.md");
    assert!(
        parsed["v2bot"]["llm"].get("apiKey").is_none(),
        "template must not contain apiKey"
    );
    assert!(!raw.contains("sk-"), "template leaks a key");

    let check = Command::new(bin())
        .args(["--v2-check-config", "--config"])
        .arg(&cfg_path)
        .env("OPENAI_API_KEY", "super-secret-check-key")
        .output()
        .expect("run v2-check-config");
    let check_out = String::from_utf8_lossy(&check.stdout).to_string();
    let check_err = String::from_utf8_lossy(&check.stderr).to_string();
    assert!(
        check.status.success(),
        "check failed: stdout={check_out} stderr={check_err}"
    );
    assert!(
        check_out.contains("apiKey"),
        "summary should mention apiKey: {check_out}"
    );
    assert!(
        check_out.contains("context.maxChars=24000") && check_out.contains("memoryFile=MEMORY.md"),
        "summary should include context policy: {check_out}"
    );
    assert!(
        check_out.contains("mode=charBudget"),
        "template context should enable char budget mode: {check_out}"
    );
    assert!(
        !check_out.contains("super-secret-check-key")
            && !check_err.contains("super-secret-check-key"),
        "check output leaked key"
    );

    let again = Command::new(bin())
        .args(["--v2-init", "--config"])
        .arg(&cfg_path)
        .output()
        .expect("run v2-init again");
    assert_eq!(
        again.status.code(),
        Some(2),
        "existing config without --force should exit 2"
    );

    let forced = Command::new(bin())
        .args(["--v2-init", "--config"])
        .arg(&cfg_path)
        .arg("--force")
        .output()
        .expect("run v2-init --force");
    assert!(forced.status.success(), "--force should overwrite");

    let _ = std::fs::remove_file(&cfg_path);
}

/// C3：第二个 `--v2-daemon` 实例拿不到锁，退出码 2；第一个保持运行。
#[cfg(unix)]
#[test]
fn c3_daemon_second_instance_exits_2() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "unused"}}]
    })]);
    let ws = workspace("c3-ws");
    let db_path = temp_path("c3.sqlite");
    let cfg_path = temp_path("c3.json");
    let cfg = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "daemon": {"pollSec": 1},
            "llm": {
                "baseUrl": mock.base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            }
        }
    });
    std::fs::write(&cfg_path, cfg.to_string()).expect("write config");
    let lock_path = db_path.with_extension("lock");
    let _ = std::fs::remove_file(&lock_path);

    let mut first = Command::new(bin())
        .args(["--v2-daemon", "--config"])
        .arg(&cfg_path)
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .expect("spawn first daemon");
    let mut ready = false;
    for _ in 0..50 {
        if let Ok(Some(status)) = first.try_wait() {
            panic!("first daemon exited early: {status:?}");
        }
        if lock_path.exists() {
            ready = true;
            break;
        }
        std::thread::sleep(Duration::from_millis(100));
    }
    assert!(ready, "first daemon did not create lock file");

    let second = Command::new(bin())
        .args(["--v2-daemon", "--config"])
        .arg(&cfg_path)
        .output()
        .expect("run second daemon");
    assert_eq!(
        second.status.code(),
        Some(2),
        "second daemon stderr={}",
        String::from_utf8_lossy(&second.stderr)
    );
    assert!(
        first.try_wait().expect("try_wait").is_none(),
        "first daemon should still be running"
    );
    let _ = first.kill();
    let _ = first.wait();

    cleanup(&db_path);
    let _ = std::fs::remove_file(&lock_path);
    let _ = std::fs::remove_file(&cfg_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// C4：v1 库升级到当前 schema：数据保留，`bots.source` 默认 `local`，`user_version` 为最新。
#[test]
fn c4_migrates_v1_database_to_v2() {
    let db_path = temp_path("c4.sqlite");
    {
        let raw = rusqlite::Connection::open(&db_path).expect("open raw v1 db");
        raw.execute_batch(SCHEMA_SQL).expect("create v1 schema");
        raw.pragma_update(None, "user_version", 1)
            .expect("set user_version=1");
        raw.execute(
            "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at)
             VALUES ('legacy', 'old bot', 1, 'wake', '', NULL, '', 0, 1)",
            [],
        )
        .expect("insert legacy bot");
    }
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open and migrate");
    assert_eq!(SCHEMA_VERSION, 12);
    assert_eq!(db.schema_version().expect("schema version"), 12);
    let legacy = db.get_bot("legacy").expect("get bot").expect("legacy row");
    assert_eq!(legacy.name, "old bot");
    assert_eq!(legacy.source, "local");
    assert_eq!(legacy.sleep_until, None);
    assert_eq!(legacy.sleep_text, "");
    assert_eq!(legacy.next_retry_at, None);
    assert_eq!(legacy.retry_count, 0);
    assert_eq!(legacy.last_wake_at, None);
    drop(db);
    // 再次打开不应重复执行迁移。
    let again = Db::open(db_path.to_string_lossy().as_ref()).expect("reopen");
    assert_eq!(again.schema_version().expect("schema version"), 12);
    drop(again);
    cleanup(&db_path);
}

/// C5：配置校验：重复 botId、非法 cron、非法时区报错；Asia/Shanghai 别名合法。
#[test]
fn c5_config_validation_errors() {
    let base = |bots: Value| {
        json!({
            "v2bot": {
                "enabled": true,
                "workspaceRoot": "/tmp",
                "llm": {"baseUrl": "https://x/v1", "model": "m", "apiKey": "k"},
                "bots": bots
            }
        })
    };

    let dup = base(json!([
        {"botId": "same", "wakeText": "a"},
        {"botId": "same", "wakeText": "b"}
    ]));
    let err = V2BotConfig::from_value(&dup, false)
        .unwrap_err()
        .to_string();
    assert!(err.contains("duplicate") || err.contains("重复"), "{err}");

    let bad_expr = base(json!([
        {"botId": "b1", "wakeCron": [{"id": "bad", "expr": "not a cron"}]}
    ]));
    assert!(V2BotConfig::from_value(&bad_expr, false).is_err());

    let bad_tz = base(json!([
        {"botId": "b1", "wakeCron": [{"id": "x", "expr": "* * * * *", "tz": "Mars/Olympus"}]}
    ]));
    assert!(V2BotConfig::from_value(&bad_tz, false).is_err());

    let ok_alias = base(json!([
        {"botId": "b1", "wakeCron": [{"id": "m", "expr": "0 9 * * *", "tz": "Asia/Shanghai", "text": "早"}]}
    ]));
    let cfg = V2BotConfig::from_value(&ok_alias, false)
        .expect("alias accepted")
        .expect("section");
    assert_eq!(cfg.bots.len(), 1);
    assert_eq!(cfg.bots[0].wake_cron[0].tz, "Asia/Shanghai");
}
