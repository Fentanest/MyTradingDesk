//! Broker-only bounded reads. KIS uses the existing gateway collection owner;
//! LS sends through the central coordinator's lowest lane, one attempt per page.
use super::*;
use crate::ls_coordinator::{Client, Continuation, ExecuteInput};
use chrono::{NaiveDateTime, TimeZone};
use serde_json::{json, Value};
use std::future::Future;

pub(super) const LS_LANE: &str = "background-repair/backfill";
pub(super) const MAX_CALLS: usize = 128;

tokio::task_local! {
    pub(super) static LS_CALL_LANE: Option<&'static str>;
    pub(super) static MAX_PAGES: Option<usize>;
}

// The primary cache read may extend a KIS stock minute request to validate
// saved overlap. The prefix outside the requested range needs only its anchors.
tokio::task_local! {
    pub(super) static MINUTE_OVERLAP: (NaiveDate, i64);
}
#[cfg(test)]
tokio::task_local! {
    pub(crate) static TEST_COORDINATOR: Client;
    /// Deterministic cycle-budget expiry signal for tests. When scoped, `within_budget`
    /// expires strictly on this signal rather than on wall-clock timers.
    pub(crate) static TEST_BUDGET_EXPIRED: tokio::sync::watch::Receiver<bool>;
}

pub(super) fn coordinator() -> Option<Client> {
    #[cfg(test)]
    if let Ok(client) = TEST_COORDINATOR.try_with(Clone::clone) {
        return Some(client);
    }
    Client::from_env()
}

/// provider 관측 시각. 운영은 벽시계 그대로, 코어 차트 시험이 그 종목의 시계를
/// 고정하면 같은 시각을 쓴다 — `as_of`(요청 시계)와 `first_page_requested_at`/
/// `completed_at`(관측 시계)이 다른 시계를 보면 tail/reuse 판정이 벽시계를 탄다.
fn observation_now_ts(symbol: &str) -> i64 {
    #[cfg(test)]
    {
        if let Some(ts) = crate::test_chart_clock::frozen_ts(symbol) {
            return ts;
        }
    }
    #[cfg(not(test))]
    let _ = symbol;
    Utc::now().timestamp()
}
// Same single-send boundary as the existing KIS page reader; a redirect or
// transparent protocol retry must not escape the recorded physical-call cap.
// HTTP/1.1 keep-alive is on: `retry::never()` keeps one logical page == one send
// while consecutive pages reuse the same gateway connection.
pub(super) static PAGE_HTTP: LazyLock<reqwest::Client> = LazyLock::new(|| {
    crate::net_egress::ipv4_client_builder()
        .retry(reqwest::retry::never())
        .redirect(reqwest::redirect::Policy::none())
        .pool_max_idle_per_host(4)
        .pool_idle_timeout(Some(std::time::Duration::from_secs(30)))
        .http1_only()
        .timeout(std::time::Duration::from_secs(15))
        .build()
        .expect("history single-send HTTP client")
});
#[derive(Clone, Default)]
pub(super) struct Batch {
    // Native reads carry only the most recent page until its checkpoint.
    // Some(empty) means earlier pages are already on disk.
    pub pending_page: Option<Box<Batch>>,
    pub received_at: Option<DateTime<Utc>>,
    /// Receipt time of the response page that supplied each adopted row.
    /// A row without an entry has no receipt evidence.
    pub row_received: BTreeMap<i64, DateTime<Utc>>,
    pub(super) damaged_rows: bool,
    pub failure: Option<Failure>,
    pub completed_minute_days: std::collections::BTreeSet<NaiveDate>,
    pub minute_display: Option<MinuteDisplayInput>,
    pub observation: Option<crate::ls_rest::OverseasChartFetch>,
    pub bars: BTreeMap<i64, Candle>,
    pub absences: BTreeMap<i64, Health>,
    pub rights_changed: bool,
    pub pending_before: Option<NaiveDate>,
    // Fresh t3518 M rows, including duplicate keys, bound to one request.
    // Set only after validated pagination completes; never serialized.
    pub confirmed_index_months: Option<(Key, Vec<Candle>)>,
}

impl Batch {
    pub(super) fn pending_write(&self) -> Self {
        let Some(page) = &self.pending_page else { return self.clone() };
        let mut write = (**page).clone();
        write.pending_before = self.pending_before;
        write.failure = self.failure.clone();
        write.damaged_rows = self.damaged_rows;
        // Keep the finished acquisition metadata and only the unwritten wire rows.
        write.observation = self.observation.as_ref().map(|observation| {
            let mut header = observation.clone();
            header.candles = write.observation.take().map_or_else(Vec::new, |p| p.candles);
            header
        });
        write
    }
}

// Replacement and repair rows are published together after overlap checks.
tokio::task_local! { pub(super) static DEFER_PAGE_WRITES: (); }
// Chart period reads carry their caller's page cap into the shared Ls walk.
tokio::task_local! { pub(super) static PERIOD_PAGE_LIMIT: usize; }

fn native_read(r: &Request) -> Batch {
    let stream = r.key.timeframe.ends_with('m')
        && DEFER_PAGE_WRITES.try_with(|_| ()).is_err()
        && super::ownership::CACHE_ROOT.try_with(|(_, key)| *key == r.key).unwrap_or(false);
    Batch { pending_page: stream.then(Box::default), ..Default::default() }
}

// Resume cursors are disposable; received rows also enter the normal cache.
enum MinuteCursor {
    Kis { at: String, boundary: Option<Value> },
    Ls { date: String, tail: String, key: String, from: NaiveDate, to: NaiveDate },
}
struct MinuteProgress {
    day: NaiveDate,
    batch: Batch,
    cursor: MinuteCursor,
    updated: std::time::Instant,
}
static MINUTE_PROGRESS: LazyLock<std::sync::Mutex<BTreeMap<String, MinuteProgress>>> =
    LazyLock::new(|| std::sync::Mutex::new(BTreeMap::new()));

fn progress_anchors(batch: &Batch) -> Vec<i64> {
    batch.bars.keys().chain(batch.absences.keys()).copied()
        .collect::<std::collections::BTreeSet<_>>().into_iter().rev().take(2).collect()
}

impl BrokerProvider {
    fn progress_id(&self, r: &Request) -> String {
        let root = super::ownership::CACHE_ROOT.try_with(|(root, _)| root.clone()).ok();
        let deferred = DEFER_PAGE_WRITES.try_with(|_| ()).is_ok();
        format!("{root:?}:{deferred}:{}:{}", self.gateway, r.key.file_id().expect("validated history key"))
    }
    fn take_progress(&self, r: &Request, day: Option<NaiveDate>) -> std::result::Result<Option<MinuteProgress>, Failure> {
        let mut store = MINUTE_PROGRESS.lock().unwrap_or_else(|e| e.into_inner());
        store.retain(|_, p| p.updated.elapsed() < std::time::Duration::from_secs(60));
        let id = self.progress_id(r);
        let Some(p) = store.get(&id) else { return Ok(None) };
        if p.day < r.from || p.day > r.to || day.is_some_and(|d| d != p.day)
            || matches!(&p.cursor, MinuteCursor::Ls { from, .. }
                if Some(*from) != if matches!(r.key.session.as_str(), "daytime" | "all" | "all_with_daytime") { r.from.pred_opt() } else { Some(r.from) })
        {
            return Ok(None);
        }
        let progress = store.remove(&id).expect("cursor held under progress lock");
        drop(store);
        if progress.batch.pending_page.is_some() {
            // The cursor may outlive the request pin. Reacquire if the durable
            // prefix was evicted or damaged since the intervening checkpoint.
            let (cache_root, present) = super::ownership::CACHE_ROOT.with(|(root, _)| {
                // Direct-source keys (US 3m..240m) are written to the v2 directory only.
                let loaded = if super::planning::uses_direct_v2(&r.key) {
                    super::segments::load_v2_window(root, &r.key, r.from, r.to, false)
                } else {
                    super::segments::load_window(root, &r.key, r.from, r.to, false)
                };
                loaded.map(|s| (root.to_owned(), s))
            }).map_err(|error| {
                tracing::warn!(%error, "minute continuation storage read failed");
                Failure::query()
            })?;
            let mut filter = MinuteWindowFilter::new(Some(&cache_root), r);
            if present.is_none_or(|s| !s.missing.is_empty() || progress.batch.bars.keys().any(|&ts| {
                filter.admits(ts) && s.saved.bars.binary_search_by_key(&ts, |bar| bar.ts).is_err()
            })) {
                return Ok(None);
            }
        }
        Ok(Some(progress))
    }
    fn keep_progress(&self, r: &Request, day: NaiveDate, batch: &Batch, cursor: MinuteCursor) {
        if batch.bars.is_empty() && batch.absences.is_empty() { return; }
        let mut batch = batch.clone();
        if matches!(cursor, MinuteCursor::Kis { .. }) {
            // KIS labels the active source minute by its start. Its OHLCV can
            // legitimately change before the next head recheck. Retain only
            // rows already closed at this request's as-of; re-read the forming
            // tail instead of treating its evolution as a closed-anchor conflict.
            let closed_before = r.as_of.timestamp().div_euclid(60) * 60;
            batch.bars.retain(|ts, _| *ts < closed_before && bar_date(&r.key, *ts).is_ok_and(|d| d == day));
            batch.absences.retain(|ts, _| *ts < closed_before && bar_date(&r.key, *ts).is_ok_and(|d| d == day));
        }
        if batch.bars.is_empty() && batch.absences.is_empty() { return; }
        let mut store = MINUTE_PROGRESS.lock().unwrap_or_else(|e| e.into_inner());
        let id = self.progress_id(r);
        if store.len() >= MAX_FILES && !store.contains_key(&id) {
            if let Some(oldest) = store.iter().min_by_key(|(_, p)| p.updated).map(|(id, _)| id.clone()) {
                store.remove(&oldest);
            }
        }
        store.insert(id, MinuteProgress { day, batch, cursor, updated: std::time::Instant::now() });
    }
}
#[derive(Clone, Debug)]
pub(super) struct Failure {
    pub health: Health,
    pub reason: &'static str,
}

