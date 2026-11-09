//! SPLIT-P3A: core-owned, disposable broker history; no candle ledger/WAL.
//! Identity includes adjustment and selected session. Only calendar-settled
//! provider bars persist. Every read validates the last two settled bars before
//! admitting history; failure never promotes the saved copy to verified data.
pub(crate) mod query_window;
mod index_year;
pub(crate) use index_year::visible_at as index_year_visible_at;
mod provider;
pub(crate) mod revalidation;
mod minute_display;
use minute_display::MinuteDisplayInput;
mod ownership;
pub(crate) mod control;
mod finality;
pub(crate) mod display_acquisition;
#[cfg(test)]
mod tests;

use crate::candle::Candle;
use crate::candle_expectations::{
    Calendar, DateRange, ExpectationEngine, MarketCalendarEntry, PeriodOutcome, PeriodState,
    SlotOutcome,
};
use anyhow::{bail, Context, Result};
use axum::{
    extract::{Json, State},
    http::StatusCode,
};
use chrono::{DateTime, NaiveDate, Utc};
use serde::{Deserialize, Serialize};
use std::{
    collections::BTreeMap,
    path::Path,
    sync::{Arc, LazyLock},
};

pub(crate) const MAX_BARS: usize = 2048;
const MAX_FILES: usize = 128;
const MAX_BYTES: u64 = 512 * 1024;
// Only synchronous directory mutations share a lock. Broker waits are serialized
// by cache coordinate, so a minute backfill cannot block unrelated daily charts.
static STORE: LazyLock<std::sync::Mutex<()>> = LazyLock::new(|| std::sync::Mutex::new(()));

// Slow-provider timing fixtures must own the process-wide OWNER without other
// fixtures consuming their quote lease while they wait. Match the chart-cache
// tests' mutex/poison-recovery convention, and hold it for the entire fixture.
#[cfg(test)]
pub(crate) fn lock_owner_tests() -> std::sync::MutexGuard<'static, ()> {
    static LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());
    LOCK.lock().unwrap_or_else(|error| error.into_inner())
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub struct Key {
    pub market: String,
    pub axis: String,
    pub symbol: String,
    pub timeframe: String,
    pub adjusted: bool,
    pub session: String,
}
impl Key {
    pub(crate) fn consumed_index_year(&self) -> bool {
        self.market == "us"
            && self.timeframe == "Y"
            && matches!(self.symbol.as_str(), "SPI@SPX" | "NAS@IXIC" | "DJI@DJI")
    }
    pub(crate) fn index(&self) -> bool {
        matches!(
            self.symbol.as_str(),
            "0001" | "1001" | "2001" | "SPI@SPX" | "NAS@IXIC" | "DJI@DJI" | "USI@SOXX"
        )
    }
    pub(crate) fn all_sessions(&self) -> bool {
        self.market == "us" && self.session == "all" && self.timeframe.ends_with('m') && !self.index()
    }
    fn validate(&self) -> Result<()> {
        if !matches!(
            self.timeframe.as_str(),
            "1m" | "3m"
                | "5m"
                | "10m"
                | "15m"
                | "30m"
                | "60m"
                | "120m"
                | "240m"
                | "D"
                | "W"
                | "M"
                | "Y"
        ) && !(self.all_sessions() && self.timeframe.strip_suffix('m')
            .and_then(|n| n.parse::<u32>().ok()).is_some_and(|n| (1..=240).contains(&n))) {
            bail!("unsupported timeframe");
        }
        match self.market.as_str() {
            "kr" => {
                if !matches!(self.axis.as_str(), "J" | "NX" | "UN") || self.session != self.axis {
                    bail!("KR selected session must match J/NX/UN axis; regular/after daily variants are display only");
                }
                if self.index() {
                    if self.axis != "J" || !matches!(self.symbol.as_str(), "0001" | "1001" | "2001")
                    {
                        bail!("KR index requires J");
                    }
                } else if self.symbol.len() != 6 || !self.symbol.bytes().all(|b| b.is_ascii_digit())
                {
                    bail!("invalid KR symbol");
                }
            }
            "us" => {
                if !matches!(
                    self.session.as_str(),
                    "daytime" | "premarket" | "regular" | "after"
                ) && !self.all_sessions() {
                    bail!("invalid US session");
                }
                if self.index() {
                    if self.symbol.split_once('@').map(|(axis, _)| axis) != Some(&self.axis)
                        || (!self.consumed_index_year()
                            && crate::ls_rest::ls_overseas_index_query(&self.timeframe).is_none())
                    {
                        bail!("invalid US index coordinate");
                    }
                } else if !matches!(self.axis.as_str(), "NAS" | "NYS" | "AMS")
                    || self.symbol.is_empty()
                    || self.symbol.len() > 20
                    || !self.symbol.bytes().all(|b| {
                        b.is_ascii_uppercase() || b.is_ascii_digit() || b == b'.' || b == b'-'
                    })
                {
                    bail!("invalid US coordinate");
                }
            }
            _ => bail!("invalid market"),
        }
        if self.index() && !self.adjusted {
            bail!("indices have only the provider's standard basis");
        }
        // Stock minute TRs have no selectable adjustment switch. Do not
        // promise adjusted history from a transport that only supplies raw bars.
        if !self.index() && self.timeframe.ends_with('m') && self.adjusted {
            bail!("stock minute adjustment is not selectable");
        }
        Ok(())
    }
    fn venue(&self) -> &str {
        match self.axis.as_str() {
            "J" => "krx",
            "NX" => "nxt",
            "UN" => "unified",
            _ => "regular",
        }
    }
    fn file_id(&self) -> Result<String> {
        Ok(crate::calendar_contract::hash(&serde_json::to_vec(self)?))
    }
}

