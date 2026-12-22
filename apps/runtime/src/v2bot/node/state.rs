//! M3.3：`bot.state` / `schedule.report` 载荷构造、变化去抖上报与节点会话处理器。
//!
//! 去抖规则：按 bot 记录上一次上报的 JSON 载荷；只有载荷变化（state / nextWakeAt /
//! lastWakeAt / retryCount / sleepUntil / configVersion）才再次上报，重复 tick 不刷屏。
//! 时间字段统一 RFC3339（UTC）字符串；空值字段省略。

use std::collections::{BTreeMap, BTreeSet};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{json, Map, Value};

use crate::v2bot::config::{NodeConfig, V2BotConfig};
use crate::v2bot::db::{BotRow, Db};
use crate::v2bot::protocol::{Envelope, MessageType, PROTOCOL_VERSION};
use crate::v2bot::{format_ts, V2Error, V2Result};

use super::assign::{apply_bot_frame, AssignAction};
use super::client::{NodeError, SessionHandler};
use super::permission::PermissionGate;
use super::provider::{apply_provider_frame_with_grace, ProviderAction};
use super::sync::{
    apply_sync_pull_result, build_sync_pull, build_sync_pushes, handle_sync_ack, SyncTracker,
    SYNC_PULL_LIMIT_MAX, SYNC_PULL_PAGE_DELAY,
};
use super::turn_handler::{handle_turn_cancel, handle_turn_prompt, ActiveRuns, PromptAction};

/// 推导 `bot.state.state`：`idle | running | sleeping`。
pub fn derive_state(bot: &BotRow, running: bool, now: i64) -> &'static str {
    if !bot.enabled {
        return "idle";
    }
    if running {
        return "running";
    }
    if bot.sleep_until.is_some_and(|t| t > now) {
        return "sleeping";
    }
    "idle"
}

/// 构造 `bot.state.data`：`{botId, state, nextWakeAt?, lastWakeAt?, retryCount, configVersion}`
/// （`rejected` 仅在拒绝旧版本配置时附加 `"stale"`）。
pub fn bot_state_data(bot: &BotRow, running: bool, now: i64, rejected: Option<&str>) -> Value {
    let mut map = Map::new();
    map.insert("botId".into(), json!(bot.bot_id));
    map.insert("state".into(), json!(derive_state(bot, running, now)));
    if let Some(t) = bot.next_wake_at {
        map.insert("nextWakeAt".into(), json!(format_ts(t)));
    }
    if let Some(t) = bot.last_wake_at {
        map.insert("lastWakeAt".into(), json!(format_ts(t)));
    }
    map.insert("retryCount".into(), json!(bot.retry_count));
    map.insert("configVersion".into(), json!(bot.config_version));
    if let Some(reason) = rejected {
        map.insert("rejected".into(), json!(reason));
    }
    Value::Object(map)
}

/// 构造 `schedule.report.data`：`{botId, nextWakeAt?, retryCount, sleepUntil?}`。
pub fn schedule_report_data(bot: &BotRow) -> Value {
    let mut map = Map::new();
    map.insert("botId".into(), json!(bot.bot_id));
    if let Some(t) = bot.next_wake_at {
        map.insert("nextWakeAt".into(), json!(format_ts(t)));
    }
    map.insert("retryCount".into(), json!(bot.retry_count));
    if let Some(t) = bot.sleep_until {
        map.insert("sleepUntil".into(), json!(format_ts(t)));
    }
    Value::Object(map)
}

fn next_frame_id(msg_type: MessageType) -> String {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let seq = COUNTER.fetch_add(1, Ordering::SeqCst);
    format!("{}-{nanos:x}-{seq:x}", msg_type.as_str())
}

pub(super) fn make_frame(
    msg_type: MessageType,
    node_id: &str,
    bot_id: Option<&str>,
    data: Value,
    now: i64,
) -> Envelope {
    Envelope {
        v: PROTOCOL_VERSION,
        msg_type,
        id: next_frame_id(msg_type),
        ts: format_ts(now),
        node_id: node_id.to_string(),
        bot_id: bot_id.map(str::to_string),
        session_id: None,
        seq: None,
        ack: false,
        idempotency_key: None,
        data,
    }
}

