//! N2 session-evaluation contract shared by live, dry-run, preview, and backtest.
//!
//! Session clocks are loaded from the checked JSON contracts. Callers must
//! supply calendar and exact-axis boundary evidence; a weekday clock table is
//! never promoted to an open market. Entry admission fails closed while exits
//! and protection remain outside this module's gate.

use std::{collections::BTreeMap, fs, path::Path};

use anyhow::{bail, Context, Result};
use chrono::{Datelike, Duration, NaiveDate, TimeZone, Weekday};
use chrono_tz::{America::New_York, Asia::Seoul};
use serde::Deserialize;

#[allow(unused_imports)]
pub use crate::session_eval_core::{
    BOUNDARY_EVIDENCE_GRACE_SECONDS, BoundaryEvidence, BoundaryKind, SessionCalendarAxis,
    SessionCalendarState, SessionContracts, SessionDefinition, SessionEvaluationContext,
    normalize_session_token, session_storage_axis,
};
use crate::session_eval_core::ActivityWindow;

#[derive(Debug, Deserialize)]
struct DomesticFile {
    version: u32,
    timezone: String,
    boundaries: BTreeMap<String, i64>,
    projections: DomesticProjections,
}

#[derive(Debug, Deserialize)]
struct DomesticProjections {
    evaluation_sessions: BTreeMap<String, DomesticEvaluation>,
}

#[derive(Debug, Deserialize)]
struct DomesticEvaluation {
    market: String,
    axis: String,
    open_boundary: String,
    close_boundary: String,
}

#[derive(Debug, Deserialize)]
struct UsFile {
    version: u32,
    timezone: String,
    windows: Vec<UsWindow>,
    projections: UsProjections,
}

#[derive(Clone, Debug, Deserialize)]
struct UsWindow {
    code: String,
    start_min: i64,
    end_min: i64,
}

#[derive(Debug, Deserialize)]
struct UsProjections {
    evaluation_sessions: BTreeMap<String, UsEvaluation>,
}

#[derive(Debug, Deserialize)]
struct UsEvaluation {
    market: String,
    axis: String,
    open_min: i64,
    open_trading_date_offset_days: i32,
    close_min: i64,
    close_trading_date_offset_days: i32,
}

#[derive(Debug, Deserialize)]
struct SlotContract {
    candle_slot_windows: BTreeMap<String, Vec<SlotWindow>>,
}

#[derive(Debug, Deserialize)]
struct SlotWindow {
    #[allow(dead_code)]
    code: String,
    start_boundary: String,
    end_boundary: String,
    emission: String,
    #[serde(default)]
    boundary: Option<String>,
    #[serde(default)]
    day_offset: i32,
}

impl SessionContracts {
    pub fn load() -> Result<Self> {
        Self::from_dir(&crate::calendar_contract::contract_dir())
    }