// Distinguish bound consumer expiry from an ordinary provider failure.
// Both preserve rows already received; neither certifies completion.
enum PageFailure {
    Failed(Failure),
    ConsumerExpired,
}
impl From<Failure> for PageFailure {
    fn from(failure: Failure) -> Self { Self::Failed(failure) }
}
const PAGE_DEADLINE_HEADER: &str = "X-MTD-History-Page-Deadline-Ms";
impl Failure {
    pub(super) fn invalid() -> Self {
        Self {
            health: Health::Unverified,
            reason: "provider_response_invalid",
        }
    }
    /// The source table has no row for this coordinate; never guess a lane.
    pub(super) fn unsupported_source() -> Self {
        Self {
            health: Health::Unverified,
            reason: "unsupported_source_coordinate",
        }
    }
    pub(super) fn query() -> Self {
        Self {
            health: Health::QueryFailed,
            reason: "provider_query_failed",
        }
    }

    fn repair_http(status: u16) -> Self {
        Self { health: Health::QueryFailed, reason: match status {
            401 => "minute_repair_unauthorized",
            403 => "minute_repair_forbidden",
            429 => "minute_repair_rate_limited",
            _ => "minute_repair_broker_response_failed",
        } }
    }
}
pub(super) trait Provider: Send {
    fn fetch_tail(
        &mut self, r: &Request, calls: &mut usize, _since: i64,
    ) -> impl Future<Output = std::result::Result<Batch, Failure>> + Send {
        self.fetch(r, calls)
    }
    fn deadline(&self) -> Option<tokio::time::Instant> {
        None
    }
    fn fetch(
        &mut self,
        r: &Request,
        calls: &mut usize,
    ) -> impl Future<Output = std::result::Result<Batch, Failure>> + Send;
}
pub(super) struct BrokerProvider {
    pub http: reqwest::Client,
    pub gateway: String,
    pub coordinator: Option<Client>,
    pub deadline: Option<tokio::time::Instant>,
}
impl Provider for BrokerProvider {
    async fn fetch_tail(&mut self, r: &Request, calls: &mut usize, since: i64) -> std::result::Result<Batch, Failure> {
        // Tail reads are an LS capability. A KR key that somehow reaches this
        // path must take the table's KIS lane, never an LS tail walk.
        match super::planning::resolve_source_spec(&r.key).lane {
            super::planning::SourceLane::Ls => {
                self.ls(r, calls, Some(since), super::revalidation::TAIL_MAX_PAGES as usize).await
            }
            super::planning::SourceLane::Kis => self.kis(r, calls).await,
            super::planning::SourceLane::Unsupported => Err(Failure::unsupported_source()),
        }
    }
    fn deadline(&self) -> Option<tokio::time::Instant> {
        self.deadline
    }
    async fn fetch(
        &mut self,
        r: &Request,
        calls: &mut usize,
    ) -> std::result::Result<Batch, Failure> {
        match super::planning::resolve_source_spec(&r.key).lane {
            super::planning::SourceLane::Kis => self.kis(r, calls).await,
            super::planning::SourceLane::Ls => self.ls(r, calls, None,
                PERIOD_PAGE_LIMIT.try_with(|limit| *limit).unwrap_or(MAX_CALLS)).await,
            super::planning::SourceLane::Unsupported => Err(Failure::unsupported_source()),
        }
    }
}
fn reserve(calls: &mut usize) -> std::result::Result<(), Failure> {
    if *calls >= MAX_CALLS {
        return Err(Failure {
            health: Health::QueryFailed,
            reason: "history_call_budget_exhausted",
        });
    }
    *calls += 1;
    super::display_acquisition::record_call(*calls);
    Ok(())
}
fn text<'a>(r: &'a Value, key: &str) -> &'a str {
    r[key].as_str().unwrap_or("")
}
fn number(r: &Value, key: &str) -> std::result::Result<f64, Failure> {
    r[key]
        .as_f64()
        .or_else(|| r[key].as_str().and_then(|s| s.trim().parse().ok()))
        .filter(|n| n.is_finite())
        .ok_or_else(Failure::invalid)
}
fn date(s: &str) -> std::result::Result<NaiveDate, Failure> {
    NaiveDate::parse_from_str(s, "%Y%m%d").map_err(|_| Failure::invalid())
}
fn local_ts(d: &str, t: &str, zone: chrono_tz::Tz) -> std::result::Result<i64, Failure> {
    let d = NaiveDateTime::parse_from_str(&format!("{d}{t}"), "%Y%m%d%H%M%S")
        .map_err(|_| Failure::invalid())?;
    zone.from_local_datetime(&d)
        .single()
        .map(|d| d.timestamp())
        .ok_or_else(Failure::invalid)
}
pub(super) fn bar_date(key: &Key, ts: i64) -> Result<NaiveDate> {
    let instant = DateTime::from_timestamp(ts, 0).context("invalid bar timestamp")?;
    Ok(if key.chronological_us_minutes() {
        // Desk range bounds are trading dates; evening belongs to the next date.
        NaiveDate::parse_from_str(&crate::us_session::at(ts).trading_date, "%Y-%m-%d")?
    } else if key.timeframe.ends_with('m') {
        instant
            .with_timezone(&if key.market == "kr" {
                chrono_tz::Asia::Seoul
            } else {
                chrono_tz::America::New_York
            })
            .date_naive()
    } else {
        instant.date_naive()
    })
}
fn insert(batch: &mut Batch, c: Candle, key: &Key, received: DateTime<Utc>) -> std::result::Result<(), Failure> {
    let reason = if !valid_bar(&c) {
        Some("invalid_ohlcv")
    } else if batch.bars.get(&c.ts).is_some_and(|old| !super::revalidation::same_anchor(old, &c)) {
        Some("conflicting_duplicate")
    } else {
        None
    };
    if let Some(reason) = reason {
        batch.damaged_rows = true;
        tracing::warn!(market = %key.market, axis = %key.axis, symbol = %key.symbol, timeframe = %key.timeframe, ts = c.ts, reason, "history provider row quarantined");
        return Ok(());
    }
    if let std::collections::btree_map::Entry::Vacant(row) = batch.bars.entry(c.ts) {
        row.insert(c);
        batch.row_received.insert(c.ts, received);
    }
    Ok(())
}

fn insert_page(
    batch: &mut Batch, page: &mut Batch, c: Candle, key: &Key, received: DateTime<Utc>,
) -> std::result::Result<(), Failure> {
    insert(batch, c, key, received)?;
    if batch.bars.get(&c.ts) == Some(&c) {
        // An identical overlap really arrived on this page. A conflicting
        // duplicate was quarantined by insert and never enters the delta.
        page.bars.insert(c.ts, c);
        page.row_received.insert(c.ts, received);
        if batch.pending_page.is_some() {
            batch.row_received.insert(c.ts, received);
        }
    }
    Ok(())
}

fn checkpoint_owned(r: &Request, page: &Batch) -> std::result::Result<(), Failure> {
    super::ownership::CACHE_ROOT.with(|(root, _)| {
        super::display_acquisition::persist_partial(root, r, page).map_err(|error| {
            tracing::warn!(%error, "partial history save failed");
            Failure::query()
        })
    })
}

