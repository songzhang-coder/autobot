//! O6a / R14：本地用量汇总、费用估算（按 token × 可配置价格表）与每 bot 日/月预算判定。
//!
//! 口径（与 `docs/v2.md` / `docs/llm-config.md` 一致）：
//! - 费用只做**估算**：按 `v2bot.pricing` 的 **USD per 1M tokens** 价格 × token 数；
//!   `est_cost_micro` 以 micro-USD（1e-6 USD）存储，四舍五入取整；不是 provider 账单；
//! - 默认价格表为空：只统计 token，`est_cost_micro = NULL`，输出标注「未配置价格」；
//! - 缓存 token：`prompt_tokens_details.cached_tokens` 是 `prompt_tokens` 的子集，
//!   按 `cachedPer1M` 单独计价（缺省按 `inPer1M`），其余输入按 `inPer1M`；
//! - 预算：`dailyTokens` / `monthlyTokens` 按 `in_tokens + out_tokens` 计（cached 不重复计）；
//!   `dailyMicros` / `monthlyMicros` 按已配置价格行的 `est_cost_micro` 合计计；
//!   达到上限（`>=`）即暂停唤醒，下一周期（次日/次月）自然恢复；0 或缺省 = 不限。

use std::collections::BTreeSet;
use std::path::Path;

use serde_json::{json, Value};
use time::{Date, Month, OffsetDateTime, Time, UtcOffset};

use super::config::{PricingConfig, V2BotConfig};
use super::db::{self, Db, LlmUsageTotals};
use super::llm::TokenUsage;
use super::{V2Error, V2Result};

/// `v2bot.pricing` 的价格单位说明（JSON/text 输出共用）。
pub const PRICING_UNIT: &str = "USD per 1M tokens（est_cost_micro 以 micro-USD 存储）";
pub const NOTE_PRICED: &str = "费用为按 token × v2bot.pricing 估算（不是 provider 账单）；缓存 token 按 cachedPer1M 单独计价（缺省按 inPer1M）";
pub const NOTE_UNPRICED: &str = "未配置价格：只统计 token，estCostMicro 为 null；在 v2bot.pricing 配置模型价格后新产生的调用才会估算费用";

fn fixed_offset(tz_offset_minutes: i32) -> UtcOffset {
    let secs = (tz_offset_minutes as i32).saturating_mul(60);
    UtcOffset::from_whole_seconds(secs).unwrap_or(UtcOffset::UTC)
}

fn local_date(now: i64, tz_offset_minutes: i32) -> Date {
    let ts = OffsetDateTime::from_unix_timestamp(now).unwrap_or(OffsetDateTime::UNIX_EPOCH);
    ts.to_offset(fixed_offset(tz_offset_minutes)).date()
}

fn midnight_ts(date: Date, tz_offset_minutes: i32) -> i64 {
    date.with_time(Time::MIDNIGHT)
        .assume_offset(fixed_offset(tz_offset_minutes))
        .unix_timestamp()
}

fn month_first(year: i32, month: u8) -> Date {
    let m = Month::try_from(month).unwrap_or(Month::January);
    Date::from_calendar_date(year, m, 1)
        .unwrap_or_else(|_| Date::from_calendar_date(1970, Month::January, 1).expect("epoch"))
}

fn shift_month(year: i32, month: u8, back: i64) -> (i32, u8) {
    let total = (year as i64) * 12 + (month as i64 - 1) - back;
    let y = total.div_euclid(12) as i32;
    let m = total.rem_euclid(12) as u8 + 1;
    (y, m)
}

/// 当前时区偏移下的「今天」窗口 `[start, end)`（固定偏移无 DST，长度 86400 秒）。
pub fn day_bounds(now: i64, tz_offset_minutes: i32) -> (i64, i64) {
    let date = local_date(now, tz_offset_minutes);
    let start = midnight_ts(date, tz_offset_minutes);
    (start, start + 86_400)
}

