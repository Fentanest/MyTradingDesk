//! Same owned read future across successive HTTP pages: Rust retains Saved, effective
//! query, cursor/boundary and finalization locals. No provider worker runs idle.
use super::*;
use std::{future::Future, pin::Pin, sync::{Mutex, atomic::{AtomicUsize, Ordering}}};
use tokio::sync::{oneshot, watch, Notify};

#[derive(Clone, Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Input {
    pub request_generation: u64,
    pub continuation: Option<String>,
    #[serde(default)]
    pub logical_consumer_id: Option<String>,
    // GW registers this server-owned control before calling core; it is never
    // the first browser consumer's control. Shared KIS sends use this entry.
    pub acquisition_control: control::Control,
}
const MAX_ACQUISITIONS: usize = 8;
const PAGE_IDLE: std::time::Duration = std::time::Duration::from_secs(20);
const PAGE_BYTES: usize = 2 * 1024 * 1024;
const PAGE_ROWS: usize = 500; // LS non-compressed qrycnt; also above KIS page size.
// At most 128 * 500 source rows, one bounded raw page/boundary, snapshots and
// existing MAX_BARS Saved state per slot. Slots reserve this whole allowance.
const MAX_SOURCE_ROWS: usize = provider::MAX_CALLS * PAGE_ROWS;
struct Gate {
    root: String,
    checkpoint: Mutex<Option<oneshot::Sender<provider::Batch>>>,
    resume: Notify,
    calls: AtomicUsize,
}
tokio::task_local! { static PAGE: Arc<Gate>; }
pub(super) fn record_call(calls: usize) { let _ = PAGE.try_with(|g| g.calls.store(calls, Ordering::SeqCst)); }
pub(crate) fn active() -> bool { PAGE.try_with(|_| ()).is_ok() }
pub(super) fn capacity() -> provider::Failure {
    provider::Failure { health: Health::QueryFailed, reason: "display_acquisition_capacity" }
}
// Tests share the process-global ACQUISITIONS pool (MAX_ACQUISITIONS = 8). Two
// slots stay outside this test budget: one for the mod.rs test that cannot take
// the permit and one spare, so the product cap never changes.
#[cfg(test)]
static TEST_SLOTS: tokio::sync::Semaphore =
    tokio::sync::Semaphore::const_new(MAX_ACQUISITIONS - 2);