async fn checkpoint(r: &Request, batch: &mut Batch, calls: usize) -> std::result::Result<(), Failure> {
    let page = batch.pending_page.take();
    let result = if super::display_acquisition::active() {
        super::display_acquisition::checkpoint(r, batch, page.as_deref(), calls).await
    } else {
        page.as_deref().map_or(Ok(()), |page| checkpoint_owned(r, page))
    };
    batch.pending_page = if result.is_ok() { page.map(|_| Box::default()) } else { page };
    result
}

fn end_of_received(r: &Request, batch: &Batch) -> NaiveDate {
    batch.bars.keys().next().and_then(|ts| bar_date(&r.key, *ts).ok()).unwrap_or(r.to)
}

impl BrokerProvider {
    fn page_deadline(&self, r: &Request) -> Option<tokio::time::Instant> {
        super::control::PAGE_END.try_with(|&end| {
            if r.key.chronological_us_minutes() { end - std::time::Duration::from_millis(500) } else { end }
        }).ok().or(self.deadline)
    }

    async fn within_budget<T>(&self, r: &Request, work: impl Future<Output = T>) -> Result<T, ()> {
        #[cfg(test)]
        if let Ok(mut rx) = TEST_BUDGET_EXPIRED.try_with(Clone::clone) {
            if *rx.borrow() {
                return Err(());
            }
            tokio::pin!(work);
            let expired = tokio::select! {
                biased;
                res = &mut work => return Ok(res),
                changed = async { rx.wait_for(|&expired| expired).await.is_ok() } => changed,
            };
            return if expired { Err(()) } else { Ok(work.await) };
        }
        match self.page_deadline(r) {
            Some(end) if tokio::time::Instant::now() >= end => Err(()),
            Some(end) => tokio::time::timeout_at(end, work).await.map_err(|_| ()),
            None => Ok(work.await),
        }
    }

    async fn kis_page(
        &self,
        r: &Request,
        start: NaiveDate,
        end: NaiveDate,
        at: &str,
        calls: &mut usize,
        repair: bool,
        background: bool,
        retry_transient: bool,
    ) -> std::result::Result<Value, PageFailure> {
        reserve(calls)?;
        // The UTC anchor is captured first so conversion cannot extend the
        // monotonic budget. Request timeout covers sending and body collection.
        let wall = Utc::now();
        let now = tokio::time::Instant::now();
        let cap = std::time::Duration::from_secs(if r.key.timeframe == "D" { 18 } else { 15 });
        let deadline = self.page_deadline(r);
        let consumer_limited = deadline.is_some_and(|end| end <= now + cap);
        let page_end = deadline.map_or(now + cap, |end| end.min(now + cap));
        let remaining = page_end.saturating_duration_since(now);
        if remaining.is_zero() {
            return Err(PageFailure::ConsumerExpired);
        }
        let deadline_ms = wall.timestamp_millis() + remaining.as_millis() as i64;
        let local_failure = |error: reqwest::Error, failure: Failure| {
            // reqwest's timer may resolve before the outer timeout in the same
            // poll. Preserve the same consumer cutoff for send AND body reads.
            if consumer_limited && error.is_timeout() && tokio::time::Instant::now() >= page_end {
                PageFailure::ConsumerExpired
            } else {
                PageFailure::Failed(failure)
            }
        };
        let work = async {
            for attempt in 0..=1u8 {
                if attempt > 0 {
                    reserve(calls)?;
                    tokio::time::sleep(std::time::Duration::from_millis(100)).await;
                }
                let request = self
                    .http
                    .get(format!(
                        "{}/internal/candle-ingestion/history-cache/{}",
                        self.gateway.trim_end_matches('/'),
                        r.key.symbol
                    ))
                    .query(&[
                        ("axis", r.key.axis.as_str()),
                        (
                            "period",
                            super::planning::resolve_source_spec(&r.key).source_timeframe,
                        ),
                        ("from", &start.format("%Y%m%d").to_string()),
                        ("to", &end.format("%Y%m%d").to_string()),
                        ("time", at),
                        ("adjusted", if r.key.adjusted { "true" } else { "false" }),
                    ])
                    .header(PAGE_DEADLINE_HEADER, deadline_ms.to_string())
                    .timeout(remaining);
                // Only the after-hours U9 1m display read is background work. The
                // gateway uses this to keep foreground chart/repair leasing ahead
                // of it; absent header means foreground (rolling-upgrade safe).
                let request = if background {
                    request.header("X-MTD-History-Class", "background")
                } else {
                    request
                };
                let request=if let Ok(c)=super::control::CURRENT.try_with(Clone::clone) {request.query(&c)} else {request};
                let response=request.send().await.map_err(|error| local_failure(error, Failure::query()))?;
                let bound_expiry = (consumer_limited
                    || (r.key.timeframe.ends_with('m') && deadline.is_some()))
                    && response.status() == reqwest::StatusCode::REQUEST_TIMEOUT
                    && response.headers().get(PAGE_DEADLINE_HEADER)
                        .and_then(|v| v.to_str().ok()).and_then(|v| v.parse::<i64>().ok()) == Some(deadline_ms);
                if bound_expiry {
                    let value: Value = if super::display_acquisition::active() { super::display_acquisition::json(response).await? } else { response.json().await.map_err(|error| local_failure(error, Failure::invalid()))? };
                    // Public error middleware translates messages. The machine code
                    // survives it; accept the old message during a rolling upgrade.
                    if (value["code"] == "history_page_expired" || value["message"] == "history_page_expired")
                        && Utc::now().timestamp_millis() >= deadline_ms - 250 {
                        return Err(PageFailure::ConsumerExpired);
                    }
                    return Err(Failure::query().into());
                }
                if !response.status().is_success() {
                    if retry_transient && attempt == 0 && response.status() == reqwest::StatusCode::SERVICE_UNAVAILABLE {
                        continue;
                    }
                    return Err(if repair { Failure::repair_http(response.status().as_u16()) } else { Failure::query() }.into());
                }
                let value: Value = if super::display_acquisition::active() { super::display_acquisition::json(response).await? } else { response.json().await.map_err(|error| local_failure(error, Failure::invalid()))? };
                if value["rt_cd"] != "0" {
                    return Err(Failure::query().into());
                }
                return Ok(value);
            }
            Err(Failure::query().into())
        };
        match tokio::time::timeout_at(page_end, work).await {
            Ok(result) => result,
            Err(_) if consumer_limited => Err(PageFailure::ConsumerExpired),
            Err(_) => Err(Failure::query().into()),
        }
    }
    /// One KRX stock trading date, only rows with `win.0 <= time < win.1` (HHMMSS).
    /// Pages walk backwards from the window end and stop at the window start, so a
    /// 15:30-20:00 read needs a few pages instead of the whole 09:00-20:00 day.
    /// Display use only: the result is never stored and certifies no continuity.
    pub(super) async fn kis_window(
        &self,
        r: &Request,
        day: NaiveDate,
        win: (&str, &str),
        calls: &mut usize,
        max_pages: usize,
        retry_transient: bool,
    ) -> std::result::Result<(BTreeMap<i64, Candle>, bool, usize), Failure> {
        let (batch, covered, unparsed) = self.kis_window_received(r, day, win, calls, false, true, max_pages, retry_transient).await?;
        Ok((batch.bars, covered, unparsed))
    }