/// 变化去抖的 `bot.state` / `schedule.report` 上报器。
pub struct StateReporter {
    report_schedule: bool,
    last_state: BTreeMap<String, String>,
    last_schedule: BTreeMap<String, String>,
}

impl StateReporter {
    pub fn new(report_schedule: bool) -> Self {
        Self {
            report_schedule,
            last_state: BTreeMap::new(),
            last_schedule: BTreeMap::new(),
        }
    }

    /// 清空去抖缓存（重连后下个 tick 全量重报）。
    pub fn reset(&mut self) {
        self.last_state.clear();
        self.last_schedule.clear();
    }

    /// 扫描该节点名下 gateway bot，返回本次需要上报的帧（仅变化项）。
    pub fn collect_frames(&mut self, db: &Db, node_id: &str, now: i64) -> V2Result<Vec<Envelope>> {
        let bots = db.list_node_gateway_bots(node_id)?;
        let mut frames = Vec::new();
        let mut seen: BTreeSet<String> = BTreeSet::new();
        for bot in bots {
            seen.insert(bot.bot_id.clone());
            let running = db.has_running_wake(&bot.bot_id)?;
            let state_data = bot_state_data(&bot, running, now, None);
            let state_key = state_data.to_string();
            if self.last_state.get(&bot.bot_id) != Some(&state_key) {
                frames.push(make_frame(
                    MessageType::BotState,
                    node_id,
                    Some(&bot.bot_id),
                    state_data,
                    now,
                ));
                self.last_state.insert(bot.bot_id.clone(), state_key);
            }
            if self.report_schedule {
                let sched_data = schedule_report_data(&bot);
                let sched_key = sched_data.to_string();
                if self.last_schedule.get(&bot.bot_id) != Some(&sched_key) {
                    frames.push(make_frame(
                        MessageType::ScheduleReport,
                        node_id,
                        Some(&bot.bot_id),
                        sched_data,
                        now,
                    ));
                    self.last_schedule.insert(bot.bot_id.clone(), sched_key);
                }
            }
        }
        self.last_state.retain(|k, _| seen.contains(k));
        self.last_schedule.retain(|k, _| seen.contains(k));
        Ok(frames)
    }
}

/// 节点会话统计（供日志/测试断言；不含 token/密钥）。
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct SessionStats {
    pub assigns_applied: usize,
    pub configs_applied: usize,
    pub revokes: usize,
    pub stale_ignored: usize,
    pub local_skipped: usize,
    pub duplicates: usize,
    pub state_frames: usize,
    pub schedule_frames: usize,
    /// M3.4：成功写入本地 `providers` 表的次数（created/updated）。
    pub providers_applied: usize,
    /// M3.4：`provider.revoke` 实际禁用次数。
    pub provider_revokes: usize,
    /// M3.4：同版本/同密钥版本重发（幂等）或重复撤销次数。
    pub provider_duplicates: usize,
    /// M3.4：低版本配置被忽略次数。
    pub provider_stale: usize,
    /// M3.5：收到并开始执行的 `turn.prompt` 次数（首次幂等键）。
    pub prompts_accepted: usize,
    /// M3.5：重复幂等键的 `turn.prompt` 次数（未重复执行）。
    pub prompt_duplicates: usize,
    /// M3.5：非法/未知 bot 的 `turn.prompt` 次数。
    pub prompt_rejected: usize,
    /// R10：bot 暂停中只入队、未执行的 `turn.prompt` 事件次数。
    pub prompt_queued: usize,
    /// R10：收到并执行的 `wake.control`（pause/resume/rerun）次数。
    pub wake_controls: usize,
    /// R10：非法/未知 action 的 `wake.control` 次数。
    pub wake_control_rejected: usize,
    /// M3.5：收到 `turn.cancel` 帧次数（含未命中活跃 run）。
    pub cancels_requested: usize,
    /// M3.5：`turn.cancel` 命中活跃 run 并置取消令牌的次数。
    pub cancels_matched: usize,
    /// M3.5：回发的 `permission.response` 占位帧数。
    pub permission_requests: usize,
    pub permission_allowed: usize,
    pub permission_denied: usize,
    /// M3.5：发出的 `sync.push` 批次数与事件总数。
    pub sync_pushes: usize,
    pub sync_events_sent: usize,
    /// M3.5：收到的 `sync.ack` 次数与被确认的 outbox 行数。
    pub sync_acks: usize,
    pub sync_acked: usize,
    /// M4.5：发出的 `sync.pull` 帧数、收到的 `sync.pull.result` 页数、
    /// 首次应用的历史事件数与重建的消息数。
    pub sync_pulls_sent: usize,
    pub sync_pull_pages: usize,
    pub sync_pull_events: usize,
    pub sync_pull_messages: usize,
    /// R9：收到的 `memory.request` 次数与回发的 `memory.response` 帧数。
    pub memory_requests: usize,
    pub memory_responses: usize,
    /// R11：收到的 `wake.history.request` 次数与回发的 `wake.history.response` 帧数。
    pub wake_history_requests: usize,
    pub wake_history_responses: usize,
}

