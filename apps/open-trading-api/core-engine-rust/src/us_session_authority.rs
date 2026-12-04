//! N15 B1: one immutable live calendar/slot snapshot owns session identity.
//! Default-clock fallback after invalid evidence and mixing a fresh revision
//! into an old decision were rejected. This API has no broker or candle writer.
use crate::{
    calendar_contract::Contract,
    intraday_generation,
    wts_calendar::types::{CalendarState, MarketCalendarEntry},
    wts_calendar::{self as live_snapshot, validate_live_entry},
};
use anyhow::{bail, Context, Result};
use axum::{
    extract::{Query, State},
    http::{header, StatusCode},
    response::IntoResponse,
    routing::get,
    Json, Router,
};
use chrono::{DateTime, Duration, NaiveDate, TimeZone, Utc};
use chrono_tz::America::New_York;
use serde::{Deserialize, Serialize};
use serde_json::json;

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
pub(crate) struct Authority {
    pub schema_version: u8,
    pub market: String,
    pub exchange: String,
    pub state: String,
    pub reason: String,
    pub as_of: i64,
    pub valid_until: i64,
    pub active_session: Option<String>,
    pub trading_date: Option<String>,
    pub session_start_ts: Option<i64>,
    pub calendar_state: Option<CalendarState>,
    pub basis: Option<String>,
    pub slot_generation: Option<String>,
    pub calendar_generation: Option<String>,
    pub authority_generation: Option<String>,
}
impl Authority {
    pub(crate) fn empty(exchange: &str, at: i64, state: &str, reason: &str) -> Self {
        Self {
            schema_version: 1,
            market: "us".into(),
            exchange: exchange.into(),
            state: state.into(),
            reason: reason.into(),
            as_of: at,
            valid_until: at.saturating_add(30),
            active_session: None,
            trading_date: None,
            session_start_ts: None,
            calendar_state: None,
            basis: None,
            slot_generation: None,
            calendar_generation: None,
            authority_generation: None,
        }
    }
}
#[derive(Clone)]
struct AuthorityState {
    root: String,
    clock: fn() -> i64,
}
#[derive(Deserialize)]
struct AuthorityQuery {
    exchange: String,
}
pub(crate) fn routes<S: Clone + Send + Sync + 'static>(root: String) -> Router<S> {
    routes_with_clock(root, || Utc::now().timestamp())
}
fn routes_with_clock<S: Clone + Send + Sync + 'static>(
    root: String,
    clock: fn() -> i64,
) -> Router<S> {
    Router::new()
        .route("/api/overseas/session-authority", get(handler))
        .with_state(AuthorityState { root, clock })
}
async fn handler(
    State(state): State<AuthorityState>,
    Query(query): Query<AuthorityQuery>,
) -> impl IntoResponse {
    if !matches!(query.exchange.as_str(), "NAS" | "NYS" | "AMS") {
        return (
            StatusCode::BAD_REQUEST,
            [(header::CACHE_CONTROL, "no-store")],
            Json(json!({"state":"unavailable","reason":"unsupported_exchange"})),
        );
    }
    let at = (state.clock)();
    let exchange = query.exchange.clone();
    let answer =
        tokio::task::spawn_blocking(move || evaluate(&state.root, &query.exchange, at, || {}))
            .await
            .unwrap_or_else(|_| {
                Authority::empty(&exchange, at, "unavailable", "authority_task_failed")
            });
    (
        StatusCode::OK,
        [(header::CACHE_CONTROL, "no-store")],
        Json(json!(answer)),
    )
}
#[derive(Clone, Debug)]
struct Window {
    code: String,
    start: i64,
    end: i64,
}

/// N15 chart binding for one calendar-derived US session window.  The chart
/// route serializes these values into `desk_chart.windows`; consumers must not
/// reconstruct them from a browser clock.
#[derive(Clone, Debug, Serialize, PartialEq)]
pub(crate) struct DeskSessionWindow {
    pub trading_date: String,
    pub session: String,
    pub session_start_ts: i64,
    pub end_ts: i64,
    pub calendar_generation: String,
    pub slot_generation: String,
}