    pub fn from_dir(dir: &Path) -> Result<Self> {
        let domestic: DomesticFile =
            serde_json::from_slice(&fs::read(dir.join("domestic-session-contract.json"))?)?;
        let us: UsFile = serde_json::from_slice(&fs::read(dir.join("us-session-contract.json"))?)?;
        let slots: SlotContract =
            serde_json::from_slice(&fs::read(dir.join("candle-slot-contract.json"))?)?;
        if domestic.version != 3 || domestic.timezone != "Asia/Seoul" {
            bail!("invalid domestic evaluation-session contract");
        }
        if us.version != 1 || us.timezone != "America/New_York" {
            bail!("invalid US evaluation-session contract");
        }
        let expected_domestic = ["J", "NX", "UN"];
        if domestic
            .projections
            .evaluation_sessions
            .keys()
            .map(String::as_str)
            .collect::<Vec<_>>()
            != expected_domestic
        {
            bail!("missing or unknown domestic evaluation session");
        }
        let expected_us = ["after", "daytime", "premarket", "regular"];
        if us
            .projections
            .evaluation_sessions
            .keys()
            .map(String::as_str)
            .collect::<Vec<_>>()
            != expected_us
        {
            bail!("missing or unknown US evaluation session");
        }

        let slot_ranges = |axis: &str| -> Result<Vec<ActivityWindow>> {
            let mut ranges = Vec::new();
            for window in slots
                .candle_slot_windows
                .get(axis)
                .with_context(|| format!("missing candle axis {axis}"))?
            {
                if window.emission == "None" {
                    continue;
                }
                let boundary = |name: &str| -> Result<i64> {
                    if axis == "us" {
                        let parts = name.split(':').collect::<Vec<_>>();
                        if parts.len() != 3 || parts[0] != "window" {
                            bail!("bad US window ref");
                        }
                        let index: usize = parts[1].parse()?;
                        let source = us.windows.get(index).context("US window ref")?;
                        Ok(if parts[2] == "start" {
                            source.start_min * 60
                        } else if parts[2] == "end" {
                            source.end_min * 60
                        } else {
                            bail!("bad US boundary selector")
                        } + i64::from(window.day_offset) * 86_400)
                    } else {
                        domestic
                            .boundaries
                            .get(name)
                            .copied()
                            .with_context(|| format!("unknown boundary {name}"))
                    }
                };
                let start = boundary(&window.start_boundary)?;
                let end = boundary(&window.end_boundary)?;
                if start >= end {
                    bail!("invalid activity window");
                }
                if window.emission == "SinglePrintAtBoundary" {
                    let at = boundary(
                        window
                            .boundary
                            .as_deref()
                            .context("single-print window missing boundary")?,
                    )?;
                    if at < start || at > end {
                        bail!("single-print boundary outside activity window");
                    }
                    ranges.push(ActivityWindow {
                        code: window.code.clone(),
                        start: at,
                        end: at,
                    });
                } else if window.emission == "Continuous" {
                    ranges.push(ActivityWindow {
                        code: window.code.clone(),
                        start,
                        end,
                    });
                } else {
                    bail!("unknown candle-slot emission");
                }
            }
            Ok(ranges)
        };

        let mut sessions = BTreeMap::new();
        for (code, row) in domestic.projections.evaluation_sessions {
            let expected_axis = match code.as_str() {
                "J" => "krx",
                "NX" => "nxt",
                "UN" => "unified",
                _ => unreachable!(),
            };
            if row.market != "kr" || row.axis != expected_axis {
                bail!("invalid domestic evaluation axis");
            }
            let open = domestic
                .boundaries
                .get(&row.open_boundary)
                .copied()
                .context("unknown evaluation open boundary")?;
            let close = domestic
                .boundaries
                .get(&row.close_boundary)
                .copied()
                .context("unknown evaluation close boundary")?;
            if !(0..86_400).contains(&open) || !(1..=86_400).contains(&close) || open >= close {
                bail!("invalid domestic evaluation boundaries");
            }
            let activity_windows_by_venue = match code.as_str() {
                "J" => BTreeMap::from([("krx".to_string(), slot_ranges("krx")?)]),
                "NX" => BTreeMap::from([("nxt".to_string(), slot_ranges("nxt")?)]),
                "UN" => BTreeMap::from([
                    ("krx".to_string(), slot_ranges("krx")?),
                    ("nxt".to_string(), slot_ranges("nxt")?),
                ]),
                _ => unreachable!(),
            };
            let activity_windows = activity_windows_by_venue
                .values()
                .flatten()
                .map(|window| (window.start, window.end))
                .collect();
            sessions.insert(
                code.clone(),
                SessionDefinition {
                    market: row.market,
                    code,
                    axis: row.axis,
                    timezone: Seoul,
                    open_minute: (open / 60) as u32,
                    open_day_offset: 0,
                    close_minute: (close / 60) as u32,
                    close_day_offset: 0,
                    activity_windows,
                    activity_windows_by_venue,
                },
            );
        }
        for (code, row) in us.projections.evaluation_sessions {
            if row.market != "us"
                || row.axis != code
                || !(0..1_440).contains(&row.open_min)
                || !(1..=1_440).contains(&row.close_min)
            {
                bail!("invalid US evaluation session");
            }
            let start = i64::from(row.open_trading_date_offset_days) * 86_400 + row.open_min * 60;
            let end = i64::from(row.close_trading_date_offset_days) * 86_400 + row.close_min * 60;
            let expected_open_day_offset = if code == "daytime" { -1 } else { 0 };
            if start >= end
                || row.open_trading_date_offset_days != expected_open_day_offset
                || row.close_trading_date_offset_days != 0
            {
                bail!("invalid US trading-date wrap");
            }
            // The selected US session must be the exact union of matching
            // declared windows, shifted to the trading-date coordinate.
            let mut declared_windows = us
                .windows
                .iter()
                .filter(|window| window.code == code)
                .map(|window| {
                    let offset = if code == "daytime" && window.start_min >= 20 * 60 {
                        -86_400
                    } else {
                        0
                    };
                    // The official calendar names the two daytime halves `daytime_previous`
                    // (20:00~24:00 of the previous date) and `daytime_current` (00:00~04:00),
                    // so a calendar boundary override can only match them under those codes.
                    let window_code = match (code.as_str(), offset < 0) {
                        ("daytime", true) => "daytime_previous".to_string(),
                        ("daytime", false) => "daytime_current".to_string(),
                        _ => window.code.clone(),
                    };
                    ActivityWindow {
                        code: window_code,
                        start: window.start_min * 60 + offset,
                        end: window.end_min * 60 + offset,
                    }
                })
                .collect::<Vec<_>>();
            declared_windows.sort_by_key(|window| (window.start, window.end));
            if declared_windows.first().map(|value| value.start) != Some(start)
                || declared_windows.last().map(|value| value.end) != Some(end)
            {
                bail!("US evaluation projection/window mismatch");
            }
            let activity_windows = declared_windows
                .iter()
                .map(|window| (window.start, window.end))
                .collect();
            sessions.insert(
                code.clone(),
                SessionDefinition {
                    market: row.market,
                    code,
                    axis: row.axis,
                    timezone: New_York,
                    open_minute: row.open_min as u32,
                    open_day_offset: row.open_trading_date_offset_days,
                    close_minute: row.close_min as u32,
                    close_day_offset: row.close_trading_date_offset_days,
                    activity_windows,
                    activity_windows_by_venue: BTreeMap::from([(
                        "regular".to_string(),
                        declared_windows,
                    )]),
                },
            );
        }
        Ok(Self { sessions })
    }
}