/// M4.5：单个 bot 的 `sync.pull` 分页任务状态（每 bot 单飞）。
#[derive(Debug, Default, Clone)]
struct PullTask {
    pages_sent: usize,
    awaiting: bool,
    due_at: Option<Instant>,
    after_seq: i64,
}

/// 绑定本地库的 v2-node 会话处理器（M3.3）：应用分配帧 + 续租 + 去抖上报。
pub struct NodeSession {
    db: Db,
    cfg: NodeConfig,
    node_id: String,
    tz_offset_minutes: i32,
    reporter: StateReporter,
    stats: SessionStats,
    /// 节点原始令牌（仅内存，用于解密 `provider.config`；不写 DB/日志）。
    token: String,
    /// 完整 v2bot 配置（M3.5：执行 `turn.prompt` 需要 llm/tools/context 等；未注入时拒绝 turn）。
    v2cfg: Option<V2BotConfig>,
    /// M3.5：活跃 turn run 的取消令牌表。
    active_runs: ActiveRuns,
    /// M3.5：`sync.push` 已发未确认跟踪。
    sync_tracker: SyncTracker,
    /// M4.4：`ask` 权限待决表与出站 `permission.request` 队列（turn 线程与会话循环共享）。
    gate: Arc<PermissionGate>,
    /// M4.5：网关历史拉取任务（按 bot）。
    pulls: BTreeMap<String, PullTask>,
    /// M4.5：连接建立（含每次重连 hello 成功）后是否需对 gateway bot 全量触发一次 pull。
    initial_pull_pending: bool,
    /// M4.5：单轮最多拉取页数（`v2bot.node.syncPullMaxPages`）。
    pull_max_pages: usize,
}

impl NodeSession {
    pub fn new(db: Db, cfg: NodeConfig, node_id: String, tz_offset_minutes: i32) -> Self {
        let reporter = StateReporter::new(cfg.report_schedule);
        let gate = Arc::new(PermissionGate::from_config(&node_id, &cfg));
        let pull_max_pages = cfg.sync_pull_max_pages.max(1) as usize;
        Self {
            db,
            cfg,
            node_id,
            tz_offset_minutes,
            reporter,
            stats: SessionStats::default(),
            token: String::new(),
            v2cfg: None,
            active_runs: ActiveRuns::default(),
            sync_tracker: SyncTracker::new(),
            gate,
            pulls: BTreeMap::new(),
            initial_pull_pending: true,
            pull_max_pages,
        }
    }

