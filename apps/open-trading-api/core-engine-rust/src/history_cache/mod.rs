//! SPLIT-P3A: core-owned, disposable broker history; no candle ledger/WAL.
//! Identity includes adjustment and selected session. Provider rows retain their
//! original labels and values; calendar evidence does not admit history rows.
mod index_year;
pub(crate) use index_year::visible_at as index_year_visible_at;
mod provider;
mod segments;
mod planning;
#[cfg(test)]
pub(crate) use segments::set_job_owner as set_history_owner;
pub(crate) use segments::{set_job_owner, status as history_cache_status};
pub(crate) mod after_window;
mod window_observation;
pub(crate) mod revalidation;
mod minute_display;
pub(crate) mod traded_snapshot;
use minute_display::MinuteDisplayInput;
mod ownership;
pub(crate) use ownership::{log_epoch_reservation_failure_once, reserve_observation_epoch};
pub(crate) mod control;
mod finality;
pub(crate) use finality::us_stock_storage_settled_at;
pub(crate) mod display_acquisition;
#[cfg(test)]
mod tests;
#[cfg(test)]
pub(crate) mod test_ls;

use crate::candle::Candle;
use crate::candle_expectations::{
    Calendar, ExpectationEngine, MarketCalendarEntry, PeriodState,
};
use crate::candle_expectations::SlotOutcome;
#[cfg(test)]
use crate::candle_expectations::{DateRange, PeriodOutcome};
use anyhow::{bail, Context, Result};
use axum::{
    extract::{Json, State},
    http::StatusCode,
};
use chrono::{DateTime, NaiveDate, TimeZone, Utc};
use serde::{Deserialize, Serialize};
use std::{
    collections::BTreeMap,
    path::Path,
    sync::{Arc, LazyLock},
};

pub(crate) const MAX_BARS: usize = 2048;
const MAX_DISK_BYTES: u64 = 4 * 1024 * 1024 * 1024;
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