#[derive(Clone, Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Request {
    pub key: Key,
    pub from: NaiveDate,
    pub to: NaiveDate,
    /// Both settlement and required final bar are evaluated at this instant.
    pub as_of: DateTime<Utc>,
    pub min_bars: usize,
}
impl Request {
    fn validate(&self) -> Result<()> {
        self.key.validate()?;
        if self.from > self.to
            || self.from.checked_add_months(chrono::Months::new(240)).is_none_or(|end| self.to > end)
            || self.min_bars == 0
            || self.min_bars > MAX_BARS
        {
            bail!("invalid range/min_bars");
        }
        Ok(())
    }
}

#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum Health {
    Healthy,
    Gap,
    NoTrade,
    ProviderNotProvided,
    QueryFailed,
    Unverified,
}
#[derive(Clone, Debug, Serialize)]
pub struct Bar {
    pub candle: Candle,
    pub state: PeriodState,
    pub settlement_at: i64,
    /// Live overlay authority, separate from next-day confirmation.
    pub current_bar: bool,
}
#[derive(Clone, Debug, Serialize)]
pub struct Continuity {
    pub ts: i64,
    pub state: Health,
}
#[derive(Clone, Debug, Serialize)]
pub struct Response {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub chart_acquisition: Option<crate::chart_observation::ChartAcquisition>,
    pub key: Key,
    pub source: String,
    pub as_of: DateTime<Utc>,
    pub bars: Vec<Bar>,
    /// Last provider observations for charts only. Never strategy input and
    /// never evidence that an overlap or missing interval has been verified.
    pub display_bars: Vec<Bar>,
    /// KR chart projection only; never saved or consumed by strategy readers.
    pub minute_display: Option<MinuteDisplayInput>,
    #[serde(skip)]
    pub(crate) observation: Option<crate::ls_rest::OverseasChartFetch>,
    #[serde(skip)]
    pub(crate) observation_check: Option<revalidation::Check>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub desk_chart_response: Option<serde_json::Value>,
    pub continuity: Vec<Continuity>,
    /// Older provider bars are returned unchanged, outside calendar continuity.
    pub continuity_from: Option<NaiveDate>,
    pub health: Health,
    pub verified: bool,
    pub block_new_buy: bool,
    pub block_additional_entry: bool,
    pub protection_requires_fresh_realtime_quote: bool,
    pub last_required_closed_ts: Option<i64>,
    pub discarded: bool,
    pub reason: Option<String>,
    pub provider_calls: usize,
    pub priority: &'static str,
}
#[derive(Clone, Deserialize, Serialize)]
struct Saved {
    key: Key,
    bars: Vec<Candle>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pending_before: Option<NaiveDate>,
    // Completed KR stock D query prefix. Missing pre-listing dates are not
    // gaps; old snapshots without this proof must perform one full read.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    covered_from: Option<NaiveDate>,
    // Keep previously observed availability even after adjustment invalidates
    // prices, so a newly missing oldest row cannot become "pre-listing".
    #[serde(default, skip_serializing_if = "Option::is_none")]
    first_supplied_ts: Option<i64>,
    #[serde(default)]
    krx_finality_version: u8,
}
#[derive(Clone, Debug)]
struct Expected {
    ts: i64,
    settled_at: i64,
    state: PeriodState,
    date: NaiveDate,
    current_bar: bool,
}
pub(crate) struct WtsCalendar(Arc<crate::wts_calendar::LiveSnapshot>);
impl Calendar for WtsCalendar {
    fn entry(&self, market: &str, venue: &str, date: NaiveDate) -> Result<MarketCalendarEntry> {
        let e = self
            .0
            .as_ref()
            .entry(market, venue, &date.format("%Y%m%d").to_string())?;
        crate::wts_calendar::validate_live_entry(&self.0.contract, &e)?;
        Ok(e)
    }
}
pub(crate) fn expectation_engine(root: &str) -> Result<ExpectationEngine<WtsCalendar>> {
    ExpectationEngine::with_calendar(
        WtsCalendar(crate::wts_calendar::load(root)?),
        &crate::calendar_contract::contract_dir(),
        0,
    )
}

/// Same owner, validation and broker budget as the HTTP endpoint.
pub(crate) async fn fetch(
    state: &crate::state::EngineState,
    request: &Request,
) -> Result<Response> {
    fetch_chart(state, request, false).await
}

async fn fetch_chart(state: &crate::state::EngineState, request: &Request, periodic: bool) -> Result<Response> {
    let mut provider = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: state.gateway_internal_url.clone(),
        coordinator: provider::coordinator().or_else(|| state.ls_auth.as_ref().and_then(|ls| ls.history_coordinator())),
        deadline: if request.key.all_sessions() {
            Some(control::deadline().map(|end| end - std::time::Duration::from_millis(500))
                .unwrap_or_else(|| tokio::time::Instant::now() + std::time::Duration::from_secs(15)))
        } else { control::deadline() },
    };
    Box::pin(read_with_intent(&state.data_root, request, &mut provider, false, periodic)).await
}