    async fn kis_window_received(
        &self, r: &Request, day: NaiveDate, win: (&str, &str), calls: &mut usize, repair: bool,
        background: bool, max_pages: usize, retry_transient: bool,
    ) -> std::result::Result<(Batch, bool, usize), Failure> {
        // (rows, covered, unparsed). covered is the walk's own coverage proof: a
        // successful page reached a row at or before the window start (or a previous
        // day's row). unparsed counts non-blank rows whose date or time could not be
        // read and in-window rows whose prices could not be read; they are reported,
        // never silently dropped, and the parsed rows are kept.
        let zone = chrono_tz::Asia::Seoul;
        let day_text = day.format("%Y%m%d").to_string();
        let (lo, hi) = (local_ts(&day_text, win.0, zone)?, local_ts(&day_text, win.1, zone)?);
        let expired = Failure { health: Health::QueryFailed, reason: "history_consumer_expired" };
        let mut batch = Batch::default();
        let mut at = win.1.to_string();
        let mut unparsed = 0;
        let mut pages = 0usize;
        let covered = loop {
            if self.page_deadline(r).is_some_and(|end| tokio::time::Instant::now() >= end) {
                return Err(expired);
            }
            let payload = match self.within_budget(r, self.kis_page(r, day, day, &at, calls, repair, background, retry_transient)).await {
                Ok(Ok(payload)) => payload,
                Ok(Err(PageFailure::Failed(failure))) => return Err(failure),
                Ok(Err(PageFailure::ConsumerExpired)) | Err(_) => return Err(expired),
            };
            pages += 1;
            let received = Utc::now();
            let rows = payload["output2"].as_array().ok_or_else(Failure::invalid)?;
            let mut oldest: Option<i64> = None;
            let mut before_day = false;
            for row in rows {
                // A row whose every field is blank is the provider's padding, not data.
                // Any other row whose date or time cannot be read is damaged: its place
                // is unknown, so it is counted (the window cannot be verified), never
                // guessed into a position and never silently skipped.
                let blank = row.as_object().is_some_and(|o| o.values().all(|v| v.is_null() || v.as_str().is_some_and(|s| s.trim().is_empty())));
                let Ok(d) = date(text(row, "stck_bsop_date")) else {
                    if !blank { unparsed += 1; }
                    continue;
                };
                if d < day {
                    before_day = true;
                    continue;
                }
                if d > day {
                    continue;
                }
                let Ok(ts) = local_ts(&day_text, text(row, "stck_cntg_hour"), zone) else {
                    unparsed += 1;
                    continue;
                };
                oldest = Some(oldest.map_or(ts, |old: i64| old.min(ts)));
                if ts < lo || ts >= hi {
                    continue;
                }
                let parsed = (|| -> std::result::Result<Candle, Failure> {
                    Ok(Candle::new(ts, number(row, "stck_oprc")?, number(row, "stck_hgpr")?,
                        number(row, "stck_lwpr")?, number(row, "stck_prpr")?, number(row, "cntg_vol")?))
                })();
                match parsed {
                    Ok(candle) if valid_bar(&candle) => {
                        if repair {
                            if batch.bars.get(&ts).is_some_and(|prior| *prior != candle) { unparsed += 1; }
                            insert(&mut batch, candle, &r.key, received)?;
                        } else {
                            batch.bars.insert(ts, candle);
                        }
                    }
                    _ => unparsed += 1,
                }
            }
            let Some(oldest) = oldest else { break before_day };
            if rows.is_empty() || before_day || oldest <= lo {
                break before_day || oldest <= lo;
            }
            let next = DateTime::from_timestamp(oldest - 1, 0)
                .ok_or_else(Failure::invalid)?
                .with_timezone(&zone)
                .format("%H%M%S")
                .to_string();
            if next >= at {
                return Err(Failure::invalid());
            }
            if pages >= max_pages {
                return Err(Failure { health: Health::QueryFailed, reason: "history_call_budget_exhausted" });
            }
            at = next;
        };
        Ok((batch, covered, unparsed))
    }

