//! M3.3：v2-node bot 分配/配置下发/撤销与租约/上报集成测试（A1–A6，离线）。
//!
//! 需要 `--features headless,v2-bot,v2-node`；不访问外网、不使用真实密钥。
//! 覆盖：
//! - A1 `bot.assign` 写入 gateway bot（source/version/lease/nextWakeAt）；
//! - A2 `bot.config` patch 合并、旧版本 Stale + `bot.state{rejected:"stale"}`、同版本幂等；
//! - A3 `source='local'` 的本地 bot 不被 assign/config/revoke 覆盖；
//! - A4 `bot.revoke` 停调度（enabled=0/next_wake_at=NULL/清租约）并保留会话/消息/outbox；
//! - A5 心跳续租（只续未过期行）与调度跳过租约过期的 gateway bot（local 不受影响）；
//! - A6 `bot.state` / `schedule.report` 变化去抖 + `session_loop_with_handler` 接线。

#![cfg(all(feature = "headless", feature = "v2-bot", feature = "v2-node"))]

use std::sync::{mpsc, Arc, Mutex};
use std::time::Duration;

use serde_json::{json, Value};

use autoai_runtime::v2bot::config::NodeConfig;
use autoai_runtime::v2bot::db::Db;
use autoai_runtime::v2bot::node::{
    apply_bot_assign, apply_bot_config, apply_bot_frame, apply_bot_revoke, bot_state_data,
    derive_state, schedule_report_data, session_loop_with_handler, AssignAction, NodeError,
    NodeSession, SessionHandler, SessionOptions, Transport, WelcomeInfo, DEFAULT_LEASE_SEC,
    SOURCE_GATEWAY, SOURCE_LOCAL,
};
use autoai_runtime::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};
use autoai_runtime::v2bot::scheduler;

mod common;
use common::{bot, cleanup, config, temp_path, workspace, MockLlm, MockReply};

const NODE_ID: &str = "rt-6c2112a44e224a4e";
const TZ: i32 = 480;

fn envelope(msg_type: MessageType, bot_id: &str, data: Value) -> Envelope {
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type,
        id: format!("gw-{}", msg_type.as_str()),
        ts: "2026-12-21T15:00:00Z".to_string(),
        node_id: NODE_ID.to_string(),
        bot_id: Some(bot_id.to_string()),
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data,
    }
}

fn assign_frame(bot_id: &str, version: i64, lease_sec: i64, name: &str) -> Envelope {
    envelope(
        MessageType::BotAssign,
        bot_id,
        json!({
            "botId": bot_id,
            "configVersion": version,
            "leaseSec": lease_sec,
            "bot": {
                "name": name,
                "enabled": true,
                "wakeText": "巡检待办",
                "wakeCron": [{"id": "w1", "expr": "0 * * * *", "text": "巡检待办"}],
                "model": "mock-model"
            }
        }),
    )
}

fn config_frame(bot_id: &str, version: i64, lease_sec: i64, patch: Value) -> Envelope {
    envelope(
        MessageType::BotConfig,
        bot_id,
        json!({
            "botId": bot_id,
            "configVersion": version,
            "leaseSec": lease_sec,
            "patch": patch
        }),
    )
}

fn revoke_frame(bot_id: &str) -> Envelope {
    envelope(
        MessageType::BotRevoke,
        bot_id,
        json!({"botId": bot_id, "reason": "unassigned"}),
    )
}

fn node_cfg(report_schedule: bool, lease_grace_sec: u64) -> NodeConfig {
    NodeConfig {
        enabled: true,
        url: "ws://127.0.0.1:9/ws/v2/node".to_string(),
        token_env: "AUTOBOT_TEST_UNUSED_TOKEN_ENV".to_string(),
        token_file: String::new(),
        protocol_version: 2,
        features: vec!["bot.host".into(), "provider.push".into()],
        heartbeat_sec: 20,
        reconnect_min_ms: 10,
        reconnect_max_ms: 40,
        report_schedule,
        lease_grace_sec,
        permission_policy: autoai_runtime::v2bot::config::PermissionPolicy::Deny,
        permission_timeout_sec: 60,
        sync_pull_max_pages: 20,
        tls: Default::default(),
    }
}