/// Provider period observations use the same coordinate owner, single-send
/// decoder, call budget and deadline as official history. They bypass storage:
/// API termination is not a settlement or persistence-completeness certificate.
pub(crate) async fn fetch_period_observation(
    state: &crate::state::EngineState, request: &Request,
    max_pages: u32, budget: std::time::Duration,
) -> Result<crate::ls_rest::OverseasChartFetch> {
    request.key.validate()?;
    if request.key.market != "us" || request.key.index()
        || request.key.timeframe.ends_with('m') || request.from > request.to
        || max_pages == 0 || max_pages as usize > provider::MAX_CALLS
    { bail!("invalid period observation"); }
    let deadline = control::deadline().map_or(tokio::time::Instant::now() + budget,
        |end| end.min(tokio::time::Instant::now() + budget));
    let owner = ownership::owner(&state.data_root, &request.key)?;
    let _owner = tokio::time::timeout_at(deadline, owner.lock()).await?;
    let provider = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(), gateway: state.gateway_internal_url.clone(),
        coordinator: provider::coordinator().or_else(|| state.ls_auth.as_ref().and_then(|ls| ls.history_coordinator())),
        deadline: Some(deadline),
    };
    let batch = provider.ls(request, &mut 0, None, max_pages as usize).await
        .map_err(|e| anyhow::anyhow!(e.reason))?;
    batch.observation.context("provider observation missing")
}

/// Watch-bot depth is a strategy warmup concern, not an entry-health failure.
pub(crate) async fn fetch_for_watch_bot(
    state: &crate::state::EngineState,
    request: &Request,
    deadline: Option<tokio::time::Instant>,
) -> Result<Response> {
    let mut provider = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: state.gateway_internal_url.clone(),
        coordinator: provider::coordinator().or_else(|| state.ls_auth.as_ref().and_then(|ls| ls.history_coordinator())),
        deadline,
    };
    read_for_consumer(&state.data_root, request, &mut provider, true).await
}

fn continuity_start(root: &str, request: &Request) -> Result<NaiveDate> {
    let snapshot = crate::wts_calendar::load(root)?;
    let mut start = if request.key.axis == "UN" {
        snapshot
            .first_date("kr", "krx")?
            .max(snapshot.first_date("kr", "nxt")?)
    } else {
        snapshot.first_date(&request.key.market, request.key.venue())?
    };
    if !request.key.timeframe.ends_with('m') {
        let tf = crate::candle_expectations::Timeframe::parse(&request.key.timeframe)?;
        let (first, last) = tf.bounds(start)?;
        if first < start {
            start = last.succ_opt().context("date overflow")?;
        }
    }
    Ok(start)
}

fn expected(root: &str, request: &Request) -> Result<Vec<Expected>> {
    let snapshot = crate::wts_calendar::load(root)?;
    let engine = ExpectationEngine::with_calendar(
        WtsCalendar(snapshot.clone()),
        &crate::calendar_contract::contract_dir(),
        0,
    )?;
    let mut bounded = request.clone();
    bounded.from = bounded.from.max(continuity_start(root, request)?);
    if bounded.from > bounded.to {
        return Ok(Vec::new());
    }
    let request = &bounded;
    let mut out = Vec::new();
    if request.key.timeframe.ends_with('m') {
        let mut date = request.from;
        while date <= request.to {
            match engine.expected_slots(&request.key.session, date, &request.key.timeframe)? {
                SlotOutcome::Available { slots, .. } => {
                    for s in slots {
                        if s.ts <= request.as_of.timestamp() {
                            out.push(Expected {
                                ts: s.ts,
                                settled_at: s.settled_at,
                                date,
                                current_bar: s.settled_at > request.as_of.timestamp(),
                                state: if s.settled_at <= request.as_of.timestamp() {
                                    PeriodState::Closed
                                } else {
                                    PeriodState::Forming
                                },
                            });
                        }
                    }
                }
                SlotOutcome::KnownClosed { .. } => {}
                SlotOutcome::Unavailable { reason, .. } => bail!("{reason}"),
            }
            if out.len() > MAX_BARS * 30 {
                bail!("request exceeds thin cache bar limit");
            }
            date = date.succ_opt().context("date overflow")?;
        }
    } else {
        let range = DateRange {
            start: request.from,
            end: request.to,
            as_of: request.as_of,
        };
        let outcome = if request.key.market == "kr" && request.key.index() {
            engine.expected_kr_index_periods(&request.key.timeframe, range)?
        } else {
            engine.expected_periods(
                &request.key.session,
                request.key.venue(),
                &request.key.timeframe,
                range,
            )?
        };
        match outcome {
            PeriodOutcome::Available { periods, .. } => {
                for mut p in periods {
                    // Capture the ordinary period clock before KC adds a next-day
                    // confirmation wait. A past bucket is never today's live bar.
                    let today = request.as_of.with_timezone(&if request.key.market == "kr" {
                        chrono_tz::Asia::Seoul
                    } else { chrono_tz::America::New_York }).date_naive();
                    let (start, end) = p.timeframe.bounds(p.last_trading_date)?;
                    let current_bar = p.state == PeriodState::Forming && (start..=end).contains(&today);
                    if finality::applies(&request.key) {
                        finality::apply(&engine, &mut p, request.as_of);
                    }
                    out.push(Expected {
                        ts: p.physical_ts,
                        settled_at: p.settlement_at,
                        state: p.state,
                        date: p.last_trading_date,
                        current_bar,
                    });
                }
            }
            PeriodOutcome::KnownClosed { .. } => {}
            PeriodOutcome::Unavailable { reason, .. } => bail!("{reason}"),
        }
    }
    if out.len() > MAX_BARS * 30 {
        bail!("request exceeds thin cache bar limit");
    }
    if !snapshot.is_current()? {
        bail!("calendar changed during expectation");
    }
    Ok(out)
}

