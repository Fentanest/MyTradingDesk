//! One session-authority shape for domestic (KR) and US markets.
//!
//! The public wire fields, clock rules, null rules and hash rules are shared;
//! markets differ only in their calendar input: the WTS live calendar plus the
//! US slot contract / the domestic session contract. A browser clock never
//! decides a session, and an unverified calendar is never promoted.
use crate::{
    calendar_contract::{clock_seconds, Contract},
    intraday_generation,
    wts_calendar::{
        self as live_snapshot,
        types::{CalendarState, MarketCalendarEntry},
        validate_live_entry,
    },
};
use anyhow::{bail, Context, Result};
use axum::{
    extract::{Query, State},
    http::{header, StatusCode},
    response::IntoResponse,
    routing::get,
    Json, Router,
};
use chrono::{DateTime, NaiveDate, TimeZone, Utc};
use chrono_tz::{America::New_York, Asia::Seoul};
use serde::{Deserialize, Serialize};
use serde_json::json;
use std::collections::BTreeMap;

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
    /// Display-only handoff for the session/calendar boundary that cut
    /// `valid_until`. Orders must never be promoted through this field: the
    /// client keeps the order authority fail-closed until a fresh server
    /// response arrives. Omitted when no boundary is within the 30s horizon.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub next_authority: Option<Box<Authority>>,
}

impl Authority {
    pub(crate) fn empty(exchange: &str, at: i64, state: &str, reason: &str) -> Self {
        Self::empty_market("us", exchange, at, state, reason)
    }
    pub(crate) fn empty_market(
        market: &str,
        exchange: &str,
        at: i64,
        state: &str,
        reason: &str,
    ) -> Self {
        Self {
            schema_version: 1,
            market: market.into(),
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
            next_authority: None,
        }
    }
}

#[derive(Clone)]
pub(crate) struct AuthorityState {
    pub(crate) root: String,
    pub(crate) clock: fn() -> i64,
}

#[derive(Deserialize)]
struct AuthorityQuery {
    market: Option<String>,
    exchange: String,
}

pub(crate) fn routes<S: Clone + Send + Sync + 'static>(root: String) -> Router<S> {
    routes_with_clock(root, || Utc::now().timestamp())
}

fn routes_with_clock<S: Clone + Send + Sync + 'static>(
    root: String,
    clock: fn() -> i64,
) -> Router<S> {
    authority_routes_with_clock("/api/session-authority", root, clock, handler)
}

/// Shared Axum wiring for every session-authority route: one state shape and
/// the same clock-injection seam. Callers supply only path and handler.
pub(crate) fn authority_routes_with_clock<S, H, T>(
    path: &'static str,
    root: String,
    clock: fn() -> i64,
    handler: H,
) -> Router<S>
where
    S: Clone + Send + Sync + 'static,
    H: axum::handler::Handler<T, AuthorityState> + Clone + Send + Sync + 'static,
    T: 'static,
{
    Router::new()
        .route(path, get(handler))
        .with_state(AuthorityState { root, clock })
}

async fn handler(
    State(state): State<AuthorityState>,
    Query(query): Query<AuthorityQuery>,
) -> impl IntoResponse {
    let market = query.market.as_deref().unwrap_or("us");
    if !matches!(market, "kr" | "us") {
        return (
            StatusCode::BAD_REQUEST,
            [(header::CACHE_CONTROL, "no-store")],
            Json(json!({"state":"unavailable","reason":"unsupported_market"})),
        );
    }
    if !supported_exchange(market, &query.exchange) {
        return (
            StatusCode::BAD_REQUEST,
            [(header::CACHE_CONTROL, "no-store")],
            Json(json!({"state":"unavailable","reason":"unsupported_exchange"})),
        );
    }
    let at = (state.clock)();
    let market = market.to_owned();
    let exchange = query.exchange.clone();
    let fallback_market = market.clone();
    let answer = tokio::task::spawn_blocking(move || match market.as_str() {
        "kr" => evaluate_kr(&state.root, &query.exchange, at, || {}),
        _ => evaluate_us(&state.root, &query.exchange, at, || {}),
    })
    .await
    .unwrap_or_else(|_| {
        Authority::empty_market(
            &fallback_market,
            &exchange,
            at,
            "unavailable",
            "authority_task_failed",
        )
    });
    (
        StatusCode::OK,
        [(header::CACHE_CONTROL, "no-store")],
        Json(json!(answer)),
    )
}

