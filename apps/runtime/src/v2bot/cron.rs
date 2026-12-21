//! 5 字段 cron 解析与下次到期计算（M1 子集，语义对齐网关 `store/wake_cron.go` / robfig cron）。
//!
//! 支持：`*`、单个数字、范围 `a-b`、列表 `a,b`、步长 `*/n` / `a-b/n`。
//! 不支持：秒字段、`@every`、月份/星期英文名、`?`、`L/W/#`。
//! DOM 与 DOW 同时被限定时按 robfig 语义取 OR（任一命中即触发）；任一为 `*` 时取 AND。
//! 时区：条目里的 `tz` 支持 `UTC`/`Z`/`+HH:MM`/`-HH:MM` 与别名 `Asia/Shanghai`（+480），
//! 其它值（如无效时区）在配置阶段报错、运行期记录并跳过；不处理夏令时。

use serde_json::Value;

use super::{format_ts, now_secs, V2Error, V2Result};

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CronEntry {
    pub id: String,
    pub expr: String,
    pub tz: String,
    pub text: String,
}

/// 解析 `bots.wake_cron` 的 JSON 数组；与网关一致：非法/缺字段条目跳过、按 id 去重。
pub fn parse_wake_cron(raw: &str) -> Vec<CronEntry> {
    let raw = raw.trim();
    if raw.is_empty() {
        return Vec::new();
    }
    let Ok(Value::Array(items)) = serde_json::from_str::<Value>(raw) else {
        return Vec::new();
    };
    let mut out = Vec::new();
    for item in items {
        let id = item.get("id").and_then(Value::as_str).unwrap_or("").trim();
        let expr = item
            .get("expr")
            .and_then(Value::as_str)
            .unwrap_or("")
            .trim();
        if id.is_empty() || expr.is_empty() {
            continue;
        }
        if out.iter().any(|e: &CronEntry| e.id == id) {
            continue;
        }
        out.push(CronEntry {
            id: id.to_string(),
            expr: expr.to_string(),
            tz: item
                .get("tz")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string(),
            text: item
                .get("text")
                .and_then(Value::as_str)
                .unwrap_or("")
                .trim()
                .to_string(),
        });
    }
    out
}