fn last_required_closed(root: &str, request: &Request) -> Result<i64> {
    let zone = if request.key.market == "kr" {
        chrono_tz::Asia::Seoul
    } else {
        chrono_tz::America::New_York
    };
    let mut end = request.clone();
    end.to = request.as_of.with_timezone(&zone).date_naive();
    loop {
        if end.to < continuity_start(root, request)? {
            bail!("calendar_unverified");
        }
        end.from = end.to;
        // Evaluate complete periods using the existing Forming/Closed contract,
        // independently of the caller's requested history range.
        let periods = match expected(root, &end) {
            Ok(periods) => periods,
            // No session has started in this period yet. Keep looking back;
            // missing or unverified calendar authority must still stop us.
            Err(e) if e.to_string() == "period_not_started" => vec![],
            Err(e) => return Err(e),
        };
        if let Some(e) = periods
            .iter()
            .rev()
            .find(|e| e.state == PeriodState::Closed)
        {
            return Ok(e.ts);
        }
        let start = if request.key.timeframe.ends_with('m') {
            end.to
        } else {
            crate::candle_expectations::Timeframe::parse(&request.key.timeframe)?
                .bounds(end.to)?
                .0
        };
        end.to = start.pred_opt().context("date overflow")?;
    }
}

// F3: the watch-bot minute window ends at the newest settled calendar slot.
// Count slots, not supplied bars: missing data must never extend the window.
// Transport still queries whole dates; continuity below uses the exact slots.
fn watch_bot_minute_window(root: &str, request: &mut Request) -> Result<Vec<Expected>> {
    let first_calendar_date = continuity_start(root, request)?;
    let mut day = request.clone();
    let mut slots = Vec::new();
    loop {
        if day.to < first_calendar_date {
            // F4: retain the original provider range; only calendar-backed
            // slots participate in continuity. Never invent older slots.
            slots.reverse();
            return Ok(slots);
        }
        day.from = day.to;
        for slot in expected(root, &day)?.into_iter().rev() {
            if slot.state == PeriodState::Closed {
                slots.push(slot);
                if slots.len() == MAX_BARS {
                    request.from = slots.last().expect("nonempty window").date;
                    slots.reverse();
                    return Ok(slots);
                }
            }
        }
        if day.to == request.from {
            slots.reverse();
            return Ok(slots);
        }
        day.to = day.to.pred_opt().context("date overflow")?;
    }
}

impl Response {
    fn new(r: &Request) -> Self {
        Self {
            chart_acquisition: None,
            key: r.key.clone(),
            source: if r.key.market == "kr" { "KIS" } else { "LS" }.into(),
            as_of: r.as_of,
            bars: vec![],
            display_bars: vec![],
            minute_display: None,
            observation: None,
            observation_check: None,
            desk_chart_response: None,
            continuity: vec![],
            continuity_from: None,
            health: Health::Unverified,
            verified: false,
            block_new_buy: true,
            block_additional_entry: true,
            protection_requires_fresh_realtime_quote: true,
            last_required_closed_ts: None,
            discarded: false,
            reason: None,
            provider_calls: 0,
            priority: if r.key.market == "kr" {
                "prod_collection_share"
            } else {
                provider::LS_LANE
            },
        }
    }
    fn fail(mut self, health: Health, reason: &str) -> Self {
        self.health = health;
        self.reason = Some(reason.into());
        self.bars.clear();
        self
    }
}
fn valid_bar(c: &Candle) -> bool {
    [c.open, c.high, c.low, c.close, c.volume]
        .iter()
        .all(|n| n.is_finite())
        && c.ts > 0
        && c.low > 0.0
        && c.high >= c.open.max(c.close)
        && c.low <= c.open.min(c.close)
        && c.volume >= 0.0
}
fn load(path: &Path, key: &Key) -> Result<Option<Saved>> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    if !path.exists() {
        return Ok(None);
    }
    if std::fs::metadata(path)?.len() > MAX_BYTES {
        bail!("cache byte limit");
    }
    let saved: Saved = serde_json::from_slice(&std::fs::read(path)?)?;
    if finality::applies(key) && saved.krx_finality_version != 1 {
        bail!("KRX cache needs next-trading-day response evidence");
    }
    if saved.key != *key
        || saved.bars.len() > MAX_BARS
        || saved.bars.iter().any(|c| !valid_bar(c))
        || saved.bars.windows(2).any(|pair| pair[0].ts >= pair[1].ts)
    {
        bail!("invalid cache snapshot");
    }
    Ok(Some(saved))
}
fn save(dir: &Path, path: &Path, saved: &Saved) -> Result<()> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    std::fs::create_dir_all(dir)?;
    let mut files = std::fs::read_dir(dir)?
        .filter_map(|e| e.ok())
        .filter(|e| e.path().extension().is_some_and(|x| x == "json"))
        .map(|e| (e.metadata().and_then(|m| m.modified()).ok(), e.path()))
        .collect::<Vec<_>>();
    files.sort();
    while files.len() >= MAX_FILES && !path.exists() {
        std::fs::remove_file(files.remove(0).1)?;
    }
    let raw = serde_json::to_vec(saved)?;
    if raw.len() as u64 > MAX_BYTES {
        bail!("cache byte limit");
    }
    let tmp = path.with_extension("tmp");
    std::fs::write(&tmp, raw)?;
    std::fs::rename(tmp, path)?;
    Ok(())
}
fn discard(path: &Path) -> Result<()> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    match std::fs::remove_file(path) {
        Ok(()) => Ok(()),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(()),
        Err(e) => Err(e.into()),
    }
}