    pub(super) async fn repair_minutes(&self, request: &Request, from: i64, until: i64) -> std::result::Result<Batch, Failure> {
        let mut calls = 0;
        let mut batch = match super::planning::resolve_source_spec(&request.key).lane {
            super::planning::SourceLane::Kis => {
                let local = |ts| DateTime::from_timestamp(ts, 0).map(|value| value.with_timezone(&chrono_tz::Asia::Seoul));
                let (from, until) = (local(from).ok_or_else(Failure::invalid)?, local(until).ok_or_else(Failure::invalid)?);
                if from.date_naive() != until.date_naive() { return Err(Failure::invalid()); }
                let (rows, covered, damaged) = self.kis_window_received(request, from.date_naive(),
                    (&from.format("%H%M%S").to_string(), &until.format("%H%M%S").to_string()), &mut calls, true, false, MAX_CALLS, false).await?;
                if !covered || damaged != 0 { return Err(Failure { health: Health::Unverified, reason: "minute_repair_window_unverified" }); }
                rows
            }
            super::planning::SourceLane::Ls => {
                let batch = self.ls_received(request, &mut calls, Some(from), MAX_CALLS, true).await?;
                if let Some(failure) = batch.failure { return Err(failure); }
                if batch.pending_before.is_some() || batch.damaged_rows
                    || batch.bars.first_key_value().is_none_or(|(ts, _)| *ts > from)
                    || batch.observation.as_ref().is_none_or(|obs| obs.truncated || obs.parse_errors != 0)
                {
                    return Err(Failure { health: Health::Unverified, reason: "minute_repair_window_unverified" });
                }
                batch
            }
            super::planning::SourceLane::Unsupported => return Err(Failure::unsupported_source()),
        };
        batch.bars.retain(|ts, _| (from..until).contains(ts));
        batch.row_received.retain(|ts, _| batch.bars.contains_key(ts));
        batch.observation = None;
        Ok(batch)
    }
    async fn kis(&self, r: &Request, calls: &mut usize) -> std::result::Result<Batch, Failure> {
        let mut batch = native_read(r);
        let result = async {
        let minute = r.key.timeframe.ends_with('m');
        let index = r.key.index();
        let stock_daily = !index && r.key.timeframe == "D";
        let overlap = MINUTE_OVERLAP.try_with(|limit| *limit).ok();
        let overlap_reached = |end, batch: &Batch| overlap.is_some_and(|(from, floor)| end < from
            && batch.bars.first_key_value().is_some_and(|(ts, _)| *ts <= floor));
        let mut end = r.to;
        loop {
            let start = if minute {
                end
            } else if stock_daily {
                // KIS returns at most 100 stock D rows. Walk from the oldest
                // supplied date below instead of underfilling 90-calendar-day
                // pages. Keep the gateway's existing 7300-day page bound.
                r.from.max(end - chrono::Duration::days(7300))
            } else {
                r.from.max(
                    end - chrono::Duration::days(match r.key.timeframe.as_str() {
                        "D" => 89,
                        "W" => 364,
                        "M" => 1459,
                        _ => 7300,
                    }),
                )
            };
            // KIS W/M/Y labels can precede a mid-period FROM (including index
            // weeks labelled Monday). Request the preceding whole period,
            // whole period; normalize/response filtering retain the original
            // window and all overlap/continuity checks. Keep the page limit.
            let period = matches!(r.key.timeframe.as_str(), "W" | "M" | "Y");
            let supply_start = if period {
                let tf = crate::candle_expectations::Timeframe::parse(&r.key.timeframe)
                    .map_err(|_| Failure::invalid())?;
                let first = tf.bounds(start).map_err(|_| Failure::invalid())?.0;
                let previous = first.pred_opt().ok_or_else(Failure::invalid)?;
                tf.bounds(previous).map_err(|_| Failure::invalid())?.0
                    .max(end - chrono::Duration::days(7300))
            } else {
                start
            };
            let mut oldest_period = None;
            let mut at = "235959".to_string();
            // Raw oldest row of the previous page: KIS repeats exactly this row.
            let mut boundary: Option<serde_json::Value> = None;
            let mut recheck = None;
            let mut recheck_anchors = Vec::new();
            if minute && !index {
                if let Some(progress) = self.take_progress(r, Some(end))? {
                    recheck_anchors = progress_anchors(&progress.batch);
                    batch.bars.extend(progress.batch.bars);
                    batch.row_received.extend(progress.batch.row_received);
                    batch.absences.extend(progress.batch.absences);
                    batch.received_at = batch.received_at.into_iter().chain(progress.batch.received_at).min();
                    batch.rights_changed |= progress.batch.rights_changed;
                    // Re-read the newest page before continuing the cursor.
                    // insert() rejects changed overlapping OHLCV and the taken
                    // progress is then gone, so the next request starts fresh.
                    recheck = Some(progress.cursor);
                }
            }
            loop {
                if (minute && !index && *calls >= MAX_CALLS)
                    || self.page_deadline(r).is_some_and(|end| tokio::time::Instant::now() >= end)
                {
                    if minute && !index {
                        if let Some(page) = batch.pending_page.as_mut() {
                            checkpoint_owned(r, page)?;
                            **page = Batch::default();
                        }
                        self.keep_progress(r, end, &batch, recheck.take().unwrap_or_else(||
                            MinuteCursor::Kis { at: at.clone(), boundary: boundary.clone() }));
                    }
                    batch.pending_before = Some(end);
                    batch.failure = Some(Failure { health: Health::QueryFailed, reason: if *calls >= MAX_CALLS { "history_call_budget_exhausted" } else { "history_consumer_expired" } });
                    return Ok(());
                }
                checkpoint(r, &mut batch, *calls).await?;
                let payload = match self
                    .within_budget(r, self.kis_page(r, supply_start, end, &at, calls, false, false, false))
                    .await
                {
                    Ok(Ok(payload)) => payload,
                    Ok(Err(PageFailure::Failed(failure))) => return Err(failure),
                    Err(_) | Ok(Err(PageFailure::ConsumerExpired)) => {
                        if minute && !index {
                            self.keep_progress(r, end, &batch, recheck.take().unwrap_or_else(||
                                MinuteCursor::Kis { at: at.clone(), boundary: boundary.clone() }));
                        }
                        batch.pending_before = Some(end);
                        batch.failure = Some(Failure { health: Health::QueryFailed, reason: "history_consumer_expired" });
                    return Ok(());
                    }
                };
                // Tests that scope `TEST_CANDLE_NOW` read the receipt on that same clock.
                #[cfg(test)]
                let received = crate::watch_bot::test_candle_clock();
                #[cfg(not(test))]
                let received = Utc::now();
                batch.received_at = Some(batch.received_at.map_or(received, |old| old.min(received)));
                let rows = payload["output2"].as_array().ok_or_else(Failure::invalid)?;
                if super::display_acquisition::active() {
                    super::display_acquisition::check_page(serde_json::to_vec(&payload).map_err(|_| Failure::invalid())?.len(), rows.len(), *calls)?;
                }
                let mut page = Batch { received_at: Some(received), ..Default::default() };
                let rows_before = batch.bars.len() + batch.absences.len();
                let mut oldest: Option<(NaiveDate, String)> = None;
                let mut oldest_row = None;
                let mut supplied = std::collections::BTreeSet::new();
                for (i, row) in rows.iter().enumerate() {
                    let Ok(d) = date(text(row, "stck_bsop_date")) else {
                        tracing::warn!(market = %r.key.market, axis = %r.key.axis, symbol = %r.key.symbol, date = text(row, "stck_bsop_date"), reason = "invalid_date", "history provider row quarantined");
                        continue;
                    };
                    oldest_period = Some(oldest_period.map_or(d, |old: NaiveDate| old.min(d)));
                    let t = text(row, "stck_cntg_hour");
                    let ts = if minute {
                        match local_ts(&d.format("%Y%m%d").to_string(), t, chrono_tz::Asia::Seoul) {
                            Ok(ts) => ts,
                            Err(_) => {
                                tracing::warn!(market = %r.key.market, axis = %r.key.axis, symbol = %r.key.symbol, date = %d, time = t, reason = "invalid_time", "history provider row quarantined");
                                continue;
                            }
                        }
                    } else {
                        d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp()
                    };
                    let (o, h, l, c, v) = if index {
                        (
                            "bstp_nmix_oprc",
                            "bstp_nmix_hgpr",
                            "bstp_nmix_lwpr",
                            "bstp_nmix_prpr",
                            if minute { "cntg_vol" } else { "acml_vol" },
                        )
                    } else {
                        (
                            "stck_oprc",
                            "stck_hgpr",
                            "stck_lwpr",
                            if minute { "stck_prpr" } else { "stck_clpr" },
                            if minute { "cntg_vol" } else { "acml_vol" },
                        )
                    };
                    supplied.insert(ts);
                    let parsed = (|| -> std::result::Result<Candle, Failure> {
                        Ok(Candle::new(ts, number(row, o)?, number(row, h)?, number(row, l)?,
                            number(row, c)?, number(row, v)?))
                    })();
                    match parsed {
                        Ok(c) => insert_page(&mut batch, &mut page, c, &r.key, received)?,
                        Err(_) => tracing::warn!(market = %r.key.market, axis = %r.key.axis, symbol = %r.key.symbol, ts, reason = "invalid_number", "history provider row quarantined"),
                    }
                    let flag = text(row, "flng_cls_code");
                    page.rights_changed |= !flag.is_empty() && flag.bytes().any(|b| b != b'0');
                    let candidate = (d, t.to_string());
                    if oldest.as_ref().is_none_or(|old| candidate < *old) {
                        oldest = Some(candidate);
                        oldest_row = Some(i);
                    }
                }
                batch.rights_changed |= page.rights_changed;
                if let Some(pending) = batch.pending_page.as_mut() { **pending = page; }
                if let Some(MinuteCursor::Kis { at: cursor, boundary: previous }) = recheck.take() {
                    if recheck_anchors.iter().any(|ts| !supplied.contains(ts)) {
                        return Err(Failure::invalid());
                    }
                    at = cursor;
                    boundary = previous;
                    if !overlap_reached(end, &batch) {
                        continue;
                    }
                }
                if overlap_reached(end, &batch) {
                    // A prefix used for overlap is not a completed minute day.
                    return Ok(());
                }
                // The official index minute endpoint has no date/time cursor.
                // Its returned dates are retained as supplied; older unsupported
                // dates stay provider_not_provided instead of invented bars.
                if !minute || index || rows.is_empty() {
                    break;
                }
                let Some((d, t)) = oldest else {
                    break;
                };
                if d < end {
                    break;
                }
                // KIS includes the row at cursor+1s on every page (observed
                // 2026-11-05: 14:36:59 -> 14:37:00 first row). Once the day's
                // earliest row is reached, the next page is only that overlap
                // row: Samsung 08:59:59 -> 09:00:00, Coway 08:17:59 -> its
                // first trade 08:18:00. End the day only on exactly that shape:
                // one row, at cursor+1s, field-identical to the previous page's
                // oldest row. Repeated full pages or other repeated rows keep
                // failing below as a non-advancing cursor.
                let seconds = |hms: &str| chrono::NaiveTime::parse_from_str(hms, "%H%M%S")
                    .map(|t| chrono::Timelike::num_seconds_from_midnight(&t));
                if d == end && rows.len() == 1
                    && batch.bars.len() + batch.absences.len() == rows_before
                    && boundary.as_ref() == Some(&rows[0])
                    && matches!((seconds(&t), seconds(&at)), (Ok(row), Ok(cursor)) if row == cursor + 1)
                {
                    break;
                }
                let ts = local_ts(&d.format("%Y%m%d").to_string(), &t, chrono_tz::Asia::Seoul)? - 1;
                let next = DateTime::from_timestamp(ts, 0)
                    .ok_or_else(Failure::invalid)?
                    .with_timezone(&chrono_tz::Asia::Seoul);
                if next.date_naive() != end {
                    break;
                }
                let next = next.format("%H%M%S").to_string();
                if next >= at {
                    return Err(Failure::invalid());
                }
                boundary = oldest_row.map(|i| rows[i].clone());
                at = next;
            }
            if minute && !index {
                batch.completed_minute_days.insert(end);
            }
            if index && minute {
                break;
            }
            // Index D also caps output at 50 rows: a 90-calendar-day window
            // can contain more. Advance from the oldest supplied date so the
            // older rows of that window are not skipped. W/M/Y stay separate.
            if stock_daily || (index && r.key.timeframe == "D") {
                let Some(oldest) = oldest_period else {
                    // This whole requested page was empty, not a missing
                    // arbitrary 90-day slice. Continue only if page-bounded.
                    if start == r.from { break; }
                    end = start.pred_opt().ok_or_else(Failure::invalid)?;
                    continue;
                };
                if oldest <= r.from { break; }
                let next = oldest.pred_opt().ok_or_else(Failure::invalid)?;
                if next >= end { return Err(Failure::invalid()); }
                end = next;
            } else if let (true, Some(oldest_period)) = (period, oldest_period) {
                let tf = crate::candle_expectations::Timeframe::parse(&r.key.timeframe)
                    .map_err(|_| Failure::invalid())?;
                let oldest = tf.bounds(oldest_period).map_err(|_| Failure::invalid())?.0;
                if oldest <= tf.bounds(r.from).map_err(|_| Failure::invalid())?.0 { break; }
                let next = oldest.pred_opt().ok_or_else(Failure::invalid)?;
                if next >= end { return Err(Failure::invalid()); }
                end = next;
            } else {
                if start == r.from { break; }
                end = start.pred_opt().ok_or_else(Failure::invalid)?;
                if overlap_reached(end, &batch) {
                    break;
                }
            }
        }
        Ok(())
        }.await;
        if let Err(failure) = result {
            batch.pending_before = Some(end_of_received(r, &batch));
            batch.failure = Some(failure);
        }
        Ok(batch)
    }
    pub(super) async fn ls(&self, r: &Request, calls: &mut usize, tail_since: Option<i64>, page_limit: usize) -> std::result::Result<Batch, Failure> {
        self.ls_received(r, calls, tail_since, page_limit, false).await
    }