/// 当前时区偏移下的「本月」窗口 `[start, end)`。
pub fn month_bounds(now: i64, tz_offset_minutes: i32) -> (i64, i64) {
    let date = local_date(now, tz_offset_minutes);
    let month = u8::from(date.month());
    let start = midnight_ts(month_first(date.year(), month), tz_offset_minutes);
    let (ny, nm) = shift_month(date.year(), month, -1);
    let end = midnight_ts(month_first(ny, nm), tz_offset_minutes);
    (start, end)
}

/// O6a / R14：按 token × 价格表估算一次调用费用（micro-USD）；模型未配置价格返回 `None`。
pub fn estimate_cost_micro(
    pricing: &PricingConfig,
    model: &str,
    usage: &TokenUsage,
) -> Option<i64> {
    let price = pricing.price_for(model)?;
    let prompt = usage.prompt_tokens.max(0);
    let cached = usage.cached_tokens.clamp(0, prompt);
    let uncached = (prompt - cached) as f64;
    let cached_f = cached as f64;
    let out = usage.completion_tokens.max(0) as f64;
    let cached_price = price.cached_per_1m.unwrap_or(price.in_per_1m);
    // tokens × (USD / 1M tokens) = USD；× 1e6 = micro-USD → 数值上等于 tokens × 单价。
    let micros = uncached * price.in_per_1m + cached_f * cached_price + out * price.out_per_1m;
    if !micros.is_finite() || micros < 0.0 {
        return None;
    }
    Some(micros.round() as i64)
}

fn fmt_micro(micros: i64) -> String {
    format!(
        "{micros} micro-USD（约 ${:.4}）",
        micros as f64 / 1_000_000.0
    )
}

/// 预算判定：达到任一上限返回可读中文原因（用于 `wake_runs.last_error`），否则 `None`。
///
/// 只读；`now` 的日/月边界按 `cfg.tz_offset_minutes` 计算。
pub fn check_budget(
    db: &Db,
    cfg: &V2BotConfig,
    bot_id: &str,
    now: i64,
) -> V2Result<Option<String>> {
    let budget = &cfg.budget;
    if budget.is_unlimited() {
        return Ok(None);
    }
    let tz = cfg.tz_offset_minutes;
    let (d_start, d_end) = day_bounds(now, tz);
    let (m_start, m_end) = month_bounds(now, tz);
    let day = db.llm_usage_totals(Some(bot_id), None, d_start, d_end)?;
    let month = db.llm_usage_totals(Some(bot_id), None, m_start, m_end)?;
    let day_tokens = day.total_tokens();
    let month_tokens = month.total_tokens();
    if budget.daily_tokens > 0 && day_tokens >= budget.daily_tokens {
        return Ok(Some(format!(
            "预算已用尽：今日 token 用量 {day_tokens} 已达每日上限 {}（唤醒已暂停，下一周期自动恢复）",
            budget.daily_tokens
        )));
    }
    if budget.monthly_tokens > 0 && month_tokens >= budget.monthly_tokens {
        return Ok(Some(format!(
            "预算已用尽：本月 token 用量 {month_tokens} 已达每月上限 {}（唤醒已暂停，下一周期自动恢复）",
            budget.monthly_tokens
        )));
    }
    if budget.daily_micros > 0 {
        let used = db.llm_usage_cost_micro_sum(Some(bot_id), d_start, d_end)?;
        if used >= budget.daily_micros {
            return Ok(Some(format!(
                "预算已用尽：今日估算费用 {} 已达每日上限 {}（唤醒已暂停，下一周期自动恢复）",
                fmt_micro(used),
                fmt_micro(budget.daily_micros)
            )));
        }
    }
    if budget.monthly_micros > 0 {
        let used = db.llm_usage_cost_micro_sum(Some(bot_id), m_start, m_end)?;
        if used >= budget.monthly_micros {
            return Ok(Some(format!(
                "预算已用尽：本月估算费用 {} 已达每月上限 {}（唤醒已暂停，下一周期自动恢复）",
                fmt_micro(used),
                fmt_micro(budget.monthly_micros)
            )));
        }
    }
    Ok(None)
}

/// `--v2-usage` 的统计窗口：默认当月；`Day(N)`/`Month(N)` 表示向前偏移 N 天/月（0 = 今天/本月）。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum UsageWindow {
    CurrentMonth,
    Day(u32),
    Month(u32),
}

