//! v2bot 用量统计/预算/CLI 集成测试（U1–U6）：全部离线，模型端点用进程内 TCP mock。
//!
//! 覆盖：usage 解析（缺字段容错）、schema v9→v11 迁移（含 R6 的 v10 记忆表）与 integrity_check、唤醒落库 tokens/估算费用、
//! 日/月/费用预算暂停与下一周期恢复、`--v2-usage` 的 JSON/文本/窗口/错误码/只读语义。
//!
//! 需要 `--features headless,v2-bot`；headless-only 兼容由 CI 的
//! `cargo test --features headless` 承担。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::path::Path;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::{
    Db, NewLlmUsage, MIGRATION_V2_SQL, MIGRATION_V3_SQL, MIGRATION_V4_SQL, MIGRATION_V5_SQL,
    MIGRATION_V6_SQL, MIGRATION_V7_SQL, MIGRATION_V8_SQL, MIGRATION_V9_SQL, SCHEMA_SQL,
    SCHEMA_VERSION,
};
use autoai_runtime::v2bot::llm::{parse_response, TokenUsage};
use autoai_runtime::v2bot::usage;
use autoai_runtime::v2bot::{now_secs, scheduler};

mod common;
use common::{cleanup, temp_path, workspace, MockLlm};

fn config_with(base_url: &str, db_path: &Path, ws: &Path, extra: Value) -> V2BotConfig {
    let mut v2 = json!({
        "enabled": true,
        "dbPath": db_path.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "tzOffsetMinutes": 0,
        "historyLimit": 40,
        "toolRounds": 2,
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
    let root = json!({ "v2bot": v2 });
    V2BotConfig::from_value(&root, false)
        .expect("config parses")
        .expect("v2bot section present")
}

fn run_cli(args: &[&str]) -> std::process::Output {
    std::process::Command::new(env!("CARGO_BIN_EXE_autoai-runtime"))
        .args(args)
        .output()
        .expect("run autoai-runtime")
}

fn stdout_of(out: &std::process::Output) -> String {
    String::from_utf8_lossy(&out.stdout).to_string()
}

fn stderr_of(out: &std::process::Output) -> String {
    String::from_utf8_lossy(&out.stderr).to_string()
}

fn usage_row(
    bot_id: &str,
    provider_id: &str,
    model: &str,
    in_tokens: i64,
    out_tokens: i64,
    cached_tokens: i64,
    est_cost_micro: Option<i64>,
    created_at: i64,
) -> NewLlmUsage {
    NewLlmUsage {
        bot_id: bot_id.into(),
        provider_id: provider_id.into(),
        model: model.into(),
        in_tokens,
        out_tokens,
        cached_tokens,
        est_cost_micro,
        created_at,
    }
}

fn create_v9_db(path: &Path) {
    let conn = rusqlite::Connection::open(path).expect("open raw v9 db");
    conn.execute_batch(SCHEMA_SQL).expect("v1 schema");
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
        conn.execute_batch(sql).expect("apply old migration");
    }
    conn.pragma_update(None, "user_version", 9)
        .expect("set user_version=9");
    conn.execute(
        "INSERT INTO bots (bot_id, name, enabled, wake_text, wake_cron, next_wake_at, model, config_version, updated_at)
         VALUES ('legacy', 'old bot', 1, 'wake', '', NULL, '', 0, 1)",
        [],
    )
    .expect("insert legacy bot");
}

/// U1：解析 `usage.prompt_tokens/completion_tokens/prompt_tokens_details.cached_tokens`；
/// 缺失 usage 记 None，字段缺失容错为 0。
#[test]
fn u1_parse_usage_variants() {
    let full = json!({
        "choices": [{"message": {"role": "assistant", "content": "ok"}}],
        "usage": {
            "prompt_tokens": 120,
            "completion_tokens": 30,
            "prompt_tokens_details": {"cached_tokens": 20}
        }
    });
    let resp = parse_response(&full).expect("parse full usage");
    assert_eq!(
        resp.usage,
        Some(TokenUsage {
            prompt_tokens: 120,
            completion_tokens: 30,
            cached_tokens: 20,
        })
    );

    let no_usage = json!({"choices": [{"message": {"content": "ok"}}]});
    let resp = parse_response(&no_usage).expect("parse without usage");
    assert_eq!(resp.usage, None);

    let partial = json!({
        "choices": [{"message": {"content": "ok"}}],
        "usage": {"prompt_tokens": 7}
    });
    let resp = parse_response(&partial).expect("parse partial usage");
    assert_eq!(
        resp.usage,
        Some(TokenUsage {
            prompt_tokens: 7,
            completion_tokens: 0,
            cached_tokens: 0,
        })
    );
}

/// U2：schema v9 旧库升级到当前版本：保留旧数据、新增 llm_usage 表与索引、integrity_check=ok、可写可读。
#[test]
fn u2_schema_v9_upgrade_creates_llm_usage_and_integrity() {
    assert_eq!(SCHEMA_VERSION, 11);
    let db_path = temp_path("u2.sqlite");
    create_v9_db(&db_path);
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open and migrate v9");
    assert_eq!(db.schema_version().expect("schema"), 11);
    assert_eq!(db.integrity_check().expect("integrity"), "ok");
    let legacy = db.get_bot("legacy").expect("get bot").expect("legacy kept");
    assert_eq!(legacy.name, "old bot");
    let raw = rusqlite::Connection::open(&db_path).expect("open raw inspect connection");
    let cols: Vec<String> = raw
        .prepare("SELECT name FROM pragma_table_info('llm_usage') ORDER BY cid")
        .expect("prepare cols")
        .query_map([], |r| r.get::<_, String>(0))
        .expect("query cols")
        .collect::<Result<Vec<_>, _>>()
        .expect("collect cols");
    assert_eq!(
        cols,
        vec![
            "id",
            "bot_id",
            "provider_id",
            "model",
            "in_tokens",
            "out_tokens",
            "cached_tokens",
            "est_cost_micro",
            "created_at"
        ]
    );
    let indexes: Vec<String> = raw
        .prepare("SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='llm_usage' ORDER BY name")
        .expect("prepare indexes")
        .query_map([], |r| r.get::<_, String>(0))
        .expect("query indexes")
        .collect::<Result<Vec<_>, _>>()
        .expect("collect indexes");
    for want in ["idx_llm_usage_bot_time", "idx_llm_usage_time"] {
        assert!(
            indexes.iter().any(|i| i == want),
            "missing index {want}: {indexes:?}"
        );
    }
    drop(raw);
    db.insert_llm_usage(&usage_row("legacy", "local", "m", 10, 5, 0, None, 100))
        .expect("insert usage");
    let totals = db.llm_usage_totals(None, None, 0, 1_000).expect("totals");
    assert_eq!(totals.rows, 1);
    assert_eq!(totals.in_tokens, 10);
    assert_eq!(totals.unpriced_rows, 1);
    assert_eq!(totals.est_cost_micro, None);
    drop(db);
    // 幂等：再次打开不重复迁移。
    let again = Db::open(db_path.to_string_lossy().as_ref()).expect("reopen");
    assert_eq!(again.schema_version().expect("schema"), 11);
    assert_eq!(again.integrity_check().expect("integrity"), "ok");
    drop(again);
    cleanup(&db_path);
}

/// U3：唤醒调用模型后按 usage 落 llm_usage；配置价格表时估算 est_cost_micro；
/// 响应缺 usage 不记行；有 usage 但未配置价格时 est_cost_micro 为 NULL。
#[test]
fn u3_wake_records_usage_with_and_without_pricing() {
    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "done"}}],
        "usage": {
            "prompt_tokens": 120,
            "completion_tokens": 30,
            "prompt_tokens_details": {"cached_tokens": 20}
        }
    })]);
    let db_path = temp_path("u3-priced.sqlite");
    let ws = workspace("u3-ws");
    let cfg = config_with(
        &mock.base_url,
        &db_path,
        &ws,
        json!({
            "pricing": {
                "mock-model": {"inPer1M": 2.0, "outPer1M": 8.0, "cachedPer1M": 1.0}
            }
        }),
    );
    let now = now_secs();
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&common::bot(Some(now), ""))
        .expect("upsert bot");
    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("run wake");
    assert_eq!(report.ran, 1);
    assert_eq!(report.paused, 0);
    assert_eq!(mock.request_count(), 1);
    // 非缓存输入 100×2 + 缓存 20×1 + 输出 30×8 = 460 micro-USD。
    let totals = db
        .llm_usage_totals(Some("bot-test"), None, 0, now + 1)
        .expect("totals");
    assert_eq!(
        (
            totals.rows,
            totals.in_tokens,
            totals.out_tokens,
            totals.cached_tokens
        ),
        (1, 120, 30, 20)
    );
    assert_eq!(totals.est_cost_micro, Some(460));
    assert_eq!(totals.unpriced_rows, 0);
    let rows = db
        .llm_usage_rows(Some("bot-test"), 0, now + 1)
        .expect("rows");
    assert_eq!(rows.len(), 1);
    assert_eq!(rows[0].bot_id, "bot-test");
    assert_eq!(rows[0].provider_id, "local");
    assert_eq!(rows[0].model, "mock-model");
    assert_eq!(rows[0].est_cost_micro, Some(460));
    drop(db);

    // 未配置价格：只记 token，est_cost_micro 为 NULL（输出标注未配置价格）。
    let mock2 = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "done"}}],
        "usage": {"prompt_tokens": 11, "completion_tokens": 4}
    })]);
    let db2_path = temp_path("u3-unpriced.sqlite");
    let cfg2 = config_with(&mock2.base_url, &db2_path, &ws, json!({}));
    let db2 = Db::open(db2_path.to_string_lossy().as_ref()).expect("open db2");
    db2.upsert_bot(&common::bot(Some(now), ""))
        .expect("upsert bot2");
    scheduler::run_due_wakes_once(&db2, &cfg2, now).expect("run wake2");
    let totals2 = db2
        .llm_usage_totals(Some("bot-test"), None, 0, now + 1)
        .expect("totals2");
    assert_eq!(totals2.rows, 1);
    assert_eq!(totals2.in_tokens, 11);
    assert_eq!(totals2.est_cost_micro, None);
    assert_eq!(totals2.unpriced_rows, 1);
    drop(db2);

    // 缺 usage：不记行。
    let mock3 = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "no usage"}}]
    })]);
    let db3_path = temp_path("u3-nousage.sqlite");
    let cfg3 = config_with(&mock3.base_url, &db3_path, &ws, json!({}));
    let db3 = Db::open(db3_path.to_string_lossy().as_ref()).expect("open db3");
    db3.upsert_bot(&common::bot(Some(now), ""))
        .expect("upsert bot3");
    scheduler::run_due_wakes_once(&db3, &cfg3, now).expect("run wake3");
    let totals3 = db3
        .llm_usage_totals(None, None, 0, now + 1)
        .expect("totals3");
    assert_eq!(totals3.rows, 0);
    drop(db3);

    cleanup(&db_path);
    cleanup(&db2_path);
    cleanup(&db3_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// U4：`budget` 缺省全 0（不限）、负数收敛 0、超大值 clamp；`pricing` 解析/缺失价格表为空。
#[test]
fn u4_config_budget_and_pricing_parse_and_clamps() {
    let db_path = temp_path("u4.sqlite");
    let ws = workspace("u4-ws");
    let base = config_with("http://127.0.0.1:9", &db_path, &ws, json!({}));
    assert_eq!(
        (
            base.budget.daily_tokens,
            base.budget.monthly_tokens,
            base.budget.daily_micros,
            base.budget.monthly_micros
        ),
        (0, 0, 0, 0)
    );
    assert!(base.pricing.is_empty());
    assert!(base.pricing.price_for("mock-model").is_none());

    let cfg = config_with(
        "http://127.0.0.1:9",
        &db_path,
        &ws,
        json!({
            "budget": {
                "dailyTokens": -5,
                "monthlyTokens": 9_999_999_999_999_999i64,
                "dailyMicros": 123,
                "monthlyMicros": 0
            },
            "pricing": {
                "m1": {"inPer1M": 1.5, "outPer1M": 6.0, "cachedPer1M": 0.15},
                "m2": {"inPer1M": 2.0, "outPer1M": 4.0}
            }
        }),
    );
    assert_eq!(cfg.budget.daily_tokens, 0);
    assert_eq!(cfg.budget.monthly_tokens, 1_000_000_000_000_000);
    assert_eq!(cfg.budget.daily_micros, 123);
    assert_eq!(cfg.budget.monthly_micros, 0);
    assert_eq!(cfg.pricing.models.len(), 2);
    let m1 = cfg.pricing.price_for("m1").expect("m1 price");
    assert_eq!(
        (m1.in_per_1m, m1.out_per_1m, m1.cached_per_1m),
        (1.5, 6.0, Some(0.15))
    );
    let m2 = cfg.pricing.price_for("m2").expect("m2 price");
    assert_eq!(m2.cached_per_1m, None);
    assert!(cfg.pricing.price_for("unknown").is_none());

    let empty_pricing = config_with("http://127.0.0.1:9", &db_path, &ws, json!({"pricing": {}}));
    assert!(empty_pricing.pricing.is_empty());

    let root_budget_array = json!({"v2bot": {
        "enabled": false, "workspaceRoot": "/tmp",
        "budget": []
    }});
    let err = V2BotConfig::from_value(&root_budget_array, false)
        .unwrap_err()
        .to_string();
    assert!(err.contains("budget"), "{err}");

    let root_pricing_array = json!({"v2bot": {
        "enabled": false, "workspaceRoot": "/tmp",
        "pricing": []
    }});
    let err = V2BotConfig::from_value(&root_pricing_array, false)
        .unwrap_err()
        .to_string();
    assert!(err.contains("pricing"), "{err}");

    let root_neg_price = json!({"v2bot": {
        "enabled": false, "workspaceRoot": "/tmp",
        "pricing": {"m": {"inPer1M": -1.0, "outPer1M": 2.0}}
    }});
    let err = V2BotConfig::from_value(&root_neg_price, false)
        .unwrap_err()
        .to_string();
    assert!(err.contains("inPer1M"), "{err}");

    let root_missing_out = json!({"v2bot": {
        "enabled": false, "workspaceRoot": "/tmp",
        "pricing": {"m": {"inPer1M": 1.0}}
    }});
    assert!(V2BotConfig::from_value(&root_missing_out, false).is_err());

    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// U5：每日 token 预算达到上限 → 唤醒暂停（不调模型）、wake_runs.last_error 写中文原因、
/// 计划推进到下一周期；跨日后恢复调用模型。
#[test]
fn u5_budget_pause_daily_and_recovery_next_period() {
    let base = 1_800_000_000i64; // 2027-01-15 08:00 UTC，tz=0
    let day = 86_400i64;
    let day_start = base - 28_800; // 00:00 UTC
    let now = base + 7_200; // 10:00 UTC，cron 0 9 * * * 下一次是次日 09:00
    let next_expected = day_start + day + 9 * 3_600;

    let mock = MockLlm::start(vec![json!({
        "choices": [{"message": {"role": "assistant", "content": "recovered"}}],
        "usage": {"prompt_tokens": 2, "completion_tokens": 1}
    })]);
    let db_path = temp_path("u5.sqlite");
    let ws = workspace("u5-ws");
    let cfg = config_with(
        &mock.base_url,
        &db_path,
        &ws,
        json!({"budget": {"dailyTokens": 100}}),
    );
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    db.upsert_bot(&common::bot(
        Some(now),
        r#"[{"id":"daily","expr":"0 9 * * *"}]"#,
    ))
    .expect("upsert bot");
    db.insert_llm_usage(&usage_row(
        "bot-test",
        "local",
        "mock-model",
        60,
        40,
        0,
        None,
        now,
    ))
    .expect("seed usage");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("tick paused");
    assert_eq!(report.due, 1);
    assert_eq!(report.paused, 1, "report={report:?}");
    assert_eq!(report.ran, 0);
    assert_eq!(mock.request_count(), 0, "模型不得被调用");
    let runs = db.list_wake_runs("bot-test").expect("wake runs");
    assert_eq!(runs.len(), 1);
    assert_eq!(runs[0].status, "paused");
    let err = runs[0].last_error.as_deref().unwrap_or("");
    assert!(
        err.contains("预算") && err.contains("每日") && err.contains("token"),
        "last_error 不是可读中文原因: {err}"
    );
    let saved = db.get_bot("bot-test").expect("bot").expect("row");
    assert_eq!(
        saved.next_wake_at,
        Some(next_expected),
        "计划推进到下一周期"
    );

    // 次日 09:00：旧用量不在当日窗口内 → 恢复调用模型。
    let day2 = next_expected + 60;
    let report2 = scheduler::run_due_wakes_once(&db, &cfg, day2).expect("tick next day");
    assert_eq!(report2.ran, 1, "report2={report2:?}");
    assert_eq!(report2.paused, 0);
    assert_eq!(mock.request_count(), 1, "跨周期后恢复调模型");
    let runs2 = db.list_wake_runs("bot-test").expect("wake runs 2");
    assert_eq!(runs2.len(), 2);
    let latest = runs2
        .iter()
        .find(|r| r.status == "ok")
        .expect("successful run after recovery");
    assert_eq!(latest.last_error, None);
    drop(db);
    cleanup(&db_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// U6：月度 token 预算与每日估算费用预算分别触发暂停，原因可读。
#[test]
fn u6_budget_pause_monthly_and_micros() {
    let base = 1_800_000_000i64; // 2027-01-15 08:00 UTC，tz=0

    // 月度 token：昨日（本月内）已用满 1000，今日无用量仍应暂停。
    let mock = MockLlm::start(vec![]);
    let db_path = temp_path("u6-monthly.sqlite");
    let ws = workspace("u6-ws");
    let cfg = config_with(
        &mock.base_url,
        &db_path,
        &ws,
        json!({"budget": {"monthlyTokens": 1000}}),
    );
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open monthly db");
    db.upsert_bot(&common::bot(Some(base), ""))
        .expect("upsert bot");
    db.insert_llm_usage(&usage_row(
        "bot-test",
        "local",
        "mock-model",
        600,
        400,
        0,
        None,
        base - 86_400,
    ))
    .expect("seed monthly");
    let report = scheduler::run_due_wakes_once(&db, &cfg, base).expect("monthly tick");
    assert_eq!(report.paused, 1);
    assert_eq!(mock.request_count(), 0);
    let run = db.latest_wake_runs(1).expect("latest")[0].clone();
    let err = run.last_error.as_deref().unwrap_or("");
    assert!(
        err.contains("预算") && err.contains("每月") && err.contains("token"),
        "月度原因: {err}"
    );
    drop(db);
    cleanup(&db_path);

    // 每日估算费用：今日已估 250 micro-USD，预算 200 → 暂停。
    let mock2 = MockLlm::start(vec![]);
    let db2_path = temp_path("u6-micros.sqlite");
    let cfg2 = config_with(
        &mock2.base_url,
        &db2_path,
        &ws,
        json!({"budget": {"dailyMicros": 200}}),
    );
    let db2 = Db::open(db2_path.to_string_lossy().as_ref()).expect("open micros db");
    db2.upsert_bot(&common::bot(Some(base), ""))
        .expect("upsert bot2");
    db2.insert_llm_usage(&usage_row(
        "bot-test",
        "local",
        "mock-model",
        100,
        10,
        0,
        Some(250),
        base,
    ))
    .expect("seed micros");
    let report2 = scheduler::run_due_wakes_once(&db2, &cfg2, base).expect("micros tick");
    assert_eq!(report2.paused, 1);
    assert_eq!(mock2.request_count(), 0);
    let run2 = db2.latest_wake_runs(1).expect("latest2")[0].clone();
    let err2 = run2.last_error.as_deref().unwrap_or("");
    assert!(
        err2.contains("预算") && err2.contains("每日") && err2.contains("费用"),
        "费用原因: {err2}"
    );
    drop(db2);
    cleanup(&db2_path);
    let _ = std::fs::remove_dir_all(&ws);
}

/// U7：`--v2-usage` JSON/文本/窗口（--day/--month/--bot）/只读/缺失库/旧库/非法参数中文 exit 2。
#[test]
fn u7_cli_usage_json_text_windows_and_errors() {
    let now = now_secs();
    let (month_start, _) = usage::month_bounds(now, 0);
    let yesterday = now - 86_400;
    let yest_in_month = yesterday >= month_start;

    let db_path = temp_path("u7.sqlite");
    let ws = workspace("u7-ws");
    let cfg_path = temp_path("u7.json");
    let cfg_value = json!({"v2bot": {
        "enabled": true,
        "dbPath": db_path.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "tzOffsetMinutes": 0,
        "llm": {"baseUrl": "http://127.0.0.1:9", "apiKey": "test-key", "model": "m1"},
        "budget": {"dailyTokens": 200, "monthlyTokens": 5000, "dailyMicros": 1000},
        "pricing": {
            "m1": {"inPer1M": 2.0, "outPer1M": 8.0, "cachedPer1M": 1.0},
            "m2": {"inPer1M": 1.0, "outPer1M": 2.0}
        }
    }});
    std::fs::write(&cfg_path, cfg_value.to_string()).expect("write cfg");
    {
        let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
        // 今日：bot-alpha m1 (460 micro) + bot-beta m2 (20 micro)。
        db.insert_llm_usage(&usage_row(
            "bot-alpha",
            "local",
            "m1",
            120,
            30,
            20,
            Some(460),
            now,
        ))
        .expect("row1");
        db.insert_llm_usage(&usage_row(
            "bot-beta",
            "local",
            "m2",
            10,
            5,
            0,
            Some(20),
            now,
        ))
        .expect("row2");
        // 昨日：bot-alpha m1（3000 micro）。
        db.insert_llm_usage(&usage_row(
            "bot-alpha",
            "local",
            "m1",
            1000,
            100,
            0,
            Some(3000),
            yesterday,
        ))
        .expect("row3");
    }
    let cfg_s = cfg_path.to_string_lossy().to_string();
    let db_s = db_path.to_string_lossy().to_string();

    // 默认窗口 = 当月。
    let out = run_cli(&["--v2-usage", "--json", "--config", &cfg_s]);
    assert!(out.status.success(), "stderr={}", stderr_of(&out));
    let report: Value = serde_json::from_str(stdout_of(&out).trim()).expect("usage json");
    assert_eq!(report["schemaVersion"], 11, "{report}");
    assert_eq!(report["dbPath"], db_s.as_str());
    assert_eq!(report["window"]["kind"], "month");
    assert_eq!(report["window"]["offset"], 0);
    assert!(report["window"]["label"].as_str().unwrap().len() >= 7);
    assert_eq!(report["pricing"]["configured"], true);
    assert!(report["pricing"]["unit"].as_str().unwrap().contains("1M"));
    let expect_rows = if yest_in_month { 3 } else { 2 };
    assert_eq!(report["totals"]["rows"], expect_rows, "{report}");
    if yest_in_month {
        assert_eq!(report["totals"]["inTokens"], 1130);
        assert_eq!(report["totals"]["outTokens"], 135);
        assert_eq!(report["totals"]["cachedTokens"], 20);
        assert_eq!(report["totals"]["totalTokens"], 1265);
        assert_eq!(report["totals"]["estCostMicro"], 3480);
    } else {
        assert_eq!(report["totals"]["inTokens"], 130);
        assert_eq!(report["totals"]["totalTokens"], 165);
        assert_eq!(report["totals"]["estCostMicro"], 480);
    }
    assert_eq!(report["totals"]["unpricedRows"], 0);
    let bots = report["byBot"].as_array().expect("byBot");
    assert_eq!(bots.len(), 2, "{bots:?}");
    let alpha = bots
        .iter()
        .find(|b| b["botId"] == "bot-alpha")
        .expect("bot-alpha");
    assert_eq!(alpha["budget"]["dailyTokens"], 200);
    assert_eq!(alpha["budget"]["todayTokens"], 150);
    assert_eq!(alpha["budget"]["dailyTokensPct"], 75.0);
    let month_tokens_alpha = if yest_in_month { 1250 } else { 150 };
    assert_eq!(alpha["budget"]["monthTokens"], month_tokens_alpha);
    assert_eq!(
        alpha["budget"]["monthlyTokensPct"],
        (month_tokens_alpha as f64 * 100.0 / 5000.0 * 10.0).round() / 10.0
    );
    assert_eq!(alpha["budget"]["dailyMicros"], 1000);
    assert_eq!(alpha["budget"]["todayMicros"], 460);
    assert_eq!(alpha["budget"]["dailyMicrosPct"], 46.0);
    assert_eq!(alpha["budget"]["monthlyMicros"], 0);
    assert!(alpha["budget"]["monthlyMicrosPct"].is_null());
    let models = report["byModel"].as_array().expect("byModel");
    assert_eq!(models.len(), 2);
    assert!(models.iter().any(|m| m["model"] == "m1"));
    assert!(models.iter().any(|m| m["model"] == "m2"));

    // --day 0 / --day 1 / --month 0 / --bot 过滤。
    let out_day0 = run_cli(&["--v2-usage", "--json", "--day", "0", "--config", &cfg_s]);
    assert!(out_day0.status.success(), "{}", stderr_of(&out_day0));
    let day0: Value = serde_json::from_str(stdout_of(&out_day0).trim()).expect("day0 json");
    assert_eq!(day0["window"]["kind"], "day");
    assert_eq!(day0["window"]["offset"], 0);
    assert_eq!(day0["totals"]["rows"], 2);
    assert_eq!(day0["totals"]["estCostMicro"], 480);

    let out_day1 = run_cli(&["--v2-usage", "--json", "--day", "1", "--config", &cfg_s]);
    assert!(out_day1.status.success(), "{}", stderr_of(&out_day1));
    let day1: Value = serde_json::from_str(stdout_of(&out_day1).trim()).expect("day1 json");
    assert_eq!(day1["totals"]["rows"], 1);
    assert_eq!(day1["totals"]["inTokens"], 1000);
    assert_eq!(day1["totals"]["estCostMicro"], 3000);

    let out_month0 = run_cli(&["--v2-usage", "--json", "--month", "0", "--config", &cfg_s]);
    assert!(out_month0.status.success(), "{}", stderr_of(&out_month0));
    let month0: Value = serde_json::from_str(stdout_of(&out_month0).trim()).expect("month0 json");
    assert_eq!(month0["window"]["kind"], "month");
    assert_eq!(month0["totals"]["rows"], expect_rows);

    let out_bot = run_cli(&[
        "--v2-usage",
        "--json",
        "--bot",
        "bot-beta",
        "--config",
        &cfg_s,
    ]);
    assert!(out_bot.status.success(), "{}", stderr_of(&out_bot));
    let bot_only: Value = serde_json::from_str(stdout_of(&out_bot).trim()).expect("bot json");
    assert_eq!(bot_only["totals"]["rows"], 1);
    assert_eq!(bot_only["totals"]["inTokens"], 10);
    assert_eq!(bot_only["byBot"].as_array().unwrap().len(), 1);
    assert_eq!(bot_only["byBot"][0]["botId"], "bot-beta");

    // 文本模式（含预算与费用口径）。
    let out_text = run_cli(&["--v2-usage", "--day", "0", "--config", &cfg_s]);
    assert!(out_text.status.success(), "{}", stderr_of(&out_text));
    let text = stdout_of(&out_text);
    for want in [
        "schemaVersion=11",
        "window: kind=day offset=0",
        "pricing: configured=true",
        "totals:",
        "byBot:",
        "bot-alpha",
        "byModel:",
        "m1",
        "budget:",
        "dailyTokens=200",
        "dailyTokensPct=75",
    ] {
        assert!(text.contains(want), "text missing {want:?}: {text}");
    }

    // 只读：DB 文件字节前后一致，且不创建锁文件。
    let before = std::fs::read(&db_path).expect("read db before");
    let out_ro = run_cli(&["--v2-usage", "--json", "--config", &cfg_s]);
    assert!(out_ro.status.success());
    let after = std::fs::read(&db_path).expect("read db after");
    assert_eq!(before, after, "只读 CLI 不得修改 DB");
    assert!(!std::path::Path::new(&format!("{db_s}.lock")).exists());

    // 未配置价格：estCostMicro 为 null，文本标注「未配置价格」。
    let db2_path = temp_path("u7-unpriced.sqlite");
    let cfg2_path = temp_path("u7-unpriced.json");
    let cfg2_value = json!({"v2bot": {
        "enabled": true,
        "dbPath": db2_path.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "tzOffsetMinutes": 0,
        "llm": {"baseUrl": "http://127.0.0.1:9", "apiKey": "test-key", "model": "m1"}
    }});
    std::fs::write(&cfg2_path, cfg2_value.to_string()).expect("write cfg2");
    {
        let db = Db::open(db2_path.to_string_lossy().as_ref()).expect("open db2");
        db.insert_llm_usage(&usage_row("bot-test", "local", "m1", 50, 10, 0, None, now))
            .expect("row unpriced");
    }
    let cfg2_s = cfg2_path.to_string_lossy().to_string();
    let out_unpriced = run_cli(&["--v2-usage", "--json", "--day", "0", "--config", &cfg2_s]);
    assert!(
        out_unpriced.status.success(),
        "{}",
        stderr_of(&out_unpriced)
    );
    let unpriced: Value =
        serde_json::from_str(stdout_of(&out_unpriced).trim()).expect("unpriced json");
    assert_eq!(unpriced["pricing"]["configured"], false);
    assert!(unpriced["totals"]["estCostMicro"].is_null(), "{unpriced}");
    assert_eq!(unpriced["totals"]["unpricedRows"], 1);
    let text_unpriced = run_cli(&["--v2-usage", "--day", "0", "--config", &cfg2_s]);
    assert!(text_unpriced.status.success());
    assert!(
        stdout_of(&text_unpriced).contains("未配置价格"),
        "text={}",
        stdout_of(&text_unpriced)
    );

    // 缺失 DB：exit 0 + schemaVersion=0，不创建库文件。
    let missing_db = temp_path("u7-missing.sqlite");
    let cfg3_path = temp_path("u7-missing.json");
    let cfg3_value = json!({"v2bot": {
        "enabled": true,
        "dbPath": missing_db.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {"baseUrl": "http://127.0.0.1:9", "apiKey": "test-key", "model": "m1"}
    }});
    std::fs::write(&cfg3_path, cfg3_value.to_string()).expect("write cfg3");
    let out_missing = run_cli(&[
        "--v2-usage",
        "--json",
        "--config",
        cfg3_path.to_string_lossy().as_ref(),
    ]);
    assert!(
        out_missing.status.success(),
        "stderr={}",
        stderr_of(&out_missing)
    );
    let missing: Value =
        serde_json::from_str(stdout_of(&out_missing).trim()).expect("missing json");
    assert_eq!(missing["schemaVersion"], 0);
    assert_eq!(missing["totals"]["rows"], 0);
    assert!(!missing_db.exists(), "缺失库不得被创建");

    // 旧 schema（v9）库：中文报错 exit 1，且不修改文件。
    let old_db = temp_path("u7-old.sqlite");
    create_v9_db(&old_db);
    let cfg4_path = temp_path("u7-old.json");
    let cfg4_value = json!({"v2bot": {
        "enabled": true,
        "dbPath": old_db.to_string_lossy(),
        "workspaceRoot": ws.to_string_lossy(),
        "llm": {"baseUrl": "http://127.0.0.1:9", "apiKey": "test-key", "model": "m1"}
    }});
    std::fs::write(&cfg4_path, cfg4_value.to_string()).expect("write cfg4");
    let old_before = std::fs::read(&old_db).expect("read old");
    let out_old = run_cli(&[
        "--v2-usage",
        "--json",
        "--config",
        cfg4_path.to_string_lossy().as_ref(),
    ]);
    assert_eq!(
        out_old.status.code(),
        Some(1),
        "stderr={}",
        stderr_of(&out_old)
    );
    let old_err = stderr_of(&out_old);
    assert!(
        old_err.contains("schema") && old_err.contains("迁移"),
        "旧库错误文案: {old_err}"
    );
    assert_eq!(std::fs::read(&old_db).expect("read old after"), old_before);

    // 非法参数：中文报错 exit 2。
    let out_bad_day = run_cli(&["--v2-usage", "--day", "x", "--config", &cfg_s]);
    assert_eq!(out_bad_day.status.code(), Some(2));
    assert!(
        stderr_of(&out_bad_day).contains("--day"),
        "{}",
        stderr_of(&out_bad_day)
    );

    let out_conflict = run_cli(&[
        "--v2-usage",
        "--day",
        "0",
        "--month",
        "0",
        "--config",
        &cfg_s,
    ]);
    assert_eq!(out_conflict.status.code(), Some(2));
    let conflict_err = stderr_of(&out_conflict);
    assert!(
        conflict_err.contains("不能同时") && conflict_err.contains("--day"),
        "{conflict_err}"
    );

    let no_v2_path = temp_path("u7-nov2.json");
    std::fs::write(&no_v2_path, r#"{"foo":1}"#).expect("write nov2");
    let out_no_v2 = run_cli(&[
        "--v2-usage",
        "--json",
        "--config",
        no_v2_path.to_string_lossy().as_ref(),
    ]);
    assert_eq!(
        out_no_v2.status.code(),
        Some(2),
        "stderr={}",
        stderr_of(&out_no_v2)
    );
    assert!(
        stderr_of(&out_no_v2).contains("v2bot"),
        "{}",
        stderr_of(&out_no_v2)
    );

    cleanup(&db_path);
    cleanup(&db2_path);
    for p in [cfg_path, cfg2_path, cfg3_path, cfg4_path, no_v2_path] {
        let _ = std::fs::remove_file(p);
    }
    cleanup(&old_db);
    cleanup(&missing_db);
    let _ = std::fs::remove_dir_all(&ws);
}