    async fn ls_received(&self, r: &Request, calls: &mut usize, tail_since: Option<i64>, page_limit: usize, repair: bool) -> std::result::Result<Batch, Failure> {
        let mut batch = if tail_since.is_none() && !repair { native_read(r) } else { Batch::default() };
        let result = async {
        let coordinator_failure = || if repair { Failure { health: Health::QueryFailed, reason: "minute_repair_coordinator_unavailable" }} else { Failure::query() };
        let coordinator = self.coordinator.as_ref().ok_or_else(coordinator_failure)?;
        let minute = r.key.timeframe.ends_with('m');
        let source_start = if minute && matches!(r.key.session.as_str(), "daytime" | "all" | "all_with_daytime") {
            r.from.pred_opt().ok_or_else(Failure::invalid)?
        } else {
            r.from
        };
        let tr = if r.key.index() {
            "t3518"
        } else if minute {
            "g3203"
        } else {
            "g3204"
        };
        let n = if tr == "g3203" {
            crate::candle_time::minute_ncnt(&r.key.timeframe).ok_or_else(Failure::invalid)?
        } else if minute { 1 } else { 0 };
        let exchange = crate::ls_overseas_chart::params::normalize_exchcd(Some(&r.key.axis));
        if !r.key.index() {
            batch.observation = Some(crate::ls_rest::OverseasChartFetch {
                tr: tr.into(), request_generation: crate::us_chart_observation::next_generation(),
                first_page_requested_at: Some(observation_now_ts(&r.key.symbol)),
                requested_start_date: source_start.format("%Y%m%d").to_string(), ..Default::default()
            });
        }
        let (mut cts_date, mut cts_tail, mut continuation_key) =
            (String::new(), String::new(), String::new());
        let (mut wire_from, mut wire_to) = (source_start, r.to);
        let mut recheck = None;
        let mut recheck_anchors = Vec::new();
        if minute && !r.key.index() && tail_since.is_none() {
            if let Some(progress) = self.take_progress(r, None)? {
                if let MinuteCursor::Ls { from, to, .. } = &progress.cursor {
                    wire_from = *from;
                    wire_to = *to;
                }
                batch = progress.batch;
                recheck_anchors = progress_anchors(&batch);
                recheck = Some(progress.cursor);
            }
        }
        let initial_calls = *calls;
        let mut index_months = Vec::new();
        let mut index_month_keys = std::collections::BTreeSet::new();
        loop {
            checkpoint(r, &mut batch, *calls).await?;
            reserve(calls)?;
            let mut block = json!({"delaygb":"R", "keysymbol":format!("{exchange}{}",r.key.symbol), "exchcd":exchange,
                "symbol":r.key.symbol, "qrycnt":500, "comp_yn":"N", "sdate":wire_from.format("%Y%m%d").to_string(),
                "edate":wire_to.format("%Y%m%d").to_string(), "cts_date":cts_date});
            if minute {
                block["ncnt"] = json!(n);
                block["cts_time"] = json!(cts_tail);
            } else {
                block["gubun"] = json!(crate::ls_rest::ls_period_gubun(&r.key.timeframe));
                block["sujung"] = json!(if r.key.adjusted { "Y" } else { "N" });
                block["cts_info"] = json!(cts_tail);
            }
            if tr == "t3518" {
                let (jgbn, nmin) = crate::ls_rest::ls_overseas_index_query(
                    super::planning::resolve_source_spec(&r.key).source_timeframe,
                )
                .ok_or_else(Failure::invalid)?;
                block = json!({"kind":"S", "symbol":r.key.symbol,"cnt":500,"jgbn":jgbn,"nmin":nmin,"cts_date":cts_date,"cts_time":cts_tail});
            }
            let body = json!({format!("{tr}InBlock"):block});
            let work = format!(
                "history-cache:{}",
                r.key.file_id().map_err(|_| Failure::invalid())?
            );
            let send = async {
                coordinator.execute(ExecuteInput {
                tr,
                lane: LS_CALL_LANE.try_with(|l| *l).ok().flatten().unwrap_or(LS_LANE),
                cursor: &cts_date,
                work_unit: &work,
                body: &body,
                continuation: Continuation::new(&continuation_key, !cts_date.is_empty()),
                execution_window: None,
                max_physical_attempts: Some(1),
                }).await.map_err(|e| if e.to_string().contains("display_acquisition_capacity") { super::display_acquisition::capacity() } else { coordinator_failure() })
            };
            let wire = self
                .within_budget(r, async {
                    if tr == "g3204" {
                        crate::ls_coordinator::us_equity_period_scope(send).await
                    } else {
                        send.await
                    }
                })
                .await;
            let wire = match wire {
                Ok(result) => result?,
                Err(_) if tail_since.is_some() => return Err(Failure { health: Health::QueryFailed, reason: "tail_timeout" }),
                Err(_) => {
                    let before = batch
                        .bars
                        .keys()
                        .next()
                        .and_then(|ts| bar_date(&r.key, *ts).ok())
                        .unwrap_or(r.to);
                    if minute && !r.key.index() {
                        self.keep_progress(r, before, &batch, recheck.take().unwrap_or_else(||
                            MinuteCursor::Ls { date: cts_date.clone(), tail: cts_tail.clone(),
                                key: continuation_key.clone(), from: wire_from, to: wire_to }));
                    }
                    batch.pending_before = Some(before);
                    batch.failure = Some(Failure { health: Health::QueryFailed, reason: "history_consumer_expired" });
                    return Ok(());
                }
            };
            let failure_detail = |payload: &Value| {
                let code: String = text(payload, "rsp_cd").chars()
                    .filter(|c| c.is_ascii_alphanumeric()).take(24).collect();
                format!("provider_query_failed: {tr}/{} HTTP {} {code}", r.key.timeframe, wire.status)
            };
            if !(200..300).contains(&wire.status) || wire.outcome_unknown {
                let payload = serde_json::from_str(&wire.raw_payload).unwrap_or(Value::Null);
                if let Some(observation) = batch.observation.as_mut() {
                    observation.failure_reason = Some(failure_detail(&payload));
                }
                return Err(if repair { Failure::repair_http(wire.status) } else { Failure::query() });
            }
            let page_at = Utc::now();
            super::display_acquisition::check_page(wire.raw_payload.len(), 0, *calls)?;
            let payload: Value =
                serde_json::from_str(&wire.raw_payload).map_err(|_| Failure::invalid())?;
            // LS's documented no-data result is an empty completed query,
            // not a transport failure. It never establishes verified no-trade.
            // t3518 also reports unavailable series (e.g. SPX/DJI minutes) as
            // rsp_cd=00000 + "자료가 존재하지 않습니다." without OutBlock1.
            let t3518_no_data = tr == "t3518"
                && payload
                    .get("rsp_cd")
                    .and_then(Value::as_str)
                    .map(str::trim)
                    .is_some_and(|s| matches!(s, "00000" | "0000" | "00001" | "00136" | "00200"))
                && payload
                    .get("rsp_msg")
                    .and_then(Value::as_str)
                    .map(str::trim)
                    == Some("자료가 존재하지 않습니다.");
            if payload["rsp_cd"] == "IGW40011" || t3518_no_data {
                let out1 = &payload[format!("{tr}OutBlock1")];
                if !out1.is_null() && !out1.as_array().is_some_and(Vec::is_empty) {
                    return Err(Failure::invalid());
                }
                if let Some(observation) = batch.observation.as_mut() {
                    observation.end_signal = Some(crate::ls_rest::EndSignal::NoData);
                }
                break;
            }
            if payload
                .get("rsp_cd")
                .and_then(Value::as_str)
                .is_some_and(|s| !matches!(s, "00000" | "0000" | "00001" | "00136" | "00200"))
            {
                if let Some(observation) = batch.observation.as_mut() {
                    observation.failure_reason = Some(failure_detail(&payload));
                }
                return Err(Failure::query());
            }
            let rows = payload[format!("{tr}OutBlock1")]
                .as_array()
                .ok_or_else(Failure::invalid)?;
            super::display_acquisition::check_page(wire.raw_payload.len(), rows.len(), *calls)?;
            let mut page = Batch { received_at: Some(page_at), ..Default::default() };
            batch.received_at.get_or_insert(page_at);
            let mut supplied = std::collections::BTreeSet::new();
            let mut tail_reached = false;
            let fields: &[&str] = if tr == "t3518" {
                &["open", "high", "low", "price", "volume"]
            } else {
                &["open", "high", "low", "close", if minute { "exevol" } else { "volume" }]
            };
            let valid_rows: Vec<Value> = rows.iter().filter(|row| {
                let raw_time = text(row, if tr == "t3518" { "time" } else { "loctime" });
                let time = if tr == "t3518" {
                    raw_time.get(..6).unwrap_or(raw_time)
                } else {
                    raw_time
                };
                let valid = fields.iter().all(|field| number(row, field).is_ok())
                    && date(text(row, "date")).is_ok()
                    && (!minute || local_ts(text(row, "date"), time, chrono_tz::America::New_York).is_ok());
                if !valid {
                    tracing::warn!(market = %r.key.market, axis = %r.key.axis, symbol = %r.key.symbol, date = text(row, "date"), time = raw_time, reason = "invalid_fields", "history provider row quarantined");
                }
                valid
            }).cloned().collect();
            if valid_rows.len() != rows.len() { batch.damaged_rows = true; }
            let mut parse_payload = payload.clone();
            parse_payload[format!("{tr}OutBlock1")] = Value::Array(valid_rows.clone());
            if tr == "t3518" {
                // Duplicate source month keys remain an actual year-computation error.
                for row in &valid_rows {
                    if r.key.timeframe == "M"
                        && !index_month_keys.insert(date(text(row, "date"))?.format("%Y%m").to_string())
                    {
                        return Err(Failure { health: Health::Unverified, reason: "YEAR_MONTHS_DUPLICATE" });
                    }
                }
                let parsed = crate::ls_rest::parse_t3518_candles(&parse_payload, &r.key.timeframe);
                for c in parsed {
                    if r.key.timeframe == "M" && valid_bar(&c) {
                        index_months.push(c);
                    }
                    insert_page(&mut batch, &mut page, c, &r.key, page_at)?;
                }
            } else {
                let mut parsed = if minute {
                    crate::ls_rest::parse_g3203_candles(&parse_payload)
                } else {
                    crate::ls_rest::parse_g3204_candles(&parse_payload)
                };
                if parsed.len() != valid_rows.len() { batch.damaged_rows = true; }
                let parsed_count = parsed.len();
                parsed.retain(|c| {
                    let valid = valid_bar(&Candle::new(c.ts, c.open, c.high, c.low, c.close, c.volume));
                    if !valid {
                        tracing::warn!(market = %r.key.market, axis = %r.key.axis, symbol = %r.key.symbol, ts = c.ts, reason = "invalid_ohlcv", "history provider row quarantined");
                    }
                    valid
                });
                if parsed.len() != parsed_count { batch.damaged_rows = true; }
                if minute {
                    crate::ls_rest::relabel_minute_bars_to_interval_start(&mut parsed, n);
                }
                // Cursor progress follows the source page, including rows
                // outside the chronological session. Overlap still needs
                // actual eligible anchors in the published batch.
                tail_reached = tail_since.is_some_and(|since| parsed.iter().any(|c| c.ts <= since));
                let parse_errors = rows.len().saturating_sub(parsed.len());
                let empty_page = parsed.is_empty();
                if r.key.chronological_us_minutes() {
                    parsed.retain(|c| r.key.admits_chronological_minute_bar(c.ts, n));
                }
                if let Some(observation) = batch.observation.as_mut() {
                    // Rechecked head rows validate saved anchors; their new values
                    // must not extend the older acquisition's authority boundary.
                    if recheck.is_none() {
                        if minute && n > 1 {
                            observation.parse_errors += parse_errors;
                        }
                        observation.genuine_empty = (observation.pages == 0 || observation.genuine_empty) && empty_page;
                        observation.absorb_header(&payload, &format!("{tr}OutBlock"));
                        observation.pages += 1;
                        let mut prefix = std::mem::replace(&mut observation.candles, parsed.clone());
                        page.observation = Some(observation.clone());
                        prefix.append(&mut observation.candles);
                        observation.candles = prefix;
                    }
                }
                for c in parsed {
                    let ts = if minute {
                        c.ts
                    } else {
                        date(&c.local_date)?
                            .and_hms_opt(0, 0, 0)
                            .unwrap()
                            .and_utc()
                            .timestamp()
                    };
                    supplied.insert(ts);
                    insert_page(
                        &mut batch, &mut page,
                        Candle::new(ts, c.open, c.high, c.low, c.close, c.volume),
                        &r.key,
                        page_at,
                    )?;
                }
            }
            if let Some(pending) = batch.pending_page.as_mut() { **pending = page; }
            if let Some(MinuteCursor::Ls { date, tail, key, .. }) = recheck.take() {
                if recheck_anchors.iter().any(|ts| !supplied.contains(ts)) {
                    return Err(Failure::invalid());
                }
                cts_date = date;
                cts_tail = tail;
                continuation_key = key;
                continue;
            }
            let meta = &payload[format!("{tr}OutBlock")];
            if !meta.is_object() && wire.headers.get("tr_cont").map(String::as_str) != Some("N") {
                return Err(Failure::invalid());
            }
            let next_date = text(meta, "cts_date");
            let next_tail = text(
                meta,
                if tr == "g3204" {
                    "cts_info"
                } else {
                    "cts_time"
                },
            );
            let end_signal = wire
                .headers
                .get("tr_cont")
                .map(String::as_str)
                .unwrap_or("");
            if end_signal == "N" || rows.is_empty() || crate::ls_rest::cursor_is_sentinel(next_date)
            {
                if let Some(observation) = batch.observation.as_mut() {
                    observation.end_signal = Some(if end_signal == "N" { crate::ls_rest::EndSignal::TrContN }
                        else if rows.is_empty() { crate::ls_rest::EndSignal::NoData }
                        else { crate::ls_rest::EndSignal::CursorSentinel });
                }
                break;
            }
            if next_date == cts_date && next_tail == cts_tail {
                return Err(Failure::invalid());
            }
            if let Some(observation) = batch.observation.as_mut() {
                if tail_reached {
                    observation.reached_floor = true;
                    break;
                }
                if *calls - initial_calls >= page_limit {
                    observation.truncated = true;
                    {
                        batch.pending_before = Some(end_of_received(r, &batch));
                        batch.failure = Some(Failure { health: Health::QueryFailed, reason: "history_call_budget_exhausted" });
                    }
                    break;
                }
            }
            cts_date = next_date.into();
            cts_tail = next_tail.into();
            continuation_key = wire.headers.get("tr_cont_key").cloned().unwrap_or_default();
            // Range coverage is a valid stopping boundary; no walk of irrelevant history.
            if date(&cts_date)? < source_start {
                if let Some(observation) = batch.observation.as_mut() { observation.reached_floor = true; }
                break;
            }
            // Caller-capped first screen: only when more pages are really needed
            // (the requested range is not yet covered) keep what was received and
            // report the unread rest.
            if MAX_PAGES.try_with(|m| *m).ok().flatten().is_some_and(|m| *calls - initial_calls >= m) {
                batch.pending_before = Some(end_of_received(r, &batch));
                break;
            }
        }
        if let Some(observation) = batch.observation.as_mut() {
            observation.completed_at = Some(observation_now_ts(&r.key.symbol));
            observation.genuine_empty |= observation.pages == 0 && observation.end_signal.is_some();
            // Provider rows were relabelled once above, before anchor checking.
            observation.candles.sort_by_key(|bar| bar.ts);
            observation.candles.dedup_by_key(|bar| bar.ts);
        }
        if tr == "t3518" && r.key.timeframe == "M" {
            batch.confirmed_index_months = Some((r.key.clone(), index_months));
        }
        Ok(())
        }.await;
        if let Err(failure) = result {
            batch.pending_before = Some(end_of_received(r, &batch));
            batch.failure = Some(failure);
        }
        Ok(batch)
    }
}

