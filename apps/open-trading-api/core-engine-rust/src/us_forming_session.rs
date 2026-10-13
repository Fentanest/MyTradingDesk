//! N15-R3-4: pure F identity, prefix query and attachment contract.
//! B owns the timetable, calendar proof, override application and snapshot fence.
//! Pass one desk_context (request its current trading date), never separately
//! loaded authority/windows. No I/O, candle production, persistence or response
//! wiring lives here. A window describes required evidence, not completeness.
use crate::us_session_authority::DeskAuthorityContext;
use anyhow::{ensure, Context, Result};
use chrono::{DateTime, NaiveDate, TimeZone};
use chrono_tz::America::New_York;
use serde::Serialize;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize)]
pub(crate) enum DailyPeriod {
    D,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize)]
#[serde(rename_all = "snake_case")]
pub(crate) enum SessionCode {
    Daytime,
    Premarket,
    Regular,
    After,
    Closed,
    Unknown,
    Unavailable,
}

/// Exactly seven identity fields. Unknown/closed do not invent a session start
/// or authority generation. Transition to these identities invalidates old F.
#[derive(Clone, Debug, PartialEq, Eq, Hash, Serialize)]
pub(crate) struct FormingIdentity {
    pub schema: u8,
    pub symbol: String,
    pub period: DailyPeriod,
    pub trading_date: Option<NaiveDate>,
    pub session_code: SessionCode,
    pub session_start_ts: Option<i64>,
    pub authority_generation: Option<String>,
}

/// R3-3's in-memory preservation namespace. Only an open, validated context can
/// supply this key. No as_of/end time: a paused prefix survives polls/midnight.
/// Source/price/evidence compatibility and preserved value/end/data_as_of are
/// still the producer's responsibility; matching this key proves no coverage.
#[derive(Clone, Debug, PartialEq, Eq, Hash, Serialize)]
pub(crate) struct PrefixPreservationKey {
    pub identity: FormingIdentity,
    pub calendar_generation: String,
    pub slot_generation: String,
}

/// Half-open actual UTC interval, independent of the D display date label.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize)]
pub(crate) struct UtcWindow {
    pub window_start: i64,
    pub window_end: i64,
}

/// A single ET calendar-date leg of the required prefix. R3-1 must query every
/// leg, then clip rows by the UTC interval; it must not use trading_date as edate.
#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub(crate) struct MinuteQueryWindow {
    pub et_date: NaiveDate,
    pub utc: UtcWindow,
}

#[derive(Clone, Debug, PartialEq, Eq, Hash, Serialize)]
pub(crate) struct DailyKey {
    pub symbol: String,
    pub period: DailyPeriod,
    pub trading_date: NaiveDate,
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize)]
pub(crate) struct FormingSession {
    pub identity: FormingIdentity,
    pub as_of: i64,
    pub valid_until: i64,
    pub calendar_generation: Option<String>,
    pub slot_generation: Option<String>,
    pub display_time: Option<i64>,
    pub session_window: Option<UtcWindow>,
    pub prefix_window: Option<UtcWindow>,
    pub minute_queries: Vec<MinuteQueryWindow>,
    pub preservation_key: Option<PrefixPreservationKey>,
}

fn split_prefix(window: UtcWindow) -> Result<Vec<MinuteQueryWindow>> {
    let mut result = Vec::new();
    let mut start = window.window_start;
    while start < window.window_end {
        let date = DateTime::from_timestamp(start, 0)
            .context("invalid_window_start")?
            .with_timezone(&New_York)
            .date_naive();
        let midnight = date
            .succ_opt()
            .and_then(|day| day.and_hms_opt(0, 0, 0))
            .context("date_overflow")?;
        let end = New_York
            .from_local_datetime(&midnight)
            .single()
            .context("ambiguous_or_nonexistent_midnight")?
            .timestamp()
            .min(window.window_end);
        ensure!(end > start, "invalid_query_window");
        result.push(MinuteQueryWindow {
            et_date: date,
            utc: UtcWindow {
                window_start: start,
                window_end: end,
            },
        });
        start = end;
    }
    Ok(result)
}