/// 지수 심볼 판정의 단일 목록. `Key::index()` 와 차트 렌더/캐시 경계가 같은
/// 목록을 쓰도록 여기 한 곳에 둔다.
pub(crate) fn is_index_symbol(symbol: &str) -> bool {
    matches!(
        symbol,
        "0001" | "1001" | "2001" | "SPI@SPX" | "NAS@IXIC" | "DJI@DJI" | "USI@SOXX"
    )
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
        self.market == "us" && self.timeframe == "Y" && self.index()
    }
    pub(crate) fn index(&self) -> bool {
        is_index_symbol(&self.symbol)
    }
    pub(crate) fn all_sessions(&self) -> bool {
        self.market == "us" && self.session == "all" && self.timeframe.ends_with('m') && !self.index()
    }
    /// D528 (#125 piece 3): the weekly-daytime-inclusive chronological line. Only a strategy that
    /// selected the `daytime` session reads it; the desk and non-daytime strategies keep `"all"`.
    pub(crate) fn all_sessions_with_daytime(&self) -> bool {
        self.market == "us" && self.session == "all_with_daytime" && self.timeframe.ends_with('m') && !self.index()
    }
    /// Both chronological US minute lines (`"all"` 960 min/day, `"all_with_daytime"` 1,440 min/day).
    pub(crate) fn chronological_us_minutes(&self) -> bool {
        self.all_sessions() || self.all_sessions_with_daytime()
    }
    /// The single membership predicate for a bar of the chronological line this key names.
    pub(crate) fn admits_chronological_minute_bar(&self, ts: i64, minutes: u32) -> bool {
        if self.all_sessions_with_daytime() {
            crate::us_minute::is_us_chronological_minute_bar_with_daytime(ts, minutes)
        } else {
            crate::us_minute::is_us_chronological_minute_bar(ts, minutes)
        }
    }
    fn validate(&self) -> Result<()> {
        if !(matches!(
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
        ) || ((self.chronological_us_minutes() || (self.market == "us" && !self.index() && self.session == "daytime"))
            && self.timeframe.strip_suffix('m')
            .and_then(|n| n.parse::<u32>().ok()).is_some_and(|n| (1..=240).contains(&n)))) {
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
                } else if !crate::domestic_stock_code::is_short_code(&self.symbol) {
                    bail!("invalid KR symbol");
                }
            }
            "us" => {
                if !matches!(
                    self.session.as_str(),
                    "daytime" | "premarket" | "regular" | "after"
                ) && !self.chronological_us_minutes() {
                    bail!("invalid US session");
                }
                if self.index() {
                    if self.session != crate::us_session::REGULAR {
                        bail!("US index requires regular session");
                    }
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
tokio::task_local! {
    /// US period chart reads keep the pre-S4a wide-window capability; the
    /// interactive history API's 240-month cap still applies everywhere else.
    pub(super) static LONG_PERIOD_RANGE: ();
    /// Charts do not consume observation revisions; their wide read must not
    /// create root-level consumer epoch files beside the history cache.
    pub(super) static SKIP_OBSERVATION_EPOCH: ();
}
impl Request {
    fn validate(&self) -> Result<()> {
        self.key.validate()?;
        if self.from > self.to
            || (LONG_PERIOD_RANGE.try_with(|_| ()).is_err()
                && self
                    .from
                    .checked_add_months(chrono::Months::new(240))
                    .is_none_or(|end| self.to > end))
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
/// The newest returned bar was itself delivered by the provider; `at` is when the
/// response page carrying it was received (not when later pages or failures ended).
#[derive(Clone, Debug, Serialize)]
pub struct LatestReceived {
    pub ts: i64,
    pub at: DateTime<Utc>,
}
/// Monotonic adoption order issued inside the coordinate owner permit after any
/// required persistence succeeds, only when the returned window contains at least
/// one bar actually received from the provider in this call.
#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq, PartialOrd, Ord)]
pub struct ObservationRevision {
    pub core_epoch: u64,
    pub serial: u64,
}
#[derive(Clone, Debug, Serialize)]
pub struct Bar {
    pub candle: Candle,
    pub state: PeriodState,
    pub settlement_at: i64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub bar_observed_at: Option<DateTime<Utc>>,
    /// Live overlay authority, separate from next-day confirmation.
    pub current_bar: bool,
    /// This very bar was delivered by the provider in this call. A stored bar served
    /// back (after a failed refresh, or outside what the provider returned) is false,
    /// so a consumer can tell a new observation of exactly the bars it keeps from a
    /// replay of the saved series.
    #[serde(default)]
    pub provider_received: bool,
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
    /// File observation time for readonly display snapshots; never a trade clock.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub cache_observed_at: Option<DateTime<Utc>>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub window_observation: Option<window_observation::Revision>,
    pub bars: Vec<Bar>,
    /// Last provider observations for charts only. Never strategy input and
    /// never evidence that an overlap or missing interval has been verified.
    pub display_bars: Vec<Bar>,
    /// KR chart projection only; never saved or consumed by strategy readers.
    pub minute_display: Option<MinuteDisplayInput>,
    #[serde(skip)]
    pub(crate) observation: Option<crate::ls_rest::OverseasChartFetch>,
    /// US 주식 D/W/M/Y 차트가 provider 응답 라벨/페이지 수를 보존하는 내부
    /// 전용 관측. 일반 `observation`과 분리해 desk 경로 의미를 바꾸지 않는다.
    #[serde(skip)]
    pub(crate) period_observation: Option<crate::ls_rest::OverseasChartFetch>,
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
    #[serde(skip_serializing_if = "Option::is_none")]
    pub latest_received: Option<LatestReceived>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub observation_revision: Option<ObservationRevision>,
    /// Diagnostic for internal consumers only.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub observation_revision_error: Option<String>,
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
    /// Per-row provider receipt, never file mtime or request time.
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    received_at: BTreeMap<i64, DateTime<Utc>>,
}
#[cfg(test)]
#[derive(Clone, Debug)]
struct Expected {
    ts: i64,
    settled_at: i64,
    state: PeriodState,
    date: NaiveDate,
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

/// Chart-period callers pass an explicit provider budget. It becomes the page
/// deadline so a slow LS leg keeps the existing `history_consumer_expired`
/// outcome instead of blocking past the caller's request budget.
pub(crate) async fn fetch_with_budget(
    state: &crate::state::EngineState,
    request: &Request,
    max_pages: u32,
    budget: std::time::Duration,
) -> Result<Response> {
    let end = control::deadline()
        .map_or_else(|| tokio::time::Instant::now() + budget, |end| end.min(tokio::time::Instant::now() + budget));
    provider::PERIOD_PAGE_LIMIT
        .scope(
            max_pages as usize,
            LONG_PERIOD_RANGE.scope(
                (),
                SKIP_OBSERVATION_EPOCH.scope((), control::PAGE_END.scope(end, fetch(state, request))),
            ),
        )
        .await
}

async fn fetch_chart(state: &crate::state::EngineState, request: &Request, periodic: bool) -> Result<Response> {
    let mut provider = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: state.gateway_internal_url.clone(),
        coordinator: provider::coordinator().or_else(|| state.ls_auth.as_ref().and_then(|ls| ls.history_coordinator())),
        deadline: if request.key.chronological_us_minutes() {
            Some(control::deadline().map(|end| end - std::time::Duration::from_millis(500))
                .unwrap_or_else(|| tokio::time::Instant::now() + std::time::Duration::from_secs(15)))
        } else { control::deadline() },
    };
    Box::pin(read_with_intent(&state.data_root, request, &mut provider, false, periodic)).await
}

/// Provider period observations use the same coordinate owner, single-send
/// decoder, call budget and deadline as official history. They bypass storage:
/// API termination is not a settlement or persistence-completeness certificate.
#[cfg(test)]
pub(crate) async fn fetch_period_observation(
    state: &crate::state::EngineState, request: &Request,
    max_pages: u32, budget: std::time::Duration,
) -> Result<crate::ls_rest::OverseasChartFetch> {
    request.key.validate()?;
    if request.key.market != "us" || request.key.index()
        || request.key.timeframe.ends_with('m') || request.from > request.to
        || max_pages == 0 || max_pages as usize > provider::MAX_CALLS
    { bail!("invalid period observation"); }
    fetch_provider_observation(state, request, max_pages as usize, budget).await
}

pub(crate) async fn fetch_daytime_observation(
    state: &crate::state::EngineState, request: &Request, budget: std::time::Duration,
) -> Result<crate::ls_rest::OverseasChartFetch> {
    request.validate()?;
    anyhow::ensure!(request.key.market == "us" && !request.key.index()
        && request.key.timeframe.ends_with('m') && request.key.session == "daytime",
        "invalid daytime observation");
    fetch_provider_observation(state, request, provider::MAX_CALLS, budget).await
}

async fn fetch_provider_observation(
    state: &crate::state::EngineState, request: &Request, max_pages: usize, budget: std::time::Duration,
) -> Result<crate::ls_rest::OverseasChartFetch> {
    let deadline = control::deadline().map_or(tokio::time::Instant::now() + budget,
        |end| end.min(tokio::time::Instant::now() + budget));
    let owner = ownership::owner(&state.data_root, &request.key)?;
    let _owner = tokio::time::timeout_at(deadline, owner.lock()).await?;
    let provider = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(), gateway: state.gateway_internal_url.clone(),
        coordinator: provider::coordinator().or_else(|| state.ls_auth.as_ref().and_then(|ls| ls.history_coordinator())),
        deadline: Some(deadline),
    };
    let batch = provider.ls(request, &mut 0, None, max_pages).await
        .map_err(|e| anyhow::anyhow!(e.reason))?;
    let mut observation = batch.observation.ok_or_else(|| anyhow::anyhow!(
        batch.failure.as_ref().map_or("provider observation missing", |f| f.reason)))?;
    if let Some(failure) = batch.failure {
        let reason = observation.failure_reason.clone().unwrap_or_else(||
            format!("{}: {}/{}", failure.reason, observation.tr, request.key.timeframe));
        if observation.candles.is_empty() { bail!(reason); }
        // A rejected or expired continuation cannot erase received source rows.
        observation.truncated = true;
        if failure.reason != "history_call_budget_exhausted" {
            observation.failure_reason = Some(reason);
        }
        observation.candles.sort_by_key(|bar| bar.ts);
        observation.candles.dedup_by_key(|bar| bar.ts);
    }
    Ok(observation)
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

/// A bounded broker repair owns the same cache coordinate as normal history.
/// Only a completed walk and successful publication can return its upper bound.
pub(crate) async fn repair_watch_minutes(
    state: &crate::state::EngineState, request: &Request, from: i64, until: i64, deadline: tokio::time::Instant,
) -> Result<i64> {
    request.validate()?;
    anyhow::ensure!(request.key.timeframe == "1m" && !request.key.index()
        && from > 0 && from <= until && from % 60 == 0 && until % 60 == 0
        && until <= request.as_of.timestamp(), "invalid minute repair interval");
    let mut bounded = request.clone();
    bounded.from = provider::bar_date(&request.key, from)?;
    bounded.to = provider::bar_date(&request.key, until)?;
    let owner = ownership::owner(&state.data_root, &request.key)?;
    let guard = tokio::time::timeout_at(deadline, owner.lock_owned()).await
        .context("history_cycle_budget_exhausted")?;
    let reader = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(), gateway: state.gateway_internal_url.clone(),
        coordinator: provider::coordinator().or_else(|| state.ls_auth.as_ref().and_then(|ls| ls.history_coordinator())),
        deadline: Some(deadline),
    };
    let batch = reader.repair_minutes(&bounded, from, until).await.map_err(|failure| anyhow::anyhow!("{}", failure.reason))?;
    if !batch.bars.is_empty() {
        let (root, bounded) = (state.data_root.clone(), bounded.clone());
        // The owner permit moves into the write: it is held until the write ends even if this future is dropped.
        blocking(move || { let _guard = guard; segments::write_received(&root, &bounded, &batch, None) }).await?;
    }
    Ok(until)
}

/// Newest cached bars of a coordinate, read from the cache files only: no broker or
/// feed request, no cache write (the store's own recency touch aside). The rows are
/// whatever was stored; callers that need closed bars filter by bar timing themselves.
pub(crate) fn read_cached_recent(root: &str, key: &Key, limit: usize) -> Result<Vec<Candle>> {
    let path = Path::new(root).join("history-cache").join(format!("{}.json", key.file_id()?));
    let (saved, _) = load_report(&path, key, Some(limit.min(MAX_BARS)), None, false, false)?;
    Ok(saved.map(|saved| saved.bars).unwrap_or_default())
}

/// Actual warmed rows for an already proved continuity window. This function
/// issues neither a broker read nor a continuity claim of its own.
pub(crate) fn warmed_watch_minute_history(root: &str, request: &Request) -> Result<Response> {
    request.validate()?;
    anyhow::ensure!(request.key.timeframe.ends_with('m'), "minute history required");
    let path = Path::new(root).join("history-cache").join(format!("{}.json", request.key.file_id()?));
    let (saved, damaged) = load_report(&path, &request.key, Some(MAX_BARS), Some((request.from, request.to)), false, false)?;
    anyhow::ensure!(damaged.is_empty(), "warmed minute history has missing segments");
    let saved = saved.context("warmed minute history unavailable")?;
    anyhow::ensure!(saved.pending_before.is_none(), "warmed minute history incomplete");
    let mut out = Response::new(request);
    for candle in saved.bars {
        let date = provider::bar_date(&request.key, candle.ts)?;
        // A pre-existing "all" cache may still hold daytime rows. Read-side filter only:
        // the stored file is untouched, and single-session keys keep their rows as-is.
        if request.key.chronological_us_minutes() && !provider::in_minute_window(request, candle.ts) {
            continue;
        }
        if (request.from..=request.to).contains(&date) {
            out.bars.push(observed_bar_received(request, candle, saved.received_at.get(&candle.ts).copied())?);
        }
    }
    let closed = |bar: &&Bar| bar.state == PeriodState::Closed;
    out.last_required_closed_ts = out.bars.iter().rev().find(closed).map(|bar| bar.candle.ts);
    let enough = out.bars.iter().filter(closed).count() >= request.min_bars;
    out.health = if enough { Health::Healthy } else { Health::Gap };
    if !enough { out.reason = Some("insufficient_closed_history".into()); }
    out.verified = true;
    out.block_new_buy = !enough;
    out.block_additional_entry = !enough;
    Ok(out)
}

#[cfg(test)]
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

#[cfg(test)]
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
                for p in periods {
                    out.push(Expected {
                        ts: p.physical_ts,
                        settled_at: p.settlement_at,
                        state: p.state,
                        date: p.last_trading_date,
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


impl Response {
    fn new(r: &Request) -> Self {
        Self {
            chart_acquisition: None,
            key: r.key.clone(),
            source: if r.key.market == "kr" { "KIS" } else { "LS" }.into(),
            as_of: r.as_of,
            cache_observed_at: None,
            window_observation: None,
            bars: vec![],
            display_bars: vec![],
            minute_display: None,
            observation: None,
            period_observation: None,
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
            latest_received: None,
            observation_revision: None,
            observation_revision_error: None,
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
        self.verified = false;
        self
    }

    fn note_latest_received(&mut self, batch: &provider::Batch) {
        // Use the receipt of the adopted row. Only a provider without any
        // per-row evidence can use the batch's first-page receipt.
        if let Some(last) = self.bars.last().filter(|bar| bar.provider_received) {
            let ts = last.candle.ts;
            let at = batch.row_received.get(&ts).copied()
                .or(if batch.row_received.is_empty() { batch.received_at } else { None });
            self.latest_received = at.map(|at| LatestReceived { ts, at });
        }
    }

    fn finish_health(
        &mut self,
        min_bars: usize,
        pending_before: Option<NaiveDate>,
        failure: Option<&provider::Failure>,
    ) {
        self.last_required_closed_ts = self.bars.iter().rev()
            .find(|bar| bar.state == PeriodState::Closed).map(|bar| bar.candle.ts);
        let closed_count = self.bars.iter().filter(|bar| bar.state == PeriodState::Closed).count();
        let (health, reason) = if let Some(failure) = failure {
            (failure.health, Some(failure.reason))
        } else if pending_before.is_some() {
            (Health::Unverified, Some("history_backfill_in_progress"))
        } else if closed_count < min_bars {
            (Health::Gap, Some("insufficient_closed_history"))
        } else {
            (Health::Healthy, None)
        };
        self.health = health;
        self.reason = reason.map(str::to_owned);
        self.verified = pending_before.is_none() && failure.is_none();
        self.block_new_buy = health != Health::Healthy;
        self.block_additional_entry = self.block_new_buy;
    }
}
/// 미국 주식 D/W/M/Y 봉의 워치봇 신호 평가 시점. 기본값은 야간 정산 뒤
/// (`after_settlement`)이며, 필드가 없는 기존 잡도 이 값으로 역직렬화된다.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum UsDailySignalTiming {
    #[default]
    AfterSettlement,
    AtMarketClose,
}

pub(crate) fn bar_timing_for_us_daily_signal(
    key: &Key, ts: i64, timing: UsDailySignalTiming,
) -> Result<(i64, i64)> {
    let (start, close) = bar_timing(key, ts)?;
    if timing == UsDailySignalTiming::AfterSettlement && finality::is_us_stock_period(key) {
        let settled = finality::storage_settled_at(key, ts)
            .context("US daily storage settlement boundary")?;
        return Ok((start, settled));
    }
    Ok((start, close))
}

/// 이 입력의 확정 여부가 실제 수신 시각(정산 이후 재수신) 증명을 요구하는가.
pub(crate) fn requires_settlement_receipt(key: &Key, timing: UsDailySignalTiming) -> bool {
    finality::applies(key)
        || (timing == UsDailySignalTiming::AfterSettlement && finality::is_us_stock_period(key))
}

pub(crate) fn bar_timing(key: &Key, ts: i64) -> Result<(i64, i64)> {
    let (start, settlement_at) = if key.timeframe.ends_with('m') {
        let minutes = crate::candle_time::minute_ncnt(&key.timeframe).context("minute interval")?;
        let end = if key.chronological_us_minutes() {
            crate::us_minute::chronological_minute_end(ts, minutes)
        } else {
            ts + i64::from(minutes) * 60
        };
        (ts, end)
    } else {
        let date = provider::bar_date(key, ts)?;
        let (start, end) = crate::candle_expectations::Timeframe::parse(&key.timeframe)?.bounds(date)?;
        let midnight = |d: NaiveDate| d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
        let end_at = if key.market == "kr" {
            midnight(end) + if finality::applies(key) { finality::KR_STOCK_FINALITY_OFFSET } else { 16 * 3600 }
        } else {
            use chrono::Datelike;
            chrono_tz::America::New_York.with_ymd_and_hms(end.year(), end.month(), end.day(), 16, 0, 0)
                .single().context("period close")?.timestamp()
        };
        let start_at = if key.market == "kr" {
            midnight(start) - 9 * 3600
        } else {
            use chrono::Datelike;
            chrono_tz::America::New_York.with_ymd_and_hms(start.year(), start.month(), start.day(), 0, 0, 0)
                .single().context("period start")?.timestamp()
        };
        (start_at, end_at)
    };
    Ok((start, settlement_at))
}

fn observed_bar(request: &Request, candle: Candle) -> Result<Bar> {
    observed_bar_received(request, candle, None)
}

fn observed_bar_received(request: &Request, candle: Candle, received_at: Option<DateTime<Utc>>) -> Result<Bar> {
    let at = request.as_of.timestamp();
    let (start, settlement_at) = bar_timing(&request.key, candle.ts)?;
    Ok(Bar { candle, settlement_at, bar_observed_at: received_at,
        state: if at >= settlement_at && (!finality::applies(&request.key)
            || received_at.is_some_and(|received| received.timestamp() >= settlement_at))
            { PeriodState::Closed } else { PeriodState::Forming },
        current_bar: at >= start && at < settlement_at, provider_received: false })
}

pub(crate) fn valid_bar(c: &Candle) -> bool {
    [c.open, c.high, c.low, c.close, c.volume]
        .iter()
        .all(|n| n.is_finite())
        && c.ts > 0
        && [c.open, c.high, c.low, c.close].iter().all(|price| *price > 0.0)
        && (c.volume == 0.0
            || (c.high >= c.open.max(c.close) && c.low <= c.open.min(c.close)))
        && c.volume >= 0.0
}
fn load(path: &Path, key: &Key) -> Result<Option<Saved>> {
 load_limited(path,key,None)
}
fn load_limited(path: &Path,key:&Key,limit:Option<usize>)->Result<Option<Saved>> {
    load_limited_report(path,key,limit).map(|(saved,_)|saved)
}
// The existing overlap contract uses two actual stored bars. Window output
// remains exact; planning may additionally need the closest preceding bars.
const PLANNING_ANCHORS: usize = 2;
fn planning_prefix_needed<'a>(bars: impl Iterator<Item=&'a Candle>, key:&Key,from:NaiveDate,to:NaiveDate)->usize {
 let mut count=0usize;let mut starts=false;
 for c in bars {if let Ok(date)=provider::bar_date(key,c.ts) {if (from..=to).contains(&date) {count+=1;starts|=date==from;}}}
 PLANNING_ANCHORS.saturating_sub(count).max(usize::from(!starts))
}
type CacheLoadReport = (Option<Saved>, Vec<(NaiveDate, NaiveDate)>);

fn merge_saved(mut saved: Saved, legacy: Option<Saved>) -> Saved {
    if let Some(old) = legacy {
        let mut clocks = old.received_at;
        for row in &saved.bars {
            clocks.remove(&row.ts);
        }
        clocks.append(&mut saved.received_at);
        saved.received_at = clocks;
        let mut bars: BTreeMap<_, _> = old.bars.into_iter().map(|c| (c.ts, c)).collect();
        bars.extend(saved.bars.into_iter().map(|c| (c.ts, c)));
        saved.bars = bars.into_values().collect();
        saved.first_supplied_ts = saved.first_supplied_ts.into_iter().chain(old.first_supplied_ts).min();
        saved.covered_from = saved.covered_from.into_iter().chain(old.covered_from).min();
        saved.krx_finality_version = saved.krx_finality_version.max(old.krx_finality_version);
    }
    saved
}

fn load_limited_report(path: &Path,key:&Key,limit:Option<usize>)->Result<CacheLoadReport> {
 load_report(path,key,limit,None,false,false)
}
fn load_request(path:&Path,r:&Request)->Result<Option<Saved>> {
 load_report(path,&r.key,None,Some((r.from,r.to)),false,false).map(|(s,_)|s)
}
fn load_window_edges(path:&Path,key:&Key,day:NaiveDate)->Result<Option<Saved>> {
 load_report(path,key,None,Some((day,day)),true,false).map(|(saved,_)|saved)
}
fn load_report(path:&Path,key:&Key,limit:Option<usize>,range:Option<(NaiveDate,NaiveDate)>,edges:bool,planning:bool)->Result<CacheLoadReport> {
 if planning::uses_direct_v2(key) {
  let root=path.parent().and_then(Path::parent).context("invalid history cache path")?;
  return load_v2_report(&root.to_string_lossy(),key,limit,range);
 }
 let mut legacy=load_legacy(path,key)?;
 let period=matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y");
 if key.timeframe!="1m" && !period {return Ok((legacy,vec![]))}
 let selection=range.map(|window|segments::period_window(key,window)).transpose()?;
 let root=path.parent().and_then(Path::parent).context("invalid history cache path")?;
 if let (Some(saved),Some((from,to)))=(legacy.as_mut(),selection.filter(|_|!edges && !planning)) {
  saved.bars.retain(|c|provider::bar_date(key,c.ts).is_ok_and(|d|(from..=to).contains(&d)));
 }
 let native=match (limit,range) {
  (Some(limit),_)=>segments::load_recent(&root.to_string_lossy(),key,limit)?,
  (_,Some((from,to))) if edges=>segments::load_window_edges(&root.to_string_lossy(),key,from,to)?,
  (_,Some((from,to)))=>segments::load_window(&root.to_string_lossy(),key,from,to,true)?,
  _=>segments::load_native(&root.to_string_lossy(),key,true)?,
 };
 let (mut saved,missing)=if let Some(native)=native {
  (Some(merge_saved(native.saved,legacy)),native.missing)
 } else {(legacy,vec![])};
 if let (Some(saved),Some((from,to)),Some((eff_from,eff_to)))=(saved.as_mut(),range,selection.filter(|_|planning)) {
  // Rows labelled after the requested end are in the cache window but cannot
  // serve as overlap anchors for the provider query.
  let count=planning_prefix_needed(saved.bars.iter(),key,eff_from,to);
  let mut bars=std::mem::take(&mut saved.bars).into_iter().map(|c|(c.ts,c)).collect::<BTreeMap<_,_>>();
  if count>0 {
   for (bar, receipt) in segments::load_before(&root.to_string_lossy(),key,from,count)? {
    saved.received_at.remove(&bar.ts);
    if let Some(at) = receipt { saved.received_at.insert(bar.ts, at); }
    bars.insert(bar.ts, bar);
   }
  }
  let prefix=bars.values().rev().filter(|c|provider::bar_date(key,c.ts).is_ok_and(|d|d<eff_from)).take(count).map(|c|c.ts).collect::<Vec<_>>();
  saved.bars=bars.into_values().filter(|c|provider::bar_date(key,c.ts).is_ok_and(|d|(eff_from..=eff_to).contains(&d))||prefix.contains(&c.ts)).collect();
 }
 Ok((saved,missing))
}

fn load_v2_report(root: &str, key: &Key, limit: Option<usize>, range: Option<(NaiveDate, NaiveDate)>)
    -> Result<CacheLoadReport>
{
    Ok(segments::load_v2(root, key, limit, range)?
        .map_or_else(|| (None, vec![]), |snapshot| (Some(snapshot.saved), snapshot.missing)))
}

fn load_legacy(path: &Path, key: &Key) -> Result<Option<Saved>> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let saved = load_legacy_locked(path,key)?;
    if saved.is_some() { segments::touch_legacy(path,key)?; }
    Ok(saved)
}
fn load_legacy_locked(path: &Path, key: &Key) -> Result<Option<Saved>> {
    // WTS #158: pre-fix flat legacy files for US index minute keys stored raw
    // LS t3518 end-labels without a format version; treat them as invalidated
    // so they are never merged into interval_start segments.
    if key.market == "us" && key.index() && key.timeframe.ends_with('m') {
        return Ok(None);
    }
    if !path.exists() {
        return Ok(None);
    }
    if std::fs::metadata(path)?.len() > MAX_BYTES {
        bail!("cache byte limit");
    }
    let mut saved: Saved = serde_json::from_slice(&std::fs::read(path)?)?;
    if saved.key != *key || saved.bars.len() > MAX_BARS {
        bail!("invalid cache snapshot");
    }
    let mut previous_ts = None;
    saved.bars.retain(|c| {
        let reason = if !valid_bar(c) {
            Some("invalid_ohlcv")
        } else if previous_ts.is_some_and(|ts| ts >= c.ts) {
            Some("non_increasing_timestamp")
        } else {
            None
        };
        if let Some(reason) = reason {
            tracing::warn!(market = %key.market, axis = %key.axis, symbol = %key.symbol,
                timeframe = %key.timeframe, adjusted = key.adjusted, session = %key.session,
                ts = c.ts, reason, "history cache row quarantined");
            return false;
        }
        previous_ts = Some(c.ts);
        true
    });
    Ok(Some(saved))
}
fn save(dir: &Path, path: &Path, saved: &Saved) -> Result<()> {
    save_observed(dir,path,saved,None)
}
fn save_observed(dir:&Path,path:&Path,saved:&Saved,observed:Option<std::time::SystemTime>)->Result<()> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let guard = segments::before(root_of(dir));
    std::fs::create_dir_all(dir)?;
    let mut files = std::fs::read_dir(dir)?
        .filter_map(|e| e.ok())
        .filter(|e| e.path().extension().is_some_and(|x| x == "json"))
        .map(|e| (e.metadata().and_then(|m| m.modified()).ok(), e.path()))
        .collect::<Vec<_>>();
    if files.len() >= MAX_FILES && !path.exists() {
        let root = dir.parent().and_then(Path::to_str).context("invalid history cache root")?;
        let protected = segments::protected(root, Utc::now());
        let excess = files.len() + 1 - MAX_FILES;
        files.sort();
        for (_, old) in files.into_iter().filter(|(_, old)| {
            !old.file_stem().and_then(|stem| stem.to_str()).is_some_and(|id| protected.contains(id))
        }).take(excess) {
            std::fs::remove_file(old)?;
        }
    }
    let raw = serde_json::to_vec(saved)?;
    if raw.len() as u64 > MAX_BYTES {
        bail!("cache byte limit");
    }
    let name = path.file_name().context("invalid cache file name")?.to_string_lossy();
    let tmp = path.with_file_name(format!(".{name}.tmp-{}", std::process::id()));
    let written = (|| -> Result<()> {
        use std::io::Write;
        let mut file = std::fs::File::create(&tmp)?;
        file.write_all(&raw)?;
        if let Some(observed)=observed {file.set_modified(observed)?;}
        file.sync_all()?;
        std::fs::rename(&tmp, path)?;
        std::fs::File::open(dir)?.sync_all()?;
        Ok(())
    })();
    if written.is_err() { let _ = std::fs::remove_file(&tmp); }
    written?;
    if let Some(id) = path.file_stem().and_then(|s| s.to_str()) {
        segments::sync_legacy(root_of(dir), &guard, id);
    }
    Ok(())
}
fn root_of(dir: &Path) -> &str {
    dir.parent().and_then(Path::to_str).unwrap_or_default()
}
fn discard(path: &Path) -> Result<()> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    segments::discard_locked(path)?;
    let root = path.parent().and_then(Path::parent).and_then(Path::to_str).unwrap_or_default();
    let guard = segments::before(root);
    let removed = match std::fs::remove_file(path) {
        Ok(()) => Ok(()),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(()),
        Err(e) => Err(e.into()),
    };
    if let Some(id) = path.file_stem().and_then(|s| s.to_str()) {
        segments::sync_legacy(root, &guard, id);
    }
    removed
}

#[cfg(test)]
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
    let timing = ownership::DISPLAY_TIMING.try_with(Clone::clone).unwrap_or_default();
    let lease = Arc::new(ownership::Lease::new(ownership::owner(root, &request.key)?, timing.clone()));
    if let Err(error) = lease.acquire(p.deadline()).await {
        if display_acquisition::active() { return Err(error); }
        bail!("history_cycle_budget_exhausted");
    }
    // The pin survives checkpoints; the owner permit only spans active pages.
    let _pin = segments::pin(root, &request.key)?;
    let mut timed = ownership::TimedProvider::new(p, &timing);
    let mut result = ownership::LEASE.scope(lease.clone(), ownership::CACHE_ROOT.scope(
        (root.to_owned(), request.key.clone()),
        Box::pin(read_owned(root, request, &mut timed, watch_bot, periodic)),
    )).await;
    if let Ok(response) = result.as_mut() {
        if SKIP_OBSERVATION_EPOCH.try_with(|_| ()).is_err()
            && response.bars.iter().any(|b| b.provider_received)
        {
            match ownership::next_observation_revision(root) {
                Ok(rev) => response.observation_revision = Some(rev),
                Err(err) => {
                    log_epoch_reservation_failure_once(root, "history_read", &err);
                    response.observation_revision_error =
                        Some("observation_revision_unavailable".into());
                }
            }
        }
    }
    lease.release();
    timing.log(request, result.as_ref().map_or(0, |r| r.provider_calls), result.is_ok());
    result
}

async fn read_owned<P: provider::Provider>(
    root: &str, request: &Request, p: &mut P, watch_bot: bool, periodic: bool,
) -> Result<Response> {
    if request.key.chronological_us_minutes() {
        let mut response = Response::new(request);
        // The existing multi-page display protocol keeps its own acquisition
        // intent and lifecycle. C1 applies to the common desk history read.
        // The watch bot revalidates (`revalidate == true`): `Reuse` is structurally
        // impossible, so only a proven `Tail` (anchors + complete coverage) or a full
        // `Fetch` can be planned; any broken tail stays fail-closed (`Unverified`).
        let planned = !display_acquisition::active();
        let tail = if planned {
            match planning::desk_minute(
                root,
                request,
                watch_bot || periodic || crate::us_chart_lane::validation(),
                request.as_of.timestamp(),
            )? {
                planning::DeskMinutePlan::Reuse(snapshot) => {
                    response.bars = snapshot.saved.bars.into_iter()
                        .map(|c| observed_bar_received(request, c, snapshot.saved.received_at.get(&c.ts).copied()))
                        .collect::<Result<_>>()?;
                    response.cache_observed_at = snapshot.observed_at;
                    response.observation = snapshot.observation;
                    response.health = Health::Healthy;
                    response.verified = true;
                    return Ok(response);
                }
                planning::DeskMinutePlan::Tail(prior, anchors) => Some((prior, anchors)),
                planning::DeskMinutePlan::Fetch => None,
            }
        } else {
            None
        };
        let mut calls = 0;
        let acquired = Box::pin(revalidation::acquire(request, p, &mut calls, periodic, tail)).await;
        ownership::check_publication(false)?;
        response.provider_calls = calls;
        let (batch, check) = match acquired {
            Ok(value) => value,
            Err(e) => return Ok(response.fail(e.health, e.reason)),
        };
        let (bars, clocks) = {
            let normalized = display_acquisition::prepare_received(root, request, &batch, batch.pending_before)?;
            let pending = batch.pending_before;
            let (root, request) = (root.to_owned(), request.clone());
            blocking(move || {
                let bars = display_acquisition::store_received(&root, &request, &normalized, pending)?;
                let path = Path::new(&root).join("history-cache").join(format!("{}.json", request.key.file_id()?));
                let clocks = load_request(&path, &request)?.map(|saved| saved.received_at).unwrap_or_default();
                Ok((bars, clocks))
            }).await?
        };
        let mut filter = provider::MinuteWindowFilter::new(Some(root), request);
        response.bars = bars.into_iter().filter(|c| filter.admits(c.ts))
            .map(|c| {
                let clock = clocks.get(&c.ts);
                let mut bar = observed_bar_received(request, c, clock.copied())?;
                bar.provider_received = watch_bot && batch.bars.get(&c.ts) == Some(&c)
                    && batch.row_received.get(&c.ts) == clock;
                Ok(bar)
            }).collect::<Result<_>>()?;
        if watch_bot {
            if response.bars.len() > MAX_BARS {
                response.bars.drain(..response.bars.len() - MAX_BARS);
            }
            response.note_latest_received(&batch);
            response.finish_health(request.min_bars, batch.pending_before, batch.failure.as_ref());
        }
        response.observation = batch.observation.map(|mut observation| {
            let minutes = crate::candle_time::minute_ncnt(&request.key.timeframe)
                .expect("validated US minute interval");
            observation.candles.retain(|c| request.key.admits_chronological_minute_bar(c.ts, minutes));
            observation
        });
        response.observation_check = check;
        if watch_bot {
            return Ok(response);
        }
        return Ok(if let Some(failure) = batch.failure {
            response.fail(failure.health, failure.reason)
        } else if batch.pending_before.is_some() {
            response.fail(Health::Unverified, "history_backfill_in_progress")
        } else {
            response.health = Health::Healthy;
            response.verified = true;
            response
        });
    }

    // U35 is consumption only: never load/save a synthetic Y snapshot.
    if request.key.consumed_index_year() {
        return index_year::read(request, p).await;
    }
    let mut response = Response::new(request);
    let daily = request.key.timeframe == "D";
    if daily && !watch_bot && !periodic {
        if let Some(mut snapshot) = planning::daily_window(root, request)? {
            // A legacy forming KR index row cannot satisfy the shortcut. Drop
            // it and take the regular read path so the provider re-receives
            // the tail and the next commit rewrites the clean segment.
            if !heal_kr_index_period_saved(request, &mut snapshot.saved) {
                response.cache_observed_at = snapshot.observed_at;
                for candle in snapshot.saved.bars {
                    let receipt = snapshot.saved.received_at.get(&candle.ts).copied();
                    response.bars.push(observed_bar_received(request, candle, receipt)?);
                    response.continuity.push(Continuity { ts: candle.ts, state: Health::Healthy });
                }
                if request.key.index() {
                    response.display_bars = response.bars.clone();
                }
                response.finish_health(request.min_bars, None, None);
                return Ok(response);
            }
        }
    }
    let dir = Path::new(root).join("history-cache");
    let path = dir.join(format!("{}.json", request.key.file_id()?));
    let direct_v2 = planning::uses_direct_v2(&request.key);
    let storage_limit=(watch_bot && request.key.timeframe.ends_with('m')).then_some(MAX_BARS);
    // Read I/O is never evidence that received prices are corrupt. In
    // particular a failed LRU update must not invalidate either store.
    let (mut saved, missing_ranges, mut index_windows) = {
        let (path, key, cal_root) = (path.clone(), request.key.clone(), root.to_owned());
        let range = (!watch_bot).then_some((request.from, request.to));
        blocking(move || {
            let (saved, missing) = load_report(&path, &key, storage_limit, range, false, !watch_bot)?;
            let index_windows = if key.index() && key.timeframe.ends_with('m') {
                crate::wts_calendar::IndexRegularWindowLookup::load(Some(&cal_root))
            } else {
                crate::wts_calendar::IndexRegularWindowLookup::default()
            };
            Ok((saved, missing, index_windows))
        }).await?
    };
    // Storage now retains the requested source window. Trading still uses
    // its existing bounded input and must freshly validate its tail below.
    if let Some(saved) = saved.as_mut() {
        heal_kr_index_period_saved(request, saved);
    }
    if watch_bot && request.key.timeframe.ends_with('m') {
        if let Some(saved)=saved.as_mut().filter(|saved|saved.bars.len()>=MAX_BARS){
            saved.bars.drain(..saved.bars.len()-MAX_BARS);
            saved.pending_before=None;
        }
    }
    let previous_observed=std::fs::metadata(&path).and_then(|m|m.modified()).ok();
    let previous_latest=saved.as_ref().and_then(|s|s.bars.last()).map(|c|c.ts);
    if request.key.index() {
        response.display_bars = saved.as_ref().into_iter().flat_map(|s| &s.bars)
            .filter(|c| provider::bar_date(&request.key, c.ts).is_ok_and(|d|
                (request.from..=request.to).contains(&d)))
            .map(|c| observed_bar(request, *c)).collect::<Result<_>>()?;
    }
    // An unsettled D row cannot prove overlap: its close/volume still changes
    // until settlement, and a row stored intraday keeps a pre-settlement
    // receipt. Comparing either would discard the whole snapshot on every
    // request. Select only D rows that are closed by both clocks (#112).
    // Minute overlap keeps its forming-prefix rule (WTS-502-R2) and W/M/Y keep
    // their post-boundary re-receipt contract, so the settlement rule is D-only.
    // KR index periods (FHKUP03500100) also choose only confirmed rows: the
    // provider moves the in-progress month/year date forward every day, so a
    // forming row can never be an overlap anchor.
    let anchors = saved
        .as_ref()
        .map(|s| s.bars.iter().rev()
            .filter(|c| provider::bar_date(&request.key, c.ts).is_ok_and(|d| d <= request.to))
            .filter(|c| {
                if is_kr_index_period(&request.key) {
                    bar_timing(&request.key, c.ts).is_ok_and(|(_, end)| {
                        end <= request.as_of.timestamp()
                            && s.received_at.get(&c.ts).is_some_and(|at| at.timestamp() >= end)
                    })
                } else if !finality::applies_storage(&request.key) {
                    true
                } else {
                    let settled_at = finality::storage_settled_at(&request.key, c.ts)
                        .or_else(|| bar_timing(&request.key, c.ts).ok().map(|(_, end)| end));
                    settled_at.is_some_and(|settled_at| settled_at <= request.as_of.timestamp()
                        && s.received_at.get(&c.ts).is_some_and(|at| at.timestamp() >= settled_at))
                }
            })
            .take(PLANNING_ANCHORS).copied().collect::<Vec<_>>())
        .unwrap_or_default();
    let known_first = saved.as_ref().and_then(|s| s.first_supplied_ts.or_else(|| s.bars.first().map(|c| c.ts)));
    let pending_before = saved.as_ref().and_then(|s| s.pending_before);
    // 9d613058 regression fix: after the calendar approval loop was removed,
    // covered_from is the shared prefix proof of every completed daily
    // segment, not a KR-stock-only flag. Keep it market/index-agnostic.
    let prefix_covered = |s: &Saved| daily && s.covered_from.is_some_and(|from| from <= request.from);
    let mut query = request.clone();
    if let Some(first) = anchors.last() {
        // On a warm covered range fetch only the tail plus its two overlap bars.
        let first_date = provider::bar_date(&request.key, first.ts)?;
        if pending_before.is_some() || !missing_ranges.is_empty()
            || saved.as_ref().is_some_and(|s| prefix_covered(s)
                || (watch_bot && request.key.timeframe.ends_with('m') && s.bars.len() == MAX_BARS)
                || s.bars.first().is_some_and(|c| provider::bar_date(&request.key, c.ts).is_ok_and(|d| d <= request.from)))
        {
            query.from = first_date.min(request.to);
        } else {
            query.from = query.from.min(first_date);
        }
        query.to = query
            .to
            .max(provider::bar_date(&request.key, anchors[0].ts)?);
    }
    // Receipt-less legacy rows cannot be promoted by file age. Reacquire
    // their existing span once, even when a display asks only for the tail.
    // Ordinary proven caches retain the existing latest-two overlap query.
    if finality::applies_storage(&request.key) {
        if let Some(stored) = &saved {
            for candle in &stored.bars {
                let boundary = finality::storage_settled_at(&request.key, candle.ts)
                    .context("storage settlement boundary")?;
                if boundary <= request.as_of.timestamp()
                    && stored.received_at.get(&candle.ts).is_none_or(|at| at.timestamp() < boundary)
                {
                    query.from = query.from.min(provider::bar_date(&request.key, candle.ts)?);
                }
            }
        }
    }
    let mut calls = 0;
    let minute_overlap = anchors.last().filter(|_| request.key.market == "kr"
        && request.key.timeframe.ends_with('m') && !request.key.index() && query.from < request.from);
    let fetch = p.fetch(&query, &mut calls);
    let fetched = if let Some(anchor) = minute_overlap {
        provider::MINUTE_OVERLAP.scope((request.from, anchor.ts), fetch).await
    } else {
        fetch.await
    };
    ownership::check_publication(false)?;
    let mut batch = match fetched {
        Ok(b) => b,
        Err(e) => provider::Batch { failure: Some(e), pending_before: Some(query.to), ..Default::default() },
    };
    let first_received_at=batch.received_at;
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
    let received_source_bars = batch.bars.clone();
    let received_source_times = batch.row_received.clone();
    if provider::normalize_with_lookup(root, &query, &mut batch, &mut index_windows).is_err() {
        return Ok(response.fail(Health::Unverified, "provider_response_invalid"));
    }
    if !anchors.is_empty() && batch.failure.is_none() {
        let mismatch = anchors
            .iter()
            .any(|old| batch.bars.get(&old.ts).is_some_and(|new| old != new));
        let absent = anchors.iter().any(|old| !batch.bars.contains_key(&old.ts));
        if mismatch || batch.rights_changed {
            ownership::check_publication(true)?;
            response.display_bars.clear();
            if direct_v2 {
                segments::discard_v2(root, &request.key)?;
            } else {
                discard(&path)?;
            }
            response.discarded = true;
            saved = None;
            // LIVE5-R1/W9: a wider KR stock/index D query read a complete fresh
            // replacement, including changed overlap/rights. Discard the old
            // snapshot but do not repeat that same full provider walk. A tail
            // or interrupted read still requires the existing full refetch.
            let kr_daily = request.key.market == "kr" && request.key.timeframe == "D";
            if !(kr_daily && query.from <= request.from && query.to >= request.to
                && batch.pending_before.is_none()) {
                let mut fresh = match provider::DEFER_PAGE_WRITES.scope((), p.fetch(request, &mut calls)).await {
                    Ok(b) => b,
                    Err(e) => provider::Batch { failure: Some(e), pending_before: Some(request.to), ..Default::default() },
                };
                ownership::check_publication(false)?;
                // Receipt evidence follows the adopted value at the pre-normalize source
                // level before normalize() aggregates both bars and receipt times together.
                let mut times = received_source_times;
                for ts in fresh.bars.keys() { times.remove(ts); }
                times.extend(std::mem::take(&mut fresh.row_received));
                fresh.row_received = times;
                let mut received = received_source_bars;
                received.extend(fresh.bars);
                fresh.bars = received;
                fresh.received_at=fresh.received_at.into_iter().chain(first_received_at).min();
                batch = fresh;
                if provider::normalize_with_lookup(root, request, &mut batch, &mut index_windows).is_err() {
                    return Ok(response.fail(Health::Unverified, "provider_response_invalid"));
                }
            }
        } else if absent {
            // A bounded minute walk can stop before reaching its overlap.
            // Preserve received and saved rows while leaving the unfinished
            // overlap unverified until a complete read.
            if request.key.timeframe.ends_with('m') && !request.key.index()
                && batch.pending_before.is_some() {
                batch.failure = Some(provider::Failure { health: Health::Unverified, reason: "history_backfill_in_progress" });
            } else if starts_new_segment && !batch.bars.is_empty() {
                if request.key.timeframe == "1m" {
                    // The segmented writer merges any parts left on disk.
                    discard(&path)?;
                }
                saved = None;
                response.display_bars.clear();
                response.discarded = true;
            } else {
                batch.failure = Some(provider::Failure { health: Health::Unverified, reason: "overlap_verification_unavailable" });
            }
        }
    }
    response.provider_calls = calls;
    // Capture confirmation of the latest value BEFORE any older-page work.
    // A successful historical-only continuation cannot renew the saved tail.
    let latest_observed=batch.bars.last_key_value().filter(|(ts,_)|previous_latest.is_none_or(|old|**ts>=old))
        .map(|_|batch.received_at.map(std::time::SystemTime::from).unwrap_or_else(std::time::SystemTime::now));
    let period = matches!(request.key.timeframe.as_str(), "D" | "W" | "M" | "Y");
    let period_observed = batch.bars.last_key_value()
        .and_then(|(ts, _)| batch.row_received.get(ts).copied().or(batch.received_at));
    let mut native_write = if request.key.timeframe == "1m" || period || direct_v2 {
        let mut write = batch.pending_write();
        if batch.pending_page.is_some() {
            provider::normalize_with_lookup(root, &query, &mut write, &mut index_windows)?;
        }
        Some(write)
    } else {
        None
    };
    // Revalidate the newest two bars first; use the remaining SAME page budget
    // to resume older whole days. No saved bar bypasses overlap validation.
    // With no saved anchors the first query already covers the full request.
    if !response.discarded && !anchors.is_empty() {
        let mut repairs = missing_ranges.into_iter()
            .map(|(from,to)| (from.max(request.from),to.min(request.to)))
            .filter(|(from,to)|from<=to).collect::<Vec<_>>();
        if let Some(before) = pending_before.filter(|d| *d >= request.from) {
            repairs.push((request.from,before.min(request.to)));
        }
        for (from,before) in repairs {
            if batch.pending_before.is_some() || batch.failure.is_some() { break; }
            let mut older = request.clone();
            older.from = from;
            older.to = before;
            let mut backfill = match provider::DEFER_PAGE_WRITES.scope((), p.fetch(&older, &mut calls)).await {
                Ok(b) => b,
                Err(e) => provider::Batch { failure: Some(e), pending_before: Some(before), ..Default::default() },
            };
            ownership::check_publication(false)?;
            if provider::normalize_with_lookup(root, &older, &mut backfill, &mut index_windows).is_err() {
                return Ok(response.fail(Health::Unverified, "provider_response_invalid"));
            }
            if backfill.rights_changed {
                ownership::check_publication(true)?;
                if direct_v2 {
                    segments::discard_v2(root, &request.key)?;
                } else {
                    discard(&path)?;
                }
                response.discarded = true;
                saved = None;
                if native_write.is_some() {
                    // The earlier checkpoints were removed with the invalidated snapshot.
                    native_write = Some(batch.clone());
                }
                backfill.failure = Some(provider::Failure { health: Health::Unverified, reason: "backfill_rights_changed" });
            }
            for (ts, bar) in backfill.bars {
                if let std::collections::btree_map::Entry::Vacant(row) = batch.bars.entry(ts) {
                    row.insert(bar);
                    let at = backfill.row_received.get(&ts).copied();
                    if let Some(at) = at { batch.row_received.insert(ts, at); }
                    if let Some(write) = &mut native_write {
                        write.bars.insert(ts, bar);
                        if let Some(at) = at { write.row_received.insert(ts, at); }
                    }
                }
            }
            if let Some(source) = backfill.observation.as_ref() {
                if let Some(target) = batch.observation.as_mut() {
                    target.truncated |= source.truncated;
                    if target.failure_reason.is_none() {
                        target.failure_reason = source.failure_reason.clone();
                    }
                }
            }
            batch.absences.extend(backfill.absences);
            batch.received_at = batch.received_at.zip(backfill.received_at).map(|(a, b)| a.min(b));
            batch.pending_before = backfill.pending_before;
            batch.failure = backfill.failure;
        }
    }
    response.provider_calls = calls;
    let pending_before = batch.pending_before;
    let covered_from = if daily && pending_before.is_none() && batch.failure.is_none()
    {
        Some(saved.as_ref().and_then(|s| s.covered_from).map_or(if response.discarded { request.from } else { query.from }, |old| old.min(query.from)))
    } else {
        None
    };
    let mut received_at = saved.as_ref().map(|s| s.received_at.clone()).unwrap_or_default();
    for ts in batch.bars.keys() {
        received_at.remove(ts);
        if let Some(at) = batch.row_received.get(ts) { received_at.insert(*ts, *at); }
    }
    let mut merged: BTreeMap<i64, Candle> = saved
        .map(|s| s.bars.into_iter().map(|c| (c.ts, c)).collect())
        .unwrap_or_default();
    merged.extend(batch.bars.iter().map(|(ts, c)| (*ts, *c)));
    // A row whose own receipt never reached its storage settlement boundary
    // cannot be promoted by wall-clock time. If this read could not re-receive
    // a settled receipt, the response is unverified rather than silently
    // keeping a pre-settlement copy.
    if finality::applies_storage(&request.key)
        && merged.values().any(|candle| {
            provider::bar_date(&request.key, candle.ts)
                .is_ok_and(|date| (request.from..=request.to).contains(&date))
                && finality::storage_settled_at(&request.key, candle.ts)
                    .is_some_and(|boundary| {
                        boundary <= request.as_of.timestamp()
                            && received_at
                                .get(&candle.ts)
                                .is_none_or(|at| at.timestamp() < boundary)
                    })
        })
    {
        batch.failure.get_or_insert(provider::Failure {
            health: Health::Unverified,
            reason: "settlement_receipt_missing",
        });
    }
    let first_supplied = merged.keys().next().copied();
    let first_supplied_ts = match (known_first, first_supplied) {
        (Some(old), Some(new)) => Some(old.min(new)),
        (old, new) => old.or(new),
    };
    for c in merged.values() {
        let date = provider::bar_date(&request.key, c.ts)?;
        if (request.from..=request.to).contains(&date) {
            let mut bar = observed_bar_received(request, *c, received_at.get(&c.ts).copied())?;
            bar.provider_received = batch.bars.contains_key(&c.ts);
            response.bars.push(bar);
            response.continuity.push(Continuity { ts: c.ts, state: Health::Healthy });
        }
    }
    response.note_latest_received(&batch);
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
    response.finish_health(request.min_bars, pending_before, batch.failure.as_ref());
    if !watch_bot && response.verified {
        response.minute_display = batch.minute_display.take();
    }
    if request.key.index() {
        response.display_bars = response.bars.clone();
    }
    if let Some(mut received) = native_write.filter(|_| batch.failure.is_none() || !batch.bars.is_empty()) {
        received.pending_before = batch.pending_before;
        received.failure = batch.failure.clone();
        ownership::protect_interleaved(&mut received);
        // Only the original primary confirmation may renew the latest clock.
        received.received_at = if period { period_observed } else { latest_observed.map(|at| {
            received.bars.last_key_value().and_then(|(ts, _)| received.row_received.get(ts).copied())
                .unwrap_or_else(|| DateTime::<Utc>::from(at))
        }) };
        let coverage_from = if minute_overlap.is_some() || (daily && response.discarded) { request.from } else { query.from };
        let coverage=segments::Coverage{from:coverage_from,to:query.to,as_of:request.as_of,
            complete:batch.pending_before.is_none() && batch.failure.is_none()};
        let mut coverage = Some(coverage);
        if filter_unsettled_us_stock_storage(request, &mut received, &mut coverage)?
            || filter_forming_index_storage(request, &mut received, &mut coverage)?
        {
            if period {
                response.period_observation = batch.observation.clone();
            }
            return Ok(response);
        }
        {
            let (root, request) = (root.to_owned(), request.clone());
            blocking(move || write_minute_received(&root, &request, &received, coverage)).await?;
        }
        if period {
            response.period_observation = batch.observation.clone();
        }
        return Ok(response);
    }
    let mut bars = merged.into_values().collect::<Vec<_>>();
    cap_stored_bars(&request.key, &mut bars);
    received_at.retain(|ts, _| bars.binary_search_by_key(ts, |c| c.ts).is_ok());
    if finality::is_us_stock_period(&request.key) {
        bars.retain(|c| {
            finality::storage_settled_at(&request.key, c.ts).is_some_and(|settled_at| {
                received_at
                    .get(&c.ts)
                    .is_some_and(|at| at.timestamp() >= settled_at)
            })
        });
        let kept: std::collections::BTreeSet<i64> = bars.iter().map(|c| c.ts).collect();
        received_at.retain(|ts, _| kept.contains(ts));
    }
    if is_kr_index_period(&request.key) {
        bars.retain(|c| {
            kr_index_period_row_confirmed(
                &request.key,
                c.ts,
                request.as_of.timestamp(),
                received_at.get(&c.ts).copied(),
            )
        });
        let kept: std::collections::BTreeSet<i64> = bars.iter().map(|c| c.ts).collect();
        received_at.retain(|ts, _| kept.contains(ts));
    }
    if !bars.is_empty() && (batch.failure.is_none() || !batch.bars.is_empty()) {
    save_observed(
        &dir,
        &path,
        &Saved {
            key: request.key.clone(),
            bars,
            pending_before,
            covered_from,
            first_supplied_ts,
            krx_finality_version: if finality::applies(&request.key) { 2 } else { 0 },
            received_at,
        },
        latest_observed.or(previous_observed),
    )?;
    }
    if period {
        response.period_observation = batch.observation.clone();
    }
    Ok(response)
}

/// KR 국내 지수(KOSPI/KOSDAQ/KOSPI200)의 기간봉(D/W/M/Y). KIS FHKUP03500100
/// 기간봉은 진행 중 기간의 날짜 라벨을 매일 옮기며 재전송하므로, 확정되지 않은
/// 행은 겹침 앵커·디스크 저장·표시 이력에 남지 않아야 한다. 국장 지수 분봉은
/// 제외해 P0-4 5분봉 캐시를 보존한다.
pub(super) fn is_kr_index_period(key: &Key) -> bool {
    key.market == "kr" && key.index() && matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y")
}

// 구버전 세그먼트/레거시 스냅샷의 Forming 잔여 행 판정: 봉 종료 경계가
// 요청 시각보다 미래이거나, 기록된 수신 시각이 종료 경계 이전이면 형성 중이다.
// 수신 시각이 없는 오래된 행은 이 정리 판정으로 지우지 않는다(앵커·저장 확정은
// 별도로 수신 시각을 요구한다).
pub(super) fn kr_index_period_row_retained(
    key: &Key,
    ts: i64,
    as_of: i64,
    received_at: Option<DateTime<Utc>>,
) -> bool {
    bar_timing(key, ts).is_ok_and(|(_, end)| {
        end <= as_of && !received_at.is_some_and(|at| at.timestamp() < end)
    })
}

// 저장/앵커용 확정 행: 종료 경계가 요청 시각 이하이고 그 경계 이후 수신됐다.
fn kr_index_period_row_confirmed(
    key: &Key,
    ts: i64,
    as_of: i64,
    received_at: Option<DateTime<Utc>>,
) -> bool {
    bar_timing(key, ts).is_ok_and(|(_, end)| {
        end <= as_of && received_at.is_some_and(|at| at.timestamp() >= end)
    })
}

// 기존 운영 디스크에 누적된 Forming 행을 읽기 시점에 제외한다. 반환값은
// 제거된 행이 있었는지를 뜻하며, 호출자는 일일 단축 경로를 타지 않는다.
fn heal_kr_index_period_saved(request: &Request, saved: &mut Saved) -> bool {
    if !is_kr_index_period(&request.key) {
        return false;
    }
    let before = saved.bars.len();
    let kept: std::collections::BTreeSet<i64> = saved
        .bars
        .iter()
        .filter(|c| {
            kr_index_period_row_retained(
                &request.key,
                c.ts,
                request.as_of.timestamp(),
                saved.received_at.get(&c.ts).copied(),
            )
        })
        .map(|c| c.ts)
        .collect();
    saved.bars.retain(|c| kept.contains(&c.ts));
    saved.received_at.retain(|ts, _| kept.contains(ts));
    saved.bars.len() != before
}

/// US 주식 D/W/M/Y 저장 직전 정산 확정 봉만 남긴다. 필터 후 저장할 봉이
/// 없으면 호출자는 세그먼트를 쓰지 않아야 한다(0행 세그먼트 금지). 미정산
/// 봉이 걸러지면 `coverage.to`를 실제 저장되는 마지막 확정 봉 날짜로 절단해
/// 미저장 날짜를 완료로 주장하지 않는다.
fn filter_unsettled_us_stock_storage(
    request: &Request,
    batch: &mut provider::Batch,
    coverage: &mut Option<segments::Coverage>,
) -> Result<bool> {
    if !finality::is_us_stock_period(&request.key) {
        return Ok(false);
    }
    let before = batch.bars.len();
    let mut last_settled = None;
    batch.bars.retain(|ts, _| {
        let settled = finality::storage_settled_at(&request.key, *ts).is_some_and(|settled_at| {
            batch
                .row_received
                .get(ts)
                .is_some_and(|at| at.timestamp() >= settled_at)
        });
        if settled {
            last_settled = provider::bar_date(&request.key, *ts).ok().or(last_settled);
        }
        settled
    });
    batch
        .row_received
        .retain(|ts, _| batch.bars.contains_key(ts));
    batch.absences.retain(|ts, _| batch.bars.contains_key(ts));
    if batch.bars.len() != before {
        if let Some(coverage) = coverage {
            if let Some(last) = last_settled {
                coverage.to = coverage.to.min(last);
            }
        }
    }
    Ok(batch.bars.is_empty())
}

/// 미장 지수와 국장 지수 기간봉의 형성 중 봉(수신 시각이 봉 종료 이전)은
/// 저장하지 않는다. 장중 값이 바뀌어 다음 요청의 겹침 대조가 실패하고 전체
/// 재조회가 반복되는 것을 막는다. 응답에는 호출자가 받은 형성 봉이 그대로
/// 남는다. 저장분만 걸러 `coverage.to`를 마지막 닫힌 봉 날짜로 절단한다
/// (페이지 도중 체크포인트는 coverage 가 없다). 국장 지수 분봉은 대상이 아니다.
fn filter_forming_index_storage(
    request: &Request,
    batch: &mut provider::Batch,
    coverage: &mut Option<segments::Coverage>,
) -> Result<bool> {
    let us_index = request.key.market == "us" && request.key.index();
    let kr_index_period = is_kr_index_period(&request.key);
    if !us_index && !kr_index_period {
        return Ok(false);
    }
    let before = batch.bars.len();
    let mut last_closed = None;
    let fallback = if batch.row_received.is_empty() { batch.received_at } else { None };
    batch.bars.retain(|ts, _| {
        let receipt = if kr_index_period {
            batch.row_received.get(ts).copied()
        } else {
            batch.row_received.get(ts).copied().or(fallback)
        };
        let closed = match (bar_timing(&request.key, *ts), receipt) {
            (Ok((_, end)), Some(at)) => {
                at.timestamp() >= end
                    && (!kr_index_period || end <= request.as_of.timestamp())
            }
            _ => false,
        };
        if closed {
            last_closed = provider::bar_date(&request.key, *ts).ok().or(last_closed);
        }
        closed
    });
    batch.row_received.retain(|ts, _| batch.bars.contains_key(ts));
    batch.absences.retain(|ts, _| batch.bars.contains_key(ts));
    if batch.bars.len() != before {
        if let (Some(cov), Some(last)) = (coverage.as_mut(), last_closed) {
            cov.to = cov.to.min(last);
        }
    }
    Ok(batch.bars.is_empty())
}

/// Runs store I/O (global STORE lock, fsync) off the async workers.
///
/// The blocking closure owns an in-flight token: if the caller future is dropped
/// (cancel/expiry) the write still finishes before the cancel ACK and before the
/// coordinate lease are released, and a write that has not started when the
/// request was cancelled does not start at all.
async fn blocking<T: Send + 'static>(work: impl FnOnce() -> Result<T> + Send + 'static) -> Result<T> {
    let hold = control::InFlight::enter();
    tokio::task::spawn_blocking(move || {
        anyhow::ensure!(!hold.cancelled(), "minute cancelled");
        let out = work();
        drop(hold);
        out
    })
    .await
    .context("history cache I/O task failed")?
}