fn open_db(tag: &str) -> (Db, std::path::PathBuf) {
    let db_path = temp_path(&format!("node-assign-{tag}.sqlite"));
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    (db, db_path)
}

fn ok_reply(content: &str) -> MockReply {
    MockReply::ok(json!({"choices": [{"message": {"role": "assistant", "content": content}}]}))
}

/// A1：`bot.assign` 写入 gateway bot：source/version/租约/nextWakeAt/字段齐全。
#[test]
fn a1_assign_creates_gateway_bot_with_version_and_lease() {
    let (db, db_path) = open_db("a1");
    let now = 1_800_000_000i64;
    let env = assign_frame("bot-g1", 1, 90, "网关机器人");

    let outcome = apply_bot_assign(&db, NODE_ID, &env, now, TZ).expect("apply assign");
    assert_eq!(outcome.action, AssignAction::Created);
    assert_eq!(outcome.bot_id, "bot-g1");
    assert_eq!(outcome.config_version, 1);
    assert!(!outcome.is_stale());

    let row = db.get_bot("bot-g1").expect("get").expect("bot row");
    assert_eq!(row.source, SOURCE_GATEWAY);
    assert_eq!(row.owner_node_id, NODE_ID);
    assert_eq!(row.config_version, 1);
    assert_eq!(row.lease_expires_at, Some(now + 90));
    assert_eq!(row.lease_sec, 90);
    assert_eq!(row.name, "网关机器人");
    assert!(row.enabled);
    assert_eq!(row.wake_text, "巡检待办");
    assert_eq!(row.model, "mock-model");
    assert!(!row.wake_cron.is_empty(), "wakeCron stored");
    assert!(row.next_wake_at.is_some(), "nextWakeAt computed from cron");
    assert_eq!(row.updated_at, now);

    // 缺省 leaseSec 回落到 DEFAULT_LEASE_SEC。
    let env2 = envelope(
        MessageType::BotAssign,
        "bot-g2",
        json!({
            "botId": "bot-g2",
            "configVersion": 1,
            "bot": {"name": "无租约参数", "enabled": true, "wakeCron": []}
        }),
    );
    let out2 = apply_bot_frame(&db, NODE_ID, &env2, now, TZ)
        .expect("dispatch assign")
        .expect("outcome");
    assert_eq!(out2.action, AssignAction::Created);
    let row2 = db.get_bot("bot-g2").expect("get").expect("bot row");
    assert_eq!(row2.lease_expires_at, Some(now + DEFAULT_LEASE_SEC));
    assert_eq!(row2.lease_sec, DEFAULT_LEASE_SEC);
    assert_eq!(row2.next_wake_at, None, "empty cron -> no next wake");

    cleanup(&db_path);
}