/// Authority and requested-date windows produced from one immutable live
/// snapshot.  A caller receives no context when any requested calendar date is
/// unknown or the snapshot changes before publication.
#[derive(Clone, Debug)]
pub(crate) struct DeskAuthorityContext {
    pub authority: Authority,
    pub windows: Vec<DeskSessionWindow>,
    pub calendar_generation: String,
    pub slot_generation: String,
}
fn local_epoch(date: NaiveDate, seconds: i64) -> Result<i64> {
    let local = date
        .and_hms_opt(0, 0, 0)
        .context("date")?
        .checked_add_signed(Duration::seconds(seconds))
        .context("boundary_overflow")?;
    Ok(New_York
        .from_local_datetime(&local)
        .single()
        .context("ambiguous_or_nonexistent_boundary")?
        .timestamp())
}
fn session(code: &str) -> Result<&str> {
    match code {
        "daytime_previous" | "daytime_current" => Ok("daytime"),
        "premarket" | "regular" | "after" => Ok(code),
        _ => bail!("unknown_session_window"),
    }
}
fn windows(
    contract: &Contract,
    entry: &MarketCalendarEntry,
    date: NaiveDate,
) -> Result<Vec<Window>> {
    let mut result = Vec::new();
    for window in
        crate::candle_expectations::live_entry_windows(contract, entry, "us", "regular", date, New_York)?
    {
        if window.emission != "Continuous" {
            bail!("unsupported_us_emission");
        }
        result.push(Window {
            code: session(&window.window_ref)?.into(),
            start: window.start_ts,
            end: window.end_ts,
        });
    }
    result.sort_by_key(|w| w.start);
    let mut joined: Vec<Window> = Vec::new();
    for w in result {
        if let Some(last) = joined.last_mut() {
            if w.start < last.end {
                bail!("overlapping_us_windows");
            }
            if last.end == w.start && last.code == w.code {
                last.end = w.end;
                continue;
            }
        }
        joined.push(w);
    }
    Ok(joined)
}
fn evaluate(root: &str, exchange: &str, at: i64, after_decision: impl FnOnce()) -> Authority {
    let mut answer = Authority::empty(exchange, at, "unknown", "calendar_unverified");
    let Some(instant) = DateTime::from_timestamp(at, 0) else {
        return Authority::empty(exchange, at, "unavailable", "invalid_clock");
    };
    // Candidate date comes from the existing timetable; it is not calendar proof.
    let candidate = crate::us_session::at(at).trading_date;
    let Ok(date) = NaiveDate::parse_from_str(&candidate, "%Y-%m-%d") else {
        return answer;
    };
    // The date changes at the contract's previous-day window start, not midnight.
    let snapshot = match live_snapshot::load(root) {
        Ok(s) => s,
        Err(_) => {
            return Authority::empty(exchange, at, "unavailable", "calendar_snapshot_unavailable")
        }
    };
    if let Some(d) = snapshot
        .contract
        .axes
        .get("us")
        .and_then(|v| v.iter().find(|w| w.code == "daytime_previous"))
    {
        if let Ok(boundary) = local_epoch(date, d.start + 86400) {
            if boundary > at {
                answer.valid_until = answer.valid_until.min(boundary);
            }
        }
    }
    let result = (|| -> Result<()> {
        let entry = snapshot.entry("us", "regular", &date.format("%Y%m%d").to_string())?;
        if entry.state == CalendarState::Unverified {
            answer.calendar_state = Some(CalendarState::Unverified);
            answer.basis = Some("unverified".into());
            return Ok(());
        }
        validate_live_entry(&snapshot.contract, &entry)?;
        let applied = windows(&snapshot.contract, &entry, date)?;
        for w in &applied {
            for edge in [w.start, w.end] {
                if edge > at {
                    answer.valid_until = answer.valid_until.min(edge);
                }
            }
        }
        let active = applied
            .iter()
            .find(|w| w.start <= instant.timestamp() && at < w.end);
        if active.is_none() {
            let mut code = crate::us_session::at(at).code;
            // An ended regular window leaves after-session authority to its own evidence.
            if code == "regular" && applied.iter().any(|w| w.code == "regular" && w.end <= at) {
                code = "after";
            }
            if live_snapshot::unverified_us_session(&entry, code) {
                answer.reason = "boundary_history_unverified".into();
                return Ok(());
            }
        }
        answer.state = if entry.state.is_open() && active.is_some() {
            "open"
        } else {
            "closed"
        }
        .into();
        answer.reason = if !entry.state.is_open() {
            "calendar_closed"
        } else if active.is_none() {
            "outside_session_window"
        } else {
            "active_session"
        }
        .into();
        answer.trading_date = Some(date.format("%Y-%m-%d").to_string());
        answer.calendar_state = Some(entry.state);
        answer.basis = Some(entry.state.basis().into());
        if answer.state == "open" {
            let w = active.context("active_window")?;
            answer.active_session = Some(w.code.clone());
            answer.session_start_ts = Some(w.start);
        }
        answer.slot_generation = Some(snapshot.contract.sha256.clone());
        answer.calendar_generation = Some(
            intraday_generation::hash(&json!([
                "n15-b1-calendar.v1",
                "us",
                "regular",
                entry.date,
                entry.state,
                entry.state.basis(),
                entry.source,
                entry.proof,
                entry.boundary_overrides,
                entry.holiday_observation
            ]))
            .map_err(anyhow::Error::msg)?,
        );
        answer.authority_generation = Some(
            intraday_generation::hash(&json!([
                "n15-b1-authority.v1",
                1,
                "us",
                "regular",
                answer.state,
                answer.trading_date,
                answer.active_session,
                answer.session_start_ts,
                answer.slot_generation,
                answer.calendar_generation,
                applied
                    .iter()
                    .map(|w| json!([w.code, w.start, w.end]))
                    .collect::<Vec<_>>()
            ]))
            .map_err(anyhow::Error::msg)?,
        );
        Ok(())
    })();
    if result.is_err() {
        // Invalid date evidence must not extend a boundary already established
        // by this still-current contract. Failure changes authority, not time.
        let deadline = answer.valid_until;
        answer = Authority::empty(exchange, at, "unknown", "calendar_evidence_invalid");
        answer.valid_until = deadline;
    }
    after_decision();
    if !snapshot.is_current().unwrap_or(false) {
        return Authority::empty(exchange, at, "unknown", "calendar_generation_changed");
    }
    if answer.slot_generation.is_none() {
        answer.slot_generation = Some(snapshot.contract.sha256.clone());
    }
    answer
}