    /// M4.5：为某 gateway bot 重新安排一轮 `sync.pull`（从当前 `synced_cursor` 起）。
    fn schedule_pull(&mut self, bot_id: &str, delay: Duration) {
        let after_seq = self.db.synced_cursor(bot_id).unwrap_or(0);
        self.pulls.insert(
            bot_id.to_string(),
            PullTask {
                pages_sent: 0,
                awaiting: false,
                due_at: Some(Instant::now() + delay),
                after_seq,
            },
        );
    }

    /// M4.5：应用一页 `sync.pull.result`，必要时安排下一页（最多 `pull_max_pages` 页/轮）。
    fn handle_pull_result(&mut self, env: &Envelope, now: i64) -> V2Result<()> {
        let mut bot_id = env.bot_id.as_deref().unwrap_or("").trim().to_string();
        if bot_id.is_empty() {
            bot_id = env
                .data
                .get("botId")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string();
        }
        if bot_id.is_empty() {
            return Ok(());
        }
        let outcome = apply_sync_pull_result(&self.db, &bot_id, env, now)?;
        self.stats.sync_pull_pages += 1;
        self.stats.sync_pull_events += outcome.imported;
        self.stats.sync_pull_messages += outcome.messages_created;
        let max_pages = self.pull_max_pages;
        let task = self.pulls.entry(bot_id.clone()).or_default();
        task.awaiting = false;
        task.after_seq = outcome.cursor;
        if outcome.supported && outcome.has_more && task.pages_sent < max_pages {
            task.due_at = Some(Instant::now() + SYNC_PULL_PAGE_DELAY);
        } else {
            self.pulls.remove(&bot_id);
        }
        Ok(())
    }

    /// 权限门快照（测试/诊断用）。
    pub fn permission_gate(&self) -> &PermissionGate {
        &self.gate
    }

    fn sync_permission_stats(&mut self) {
        let stats = self.gate.stats();
        self.stats.permission_requests = stats.requests as usize;
        self.stats.permission_allowed = stats.allowed as usize;
        self.stats.permission_denied = (stats.denied + stats.timeouts + stats.cancelled) as usize;
    }

    /// 注入完整 v2bot 配置（M3.5：`turn.prompt` 执行需要）。
    pub fn with_config(mut self, cfg: V2BotConfig) -> Self {
        self.v2cfg = Some(cfg);
        self
    }

    /// 重置当前连接的同步跟踪（新连接建立时允许立即补发未 ack 事件）。
    pub fn reset_sync_tracker(&mut self) {
        self.sync_tracker.reset();
    }

    /// 注入节点令牌（M3.4：解密 `provider.config` 并派生本地 provider 加密密钥）。
    pub fn with_token(mut self, token: impl Into<String>) -> Self {
        self.token = token.into();
        self
    }

    pub fn db(&self) -> &Db {
        &self.db
    }

    pub fn stats(&self) -> &SessionStats {
        &self.stats
    }

