//! R6 / O3a 记忆存储层：schema v10 + FTS5 + 写/查/删 API + `--v2-memory` CLI。
//!
//! 覆盖：
//! - M1 三层（profile / projects / episodic）写入、读取、FTS5 虚表存在且可 MATCH；
//! - M2 同 `(bot, layer, key)` 覆盖语义（活记忆唯一；软删后同 key 新建保留历史）；
//! - M3 中英文检索（FTS trigram + LIKE 混合兜底）；
//! - M4 forget 软删除：检索 0 命中、导出不含、FTS 同步移除；
//! - M5 `PRAGMA integrity_check` = ok 与 WAL；
//! - M6 schema v9 → v10 迁移（旧数据完整可读写）+ 备份文件重放（回滚口径）；
//! - M7 CLI 端到端（add / list / search / forget / export + 中文错误 exit 2）；
//! - M8 只读子命令不建库（库不存在 → 空结果 exit 0）；
//! - M9 旧 schema（v9）库上的只读子命令给中文提示且不改库（exit 1）。
//!
//! 所有数据均为合成内容，不含任何真实凭据。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::{Path, PathBuf};
use std::process::Output;

use serde_json::Value;

use autoai_runtime::v2bot::db::{
    Db, MIGRATION_V2_SQL, MIGRATION_V3_SQL, MIGRATION_V4_SQL, MIGRATION_V5_SQL, MIGRATION_V6_SQL,
    MIGRATION_V7_SQL, MIGRATION_V8_SQL, MIGRATION_V9_SQL, SCHEMA_SQL, SCHEMA_VERSION,
};
use autoai_runtime::v2bot::memory::{self, MemoryFilter, NewMemory};

fn temp_path(name: &str) -> PathBuf {
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    std::env::temp_dir().join(format!("autobot-v2-memory-{name}-{nanos}"))
}

fn sample(bot: &str, layer: &str, key: &str, content: &str) -> NewMemory {
    NewMemory::new(bot, layer, key, content)
}

/// 造一个 schema v9 的库（含 bot/session/message 旧数据），供迁移与重放测试。
fn build_v9_db(path: &Path) {
    let conn = rusqlite::Connection::open(path).expect("open raw v9 db");
    conn.execute_batch(SCHEMA_SQL).expect("schema v1");
    for sql in [
        MIGRATION_V2_SQL,
        MIGRATION_V3_SQL,
        MIGRATION_V4_SQL,
        MIGRATION_V5_SQL,
        MIGRATION_V6_SQL,
        MIGRATION_V7_SQL,
        MIGRATION_V8_SQL,
        MIGRATION_V9_SQL,
    ] {
        conn.execute_batch(sql).expect("migration sql");
    }
    conn.execute_batch("PRAGMA user_version = 9;")
        .expect("user_version 9");
    conn.execute(
        "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at, source)
         VALUES ('bot-legacy', '旧 bot', 1, 'wake', '', 100, 'm', 4, 1700000000, 'local')",
        [],
    )
    .expect("insert bot");
    conn.execute(
        "INSERT INTO sessions (session_id, bot_id, title, kind, created_at, updated_at)
         VALUES ('s-legacy', 'bot-legacy', '旧会话', 'bot', 1700000000, 1700000001)",
        [],
    )
    .expect("insert session");
    conn.execute(
        "INSERT INTO messages (session_id, role, content, char_count, created_at)
         VALUES ('s-legacy', 'user', '迁移前的一条历史消息', 11, 1700000000)",
        [],
    )
    .expect("insert message");
}

fn config_json(db_path: &Path, ws: &Path) -> Value {
    serde_json::json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "llm": {
                "baseUrl": "http://127.0.0.1:9/v1",
                "apiKey": "test-key",
                "model": "mock-model"
            }
        }
    })
}