/// Chart coordinates use the existing session declarations. Calendar evidence
/// remains diagnostic here; the public safety authority above stays independent.
pub(crate) fn desk_context(
    root: &str,
    exchange: &str,
    at: i64,
    trading_dates: &[String],
) -> Result<DeskAuthorityContext> {
    if !matches!(exchange, "NAS" | "NYS" | "AMS") {
        bail!("unsupported_exchange");
    }
    let contract = Contract::load()?;
    let snapshot = live_snapshot::load(root).ok();
    let mut authority = evaluate(root, exchange, at, || {});
    let mut requested = trading_dates.to_vec();
    if requested.is_empty() {
        use chrono::Timelike;
        let local=DateTime::from_timestamp(at,0).context("invalid_clock")?.with_timezone(&New_York);
        let opening=crate::us_session::WINDOWS.iter().find(|w|w.code==crate::us_session::REGULAR).context("regular_window")?.start_min;
        let mut date=local.date_naive();
        if (local.hour()*60+local.minute()) < opening as u32 {
            date=date.pred_opt().context("date_overflow")?;
            while matches!(chrono::Datelike::weekday(&date),chrono::Weekday::Sat|chrono::Weekday::Sun) {date=date.pred_opt().context("date_overflow")?;}
        }
        requested.push(date.to_string());
    }
    requested.sort();
    requested.dedup();
    let mut applied: Vec<DeskSessionWindow> = Vec::new();
    let mut calendar_parts = Vec::new();
    for trading_date in requested {
        let date = NaiveDate::parse_from_str(&trading_date, "%Y-%m-%d")?;
        let generation = snapshot.as_ref().and_then(|s| {
            s.entry("us", "regular", &date.format("%Y%m%d").to_string()).ok()
        }).and_then(|entry| intraday_generation::hash(&json!(entry)).ok()).unwrap_or_default();
        if !generation.is_empty() { calendar_parts.push(json!([trading_date, generation])); }
        // A known schedule may describe coordinates; its absence or closed/
        // unverified state cannot prevent reading actual provider observations.
        let declared = snapshot.as_ref().and_then(|s| {
            let entry = s.entry("us", "regular", &date.format("%Y%m%d").to_string()).ok()?;
            if !entry.state.is_open() || validate_live_entry(&contract, &entry).is_err() { return None; }
            windows(&contract, &entry, date).ok()
        }).filter(|windows| !windows.is_empty());
        let declared = match declared {
            Some(windows) => windows,
            None => {
                let mut declarations = contract.axes.get("us").context("us_session_windows")?.iter().collect::<Vec<_>>();
                declarations.sort_by_key(|w| w.start);
                let mut joined: Vec<Window> = Vec::new();
                for w in declarations {
                    let code = session(&w.code)?;
                    let start = local_epoch(date, w.start)?;
                    let end = local_epoch(date, w.end)?;
                    if let Some(last) = joined.last_mut() {
                        if last.code == code && last.end == start { last.end = end; continue; }
                    }
                    joined.push(Window { code: code.into(), start, end });
                }
                joined
            }
        };
        applied.extend(declared.into_iter().map(|w| DeskSessionWindow {
            trading_date: trading_date.clone(), session: w.code,
            session_start_ts: w.start, end_ts: w.end,
            calendar_generation: generation.clone(), slot_generation: contract.sha256.clone(),
        }));
    }
    let selected_date = applied.iter().map(|w|w.trading_date.clone()).max().context("missing_requested_date")?;
    let active = applied.iter().find(|w| w.trading_date == selected_date
        && w.session_start_ts <= at && at < w.end_ts);
    authority.state = if active.is_some() { "open" } else { "closed" }.into();
    authority.reason = if active.is_some() { "active_session" } else { "outside_session_window" }.into();
    authority.trading_date = Some(selected_date);
    authority.active_session = active.map(|w| w.session.clone());
    authority.session_start_ts = active.map(|w| w.session_start_ts);
    authority.valid_until = active.map_or(at.saturating_add(30), |w| w.end_ts.min(at.saturating_add(30)));
    authority.slot_generation = Some(contract.sha256.clone());
    authority.authority_generation = Some(intraday_generation::hash(&json!([
        exchange, authority.trading_date, authority.active_session, authority.session_start_ts,
        active.map(|w| w.end_ts), contract.sha256
    ])).map_err(anyhow::Error::msg)?);
    let calendar_generation = if calendar_parts.is_empty() { String::new() } else {
        intraday_generation::hash(&json!(calendar_parts)).map_err(anyhow::Error::msg)?
    };
    Ok(DeskAuthorityContext {
        authority, windows: applied, calendar_generation, slot_generation: contract.sha256,
    })
}

#[cfg(test)]
mod tests;