pub fn legacy_session_token(raw: &str) -> Option<&'static str> {
    match raw.trim().to_ascii_lowercase().as_str() {
        "krx" => Some("J"),
        "nxt" => Some("NX"),
        "unified" => Some("UN"),
        _ => normalize_session_token(raw),
    }
}

impl SessionEvaluationContext {
    pub fn live(
        data_root: &str,
        market_session: &str,
        evaluation_at: i64,
        process_started_at: i64,
        evidence: Option<BoundaryEvidence>,
    ) -> Result<Self, String> {
        let contracts = SessionContracts::load().map_err(|error| error.to_string())?;
        Self::live_with(&contracts, market_session, evaluation_at, process_started_at, evidence, |def, date| {
            live_calendar_state(data_root, def, date)
        })
    }

    /// Preview replay context for one completed bar `[bar_start, evaluation_at)`.
    /// The calendar is the same official live calendar (read only, no storage or
    /// aggregation lock). Boundary evidence is the bar's own completion, offered only
    /// when the whole bar lies inside the selected session window, and
    /// `process_started_at = bar_start` so a boundary fires on its own bar once and an
    /// earlier boundary can never fire retroactively on a later bar.
    pub fn for_replay(
        data_root: &str,
        market_session: &str,
        evaluation_at: i64,
        bar_start: i64,
        timeframe_minutes: u32,
    ) -> Result<Self, String> {
        let mut context = Self::live(data_root, market_session, evaluation_at, bar_start, None)?
            .with_grace_seconds(i64::from(timeframe_minutes) * 60);
        let inside = |at: i64| -> Result<bool, String> {
            let mut probe = context.clone();
            probe.evaluation_at = at;
            probe.trading_date = probe
                .definition
                .trading_date(at)
                .map_err(|error| error.to_string())?;
            probe.is_within_selected_session_window()
        };
        if inside(bar_start)? && inside(evaluation_at - 1)? {
            context.evidence = Some(BoundaryEvidence {
                axis: context.definition.axis.clone(),
                completed_at: evaluation_at,
                available_at: evaluation_at,
                source: "replay_bar_completion".to_string(),
            });
        }
        Ok(context)
    }

    /// Unknown calendar data cannot block paper evaluation. Live entry and
    /// exact session-boundary triggers retain their existing safety checks.
    pub fn entry_allowed_for_evaluation(&self, dry_run: bool) -> Result<(), String> {
        if dry_run && matches!(self.calendar_state, SessionCalendarState::Unknown { .. }) {
            Ok(())
        } else {
            self.entry_allowed()
        }
    }