/// A2：`bot.config` patch 合并；旧版本 Stale（回 `bot.state{rejected:"stale"}`）；同版本幂等。
#[test]
fn a2_config_merge_stale_rejected_and_idempotent() {
    let (db, db_path) = open_db("a2");
    let now = 1_800_000_000i64;
    let assigned = assign_frame("bot-c1", 1, 90, "原名");
    apply_bot_assign(&db, NODE_ID, &assigned, now, TZ).expect("assign");
    let before = db.get_bot("bot-c1").expect("get").expect("row");

    // v2 patch 只改 name/wakeText，其余字段保留。
    let cfg_v2 = config_frame(
        "bot-c1",
        2,
        120,
        json!({"name": "新名", "wakeText": "新巡检"}),
    );
    let out = apply_bot_config(&db, NODE_ID, &cfg_v2, now + 10, TZ).expect("config v2");
    assert_eq!(out.action, AssignAction::Updated);
    let row = db.get_bot("bot-c1").expect("get").expect("row");
    assert_eq!(row.config_version, 2);
    assert_eq!(row.name, "新名");
    assert_eq!(row.wake_text, "新巡检");
    assert_eq!(row.model, "mock-model", "unpatched field kept");
    assert_eq!(row.wake_cron, before.wake_cron, "unpatched cron kept");
    assert_eq!(
        row.next_wake_at, before.next_wake_at,
        "schedule kept when cron unchanged"
    );
    assert_eq!(row.lease_sec, 120);
    assert_eq!(row.lease_expires_at, Some(now + 10 + 120));

    // 旧版本 v1 再次下发：Stale，不写库。
    let stale = config_frame("bot-c1", 1, 90, json!({"name": "旧名"}));
    let out_stale = apply_bot_config(&db, NODE_ID, &stale, now + 20, TZ).expect("stale");
    assert_eq!(out_stale.action, AssignAction::Stale);
    assert!(out_stale.is_stale());
    let row = db.get_bot("bot-c1").expect("get").expect("row");
    assert_eq!(row.config_version, 2);
    assert_eq!(row.name, "新名");

    // 同版本 v2 重发：幂等 Unchanged（lease/updated_at 均不动）。
    let out_dup = apply_bot_config(&db, NODE_ID, &cfg_v2, now + 30, TZ).expect("dup");
    assert_eq!(out_dup.action, AssignAction::Unchanged);
    let row = db.get_bot("bot-c1").expect("get").expect("row");
    assert_eq!(row.updated_at, now + 10);
    assert_eq!(row.lease_expires_at, Some(now + 10 + 120));

    // 同版本 bot.assign 也是 Unchanged；旧版本 assign 为 Stale。
    let assign_v2 = assign_frame("bot-c1", 2, 90, "新名");
    let out_assign_dup = apply_bot_assign(&db, NODE_ID, &assign_v2, now + 40, TZ).expect("dup");
    assert_eq!(out_assign_dup.action, AssignAction::Unchanged);
    let out_assign_stale = apply_bot_assign(&db, NODE_ID, &assigned, now + 41, TZ).expect("stale");
    assert_eq!(out_assign_stale.action, AssignAction::Stale);

    // NodeSession：Stale 帧回 `bot.state{rejected:"stale"}` 且带本地最新 configVersion。
    let mut sess = NodeSession::new(db, node_cfg(true, 15), NODE_ID.to_string(), TZ);
    let frames = sess.apply_frame(&stale, now + 50).expect("session stale");
    assert_eq!(frames.len(), 1);
    let frame = &frames[0];
    assert_eq!(frame.msg_type, MessageType::BotState);
    assert_eq!(frame.bot_id.as_deref(), Some("bot-c1"));
    assert_eq!(frame.data["botId"], "bot-c1");
    assert_eq!(frame.data["rejected"], "stale");
    assert_eq!(frame.data["configVersion"], 2);
    assert_eq!(frame.data["state"], "idle");
    assert_eq!(sess.stats().stale_ignored, 1);
    // 重复同版本帧计 duplicates。
    let _ = sess.apply_frame(&cfg_v2, now + 60).expect("dup in session");
    assert_eq!(sess.stats().duplicates, 1);
    drop(sess);
    cleanup(&db_path);
}

/// A3：本地 `source='local'` bot 不被网关 assign/config/revoke 覆盖。
#[test]
fn a3_local_bot_is_never_overwritten() {
    let (db, db_path) = open_db("a3");
    let now = 1_800_000_000i64;
    let mut local = bot(Some(now + 600), "0 * * * *");
    local.bot_id = "bot-local".into();
    local.name = "本地机器人".into();
    local.enabled = true;
    local.source = SOURCE_LOCAL.to_string();
    db.upsert_bot(&local).expect("upsert local");

    let out = apply_bot_assign(
        &db,
        NODE_ID,
        &assign_frame("bot-local", 9, 90, "覆盖"),
        now,
        TZ,
    )
    .expect("assign local");
    assert_eq!(out.action, AssignAction::SkippedLocal);
    let out = apply_bot_config(
        &db,
        NODE_ID,
        &config_frame("bot-local", 10, 90, json!({"name": "覆盖2"})),
        now + 1,
        TZ,
    )
    .expect("config local");
    assert_eq!(out.action, AssignAction::SkippedLocal);
    let out = apply_bot_revoke(&db, &revoke_frame("bot-local"), now + 2).expect("revoke local");
    assert_eq!(out.action, AssignAction::SkippedLocal);

    let row = db.get_bot("bot-local").expect("get").expect("row");
    assert_eq!(row.source, SOURCE_LOCAL);
    assert_eq!(row.name, "本地机器人");
    assert_eq!(row.config_version, 0);
    assert!(row.enabled, "local bot stays enabled");
    assert_eq!(row.next_wake_at, Some(now + 600));
    assert!(row.owner_node_id.is_empty());

    // NodeSession 统计 local_skipped。
    let mut sess = NodeSession::new(db, node_cfg(true, 15), NODE_ID.to_string(), TZ);
    let _ = sess
        .apply_frame(&assign_frame("bot-local", 11, 90, "再覆盖"), now + 3)
        .expect("session local");
    assert_eq!(sess.stats().local_skipped, 1);
    drop(sess);
    cleanup(&db_path);
}