pub(super) struct MinuteWindowFilter<'a> {
    r: &'a Request,
    index_windows: crate::wts_calendar::IndexRegularWindowLookup,
}

impl<'a> MinuteWindowFilter<'a> {
    pub(super) fn new(root: Option<&str>, r: &'a Request) -> Self {
        let index_windows = if r.key.index() && r.key.timeframe.ends_with('m') {
            crate::wts_calendar::IndexRegularWindowLookup::load(root)
        } else {
            crate::wts_calendar::IndexRegularWindowLookup::default()
        };
        Self { r, index_windows }
    }

    pub(super) fn admits(&mut self, ts: i64) -> bool {
        in_minute_window_with_lookup(self.r, ts, &mut self.index_windows)
    }
}

pub(super) fn in_minute_window(r: &Request, ts: i64) -> bool {
    let mut lookup = crate::wts_calendar::IndexRegularWindowLookup::default();
    in_minute_window_with_lookup(r, ts, &mut lookup)
}

#[cfg(test)]
pub(super) fn in_minute_window_with_root(root: Option<&str>, r: &Request, ts: i64) -> bool {
    MinuteWindowFilter::new(root, r).admits(ts)
}

pub(super) fn in_minute_window_with_lookup(
    r: &Request,
    ts: i64,
    index_windows: &mut crate::wts_calendar::IndexRegularWindowLookup,
) -> bool {
    bar_date(&r.key, ts).is_ok_and(|d| (r.from..=r.to).contains(&d))
        && if r.key.chronological_us_minutes() {
            crate::candle_time::minute_ncnt(&r.key.timeframe)
                .is_some_and(|n| r.key.admits_chronological_minute_bar(ts, n))
        } else if r.key.market == "us" && r.key.index() {
            crate::candle_time::minute_ncnt(&r.key.timeframe).is_some_and(|n| {
                crate::us_minute::is_us_regular_index_minute_bar_with_lookup(index_windows, ts, n)
            })
        } else if r.key.market == "kr" && r.key.index() {
            crate::us_minute::is_kr_regular_index_minute_bar_with_lookup(index_windows, ts)
        } else {
            r.key.market != "us" || crate::us_session::at(ts).code == r.key.session
        }
}