impl UsageWindow {
    pub fn kind(self) -> &'static str {
        match self {
            UsageWindow::CurrentMonth | UsageWindow::Month(_) => "month",
            UsageWindow::Day(_) => "day",
        }
    }

    pub fn offset(self) -> u32 {
        match self {
            UsageWindow::CurrentMonth => 0,
            UsageWindow::Day(n) | UsageWindow::Month(n) => n,
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct WindowInfo {
    pub kind: &'static str,
    pub offset: u32,
    pub label: String,
    pub from: i64,
    pub to: i64,
}

/// 解析窗口为绝对秒区间与可读标签（`YYYY-MM-DD` / `YYYY-MM`）。
pub fn resolve_window(now: i64, tz_offset_minutes: i32, window: UsageWindow) -> WindowInfo {
    let off = fixed_offset(tz_offset_minutes);
    match window {
        UsageWindow::Day(days_back) => {
            let base = OffsetDateTime::from_unix_timestamp(now)
                .unwrap_or(OffsetDateTime::UNIX_EPOCH)
                .to_offset(off);
            let date = base.date() - time::Duration::days(days_back as i64);
            let start = midnight_ts(date, tz_offset_minutes);
            WindowInfo {
                kind: "day",
                offset: days_back,
                label: format!(
                    "{:04}-{:02}-{:02}",
                    date.year(),
                    u8::from(date.month()),
                    date.day()
                ),
                from: start,
                to: start + 86_400,
            }
        }
        UsageWindow::CurrentMonth | UsageWindow::Month(_) => {
            let date = local_date(now, tz_offset_minutes);
            let back = window.offset() as i64;
            let (y, m) = shift_month(date.year(), u8::from(date.month()), back);
            let start = midnight_ts(month_first(y, m), tz_offset_minutes);
            let (ny, nm) = shift_month(y, m, -1);
            let end = midnight_ts(month_first(ny, nm), tz_offset_minutes);
            WindowInfo {
                kind: "month",
                offset: window.offset(),
                label: format!("{y:04}-{m:02}"),
                from: start,
                to: end,
            }
        }
    }
}

#[derive(Debug, Clone, PartialEq)]
pub struct BotBudgetReport {
    pub daily_tokens: i64,
    pub monthly_tokens: i64,
    pub daily_micros: i64,
    pub monthly_micros: i64,
    pub today_tokens: i64,
    pub month_tokens: i64,
    pub today_micros: i64,
    pub month_micros: i64,
}

impl BotBudgetReport {
    pub fn daily_tokens_pct(&self) -> Option<f64> {
        pct(self.today_tokens, self.daily_tokens)
    }
    pub fn monthly_tokens_pct(&self) -> Option<f64> {
        pct(self.month_tokens, self.monthly_tokens)
    }
    pub fn daily_micros_pct(&self) -> Option<f64> {
        pct(self.today_micros, self.daily_micros)
    }
    pub fn monthly_micros_pct(&self) -> Option<f64> {
        pct(self.month_micros, self.monthly_micros)
    }
}

fn pct(used: i64, limit: i64) -> Option<f64> {
    if limit <= 0 {
        return None;
    }
    Some(((used as f64) * 100.0 / (limit as f64) * 10.0).round() / 10.0)
}

fn fmt_pct(p: Option<f64>) -> String {
    match p {
        None => "-".to_string(),
        Some(v) if (v.fract()).abs() < 1e-9 => format!("{}", v as i64),
        Some(v) => format!("{v:.1}"),
    }
}

#[derive(Debug, Clone, PartialEq)]
pub struct BotUsageRow {
    pub bot_id: String,
    pub totals: LlmUsageTotals,
    pub budget: BotBudgetReport,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ModelUsageRow {
    pub model: String,
    pub totals: LlmUsageTotals,
}

#[derive(Debug, Clone)]
pub struct UsageReport {
    pub schema_version: i64,
    pub db_path: String,
    pub config_source: String,
    pub window: WindowInfo,
    pub pricing_configured: bool,
    pub pricing_models: Vec<String>,
    pub totals: LlmUsageTotals,
    pub by_bot: Vec<BotUsageRow>,
    pub by_model: Vec<ModelUsageRow>,
}

fn totals_json(t: &LlmUsageTotals) -> Value {
    json!({
        "rows": t.rows,
        "inTokens": t.in_tokens,
        "outTokens": t.out_tokens,
        "cachedTokens": t.cached_tokens,
        "totalTokens": t.total_tokens(),
        "estCostMicro": t.est_cost_micro,
        "unpricedRows": t.unpriced_rows,
    })
}

impl UsageReport {
    pub fn note(&self) -> &'static str {
        if self.pricing_configured {
            NOTE_PRICED
        } else {
            NOTE_UNPRICED
        }
    }

    pub fn to_value(&self) -> Value {
        let bots: Vec<Value> = self
            .by_bot
            .iter()
            .map(|b| {
                let t = &b.totals;
                let budget = &b.budget;
                json!({
                    "botId": b.bot_id,
                    "rows": t.rows,
                    "inTokens": t.in_tokens,
                    "outTokens": t.out_tokens,
                    "cachedTokens": t.cached_tokens,
                    "totalTokens": t.total_tokens(),
                    "estCostMicro": t.est_cost_micro,
                    "unpricedRows": t.unpriced_rows,
                    "budget": {
                        "dailyTokens": budget.daily_tokens,
                        "monthlyTokens": budget.monthly_tokens,
                        "dailyMicros": budget.daily_micros,
                        "monthlyMicros": budget.monthly_micros,
                        "todayTokens": budget.today_tokens,
                        "monthTokens": budget.month_tokens,
                        "todayMicros": budget.today_micros,
                        "monthMicros": budget.month_micros,
                        "dailyTokensPct": budget.daily_tokens_pct(),
                        "monthlyTokensPct": budget.monthly_tokens_pct(),
                        "dailyMicrosPct": budget.daily_micros_pct(),
                        "monthlyMicrosPct": budget.monthly_micros_pct(),
                    },
                })
            })
            .collect();
        let models: Vec<Value> = self
            .by_model
            .iter()
            .map(|m| {
                let mut v = totals_json(&m.totals);
                v["model"] = Value::String(m.model.clone());
                v
            })
            .collect();
        json!({
            "schemaVersion": self.schema_version,
            "dbPath": self.db_path,
            "configSource": self.config_source,
            "window": {
                "kind": self.window.kind,
                "offset": self.window.offset,
                "label": self.window.label,
                "from": self.window.from,
                "to": self.window.to,
            },
            "pricing": {
                "configured": self.pricing_configured,
                "models": self.pricing_models,
                "unit": PRICING_UNIT,
                "note": self.note(),
            },
            "totals": totals_json(&self.totals),
            "byBot": bots,
            "byModel": models,
        })
    }

    pub fn to_text(&self) -> String {
        let mut lines = Vec::new();
        lines.push(format!("schemaVersion={}", self.schema_version));
        lines.push(format!("dbPath={}", self.db_path));
        lines.push(format!("configSource={}", self.config_source));
        lines.push(format!(
            "window: kind={} offset={} label={} from={} to={}",
            self.window.kind,
            self.window.offset,
            self.window.label,
            self.window.from,
            self.window.to
        ));
        lines.push(format!(
            "pricing: configured={} models={} unit={}",
            self.pricing_configured,
            if self.pricing_models.is_empty() {
                "-".to_string()
            } else {
                self.pricing_models.join(",")
            },
            PRICING_UNIT
        ));
        lines.push(format!("pricingNote: {}", self.note()));
        let cost_text = |est: Option<i64>| match est {
            Some(v) => v.to_string(),
            None => "未配置价格".to_string(),
        };
        lines.push(format!(
            "totals: rows={} inTokens={} outTokens={} cachedTokens={} totalTokens={} estCostMicro={} unpricedRows={}",
            self.totals.rows,
            self.totals.in_tokens,
            self.totals.out_tokens,
            self.totals.cached_tokens,
            self.totals.total_tokens(),
            cost_text(self.totals.est_cost_micro),
            self.totals.unpriced_rows
        ));
        lines.push(format!("byBot: {}", self.by_bot.len()));
        for b in &self.by_bot {
            let t = &b.totals;
            lines.push(format!(
                "  {}: rows={} inTokens={} outTokens={} cachedTokens={} totalTokens={} estCostMicro={} unpricedRows={}",
                b.bot_id,
                t.rows,
                t.in_tokens,
                t.out_tokens,
                t.cached_tokens,
                t.total_tokens(),
                cost_text(t.est_cost_micro),
                t.unpriced_rows
            ));
            let budget = &b.budget;
            lines.push(format!(
                "    budget: dailyTokens={} dailyUsedTokens={} dailyTokensPct={} monthlyTokens={} monthlyUsedTokens={} monthlyTokensPct={} dailyMicros={} dailyUsedMicros={} dailyMicrosPct={} monthlyMicros={} monthlyUsedMicros={} monthlyMicrosPct={}",
                budget.daily_tokens,
                budget.today_tokens,
                fmt_pct(budget.daily_tokens_pct()),
                budget.monthly_tokens,
                budget.month_tokens,
                fmt_pct(budget.monthly_tokens_pct()),
                budget.daily_micros,
                budget.today_micros,
                fmt_pct(budget.daily_micros_pct()),
                budget.monthly_micros,
                budget.month_micros,
                fmt_pct(budget.monthly_micros_pct()),
            ));
        }
        lines.push(format!("byModel: {}", self.by_model.len()));
        for m in &self.by_model {
            let t = &m.totals;
            lines.push(format!(
                "  {}: rows={} inTokens={} outTokens={} cachedTokens={} totalTokens={} estCostMicro={} unpricedRows={}",
                m.model,
                t.rows,
                t.in_tokens,
                t.out_tokens,
                t.cached_tokens,
                t.total_tokens(),
                cost_text(t.est_cost_micro),
                t.unpriced_rows
            ));
        }
        lines.join("\n")
    }
}

fn empty_window(now: i64, tz: i32, window: UsageWindow) -> WindowInfo {
    resolve_window(now, tz, window)
}

/// 只读汇总用量：DB 不存在时返回 schemaVersion=0 的空报告（不创建库/目录/锁）。
pub fn collect_usage(
    config_path: &str,
    cfg: &V2BotConfig,
    bot_filter: Option<&str>,
    window: UsageWindow,
    now: i64,
) -> V2Result<UsageReport> {
    let db_path = cfg.db_path.clone();
    let pricing_configured = !cfg.pricing.is_empty();
    let pricing_models: Vec<String> = cfg.pricing.models.keys().cloned().collect();
    let info = empty_window(now, cfg.tz_offset_minutes, window);
    let window_info = WindowInfo {
        kind: info.kind,
        offset: info.offset,
        label: info.label,
        from: info.from,
        to: info.to,
    };
    let mut report = UsageReport {
        schema_version: 0,
        db_path: db_path.clone(),
        config_source: config_path.to_string(),
        window: window_info.clone(),
        pricing_configured,
        pricing_models,
        totals: LlmUsageTotals::default(),
        by_bot: Vec::new(),
        by_model: Vec::new(),
    };
    if db_path == ":memory:" || !Path::new(&db_path).exists() {
        return Ok(report);
    }
    let db = Db::open_readonly(&db_path)?;
    let version = db.schema_version()?;
    if version > db::SCHEMA_VERSION {
        return Err(V2Error::Db(format!(
            "db schema version {version} is newer than supported {}",
            db::SCHEMA_VERSION
        )));
    }
    if version < db::SCHEMA_VERSION {
        return Err(V2Error::Db(format!(
            "db schema version {version} needs migration to {}（请先运行 --v2-daemon 或 --v2-selftest 完成迁移）",
            db::SCHEMA_VERSION
        )));
    }
    report.schema_version = version;
    let bot_filter = bot_filter.map(str::trim).filter(|s| !s.is_empty());
    let rows = db.llm_usage_rows(bot_filter, window_info.from, window_info.to)?;
    let mut bots = BTreeSet::new();
    let mut models = BTreeSet::new();
    for row in &rows {
        bots.insert(row.bot_id.clone());
        models.insert(row.model.clone());
    }
    report.totals = db.llm_usage_totals(bot_filter, None, window_info.from, window_info.to)?;
    let tz = cfg.tz_offset_minutes;
    let (d_start, d_end) = day_bounds(now, tz);
    let (m_start, m_end) = month_bounds(now, tz);
    for bot_id in bots {
        let totals = db.llm_usage_totals(Some(&bot_id), None, window_info.from, window_info.to)?;
        let day = db.llm_usage_totals(Some(&bot_id), None, d_start, d_end)?;
        let month = db.llm_usage_totals(Some(&bot_id), None, m_start, m_end)?;
        let today_micros = db.llm_usage_cost_micro_sum(Some(&bot_id), d_start, d_end)?;
        let month_micros = db.llm_usage_cost_micro_sum(Some(&bot_id), m_start, m_end)?;
        report.by_bot.push(BotUsageRow {
            bot_id,
            totals,
            budget: BotBudgetReport {
                daily_tokens: cfg.budget.daily_tokens,
                monthly_tokens: cfg.budget.monthly_tokens,
                daily_micros: cfg.budget.daily_micros,
                monthly_micros: cfg.budget.monthly_micros,
                today_tokens: day.total_tokens(),
                month_tokens: month.total_tokens(),
                today_micros,
                month_micros,
            },
        });
    }
    for model in models {
        let totals =
            db.llm_usage_totals(bot_filter, Some(&model), window_info.from, window_info.to)?;
        report.by_model.push(ModelUsageRow { model, totals });
    }
    Ok(report)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::v2bot::config::ModelPrice;

    fn usage(prompt: i64, completion: i64, cached: i64) -> TokenUsage {
        TokenUsage {
            prompt_tokens: prompt,
            completion_tokens: completion,
            cached_tokens: cached,
        }
    }

    #[test]
    fn day_and_month_bounds_respect_tz_offset() {
        // 2027-01-15 08:00 UTC；tz=+480 → 16:00 同日。
        let now = 1_800_000_000i64;
        let (start, end) = day_bounds(now, 480);
        assert_eq!(end - start, 86_400);
        assert_eq!(start, 1_799_942_400);
        // 月初：2027-01-01 00:00 +08:00 = 2026-12-31 16:00 UTC。
        let (ms, me) = month_bounds(now, 480);
        assert_eq!(me - ms, 31 * 86_400);
        assert!(ms <= now && now < me);
    }

    #[test]
    fn estimate_cost_handles_cached_and_unpriced() {
        let mut pricing = PricingConfig::default();
        assert_eq!(estimate_cost_micro(&pricing, "m", &usage(100, 10, 0)), None);
        pricing.models.insert(
            "m".into(),
            ModelPrice {
                in_per_1m: 2.0,
                out_per_1m: 8.0,
                cached_per_1m: Some(1.0),
            },
        );
        // 非缓存 80×2 + 缓存 20×1 + 输出 10×8 = 260。
        assert_eq!(
            estimate_cost_micro(&pricing, "m", &usage(100, 10, 20)),
            Some(260)
        );
        // cached 超过 prompt 时按 prompt 封顶。
        assert_eq!(
            estimate_cost_micro(&pricing, "m", &usage(10, 0, 99)),
            Some(10)
        );
    }

    #[test]
    fn resolve_window_day_and_month_offsets() {
        let now = 1_800_000_000i64; // 2027-01-15 08:00 UTC
        let d0 = resolve_window(now, 0, UsageWindow::Day(0));
        assert_eq!(
            (d0.kind, d0.offset, d0.label.as_str()),
            ("day", 0, "2027-01-15")
        );
        let d1 = resolve_window(now, 0, UsageWindow::Day(1));
        assert_eq!(d1.label, "2027-01-14");
        let m0 = resolve_window(now, 0, UsageWindow::Month(0));
        assert_eq!((m0.kind, m0.label.as_str()), ("month", "2027-01"));
        let m1 = resolve_window(now, 0, UsageWindow::Month(1));
        assert_eq!(m1.label, "2026-12");
        let cur = resolve_window(now, 0, UsageWindow::CurrentMonth);
        assert_eq!(cur.label, "2027-01");
    }
}