/// A4：`bot.revoke` 停调度（enabled=0/next_wake_at=NULL/清租约）并保留会话/消息/outbox。
#[test]
fn a4_revoke_stops_schedule_and_keeps_data() {
    let (db, db_path) = open_db("a4");
    let now = 1_800_000_000i64;
    apply_bot_assign(
        &db,
        NODE_ID,
        &assign_frame("bot-r1", 1, 90, "待撤销"),
        now,
        TZ,
    )
    .expect("assign");
    let session_id = db.create_session("bot-r1", now).expect("session");
    db.insert_message(&session_id, "user", "历史消息", None, None, None, now)
        .expect("message");
    db.insert_outbox(
        "evt-1",
        "message",
        "bot-r1",
        &session_id,
        &json!({"text": "hello"}),
        now,
    )
    .expect("outbox");
    let before = db.get_bot("bot-r1").expect("get").expect("row");
    assert!(before.next_wake_at.is_some());

    let out = apply_bot_revoke(&db, &revoke_frame("bot-r1"), now + 5).expect("revoke");
    assert_eq!(out.action, AssignAction::Revoked);
    let row = db.get_bot("bot-r1").expect("get").expect("row");
    assert_eq!(row.source, SOURCE_GATEWAY, "source stays gateway");
    assert!(!row.enabled, "revoke disables scheduling");
    assert_eq!(row.next_wake_at, None);
    assert!(row.owner_node_id.is_empty(), "lease owner cleared");
    assert_eq!(row.lease_expires_at, None);
    assert_eq!(row.updated_at, now + 5);
    assert_eq!(row.config_version, 1, "configVersion preserved");

    // 数据保留：会话/消息/outbox 仍在。
    assert_eq!(
        db.list_sessions(Some("bot-r1"), 10)
            .expect("sessions")
            .len(),
        1
    );
    assert_eq!(
        db.messages_tail(&session_id, 10).expect("messages").len(),
        1
    );
    assert_eq!(db.outbox_rows().expect("outbox").len(), 1);

    // 重复 revoke 幂等 Unchanged。
    let out2 = apply_bot_revoke(&db, &revoke_frame("bot-r1"), now + 6).expect("revoke again");
    assert_eq!(out2.action, AssignAction::Unchanged);
    // 未知 bot revoke 忽略。
    let out3 = apply_bot_revoke(&db, &revoke_frame("bot-missing"), now + 7).expect("missing");
    assert_eq!(out3.action, AssignAction::Ignored);

    // 撤销后不再到期。
    assert!(!db
        .due_bots(now + 3600)
        .expect("due")
        .iter()
        .any(|b| b.bot_id == "bot-r1"));

    cleanup(&db_path);
}