/// Assembled/legacy frames keep a bounded newest-bars file. The cut is never
/// silent: callers are told how many oldest rows left the stored copy.
fn cap_stored_bars(key: &Key, bars: &mut Vec<Candle>) -> usize {
    let dropped = bars.len().saturating_sub(MAX_BARS);
    if dropped > 0 {
        tracing::warn!(market = %key.market, symbol = %key.symbol, timeframe = %key.timeframe,
            dropped, kept = MAX_BARS, "legacy history cache keeps only the newest MAX_BARS rows");
        bars.drain(..dropped);
    }
    dropped
}

fn write_minute_received(root: &str, request: &Request, batch: &provider::Batch, coverage: Option<segments::Coverage>) -> Result<()> {
    let mut batch = batch.clone();
    let mut coverage = coverage;
    if filter_unsettled_us_stock_storage(request, &mut batch, &mut coverage)?
        || filter_forming_index_storage(request, &mut batch, &mut coverage)?
    {
        return Ok(());
    }
    if planning::uses_direct_v2(&request.key) {
        segments::write_received_v2(root, request, &batch, coverage)
    } else {
        segments::write_received(root, request, &batch, coverage)
    }
}

// HTTP-only retained mode is authenticated before any filesystem read. Normal
// internal callers retain the original api() signature and provider semantics.
pub async fn api_with_retained(
    State(state): State<Arc<crate::state::EngineState>>,
    headers: axum::http::HeaderMap,
    Json(input): Json<control::HttpRequest>,
) -> Result<Json<Response>, (StatusCode, Json<serde_json::Value>)> {
    if input.retained_snapshot.is_some() {
        return traded_snapshot::authorized(&state.data_root, &headers, &input);
    }
    let regular_close = headers.get("x-mtd-window-purpose")
        .and_then(|v| v.to_str().ok())
        .is_some_and(|v| v.trim().eq_ignore_ascii_case("regular-close"));
    if regular_close {
        let number = |name: &str| headers.get(name)
            .and_then(|v| v.to_str().ok())
            .and_then(|v| v.trim().parse::<u64>().ok());
        let window = after_window::WindowInput {
            key: input.key, from: input.from, to: input.to, as_of: input.as_of,
            min_bars: input.min_bars, window_start: "153000".into(), window_end: "153100".into(),
        };
        let options = after_window::ReadOptions {
            max_pages: number("x-mtd-window-max-pages").unwrap_or(3).clamp(1, 3) as usize,
            retry_transient: true,
            skip_observation: true,
        };
        let budget = std::time::Duration::from_millis(
            number("x-mtd-window-budget-ms").unwrap_or(1500).clamp(1, 1500));
        let provider = provider::BrokerProvider {
            http: provider::PAGE_HTTP.clone(),
            gateway: state.gateway_internal_url.clone(),
            coordinator: None,
            deadline: Some(tokio::time::Instant::now() + budget),
        };
        return after_window::read_with_options(&state.data_root, &window, &provider, options).await
            .map(Json).map_err(|_| (StatusCode::BAD_REQUEST, Json(serde_json::json!({"error": "invalid regular close window request"}))));
    }
    api(State(state), Json(input)).await
}

