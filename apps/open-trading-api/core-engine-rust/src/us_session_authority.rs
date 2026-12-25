//! N15 B1: one immutable live calendar/slot snapshot owns session identity.
//! Default-clock fallback after invalid evidence and mixing a fresh revision
//! into an old decision were rejected. This API has no broker or candle writer.
//! The shared authority shape lives in `session_authority`; this module keeps
//! the legacy US route and the US-only desk chart context.
use crate::{
    calendar_contract::Contract, intraday_generation, session_authority,
    wts_calendar::{self as live_snapshot, validate_live_entry},
};
use anyhow::{bail, Context, Result};
use axum::{
    extract::{Query, State},
    http::{header, StatusCode},
    response::IntoResponse,
    Json, Router,
};
use chrono::{DateTime, Utc};
use chrono_tz::America::New_York;
use serde::{Deserialize, Serialize};
use serde_json::json;

pub(crate) use crate::session_authority_core::{Authority, AuthorityState};
use crate::session_authority_core::local_epoch;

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
    session_authority::authority_routes_with_clock(
        "/api/overseas/session-authority",
        root,
        clock,
        handler,
    )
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
    let answer = tokio::task::spawn_blocking(move || {
        evaluate(&state.root, &query.exchange, at, || {})
    })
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

/// The legacy US route calls the same evaluator as `/api/session-authority`.
fn evaluate(root: &str, exchange: &str, at: i64, after_decision: impl FnOnce()) -> Authority {
    session_authority::evaluate_us(root, exchange, at, after_decision)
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
    // The chart-embedded authority is identity/display only and never a
    // confirmation lifetime: no display handoff belongs in this payload.
    authority.next_authority = None;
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
        let date = chrono::NaiveDate::parse_from_str(&trading_date, "%Y-%m-%d")?;
        let generation = snapshot.as_ref().and_then(|s| {
            s.entry("us", "regular", &date.format("%Y%m%d").to_string()).ok()
        }).and_then(|entry| intraday_generation::hash(&json!(entry)).ok()).unwrap_or_default();
        if !generation.is_empty() { calendar_parts.push(json!([trading_date, generation])); }
        // A known schedule may describe coordinates; its absence or closed/
        // unverified state cannot prevent reading actual provider observations.
        let declared = snapshot.as_ref().and_then(|s| {
            let entry = s.entry("us", "regular", &date.format("%Y%m%d").to_string()).ok()?;
            if !entry.state.is_open() || validate_live_entry(&contract, &entry).is_err() { return None; }
            session_authority::windows(&contract, &entry, date).ok()
        }).filter(|windows| !windows.is_empty());
        let declared = match declared {
            Some(windows) => windows,
            None => {
                let mut declarations = contract.axes.get("us").context("us_session_windows")?.iter().collect::<Vec<_>>();
                declarations.sort_by_key(|w| w.start);
                let mut joined: Vec<session_authority::Window> = Vec::new();
                for w in declarations {
                    let code = session_authority::session(&w.code)?;
                    let start = local_epoch(date, w.start)
                        .context("ambiguous_or_nonexistent_boundary")?;
                    let end = local_epoch(date, w.end)
                        .context("ambiguous_or_nonexistent_boundary")?;
                    if let Some(last) = joined.last_mut() {
                        if last.code == code && last.end == start { last.end = end; continue; }
                    }
                    joined.push(session_authority::Window { code: code.into(), start, end });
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