/// A5：心跳续租（只续未过期行）；调度跳过租约过期的 gateway bot，local 不受影响。
#[test]
fn a5_lease_renewal_and_expired_gateway_skip() {
    let mock = MockLlm::start_script(vec![ok_reply("本地唤醒成功。")]);
    let db_path = temp_path("node-assign-a5.sqlite");
    let ws = workspace("node-assign-a5-ws");
    let cfg = config(&mock.base_url, &db_path, &ws);
    let db = Db::open(db_path.to_string_lossy().as_ref()).expect("open db");
    let now = 1_800_000_000i64;

    // gateway bot：已到期且租约已过期。
    apply_bot_assign(
        &db,
        NODE_ID,
        &assign_frame("bot-gw", 1, 90, "网关到期"),
        now,
        TZ,
    )
    .expect("assign");
    db.set_next_wake("bot-gw", Some(now), now)
        .expect("set next wake");
    // 手工把租约改到过期（含宽限 15s 之后）。
    {
        let mut row = db.get_bot("bot-gw").expect("get").expect("row");
        row.lease_expires_at = Some(now - 30);
        db.upsert_bot(&row).expect("expire lease");
    }
    // local bot：同样到期，应正常执行。
    let mut local = bot(Some(now), "0 * * * *");
    local.bot_id = "bot-local-due".into();
    local.name = "本地到期".into();
    db.upsert_bot(&local).expect("upsert local");

    let report = scheduler::run_due_wakes_once(&db, &cfg, now).expect("tick");
    assert_eq!(report.due, 2, "both bots due");
    assert_eq!(report.skipped, 1, "expired gateway bot skipped");
    assert_eq!(report.ran, 1, "local bot still runs");
    assert_eq!(report.failed, 0);
    assert_eq!(mock.request_count(), 1, "only local bot called LLM");
    let gw = db.get_bot("bot-gw").expect("get").expect("row");
    assert_eq!(gw.next_wake_at, Some(now), "skipped bot schedule untouched");
    let loc = db.get_bot("bot-local-due").expect("get").expect("row");
    assert!(loc.last_wake_at.is_some(), "local bot ran");

    // 续租：只续 lease_expires_at > now - grace 的行。
    let mut fresh = db.get_bot("bot-gw").expect("get").expect("row");
    fresh.lease_expires_at = Some(now + 50);
    fresh.lease_sec = 90;
    db.upsert_bot(&fresh).expect("refresh lease");
    assert_eq!(db.renew_node_leases(NODE_ID, now, 15).expect("renew"), 1);
    let renewed = db.get_bot("bot-gw").expect("get").expect("row");
    assert_eq!(renewed.lease_expires_at, Some(now + 90));
    // 已过期（now - 30 < now - 15）不续租，不会乐观复活。
    let mut expired = db.get_bot("bot-gw").expect("get").expect("row");
    expired.lease_expires_at = Some(now - 30);
    db.upsert_bot(&expired).expect("expire again");
    assert_eq!(
        db.renew_node_leases(NODE_ID, now, 15)
            .expect("renew expired"),
        0
    );
    let still = db.get_bot("bot-gw").expect("get").expect("row");
    assert_eq!(still.lease_expires_at, Some(now - 30));

    // 租约正好在宽限边界：lease_expires_at + grace <= now 视为过期。
    let mut edge = db.get_bot("bot-gw").expect("get").expect("row");
    edge.lease_expires_at = Some(now - 15);
    db.upsert_bot(&edge).expect("edge");
    assert!(scheduler::lease_expired(&edge, now, 15));
    edge.lease_expires_at = Some(now - 14);
    assert!(!scheduler::lease_expired(&edge, now, 15));
    edge.source = SOURCE_LOCAL.to_string();
    edge.lease_expires_at = Some(now - 1000);
    assert!(
        !scheduler::lease_expired(&edge, now, 15),
        "local never lease-expired"
    );

    cleanup(&db_path);
}