fn supported_exchange(market: &str, exchange: &str) -> bool {
    match market {
        "kr" => matches!(exchange, "KRX" | "NXT" | "UN"),
        "us" => matches!(exchange, "NAS" | "NYS" | "AMS"),
        _ => false,
    }
}

// ---------------------------------------------------------------------------
// US authority: unchanged values and hash inputs from us_session_authority.
// ---------------------------------------------------------------------------

#[derive(Clone, Debug)]
pub(crate) struct Window {
    pub(crate) code: String,
    pub(crate) start: i64,
    pub(crate) end: i64,
}

pub(crate) fn session(code: &str) -> Result<&str> {
    match code {
        "daytime_previous" | "daytime_current" => Ok("daytime"),
        "premarket" | "regular" | "after" => Ok(code),
        _ => bail!("unknown_session_window"),
    }
}

pub(crate) fn windows(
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

pub(crate) fn evaluate_us(
    root: &str,
    exchange: &str,
    at: i64,
    after_decision: impl FnOnce(),
) -> Authority {
    if DateTime::from_timestamp(at, 0).is_none() {
        return Authority::empty(exchange, at, "unavailable", "invalid_clock");
    }
    // Candidate date comes from the existing timetable; it is not calendar proof.
    let candidate = crate::us_session::at(at).trading_date;
    if NaiveDate::parse_from_str(&candidate, "%Y-%m-%d").is_err() {
        return Authority::empty(exchange, at, "unknown", "calendar_unverified");
    }
    let snapshot = match live_snapshot::load(root) {
        Ok(s) => s,
        Err(_) => {
            return Authority::empty(exchange, at, "unavailable", "calendar_snapshot_unavailable")
        }
    };
    // One immutable snapshot evaluates both the current instant and, when the
    // answer was cut by a boundary inside the 30s horizon, that boundary.
    let mut answer = evaluate_us_with_snapshot(&snapshot, exchange, at);
    attach_next_authority(&mut answer, at, |boundary| {
        evaluate_us_with_snapshot(&snapshot, exchange, boundary)
    });
    after_decision();
    if !snapshot.is_current().unwrap_or(false) {
        return Authority::empty(exchange, at, "unknown", "calendar_generation_changed");
    }
    answer
}

/// Evaluate one US instant against an already-loaded immutable snapshot.
fn evaluate_us_with_snapshot(
    snapshot: &live_snapshot::LiveSnapshot,
    exchange: &str,
    at: i64,
) -> Authority {
    let mut answer = Authority::empty(exchange, at, "unknown", "calendar_unverified");
    if DateTime::from_timestamp(at, 0).is_none() {
        return Authority::empty(exchange, at, "unavailable", "invalid_clock");
    }
    let candidate = crate::us_session::at(at).trading_date;
    let Ok(date) = NaiveDate::parse_from_str(&candidate, "%Y-%m-%d") else {
        return answer;
    };
    // The date changes at the contract's previous-day window start, not midnight.
    if let Some(d) = snapshot
        .contract
        .axes
        .get("us")
        .and_then(|v| v.iter().find(|w| w.code == "daytime_previous"))
    {
        if let Some(boundary) = crate::util::local_epoch(date, d.start + 86400, New_York) {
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
            .find(|w| w.start <= at && at < w.end);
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
    if answer.slot_generation.is_none() {
        answer.slot_generation = Some(snapshot.contract.sha256.clone());
    }
    answer
}

/// Attach the boundary authority only when the answer was cut by an edge inside
/// the 30-second trust horizon. Display may cross the boundary with this value;
/// orders never use it (the client stays fail-closed until a fresh response).
fn attach_next_authority(answer: &mut Authority, at: i64, evaluate: impl FnOnce(i64) -> Authority) {
    if !matches!(answer.state.as_str(), "open" | "closed") {
        return;
    }
    let boundary = answer.valid_until;
    if boundary <= at || boundary >= at.saturating_add(30) {
        return;
    }
    let mut next = evaluate(boundary);
    if !matches!(next.state.as_str(), "open" | "closed")
        || next.as_of != boundary
        || next.next_authority.is_some()
    {
        return;
    }
    // The whole response may never trust beyond `at + 30`.
    next.valid_until = next.valid_until.min(at.saturating_add(30));
    if next.valid_until <= next.as_of {
        return;
    }
    answer.next_authority = Some(Box::new(next));
}

// ---------------------------------------------------------------------------
// KR authority: domestic contract boundaries plus the WTS domestic calendar.
// ---------------------------------------------------------------------------

#[derive(Clone, Debug, Deserialize)]
struct KrContract {
    version: u32,
    timezone: String,
    boundaries: BTreeMap<String, i64>,
    effective_selector: KrSelector,
    projections: KrProjections,
}

#[derive(Clone, Debug, Deserialize)]
struct KrSelector {
    rules: Vec<KrRule>,
    legacy_overrides: KrLegacy,
}

#[derive(Clone, Debug, Deserialize)]
struct KrRule {
    effective_from: String,
}

#[derive(Clone, Debug, Deserialize)]
struct KrLegacy {
    boundaries: BTreeMap<String, i64>,
    krx_phase: KrPhase,
    desk_window: KrLegacyDeskWindow,
}

#[derive(Clone, Debug, Deserialize)]
struct KrLegacyDeskWindow {
    code: String,
}

#[derive(Clone, Debug, Deserialize)]
struct KrProjections {
    venue_phase_windows: BTreeMap<String, Vec<KrPhase>>,
    desk_windows: Vec<KrDeskWindow>,
}

#[derive(Clone, Debug, Deserialize)]
struct KrDeskWindow {
    code: String,
    start_boundary: String,
    end_boundary: String,
}

#[derive(Clone, Debug, Deserialize)]
struct KrPhase {
    phase: String,
    start_boundary: String,
    end_boundary: String,
}

#[derive(Clone, Debug)]
struct KrWindow {
    code: String,
    start: i64,
    end: i64,
}

fn load_kr_contract() -> Result<(KrContract, String)> {
    let path = crate::calendar_contract::contract_dir().join("domestic-session-contract.json");
    let raw = std::fs::read(&path)?;
    let contract: KrContract = serde_json::from_slice(&raw)?;
    if contract.version != 3
        || contract.timezone != "Asia/Seoul"
        || contract.effective_selector.rules.len() != 1
        || !contract.projections.venue_phase_windows.contains_key("krx")
        || !contract.projections.venue_phase_windows.contains_key("nxt")
        || contract.projections.desk_windows.is_empty()
    {
        bail!("domestic_session_contract_invalid");
    }
    Ok((contract, crate::calendar_contract::hash(&raw)))
}

fn kr_boundary(contract: &KrContract, name: &str) -> Result<i64> {
    contract
        .boundaries
        .get(name)
        .copied()
        .with_context(|| format!("unknown_domestic_boundary:{name}"))
}

fn kr_legacy_boundary(contract: &KrContract, name: &str) -> Result<i64> {
    contract
        .effective_selector
        .legacy_overrides
        .boundaries
        .get(name)
        .or_else(|| contract.boundaries.get(name))
        .copied()
        .with_context(|| format!("unknown_domestic_boundary:{name}"))
}

fn kr_phase_code(axis: &str, raw: &str) -> Result<String> {
    match (axis, raw) {
        // Only the contract's executable override codes are projected. NXT
        // after-hours exposes `after_execution`; order-entry-only or closing
        // price codes are not evidence of continuous after-hours trading.
        ("krx", "opening_auction" | "regular" | "closing_auction") => Ok(raw.into()),
        ("nxt", "pre" | "main") => Ok(raw.into()),
        ("nxt", "after_execution") => Ok("after".into()),
        _ => bail!("unsupported_domestic_override_code"),
    }
}

fn kr_axis_windows(
    contract: &KrContract,
    axis: &str,
    entry: &MarketCalendarEntry,
    date: NaiveDate,
) -> Result<Vec<KrWindow>> {
    let mut windows = Vec::new();
    if let Some(overrides) = &entry.boundary_overrides {
        for window in &overrides.windows {
            if overrides
                .suppressed_windows
                .iter()
                .any(|code| code == &window.window_code)
            {
                continue;
            }
            let start = clock_seconds(&window.start)?;
            let end = clock_seconds(&window.end)?;
            if start >= end {
                bail!("invalid_domestic_override_window");
            }
            windows.push(KrWindow {
                code: kr_phase_code(axis, &window.window_code)?,
                start,
                end,
            });
        }
    } else {
        let declarations = contract
            .projections
            .venue_phase_windows
            .get(axis)
            .with_context(|| format!("missing_venue_phase_windows:{axis}"))?;
        let trading_date = date.format("%Y-%m-%d").to_string();
        let legacy = trading_date.as_str() < contract.effective_selector.rules[0].effective_from.as_str();
        for declaration in declarations {
            if axis == "krx" && legacy && declaration.phase == "krx_aftermarket" {
                let phase = &contract.effective_selector.legacy_overrides.krx_phase;
                windows.push(KrWindow {
                    code: phase.phase.clone(),
                    start: kr_legacy_boundary(contract, &phase.start_boundary)?,
                    end: kr_legacy_boundary(contract, &phase.end_boundary)?,
                });
                continue;
            }
            windows.push(KrWindow {
                code: declaration.phase.clone(),
                start: kr_boundary(contract, &declaration.start_boundary)?,
                end: kr_boundary(contract, &declaration.end_boundary)?,
            });
        }
    }
    windows.sort_by_key(|w| w.start);
    for pair in windows.windows(2) {
        if pair[1].start < pair[0].end {
            bail!("overlapping_domestic_windows");
        }
    }
    Ok(windows)
}

/// Unified desk projection. The domestic contract owns the combined screen
/// phases; an override day has no combined projection in the contract.
fn kr_desk_windows(contract: &KrContract, date: NaiveDate) -> Result<Vec<KrWindow>> {
    let trading_date = date.format("%Y-%m-%d").to_string();
    let legacy = trading_date.as_str() < contract.effective_selector.rules[0].effective_from.as_str();
    let legacy_code = &contract.effective_selector.legacy_overrides.desk_window.code;
    let mut windows = Vec::new();
    for window in &contract.projections.desk_windows {
        let code = if legacy && window.code == "nxt_after" {
            legacy_code.clone()
        } else {
            window.code.clone()
        };
        windows.push(KrWindow {
            code,
            start: kr_boundary(contract, &window.start_boundary)?,
            end: kr_boundary(contract, &window.end_boundary)?,
        });
    }
    windows.sort_by_key(|w| w.start);
    for pair in windows.windows(2) {
        if pair[1].start < pair[0].end {
            bail!("overlapping_domestic_windows");
        }
    }
    Ok(windows)
}

pub(crate) fn evaluate_kr(
    root: &str,
    exchange: &str,
    at: i64,
    after_decision: impl FnOnce(),
) -> Authority {
    let Some(instant) = DateTime::from_timestamp(at, 0) else {
        return Authority::empty_market("kr", exchange, at, "unavailable", "invalid_clock");
    };
    let date = instant.with_timezone(&Seoul).date_naive();
    if Seoul
        .from_local_datetime(&date.and_hms_opt(0, 0, 0).expect("midnight"))
        .single()
        .is_none()
    {
        return Authority::empty_market("kr", exchange, at, "unavailable", "invalid_clock");
    }
    let (contract, contract_hash) = match load_kr_contract() {
        Ok(value) => value,
        Err(_) => {
            return Authority::empty_market("kr", exchange, at, "unavailable", "contract_unavailable")
        }
    };
    let snapshot = match live_snapshot::load(root) {
        Ok(value) => value,
        Err(_) => {
            return Authority::empty_market(
                "kr",
                exchange,
                at,
                "unavailable",
                "calendar_snapshot_unavailable",
            )
        }
    };
    if !matches!(exchange, "KRX" | "NXT" | "UN") {
        return Authority::empty_market("kr", exchange, at, "unavailable", "unsupported_exchange");
    }
    // One immutable contract/snapshot evaluates both the current instant and,
    // when the answer was cut by a boundary inside the 30s horizon, that boundary.
    let mut answer = evaluate_kr_with_snapshot(&contract, &contract_hash, &snapshot, exchange, at);
    attach_next_authority(&mut answer, at, |boundary| {
        evaluate_kr_with_snapshot(&contract, &contract_hash, &snapshot, exchange, boundary)
    });
    after_decision();
    if !snapshot.is_current().unwrap_or(false) {
        return Authority::empty_market("kr", exchange, at, "unknown", "calendar_generation_changed");
    }
    answer
}

/// Evaluate one domestic instant against the same checked contract, contract
/// hash and immutable calendar snapshot.
fn evaluate_kr_with_snapshot(
    contract: &KrContract,
    contract_hash: &str,
    snapshot: &live_snapshot::LiveSnapshot,
    exchange: &str,
    at: i64,
) -> Authority {
    let mut answer = Authority::empty_market("kr", exchange, at, "unknown", "calendar_unverified");
    let Some(instant) = DateTime::from_timestamp(at, 0) else {
        return Authority::empty_market("kr", exchange, at, "unavailable", "invalid_clock");
    };
    let date = instant.with_timezone(&Seoul).date_naive();
    let Ok(midnight) = Seoul
        .from_local_datetime(&date.and_hms_opt(0, 0, 0).expect("midnight"))
        .single()
        .context("ambiguous_domestic_midnight")
    else {
        return Authority::empty_market("kr", exchange, at, "unavailable", "invalid_clock");
    };
    let day_end = midnight.timestamp().saturating_add(86_400);
    answer.valid_until = answer.valid_until.min(day_end);
    let axes: &[&str] = match exchange {
        "KRX" => &["krx"],
        "NXT" => &["nxt"],
        "UN" => &["krx", "nxt"],
        _ => {
            return Authority::empty_market("kr", exchange, at, "unavailable", "unsupported_exchange")
        }
    };
    let date_text = date.format("%Y%m%d").to_string();
    let result = (|| -> Result<()> {
        let mut entries: Vec<(&str, MarketCalendarEntry)> = Vec::new();
        for axis in axes {
            match snapshot.entry("kr", axis, &date_text) {
                Ok(entry) => entries.push((*axis, entry)),
                Err(_) => {
                    answer.reason = "calendar_unverified".into();
                    return Ok(());
                }
            }
        }
        let unverified = entries
            .iter()
            .filter(|(_, entry)| entry.state == CalendarState::Unverified)
            .count();
        if unverified > 0 {
            if unverified == entries.len() {
                answer.calendar_state = Some(CalendarState::Unverified);
                answer.basis = Some("unverified".into());
            }
            answer.reason = "calendar_unverified".into();
            return Ok(());
        }
        for (axis, entry) in &entries {
            if crate::wts_official_native::open_schedule_unverified(entry) {
                bail!("official_schedule_unverified");
            }
            if validate_live_entry(&snapshot.contract, entry).is_err() {
                bail!("calendar_evidence_invalid");
            }
            if entry.state.is_open()
                && entry.state.is_confirmed()
                && entry.boundary_overrides.is_none()
                && *axis != "nxt"
                && !live_snapshot::ordinary_kr_schedule(entry)
                && !live_snapshot::import::ordinary(entry)
            {
                bail!("boundary_history_unverified");
            }
        }
        let open_count = entries
            .iter()
            .filter(|(_, entry)| entry.state.is_open())
            .count();
        let all_open = open_count == entries.len();
        let any_projected = entries
            .iter()
            .any(|(_, entry)| !entry.state.is_confirmed());
        if exchange == "UN" {
            // The contract has no combined projection for a mixed venue day or
            // for a complete boundary replacement. Do not invent one.
            if !all_open && open_count > 0 {
                bail!("desk_projection_unverified");
            }
            if all_open
                && entries
                    .iter()
                    .any(|(_, entry)| entry.boundary_overrides.is_some())
            {
                bail!("desk_projection_unverified");
            }
        }
        let market_open = if exchange == "UN" {
            all_open
        } else {
            open_count > 0
        };
        let calendar_state = if market_open {
            if any_projected {
                CalendarState::RuleProjectedOpen
            } else {
                CalendarState::ConfirmedOpen
            }
        } else if any_projected {
            CalendarState::RuleProjectedClosed
        } else {
            CalendarState::ConfirmedClosed
        };
        answer.trading_date = Some(date.format("%Y-%m-%d").to_string());
        answer.calendar_state = Some(calendar_state);
        answer.basis = Some(calendar_state.basis().into());
        let mut applied: Vec<KrWindow> = Vec::new();
        let mut per_axis: Vec<serde_json::Value> = Vec::new();
        for (axis, entry) in &entries {
            per_axis.push(json!([
                axis,
                entry.state,
                entry.state.basis(),
                entry.source,
                entry.proof,
                entry.boundary_overrides,
                entry.holiday_observation
            ]));
        }
        if exchange == "UN" && all_open {
            applied = kr_desk_windows(contract, date)?;
        } else {
            for (axis, entry) in &entries {
                if entry.state.is_open() {
                    applied.extend(kr_axis_windows(contract, axis, entry, date)?);
                }
            }
        }
        applied.sort_by_key(|w| (w.start, w.end));
        for window in &applied {
            for edge in [window.start, window.end] {
                let edge = midnight.timestamp().saturating_add(edge);
                if edge > at {
                    answer.valid_until = answer.valid_until.min(edge);
                }
            }
        }
        let active = applied
            .iter()
            .find(|window| {
                let start = midnight.timestamp().saturating_add(window.start);
                let end = midnight.timestamp().saturating_add(window.end);
                start <= at
                    && at < end
                    && !(exchange == "UN"
                        && matches!(window.code.as_str(), "closed_before" | "closed_after"))
            })
            .cloned();
        answer.reason = if !market_open {
            "calendar_closed"
        } else if active.is_none() {
            "outside_session_window"
        } else {
            "active_session"
        }
        .into();
        answer.state = if market_open && active.is_some() {
            "open"
        } else {
            "closed"
        }
        .into();
        if let Some(window) = active {
            answer.active_session = Some(window.code);
            answer.session_start_ts = Some(midnight.timestamp().saturating_add(window.start));
        }
        answer.slot_generation = Some(contract_hash.to_string());
        answer.calendar_generation = Some(
            intraday_generation::hash(&json!([
                "n15-b1-calendar.v1",
                "kr",
                axes,
                date.format("%Y-%m-%d").to_string(),
                per_axis
            ]))
            .map_err(anyhow::Error::msg)?,
        );
        answer.authority_generation = Some(
            intraday_generation::hash(&json!([
                "n15-b1-authority.v1",
                1,
                "kr",
                exchange,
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
    if let Err(error) = result {
        let message = error.to_string();
        let unverified = message == "boundary_history_unverified";
        let reason = match message.as_str() {
            "boundary_history_unverified"
            | "official_schedule_unverified"
            | "desk_projection_unverified" => message.as_str(),
            _ => "calendar_evidence_invalid",
        };
        let deadline = answer.valid_until;
        // A boundary-history failure is still a calendar state we observed.
        answer = Authority::empty_market("kr", exchange, at, "unknown", reason);
        if unverified {
            answer.calendar_state = Some(CalendarState::Unverified);
            answer.basis = Some("unverified".into());
        }
        answer.valid_until = deadline;
    }
    if answer.slot_generation.is_none() {
        answer.slot_generation = Some(contract_hash.to_string());
    }
    answer
}

#[cfg(test)]
mod tests;