async fn read<P: provider::Provider>(root: &str, request: &Request, p: &mut P) -> Result<Response> {
    read_for_consumer(root, request, p, false).await
}

async fn read_for_consumer<P: provider::Provider>(
    root: &str,
    request: &Request,
    p: &mut P,
    watch_bot: bool,
) -> Result<Response> {
    read_with_intent(root, request, p, watch_bot, false).await
}

async fn read_with_intent<P: provider::Provider>(
    root: &str, request: &Request, p: &mut P, watch_bot: bool, periodic: bool,
) -> Result<Response> {
    request.validate()?;
    let started = std::time::Instant::now();
    let owner = ownership::owner(root, &request.key)?;
    let _owner = if let Some(deadline) = p.deadline() {
        tokio::time::timeout_at(deadline, owner.lock())
            .await
            .map_err(|_| anyhow::anyhow!("history_cycle_budget_exhausted"))?
    } else {
        owner.lock().await
    };
    let owner_wait = started.elapsed();
    let mut timed = ownership::TimedProvider::new(p);
    let result = Box::pin(read_owned(root, request, &mut timed, watch_bot, periodic)).await;
    let total = started.elapsed();
    if total >= std::time::Duration::from_secs(1) {
    tracing::info!(symbol = %request.key.symbol, axis = %request.key.axis,
        timeframe = %request.key.timeframe, as_of = %request.as_of,
        owner_wait_ms = owner_wait.as_millis() as u64,
        provider_ms = timed.elapsed.as_millis() as u64,
        processing_ms = total.saturating_sub(owner_wait + timed.elapsed).as_millis() as u64,
        total_ms = total.as_millis() as u64,
        provider_calls = result.as_ref().map_or(0, |r| r.provider_calls),
        ok = result.is_ok(), "history_cache request timing");
    }
    result
}

