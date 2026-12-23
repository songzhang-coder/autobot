//! R25：多 bot 唤醒并发与单轮预算的可测证据（离线 slow mock，不连外网/宿主库）。
//!
//! 口径：
//! - mock 每个 HTTP 请求固定延迟 300ms，且 accept 后每连接独立线程（否则 mock 自己会串行化并发）。
//! - 4 bot × 2 个 tick（cron 每分钟），因此单 bot 基线 2 请求、4 bot 基线 8 请求。
//! - 断言用「相对串行的加速倍数」为主，避免不同机器绝对值漂移：
//!   串行 4 bot ≈ 4× 单 bot；concurrency=2 ≤ 0.75× 串行；concurrency=4 ≤ 0.55× 串行。
//! - 预算：单个唤醒的 mock 延迟 1.2s > turnBudgetSec=1 → `wake_runs.status=budget`、
//!   `last_error` 带 budget，且同 tick 的下一个 bot 仍正常完成。
//! - 设置来自 daemon JSON；本文件不直接引用新增 Rust 字段，保证「实现前可编译并红」。

#![cfg(all(feature = "headless", feature = "v2-bot"))]

use std::net::TcpListener;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};

use serde_json::json;

use autoai_runtime::v2bot::config::V2BotConfig;
use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::{now_secs, scheduler, status};

mod common;
use common::{cleanup, temp_path, workspace};

const DELAY_MS: u64 = 300;
const BOTS: usize = 4;
const TICKS: i64 = 2;

/// 并发 mock：每个连接独立线程 + 按请求序号延迟（默认 300ms），记录命中数。
struct SlowMock {
    base_url: String,
    hits: Arc<AtomicUsize>,
}

impl SlowMock {
    fn start(delays: Vec<u64>) -> Self {
        let listener = TcpListener::bind("127.0.0.1:0").expect("bind slow mock");
        let port = listener.local_addr().expect("addr").port();
        let hits = Arc::new(AtomicUsize::new(0));
        let delays = Arc::new(delays);
        let sink = Arc::clone(&hits);
        std::thread::spawn(move || {
            for (idx, stream) in listener.incoming().enumerate() {
                let Ok(stream) = stream else { break };
                let delays = Arc::clone(&delays);
                let sink = Arc::clone(&sink);
                std::thread::spawn(move || {
                    if common::read_request(stream.try_clone().expect("clone stream")).is_err() {
                        return;
                    }
                    let delay = *delays
                        .get(idx)
                        .or_else(|| delays.last())
                        .unwrap_or(&DELAY_MS);
                    if delay > 0 {
                        std::thread::sleep(Duration::from_millis(delay));
                    }
                    common::respond(
                        stream,
                        &json!({"choices": [{"message": {"role": "assistant", "content": "done"}}], "usage": {"prompt_tokens": 10, "completion_tokens": 5}}),
                    );
                    sink.fetch_add(1, Ordering::SeqCst);
                });
            }
        });
        Self {
            base_url: format!("http://127.0.0.1:{port}"),
            hits,
        }
    }

    fn hits(&self) -> usize {
        self.hits.load(Ordering::SeqCst)
    }
}

fn config_with(
    base_url: &str,
    db_path: &Path,
    ws: &Path,
    concurrency: u32,
    turn_budget_sec: u64,
) -> V2BotConfig {
    let root = json!({
        "v2bot": {
            "enabled": true,
            "dbPath": db_path.to_string_lossy(),
            "workspaceRoot": ws.to_string_lossy(),
            "tzOffsetMinutes": 480,
            "historyLimit": 40,
            "toolRounds": 1,
            "llm": {
                "baseUrl": base_url,
                "apiKey": "test-key",
                "model": "mock-model",
                "timeoutSec": 20
            },
            "daemon": {
                "pollSec": 5,
                "catchUpMax": 1,
                "retryMax": 0,
                "retryBackoffSec": 60,
                "concurrency": concurrency,
                "turnBudgetSec": turn_budget_sec
            }
        }
    });
    V2BotConfig::from_value(&root, false)
        .expect("config parses")
        .expect("v2bot section present")
}

fn seed_bots(db: &Db, count: usize, now: i64) {
    for i in 1..=count {
        let mut row = common::bot(
            Some(now),
            r#"[{"id":"every-minute","expr":"* * * * *","text":"巡检待办"}]"#,
        );
        row.bot_id = format!("b{i}");
        row.name = format!("bot-{i}");
        db.upsert_bot(&row).expect("upsert bot");
    }
}

struct Measurement {
    ms: u128,
    db: Db,
    cfg: V2BotConfig,
    db_path: PathBuf,
    ws: PathBuf,
}