/// Owns the F contract. Uses B's per-date calendar generation, not the range
/// hash (which changes when unrelated historical requested dates change).
pub(crate) fn from_context(symbol: &str, context: &DeskAuthorityContext) -> Result<FormingSession> {
    let a = &context.authority;
    ensure!(
        !symbol.is_empty() && symbol.trim() == symbol,
        "invalid_symbol"
    );
    ensure!(
        a.schema_version == 1 && a.market == "us",
        "unsupported_authority"
    );
    DateTime::from_timestamp(a.as_of, 0).context("invalid_as_of")?;
    ensure!(a.valid_until > a.as_of, "expired_authority");
    let trading_date = a
        .trading_date
        .as_deref()
        .map(|date| NaiveDate::parse_from_str(date, "%Y-%m-%d"))
        .transpose()?;
    let session_code = match a.state.as_str() {
        "closed" => SessionCode::Closed,
        "unknown" => SessionCode::Unknown,
        "unavailable" => SessionCode::Unavailable,
        "open" => match a.active_session.as_deref() {
            Some("daytime") => SessionCode::Daytime,
            Some("premarket") => SessionCode::Premarket,
            Some("regular") => SessionCode::Regular,
            Some("after") => SessionCode::After,
            _ => anyhow::bail!("invalid_active_session"),
        },
        _ => anyhow::bail!("invalid_authority_state"),
    };
    let mut output = FormingSession {
        identity: FormingIdentity {
            schema: 1,
            symbol: symbol.into(),
            period: DailyPeriod::D,
            trading_date,
            session_code,
            // B's desk path can expose a clock window even on a closed date.
            session_start_ts: (a.state == "open").then_some(a.session_start_ts).flatten(),
            authority_generation: a.authority_generation.clone(),
        },
        as_of: a.as_of,
        valid_until: a.valid_until,
        calendar_generation: a.calendar_generation.clone(),
        slot_generation: a.slot_generation.clone(),
        display_time: None,
        session_window: None,
        prefix_window: None,
        minute_queries: Vec::new(),
        preservation_key: None,
    };
    if a.state != "open" {
        return Ok(output);
    }
    ensure!(
        a.calendar_state.is_some_and(|state| state.is_open()),
        "calendar_not_open"
    );
    ensure!(
        a.authority_generation
            .as_ref()
            .is_some_and(|g| !g.is_empty()),
        "missing_authority_generation"
    );
    let date = trading_date.context("missing_trading_date")?;
    let calendar = a
        .calendar_generation
        .as_ref()
        .filter(|g| !g.is_empty())
        .context("missing_calendar_generation")?;
    let slot = a
        .slot_generation
        .as_ref()
        .filter(|g| !g.is_empty())
        .context("missing_slot_generation")?;
    ensure!(slot == &context.slot_generation, "slot_generation_mismatch");
    let matching: Vec<_> = context
        .windows
        .iter()
        .filter(|w| {
            Some(w.trading_date.as_str()) == a.trading_date.as_deref()
                && Some(w.session.as_str()) == a.active_session.as_deref()
                && Some(w.session_start_ts) == a.session_start_ts
        })
        .collect();
    ensure!(matching.len() == 1, "missing_or_duplicate_session_window");
    let w = matching[0];
    ensure!(
        &w.calendar_generation == calendar && &w.slot_generation == slot,
        "window_generation_mismatch"
    );
    ensure!(
        w.session_start_ts <= a.as_of && a.as_of < w.end_ts && a.valid_until <= w.end_ts,
        "authority_window_mismatch"
    );
    output.display_time = Some(
        date.and_hms_opt(0, 0, 0)
            .context("invalid_date")?
            .and_utc()
            .timestamp(),
    );
    output.session_window = Some(UtcWindow {
        window_start: w.session_start_ts,
        window_end: w.end_ts,
    });
    let prefix = UtcWindow {
        window_start: w.session_start_ts,
        window_end: a.as_of,
    };
    output.prefix_window = Some(prefix);
    output.minute_queries = split_prefix(prefix)?;
    output.preservation_key = Some(PrefixPreservationKey {
        identity: output.identity.clone(),
        calendar_generation: calendar.clone(),
        slot_generation: slot.clone(),
    });
    Ok(output)
}

pub(crate) struct AttachmentRequest<'a> {
    pub period: &'a str,
    pub include_today: bool,
    /// Explicit query `to` as an ET calendar date, not a UTC epoch or D label.
    pub explicit_to: Option<NaiveDate>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum AttachmentDecision {
    Eligible,
    NotDaily,
    TodayExcluded,
    HistoricalTo,
    InactiveAuthority,
    OfficialDailyExists,
}

/// Eligibility only: Eligible does NOT certify OHLCV/proof or create a row.
/// Compare explicit to against as_of's ET date; at 20:00 the active D label
/// belongs to tomorrow and must not be filtered as a future candle. A finalized
/// official row of the same key wins; callers must keep it and suppress F.
pub(crate) fn attachment_decision(
    session: &FormingSession,
    request: AttachmentRequest<'_>,
    finalized_official: &[DailyKey],
) -> AttachmentDecision {
    if request.period != "D" {
        return AttachmentDecision::NotDaily;
    }
    if !request.include_today {
        return AttachmentDecision::TodayExcluded;
    }
    let Some(key) = &session.preservation_key else {
        return AttachmentDecision::InactiveAuthority;
    };
    let Some(at) = DateTime::from_timestamp(session.as_of, 0) else {
        return AttachmentDecision::InactiveAuthority;
    };
    if request
        .explicit_to
        .is_some_and(|to| to < at.with_timezone(&New_York).date_naive())
    {
        return AttachmentDecision::HistoricalTo;
    }
    if finalized_official.iter().any(|official| {
        official.symbol == key.identity.symbol
            && official.period == key.identity.period
            && Some(official.trading_date) == key.identity.trading_date
    }) {
        return AttachmentDecision::OfficialDailyExists;
    }
    AttachmentDecision::Eligible
}

#[cfg(test)]
mod tests;