    /// Whether `evaluation_at` lies inside a static contract activity window of
    /// the selected session. The calendar never participates: holiday and
    /// early-close blocking belong to the live order-safety gate only.
    pub fn is_within_selected_session_window(&self) -> Result<bool, String> {
        let midnight = self
            .trading_date
            .and_hms_opt(0, 0, 0)
            .ok_or_else(|| "invalid trading date".to_string())?;
        let epoch = |relative: i64| -> Result<i64, String> {
            let wall = midnight
                .checked_add_signed(Duration::seconds(relative))
                .ok_or_else(|| "session window overflow".to_string())?;
            self.definition
                .timezone
                .from_local_datetime(&wall)
                .earliest()
                .map(|value| value.timestamp())
                .ok_or_else(|| "nonexistent session window".to_string())
        };
        for (start, end) in &self.definition.activity_windows {
            if epoch(*start)? <= self.evaluation_at && self.evaluation_at <= epoch(*end)? {
                return Ok(true);
            }
        }
        Ok(false)
    }

    /// Minute-bar entries must also fall inside the selected session window.
    /// Daily-or-longer strategies evaluate after settlement and keep
    /// `entry_allowed_for_evaluation`.
    pub fn entry_allowed_for_intraday_evaluation(&self, dry_run: bool) -> Result<(), String> {
        self.entry_allowed_for_evaluation(dry_run)?;
        if !self.is_within_selected_session_window()? {
            return Err(format!(
                "outside_selected_session_window:{}",
                self.definition.code
            ));
        }
        Ok(())
    }
}