#[cfg(test)]
pub(super) async fn acquire_test_slots(n: u32) -> tokio::sync::SemaphorePermit<'static> {
    TEST_SLOTS
        .acquire_many(n)
        .await
        .expect("test slot semaphore is never closed")
}
pub(super) fn check_page(bytes: usize, rows: usize, calls: usize) -> std::result::Result<(), provider::Failure> {
    if !active() { return Ok(()); }
    PAGE.with(|g| g.calls.store(calls, Ordering::SeqCst));
    if bytes > PAGE_BYTES || rows > PAGE_ROWS { return Err(capacity()); }
    Ok(())
}
pub(super) async fn checkpoint(
    request: &Request, batch: &provider::Batch, page: Option<&provider::Batch>, calls: usize,
) -> std::result::Result<(), provider::Failure> {
    let Ok(gate) = PAGE.try_with(Clone::clone) else { return Ok(()); };
    gate.calls.store(calls, Ordering::SeqCst);
    let lease = ownership::LEASE.with(Clone::clone);
    let _processing = lease.timing.enter(ownership::Phase::Processing);
    if batch.bars.len() + batch.absences.len() > MAX_SOURCE_ROWS
        || batch.observation.as_ref().is_some_and(|o| o.candles.len() > MAX_SOURCE_ROWS) {
        return Err(capacity());
    }
    if let Some(page) = page {
        let (root, request) = (gate.root.clone(), request.clone());
        let saved = match prepare_partial(&root, &request, page) {
            Ok(Some(prepared)) => super::blocking(move || store_partial(&root, &request, &prepared)).await,
            Ok(None) => Ok(()),
            Err(error) => Err(error),
        };
        saved.map_err(|error| {
                tracing::warn!(%error, "partial history save failed");
                provider::Failure::query()
            })?;
    }
    if (1..provider::MAX_CALLS).contains(&calls) {
        let checkpoint = gate.checkpoint.lock().unwrap().take();
        if let Some(checkpoint) = checkpoint {
            let failure = |error: anyhow::Error| {
                tracing::warn!(%error, "history checkpoint owner or storage unavailable");
                provider::Failure::query()
            };
            let version = ownership::storage_version(&gate.root, &request.key).map_err(failure)?;
            let publication = batch.clone();
            {
                let _idle = lease.timing.enter(ownership::Phase::Idle);
                lease.release();
                let _ = checkpoint.send(publication);
                gate.resume.notified().await;
            }
            lease.acquire(control::deadline()).await.map_err(failure)?;
            lease.validate_resume(&gate.root, request, batch, page.is_some(), version).map_err(failure)?;
        }
    }
    Ok(())
}
// The provider future already owns this coordinate's existing owner permit.
pub(super) fn persist_partial(root: &str, request: &Request, page: &provider::Batch) -> Result<()> {
    match prepare_partial(root, request, page)? {
        Some(prepared) => store_partial(root, request, &prepared),
        None => Ok(()),
    }
}
/// What `prepare_partial` hands to the I/O half.
pub(super) enum Prepared {
    Received(provider::Batch, Option<NaiveDate>),
    Minute(provider::Batch),
}
/// The part that reads the task-local owner lease. It must run on the async
/// task; only `store_partial` may move to a blocking thread.
pub(super) fn prepare_partial(root: &str, request: &Request, page: &provider::Batch) -> Result<Option<Prepared>> {
    if page.bars.is_empty() {
        return Ok(None);
    }
    if request.key.timeframe != "1m" && !planning::uses_direct_v2(&request.key) {
        let pending = Some(request.to);
        return Ok(Some(Prepared::Received(prepare_received(root, request, page, pending)?, pending)));
    }
    let mut page = page.clone();
    ownership::protect_interleaved(&mut page);
    page.pending_before = Some(request.to);
    provider::normalize(root, request, &mut page)?;
    Ok((!page.bars.is_empty()).then_some(Prepared::Minute(page)))
}
pub(super) fn store_partial(root: &str, request: &Request, prepared: &Prepared) -> Result<()> {
    match prepared {
        Prepared::Received(normalized, pending) => store_received(root, request, normalized, *pending).map(|_| ()),
        Prepared::Minute(page) => write_minute_received(root, request, page, None),
    }
}
pub(super) fn persist_received(root: &str, request: &Request, batch: &provider::Batch, pending: Option<NaiveDate>) -> Result<Vec<Candle>> {
    let normalized = prepare_received(root, request, batch, pending)?;
    store_received(root, request, &normalized, pending)
}
pub(super) fn prepare_received(root: &str, request: &Request, batch: &provider::Batch, pending: Option<NaiveDate>) -> Result<provider::Batch> {
    let mut normalized = batch.pending_write();
    ownership::protect_interleaved(&mut normalized);
    normalized.pending_before = pending;
    provider::normalize(root, request, &mut normalized)?;
    Ok(normalized)
}
pub(super) fn store_received(root: &str, request: &Request, normalized: &provider::Batch, pending: Option<NaiveDate>) -> Result<Vec<Candle>> {
    let dir = Path::new(root).join("history-cache");
    let path = dir.join(format!("{}.json", request.key.file_id()?));
    if request.key.timeframe == "1m" || planning::uses_direct_v2(&request.key) {
        let coverage = segments::Coverage { from: request.from, to: request.to, as_of: request.as_of,
            complete: pending.is_none() && normalized.failure.is_none() };
        write_minute_received(root, request, normalized, Some(coverage))?;
        return Ok(load_request(&path, request)?.map_or_else(Vec::new, |saved| saved.bars));
    }
    let previous = load_request(&path, request)?;
    let first_supplied_ts = previous.as_ref().and_then(|s| s.first_supplied_ts);
    let mut received_at = previous.as_ref().map(|s| s.received_at.clone()).unwrap_or_default();
    let mut bars = previous.map(|s| s.bars.into_iter().map(|c| (c.ts, c)).collect::<BTreeMap<_, _>>())
        .unwrap_or_default();
    bars.extend(normalized.bars.iter().map(|(ts,c)|(*ts,*c)));
    let first_supplied_ts = first_supplied_ts.into_iter().chain(bars.keys().next().copied()).min();
    // The caller's response keeps every merged bar; only the stored copy takes the legacy cap.
    let all = bars.into_values().collect::<Vec<_>>();
    let mut bars = all.clone();
    cap_stored_bars(&request.key, &mut bars);
    if !bars.is_empty() {
        for ts in normalized.bars.keys() { received_at.remove(ts); }
        received_at.extend(normalized.row_received.clone());
        received_at.retain(|ts, _| bars.binary_search_by_key(ts, |c| c.ts).is_ok());
        save(&dir, &path, &Saved { key: request.key.clone(), bars, pending_before: pending,
            covered_from: None, first_supplied_ts, krx_finality_version: 0, received_at, })?;
    }
    Ok(all)
}
// Both adapters cap the response stream before JSON expansion. The LS RPC
// envelope allowance is separate from the 2 MiB provider payload allowance.
pub(crate) async fn body(mut response: reqwest::Response) -> Result<String> {
    let mut bytes = Vec::new();
    while let Some(chunk) = response.chunk().await? {
        if bytes.len().saturating_add(chunk.len()) > PAGE_BYTES * 2 { bail!("display_acquisition_capacity"); }
        bytes.extend_from_slice(&chunk);
    }
    String::from_utf8(bytes).context("invalid display body")
}
pub(super) async fn json(response: reqwest::Response) -> std::result::Result<serde_json::Value, provider::Failure> {
    let text = body(response).await.map_err(|e| if e.to_string().contains("display_acquisition_capacity") { capacity() } else { provider::Failure::query() })?;
    if text.len() > PAGE_BYTES { return Err(capacity()); }
    serde_json::from_str(&text).map_err(|_| provider::Failure::invalid())
}
type Work = Pin<Box<dyn Future<Output = Result<Response>> + Send>>;
struct Consumer {
    control: control::Control,
    offered_server: control::Control,
    generation: u64,
    token: String,
    input: Option<String>,
    target: u8,
    timer: Option<tokio::task::AbortHandle>,
}
impl Drop for Consumer {
    fn drop(&mut self) { if let Some(timer) = &self.timer { timer.abort(); } }
}
#[derive(Clone)]
struct PageWire {
    control: control::Control,
    end: tokio::time::Instant,
}
struct Run {
    work: Option<Work>,
    response: Option<Response>,
    revision: u8,
    before: Option<i64>,
    server: PageWire,
    consumers: BTreeMap<(String, String), Consumer>,
    running: bool,
}
impl Run {
    fn finished(&self) -> bool {
        self.response.as_ref().is_some_and(|r| r.chart_acquisition.as_ref().is_none_or(|e| e.state != "partial"))
    }
}
struct Acquisition {
    id: String,
    binding: String,
    request: Request,
    root: String,
    paged: bool,
    stop: watch::Sender<bool>,
    changed: watch::Sender<u64>,
    gate: Arc<Gate>,
    timing: Arc<ownership::Timing>,
    run: tokio::sync::Mutex<Run>,
}
pub(super) static ADMISSION: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());
static ACQUISITIONS: LazyLock<Mutex<Vec<Arc<Acquisition>>>> = LazyLock::new(|| Mutex::new(vec![]));
fn wire_key(c: &control::Control) -> (&str, &str) { (&c.owner_id, &c.request_id) }
fn opaque() -> String {
    use std::io::Read;
    let mut bytes = [0u8; 32];
    std::fs::File::open("/dev/urandom").and_then(|mut f| f.read_exact(&mut bytes)).expect("OS randomness");
    hex::encode(bytes)
}
fn binding(root: &str, gateway: &str, r: &Request, desk: &Option<crate::ls_overseas_chart::desk::DeskHistoryRequest>, paged: bool) -> Result<String> {
    // Request identity and the original boundary survive calendar updates.
    Ok(crate::calendar_contract::hash(&serde_json::to_vec(&(root, gateway, &r.key, r.from, r.to,
        r.min_bars, r.as_of.timestamp().div_euclid(60), paged.then_some(r.as_of), desk))?))
}
impl Acquisition {
    fn envelope(&self, response: &mut Response, run: &Run, consumer: &Consumer) {
        let envelope = response.chart_acquisition.get_or_insert_with(|| crate::chart_observation::ChartAcquisition {
            contract: "minute_first_page_v1", state: "finished", acquisition_id: self.id.clone(), revision: 0,
            continuation: None, api_authority_before: 0, request_generation: 0, deadline_ms: 0,
            provider_calls_total: response.provider_calls, display_rows: vec![], complete: false, pagination_complete: false,
        });
        envelope.revision = run.revision;
        envelope.api_authority_before = run.before.expect("boundary set before publication");
        envelope.deadline_ms = run.server.control.deadline_ms;
        envelope.request_generation = consumer.generation;
        envelope.continuation = (envelope.state == "partial").then(|| consumer.token.clone());
    }
    fn partial(&self, mut batch: provider::Batch) -> Result<Response> {
        let mut response = Response::new(&self.request);
        response.provider_calls = self.gate.calls.load(Ordering::SeqCst);
        let before = batch.observation.as_ref().and_then(revalidation::boundary_of)
            .unwrap_or(self.request.as_of.timestamp().div_euclid(60) * 60);
        let direct_v2 = planning::uses_direct_v2(&self.request.key);
        if !direct_v2 && !batch.bars.is_empty() {
            let mut base = self.request.clone(); base.key.timeframe = "1m".into();
            provider::normalize(&self.root, &base, &mut batch)?;
        }
        {
            let mut official = batch.clone();
            provider::normalize(&self.root, &self.request, &mut official)?;
            response.bars = official.bars.into_values()
                .map(|c| observed_bar_received(&self.request, c, official.row_received.get(&c.ts).copied()))
                .collect::<Result<_>>()?;
        }
        let rows = if self.request.key.chronological_us_minutes() || direct_v2 {
            let mut filter = provider::MinuteWindowFilter::new(Some(&self.root), &self.request);
            batch.bars.into_values().filter(|c| valid_bar(c)
                && filter.admits(c.ts)
                && bar_timing(&self.request.key, c.ts).is_ok_and(|(_, end)| end <= before)).collect()
        } else if self.request.key.timeframe == "1m" {
            batch.bars.into_values().filter(|c| valid_bar(c) && c.ts < before
                && (self.request.key.market != "us" || {
                    let session = crate::us_session::at(c.ts);
                    session.trading_date.parse::<NaiveDate>().is_ok_and(|d| d >= self.request.from && d <= self.request.to)
                        && (self.request.key.chronological_us_minutes() || (session.code != "closed" && session.code == self.request.key.session))
                })).collect()
        } else { vec![] };
        response.chart_acquisition = Some(crate::chart_observation::ChartAcquisition {
            contract: "minute_first_page_v1", state: "partial", acquisition_id: self.id.clone(), revision: 1,
            continuation: None, api_authority_before: before, request_generation: 0,
            deadline_ms: 0, provider_calls_total: response.provider_calls,
            display_rows: rows, complete: false, pagination_complete: false,
        });
        Ok(response)
    }
    async fn drive(self: Arc<Self>, server: PageWire, checkpoint: Option<oneshot::Receiver<provider::Batch>>) {
        let mut work = self.run.lock().await.work.take().expect("single driver");
        let mut stop = self.stop.subscribe();
        let result = {
            let step = async {
                if let Some(mut checkpoint) = checkpoint {
                    tokio::select! { biased;
                        result = &mut work => result.map(|r| (r, false)),
                        batch = &mut checkpoint => self.partial(batch.context("display checkpoint lost")?).map(|r| (r, true)),
                    }
                } else { (&mut work).await.map(|r| (r, false)) }
            };
            let step = ownership::DISPLAY_TIMING.scope(self.timing.clone(), step);
            let step = control::CURRENT.scope(server.control.clone(), control::PAGE_END.scope(server.end, step));
            let stopped = *stop.borrow();
            if stopped { Err(anyhow::anyhow!("minute cancelled")) } else { tokio::select! { biased;
                _ = stop.changed() => Err(anyhow::anyhow!("minute cancelled")),
                _ = tokio::time::sleep_until(server.end) => Err(anyhow::anyhow!("minute expired")),
                result = step => result,
            }}
        };
        let mut run = self.run.lock().await;
        let mut response = match result {
            Ok((r, true)) => { run.work = Some(work); r }
            other => {
                let owner_wait = self.timing.phase() == ownership::Phase::OwnerWait;
                drop(work); // release owner/send permits before notification/ACK
                let mut r = other.map(|(r, _)| r).unwrap_or_else(|error| {
                    let (health, reason) = match error.to_string().as_str() {
                        ownership::WAIT_EXPIRED => (Health::QueryFailed, ownership::WAIT_EXPIRED),
                        ownership::STORAGE_CHANGED => (Health::Unverified, ownership::STORAGE_CHANGED),
                        "minute expired" if owner_wait => (Health::QueryFailed, ownership::WAIT_EXPIRED),
                        _ => (Health::QueryFailed, "display_acquisition_stopped"),
                    };
                    self.timing.log(&self.request, self.gate.calls.load(Ordering::SeqCst), false);
                    Response::new(&self.request).fail(health, reason)
                });
                r.provider_calls = r.provider_calls.max(self.gate.calls.load(Ordering::SeqCst));
                if !r.verified {
                    let prior = run.response.take();
                    let mut bars = prior.iter().flat_map(|r| &r.bars)
                        .map(|b| (b.candle.ts, b.clone())).collect::<BTreeMap<_, _>>();
                    let path = Path::new(&self.root).join("history-cache")
                        .join(format!("{}.json", self.request.key.file_id().expect("validated key")));
                    match load_request(&path, &self.request) {
                        Ok(Some(saved)) => {
                            let mut filter = provider::MinuteWindowFilter::new(Some(&self.root), &self.request);
                            for c in saved.bars {
                                if filter.admits(c.ts) {
                                    if let Ok(bar) = observed_bar_received(&self.request, c, saved.received_at.get(&c.ts).copied()) {
                                        bars.insert(c.ts, bar);
                                    }
                                }
                            }
                        }
                        Err(error) => tracing::warn!(%error, "partial history reload failed"),
                        _ => (),
                    }
                    bars.extend(r.bars.into_iter().map(|b| (b.candle.ts, b)));
                    r.bars = bars.into_values().collect();
                    let mut e = prior.and_then(|r| r.chart_acquisition)
                        .unwrap_or_else(|| self.partial(provider::Batch::default()).expect("empty partial").chart_acquisition.unwrap());
                    e.state = if tokio::time::Instant::now() >= server.end { "expired" } else { "failed" };
                    e.provider_calls_total = r.provider_calls;
                    r.chart_acquisition = Some(e);
                }
                r
            }
        };
        let before = *run.before.get_or_insert_with(|| {
            response.chart_acquisition.as_ref().map(|e| e.api_authority_before)
                .or_else(|| response.desk_chart_response.as_ref()?.get("chart_observation")?.get("api_authority_before")?.as_i64())
                .unwrap_or(self.request.as_of.timestamp().div_euclid(60) * 60)
        });
        if let Some(e) = response.chart_acquisition.as_mut() {
            e.api_authority_before = before;
        }
        run.revision += 1;
        run.response = Some(response);
        run.running = false;
        self.changed.send_modify(|v| *v += 1);
    }
    async fn close(&self) {
        self.stop.send_replace(true);
        let mut changed = self.changed.subscribe();
        loop {
            let mut run = self.run.lock().await;
            if !run.running {
                if run.work.take().is_some() {
                    self.timing.log(&self.request, self.gate.calls.load(Ordering::SeqCst), false);
                }
                self.gate.checkpoint.lock().unwrap().take();
                control::finish(&run.server.control);
                for consumer in run.consumers.values() { control::finish(&consumer.control); }
                run.consumers.clear();
                break;
            }
            drop(run);
            let _ = changed.changed().await;
        }
        ACQUISITIONS.lock().unwrap().retain(|a| a.id != self.id);
    }