pub async fn api(
    State(state): State<Arc<crate::state::EngineState>>,
    Json(input): Json<control::HttpRequest>,
) -> Result<Json<Response>, (StatusCode, Json<serde_json::Value>)> {
    if input.retained_snapshot.is_some() {
        return Err((StatusCode::UNAUTHORIZED, Json(serde_json::json!({"error":"authenticated HTTP mode required"}))));
    }
    let mut request=input.request();
    if input.call_lane.as_deref().is_some_and(|l| !matches!(l, "interactive-market-data" | "background-repair/backfill"))
        || input.max_pages.is_some_and(|n| !(1..=provider::MAX_CALLS).contains(&n))
    {
        return Err((StatusCode::BAD_REQUEST, Json(serde_json::json!({"error":"invalid history-cache options"}))));
    }
    let call_lane: Option<&'static str> = input.call_lane.as_deref().map(|l| if l == "interactive-market-data" { "interactive-market-data" } else { provider::LS_LANE });
    let max_pages = input.max_pages;
    if input.desk.is_some() && !request.key.all_sessions() {
        return Err((StatusCode::BAD_REQUEST, Json(serde_json::json!({"error":"desk request requires all sessions"}))));
    }
    if let Some(desk) = input.desk.as_ref() {
        crate::ls_overseas_chart::desk::prepare_history_request(&state, &mut request, desk).map_err(|_| (StatusCode::BAD_REQUEST, Json(serde_json::json!({"error":"invalid desk range"}))))?;
    }
    request.validate().map_err(|_| {
        (
            StatusCode::BAD_REQUEST,
            Json(serde_json::json!({"error":"invalid history-cache request","message":"과거 시세 조회 조건을 확인해 주세요."})),
        )
    })?;
    if input.display_acquisition.is_some() {
        let desk = input.desk.clone();
        let mut response = display_acquisition::api(state, request, input).await?;
        if let Some(desk) = desk { crate::ls_overseas_chart::desk::apply_desk_days(&mut response.0, &desk); }
        return Ok(response);
    }
    let work = async {
        if input.control.is_some() && !request.key.timeframe.ends_with('m') { bail!("control requires minute"); }
        let periodic = input.desk.as_ref().is_some_and(|d| d.validation.as_deref() == Some("periodic"));
        let validation = input.desk.as_ref().is_some_and(|d| matches!(d.validation.as_deref(), Some("periodic" | "reconnect" | "session_transition")));
        let mut response = provider::LS_CALL_LANE.scope(call_lane, provider::MAX_PAGES.scope(max_pages,
            crate::us_chart_lane::VALIDATION.scope(validation, Box::pin(fetch_chart(&state, &request, periodic))))).await?;
        if let (Some(desk), Some(acquisition)) = (input.desk.clone(), response.observation.take()) {
            response.desk_chart_response = Some(crate::ls_overseas_chart::desk::render_history_observation(&state, &request, desk, acquisition, response.observation_check.take()).await);
        }
        Ok(response)
    };
    let result = if let Some(c) = input.control.clone() { control::controlled(c, work).await } else { work.await };
    let result = match result {
        Err(e) if e.to_string().contains("minute expired") => display_acquisition::received_after_expiry(&state.data_root, &request),
        other => other,
    };
    result.map(|mut response| {
        if let Some(desk) = input.desk.as_ref() { crate::ls_overseas_chart::desk::apply_desk_days(&mut response, desk); }
        Json(response)
    }).map_err(|_| {
        (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(serde_json::json!({"error":"history_cache_unavailable","message":"과거 시세를 불러오지 못했습니다. 잠시 후 다시 조회해 주세요."})),
        )
    })
}