async fn read_owned<P: provider::Provider>(
    root: &str, request: &Request, p: &mut P, watch_bot: bool, periodic: bool,
) -> Result<Response> {
    // U35 is consumption only: never load/save a synthetic Y snapshot.
    if request.key.all_sessions() {
        // Display-only acquisition: common owner/provider/progress, followed by
        // the existing receipt/calendar projection. Never save or mint official bars.
        let mut response = Response::new(request);
        let mut calls = 0;
        let batch = Box::pin(revalidation::acquire(root, request, p, &mut calls, periodic)).await;
        response.provider_calls = calls;
        let observation = match batch {
            Err(e) => return Ok(response.fail(e.health, e.reason)),
            Ok((batch, check)) if batch.pending_before.is_none() =>
                crate::chart_view::Observation::Complete((batch.observation, check)),
            Ok(_) => crate::chart_view::Observation::Failed,
        };
        // The plan carries only disposable observation/check data to the HTTP
        // renderer. It cannot enter the official bar/save path below.
        return Ok(match crate::chart_view::observation_plan(observation, true, None) {
            crate::chart_view::ObservationPlan::Ready((observation, check)) => {
                response.observation = observation;
                response.observation_check = check;
                response.health = Health::Healthy;
                // API query completion only: there are no admitted/saved bars
                // on this observation path, and buy protections remain set.
                response.verified = true;
                response
            },
            _ => response.fail(Health::Unverified, "history_backfill_in_progress"),
        });
    }
    if request.key.consumed_index_year() {
        return index_year::read(request, p).await;
    }
    let mut response = Response::new(request);
    let authority = crate::wts_calendar::load(root).ok();
    let mut bounded = request.clone();
    let calendar = match if watch_bot && request.key.timeframe.ends_with('m') {
        watch_bot_minute_window(root, &mut bounded)
    } else {
        expected(root, request)
    } {
        Ok(e) => e,
        Err(_) => return Ok(response.fail(Health::Unverified, "calendar_unverified")),
    };
    let request = &bounded;
    if calendar.len() > MAX_BARS {
        bail!("request exceeds thin cache bar limit");
    }
    response.last_required_closed_ts = match last_required_closed(root, request) {
        Ok(ts) => Some(ts),
        Err(_) => return Ok(response.fail(Health::Unverified, "calendar_unverified")),
    };
    response.continuity_from = Some(continuity_start(root, request)?);
    let dir = Path::new(root).join("history-cache");
    let path = dir.join(format!("{}.json", request.key.file_id()?));
    let mut saved = match load(&path, &request.key) {
        Ok(s) => s,
        Err(_) => {
            discard(&path)?;
            response.discarded = true;
            None
        }
    };
    let anchors = saved
        .as_ref()
        .map(|s| s.bars.iter().rev()
            .filter(|c| provider::bar_date(&request.key, c.ts).is_ok_and(|d| d <= request.to))
            .take(2).copied().collect::<Vec<_>>())
        .unwrap_or_default();
    if request.key.index() {
        // Saved rows have already passed schema and settlement validation.
        // Recheck this request's calendar before exposing their original dates.
        if let Some(s) = &saved {
            response.display_bars = calendar.iter()
                .filter(|e| e.state == PeriodState::Closed)
                .filter_map(|e| s.bars.iter().find(|c| c.ts == e.ts).map(|c| Bar {
                    candle: *c, state: e.state, settlement_at: e.settled_at, current_bar: false,
                })).collect();
        }
    }
    let known_first = saved.as_ref().and_then(|s| s.first_supplied_ts.or_else(|| s.bars.first().map(|c| c.ts)));
    let pending_before = saved.as_ref().and_then(|s| s.pending_before);
    let stock_daily = request.key.market == "kr" && !request.key.index() && request.key.timeframe == "D";
    let prefix_covered = |s: &Saved| stock_daily && s.covered_from.is_some_and(|from| from <= request.from);
    let mut query = request.clone();
    if let Some(first) = anchors.last() {
        // On a warm covered range fetch only the tail plus its two overlap bars.
        let first_date = provider::bar_date(&request.key, first.ts)?;
        if pending_before.is_some()
            || saved.as_ref().is_some_and(|s| {
                // Calendar coverage alone cannot prove the older provider-only
                // prefix of a newly enlarged warmup request. Re-read that range.
                (prefix_covered(s) || request.from >= response.continuity_from.expect("calendar start")
                    || (watch_bot
                        && request.key.timeframe.ends_with('m')
                        && s.bars.len() == MAX_BARS)
                    || s.bars.first().is_some_and(|c| {
                        provider::bar_date(&request.key, c.ts).is_ok_and(|d| d <= request.from)
                    }))
                    && calendar
                        .iter()
                        .filter(|e| e.state == PeriodState::Closed)
                        .all(|e| s.bars.iter().any(|c| c.ts == e.ts)
                            || (prefix_covered(s) && known_first.is_some_and(|first| e.ts < first)))
            })
        {
            query.from = first_date.min(request.to);
        } else {
            query.from = query.from.min(first_date);
        }
        query.to = query
            .to
            .max(provider::bar_date(&request.key, anchors[0].ts)?);
    }
    let mut calls = 0;
    let mut batch = match p.fetch(&query, &mut calls).await {
        Ok(b) => b,
        Err(e) => {
            response.provider_calls = calls;
            return Ok(response.fail(e.health, e.reason));
        }
    };
    response.provider_calls = calls;
    // KIS index minutes have no historical cursor. Once the entire saved
    // segment precedes the supplied window, overlap is impossible. Compare
    // BEFORE normalization: filtering/aggregation must not hide an overlap.
    let starts_new_segment = request.key.market == "kr"
        && request.key.index()
        && request.key.timeframe.ends_with('m')
        && batch.pending_before.is_none()
        && saved.as_ref().and_then(|s| s.bars.last()).is_some_and(|last| {
            batch.bars.first_key_value().is_some_and(|(first, _)| last.ts < *first)
        });
    if provider::normalize(root, &query, &mut batch).is_err() {
        return Ok(response.fail(Health::Unverified, "provider_response_invalid"));
    }
    if !anchors.is_empty() {
        let mismatch = anchors
            .iter()
            .any(|old| batch.bars.get(&old.ts).is_some_and(|new| old != new));
        let absent = anchors.iter().any(|old| !batch.bars.contains_key(&old.ts));
        if mismatch || batch.rights_changed {
            response.display_bars.clear();
            discard(&path)?;
            response.discarded = true;
            saved = None;
            // LIVE5-R1/W9: a wider KR stock/index D query read a complete fresh
            // replacement, including changed overlap/rights. Discard the old
            // snapshot but do not repeat that same full provider walk. A tail
            // or interrupted read still requires the existing full refetch.
            let kr_daily = request.key.market == "kr" && request.key.timeframe == "D";
            if !(kr_daily && query.from <= request.from && query.to >= request.to
                && batch.pending_before.is_none()) {
                batch = match p.fetch(request, &mut calls).await {
                    Ok(b) => b,
                    Err(e) => {
                        response.provider_calls = calls;
                        return Ok(response.fail(e.health, e.reason));
                    }
                };
                if provider::normalize(root, request, &mut batch).is_err() {
                    return Ok(response.fail(Health::Unverified, "provider_response_invalid"));
                }
            }
        } else if absent {
            // A bounded minute walk can stop before reaching its overlap.
            // Keep the saved copy untouched and unverified until the next
            // complete read; do not turn ordinary backfill into a hard error.
            if request.key.timeframe.ends_with('m') && !request.key.index()
                && batch.pending_before.is_some() {
                return Ok(response.fail(Health::Unverified, "history_backfill_in_progress"));
            }
            if starts_new_segment && !batch.bars.is_empty() {
                // No old row is verified or merged. Atomically replace only
                // after calendar/finality checks below; missing dates retain
                // provider_not_provided continuity, never fabricated candles.
                saved = None;
                response.display_bars.clear();
                response.discarded = true;
            } else {
                return Ok(response.fail(Health::Unverified, "overlap_verification_unavailable"));
            }
        }
    }
    response.provider_calls = calls;
    // Revalidate the newest two bars first; use the remaining SAME page budget
    // to resume older whole days. No saved bar bypasses overlap validation.
    // With no saved anchors the first query already covers the full request.
    if !response.discarded && !anchors.is_empty() {
        if pending_before.is_some() && batch.pending_before.is_some() {
            return Ok(response.fail(Health::Unverified, "history_backfill_in_progress"));
        }
        if let Some(before) = pending_before.filter(|d| *d >= request.from) {
            let mut older = request.clone();
            older.to = before;
            let mut backfill = match p.fetch(&older, &mut calls).await {
                Ok(b) => b,
                Err(e) => {
                    response.provider_calls = calls;
                    return Ok(response.fail(e.health, e.reason));
                }
            };
            if provider::normalize(root, &older, &mut backfill).is_err() {
                return Ok(response.fail(Health::Unverified, "provider_response_invalid"));
            }
            if backfill.rights_changed {
                discard(&path)?;
                response.discarded = true;
                return Ok(response.fail(Health::Unverified, "backfill_rights_changed"));
            }
            batch.bars.extend(backfill.bars);
            batch.absences.extend(backfill.absences);
            batch.received_at = batch.received_at.zip(backfill.received_at).map(|(a, b)| a.min(b));
            batch.pending_before = backfill.pending_before;
        }
    }
    response.provider_calls = calls;
    let pending_before = batch.pending_before;
    let covered_from = if stock_daily && pending_before.is_none()
        && (!finality::applies(&request.key) || request.from >= response.continuity_from.expect("calendar start")
            || finality::archived(&request.key.timeframe, response.continuity_from.expect("calendar start").pred_opt().context("date overflow")?)?)
    {
        Some(saved.as_ref().and_then(|s| s.covered_from).map_or(if response.discarded { request.from } else { query.from }, |old| old.min(query.from)))
    } else {
        None
    };
    let mut merged: BTreeMap<i64, Candle> = saved
        .map(|s| s.bars.into_iter().map(|c| (c.ts, c)).collect())
        .unwrap_or_default();
    // Re-evaluate finality for the fetched tail using this exact calendar and
    // as_of. Saved history outside this requested range is never returned here.
    let mut query_expectation = request.clone();
    query_expectation.from = query.from.min(request.from);
    query_expectation.to = query.to.max(request.to);
    let mut fetched_expected = match expected(root, &query_expectation) {
        Ok(e) => e,
        Err(_) => return Ok(response.fail(Health::Unverified, "calendar_unverified")),
    };
    // Time passing cannot promote an earlier response. Missing receipt evidence
    // stays provisional, including after a retry or partial backfill.
    if finality::applies(&request.key) {
        for e in &mut fetched_expected {
            if !finality::archived(&request.key.timeframe, e.date)?
                && batch.received_at.is_none_or(|at| at.timestamp() < e.settled_at) {
                e.state = PeriodState::Forming;
            }
        }
    }
    for e in &fetched_expected {
        if e.state == PeriodState::Closed {
            if let Some(c) = batch.bars.get(&e.ts) {
                merged.insert(e.ts, *c);
            }
        } else {
            merged.remove(&e.ts);
        }
    }
    let continuity_from = response.continuity_from.expect("validated calendar start");
    for c in batch.bars.values() {
        let date = provider::bar_date(&request.key, c.ts)?;
        if date >= request.from && date < continuity_from {
            if finality::applies(&request.key) && !finality::archived(&request.key.timeframe, date)? {
                // Post-launch provider-only history has no admitted next-day calendar
                // proof. Return the observation, but never persist it as Closed.
                merged.remove(&c.ts);
                response.bars.push(Bar { candle: *c, state: PeriodState::Forming, settlement_at: 0, current_bar: false });
            } else {
                merged.insert(c.ts, *c);
            }
        }
    }
    for c in merged.values() {
        let date = provider::bar_date(&request.key, c.ts)?;
        if date >= request.from && date <= request.to && date < continuity_from {
            response.bars.push(Bar {
                candle: *c,
                state: PeriodState::Closed,
                settlement_at: c.ts,
                current_bar: false,
            });
        }
    }
    // Explicit evidence of no trade/restricted supply replaces an older bar.
    for ts in batch.absences.keys() {
        merged.remove(ts);
    }
    let first_supplied = merged.keys().next().copied();
    let first_supplied_ts = match (known_first, first_supplied) {
        (Some(old), Some(new)) => Some(old.min(new)),
        (old, new) => old.or(new),
    };
    for expected in &calendar {
        let e = if finality::applies(&request.key) {
            fetched_expected.iter().find(|e| e.ts == expected.ts).unwrap_or(expected)
        } else { expected };
        if (watch_bot || (stock_daily && covered_from.is_some_and(|from| from <= request.from)))
            && !request.key.index() && pending_before.is_none()
            && first_supplied_ts.is_some_and(|first| e.ts < first)
        {
            continue; // stock pre-listing; an index's expired supply window is missing history
        }
        if e.state == PeriodState::Forming {
            if let Some(c) = batch.bars.get(&e.ts) {
                response.bars.push(Bar {
                    candle: *c,
                    state: e.state,
                    settlement_at: e.settled_at,
                    current_bar: e.current_bar,
                });
            }
            continue;
        }
        let state = if let Some(h) = batch.absences.get(&e.ts) {
            *h
        } else if let Some(c) = merged.get(&e.ts) {
            response.bars.push(Bar {
                candle: *c,
                state: e.state,
                settlement_at: e.settled_at,
                current_bar: false,
            });
            Health::Healthy
        } else if batch
            .bars
            .first_key_value()
            .is_none_or(|(first, _)| e.ts < *first)
        {
            Health::ProviderNotProvided
        } else {
            Health::Gap
        };
        response.continuity.push(Continuity { ts: e.ts, state });
    }
    if watch_bot && request.key.timeframe.ends_with('m') && response.bars.len() > MAX_BARS {
        response.bars.drain(..response.bars.len() - MAX_BARS);
    }
    // A provider-only prefix may reach capacity before its original start date.
    let pending_before =
        if watch_bot && request.key.timeframe.ends_with('m') && response.bars.len() == MAX_BARS {
            None
        } else {
            pending_before
        };
    response.health = response
        .continuity
        .iter()
        .find(|s| s.state != Health::Healthy)
        .map_or(Health::Healthy, |s| s.state);
    let closed_view = crate::chart_view::project(&response.bars,
        |b| b.state == PeriodState::Closed,
        |b| b.state == PeriodState::Closed && Some(b.candle.ts) == response.last_required_closed_ts,
        usize::MAX);
    if response.health == Health::Healthy
        && ((!watch_bot || request.key.timeframe.ends_with('m')) && closed_view.matched < request.min_bars
            || closed_view.current.is_none())
    {
        response.health = Health::Gap;
        response.reason = Some("insufficient_closed_history".into());
    }
    if pending_before.is_some() {
        response.health = Health::Unverified;
        response.reason = Some("history_backfill_in_progress".into());
    }
    if authority
        .as_ref()
        .is_none_or(|s| !s.is_current().unwrap_or(false))
    {
        response.display_bars.clear();
        return Ok(response.fail(Health::Unverified, "calendar_changed_during_fetch"));
    }
    response.verified = pending_before.is_none();
    if !watch_bot && response.verified {
        response.minute_display = batch.minute_display;
    }
    if request.key.index() {
        response.display_bars = response.bars.clone();
    }
    response.block_new_buy = response.health != Health::Healthy;
    response.block_additional_entry = response.block_new_buy;
    let mut bars = merged.into_values().collect::<Vec<_>>();
    if bars.len() > MAX_BARS {
        bars.drain(..bars.len() - MAX_BARS);
    }
    save(
        &dir,
        &path,
        &Saved {
            key: request.key.clone(),
            bars,
            pending_before,
            covered_from,
            first_supplied_ts,
            krx_finality_version: if finality::applies(&request.key) { 1 } else { 0 },
        },
    )?;
    Ok(response)
}