    fn expire(a: &Arc<Self>, server: PageWire) {
        // A paged acquisition may wait for a new wire beyond the last wire's
        // deadline. Only a valid advance replaces this bounded idle lifetime.
        let end = if a.paged { server.end + PAGE_IDLE } else { server.end };
        let weak = Arc::downgrade(a);
        tokio::spawn(async move {
            tokio::time::sleep_until(end).await;
            let _admission = ADMISSION.lock().await;
            if let Some(a) = weak.upgrade() {
                let current = a.run.lock().await.server.control == server.control;
                if current { a.close().await; }
            }
        });
    }
}

pub(super) async fn detach(c: &control::Control) -> Result<bool> { detach_inner(c, false).await }
async fn detach_inner(c: &control::Control, from_timer: bool) -> Result<bool> {
    let entries = ACQUISITIONS.lock().unwrap().clone();
    for a in entries {
        let mut run = a.run.lock().await;
        if wire_key(c) == wire_key(&run.server.control) {
            anyhow::ensure!(run.server.control == *c, "server control mismatch");
            a.stop.send_replace(true);
            drop(run);
            a.close().await;
            return Ok(true);
        }
        let key = run.consumers.iter().find(|(_, consumer)| wire_key(c) == wire_key(&consumer.control))
            .map(|(key, _)| key.clone());
        if let Some(key) = key {
            anyhow::ensure!(run.consumers[&key].control == *c, "minute control mismatch");
            let mut removed = run.consumers.remove(&key).unwrap();
            if from_timer { removed.timer.take(); }
            drop(removed);
            let last = run.consumers.is_empty();
            if last { a.stop.send_replace(true); }
            drop(run);
            control::finish(c);
            a.changed.send_modify(|v| *v += 1);
            if last { a.close().await; }
            return Ok(true);
        }
    }
    Ok(false)
}