fn live_calendar_state(
    data_root: &str,
    definition: &SessionDefinition,
    trading_date: NaiveDate,
) -> SessionCalendarState {
    if definition.market != "kr" && matches!(trading_date.weekday(), Weekday::Sat | Weekday::Sun) {
        return SessionCalendarState::KnownClosed;
    }
    let snapshot = match crate::wts_calendar::load(data_root) {
        Ok(snapshot) => snapshot,
        Err(error) => {
            return SessionCalendarState::Unknown {
                reason: error.to_string(),
            }
        }
    };
    let venues: &[&str] = match definition.axis.as_str() {
        "krx" => &["krx"],
        "nxt" => &["nxt"],
        "unified" if trading_date < NaiveDate::from_ymd_opt(2025, 3, 4).unwrap() => &["krx"],
        "unified" => &["krx", "nxt"],
        _ => &["regular"],
    };
    let date = trading_date.format("%Y%m%d").to_string();
    let mut entries = Vec::new();
    for venue in venues {
        match snapshot.entry(&definition.market, venue, &date) {
            Ok(entry)
                if entry.state.is_confirmed() || crate::wts_official_native::admitted(&entry) =>
            {
                if crate::wts_official_native::open_schedule_unverified(&entry) {
                    return SessionCalendarState::Unknown {
                        reason: "official_schedule_unverified".into(),
                    };
                };
                if let Err(error) =
                    crate::wts_calendar::validate_boundary(&snapshot.contract, &entry)
                {
                    return SessionCalendarState::Unknown {
                        reason: error.to_string(),
                    };
                }
                if crate::wts_calendar::unverified_us_session(&entry, &definition.code) {
                    return SessionCalendarState::Unknown {
                        reason: "boundary_history_unverified".into(),
                    };
                }
                entries.push(entry);
            }
            Ok(_) => {
                return SessionCalendarState::Unknown {
                    reason: "calendar_unverified".to_string(),
                }
            }
            Err(error) => {
                return SessionCalendarState::Unknown {
                    reason: if definition.axis == "unified" {
                        "unified_calendar_incomplete".to_string()
                    } else {
                        error.to_string()
                    },
                }
            }
        }
    }
    if entries.iter().all(|entry| !entry.state.is_open()) {
        return SessionCalendarState::KnownClosed;
    }
    SessionCalendarState::KnownOpen {
        axes: entries
            .into_iter()
            .filter(|entry| entry.state.is_open())
            .map(|entry| SessionCalendarAxis {
                venue: entry.venue,
                boundary_overrides: entry.boundary_overrides,
            })
            .collect(),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::calendar_contract::BoundaryOverrides;
    use crate::session_eval_core::parse_hhmmss;

    #[test]
    fn p2b_live_adapter_keeps_confirmed_and_unknown_mapping() {
        let test_temp = crate::test_temp::TestTempDir::new("p2b-session-evaluation");
        let root = test_temp.path().to_path_buf();
        fs::create_dir_all(root.join("shared")).unwrap();
        fs::copy(
            crate::calendar_contract::contract_dir().join("fixtures/wts-calendar/parity.json"),
            root.join("shared/wts-calendar.json"),
        )
        .unwrap();
        for (code, at, expected) in [
            ("J", "2026-10-05T10:00:00+09:00", "closed"),
            ("NX", "2026-01-02T10:01:00+09:00", "open"),
            ("J", "2026-01-02T10:01:00+09:00", "open"),
            ("J", "2026-11-19T10:01:00+09:00", "unknown"),
            ("J", "2026-10-09T10:01:00+09:00", "unknown"),
            ("J", "2027-01-04T10:01:00+09:00", "unknown"),
            ("regular", "2026-11-27T12:59:00-05:00", "open"),
            ("daytime", "2026-11-27T02:00:00-05:00", "unknown"),
            // Preserve the current confirmed-only evaluation gate, even though
            // the Go display projection may show this lower evidence grade.
            ("NX", "2026-10-06T08:10:00+09:00", "unknown"),
        ] {
            let at = ts(at);
            let context =
                SessionEvaluationContext::live(root.to_str().unwrap(), code, at, at - 60, None)
                    .unwrap();
            let actual = match context.calendar_state {
                SessionCalendarState::KnownClosed => "closed",
                SessionCalendarState::KnownOpen { .. } => "open",
                SessionCalendarState::Unknown { .. } => "unknown",
            };
            assert_eq!(actual, expected, "{code}");
        }
    }

    fn contracts() -> SessionContracts {
        SessionContracts::load().unwrap()
    }

    use crate::test_support::time::epoch as ts;

    #[test]
    fn contract_defines_all_seven_axes_without_default_fallback() {
        let value = contracts();
        let expected = [
            ("J", "krx", 9 * 60, 15 * 60 + 30),
            ("NX", "nxt", 8 * 60, 20 * 60),
            ("UN", "unified", 8 * 60, 20 * 60),
            ("daytime", "daytime", 20 * 60, 4 * 60),
            ("premarket", "premarket", 4 * 60, 9 * 60 + 30),
            ("regular", "regular", 9 * 60 + 30, 16 * 60),
            ("after", "after", 16 * 60, 20 * 60),
        ];
        for (code, axis, open, close) in expected {
            let row = value.session(code).unwrap();
            assert_eq!(
                (&*row.axis, row.open_minute, row.close_minute),
                (axis, open, close)
            );
        }
        assert!(value.session("").is_err());
        assert!(value.session("krx").is_err());
    }

    #[test]
    fn daytime_wrap_and_dst_both_directions_use_et_trading_date() {
        let row = contracts().session("daytime").unwrap().clone();
        for instant in ["2026-03-08T20:00:00-04:00", "2026-11-01T20:00:00-05:00"] {
            let at = ts(instant);
            let date = row.trading_date(at).unwrap();
            assert_eq!(date.weekday(), Weekday::Mon);
            assert_eq!(row.boundary_epoch(date, BoundaryKind::Open).unwrap(), at);
        }
    }

    #[test]
    fn overrides_reject_outer_bounds_and_internal_axis_gaps() {
        let value = contracts();
        assert!(value
            .session("J")
            .unwrap()
            .validate_override("08:30")
            .is_err());
        assert!(value
            .session("NX")
            .unwrap()
            .validate_override("08:55")
            .is_err());
        assert!(value
            .session("NX")
            .unwrap()
            .validate_override("09:01")
            .is_ok());
        assert!(value
            .session("UN")
            .unwrap()
            .validate_override("08:55")
            .is_err());
        assert!(value
            .session("regular")
            .unwrap()
            .validate_override("12:00")
            .is_ok());
    }

    #[test]
    fn boundary_requires_exact_axis_completion_grace_and_no_retroactive_fire() {
        let row = contracts().session("J").unwrap().clone();
        let date = NaiveDate::from_ymd_opt(2026, 9, 4).unwrap();
        let open = row.boundary_epoch(date, BoundaryKind::Open).unwrap();
        let context = |available_at, process_started_at, axis: &str| {
            SessionEvaluationContext::injected(
                row.clone(),
                date,
                SessionCalendarState::KnownOpen { axes: vec![] },
                open + 60,
                process_started_at,
                Some(BoundaryEvidence {
                    axis: axis.into(),
                    completed_at: open + 60,
                    available_at,
                    source: "fixture_1m".into(),
                }),
            )
        };
        assert!(context(open + 60, open - 1, "krx")
            .boundary_due(BoundaryKind::Open, None)
            .unwrap());
        assert!(!context(open + 181, open - 1, "krx")
            .boundary_due(BoundaryKind::Open, None)
            .unwrap());
        assert!(!context(open + 60, open + 1, "krx")
            .boundary_due(BoundaryKind::Open, None)
            .unwrap());
        assert_eq!(
            context(open + 60, open - 1, "nxt").boundary_due(BoundaryKind::Open, None),
            Err("calendar_open_no_exact_axis_evidence".to_string())
        );
    }

    #[test]
    fn unknown_blocks_entry_but_does_not_claim_exit_policy() {
        let row = contracts().session("J").unwrap().clone();
        let date = NaiveDate::from_ymd_opt(2026, 9, 7).unwrap();
        let context = SessionEvaluationContext::injected(
            row,
            date,
            SessionCalendarState::Unknown {
                reason: "calendar_unverified".into(),
            },
            ts("2026-09-07T10:00:00+09:00"),
            ts("2026-09-07T08:00:00+09:00"),
            None,
        );
        assert_eq!(
            context.entry_allowed(),
            Err("calendar_unknown_no_boundary_evidence".to_string())
        );
    }

    #[test]
    fn daily_us_storage_is_official_regular_while_intraday_is_selected() {
        assert_eq!(session_storage_axis("daytime", true).unwrap(), "us");
        assert_eq!(session_storage_axis("daytime", false).unwrap(), "daytime");
        assert_eq!(session_storage_axis("UN", true).unwrap(), "unified");
    }

    fn intraday_ctx(code: &str, date: (i32, u32, u32), at: &str, state: SessionCalendarState) -> SessionEvaluationContext {
        let row = contracts().session(code).unwrap().clone();
        let at = ts(at);
        SessionEvaluationContext::injected(
            row,
            NaiveDate::from_ymd_opt(date.0, date.1, date.2).unwrap(),
            state,
            at,
            at - 3600,
            None,
        )
    }

    fn open_state() -> SessionCalendarState {
        SessionCalendarState::KnownOpen { axes: vec![] }
    }

    #[test]
    fn multi_minute_grace_fires_first_bar_but_one_minute_stays_180s() {
        let row = contracts().session("J").unwrap().clone();
        let date = NaiveDate::from_ymd_opt(2026, 9, 4).unwrap();
        let open = row.boundary_epoch(date, BoundaryKind::Open).unwrap();
        let ctx = |mins: i64| {
            SessionEvaluationContext::injected(
                row.clone(),
                date,
                open_state(),
                open + mins * 60,
                open - 1,
                Some(BoundaryEvidence {
                    axis: "krx".into(),
                    completed_at: open + mins * 60,
                    available_at: open + mins * 60,
                    source: "fixture".into(),
                }),
            )
            .with_grace_seconds(mins * 60)
        };
        for mins in [5, 15] {
            assert!(ctx(mins).boundary_due(BoundaryKind::Open, None).unwrap());
        }
        assert!(ctx(1).boundary_due(BoundaryKind::Open, None).unwrap());
        // 1m grace stays 180s: a bar completed 4 minutes late is not fired.
        let mut late = ctx(1);
        late.evaluation_at = open + 240;
        late.evidence.as_mut().unwrap().available_at = open + 240;
        assert!(!late.boundary_due(BoundaryKind::Open, None).unwrap());
    }

    #[test]
    fn domestic_selected_window_separates_krx_and_nxt() {
        let at = "2026-09-04T08:30:00+09:00";
        let j = intraday_ctx("J", (2026, 9, 4), at, open_state());
        assert_eq!(
            j.entry_allowed_for_intraday_evaluation(false),
            Err("outside_selected_session_window:J".to_string())
        );
        let nx = intraday_ctx("NX", (2026, 9, 4), at, open_state());
        assert_eq!(nx.entry_allowed_for_intraday_evaluation(false), Ok(()));
    }

    #[test]
    fn us_selected_window_follows_est_and_edt() {
        for (date, regular, pre, after) in [
            ((2026, 12, 7), "2026-12-07T10:00:00-05:00", "2026-12-07T08:00:00-05:00", "2026-12-07T17:00:00-05:00"),
            ((2026, 7, 7), "2026-07-07T10:00:00-04:00", "2026-07-07T08:00:00-04:00", "2026-07-07T17:00:00-04:00"),
        ] {
            assert_eq!(
                intraday_ctx("regular", date, regular, open_state()).entry_allowed_for_intraday_evaluation(false),
                Ok(())
            );
            for at in [pre, after] {
                assert_eq!(
                    intraday_ctx("regular", date, at, open_state()).entry_allowed_for_intraday_evaluation(false),
                    Err("outside_selected_session_window:regular".to_string())
                );
            }
            assert_eq!(
                intraday_ctx("premarket", date, pre, open_state()).entry_allowed_for_intraday_evaluation(false),
                Ok(())
            );
            assert_eq!(
                intraday_ctx("after", date, after, open_state()).entry_allowed_for_intraday_evaluation(false),
                Ok(())
            );
        }
    }

    #[test]
    fn closed_day_and_unknown_dry_run_use_static_windows() {
        assert_eq!(
            intraday_ctx("regular", (2026, 11, 26), "2026-11-26T10:00:00-05:00", SessionCalendarState::KnownClosed)
                .entry_allowed_for_intraday_evaluation(false),
            Err("calendar_known_closed".to_string())
        );
        let unknown = || SessionCalendarState::Unknown { reason: "calendar_unverified".into() };
        assert_eq!(
            intraday_ctx("regular", (2026, 12, 7), "2026-12-07T10:00:00-05:00", unknown())
                .entry_allowed_for_intraday_evaluation(true),
            Ok(())
        );
        assert_eq!(
            intraday_ctx("regular", (2026, 12, 7), "2026-12-07T17:00:00-05:00", unknown())
                .entry_allowed_for_intraday_evaluation(true),
            Err("outside_selected_session_window:regular".to_string())
        );
    }

    /// WTS #125 U3: a replayed day fires each session boundary on its own bar exactly once and
    /// never retroactively on a later bar, for every minute timeframe that divides the session.
    #[test]
    fn replay_context_fires_each_boundary_once_and_never_retroactively() {
        let dir = crate::test_temp::TestTempDir::new("w125-for-replay");
        let day = NaiveDate::from_ymd_opt(2026, 11, 12).unwrap();
        crate::wts_calendar::write_fixture(
            dir.path(),
            vec![crate::candle_expectations::tests::ordinary("us", "regular", day)],
        );
        let root = dir.path().to_str().unwrap();
        let et = |hour: u32, minute: u32| {
            crate::us_session::local_naive_to_epoch(day.and_hms_opt(hour, minute, 0).unwrap())
        };
        for minutes in [5_i64, 15] {
            let (mut opens, mut closes) = (Vec::new(), Vec::new());
            let mut start = et(4, 0);
            while start < et(20, 0) {
                let context = SessionEvaluationContext::for_replay(
                    root, "regular", start + minutes * 60, start, minutes as u32,
                )
                .unwrap();
                if context.boundary_due(BoundaryKind::Open, None).unwrap_or(false) {
                    opens.push(start);
                }
                if context.boundary_due(BoundaryKind::Close, None).unwrap_or(false) {
                    closes.push(start);
                }
                start += minutes * 60;
            }
            assert_eq!(opens, vec![et(9, 30)], "{minutes}m open");
            assert_eq!(closes, vec![et(16, 0) - minutes * 60], "{minutes}m close");
        }
        // The calendar is the live read-only one: a known-closed day blocks entry.
        let closed = NaiveDate::from_ymd_opt(2026, 11, 13).unwrap();
        crate::wts_calendar::write_fixture(
            dir.path(),
            vec![crate::candle_expectations::tests::entry(
                "us", "regular", closed, crate::candle_expectations::CalendarState::ConfirmedClosed,
            )],
        );
        let at = crate::us_session::local_naive_to_epoch(closed.and_hms_opt(10, 5, 0).unwrap());
        let context = SessionEvaluationContext::for_replay(root, "regular", at, at - 300, 5).unwrap();
        assert!(context.entry_allowed_for_intraday_evaluation(true).is_err());
    }

    // ---- WTS #125 piece 3 (D528): the official US `daytime_previous`/`daytime_current` overrides ----

    fn bw(code: &str, start: &str, end: &str) -> crate::calendar_contract::BoundaryWindow {
        crate::calendar_contract::BoundaryWindow {
            window_code: code.into(), start: start.into(), end: end.into(),
        }
    }

    /// A US trading date whose calendar entry carries the official `boundary_overrides`.
    fn us_daytime_context(
        windows: Vec<crate::calendar_contract::BoundaryWindow>,
        suppressed: Vec<&str>,
        evaluation_at: &str,
        process_started_at: &str,
    ) -> SessionEvaluationContext {
        let row = contracts().session("daytime").unwrap().clone();
        let at = ts(evaluation_at);
        SessionEvaluationContext::injected(
            row,
            // Monday 2026-11-16 20:00 ET opens Tuesday's trading date.
            NaiveDate::from_ymd_opt(2026, 11, 17).unwrap(),
            SessionCalendarState::KnownOpen {
                axes: vec![SessionCalendarAxis {
                    venue: "regular".into(),
                    boundary_overrides: Some(BoundaryOverrides {
                        suppressed_windows: suppressed.into_iter().map(String::from).collect(),
                        timezone: "America/New_York".into(),
                        windows,
                        candle_slot_contract_sha256: String::new(),
                        boundary_proof_id: String::new(),
                    }),
                }],
            },
            at,
            ts(process_started_at),
            Some(BoundaryEvidence {
                axis: "daytime".into(), completed_at: at, available_at: at, source: "fixture_1m".into(),
            }),
        )
    }

    fn official_us_windows(with_previous: bool) -> Vec<crate::calendar_contract::BoundaryWindow> {
        let mut windows = Vec::new();
        if with_previous {
            windows.push(bw("daytime_previous", "20:00:00", "24:00:00"));
        }
        windows.extend([
            bw("daytime_current", "00:00:00", "04:00:00"),
            bw("premarket", "04:00:00", "09:30:00"),
            bw("regular", "09:30:00", "16:00:00"),
            bw("after", "16:00:00", "20:00:00"),
        ]);
        windows
    }

    #[test]
    fn parse_hhmmss_accepts_the_calendar_midnight_end_only_as_24_00_00() {
        assert_eq!(parse_hhmmss("24:00:00"), Ok(86_400));
        assert_eq!(parse_hhmmss("23:59:59"), Ok(86_399));
        for bad in ["24:00:01", "24:01:00", "25:00:00", "24:00:00:00", "24:00"] {
            assert!(parse_hhmmss(bad).is_err(), "{bad}");
        }
    }

    #[test]
    fn official_us_overrides_keep_the_daytime_window_and_fire_open_and_close() {
        let probe = |at: &str| {
            us_daytime_context(official_us_windows(true), vec![], at, "2026-11-16T19:00:00-05:00")
                .is_within_selected_session_window()
                .unwrap()
        };
        for inside in [
            "2026-11-16T20:00:00-05:00", "2026-11-16T23:59:00-05:00",
            "2026-11-17T00:00:00-05:00", "2026-11-17T03:59:00-05:00",
        ] {
            assert!(probe(inside), "{inside}");
        }
        for outside in ["2026-11-17T04:01:00-05:00", "2026-11-17T09:30:00-05:00", "2026-11-16T19:59:00-05:00"] {
            assert!(!probe(outside), "{outside}");
        }
        // The effective windows the calendar yields: the whole 20:00~04:00 night, no error.
        let effective = us_daytime_context(
            official_us_windows(true), vec![], "2026-11-16T20:01:00-05:00", "2026-11-16T20:00:00-05:00",
        )
        .effective_activity_windows()
        .unwrap();
        assert_eq!(effective, vec![(-14_400, 0), (0, 14_400)]);
        // Open fires on the 20:00 bar, close on the 03:55 bar completing at 04:00.
        let open = us_daytime_context(
            official_us_windows(true), vec![], "2026-11-16T20:01:00-05:00", "2026-11-16T20:00:00-05:00",
        );
        assert!(open.boundary_due(BoundaryKind::Open, None).unwrap());
        assert!(!open.boundary_due(BoundaryKind::Close, None).unwrap());
        let close = us_daytime_context(
            official_us_windows(true), vec![], "2026-11-17T04:00:00-05:00", "2026-11-17T03:59:00-05:00",
        );
        assert!(close.boundary_due(BoundaryKind::Close, None).unwrap());
        assert!(!close.boundary_due(BoundaryKind::Open, None).unwrap());
    }

    /// Special day: `daytime_previous` is suppressed, so only 00:00~04:00 is active — the open
    /// moves to 00:00 and the 20:00~23:59 evening has no effective window.
    #[test]
    fn a_suppressed_daytime_previous_leaves_only_the_after_midnight_window() {
        let context = |at: &str, started: &str| {
            us_daytime_context(official_us_windows(false), vec!["daytime_previous"], at, started)
        };
        let evening = context("2026-11-16T20:01:00-05:00", "2026-11-16T20:00:00-05:00");
        assert_eq!(evening.effective_activity_windows().unwrap(), vec![(0, 14_400)]);
        assert!(!evening.boundary_due(BoundaryKind::Open, None).unwrap(), "no open at 20:00 when the evening is suppressed");
        let after_midnight = context("2026-11-17T00:01:00-05:00", "2026-11-17T00:00:00-05:00");
        assert!(after_midnight.boundary_due(BoundaryKind::Open, None).unwrap());
        let close = context("2026-11-17T04:00:00-05:00", "2026-11-17T03:59:00-05:00");
        assert!(close.boundary_due(BoundaryKind::Close, None).unwrap());
    }
}