    /// 处理一帧入站消息并返回要回发的帧（M3.3 关注 bot.assign/config/revoke）。
    pub fn apply_frame(&mut self, env: &Envelope, now: i64) -> V2Result<Vec<Envelope>> {
        match env.msg_type {
            MessageType::TurnPrompt => return self.handle_turn_prompt_frame(env, now),
            MessageType::TurnCancel => {
                self.stats.cancels_requested += 1;
                if handle_turn_cancel(&self.active_runs, env).is_some() {
                    self.stats.cancels_matched += 1;
                }
                return Ok(Vec::new());
            }
            MessageType::WakeControl => {
                self.handle_wake_control(env, now)?;
                return Ok(Vec::new());
            }
            MessageType::WakeHistoryRequest => {
                // R11：Web 任务历史页的只读查询（只接受已分配 gateway bot）。
                self.stats.wake_history_requests += 1;
                let frames = super::wake_history::handle_wake_history_request(
                    &self.db,
                    &self.node_id,
                    env,
                    now,
                )?;
                self.stats.wake_history_responses += frames.len();
                return Ok(frames);
            }
            MessageType::PermissionResponse => {
                // M4.4：浏览器答复（经网关转发）路由到等待中的工具执行门；重复/迟到忽略。
                let request_id = env
                    .data
                    .get("requestId")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string();
                let decision = env
                    .data
                    .get("decision")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .to_string();
                let by = env.data.get("by").and_then(Value::as_str).unwrap_or("");
                let _ = self.gate.route_response(&request_id, &decision, by);
                self.sync_permission_stats();
                return Ok(Vec::new());
            }
            MessageType::PermissionRequest => {
                // L9：permission.request 方向为 runtime→gw；入站帧不再处理（无占位响应）。
                return Ok(Vec::new());
            }
            MessageType::SyncAck => {
                let outcome = handle_sync_ack(&self.db, &mut self.sync_tracker, env, now)?;
                self.stats.sync_acks += 1;
                self.stats.sync_acked += outcome.acked;
                return Ok(Vec::new());
            }
            MessageType::SyncPullResult => {
                self.handle_pull_result(env, now)?;
                return Ok(Vec::new());
            }
            MessageType::MemoryRequest => {
                // R9：网关代理的 Web 记忆读写（list/search/add/update/forget），只接受已分配 gateway bot。
                self.stats.memory_requests += 1;
                let frames =
                    super::memory::handle_memory_request(&self.db, &self.node_id, env, now)?;
                self.stats.memory_responses += frames.len();
                return Ok(frames);
            }
            _ => {}
        }
        if matches!(
            env.msg_type,
            MessageType::ProviderConfig | MessageType::ProviderRevoke
        ) {
            let grace_sec = self
                .v2cfg
                .as_ref()
                .map(|c| c.key_rotation_grace_sec)
                .unwrap_or(crate::v2bot::config::DEFAULT_KEY_ROTATION_GRACE_SEC);
            if let Some(outcome) = apply_provider_frame_with_grace(
                &self.db,
                &self.token,
                &self.node_id,
                env,
                now,
                grace_sec,
            )? {
                match outcome.action {
                    ProviderAction::Created | ProviderAction::Updated => {
                        if env.msg_type == MessageType::ProviderConfig {
                            self.stats.providers_applied += 1;
                        }
                    }
                    ProviderAction::Revoked => self.stats.provider_revokes += 1,
                    ProviderAction::Unchanged => self.stats.provider_duplicates += 1,
                    ProviderAction::Stale => self.stats.provider_stale += 1,
                    ProviderAction::Ignored => {}
                }
            }
            return Ok(Vec::new());
        }
        let Some(outcome) =
            apply_bot_frame(&self.db, &self.node_id, env, now, self.tz_offset_minutes)?
        else {
            return Ok(Vec::new());
        };
        let mut frames = Vec::new();
        match outcome.action {
            AssignAction::Created | AssignAction::Updated => match env.msg_type {
                MessageType::BotAssign => self.stats.assigns_applied += 1,
                MessageType::BotConfig => self.stats.configs_applied += 1,
                _ => {}
            },
            AssignAction::Revoked => self.stats.revokes += 1,
            AssignAction::Stale => {
                self.stats.stale_ignored += 1;
                if let Some(bot) = self.db.get_bot(&outcome.bot_id)? {
                    let running = self.db.has_running_wake(&bot.bot_id)?;
                    let data = bot_state_data(&bot, running, now, Some("stale"));
                    frames.push(make_frame(
                        MessageType::BotState,
                        &self.node_id,
                        Some(&bot.bot_id),
                        data,
                        now,
                    ));
                    self.stats.state_frames += 1;
                }
            }
            AssignAction::SkippedLocal => self.stats.local_skipped += 1,
            AssignAction::Unchanged => self.stats.duplicates += 1,
            AssignAction::Ignored => {}
        }
        // M4.5：bot.assign 应用后立即对 gateway bot 触发历史拉取（分页到最新）。
        if env.msg_type == MessageType::BotAssign
            && matches!(
                outcome.action,
                AssignAction::Created | AssignAction::Updated | AssignAction::Unchanged
            )
        {
            self.schedule_pull(&outcome.bot_id, Duration::ZERO);
        }
        Ok(frames)
    }