/// 校验一条 cron 配置（id 非空、5 字段表达式合法、tz 可识别；tz 空表示用全局偏移）。
pub fn validate_entry(entry: &CronEntry) -> V2Result<()> {
    if entry.id.trim().is_empty() {
        return Err(V2Error::Cron("cron entry id is empty".into()));
    }
    parse_expr(&entry.expr)?;
    if !entry.tz.trim().is_empty() && parse_tz_offset(&entry.tz).is_none() {
        return Err(V2Error::Cron(format!("cron tz is invalid: {}", entry.tz)));
    }
    Ok(())
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct Field {
    min: u32,
    max: u32,
    allowed: [bool; 64],
    /// 原始字段是否为通配（robfig 的 starBit 语义：`*`、`*/n` 或以 `*` 开头的列表项）。
    star: bool,
}

impl Field {
    fn all(min: u32, max: u32) -> Self {
        let mut allowed = [false; 64];
        for v in min..=max {
            allowed[v as usize] = true;
        }
        Self {
            min,
            max,
            allowed,
            star: false,
        }
    }

    fn matches(&self, v: u32) -> bool {
        v < 64 && self.allowed[v as usize]
    }

    fn set(&mut self, v: u32) -> Result<(), String> {
        if v < self.min || v > self.max {
            return Err(format!("value {v} out of range {}..{}", self.min, self.max));
        }
        self.allowed[v as usize] = true;
        Ok(())
    }
}

#[derive(Debug, Clone)]
pub struct CronSpec {
    minute: Field,
    hour: Field,
    dom: Field,
    month: Field,
    dow: Field,
}

pub fn parse_expr(expr: &str) -> V2Result<CronSpec> {
    let parts: Vec<&str> = expr.split_whitespace().collect();
    if parts.len() != 5 {
        return Err(V2Error::Cron(format!(
            "cron expr must be 5 fields, got {}: {expr}",
            parts.len()
        )));
    }
    Ok(CronSpec {
        minute: parse_field(parts[0], 0, 59)?,
        hour: parse_field(parts[1], 0, 23)?,
        dom: parse_field(parts[2], 1, 31)?,
        month: parse_field(parts[3], 1, 12)?,
        dow: parse_field(parts[4], 0, 7)?,
    })
}

fn parse_field(raw: &str, min: u32, max: u32) -> V2Result<Field> {
    if raw.is_empty() {
        return Err(V2Error::Cron("empty cron field".into()));
    }
    let mut field = Field::all(min, max);
    // 先清空，再按项填充。
    field.allowed = [false; 64];
    field.star = raw.split(',').any(|item| item.trim().starts_with('*'));
    for item in raw.split(',') {
        let item = item.trim();
        if item.is_empty() {
            return Err(V2Error::Cron(format!("empty cron list item in {raw}")));
        }
        let (range_part, step) = match item.split_once('/') {
            Some((r, s)) => {
                let step: u32 = s
                    .parse()
                    .map_err(|_| V2Error::Cron(format!("bad cron step {s}")))?;
                if step == 0 {
                    return Err(V2Error::Cron("cron step must be > 0".into()));
                }
                (r, step)
            }
            None => (item, 1),
        };
        let (start, end) = match range_part {
            "*" => (min, max),
            _ => match range_part.split_once('-') {
                Some((a, b)) => {
                    let a: u32 = a
                        .parse()
                        .map_err(|_| V2Error::Cron(format!("bad cron value {a}")))?;
                    let b: u32 = b
                        .parse()
                        .map_err(|_| V2Error::Cron(format!("bad cron value {b}")))?;
                    (a, b)
                }
                None => {
                    let v: u32 = range_part
                        .parse()
                        .map_err(|_| V2Error::Cron(format!("bad cron value {range_part}")))?;
                    (v, v)
                }
            },
        };
        if start > end {
            return Err(V2Error::Cron(format!(
                "cron range {start}-{end} is reversed"
            )));
        }
        let mut v = start;
        while v <= end {
            // 星期 7 等价于 0（与 robfig/cron 一致）。
            let value = if max == 7 && v == 7 { 0 } else { v };
            field
                .set(value)
                .map_err(|e| V2Error::Cron(format!("{e} in {raw}")))?;
            v = match v.checked_add(step) {
                Some(next) => next,
                None => break,
            };
        }
    }
    if field.allowed.iter().all(|b| !*b) {
        return Err(V2Error::Cron(format!("cron field selects nothing: {raw}")));
    }
    Ok(field)
}

impl CronSpec {
    pub fn matches(&self, epoch_local: i64) -> bool {
        let (_, month, day, dow, hour, minute) = local_parts(epoch_local);
        if !(self.minute.matches(minute) && self.hour.matches(hour) && self.month.matches(month)) {
            return false;
        }
        let dom_match = self.dom.matches(day);
        let dow_match = self.dow.matches(dow);
        // robfig/cron：DOM 与 DOW 都被限定时取 OR；任一字段为 `*`（star）时取 AND。
        if self.dom.star || self.dow.star {
            dom_match && dow_match
        } else {
            dom_match || dow_match
        }
    }
}

/// 条目时区偏移（分钟）；无法识别时用全局默认。
pub fn entry_offset_minutes(entry: &CronEntry, default_offset: i32) -> i32 {
    parse_tz_offset(&entry.tz).unwrap_or(default_offset)
}

fn parse_tz_offset(raw: &str) -> Option<i32> {
    let raw = raw.trim();
    if raw.is_empty() {
        return None;
    }
    if raw.eq_ignore_ascii_case("utc")
        || raw == "Z"
        || raw == "z"
        || raw.eq_ignore_ascii_case("asia/shanghai")
    {
        if raw.eq_ignore_ascii_case("utc") || raw == "Z" || raw == "z" {
            return Some(0);
        }
        return Some(480);
    }
    let bytes = raw.as_bytes();
    if bytes.len() == 6 && (bytes[0] == b'+' || bytes[0] == b'-') && bytes[3] == b':' {
        let sign = if bytes[0] == b'-' { -1 } else { 1 };
        let hh: i32 = raw[1..3].parse().ok()?;
        let mm: i32 = raw[4..6].parse().ok()?;
        if hh > 14 || mm > 59 {
            return None;
        }
        return Some(sign * (hh * 60 + mm));
    }
    None
}

/// 下一次到期（UTC epoch 秒，严格大于 `after`）；无效表达式/时区条目记录并跳过。
pub fn next_due(entries: &[CronEntry], after: i64, default_offset_minutes: i32) -> Option<i64> {
    let mut best: Option<i64> = None;
    for entry in entries {
        if let Err(err) = validate_entry(entry) {
            eprintln!(
                "ts={} phase=skip cron_id={} reason={}",
                format_ts(now_secs()),
                entry.id,
                err
            );
            continue;
        }
        let Ok(spec) = parse_expr(&entry.expr) else {
            continue;
        };
        let offset = entry_offset_minutes(entry, default_offset_minutes);
        if let Some(next) = next_due_for_spec(&spec, after, offset) {
            best = Some(best.map_or(next, |b| b.min(next)));
        }
    }
    best
}

pub fn next_due_for_spec(spec: &CronSpec, after: i64, tz_offset_minutes: i32) -> Option<i64> {
    let offset = tz_offset_minutes as i64 * 60;
    // 严格大于 after：先加 1 秒再向上取整到分钟。
    let start = ((after + 1 + 59) / 60) * 60;
    // 搜索窗口覆盖 4 年 + 闰日余量：像 `0 0 29 2 *` 这类四年一次的表达式
    // 从刚过 2/29 的时刻起要等近 4 年。
    let horizon = start + (4 * 366 + 2) * 24 * 60 * 60;
    let mut t = start;
    while t <= horizon {
        if spec.matches(t + offset) {
            return Some(t);
        }
        t += 60;
    }
    None
}

/// epoch（本地秒）→ (year, month, day, dow, hour, minute)。
fn local_parts(epoch_local: i64) -> (i32, u32, u32, u32, u32, u32) {
    let days = epoch_local.div_euclid(86_400);
    let secs = epoch_local.rem_euclid(86_400);
    let (year, month, day) = civil_from_days(days);
    let dow = (days + 4).rem_euclid(7) as u32; // 1970-01-01 是星期四
    let hour = (secs / 3_600) as u32;
    let minute = ((secs % 3_600) / 60) as u32;
    (year, month, day, dow, hour, minute)
}

/// Howard Hinnant 的 days→civil 算法。
fn civil_from_days(z: i64) -> (i32, u32, u32) {
    let z = z + 719_468;
    let era = if z >= 0 { z } else { z - 146_096 } / 146_097;
    let doe = (z - era * 146_097) as u64;
    let yoe = ((doe - doe / 1_460 + doe / 36_524 - doe / 146_096) / 365) as i64;
    let y = yoe + era * 400;
    let doy = doe - (365 * yoe as u64 + yoe as u64 / 4 - yoe as u64 / 100);
    let mp = (5 * doy + 2) / 153;
    let d = (doy - (153 * mp + 2) / 5 + 1) as u32;
    let m = if mp < 10 { mp + 3 } else { mp - 9 } as u32;
    let year = if m <= 2 { y + 1 } else { y } as i32;
    (year, m, d)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn every_minute_next_minute() {
        let spec = parse_expr("* * * * *").unwrap();
        // 2026-12-21T10:00:30Z → 10:01:00Z
        let after = 1_797_847_230; // 2026-12-21T10:00:30Z
        let next = next_due_for_spec(&spec, after, 0).unwrap();
        assert_eq!(next % 60, 0);
        assert!(next > after);
        assert!(next - after <= 60);
    }

    #[test]
    fn step_and_lists() {
        let spec = parse_expr("*/5 * * * *").unwrap();
        let after = 1_797_847_200 + 17; // 2026-12-21T10:00:17Z
        let next = next_due_for_spec(&spec, after, 0).unwrap();
        assert_eq!(next % 300, 0);
        assert!(next > after);

        let spec = parse_expr("1,15,30 * * * *").unwrap();
        let after = 1_797_847_200 + 61; // 2026-12-21T10:01:01Z
        let next = next_due_for_spec(&spec, after, 0).unwrap();
        let minute = (next / 60) % 60;
        assert!(matches!(minute, 1 | 15 | 30), "{minute}");
    }

    #[test]
    fn workday_9am_in_fixed_offset() {
        let spec = parse_expr("0 9 * * 1-5").unwrap();
        // 2026-12-21 是星期一；UTC 01:00 + 480min = 09:00 本地
        let after = 1_797_814_799; // 2026-12-21T00:59:59Z
        let next = next_due_for_spec(&spec, after, 480).unwrap();
        assert_eq!(next, 1_797_814_800);
    }

    #[test]
    fn rejects_bad_exprs() {
        assert!(parse_expr("* * * *").is_err());
        assert!(parse_expr("* * * * * *").is_err());
        assert!(parse_expr("60 * * * *").is_err());
        assert!(parse_expr("*/0 * * * *").is_err());
        assert!(parse_expr("5-1 * * * *").is_err());
        assert!(parse_expr("").is_err());
    }

    #[test]
    fn parses_gateway_wake_cron_shape_and_dedupes() {
        let raw = r#"[{"id":"default","expr":"0 9 * * 1-5","tz":"Asia/Shanghai","text":"早报"},
                       {"id":"default","expr":"* * * * *"},
                       {"id":"night","expr":"30 23 * * *","text":"复盘"},
                       {"id":"","expr":"* * * * *"}]"#;
        let entries = parse_wake_cron(raw);
        assert_eq!(entries.len(), 2);
        assert_eq!(entries[0].id, "default");
        assert_eq!(entries[0].text, "早报");
        assert_eq!(entries[1].id, "night");
    }

    #[test]
    fn next_due_picks_earliest_entry_across_tz() {
        let entries = vec![
            CronEntry {
                id: "utc".into(),
                expr: "0 1 * * *".into(),
                tz: "UTC".into(),
                text: "".into(),
            },
            CronEntry {
                id: "sh".into(),
                expr: "0 9 * * *".into(),
                tz: "Asia/Shanghai".into(),
                text: "".into(),
            },
        ];
        let after = 1_797_814_799;
        let next = next_due(&entries, after, 480).unwrap();
        // 09:00 上海（01:00Z）比 01:00Z 的 UTC 条目同时到期，取 min 相等即可。
        assert_eq!(next, 1_797_814_800);
    }

    #[test]
    fn month_rollover_and_leap_year() {
        let spec = parse_expr("0 0 29 2 *").unwrap();
        // 2027-01-01T00:00:00Z 之后的下一次 2/29 是 2028-02-29
        let after = 1_798_761_599; // 2026-12-31T23:59:59Z（2027-01-01 前一秒）
        let next = next_due_for_spec(&spec, after, 0).unwrap();
        assert_eq!(next, 1_835_395_200);
    }

    #[test]
    fn dom_and_dow_both_restricted_use_or_semantics() {
        // robfig/cron 语义：DOM 与 DOW 都被限定时取 OR（只要任一命中）。
        // 2026-12-01 是周二（DOM=1 命中），2026-12-07 是周一（DOW=1 命中）。
        let spec = parse_expr("0 9 1 * 1").unwrap();
        let before_dec1 = 1_796_032_800; // 2026-11-30T10:00:00Z
        assert_eq!(
            next_due_for_spec(&spec, before_dec1, 0),
            Some(1_796_115_600) // 2026-12-01T09:00:00Z
        );
        let after_dec1 = 1_796_119_200; // 2026-12-01T10:00:00Z
        assert_eq!(
            next_due_for_spec(&spec, after_dec1, 0),
            Some(1_796_634_000) // 2026-12-07T09:00:00Z
        );
    }

    #[test]
    fn tz_parsing() {
        assert_eq!(parse_tz_offset("UTC"), Some(0));
        assert_eq!(parse_tz_offset("+08:00"), Some(480));
        assert_eq!(parse_tz_offset("-05:00"), Some(-300));
        assert_eq!(parse_tz_offset("Asia/Shanghai"), Some(480));
    }

    #[test]
    fn tz_alias_ignores_default_offset() {
        let now = 1_797_814_799; // 2026-12-21T00:59:59Z
        let entry = |tz: &str| CronEntry {
            id: "m".into(),
            expr: "0 9 * * *".into(),
            tz: tz.into(),
            text: String::new(),
        };
        let alias = next_due(&[entry("Asia/Shanghai")], now, 0);
        let fixed = next_due(&[entry("+08:00")], now, 0);
        let utc = next_due(&[entry("UTC")], now, 0);
        assert_eq!(alias, Some(1_797_814_800));
        assert_eq!(alias, fixed);
        assert_eq!(utc, Some(1_797_843_600));
        // empty tz uses global offset
        assert_eq!(next_due(&[entry("")], now, 480), Some(1_797_814_800));
    }

    #[test]
    fn next_due_skips_invalid_entries_at_runtime() {
        let now = 1_797_814_799;
        let bad = vec![
            CronEntry {
                id: "bad-tz".into(),
                expr: "* * * * *".into(),
                tz: "Mars/Olympus".into(),
                text: String::new(),
            },
            CronEntry {
                id: "bad-expr".into(),
                expr: "not a cron".into(),
                tz: String::new(),
                text: String::new(),
            },
        ];
        assert_eq!(next_due(&bad, now, 480), None);
        let mixed = vec![
            bad[0].clone(),
            CronEntry {
                id: "ok".into(),
                expr: "* * * * *".into(),
                tz: "UTC".into(),
                text: String::new(),
            },
        ];
        assert_eq!(next_due(&mixed, now, 480), Some(1_797_814_800));
    }
}