fn measure(tag: &str, mock: &SlowMock, bots: usize, concurrency: u32) -> Measurement {
    let db_path = temp_path(&format!("r25-{tag}.sqlite"));
    let ws = workspace(&format!("r25-{tag}-ws"));
    let cfg = config_with(&mock.base_url, &db_path, &ws, concurrency, 0);
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let now = now_secs();
    seed_bots(&db, bots, now);
    let hits_before = mock.hits();
    let started = Instant::now();
    for tick in 0..TICKS {
        let report = scheduler::run_due_wakes_once(&db, &cfg, now + tick * 60).expect("tick");
        assert_eq!(
            report.due, bots,
            "{tag} tick {tick}: due={} expected {bots}",
            report.due
        );
        assert_eq!(report.failed, 0, "{tag} tick {tick}: no failed wakes");
    }
    let ms = started.elapsed().as_millis();
    assert_eq!(
        mock.hits() - hits_before,
        bots * TICKS as usize,
        "{tag}: mock request count"
    );
    eprintln!("{tag}: bots={bots} concurrency={concurrency} elapsed_ms={ms}");
    Measurement {
        ms,
        db,
        cfg,
        db_path,
        ws,
    }
}

/// 取多次尝试中的最小值作为该场景耗时：共享 CI runner 偶发调度抖动（单次可能被外部噪声拉高），
/// 用 best-of-N 反映场景本身的能力，避免偶发误报；每次尝试都仍断言 mock 命中数与 failed=0。
fn measure_best(
    tag: &str,
    mock: &SlowMock,
    bots: usize,
    concurrency: u32,
    attempts: usize,
) -> Measurement {
    let mut best: Option<Measurement> = None;
    for i in 0..attempts.max(1) {
        let m = measure(&format!("{tag}-{i}"), mock, bots, concurrency);
        let better = match &best {
            None => true,
            Some(prev) => m.ms < prev.ms,
        };
        if better {
            if let Some(prev) = best.replace(m) {
                let _ = std::fs::remove_file(&prev.db_path);
                let _ = std::fs::remove_dir_all(&prev.ws);
            }
        } else {
            let _ = std::fs::remove_file(&m.db_path);
            let _ = std::fs::remove_dir_all(&m.ws);
        }
    }
    best.expect("at least one measurement")
}

fn assert_bot_isolation(db: &Db, now: i64) {
    let all = db.latest_wake_runs(50).expect("all runs");
    assert_eq!(all.len(), BOTS * TICKS as usize, "wake runs = {all:?}");
    for run in &all {
        assert_eq!(run.status, "ok", "run not ok: {run:?}");
        assert!(
            !run.last_error
                .as_deref()
                .unwrap_or_default()
                .contains("database is locked"),
            "sqlite lock leaked into wake_runs: {run:?}"
        );
    }
    assert_eq!(db.integrity_check().expect("integrity"), "ok");
    for i in 1..=BOTS {
        let bot_id = format!("b{i}");
        let runs = db.list_wake_runs(&bot_id).expect("bot runs");
        assert_eq!(runs.len(), TICKS as usize, "{bot_id} runs={runs:?}");
        let session = db
            .latest_session(&bot_id)
            .expect("latest session")
            .unwrap_or_else(|| panic!("{bot_id} missing session"));
        let messages = db.messages_tail(&session, 50).expect("messages");
        let assistants = messages.iter().filter(|m| m.role == "assistant").count();
        assert_eq!(
            assistants, TICKS as usize,
            "{bot_id} assistant rows: {messages:?}"
        );
        let usages = db
            .llm_usage_rows(Some(&bot_id), now - 3600, now + 3600)
            .expect("usage rows");
        assert_eq!(
            usages.len(),
            TICKS as usize,
            "{bot_id} usage rows={usages:?}"
        );
    }
}