// Keep provider labels and aggregate only rows actually received, without
// requiring calendar slots or dropping zero-volume source rows.
pub(super) fn normalize(root: &str, r: &Request, batch: &mut Batch) -> Result<()> {
    let mut index_windows = if r.key.index() && r.key.timeframe.ends_with('m') {
        crate::wts_calendar::IndexRegularWindowLookup::load(Some(root))
    } else {
        crate::wts_calendar::IndexRegularWindowLookup::default()
    };
    normalize_with_lookup(root, r, batch, &mut index_windows)
}

pub(super) fn normalize_with_lookup(
    root: &str,
    r: &Request,
    batch: &mut Batch,
    index_windows: &mut crate::wts_calendar::IndexRegularWindowLookup,
) -> Result<()> {
    batch.minute_display = match minute_display::input(root, r, batch) {
        Ok(input) => input,
        Err(error) => {
            tracing::warn!(symbol = %r.key.symbol, timeframe = %r.key.timeframe,
                %error, "minute display unavailable");
            None
        }
    };
    if r.key.timeframe.ends_with('m') {
        batch
            .bars
            .retain(|ts, _| in_minute_window_with_lookup(r, *ts, index_windows));
        batch.row_received.retain(|ts, _| batch.bars.contains_key(ts));
        if super::planning::resolve_source_spec(&r.key).assemble_in_core {
            let interval = crate::candle_time::minute_ncnt(&r.key.timeframe).context("minute interval")?;
            let rows = batch.bars.values().copied().collect::<Vec<_>>();
            if !batch.row_received.is_empty() {
                // Aggregate per-row receipt evidence into the same N-minute buckets:
                // a bucket's value is last determined when the latest of its contributing
                // source rows arrives; if any contributing row lacks evidence, omit it.
                let mut bucket_times: BTreeMap<i64, Option<DateTime<Utc>>> = BTreeMap::new();
                for c in &rows {
                    let bucket = crate::candle_time::minute_bucket_start(c.ts, interval);
                    let row_at = batch.row_received.get(&c.ts).copied();
                    bucket_times
                        .entry(bucket)
                        .and_modify(|acc| {
                            *acc = match (*acc, row_at) {
                                (Some(a), Some(b)) => Some(a.max(b)),
                                _ => None,
                            };
                        })
                        .or_insert(row_at);
                }
                batch.row_received = bucket_times
                    .into_iter()
                    .filter_map(|(ts, at)| at.map(|at| (ts, at)))
                    .collect();
            }
            batch.bars = crate::candle_time::aggregate_minute_bars(&rows, interval)
                .into_iter().map(|c| (c.ts, c)).collect();
            batch.absences.clear();
        }
    }
    Ok(())
}

#[cfg(test)]
#[path = "tests/minute_repair.rs"]
mod minute_repair_tests;

#[cfg(test)]
#[tokio::test]
async fn native_bucket_observation_counts_quarantined_g3203_rows() {
    use axum::{routing::post, Json, Router};
    use serde_json::json;

    let app = Router::new().route("/v2/execute", post(|Json(input): Json<Value>| async move {
        assert_eq!(input["tr"], "g3203");
        Json(json!({
            "status": 200, "headers": {"tr_cont": "N"},
            "payload": {
                "rsp_cd": "00000", "g3203OutBlock": {"cts_date": ""},
                "g3203OutBlock1": [
                    {"date":"20261201","loctime":"120000","open":100,"high":101,"low":99,"close":100,"exevol":10},
                    {"date":"20261201","loctime":"160000","open":100,"high":"invalid","low":99,"close":100,"exevol":11},
                    {"date":"20261201","loctime":"200000","open":-100,"high":101,"low":99,"close":100,"exevol":12}
                ]
            },
            "sent_at": "fixture", "attempts": 1, "result": "success",
            "outcome_unknown": false, "error": null
        }))
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let provider = BrokerProvider {
        http: PAGE_HTTP.clone(),
        gateway: base.clone(),
        coordinator: Some(Client::test_fixture(base)),
        deadline: None,
    };
    let as_of: DateTime<Utc> = "2026-12-01T22:00:00Z".parse().unwrap();
    let day = as_of.date_naive();
    for (minutes, errors) in [(1, 0), (5, 2), (60, 2), (120, 2), (240, 2)] {
        let request = Request {
            key: Key {
                market: "us".into(), axis: "NAS".into(), symbol: "AAPL".into(),
                timeframe: format!("{minutes}m"), session: "all".into(), adjusted: false,
            },
            from: day, to: day, as_of, min_bars: 1,
        };
        let batch = provider.ls(&request, &mut 0, None, 1).await.unwrap();
        assert!(batch.failure.is_none());
        assert!(batch.damaged_rows);
        let observation = batch.observation.unwrap();
        assert_eq!(observation.parse_errors, errors);
        assert_eq!(observation.candles.len(), 1);
        assert_eq!(observation.candles[0].volume, 10.0);
        assert!(crate::us_chart_observation::native_bucket_metadata(minutes, &observation).is_none());
    }
    server.abort();
}

#[cfg(test)]
mod received_capacity_test {
    use super::*;
    #[test]
    fn received_bars_survive_past_old_61440_cap() {
        let key=Key{market:"us".into(),axis:"NAS".into(),symbol:"CAP".into(),timeframe:"1m".into(),session:"all".into(),adjusted:false};
        let mut batch=Batch::default();
        let received = Utc::now();
        for n in 0..MAX_CALLS*500 { insert(&mut batch,Candle::new(1793900000+n as i64*60,100.,102.,99.,101.,10.),&key,received).unwrap(); }
        assert_eq!(batch.bars.len(),64000);
        assert_eq!(batch.bars.last_key_value().unwrap().1.close,101.);
    }
}

#[cfg(test)]
#[tokio::test]
async fn page_http_reuses_one_connection_and_never_resends() {
    use std::sync::atomic::{AtomicUsize, Ordering};
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    let conns = std::sync::Arc::new(AtomicUsize::new(0));
    let reqs = std::sync::Arc::new(AtomicUsize::new(0));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}/", listener.local_addr().unwrap());
    let (c2, r2) = (conns.clone(), reqs.clone());
    let server = tokio::spawn(async move {
        loop {
            let (mut sock, _) = listener.accept().await.unwrap();
            let idx = c2.fetch_add(1, Ordering::SeqCst);
            let r3 = r2.clone();
            tokio::spawn(async move {
                let mut buf = vec![0u8; 4096];
                loop {
                    let n = sock.read(&mut buf).await.unwrap_or(0);
                    if n == 0 { return; }
                    r3.fetch_add(1, Ordering::SeqCst);
                    // First connection serves 3 pages then closes without notice.
                    let _ = sock.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}").await;
                    if idx == 0 && r3.load(Ordering::SeqCst) >= 3 { return; }
                }
            });
        }
    });
    for _ in 0..3 {
        PAGE_HTTP.get(&url).send().await.unwrap().bytes().await.unwrap();
    }
    assert_eq!(conns.load(Ordering::SeqCst), 1, "pages must share one TCP connection");
    assert_eq!(reqs.load(Ordering::SeqCst), 3);
    // Server closed the idle connection: the next page may dial anew but is sent once.
    tokio::time::sleep(std::time::Duration::from_millis(50)).await;
    PAGE_HTTP.get(&url).send().await.unwrap().bytes().await.unwrap();
    assert_eq!(reqs.load(Ordering::SeqCst), 4, "no transparent resend");
    server.abort();
}