#[cfg(test)]
mod m1a_tests {
    use super::*;
    use axum::{routing::post, Router};
    use serde_json::{json, Value};
    use std::sync::Mutex;

    pub(super) struct Root(std::path::PathBuf);

    impl Root {
        pub(super) fn new() -> Self {
            Self(std::env::temp_dir().join(format!("w5-m1a-{}", window_observation::nonce().unwrap())))
        }

        pub(super) fn path(&self) -> &str {
            self.0.to_str().unwrap()
        }
    }

    impl Drop for Root {
        fn drop(&mut self) {
            if self.0.exists() { std::fs::remove_dir_all(&self.0).unwrap(); }
        }
    }

    pub(super) fn request(minutes: u32, symbol: &str, as_of: DateTime<Utc>) -> Request {
        let day = "2026-10-02".parse().unwrap();
        Request {
            key: Key { market: "us".into(), axis: "NAS".into(), symbol: symbol.into(),
                timeframe: format!("{minutes}m"), adjusted: false, session: "all".into() },
            from: day, to: day, as_of, min_bars: 1,
        }
    }

    pub(super) async fn mock() -> (String, Arc<Mutex<Vec<(u64, String)>>>, tokio::task::JoinHandle<()>) {
        let calls = Arc::new(Mutex::new(Vec::<(u64, String)>::new()));
        let seen = calls.clone();
        let app = Router::new().route("/v2/execute", post(move |Json(body): Json<Value>| {
            let block = &body["body"]["g3203InBlock"];
            let n = block["ncnt"].as_u64().unwrap();
            let cursor = block["cts_time"].as_str().unwrap();
            let mut seen = seen.lock().unwrap();
            let prior_calls = seen.len();
            let tail = seen.iter().any(|(minutes, _)| *minutes == n);
            seen.push((n, cursor.into()));
            let symbol = block["symbol"].as_str().unwrap();
            let (rows, more, close): (&[&str], bool, u32) = match (symbol, n, cursor.is_empty(), tail) {
                ("V2INTERLEAVED", 5, true, false) => (&["094000"], true, 101),
                ("V2INTERLEAVED", 5, true, true) if prior_calls == 1 => (&["094000"], false, 102),
                ("V2INTERLEAVED", 5, false, true) => (&["094000", "093500"], false, 101),
                ("V2REPLACE", 5, true, false) => (&["094500"], false, 104),
                ("V2REPLACE", 5, true, true) => (&["094500", "095000"], false, 104),
                (_, 5, _, false) => (&["093500", "094000"], false, 103),
                (_, 5, _, true) => (&["093500", "094000", "094500"], true, 103),
                (_, 60, _, false) => (&["090000", "100000"], false, 103),
                (_, 60, _, true) => (&["090000", "100000", "110000"], true, 103),
                (_, 240, true, _) => (&["000000", "080000", "120000", "200000"], true, 103),
                (_, 240, false, _) => (&["080000"], false, 103),
                (_, 90, true, _) => (&["043000", "090000", "210000"], true, 103),
                (_, 90, false, _) => (&["090000"], false, 103),
                _ => panic!("unexpected g3203 ncnt {n}"),
            };
            async move {
                Json(json!({
                    "status":200, "attempts":1, "result":"success", "outcome_unknown":false, "error":null,
                    "headers":{"tr_cont":if more {"Y"} else {"N"}, "tr_cont_key":"next"},
                    "payload":{"rsp_cd":"00000","g3203OutBlock":{"cts_date":"20261002","cts_time":"080000"},
                        "g3203OutBlock1":rows.iter().enumerate().map(|(i, time)| json!({
                            "date":"20261002", "loctime":time, "open":100, "high":105,
                            "low":98, "close":close, "exevol":if n >= 90 {10} else {10+i}
                        })).collect::<Vec<_>>()
                    }
                }))
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        (url, calls, server)
    }

    pub(super) fn utc(clock: &str) -> i64 {
        format!("2026-10-02T{clock}Z").parse::<DateTime<Utc>>().unwrap().timestamp()
    }

    pub(super) fn starts(response: &Response) -> Vec<i64> {
        response.bars.iter().map(|b| b.candle.ts).collect()
    }

    #[tokio::test]
    async fn direct_native_minutes_write_only_v2_and_reuse_zero_or_one_physical_page() {
        let root = Root::new();
        let (url, calls, server) = mock().await;
        let mut broker = provider::BrokerProvider {
            http: provider::PAGE_HTTP.clone(), gateway: url.clone(),
            coordinator: Some(crate::ls_coordinator::Client::test_fixture(url)), deadline: None,
        };
        let base_as_of: DateTime<Utc> = "2026-10-02T15:00:30Z".parse().unwrap();
        let clock = crate::test_chart_clock::Enabled::freeze(base_as_of.timestamp(), "NATIVE");
        let one_minute = request(1, "NATIVE", base_as_of);
        let older = Candle::new(utc("08:00:00"), 1., 1., 1., 1., 0.);
        let page = provider::Batch { bars: [(older.ts, older)].into(), ..Default::default() };
        segments::write_received(root.path(), &one_minute, &page, None).unwrap();
        let cache = root.0.join("history-cache");
        let v1 = cache.join("segments-v1").join(one_minute.key.file_id().unwrap());
        let old_v1: Vec<_> = std::fs::read_dir(&v1).unwrap().map(|entry| {
            let p = entry.unwrap().path();
            let bytes = std::fs::read(&p).unwrap();
            (p, bytes)
        }).collect();

        for (minutes, first, second, added) in [
            (5, "13:30:00", "13:35:00", "13:40:00"),
            (60, "12:00:00", "13:00:00", "14:00:00"),
        ] {
            clock.set(base_as_of.timestamp());
            let mut r = request(minutes, "NATIVE", base_as_of);
            let legacy = cache.join(format!("{}.json", r.key.file_id().unwrap()));
            let old = Saved { key: r.key.clone(), bars: vec![older], pending_before: None,
                covered_from: None, first_supplied_ts: Some(older.ts), krx_finality_version: 0,
                received_at: BTreeMap::new() };
            save(&cache, &legacy, &old).unwrap();
            let legacy_bytes = std::fs::read(&legacy).unwrap();
            let legacy_clock = std::fs::metadata(&legacy).unwrap().modified().unwrap();

            r.as_of = base_as_of;
            let cold = read(root.path(), &r, &mut broker).await.unwrap();
            assert!(cold.verified);
            assert_eq!(cold.provider_calls, 1);
            assert_eq!(starts(&cold), [utc(first), utc(second)]);
            assert_eq!(cold.bars[1].candle, Candle::new(utc(second), 100., 105., 98., 103., 11.));
            let id = r.key.file_id().unwrap();
            assert!(cache.join("segments-v2").join(&id).join("index.json").is_file());
            assert!(!cache.join("segments-v1").join(&id).exists());
            let persisted = load_request(&legacy, &r).unwrap().unwrap();
            assert_eq!(persisted.first_supplied_ts, Some(utc(first)));
            assert_eq!(persisted.bars, cold.bars.iter().map(|b| b.candle).collect::<Vec<_>>());

            let warm = read(root.path(), &r, &mut broker).await.unwrap();
            assert_eq!(warm.provider_calls, 0);
            assert_eq!(starts(&warm), starts(&cold));
            r.as_of += chrono::Duration::minutes(1);
            clock.set(r.as_of.timestamp());
            let tail = read(root.path(), &r, &mut broker).await.unwrap();
            assert_eq!(tail.provider_calls, 1);
            let check = tail.observation_check.as_ref().unwrap();
            assert_eq!((check.state, check.pages, check.corrected.matched), ("applied", 1, 2));
            assert_eq!(starts(&tail), [utc(first), utc(second), utc(added)]);
            assert_eq!(std::fs::read(&legacy).unwrap(), legacy_bytes);
            assert_eq!(std::fs::metadata(&legacy).unwrap().modified().unwrap(), legacy_clock);
        }
        assert_eq!(*calls.lock().unwrap(), [(5, String::new()), (5, String::new()), (60, String::new()), (60, String::new())]);
        for (path, bytes) in old_v1 { assert_eq!(std::fs::read(path).unwrap(), bytes); }
        server.abort();
    }

    #[tokio::test]
    async fn chronological_intervals_filter_official_partial_display_and_observation() {
        let root = Root::new();
        let (url, calls, server) = mock().await;
        let client = crate::ls_coordinator::Client::test_fixture(url.clone());
        let state = Arc::new(crate::state::EngineState {
            data_root: root.path().into(), gateway_internal_url: url,
            ..Default::default()
        });
        let as_of = "2026-10-05T19:00:00Z".parse().unwrap();
        let desk = crate::ls_overseas_chart::desk::DeskHistoryRequest {
            days: Some(1), to: Some("20261002".into()), limit: 100,
            include_today: true, validation: None,
        };

        for (minutes, expected) in [
            (240, vec![utc("08:00:00"), utc("12:00:00"), utc("20:00:00")]),
            (90, vec![utc("11:30:00")]),
        ] {
            let r = request(minutes, "BOUNDARY", as_of);
            let now = Utc::now().timestamp_millis();
            let control = |kind| control::Control {
                request_id: format!("m1a-{minutes}-{kind}"), owner_id: "m1a-boundary".into(),
                started_at_ms: now, deadline_ms: now + 20_000,
            };
            let consumer = control("consumer");
            let mut input: control::HttpRequest = serde_json::from_value(json!({
                "key":r.key, "from":r.from, "to":r.to, "as_of":r.as_of, "min_bars":1,
                "control":consumer, "desk":desk,
                "display_acquisition":{"request_generation":42,"acquisition_control":control("server")}
            })).unwrap();
            let Json(partial) = provider::TEST_COORDINATOR.scope(
                client.clone(), Box::pin(api(State(state.clone()), Json(input.clone()))),
            ).await.unwrap();
            let acquisition = partial.chart_acquisition.as_ref().unwrap();
            assert_eq!((acquisition.state, partial.provider_calls), ("partial", 1));
            assert_eq!(starts(&partial), expected);
            assert_eq!(acquisition.display_rows.iter().map(|c| c.ts).collect::<Vec<_>>(), expected);
            input.display_acquisition.as_mut().unwrap().continuation = acquisition.continuation.clone();
            let Json(final_response) = provider::TEST_COORDINATOR.scope(
                client.clone(), Box::pin(api(State(state.clone()), Json(input))),
            ).await.unwrap();
            assert!(final_response.verified);
            assert_eq!((final_response.provider_calls, starts(&final_response)), (2, expected.clone()));
            let observation = segments::load_v2(root.path(), &r.key, None, Some((r.from, r.to)))
                .unwrap().unwrap().observation.unwrap();
            assert_eq!(observation.parse_errors, 0);
            assert_eq!(observation.candles.iter().map(|c| c.ts).collect::<Vec<_>>(), expected);
            let display = final_response.desk_chart_response.unwrap();
            for rows in [&display["candles"], &display["desk_chart"]["rows"]] {
                assert_eq!(rows.as_array().unwrap().iter().map(|row| row["ts"].as_i64().unwrap())
                    .collect::<Vec<_>>(), expected);
            }
            control::cancel(Json(consumer)).await.unwrap();
        }
        assert_eq!(calls.lock().unwrap().iter().filter(|(_, cursor)| cursor == "080000").count(), 2);
        server.abort();
    }

    #[tokio::test]
    async fn m1a2_v2_overlap_replacement_preserves_v1_and_legacy() {
        let root = Root::new();
        let (url, calls, server) = mock().await;
        let mut p = provider::BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: url.clone(),
            coordinator: Some(crate::ls_coordinator::Client::test_fixture(url)), deadline: None };
        let mut r = request(5, "V2REPLACE", "2026-10-02T20:00:00Z".parse().unwrap());
        r.key.session = "regular".into();
        let old: Vec<_> = ["13:30:00", "13:35:00", "13:40:00"].into_iter()
            .map(|clock| Candle::new(utc(clock), 80., 82., 79., 81., 10.)).collect();
        let batch = provider::Batch { bars: old.iter().map(|c| (c.ts, *c)).collect(), ..Default::default() };
        segments::write_received_v2(root.path(), &r, &batch, None).unwrap();
        let cache = root.0.join("history-cache");
        let id = r.key.file_id().unwrap();
        let native = cache.join("segments-v2").join(&id);
        let v1 = cache.join("segments-v1").join(&id);
        std::fs::create_dir_all(&v1).unwrap();
        let old_native_files: Vec<_> = std::fs::read_dir(&native).unwrap().map(|entry| {
            let path = entry.unwrap().path();
            let copy = v1.join(path.file_name().unwrap());
            let bytes = std::fs::read(path).unwrap();
            std::fs::write(&copy, &bytes).unwrap();
            (copy, bytes)
        }).collect();
        let legacy = cache.join(format!("{id}.json"));
        save(&cache, &legacy, &Saved { key: r.key.clone(), bars: old, pending_before: None,
            covered_from: None, first_supplied_ts: None, krx_finality_version: 0,
            received_at: BTreeMap::new() }).unwrap();
        let legacy_bytes = std::fs::read(&legacy).unwrap();
        let legacy_mtime = std::fs::metadata(&legacy).unwrap().modified().unwrap();

        let response = read(root.path(), &r, &mut p).await.unwrap();
        assert!(response.verified && response.discarded);
        assert_eq!(response.provider_calls, 2);
        let fresh = [Candle::new(utc("13:40:00"), 100., 105., 98., 104., 10.),
            Candle::new(utc("13:45:00"), 100., 105., 98., 104., 11.)];
        assert_eq!(response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), fresh);
        let saved = segments::load_v2(root.path(), &r.key, None, None).unwrap().unwrap().saved;
        assert_eq!(saved.bars, fresh);
        assert_eq!(saved.first_supplied_ts, Some(fresh[0].ts));
        assert_eq!(*calls.lock().unwrap(), [(5, String::new()), (5, String::new())]);

        segments::discard_v2(root.path(), &r.key).unwrap();
        let mut expected_bytes = legacy_bytes.len() as u64;
        assert_eq!(std::fs::read(&legacy).unwrap(), legacy_bytes);
        assert_eq!(std::fs::metadata(&legacy).unwrap().modified().unwrap(), legacy_mtime);
        for (path, bytes) in old_native_files {
            assert_eq!(std::fs::read(path).unwrap(), bytes);
            expected_bytes += bytes.len() as u64;
        }
        assert!(!native.exists());
        assert_eq!(segments::status(root.path()).used_bytes, expected_bytes);
        server.abort();
    }
}

#[cfg(test)]
mod warmed_all_filter_tests {
    use super::*;

    struct Root(std::path::PathBuf);
    impl Root {
        fn new() -> Self {
            Self(std::env::temp_dir().join(format!("w125-warmed-{}", window_observation::nonce().unwrap())))
        }
        fn path(&self) -> &str {
            self.0.to_str().unwrap()
        }
    }
    impl Drop for Root {
        fn drop(&mut self) {
            if self.0.exists() { std::fs::remove_dir_all(&self.0).unwrap(); }
        }
    }

    fn et(date: &str, clock: &str, offset: &str) -> i64 {
        format!("{date}T{clock}{offset}").parse::<DateTime<Utc>>().unwrap().timestamp()
    }

    fn files(root: &std::path::Path) -> Vec<(std::path::PathBuf, Vec<u8>)> {
        fn walk(dir: &std::path::Path, out: &mut Vec<(std::path::PathBuf, Vec<u8>)>) {
            let Ok(entries) = std::fs::read_dir(dir) else { return };
            for entry in entries.map(|e| e.unwrap()) {
                let path = entry.path();
                if path.is_dir() {
                    walk(&path, out)
                } else if path.file_name().is_some_and(|name| name != "index.json") {
                    // index.json only carries the read-touch `last_used_at`; rows live in the segments.
                    out.push((path.clone(), std::fs::read(&path).unwrap()))
                }
            }
        }
        let mut out = Vec::new();
        walk(root, &mut out);
        out.sort_by(|a, b| a.0.cmp(&b.0));
        out
    }

    fn request(session: &str) -> Request {
        Request {
            key: Key { market: "us".into(), axis: "NAS".into(), symbol: "WARMED".into(),
                timeframe: "1m".into(), adjusted: false, session: session.into() },
            from: "2026-10-01".parse().unwrap(), to: "2026-10-05".parse().unwrap(),
            as_of: "2026-10-05T18:00:00Z".parse().unwrap(), min_bars: 1,
        }
    }

    /// Weekday premarket / regular / after rows plus daytime rows (ET 20:05, 03:55).
    fn seed(root: &Root, r: &Request) -> Vec<i64> {
        let times = [
            et("2026-10-02", "08:00:00", "-04:00"),
            et("2026-10-02", "10:00:00", "-04:00"),
            et("2026-10-02", "17:00:00", "-04:00"),
            et("2026-10-02", "20:05:00", "-04:00"),
            et("2026-10-02", "03:55:00", "-04:00"),
        ];
        let at = r.as_of;
        let bars = times.iter().map(|ts| (*ts, Candle::new(*ts, 100.0, 101.0, 99.0, 100.0, 10.0))).collect::<BTreeMap<_, _>>();
        let batch = provider::Batch {
            received_at: Some(at),
            row_received: times.iter().map(|ts| (*ts, at)).collect(),
            bars,
            ..Default::default()
        };
        segments::write_received(root.path(), r, &batch, None).unwrap();
        times.to_vec()
    }

    /// PLAN.md Case C: an old "all" cache that still holds daytime rows never feeds them to
    /// the watch-bot history, and the stored file is not rewritten.
    #[test]
    fn all_sessions_cache_drops_daytime_rows_on_read_without_touching_the_file() {
        let root = Root::new();
        let r = request("all");
        let times = seed(&root, &r);
        let stored = segments::load_native(root.path(), &r.key, false).unwrap().unwrap();
        for ts in &times {
            assert!(stored.saved.bars.iter().any(|c| c.ts == *ts), "seeded row {ts} is stored");
        }
        let before = files(&root.0);
        let warmed = warmed_watch_minute_history(root.path(), &r).unwrap();
        let got = warmed.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>();
        assert_eq!(got, times[..3].to_vec(), "premarket/regular/after only");
        assert!(!before.is_empty());
        assert!(files(&root.0) == before, "stored segment files unchanged");
    }

    /// Non-"all" keys keep the pre-existing read behaviour: every stored row in range is returned.
    #[test]
    fn single_session_keys_keep_their_warmed_rows_unfiltered() {
        for session in ["regular", "daytime"] {
            let root = Root::new();
            let r = request(session);
            seed(&root, &r);
            let stored = segments::load_native(root.path(), &r.key, false).unwrap().unwrap();
            let expected = stored.saved.bars.iter()
                .filter(|c| provider::bar_date(&r.key, c.ts).is_ok_and(|d| (r.from..=r.to).contains(&d)))
                .map(|c| c.ts).collect::<Vec<_>>();
            assert!(!expected.is_empty(), "{session}");
            let warmed = warmed_watch_minute_history(root.path(), &r).unwrap();
            assert_eq!(warmed.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>(), expected, "{session}");
        }
    }
}