pub(super) async fn api(state: Arc<crate::state::EngineState>, r: Request, input: control::HttpRequest)
    -> Result<Json<Response>, (StatusCode, Json<serde_json::Value>)> {
    let result = execute(state.clone(), r.clone(), input).await;
    let result = match result {
        Err(e) if e.to_string().contains("expired") => received_after_expiry(&state.data_root, &r),
        other => other,
    };
    result.map(Json).map_err(|e| {
        let code = if e.to_string().contains("expired") { StatusCode::GONE }
            else if e.to_string().contains("capacity") { StatusCode::SERVICE_UNAVAILABLE } else { StatusCode::BAD_REQUEST };
        (code, Json(serde_json::json!({"error": if code == StatusCode::GONE {"acquisition_expired"} else {"acquisition_rejected"}})))
    })
}
async fn execute(state: Arc<crate::state::EngineState>, r: Request, input: control::HttpRequest) -> Result<Response> {
    let admission = ADMISSION.lock().await;
    let option = input.display_acquisition.as_ref().context("missing acquisition")?;
    let consumer = input.control.as_ref().context("missing consumer control")?;
    let wire = &option.acquisition_control;
    let paged = option.logical_consumer_id.is_some();
    let logical = option.logical_consumer_id.as_deref().unwrap_or(&consumer.request_id);
    let key = (consumer.owner_id.clone(), logical.to_owned());
    anyhow::ensure!(!logical.is_empty() && logical.len() <= 64, "invalid logical consumer");
    anyhow::ensure!(r.key.timeframe.ends_with('m') && !r.key.index(), "display requires stock minute");
    anyhow::ensure!(wire_key(consumer) != wire_key(wire), "server control must be independent");
    if !paged {
        anyhow::ensure!(consumer.deadline_ms > Utc::now().timestamp_millis()
            && wire.deadline_ms > Utc::now().timestamp_millis(), "acquisition expired");
    }
    control::validate(consumer)?;
    control::validate(wire)?;
    let binding = binding(&state.data_root, &state.gateway_internal_url, &r, &input.desk, paged)?;
    let entries = ACQUISITIONS.lock().unwrap().clone();
    let found = entries.iter().find(|a| a.binding == binding && a.paged == paged && !*a.stop.borrow()).cloned();
    let created = found.is_none();
    let a = if let Some(a) = found {
        a
    } else {
        anyhow::ensure!(option.continuation.is_none(), "acquisition unavailable");
        anyhow::ensure!(entries.len() < MAX_ACQUISITIONS, "display acquisition capacity");
        let gate = Arc::new(Gate { root: state.data_root.clone(), checkpoint: Mutex::new(None), resume: Notify::new(), calls: AtomicUsize::new(0) });
        let (stop, _) = watch::channel(false); let (changed, _) = watch::channel(0);
        let owned_state = state.clone(); let request = r.clone(); let desk = input.desk.clone(); let page = gate.clone();
        #[cfg(test)]
        let fixture_client = provider::coordinator();
        let work: Work = Box::pin(PAGE.scope(page, async move {
            let intent = desk.as_ref().and_then(|d| d.validation.as_deref());
            let validation = matches!(intent, Some("periodic" | "reconnect" | "session_transition"));
            let mut response = crate::us_chart_lane::VALIDATION.scope(validation,
                fetch_chart(&owned_state, &request, intent == Some("periodic"))).await?;
            if let (Some(desk), Some(observation)) = (desk, response.observation.take()) {
                response.desk_chart_response = Some(crate::ls_overseas_chart::desk::render_history_observation(&owned_state,
                    &request, desk, observation, response.observation_check.take()).await);
            }
            Ok(response)
        }));
        #[cfg(test)]
        let work: Work = if let Some(client) = fixture_client { Box::pin(provider::TEST_COORDINATOR.scope(client, work)) } else { work };
        Arc::new(Acquisition { id: opaque(), binding, request: r, root: state.data_root.clone(), paged,
            gate, stop, changed, timing: Arc::default(), run: tokio::sync::Mutex::new(Run { work: Some(work), response: None,
                revision: 0, before: None, server: PageWire { control: wire.clone(), end: control::deadline_for(wire) },
                consumers: BTreeMap::new(), running: false }) })
    };
    let mut run = a.run.lock().await;
    anyhow::ensure!(!*a.stop.borrow(), "acquisition cancelled");
    let prior = run.consumers.get(&key);
    let joining = paged && !created && prior.is_none();
    let (target, replace) = if let Some(c) = prior {
        anyhow::ensure!(c.generation == option.request_generation, "consumer generation mismatch");
        if !paged {
            anyhow::ensure!(c.control == *consumer && option.continuation.as_ref().is_none_or(|t| t == &c.token), "consumer mismatch");
            (if option.continuation.is_some() { 2 } else { 1 }, false)
        } else if c.input == option.continuation {
            anyhow::ensure!(c.control == *consumer && c.offered_server == *wire, "page replay control mismatch");
            (c.target, false)
        } else {
            anyhow::ensure!(option.continuation.as_ref() == Some(&c.token) && c.target <= run.revision
                && wire_key(&c.control) != wire_key(consumer), "invalid next page");
            (c.target + 1, true)
        }
    } else {
        anyhow::ensure!(option.continuation.is_none(), "consumer detached");
        anyhow::ensure!(run.consumers.len() < 1024, "display consumer capacity");
        (if joining { (run.revision + u8::from(run.running)).max(1) } else { 1 }, true)
    };
    if paged {
        let current = target == run.revision && !run.running;
        let next = target == run.revision + 1 && !run.finished();
        anyhow::ensure!(current || next, "invalid page revision");
    }
    let advance = paged && run.revision > 0 && target == run.revision + 1 && !run.running;
    if advance {
        anyhow::ensure!(tokio::time::Instant::now() < run.server.end + PAGE_IDLE, "idle acquisition exhausted");
    }
    if created || advance {
        anyhow::ensure!(wire.deadline_ms <= consumer.deadline_ms
            && (created || wire_key(&run.server.control) != wire_key(wire)), "invalid page control");
    } else {
        if !joining && (!paged || replace) {
            anyhow::ensure!(run.server.control == *wire, "shared page control mismatch");
        }
        let cached = paged && target == run.revision && !run.running;
        let end = if cached { run.server.end + PAGE_IDLE } else { run.server.end };
        anyhow::ensure!(end > tokio::time::Instant::now(), if paged { "page lifetime elapsed" } else { "acquisition expired" });
    }
    if replace { control::register(consumer, false)?; }
    if created || advance {
        if let Err(error) = control::register(wire, false) {
            if replace { control::finish(consumer); }
            return Err(error);
        }
        if advance { control::finish(&run.server.control); }
        run.server = PageWire { control: wire.clone(), end: control::deadline_for(wire) };
        Acquisition::expire(&a, run.server.clone());
    }
    if replace {
        let timer = (!paged).then(|| {
            let c = consumer.clone();
            tokio::spawn(async move { tokio::time::sleep_until(control::deadline_for(&c)).await; let _ = detach_inner(&c, true).await; }).abort_handle()
        });
        if let Some(old) = run.consumers.insert(key.clone(), Consumer { control: consumer.clone(), offered_server: wire.clone(), generation: option.request_generation,
            token: opaque(), input: option.continuation.clone(), target, timer }) {
            control::finish(&old.control);
        }
    }
    if created { ACQUISITIONS.lock().unwrap().push(a.clone()); }
    if run.revision < target && !run.running && !run.finished() {
        let checkpoint = (paged || target == 1).then(|| {
            let (tx, rx) = oneshot::channel();
            *a.gate.checkpoint.lock().unwrap() = Some(tx);
            rx
        });
        run.running = true;
        if target > 1 { a.gate.resume.notify_one(); }
        tokio::spawn(a.clone().drive(run.server.clone(), checkpoint));
    }
    let active_wire = run.server.control.clone();
    drop(admission);
    let end = control::deadline_for(consumer);
    loop {
        anyhow::ensure!(!*a.stop.borrow(), "acquisition cancelled");
        let registered = run.consumers.get(&key).filter(|c| c.control == *consumer).context("consumer detached")?;
        anyhow::ensure!(!paged || (run.server.control == active_wire && run.revision <= target), "past page");
        if run.revision >= target || run.finished() {
            let mut response = run.response.clone().context("page result missing")?;
            a.envelope(&mut response, &run, registered);
            return Ok(response);
        }
        let mut changed = a.changed.subscribe();
        drop(run);
        tokio::select! {
            _ = changed.changed() => (),
            _ = tokio::time::sleep_until(end), if consumer.deadline_ms < active_wire.deadline_ms => {
                if !paged { detach(consumer).await?; }
                bail!("acquisition expired");
            }
        }
        run = a.run.lock().await;
    }
}

// A stopped HTTP consumer may still read rows checkpointed by its owned query.
pub(super) fn received_after_expiry(root: &str, request: &Request) -> Result<Response> {
    let mut response = Response::new(request).fail(Health::QueryFailed, "history_consumer_expired");
    let path = Path::new(root).join("history-cache").join(format!("{}.json", request.key.file_id()?));
    if let Some(saved) = load_request(&path, request)? {
        let mut filter = provider::MinuteWindowFilter::new(Some(root), request);
        response.bars = saved.bars.into_iter().filter(|c|
            c.ts <= request.as_of.timestamp() && filter.admits(c.ts))
            .map(|c| observed_bar_received(request, c, saved.received_at.get(&c.ts).copied()))
            .collect::<Result<_>>()?;
    }
    Ok(response)
}

#[cfg(test)]
#[path = "tests/page_delta.rs"]
mod page_delta;

#[cfg(test)]
#[path = "tests/page_control.rs"]
mod page_control;

#[cfg(test)]
#[path = "tests/owner_join.rs"]
mod owner_join;