    /// R10：`wake.control`（pause / resume / rerun）——本地暂停、恢复与重跑排队。
    fn handle_wake_control(&mut self, env: &Envelope, now: i64) -> V2Result<()> {
        let bot_id = env
            .bot_id
            .as_deref()
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(str::to_string)
            .or_else(|| {
                env.data
                    .get("botId")
                    .and_then(Value::as_str)
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .map(str::to_string)
            })
            .unwrap_or_default();
        let action = env
            .data
            .get("action")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .to_string();
        if bot_id.is_empty() || self.db.get_bot(&bot_id)?.is_none() {
            self.stats.wake_control_rejected += 1;
            return Ok(());
        }
        let reason = env
            .data
            .get("reason")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim()
            .chars()
            .take(200)
            .collect::<String>();
        match action.as_str() {
            "pause" => {
                self.db.set_bot_paused(&bot_id, true, &reason, now)?;
                self.stats.wake_controls += 1;
            }
            "resume" => {
                self.db.set_bot_paused(&bot_id, false, "", now)?;
                self.stats.wake_controls += 1;
            }
            "rerun" => {
                let wake_id = env
                    .data
                    .get("wakeId")
                    .and_then(Value::as_str)
                    .unwrap_or("")
                    .trim()
                    .to_string();
                let text = if wake_id.is_empty() {
                    String::new()
                } else {
                    self.db
                        .get_wake_run(&wake_id)?
                        .and_then(|r| r.trigger_text)
                        .unwrap_or_default()
                };
                let queue_id = format!("{bot_id}:rq:{now}:{}", self.stats.wake_controls);
                self.db.enqueue_wake(
                    &queue_id,
                    &bot_id,
                    "rerun",
                    None,
                    &text,
                    if wake_id.is_empty() {
                        None
                    } else {
                        Some(wake_id.as_str())
                    },
                    now,
                )?;
                self.stats.wake_controls += 1;
            }
            _ => {
                self.stats.wake_control_rejected += 1;
            }
        }
        Ok(())
    }

    fn handle_turn_prompt_frame(&mut self, env: &Envelope, now: i64) -> V2Result<Vec<Envelope>> {
        let Some(v2cfg) = self.v2cfg.clone() else {
            self.stats.prompt_rejected += 1;
            let bot_id = super::turn_handler::prompt_bot_id(env);
            let session_id = env.session_id.clone().unwrap_or_default();
            let key = super::turn_handler::prompt_idempotency_key(env, &bot_id, &session_id);
            if !bot_id.is_empty() {
                let _ = super::turn_handler::emit_terminal_only(
                    &self.db,
                    &bot_id,
                    &session_id,
                    &key,
                    "failed",
                    "turn_unavailable",
                    now,
                );
            }
            return Ok(Vec::new());
        };
        let outcome = handle_turn_prompt(
            &self.db,
            &v2cfg,
            &self.token,
            &self.active_runs,
            Some(Arc::clone(&self.gate)),
            env,
            now,
        )?;
        match outcome.action {
            PromptAction::Accepted => self.stats.prompts_accepted += 1,
            PromptAction::Duplicate => self.stats.prompt_duplicates += 1,
            PromptAction::Rejected => self.stats.prompt_rejected += 1,
            PromptAction::Queued => self.stats.prompt_queued += 1,
        }
        Ok(Vec::new())
    }