fn write_config(path: &Path, db_path: &Path, ws: &Path) {
    std::fs::write(
        path,
        serde_json::to_vec_pretty(&config_json(db_path, ws)).unwrap(),
    )
    .expect("write config");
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

// ---------------------------------------------------------------- M1

#[test]
fn m1_three_layers_write_read_and_fts_present() {
    let db = Db::open_in_memory().expect("open db");
    assert_eq!(SCHEMA_VERSION, 12);
    assert_eq!(db.schema_version().unwrap(), 12);

    let profile = memory::add(
        &db,
        &sample(
            "bot-a",
            "profile",
            "identity",
            "Alice，产品负责人，偏好简体中文与短句回复",
        ),
        1_000,
    )
    .expect("add profile");
    let project = memory::add(
        &db,
        &sample(
            "bot-a",
            "projects",
            "autobot-memory",
            "项目 autobot 长期记忆层用 sqlite fts5 实现",
        ),
        1_001,
    )
    .expect("add project");
    let episodic = memory::add(
        &db,
        &sample(
            "bot-a",
            "episodic",
            "",
            "2026-12-22 结论：先发布 alpha，再补中文分词",
        ),
        1_002,
    )
    .expect("add episodic");

    assert_eq!(profile.layer, "profile");
    assert_eq!(profile.key, "identity");
    assert_eq!(profile.created_at, 1_000);
    assert_eq!(profile.updated_at, 1_000);
    assert_eq!(profile.deleted_at, None);
    assert!(!profile.id.is_empty());
    assert_eq!(episodic.layer, "episodic");

    // 读取：按 id、按层、按 bot。
    let got = memory::get(&db, &project.id).expect("get").expect("some");
    assert_eq!(got.content, project.content);
    assert!(memory::get(&db, "mem-missing")
        .expect("get missing")
        .is_none());

    let only_profile = memory::list(&db, &MemoryFilter::layer("profile"), 50).expect("list layer");
    assert_eq!(only_profile.len(), 1);
    assert_eq!(only_profile[0].id, profile.id);

    let all = memory::list(&db, &MemoryFilter::default(), 50).expect("list all");
    assert_eq!(all.len(), 3);
    // updated_at DESC：最新在前。
    assert_eq!(all[0].id, episodic.id);

    let other_bot = memory::list(&db, &MemoryFilter::bot("bot-b"), 50).expect("list bot");
    assert!(other_bot.is_empty());

    // FTS5：虚表存在、行数一致、MATCH 可查、integrity ok。
    let diag = memory::diagnose(&db).expect("diagnose");
    assert!(diag.fts_present, "memories_fts 虚表缺失");
    assert_eq!(diag.fts_rows, 3);
    assert_eq!(diag.live_rows, 3);
    assert_eq!(diag.deleted_rows, 0);
    assert!(
        diag.integrity_ok,
        "integrity_check: {}",
        diag.integrity_message
    );
    assert_eq!(diag.integrity_message, "ok");

    let ids = memory::fts_match_ids(&db, "sqlite").expect("fts match");
    assert_eq!(ids, vec![project.id.clone()]);
    assert!(memory::fts_match_ids(&db, "nosuchterm")
        .expect("fts miss")
        .is_empty());

    // 层名规范化（中文错误）。
    assert_eq!(memory::normalize_layer("PROFILE").unwrap(), "profile");
    let err = memory::normalize_layer("facts").unwrap_err().to_string();
    assert!(err.contains("profile"), "{err}");
    assert!(err.contains("episodic"), "{err}");
}

// ---------------------------------------------------------------- M2

#[test]
fn m2_upsert_keeps_single_live_row_per_key() {
    let db = Db::open_in_memory().expect("open db");
    let first = memory::add(&db, &sample("bot-a", "profile", "timezone", "UTC"), 10).expect("add");
    let second = memory::add(
        &db,
        &sample("bot-a", "profile", "timezone", "Asia/Shanghai"),
        20,
    )
    .expect("upsert");
    assert_eq!(first.id, second.id, "同 key 应覆盖同一条活记忆");
    assert_eq!(second.content, "Asia/Shanghai");
    assert_eq!(second.created_at, 10);
    assert_eq!(second.updated_at, 20);

    let rows = memory::list(&db, &MemoryFilter::default(), 50).expect("list");
    assert_eq!(rows.len(), 1);
    assert_eq!(memory::diagnose(&db).unwrap().fts_rows, 1);

    // 软删后同 key 再写：新建一条（保留历史），活记忆仍唯一。
    assert!(memory::forget(&db, &first.id, 30).expect("forget"));
    let third =
        memory::add(&db, &sample("bot-a", "profile", "timezone", "UTC+8"), 40).expect("add");
    assert_ne!(third.id, first.id);
    let rows = memory::list(&db, &MemoryFilter::default(), 50).expect("list");
    assert_eq!(rows.len(), 1);
    assert_eq!(rows[0].id, third.id);
    let diag = memory::diagnose(&db).expect("diagnose");
    assert_eq!(diag.live_rows, 1);
    assert_eq!(diag.deleted_rows, 1);
    assert_eq!(diag.fts_rows, 1, "软删的行不应留在 FTS 索引里");

    // 空内容/非法层/空 bot 拒绝（中文错误）。
    let bad = memory::add(&db, &sample("bot-a", "profile", "k", "  "), 50);
    assert!(bad.is_err());
    let bad_layer = memory::add(&db, &sample("bot-a", "facts", "k", "x"), 50);
    assert!(bad_layer.is_err());
    let no_bot = memory::add(&db, &sample("", "profile", "k", "x"), 50);
    assert!(no_bot.is_err());
}

// ---------------------------------------------------------------- M3

#[test]
fn m3_search_covers_latin_and_chinese_substrings() {
    let db = Db::open_in_memory().expect("open db");
    let a = memory::add(
        &db,
        &sample(
            "bot-a",
            "projects",
            "memory",
            "长期记忆存储层用 kubernetes 部署，检索走 fts5 虚表",
        ),
        100,
    )
    .expect("add a");
    let b = memory::add(
        &db,
        &sample(
            "bot-a",
            "episodic",
            "",
            "项目代号 银河二号，先做中文检索再补分词",
        ),
        200,
    )
    .expect("add b");
    let c = memory::add(
        &db,
        &sample(
            "bot-b",
            "profile",
            "identity",
            "Bob 只关心 go 与 rust 的构建速度",
        ),
        300,
    )
    .expect("add c");

    // 英文子串（trigram 支持词内子串）。
    let hits = memory::search(&db, &MemoryFilter::default(), "kube", 20).expect("search kube");
    assert_eq!(hits.len(), 1);
    assert_eq!(hits[0].id, a.id);

    // 两字中文（trigram 不命中，走 LIKE 兜底）。
    let hits = memory::search(&db, &MemoryFilter::default(), "记忆", 20).expect("search 记忆");
    assert_eq!(hits.len(), 1);
    assert_eq!(hits[0].id, a.id);

    // 四字中文（>=3 字符，trigram 与 LIKE 都能命中，去重后仍只有一条）。
    let hits =
        memory::search(&db, &MemoryFilter::default(), "银河二号", 20).expect("search 银河二号");
    assert_eq!(hits.len(), 1);
    assert_eq!(hits[0].id, b.id);

    // "中文检索" 与 key 命中。
    let hits =
        memory::search(&db, &MemoryFilter::default(), "中文检索", 20).expect("search 中文检索");
    assert_eq!(hits.len(), 1);
    assert_eq!(hits[0].id, b.id);
    let hits = memory::search(&db, &MemoryFilter::default(), "identity", 20).expect("search key");
    assert_eq!(hits.len(), 1);
    assert_eq!(hits[0].id, c.id);

    // bot 过滤生效。
    let hits = memory::search(&db, &MemoryFilter::bot("bot-a"), "rust", 20).expect("search rust");
    assert!(hits.is_empty(), "bot-a 不应命中 bot-b 的记忆");

    // 无命中 / LIKE 特殊字符不报错也不越权命中。
    assert!(
        memory::search(&db, &MemoryFilter::default(), "完全不存在", 20)
            .expect("miss")
            .is_empty()
    );
    assert!(memory::search(&db, &MemoryFilter::default(), "%", 20)
        .expect("percent")
        .is_empty());
    assert!(memory::search(&db, &MemoryFilter::default(), "  ", 20).is_err());

    // 片段：命中词前后截取，含省略号。
    let snip = memory::snippet(&a.content, "kubernetes", 12);
    assert!(snip.contains("kubernetes"), "{snip}");
    assert!(snip.contains('…'), "{snip}");
}

// ---------------------------------------------------------------- M4

#[test]
fn m4_forget_removes_from_search_and_export() {
    let db = Db::open_in_memory().expect("open db");
    let keep = memory::add(
        &db,
        &sample("bot-a", "profile", "identity", "Alice 负责发布"),
        100,
    )
    .expect("add keep");
    let gone = memory::add(
        &db,
        &sample(
            "bot-a",
            "episodic",
            "",
            "临时结论：合成数据 memory-forget-marker 需要忘记",
        ),
        110,
    )
    .expect("add gone");

    assert_eq!(
        memory::search(&db, &MemoryFilter::default(), "memory-forget-marker", 10)
            .expect("search before")
            .len(),
        1
    );

    assert!(memory::forget(&db, &gone.id, 120).expect("forget"));
    assert!(!memory::forget(&db, &gone.id, 130).expect("forget twice"));
    assert!(!memory::forget(&db, "mem-missing", 130).expect("forget missing"));

    assert!(memory::get(&db, &gone.id).expect("get").is_none());
    assert!(
        memory::search(&db, &MemoryFilter::default(), "memory-forget-marker", 10)
            .expect("search after")
            .is_empty()
    );
    let exported = memory::export(&db, &MemoryFilter::default()).expect("export");
    assert_eq!(exported.len(), 1);
    assert_eq!(exported[0].id, keep.id);
    let exported_json: Vec<Value> = exported.iter().map(|r| r.to_json()).collect();
    assert!(
        !serde_json::to_string(&exported_json)
            .unwrap()
            .contains("memory-forget-marker"),
        "导出内容不应包含已忘记的记忆"
    );

    let diag = memory::diagnose(&db).expect("diagnose");
    assert_eq!(diag.live_rows, 1);
    assert_eq!(diag.deleted_rows, 1);
    assert_eq!(diag.fts_rows, 1);
    assert!(diag.integrity_ok);

    // 按 key 忘记（多行匹配时返回影响行数）。
    memory::add(&db, &sample("bot-a", "projects", "p1", "项目一"), 200).expect("add p1");
    let n = memory::forget_by_key(&db, "bot-a", "projects", "p1", 210).expect("forget by key");
    assert_eq!(n, 1);
    assert_eq!(
        memory::forget_by_key(&db, "bot-a", "projects", "p1", 220).unwrap(),
        0
    );
}

// ---------------------------------------------------------------- M5

#[test]
fn m5_integrity_check_and_wal_on_file_db() {
    let path = temp_path("integrity.sqlite");
    let path_str = path.to_string_lossy().to_string();
    {
        let db = Db::open(&path_str).expect("open file db");
        assert_eq!(db.journal_mode().unwrap().to_lowercase(), "wal");
        for (i, layer) in ["profile", "projects", "episodic"].iter().enumerate() {
            memory::add(
                &db,
                &sample("bot-a", layer, &format!("k{i}"), "合成内容 integrity 检查"),
                1_000 + i as i64,
            )
            .expect("add");
        }
        let diag = memory::diagnose(&db).expect("diagnose");
        assert!(diag.integrity_ok, "{}", diag.integrity_message);
        assert!(diag.fts_present);
        assert_eq!(diag.fts_rows, 3);
    }
    let reopened = Db::open(&path_str).expect("reopen");
    assert_eq!(reopened.schema_version().unwrap(), 12);
    assert!(memory::diagnose(&reopened).unwrap().integrity_ok);
    drop(reopened);
    let _ = std::fs::remove_file(&path);
}

// ---------------------------------------------------------------- M6

#[test]
fn m6_schema_v9_migrates_to_v10_and_backup_replay_keeps_data() {
    let path = temp_path("migrate-v9-v10.sqlite");
    build_v9_db(&path);
    // 迁移前备份（回滚口径：保留 v9 文件；需要回滚就把它换回来重放迁移）。
    let backup = temp_path("migrate-v9-v10.backup.sqlite");
    std::fs::copy(&path, &backup).expect("backup v9 db");

    let path_str = path.to_string_lossy().to_string();
    {
        let db = Db::open(&path_str).expect("open & migrate");
        assert_eq!(db.schema_version().unwrap(), 12);
        // 旧数据完整可读。
        let bot = db.get_bot("bot-legacy").expect("get bot").expect("bot row");
        assert_eq!(bot.name, "旧 bot");
        assert_eq!(bot.config_version, 4);
        let sessions = db.list_sessions(None, 10).expect("sessions");
        assert_eq!(sessions.len(), 1);
        assert_eq!(sessions[0].title, "旧会话");
        assert_eq!(sessions[0].message_count, 1);
        // 新表可读写，且旧数据不因迁移丢失。
        let row = memory::add(
            &db,
            &sample("bot-legacy", "projects", "migration", "迁移后写入的记忆"),
            1_700_000_100,
        )
        .expect("add after migrate");
        assert_eq!(
            memory::search(&db, &MemoryFilter::bot("bot-legacy"), "迁移后写入", 10)
                .expect("search")
                .len(),
            1
        );
        assert_eq!(
            memory::get(&db, &row.id).unwrap().unwrap().layer,
            "projects"
        );
        assert!(memory::diagnose(&db).unwrap().integrity_ok);
    }

    // 回滚 + 重放：用迁移前备份文件再走一次迁移，旧数据仍在、记忆为空。
    let replay = temp_path("migrate-v9-v10.replay.sqlite");
    std::fs::copy(&backup, &replay).expect("restore backup");
    let replay_str = replay.to_string_lossy().to_string();
    {
        let db = Db::open(&replay_str).expect("reopen backup");
        assert_eq!(db.schema_version().unwrap(), 12);
        assert_eq!(db.get_bot("bot-legacy").unwrap().unwrap().name, "旧 bot");
        assert_eq!(db.list_sessions(None, 10).unwrap().len(), 1);
        assert!(memory::list(&db, &MemoryFilter::default(), 10)
            .unwrap()
            .is_empty());
        let diag = memory::diagnose(&db).expect("diagnose");
        assert!(diag.integrity_ok);
        assert_eq!(diag.fts_rows, 0);
    }
    for p in [&path, &backup, &replay] {
        let _ = std::fs::remove_file(p);
    }
}

// ---------------------------------------------------------------- M7

#[test]
fn m7_cli_roundtrip_list_search_forget_export() {
    let db_path = temp_path("cli.sqlite");
    let ws = temp_path("cli-ws");
    std::fs::create_dir_all(&ws).unwrap();
    let cfg = temp_path("cli-config.json");
    write_config(&cfg, &db_path, &ws);
    let cfg_s = cfg.to_string_lossy().to_string();
    let db_s = db_path.to_string_lossy().to_string();

    let add = |layer: &str, key: &str, content: &str| {
        let out = run_cli(&[
            "--v2-memory",
            "add",
            "--layer",
            layer,
            "--key",
            key,
            "--content",
            content,
            "--bot",
            "bot-cli",
            "--source",
            "cli",
            "--provenance",
            "r6-evidence",
            "--config",
            &cfg_s,
        ]);
        assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
        stdout_of(&out)
    };

    let out_profile = add("profile", "identity", "Alice 负责合成数据验收");
    assert!(out_profile.contains("added"), "{out_profile}");
    assert!(out_profile.contains("layer=profile"), "{out_profile}");
    add(
        "projects",
        "autobot-memory",
        "项目 autobot 用 sqlite fts5 做长期记忆",
    );
    add("episodic", "", "结论：先做存储层，注入预算留到下一批");

    // list --json
    let out = run_cli(&["--v2-memory", "list", "--json", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    let rows: Vec<Value> = serde_json::from_str(&stdout_of(&out)).expect("list json");
    assert_eq!(rows.len(), 3);
    assert_eq!(rows[0]["botId"], "bot-cli");
    let profile_id = rows
        .iter()
        .find(|r| r["layer"] == "profile")
        .and_then(|r| r["id"].as_str())
        .expect("profile id")
        .to_string();

    // list --layer
    let out = run_cli(&[
        "--v2-memory",
        "list",
        "--layer",
        "episodic",
        "--config",
        &cfg_s,
    ]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    assert!(
        stdout_of(&out).contains("memories: 1"),
        "{}",
        stdout_of(&out)
    );

    // search 两字中文
    let out = run_cli(&[
        "--v2-memory",
        "search",
        "记忆",
        "--json",
        "--config",
        &cfg_s,
    ]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    let hits: Vec<Value> = serde_json::from_str(&stdout_of(&out)).expect("search json");
    assert_eq!(hits.len(), 1);
    assert_eq!(hits[0]["layer"], "projects");

    // forget → search 0 / export 不含
    let out = run_cli(&["--v2-memory", "forget", &profile_id, "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    assert!(stdout_of(&out).contains("forgotten"), "{}", stdout_of(&out));

    let out = run_cli(&["--v2-memory", "search", "Alice", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0));
    assert!(
        stdout_of(&out).contains("matches: 0"),
        "{}",
        stdout_of(&out)
    );

    let out = run_cli(&["--v2-memory", "export", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    let jsonl = stdout_of(&out);
    assert_eq!(jsonl.lines().filter(|l| !l.trim().is_empty()).count(), 2);
    assert!(
        !jsonl.contains("Alice"),
        "导出不应包含已忘记的记忆: {jsonl}"
    );
    assert!(jsonl.contains("autobot-memory"));

    let out = run_cli(&["--v2-memory", "export", "--json", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0));
    let arr: Vec<Value> = serde_json::from_str(&stdout_of(&out)).expect("export json");
    assert_eq!(arr.len(), 2);

    // 中文错误：非法层 / 缺动作 / 缺内容 → exit 2
    let out = run_cli(&[
        "--v2-memory",
        "add",
        "--layer",
        "facts",
        "--content",
        "x",
        "--config",
        &cfg_s,
    ]);
    assert_eq!(out.status.code(), Some(2), "stderr={}", stderr_of(&out));
    assert!(stderr_of(&out).contains("层"), "{}", stderr_of(&out));

    let out = run_cli(&["--v2-memory", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(2), "stderr={}", stderr_of(&out));
    assert!(stderr_of(&out).contains("list"), "{}", stderr_of(&out));

    let out = run_cli(&[
        "--v2-memory",
        "add",
        "--layer",
        "profile",
        "--config",
        &cfg_s,
    ]);
    assert_eq!(out.status.code(), Some(2), "stderr={}", stderr_of(&out));
    assert!(stderr_of(&out).contains("content"), "{}", stderr_of(&out));

    // forget 不存在 → exit 1 中文
    let out = run_cli(&["--v2-memory", "forget", "mem-missing", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(1), "stderr={}", stderr_of(&out));
    assert!(stderr_of(&out).contains("未找到"), "{}", stderr_of(&out));

    // 配置缺失 → exit 2 中文
    let out = run_cli(&[
        "--v2-memory",
        "list",
        "--config",
        &temp_path("no-such.json").to_string_lossy(),
    ]);
    assert_eq!(out.status.code(), Some(2), "stderr={}", stderr_of(&out));
    assert!(stderr_of(&out).contains("v2bot"), "{}", stderr_of(&out));

    // 清理：库文件与配置都在临时目录，删除后不留证据文件。
    assert!(Path::new(&db_s).exists());
    for p in [&db_path, &cfg] {
        let _ = std::fs::remove_file(p);
    }
    let _ = std::fs::remove_dir_all(&ws);
}

// ---------------------------------------------------------------- M8

#[test]
fn m8_readonly_subcommands_do_not_create_db() {
    let db_path = temp_path("readonly-absent.sqlite");
    let ws = temp_path("readonly-ws");
    std::fs::create_dir_all(&ws).unwrap();
    let cfg = temp_path("readonly-config.json");
    write_config(&cfg, &db_path, &ws);
    let cfg_s = cfg.to_string_lossy().to_string();

    for action in ["list", "export"] {
        let out = run_cli(&["--v2-memory", action, "--config", &cfg_s]);
        assert_eq!(
            out.status.code(),
            Some(0),
            "{action} stderr={}",
            stderr_of(&out)
        );
        assert!(!db_path.exists(), "{action} 不应建库");
    }
    let out = run_cli(&["--v2-memory", "list", "--config", &cfg_s]);
    assert!(
        stdout_of(&out).contains("memories: 0"),
        "{}",
        stdout_of(&out)
    );

    let out = run_cli(&["--v2-memory", "search", "记忆", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    assert!(
        stdout_of(&out).contains("matches: 0"),
        "{}",
        stdout_of(&out)
    );
    assert!(!db_path.exists(), "search 不应建库");

    let out = run_cli(&["--v2-memory", "export", "--json", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(0));
    let arr: Vec<Value> = serde_json::from_str(&stdout_of(&out)).expect("empty export json");
    assert!(arr.is_empty());
    assert!(!db_path.exists());

    for p in [&cfg] {
        let _ = std::fs::remove_file(p);
    }
    let _ = std::fs::remove_dir_all(&ws);
}

// ---------------------------------------------------------------- M9

#[test]
fn m9_readonly_subcommand_on_v9_db_hints_migration_and_keeps_schema() {
    let db_path = temp_path("old-schema.sqlite");
    build_v9_db(&db_path);
    let ws = temp_path("old-schema-ws");
    std::fs::create_dir_all(&ws).unwrap();
    let cfg = temp_path("old-schema-config.json");
    write_config(&cfg, &db_path, &ws);
    let cfg_s = cfg.to_string_lossy().to_string();
    let db_s = db_path.to_string_lossy().to_string();

    let out = run_cli(&["--v2-memory", "list", "--config", &cfg_s]);
    assert_eq!(out.status.code(), Some(1), "stderr={}", stderr_of(&out));
    let err = stderr_of(&out);
    assert!(err.contains("schema"), "{err}");
    assert!(err.contains("9") && err.contains("12"), "{err}");

    // 只读子命令不应把库迁移到当前版本（v12）。
    let conn = rusqlite::Connection::open(&db_s).expect("raw reopen");
    let ver: i64 = conn
        .query_row("PRAGMA user_version", [], |r| r.get(0))
        .expect("user_version");
    assert_eq!(ver, 9, "只读子命令不应改写 schema 版本");
    drop(conn);

    // 写子命令会迁移：add 之后版本变 12 且旧数据仍在。
    let out = run_cli(&[
        "--v2-memory",
        "add",
        "--layer",
        "profile",
        "--key",
        "identity",
        "--content",
        "迁移后写入",
        "--bot",
        "bot-legacy",
        "--config",
        &cfg_s,
    ]);
    assert_eq!(out.status.code(), Some(0), "stderr={}", stderr_of(&out));
    let db = Db::open(&db_s).expect("open migrated");
    assert_eq!(db.schema_version().unwrap(), 12);
    assert_eq!(db.get_bot("bot-legacy").unwrap().unwrap().name, "旧 bot");
    assert_eq!(
        memory::list(&db, &MemoryFilter::default(), 10)
            .unwrap()
            .len(),
        1
    );
    drop(db);

    for p in [&db_path, &cfg] {
        let _ = std::fs::remove_file(p);
    }
    let _ = std::fs::remove_dir_all(&ws);
}