/// R25 主证据：单 bot 基线 / 串行 4 bot / concurrency=2 / concurrency=4 + 数据隔离 + 预算 + status。
#[test]
fn r25_concurrency_budget_and_status_evidence() {
    let mock = SlowMock::start(vec![DELAY_MS]);
    let single = measure_best("single", &mock, 1, 1, 2);
    let serial = measure_best("serial4", &mock, BOTS, 1, 2);
    let c2 = measure_best("c2", &mock, BOTS, 2, 3);
    let c4 = measure_best("c4", &mock, BOTS, 4, 2);
    eprintln!(
        "BEST single={}ms serial={}ms c2={}ms c4={}ms",
        single.ms, serial.ms, c2.ms, c4.ms
    );

    // 数据隔离在真实并发路径上检查（concurrency=2，单独一次完整测量）。
    let iso = measure("c2-iso", &mock, BOTS, 2);
    let now = now_secs();
    assert_bot_isolation(&iso.db, now);
    let _ = std::fs::remove_file(&iso.db_path);
    let _ = std::fs::remove_dir_all(&iso.ws);

    // 串行 4 bot 应接近 4× 单 bot（证明现状确实串行）。
    assert!(
        serial.ms >= single.ms * 3,
        "serial4={}ms should be ≥3× single={}ms",
        serial.ms,
        single.ms
    );
    // 并发 2 显著优于串行（红：未实现时 concurrency 被忽略 → 比值≈1）。
    assert!(
        c2.ms * 4 <= serial.ms * 3,
        "concurrency=2={}ms should be ≤0.75× serial={}ms",
        c2.ms,
        serial.ms
    );
    // concurrency=2 是两批（≈2× 单 bot + 少量调度开销），只做宽松上界，避免时序抖动误报。
    assert!(
        c2.ms <= single.ms * 3,
        "concurrency=2={}ms should be ≤3× single={}ms",
        c2.ms,
        single.ms
    );
    // 并发 4 接近单 bot 时间（≤2.5×），并 ≤0.55× 串行。
    assert!(
        c4.ms * 20 <= serial.ms * 11,
        "concurrency=4={}ms should be ≤0.55× serial={}ms",
        c4.ms,
        serial.ms
    );
    assert!(
        c4.ms <= single.ms * 5 / 2,
        "concurrency=4={}ms should be ≤2.5× single={}ms",
        c4.ms,
        single.ms
    );

    // 预算：bot1 慢 1.2s > 1s 预算；bot2 正常完成，不能被拖死。
    let budget_mock = SlowMock::start(vec![1200, 20]);
    let budget_path = temp_path("r25-budget.sqlite");
    let budget_ws = workspace("r25-budget-ws");
    let budget_cfg = config_with(&budget_mock.base_url, &budget_path, &budget_ws, 1, 1);
    let budget_db = Db::open(budget_path.to_string_lossy().as_ref()).expect("open budget db");
    let budget_now = now_secs();
    seed_bots(&budget_db, 2, budget_now);
    let budget_started = Instant::now();
    let budget_report =
        scheduler::run_due_wakes_once(&budget_db, &budget_cfg, budget_now).expect("budget tick");
    let budget_ms = budget_started.elapsed().as_millis();
    let runs = budget_db.latest_wake_runs(10).expect("budget runs");
    let b1_run = runs.iter().find(|r| r.bot_id == "b1").expect("b1 run");
    let b2_run = runs.iter().find(|r| r.bot_id == "b2").expect("b2 run");
    assert_eq!(
        b1_run.status, "budget",
        "slow wake must be marked budget, got {b1_run:?}"
    );
    assert!(
        b1_run
            .last_error
            .as_deref()
            .unwrap_or_default()
            .contains("budget"),
        "budget last_error: {b1_run:?}"
    );
    assert_eq!(
        b2_run.status, "ok",
        "next bot must still run after budget hit: {b2_run:?}"
    );
    assert!(
        budget_ms >= 1100,
        "budget case should wait for in-flight curl (~1200ms), got {budget_ms}ms"
    );
    eprintln!(
        "budget: elapsed_ms={budget_ms} report={{due={} ran={} failed={}}}",
        budget_report.due, budget_report.ran, budget_report.failed
    );

    // status：旧键不变，新增 daemon 摘要（concurrency / turnBudgetSec）。
    let status_cfg_path = temp_path("r25-status.json");
    let status_cfg = config_with(
        "http://127.0.0.1:9",
        &temp_path("r25-status.sqlite"),
        &workspace("r25-status-ws"),
        2,
        3,
    );
    let report = status::collect_status(status_cfg_path.to_string_lossy().as_ref(), &status_cfg)
        .expect("collect status");
    let value = report.to_value();
    let daemon = value
        .get("daemon")
        .unwrap_or_else(|| panic!("status JSON missing daemon keys: {value}"));
    assert_eq!(daemon["concurrency"], 2, "daemon json={daemon}");
    assert_eq!(daemon["turnBudgetSec"], 3, "daemon json={daemon}");
    let text = report.to_text();
    assert!(text.contains("concurrency=2"), "{text}");
    assert!(text.contains("turnBudgetSec=3"), "{text}");

    println!(
        "BENCH_JSON {}",
        json!({
            "singleBotMs": single.ms,
            "serial4BotMs": serial.ms,
            "concurrency2Ms": c2.ms,
            "concurrency4Ms": c4.ms,
            "serialOverSingle": if single.ms == 0 { 0.0 } else { serial.ms as f64 / single.ms as f64 },
            "c2OverSerial": if serial.ms == 0 { 0.0 } else { c2.ms as f64 / serial.ms as f64 },
            "c4OverSerial": if serial.ms == 0 { 0.0 } else { c4.ms as f64 / serial.ms as f64 },
            "mockHits": mock.hits(),
            "integrity": c2.db.integrity_check().unwrap_or_else(|e| format!("error:{e}")),
            "fail": 0
        })
    );

    for m in [single, serial, c2, c4] {
        cleanup(&m.db_path);
        let _ = std::fs::remove_dir_all(&m.ws);
    }
    cleanup(&budget_path);
    let _ = std::fs::remove_dir_all(&budget_ws);
}