pub async fn api(
    State(state): State<Arc<crate::state::EngineState>>,
    Json(input): Json<control::HttpRequest>,
) -> Result<Json<Response>, (StatusCode, Json<serde_json::Value>)> {
    let mut request=input.request();
    if request.key.all_sessions() != input.desk.is_some() {
        return Err((StatusCode::BAD_REQUEST, Json(serde_json::json!({"error":"desk request required for all sessions"}))));
    }
    if let Some(desk) = input.desk.as_ref() {
        crate::ls_overseas_chart::prepare_history_request(&state, &mut request, desk).map_err(|_| (StatusCode::BAD_REQUEST, Json(serde_json::json!({"error":"invalid desk range"}))))?;
    }
    request.validate().map_err(|_| {
        (
            StatusCode::BAD_REQUEST,
            Json(serde_json::json!({"error":"invalid history-cache request","message":"과거 시세 조회 조건을 확인해 주세요."})),
        )
    })?;
    if input.display_acquisition.is_some() {
        return display_acquisition::api(state, request, input).await;
    }
    let work = async {
        if input.control.is_some() && !request.key.timeframe.ends_with('m') { bail!("control requires minute"); }
        let periodic = input.desk.as_ref().is_some_and(|d| d.validation.as_deref() == Some("periodic"));
        let validation = input.desk.as_ref().is_some_and(|d| matches!(d.validation.as_deref(), Some("periodic" | "reconnect" | "session_transition")));
        let mut response = crate::us_chart_lane::VALIDATION.scope(validation, Box::pin(fetch_chart(&state, &request, periodic))).await?;
        if let (Some(desk), Some(acquisition)) = (input.desk, response.observation.take()) {
            response.desk_chart_response = Some(crate::ls_overseas_chart::render_history_observation(&state, &request, desk, acquisition, response.observation_check.take()).await);
        }
        Ok(response)
    };
    let result = if let Some(c) = input.control.clone() { control::controlled(c, work).await } else { work.await };
    result.map(Json).map_err(|_| {
        (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(serde_json::json!({"error":"history_cache_unavailable","message":"과거 시세를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."})),
        )
    })
}