/// A6：`bot.state`/`schedule.report` 变化去抖；NodeSession tick 续租 + 首报/静默/变化重报；
/// `session_loop_with_handler` 在真实会话循环里应用分配帧。
#[test]
fn a6_state_report_debounce_and_session_loop_handler() {
    let (db, db_path) = open_db("a6");
    let now = 1_800_000_000i64;
    let mut sess = NodeSession::new(db, node_cfg(true, 15), NODE_ID.to_string(), TZ);

    // 空库 tick：0 帧。
    assert!(sess.tick(now).expect("empty tick").is_empty());

    // 分配后首 tick：每 bot 一条 bot.state + 一条 schedule.report。
    let _ = sess
        .apply_frame(&assign_frame("bot-s1", 1, 90, "状态机器人"), now)
        .expect("assign");
    let first = sess.tick(now).expect("first tick");
    let types: Vec<MessageType> = first.iter().map(|f| f.msg_type).collect();
    assert_eq!(types.len(), 2, "one state + one schedule frame");
    assert!(types.contains(&MessageType::BotState));
    assert!(types.contains(&MessageType::ScheduleReport));
    let state_frame = first
        .iter()
        .find(|f| f.msg_type == MessageType::BotState)
        .expect("state frame");
    assert_eq!(state_frame.data["botId"], "bot-s1");
    assert_eq!(state_frame.data["state"], "idle");
    assert_eq!(state_frame.data["configVersion"], 1);
    assert_eq!(state_frame.data["retryCount"], 0);
    assert!(state_frame.data.get("nextWakeAt").is_some());
    let sched_frame = first
        .iter()
        .find(|f| f.msg_type == MessageType::ScheduleReport)
        .expect("schedule frame");
    assert_eq!(sched_frame.data["botId"], "bot-s1");
    assert_eq!(sched_frame.data["retryCount"], 0);

    // 第二次相同 tick：无变化 → 0 帧（去抖）。
    assert!(sess.tick(now + 1).expect("second tick").is_empty());

    // 修改 next_wake_at（模拟调度变化）→ 重新上报 state + schedule。
    let mut row = sess.db().get_bot("bot-s1").expect("get").expect("row");
    row.next_wake_at = Some(now + 7200);
    sess.db().upsert_bot(&row).expect("change next wake");
    let changed = sess.tick(now + 2).expect("changed tick");
    assert_eq!(changed.len(), 2, "state+schedule re-reported on change");

    // 再次静默。
    assert!(sess.tick(now + 3).expect("quiet tick").is_empty());

    // reportSchedule=false 时只报 bot.state。
    let db_reopen = Db::open(db_path.to_string_lossy().as_ref()).expect("reopen db");
    let mut sess_nosched =
        NodeSession::new(db_reopen, node_cfg(false, 15), NODE_ID.to_string(), TZ);
    let frames = sess_nosched.tick(now + 4).expect("nosched tick");
    assert_eq!(frames.len(), 1);
    assert_eq!(frames[0].msg_type, MessageType::BotState);

    // 派生状态：禁用→idle；运行中→running；睡眠→sleeping。
    let mut b = sess.db().get_bot("bot-s1").expect("get").expect("row");
    assert_eq!(derive_state(&b, false, now), "idle");
    assert_eq!(derive_state(&b, true, now), "running");
    b.sleep_until = Some(now + 100);
    assert_eq!(derive_state(&b, false, now), "sleeping");
    b.enabled = false;
    assert_eq!(derive_state(&b, true, now), "idle");
    let state_data = bot_state_data(&b, false, now, Some("stale"));
    assert_eq!(state_data["rejected"], "stale");
    let sched_data = schedule_report_data(&b);
    assert_eq!(sched_data["sleepUntil"].is_string(), true);
    drop(sess_nosched);
    drop(sess);
    cleanup(&db_path);

    // --- 真实会话循环：welcome 后收到 bot.assign → 落库；退出前首 tick 已上报。---
    let db_path2 = temp_path("node-assign-a6-loop.sqlite");
    let db2 = Db::open(db_path2.to_string_lossy().as_ref()).expect("open db2");
    let (tx, rx) = mpsc::channel();
    tx.send(LoopItem::Text(
        assign_frame("bot-loop", 1, 90, "循环机器人")
            .encode()
            .expect("encode assign"),
    ))
    .expect("queue assign");
    let keepalive = tx.clone();
    let sent = Arc::new(Mutex::new(Vec::new()));
    let mut transport = LoopTransport {
        rx,
        _keepalive: keepalive,
        sent: Arc::clone(&sent),
    };
    let welcome = WelcomeInfo {
        protocol_version: 2,
        heartbeat_sec: 20,
        features: vec!["bot.host".into(), "provider.push".into()],
        max_frame_bytes: 1048576,
        rate_limit_per_sec: 50,
        assigned_bots: vec!["bot-loop".into()],
    };
    let opts = SessionOptions {
        hello_timeout: Duration::from_secs(1),
        heartbeat_interval: Duration::from_millis(20),
        poll_slice: Duration::from_millis(5),
        max_heartbeats: Some(1),
    };
    let mut handler = NodeSession::new(db2, node_cfg(true, 15), NODE_ID.to_string(), TZ);
    let report = session_loop_with_handler(
        &mut transport,
        NODE_ID,
        &welcome,
        &opts,
        &|| false,
        &mut handler,
    )
    .expect("session loop");
    assert_eq!(report.frames_received, 1, "assign frame received");
    assert_eq!(report.heartbeats_sent, 1);
    assert_eq!(report.close_code, Some(1000));
    assert_eq!(handler.stats().assigns_applied, 1);
    let stored = handler.db().get_bot("bot-loop").expect("get").expect("row");
    assert_eq!(stored.source, SOURCE_GATEWAY);
    assert_eq!(stored.config_version, 1);
    assert_eq!(stored.name, "循环机器人");
    // 出站帧：1 条 node.heartbeat + 心跳 tick 上报的 state + schedule + M4.5 sync.pull（handler 帧计 3）。
    let sent_frames = sent.lock().expect("sent").clone();
    assert_eq!(report.handler_frames_sent, 3);
    assert_eq!(
        sent_frames.len(),
        4,
        "heartbeat + state + schedule + sync.pull"
    );
    let decoded: Vec<Envelope> = sent_frames
        .iter()
        .map(|raw| Envelope::parse(raw).expect("decode outbound"))
        .collect();
    assert!(decoded
        .iter()
        .any(|e| e.msg_type == MessageType::NodeHeartbeat));
    assert!(decoded.iter().any(|e| e.msg_type == MessageType::BotState));
    assert!(decoded
        .iter()
        .any(|e| e.msg_type == MessageType::ScheduleReport));
    assert!(decoded.iter().any(|e| e.msg_type == MessageType::SyncPull));
    cleanup(&db_path2);

    // SessionHandler 直接调用：on_tick 与 handle_frame 走同一套逻辑。
    let db3_path = temp_path("node-assign-a6-handler.sqlite");
    let db3 = Db::open(db3_path.to_string_lossy().as_ref()).expect("open db3");
    let mut h = NodeSession::new(db3, node_cfg(true, 15), NODE_ID.to_string(), TZ);
    let out = h
        .handle_frame(&assign_frame("bot-h", 1, 90, "处理器"), now)
        .expect("handle_frame");
    assert!(out.is_empty(), "fresh assign has no immediate reply");
    let tick_frames = h.on_tick(now).expect("on_tick");
    assert_eq!(tick_frames.len(), 2);
    cleanup(&db3_path);
}

enum LoopItem {
    Text(String),
}

struct LoopTransport {
    rx: mpsc::Receiver<LoopItem>,
    _keepalive: mpsc::Sender<LoopItem>,
    sent: Arc<Mutex<Vec<String>>>,
}

impl Transport for LoopTransport {
    fn send_text(&mut self, text: String) -> Result<(), NodeError> {
        self.sent.lock().expect("sent").push(text);
        Ok(())
    }

    fn recv_text(&mut self, timeout: Duration) -> Result<Option<String>, NodeError> {
        match self.rx.recv_timeout(timeout) {
            Ok(LoopItem::Text(text)) => Ok(Some(text)),
            Err(mpsc::RecvTimeoutError::Timeout) => Ok(None),
            Err(mpsc::RecvTimeoutError::Disconnected) => Err(NodeError::Closed {
                code: None,
                reason: "closed".to_string(),
            }),
        }
    }

    fn close(&mut self, _code: u16, _reason: &str) {}
}