    /// 构造本批 `sync.push` 帧（有待上送的 `turn.event` 时）。
    pub fn build_sync_frames(&mut self, now: i64) -> V2Result<Vec<Envelope>> {
        let mut frames = build_sync_pushes(&self.db, &self.node_id, &mut self.sync_tracker, now)?;
        for frame in &frames {
            self.stats.sync_pushes += 1;
            if let Some(items) = frame.data.get("events").and_then(Value::as_array) {
                self.stats.sync_events_sent += items.len();
            }
        }
        // M4.5：到期的 `sync.pull` 请求（每 bot 单飞，收到 result 后再决定下一页）。
        let now_inst = Instant::now();
        let due: Vec<(String, i64)> = self
            .pulls
            .iter_mut()
            .filter_map(|(bot, task)| {
                if task.awaiting {
                    return None;
                }
                match task.due_at {
                    Some(at) if at <= now_inst => {
                        task.awaiting = true;
                        task.pages_sent += 1;
                        task.due_at = None;
                        Some((bot.clone(), task.after_seq))
                    }
                    _ => None,
                }
            })
            .collect();
        for (bot, after_seq) in due {
            frames.push(build_sync_pull(
                &self.node_id,
                &bot,
                after_seq,
                SYNC_PULL_LIMIT_MAX,
            ));
            self.stats.sync_pulls_sent += 1;
        }
        // M4.4：`ask` 待决的 permission.request 帧随轮询出站（不写 outbox，live-only）。
        let mut permission_frames = self.gate.drain_outbound();
        frames.append(&mut permission_frames);
        self.sync_permission_stats();
        Ok(frames)
    }

    /// `node.hello.data.resumeCursor` 来源：本地 `node_cursor` 最新已确认 outbox id。
    pub fn hello_data(&mut self) -> Option<Value> {
        match self.db.latest_node_cursor() {
            Ok(Some((bot_id, last_id))) if last_id > 0 => Some(json!({
                "resumeCursor": {
                    "botId": bot_id,
                    "lastAckedOutboxId": last_id,
                }
            })),
            _ => None,
        }
    }

    /// 心跳/周期钩子：续租本地 gateway bot 租约，并生成去抖后的状态/计划上报帧。
    pub fn tick(&mut self, now: i64) -> V2Result<Vec<Envelope>> {
        self.db
            .renew_node_leases(&self.node_id, now, self.cfg.lease_grace_sec as i64)?;
        // M4.5：每次连接建立（hello 成功）后，对每个已分配 gateway bot 触发一轮历史拉取。
        if self.initial_pull_pending {
            self.initial_pull_pending = false;
            let bots = self.db.list_node_gateway_bots(&self.node_id)?;
            for bot in bots {
                if !self.pulls.contains_key(&bot.bot_id) {
                    self.schedule_pull(&bot.bot_id, Duration::ZERO);
                }
            }
        }
        let frames = self.reporter.collect_frames(&self.db, &self.node_id, now)?;
        for frame in &frames {
            match frame.msg_type {
                MessageType::BotState => self.stats.state_frames += 1,
                MessageType::ScheduleReport => self.stats.schedule_frames += 1,
                _ => {}
            }
        }
        Ok(frames)
    }
}

impl SessionHandler for NodeSession {
    fn handle_frame(&mut self, env: &Envelope, now: i64) -> Result<Vec<Envelope>, NodeError> {
        self.apply_frame(env, now)
            .map_err(|err| NodeError::Protocol(format!("session handler: {err}")))
    }

    fn hello_data(&mut self) -> Option<Value> {
        NodeSession::hello_data(self)
    }

    fn poll_outbound(&mut self, now: i64) -> Result<Vec<Envelope>, NodeError> {
        self.build_sync_frames(now)
            .map_err(|err| NodeError::Protocol(format!("session sync: {err}")))
    }

    fn on_disconnect(&mut self) {
        self.sync_tracker.reset();
        self.reporter.reset();
        // M4.5：重连后重新拉取一轮（断线期间网关可能有新事件）。
        self.pulls.clear();
        self.initial_pull_pending = true;
    }

    fn on_tick(&mut self, now: i64) -> Result<Vec<Envelope>, NodeError> {
        self.tick(now).map_err(|err| match err {
            V2Error::Config(msg) | V2Error::Db(msg) => {
                NodeError::Protocol(format!("session tick: {msg}"))
            }
            other => NodeError::Protocol(format!("session tick: {other}")),
        })
    }
}
