//! Broker-only bounded reads. KIS uses the existing gateway collection owner;
//! LS sends through the central coordinator's lowest lane, one attempt per page.
use super::*;
use crate::ls_coordinator::{Client, Continuation, ExecuteInput};
use chrono::{NaiveDateTime, TimeZone};
use serde_json::{json, Value};
use std::future::Future;

pub(super) const LS_LANE: &str = "background-repair/backfill";
pub(super) const MAX_CALLS: usize = 128;
#[cfg(test)]
tokio::task_local! {
    pub(crate) static TEST_COORDINATOR: Client;
}

pub(super) fn coordinator() -> Option<Client> {
    #[cfg(test)]
    if let Ok(client) = TEST_COORDINATOR.try_with(Clone::clone) {
        return Some(client);
    }
    Client::from_env()
}
// Same single-send boundary as the existing KIS page reader; a redirect or
// transparent protocol retry must not escape the recorded physical-call cap.
pub(super) static PAGE_HTTP: LazyLock<reqwest::Client> = LazyLock::new(|| {
    reqwest::Client::builder()
        .retry(reqwest::retry::never())
        .redirect(reqwest::redirect::Policy::none())
        .pool_max_idle_per_host(0)
        .http1_only()
        .timeout(std::time::Duration::from_secs(15))
        .build()
        .expect("history single-send HTTP client")
});
#[derive(Clone, Default)]
pub(super) struct Batch {
    pub received_at: Option<DateTime<Utc>>,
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

// Disposable, unverified source rows only. Both transports use this same
// bounded memory store; nothing here is serialized or passed to normalize.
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
        format!("{}:{}", self.gateway, r.key.file_id().expect("validated history key"))
    }
    fn take_progress(&self, r: &Request, day: Option<NaiveDate>) -> Option<MinuteProgress> {
        let mut store = MINUTE_PROGRESS.lock().unwrap_or_else(|e| e.into_inner());
        store.retain(|_, p| p.updated.elapsed() < std::time::Duration::from_secs(60));
        let id = self.progress_id(r);
        let p = store.get(&id)?;
        if p.day < r.from || p.day > r.to || day.is_some_and(|d| d != p.day)
            || matches!(&p.cursor, MinuteCursor::Ls { from, .. }
                if Some(*from) != if matches!(r.key.session.as_str(), "daytime" | "all") { r.from.pred_opt() } else { Some(r.from) })
        {
            return None;
        }
        store.remove(&id)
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
#[derive(Debug)]
pub(super) struct Failure {
    pub health: Health,
    pub reason: &'static str,
}

// Only the gateway's bound budget expiry may preserve a partial batch. For
// screen minutes this includes its page cap before the consumer deadline.
// An unbound 408 or a local page timeout still remains a query failure.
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
    pub(super) fn query() -> Self {
        Self {
            health: Health::QueryFailed,
            reason: "provider_query_failed",
        }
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
        self.ls(r, calls, Some(since), super::revalidation::TAIL_MAX_PAGES as usize).await
    }
    fn deadline(&self) -> Option<tokio::time::Instant> {
        self.deadline
    }
    async fn fetch(
        &mut self,
        r: &Request,
        calls: &mut usize,
    ) -> std::result::Result<Batch, Failure> {
        if r.key.market == "kr" {
            self.kis(r, calls).await
        } else {
            self.ls(r, calls, None, MAX_CALLS).await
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
    Ok(if key.timeframe.ends_with('m') {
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
fn insert(batch: &mut Batch, c: Candle, index: bool) -> std::result::Result<(), Failure> {
    if !valid_bar(&c) {
        return Err(Failure::invalid());
    }
    if batch.bars.insert(c.ts, c).is_some_and(|old| !super::revalidation::same_anchor(&old, &c)) {
        return Err(Failure::invalid());
    }
    if c.volume == 0.0 && !index {
        batch.absences.insert(c.ts, Health::NoTrade);
    }
    if batch.bars.len() > MAX_BARS * 30 {
        return Err(Failure::invalid());
    }
    Ok(())
}

impl BrokerProvider {
    async fn within_budget<T>(&self, work: impl Future<Output = T>) -> Result<T, ()> {
        match self.deadline {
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
    ) -> std::result::Result<Value, PageFailure> {
        reserve(calls)?;
        // The UTC anchor is captured first so conversion cannot extend the
        // monotonic budget. Request timeout covers sending and body collection.
        let wall = Utc::now();
        let now = tokio::time::Instant::now();
        let cap = std::time::Duration::from_secs(if r.key.timeframe == "D" { 18 } else { 15 });
        let consumer_limited = self.deadline.is_some_and(|end| end <= now + cap);
        let page_end = self.deadline.map_or(now + cap, |end| end.min(now + cap));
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
                        if r.key.timeframe.ends_with('m') && !(r.key.index() && r.key.timeframe == "5m")
                        {
                            "1m"
                        } else {
                            &r.key.timeframe
                        },
                    ),
                    ("from", &start.format("%Y%m%d").to_string()),
                    ("to", &end.format("%Y%m%d").to_string()),
                    ("time", at),
                    ("adjusted", if r.key.adjusted { "true" } else { "false" }),
                ])
                .header(PAGE_DEADLINE_HEADER, deadline_ms.to_string())
                .timeout(remaining);
            let request=if let Ok(c)=super::control::CURRENT.try_with(Clone::clone) {request.query(&c)} else {request};
            let response=request.send().await.map_err(|error| local_failure(error, Failure::query()))?;
            let bound_expiry = (consumer_limited
                || (r.key.timeframe.ends_with('m') && self.deadline.is_some()))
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
                return Err(Failure::query().into());
            }
            let value: Value = if super::display_acquisition::active() { super::display_acquisition::json(response).await? } else { response.json().await.map_err(|error| local_failure(error, Failure::invalid()))? };
            if value["rt_cd"] != "0" {
                return Err(Failure::query().into());
            }
            Ok(value)
        };
        match tokio::time::timeout_at(page_end, work).await {
            Ok(result) => result,
            Err(_) if consumer_limited => Err(PageFailure::ConsumerExpired),
            Err(_) => Err(Failure::query().into()),
        }
    }
    async fn kis(&self, r: &Request, calls: &mut usize) -> std::result::Result<Batch, Failure> {
        let mut batch = Batch::default();
        let minute = r.key.timeframe.ends_with('m');
        let index = r.key.index();
        let stock_daily = !index && r.key.timeframe == "D";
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
                if let Some(progress) = self.take_progress(r, Some(end)) {
                    recheck_anchors = progress_anchors(&progress.batch);
                    batch.bars.extend(progress.batch.bars);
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
                    || self
                        .deadline
                        .is_some_and(|end| tokio::time::Instant::now() >= end)
                {
                    if minute && !index {
                        self.keep_progress(r, end, &batch, recheck.take().unwrap_or_else(||
                            MinuteCursor::Kis { at: at.clone(), boundary: boundary.clone() }));
                    }
                    // Persist only completely visited days. The in-memory
                    // source prefix is never a bar/completeness certificate.
                    batch
                        .bars
                        .retain(|ts, _| bar_date(&r.key, *ts).is_ok_and(|d| d > end));
                    batch
                        .absences
                        .retain(|ts, _| bar_date(&r.key, *ts).is_ok_and(|d| d > end));
                    batch.pending_before = Some(end);
                    return Ok(batch);
                }
                super::display_acquisition::checkpoint(&batch, *calls).await?;
                let payload = match self
                    .within_budget(self.kis_page(r, supply_start, end, &at, calls))
                    .await
                {
                    Ok(Ok(payload)) => payload,
                    Ok(Err(PageFailure::Failed(failure))) => return Err(failure),
                    Err(_) | Ok(Err(PageFailure::ConsumerExpired)) => {
                        if minute && !index {
                            self.keep_progress(r, end, &batch, recheck.take().unwrap_or_else(||
                                MinuteCursor::Kis { at: at.clone(), boundary: boundary.clone() }));
                        }
                        batch
                            .bars
                            .retain(|ts, _| bar_date(&r.key, *ts).is_ok_and(|d| d > end));
                        batch
                            .absences
                            .retain(|ts, _| bar_date(&r.key, *ts).is_ok_and(|d| d > end));
                        batch.pending_before = Some(end);
                        return Ok(batch);
                    }
                };
                let received = Utc::now();
                batch.received_at = Some(batch.received_at.map_or(received, |old| old.min(received)));
                let rows = payload["output2"].as_array().ok_or_else(Failure::invalid)?;
                if super::display_acquisition::active() {
                    super::display_acquisition::check_page(serde_json::to_vec(&payload).map_err(|_| Failure::invalid())?.len(), rows.len(), *calls)?;
                }
                let rows_before = batch.bars.len() + batch.absences.len();
                let mut oldest: Option<(NaiveDate, String)> = None;
                let mut oldest_row = None;
                let mut supplied = std::collections::BTreeSet::new();
                for (i, row) in rows.iter().enumerate() {
                    let d = date(text(row, "stck_bsop_date"))?;
                    oldest_period = Some(oldest_period.map_or(d, |old: NaiveDate| old.min(d)));
                    let t = text(row, "stck_cntg_hour");
                    let ts = if minute {
                        local_ts(&d.format("%Y%m%d").to_string(), t, chrono_tz::Asia::Seoul)?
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
                    let volume = number(row, v)?;
                    // Only stocks use explicit zero volume as no-trade evidence.
                    // Indices require valid prices and expected source rows.
                    if !index && volume == 0.0 && number(row, c)? == 0.0 {
                        batch.absences.insert(ts, Health::NoTrade);
                    } else {
                        insert(
                            &mut batch,
                            Candle::new(
                                ts,
                                number(row, o)?,
                                number(row, h)?,
                                number(row, l)?,
                                number(row, c)?,
                                volume,
                            ),
                            index,
                        )?;
                    }
                    let flag = text(row, "flng_cls_code");
                    batch.rights_changed |= !flag.is_empty() && flag.bytes().any(|b| b != b'0');
                    let candidate = (d, t.to_string());
                    if oldest.as_ref().is_none_or(|old| candidate < *old) {
                        oldest = Some(candidate);
                        oldest_row = Some(i);
                    }
                }
                if let Some(MinuteCursor::Kis { at: cursor, boundary: previous }) = recheck.take() {
                    if recheck_anchors.iter().any(|ts| !supplied.contains(ts)) {
                        return Err(Failure::invalid());
                    }
                    at = cursor;
                    boundary = previous;
                    continue;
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
            }
        }
        Ok(batch)
    }
    pub(super) async fn ls(&self, r: &Request, calls: &mut usize, tail_since: Option<i64>, page_limit: usize) -> std::result::Result<Batch, Failure> {
        let coordinator = self.coordinator.as_ref().ok_or_else(Failure::query)?;
        let minute = r.key.timeframe.ends_with('m');
        let source_start = if minute && matches!(r.key.session.as_str(), "daytime" | "all") {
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
        let exchange = crate::ls_overseas_chart::normalize_exchcd(Some(&r.key.axis));
        let mut batch = Batch::default();
        if !r.key.index() {
            batch.observation = Some(crate::ls_rest::OverseasChartFetch {
                tr: tr.into(), request_generation: crate::us_chart_observation::next_generation(),
                first_page_requested_at: Some(Utc::now().timestamp()),
                requested_start_date: source_start.format("%Y%m%d").to_string(), ..Default::default()
            });
        }
        let (mut cts_date, mut cts_tail, mut continuation_key) =
            (String::new(), String::new(), String::new());
        let (mut wire_from, mut wire_to) = (source_start, r.to);
        let mut recheck = None;
        let mut recheck_anchors = Vec::new();
        if minute && !r.key.index() && tail_since.is_none() {
            if let Some(progress) = self.take_progress(r, None) {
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
        // US index weeks left the weekend window (2026-10-22); admission returns
        // None before consulting the transport capability, so none is probed.
        let window = if r.key.index() && r.key.timeframe == "W" {
            crate::history_cache::query_window::admit_query_period_at(
                "us",
                "index",
                &r.key.symbol,
                "W",
                &r.to.to_string(),
                crate::history_cache::query_window::WeekendTransportCapability::default(),
                Utc::now().timestamp(),
            )
            .map_err(|_| Failure::query())?
            .map(|a| a.transport_window())
        } else {
            None
        };
        loop {
            super::display_acquisition::checkpoint(&batch, *calls).await?;
            reserve(calls)?;
            let mut block = json!({"delaygb":"R", "keysymbol":format!("{exchange}{}",r.key.symbol), "exchcd":exchange,
                "symbol":r.key.symbol, "qrycnt":500, "comp_yn":"N", "sdate":wire_from.format("%Y%m%d").to_string(),
                "edate":wire_to.format("%Y%m%d").to_string(), "cts_date":cts_date});
            // Higher minutes use the same complete 1m grid as KIS. Never
            // accept a provider aggregate that conceals missing source minutes.
            let n = if r.key.all_sessions() { crate::candle_time::minute_ncnt(&r.key.timeframe).ok_or_else(Failure::invalid)? } else if minute { 1 } else { 0 };
            if minute {
                block["ncnt"] = json!(n);
                block["cts_time"] = json!(cts_tail);
            } else {
                block["gubun"] = json!(crate::ls_rest::ls_period_gubun(&r.key.timeframe));
                block["sujung"] = json!(if r.key.adjusted { "Y" } else { "N" });
                block["cts_info"] = json!(cts_tail);
            }
            if tr == "t3518" {
                let (jgbn, nmin) = crate::ls_rest::ls_overseas_index_query(if minute {
                    "1m"
                } else {
                    &r.key.timeframe
                })
                .ok_or_else(Failure::invalid)?;
                block = json!({"kind":"S", "symbol":r.key.symbol,"cnt":500,"jgbn":jgbn,"nmin":nmin,"cts_date":cts_date,"cts_time":cts_tail});
            }
            let body = json!({format!("{tr}InBlock"):block});
            let work = format!(
                "history-cache:{}",
                r.key.file_id().map_err(|_| Failure::invalid())?
            );
            let send = async {
                crate::us_chart_lane::physical_attempt(tr).await.map_err(|e| Failure {
                    health: Health::QueryFailed,
                    reason: if e.to_string().contains("chart_validation_budget_exhausted") {
                        "chart_validation_budget_exhausted"
                    } else { "provider_query_failed" },
                })?;
                coordinator.execute(ExecuteInput {
                tr,
                lane: LS_LANE,
                cursor: &cts_date,
                work_unit: &work,
                body: &body,
                continuation: Continuation::new(&continuation_key, !cts_date.is_empty()),
                execution_window: window,
                max_physical_attempts: Some(1),
                }).await.map_err(|e| if e.to_string().contains("display_acquisition_capacity") { super::display_acquisition::capacity() } else { Failure::query() })
            };
            let wire = self
                .within_budget(async {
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
                    batch
                        .bars
                        .retain(|ts, _| bar_date(&r.key, *ts).is_ok_and(|d| d > before));
                    batch
                        .absences
                        .retain(|ts, _| bar_date(&r.key, *ts).is_ok_and(|d| d > before));
                    batch.pending_before = Some(before);
                    return Ok(batch);
                }
            };
            if !(200..300).contains(&wire.status) || wire.outcome_unknown {
                return Err(Failure::query());
            }
            super::display_acquisition::check_page(wire.raw_payload.len(), 0, *calls)?;
            let payload: Value =
                serde_json::from_str(&wire.raw_payload).map_err(|_| Failure::invalid())?;
            // LS's documented no-data result is an empty completed query,
            // not a transport failure. It never establishes verified no-trade.
            if !r.key.index() && payload["rsp_cd"] == "IGW40011" {
                if payload[format!("{tr}OutBlock1")].as_array().is_some_and(|rows| !rows.is_empty()) {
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
                return Err(Failure::query());
            }
            let rows = payload[format!("{tr}OutBlock1")]
                .as_array()
                .ok_or_else(Failure::invalid)?;
            super::display_acquisition::check_page(wire.raw_payload.len(), rows.len(), *calls)?;
            let mut supplied = std::collections::BTreeSet::new();
            if tr == "t3518" {
                for row in rows {
                    // The shared parser deduplicates timestamps. Reject repeated
                    // month keys BEFORE parsing, including page-boundary repeats.
                    if r.key.timeframe == "M"
                        && !index_month_keys
                            .insert(date(text(row, "date"))?.format("%Y%m").to_string())
                    {
                        return Err(Failure {
                            health: Health::Unverified,
                            reason: "YEAR_MONTHS_DUPLICATE",
                        });
                    }
                    for key in ["open", "high", "low", "price", "volume"] {
                        number(row, key)?;
                    }
                }
                let parsed = crate::ls_rest::parse_t3518_candles(&payload, &r.key.timeframe);
                if parsed.len() != rows.len() {
                    return Err(Failure::invalid());
                }
                for c in parsed {
                    if r.key.timeframe == "M" {
                        index_months.push(c);
                    }
                    insert(&mut batch, c, r.key.index())?;
                }
            } else {
                let mut parsed = if minute {
                    crate::ls_rest::parse_g3203_candles(&payload)
                } else {
                    crate::ls_rest::parse_g3204_candles(&payload)
                };
                if parsed.len() != rows.len() {
                    return Err(Failure::invalid());
                }
                for row in rows {
                    for key in [
                        "open",
                        "high",
                        "low",
                        "close",
                        if minute { "exevol" } else { "volume" },
                    ] {
                        number(row, key)?;
                    }
                }
                if minute {
                    crate::ls_overseas_chart::relabel_minute_bars_to_interval_start(&mut parsed, n);
                }
                if let Some(observation) = batch.observation.as_mut() {
                    // Rechecked head rows validate saved anchors; their new values
                    // must not extend the older acquisition's authority boundary.
                    if recheck.is_none() {
                        observation.absorb_header(&payload, &format!("{tr}OutBlock"));
                        observation.pages += 1;
                        observation.candles.extend(parsed.iter().cloned());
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
                    insert(
                        &mut batch,
                        Candle::new(ts, c.open, c.high, c.low, c.close, c.volume),
                        r.key.index(),
                    )?;
                }
            }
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
                if tail_since.is_some_and(|since| observation.candles.iter().any(|c| c.ts <= since)) {
                    observation.reached_floor = true;
                    break;
                }
                if *calls - initial_calls >= page_limit {
                    observation.truncated = true;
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
        }
        if let Some(observation) = batch.observation.as_mut() {
            observation.completed_at = Some(Utc::now().timestamp());
            observation.genuine_empty = observation.candles.is_empty();
            // Provider rows were relabelled once above, before anchor checking.
            observation.candles.sort_by_key(|bar| bar.ts);
            observation.candles.dedup_by_key(|bar| bar.ts);
        }
        if tr == "t3518" && r.key.timeframe == "M" {
            batch.confirmed_index_months = Some((r.key.clone(), index_months));
        }
        Ok(batch)
    }
}

// Reuse the official-period label/calendar keys rather than trusting the
// provider's first-day versus last-day convention for W/M/Y.
pub(super) fn normalize(root: &str, r: &Request, batch: &mut Batch) -> Result<()> {
    let mut bounded = r.clone();
    if let Some(before) = batch.pending_before {
        bounded.from = before.succ_opt().context("date overflow")?;
    }
    let r = &bounded;
    let ex = expected(root, r)?;
    batch.minute_display = minute_display::input(root, r, batch)?;
    if !r.key.timeframe.ends_with('m') {
        let tf = crate::candle_expectations::Timeframe::parse(&r.key.timeframe)?;
        let first = continuity_start(root, r)?;
        let map = |ts| -> Result<Option<i64>> {
            let d = bar_date(&r.key, ts)?;
            let bounds = tf.bounds(d)?;
            if d < first {
                return Ok(Some(ts));
            }
            Ok(ex
                .iter()
                .find(|e| tf.bounds(e.date).ok() == Some(bounds))
                .map(|e| e.ts))
        };
        let mut bars = BTreeMap::new();
        for mut c in batch.bars.values().copied() {
            if let Some(ts) = map(c.ts)? {
                c.ts = ts;
                if bars.insert(ts, c).is_some_and(|old| !super::revalidation::same_anchor(&old, &c)) {
                    bail!("conflicting period rows");
                }
            }
        }
        batch.bars = bars;
        batch.absences = batch
            .absences
            .iter()
            .filter_map(|(ts, h)| map(*ts).transpose().map(|t| t.map(|t| (t, *h))))
            .collect::<Result<_>>()?;
    // UI-059: KIS native 5m index rows already carry their own OHLCV.
    // Keep their timestamps and validate against the same calendar grid;
    // aggregating the last 102 source minutes loses the session prefix.
    } else if r.key.timeframe != "1m"
        && !(r.key.market == "kr" && r.key.index() && r.key.timeframe == "5m")
    {
        let mut base = r.clone();
        base.key.timeframe = "1m".into();
        let interval =
            crate::candle_time::minute_ncnt(&r.key.timeframe).context("minute interval")?;
        let first = continuity_start(root, r)?;
        // P3-b (아): older provider minutes warm up the strategy using the
        // pre-split epoch buckets; only this prefix is outside continuity.
        let prefix = batch
            .bars
            .values()
            .copied()
            .filter(|c| {
                bar_date(&r.key, c.ts).is_ok_and(|d| d >= r.from && d < first)
                // LS supplies all sessions. Reuse its existing ET session
                // classifier; a regular prefix must not include extended hours.
                && (r.key.market != "us" || crate::us_session::at(c.ts).code == r.key.session)
            })
            .collect::<Vec<_>>();
        let mut bars = crate::candle_time::aggregate_minute_bars(&prefix, interval)
            .into_iter()
            .map(|c| (c.ts, c))
            .collect::<BTreeMap<_, _>>();
        let mut absences = BTreeMap::new();
        let step = i64::from(interval) * 60;
        let mut minutes = Vec::new();
        let mut minute_date = None;
        for e in &ex {
            // Materialize one calendar day at a time: a valid long higher-
            // minute window can exceed the thin-cache limit in source 1m rows.
            if minute_date != Some(e.date) {
                base.from = e.date;
                base.to = e.date;
                minutes = expected(root, &base)?;
                minute_date = Some(e.date);
            }
            let required = minutes
                .iter()
                .filter(|m| m.ts.div_euclid(step) * step == e.ts)
                .collect::<Vec<_>>();
            let rows = required
                .iter()
                .filter_map(|m| batch.bars.get(&m.ts))
                .filter(|c| r.key.index() || c.volume > 0.0)
                .collect::<Vec<_>>();
            if required.is_empty()
                || required.iter().any(|m| {
                    !batch.bars.contains_key(&m.ts)
                        && batch.absences.get(&m.ts) != Some(&Health::NoTrade)
                })
            {
                absences.insert(e.ts, Health::Gap);
                continue;
            }
            if rows.is_empty() {
                absences.insert(e.ts, Health::NoTrade);
                continue;
            }
            let first = rows[0];
            let last = rows[rows.len() - 1];
            bars.insert(
                e.ts,
                Candle::new(
                    e.ts,
                    first.open,
                    rows.iter()
                        .map(|c| c.high)
                        .fold(f64::NEG_INFINITY, f64::max),
                    rows.iter().map(|c| c.low).fold(f64::INFINITY, f64::min),
                    last.close,
                    rows.iter().map(|c| c.volume).sum(),
                ),
            );
        }
        batch.bars = bars;
        batch.absences = absences;
    } else {
        let valid = ex
            .iter()
            .map(|e| e.ts)
            .collect::<std::collections::BTreeSet<_>>();
        let first = continuity_start(root, r)?;
        batch.bars.retain(|ts, _| {
            valid.contains(ts) || bar_date(&r.key, *ts).is_ok_and(|d| d >= r.from && d < first)
        });
        batch.absences.retain(|ts, _| valid.contains(ts));
    }
    Ok(())
}
