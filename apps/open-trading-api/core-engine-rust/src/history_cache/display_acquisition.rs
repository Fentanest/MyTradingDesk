//! Same owned read future across two HTTP calls: Rust retains Saved, effective
//! query, cursor/boundary and finalization locals. No provider worker runs idle.
use super::*;
use std::{future::Future, pin::Pin, sync::{Mutex, atomic::{AtomicUsize, Ordering}}};
use tokio::sync::{oneshot, watch, Notify};

#[derive(Clone, Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Input {
    pub request_generation: u64,
    pub continuation: Option<String>,
    // GW registers this server-owned control before calling core; it is never
    // the first browser consumer's control. Shared KIS sends use this entry.
    pub acquisition_control: control::Control,
}
const MAX_ACQUISITIONS: usize = 8;
const PAGE_BYTES: usize = 2 * 1024 * 1024;
const PAGE_ROWS: usize = 500; // LS non-compressed qrycnt; also above KIS page size.
// At most 128 * 500 source rows, one bounded raw page/boundary, snapshots and
// existing MAX_BARS Saved state per slot. Slots reserve this whole allowance.
const MAX_SOURCE_ROWS: usize = provider::MAX_CALLS * PAGE_ROWS;
struct Gate {
    root: String,
    first: Mutex<Option<oneshot::Sender<provider::Batch>>>,
    resume: Notify,
    calls: AtomicUsize,
}
tokio::task_local! { static PAGE: Arc<Gate>; }
pub(super) fn record_call(calls: usize) { let _ = PAGE.try_with(|g| g.calls.store(calls, Ordering::SeqCst)); }
pub(crate) fn active() -> bool { PAGE.try_with(|_| ()).is_ok() }
pub(super) fn capacity() -> provider::Failure {
    provider::Failure { health: Health::QueryFailed, reason: "display_acquisition_capacity" }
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
    if batch.bars.len() + batch.absences.len() > MAX_SOURCE_ROWS
        || batch.observation.as_ref().is_some_and(|o| o.candles.len() > MAX_SOURCE_ROWS) {
        return Err(capacity());
    }
    if let Some(page) = page {
        persist_partial(&gate.root, request, page).map_err(|error| {
            tracing::warn!(%error, "partial history save failed");
            provider::Failure::query()
        })?;
    }
    if calls > 0 {
        let first = gate.first.lock().unwrap().take();
        if let Some(first) = first {
            let _ = first.send(batch.clone());
            gate.resume.notified().await;
        }
    }
    Ok(())
}
// The provider future already owns this coordinate's existing owner permit.
pub(super) fn persist_partial(root: &str, request: &Request, page: &provider::Batch) -> Result<()> {
    if page.bars.is_empty() {
        return Ok(());
    }
    let mut page = page.clone();
    page.pending_before = Some(request.to);
    provider::normalize(root, request, &mut page)?;
    if !page.bars.is_empty() {
        segments::write_received(root, request, &page, None)?;
    }
    Ok(())
}
pub(super) fn persist_received(root: &str, request: &Request, batch: &provider::Batch, pending: Option<NaiveDate>) -> Result<Vec<Candle>> {
    let mut normalized = batch.pending_write();
    normalized.pending_before = pending;
    provider::normalize(root, request, &mut normalized)?;
    let dir = Path::new(root).join("history-cache");
    let path = dir.join(format!("{}.json", request.key.file_id()?));
    if request.key.timeframe == "1m" {
        let coverage = segments::Coverage { from: request.from, to: request.to, as_of: request.as_of,
            complete: pending.is_none() && normalized.failure.is_none() };
        segments::write_received(root, request, &normalized, Some(coverage))?;
        return Ok(load_request(&path, request)?.map_or_else(Vec::new, |saved| saved.bars));
    }
    let previous = load_request(&path, request)?;
    let first_supplied_ts = previous.as_ref().and_then(|s| s.first_supplied_ts);
    let mut received_at = previous.as_ref().map(|s| s.received_at.clone()).unwrap_or_default();
    let mut bars = previous.map(|s| s.bars.into_iter().map(|c| (c.ts, c)).collect::<BTreeMap<_, _>>())
        .unwrap_or_default();
    bars.extend(normalized.bars.iter().map(|(ts,c)|(*ts,*c)));
    let first_supplied_ts = first_supplied_ts.into_iter().chain(bars.keys().next().copied()).min();
    let mut bars = bars.into_values().collect::<Vec<_>>();
    if bars.len() > MAX_BARS { bars.drain(..bars.len() - MAX_BARS); }
    if !bars.is_empty() {
        for ts in normalized.bars.keys() { received_at.remove(ts); }
        received_at.extend(normalized.row_received);
        received_at.retain(|ts, _| bars.binary_search_by_key(ts, |c| c.ts).is_ok());
        save(&dir, &path, &Saved { key: request.key.clone(), bars: bars.clone(),
            pending_before: pending, covered_from: None, first_supplied_ts, krx_finality_version: 0, received_at, })?;
    }
    Ok(bars)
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
struct Consumer { control: control::Control, generation: u64, token: String, timer: Option<tokio::task::AbortHandle> }
impl Drop for Consumer {
    fn drop(&mut self) { if let Some(timer) = &self.timer { timer.abort(); } }
}
struct Run {
    work: Option<Work>,
    first: Option<oneshot::Receiver<provider::Batch>>,
    responses: Vec<Response>,
    consumers: BTreeMap<(String, String), Consumer>,
    running: bool,
}
struct Acquisition {
    id: String,
    binding: String,
    request: Request,
    root: String,
    server: control::Control,
    end: tokio::time::Instant,
    stop: watch::Sender<bool>,
    changed: watch::Sender<u64>,
    gate: Arc<Gate>,
    run: tokio::sync::Mutex<Run>,
}
static ADMISSION: tokio::sync::Mutex<()> = tokio::sync::Mutex::const_new(());
static ACQUISITIONS: LazyLock<Mutex<Vec<Arc<Acquisition>>>> = LazyLock::new(|| Mutex::new(vec![]));
fn consumer_key(c: &control::Control) -> (String, String) { (c.owner_id.clone(), c.request_id.clone()) }
fn opaque() -> String {
    use std::io::Read;
    let mut bytes = [0u8; 32];
    std::fs::File::open("/dev/urandom").and_then(|mut f| f.read_exact(&mut bytes)).expect("OS randomness");
    hex::encode(bytes)
}
fn binding(root: &str, gateway: &str, r: &Request, desk: &Option<crate::ls_overseas_chart::DeskHistoryRequest>) -> Result<String> {
    // Request identity and the original boundary survive calendar updates.
    Ok(crate::calendar_contract::hash(&serde_json::to_vec(&(root, gateway, &r.key, r.from, r.to,
        r.min_bars, r.as_of.timestamp().div_euclid(60), desk))?))
}
impl Acquisition {
    fn envelope(&self, response: &mut Response, consumer: &Consumer, revision: usize) {
        let mut envelope = response.chart_acquisition.clone().unwrap_or(crate::chart_observation::ChartAcquisition {
            contract: "minute_first_page_v1", state: "finished", acquisition_id: self.id.clone(), revision: revision as u8,
            continuation: None, api_authority_before: response.desk_chart_response.as_ref().and_then(|v| v["chart_observation"]["api_authority_before"].as_i64())
                .unwrap_or(self.request.as_of.timestamp().div_euclid(60) * 60),
            request_generation: consumer.generation, deadline_ms: self.server.deadline_ms,
            provider_calls_total: response.provider_calls, display_rows: vec![], complete: false, pagination_complete: false,
        });
        envelope.request_generation = consumer.generation;
        envelope.continuation = (envelope.state == "partial").then(|| consumer.token.clone());
        response.chart_acquisition = Some(envelope);
    }
    fn partial(&self, mut batch: provider::Batch) -> Result<Response> {
        let mut response = Response::new(&self.request);
        response.provider_calls = self.gate.calls.load(Ordering::SeqCst);
        let before = batch.observation.as_ref().and_then(revalidation::boundary_of)
            .unwrap_or(self.request.as_of.timestamp().div_euclid(60) * 60);
        if !batch.bars.is_empty() {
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
        let rows = if self.request.key.timeframe == "1m" {
            batch.bars.into_values().filter(|c| valid_bar(c) && c.ts < before
                && (self.request.key.market != "us" || {
                    let session = crate::us_session::at(c.ts);
                    session.trading_date.parse::<NaiveDate>().is_ok_and(|d| d >= self.request.from && d <= self.request.to)
                        && (self.request.key.all_sessions() || (session.code != "closed" && session.code == self.request.key.session))
                })).collect()
        } else { vec![] };
        response.chart_acquisition = Some(crate::chart_observation::ChartAcquisition {
            contract: "minute_first_page_v1", state: "partial", acquisition_id: self.id.clone(), revision: 1,
            continuation: None, api_authority_before: before, request_generation: 0,
            deadline_ms: self.server.deadline_ms, provider_calls_total: response.provider_calls,
            display_rows: rows, complete: false, pagination_complete: false,
        });
        Ok(response)
    }
    async fn drive(self: Arc<Self>) {
        let (mut work, first) = {
            let mut run = self.run.lock().await;
            (run.work.take().expect("single driver"), run.first.take())
        };
        let mut stop = self.stop.subscribe();
        let result = {
            let step = async {
                if let Some(mut first) = first {
                    tokio::select! { biased;
                        result = &mut work => result.map(|r| (r, false)),
                        batch = &mut first => self.partial(batch.context("display checkpoint lost")?).map(|r| (r, true)),
                    }
                } else { (&mut work).await.map(|r| (r, false)) }
            };
            let stopped = *stop.borrow();
            if stopped { Err(anyhow::anyhow!("minute cancelled")) } else { tokio::select! { biased;
                _ = stop.changed() => Err(anyhow::anyhow!("minute cancelled")),
                _ = tokio::time::sleep_until(self.end) => Err(anyhow::anyhow!("minute expired")),
                result = step => result,
            }}
        };
        let mut run = self.run.lock().await;
        match result {
            Ok((r, true)) => { run.work = Some(work); run.responses.push(r); }
            other => {
                drop(work); // release owner/send permits before notification/ACK
                let mut r = other.map(|(r, _)| r).unwrap_or_else(|_| Response::new(&self.request).fail(Health::QueryFailed, "display_acquisition_stopped"));
                r.provider_calls = r.provider_calls.max(self.gate.calls.load(Ordering::SeqCst));
                if !r.verified {
                    let mut bars = run.responses.iter().flat_map(|r| &r.bars)
                        .map(|b| (b.candle.ts, b.clone())).collect::<BTreeMap<_, _>>();
                    {
                        let path = Path::new(&self.root).join("history-cache")
                            .join(format!("{}.json", self.request.key.file_id().expect("validated key")));
                        match load_request(&path, &self.request) {
                            Ok(Some(saved)) => for c in saved.bars {
                                if provider::bar_date(&self.request.key, c.ts).is_ok_and(|d|
                                    (self.request.from..=self.request.to).contains(&d)) {
                                    if let Ok(bar) = observed_bar_received(&self.request, c, saved.received_at.get(&c.ts).copied()) {
                                        bars.insert(c.ts, bar);
                                    }
                                }
                            },
                            Err(error) => tracing::warn!(%error, "partial history reload failed"),
                            _ => (),
                        }
                    }
                    bars.extend(r.bars.into_iter().map(|b| (b.candle.ts, b)));
                    r.bars = bars.into_values().collect();
                    let mut e = run.responses.first().and_then(|r| r.chart_acquisition.clone())
                        .unwrap_or_else(|| self.partial(provider::Batch::default()).expect("empty partial").chart_acquisition.unwrap());
                    e.state = if tokio::time::Instant::now() >= self.end { "expired" } else { "failed" };
                    e.revision = (run.responses.len() + 1) as u8;
                    e.provider_calls_total = r.provider_calls;
                    r.chart_acquisition = Some(e);
                }
                run.responses.push(r);
            }
        }
        run.running = false;
        self.changed.send_modify(|v| *v += 1);
    }
    async fn close(&self) {
        self.stop.send_replace(true);
        let mut changed = self.changed.subscribe();
        loop {
            let mut run = self.run.lock().await;
            if !run.running { run.work.take(); run.first.take(); break; }
            drop(run); let _ = changed.changed().await;
        }
        control::finish(&self.server);
    }
}

pub(super) async fn detach(c: &control::Control) -> Result<bool> { detach_inner(c, false).await }
async fn detach_inner(c: &control::Control, from_timer: bool) -> Result<bool> {
    let entries = ACQUISITIONS.lock().unwrap().clone();
    for a in entries {
        let mut run = a.run.lock().await;
        if consumer_key(c) == consumer_key(&a.server) {
            anyhow::ensure!(a.server == *c, "server control mismatch");
            a.stop.send_replace(true);
            for consumer in run.consumers.values() { control::finish(&consumer.control); }
            run.consumers.clear(); drop(run);
            a.close().await;
            ACQUISITIONS.lock().unwrap().retain(|e| e.id != a.id);
            return Ok(true);
        }
        if let Some(consumer) = run.consumers.get(&consumer_key(c)) {
            anyhow::ensure!(consumer.control == *c, "minute control mismatch");
            let mut removed = run.consumers.remove(&consumer_key(c)).unwrap();
            if from_timer { removed.timer.take(); }
            drop(removed);
            let last = run.consumers.is_empty();
            if last { a.stop.send_replace(true); }
            drop(run);
            control::finish(c);
            a.changed.send_modify(|v| *v += 1);
            if last { a.close().await; ACQUISITIONS.lock().unwrap().retain(|e| e.id != a.id); }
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
    anyhow::ensure!(r.key.timeframe.ends_with('m') && !r.key.index(), "display requires stock minute");
    anyhow::ensure!(consumer_key(consumer) != consumer_key(&option.acquisition_control), "server control must be independent");
    anyhow::ensure!(consumer.deadline_ms > Utc::now().timestamp_millis()
        && option.acquisition_control.deadline_ms > Utc::now().timestamp_millis(), "acquisition expired");
    control::validate(consumer)?;
    control::validate(&option.acquisition_control)?;
    let binding = binding(&state.data_root, &state.gateway_internal_url, &r, &input.desk)?;
    let entries = ACQUISITIONS.lock().unwrap().clone();
    let mut found = None;
    for a in entries {
        if option.continuation.is_some() {
            let run = a.run.lock().await;
            if run.consumers.get(&consumer_key(consumer)).is_some_and(|c| Some(&c.token) == option.continuation.as_ref()) {
                anyhow::ensure!(a.binding == binding && a.server == option.acquisition_control, "continuation scope mismatch");
                found = Some(a.clone()); break;
            }
        } else if a.binding == binding && a.end > tokio::time::Instant::now() && !*a.stop.borrow() {
            anyhow::ensure!(a.server == option.acquisition_control, "shared acquisition control mismatch");
            found = Some(a); break;
        }
    }
    if option.continuation.is_some() && found.is_none() { bail!("acquisition unavailable"); }
    let a = if let Some(a) = found { a } else {
        let (tx, rx) = oneshot::channel();
        let gate = Arc::new(Gate { root: state.data_root.clone(), first: Mutex::new(Some(tx)), resume: Notify::new(), calls: AtomicUsize::new(0) });
        let (stop, _) = watch::channel(false); let (changed, _) = watch::channel(0);
        let server = option.acquisition_control.clone();
        anyhow::ensure!(server.deadline_ms <= consumer.deadline_ms, "acquisition may not extend original deadline");
        let end = control::deadline_for(&server);
        let owned_state = state.clone(); let request = r.clone(); let desk = input.desk.clone(); let page = gate.clone();
        #[cfg(test)]
        let fixture_client = provider::coordinator();
        let work: Work = Box::pin(control::controlled(server.clone(), PAGE.scope(page, async move {
            let mut response = fetch_chart(&owned_state, &request, false).await?;
            if let (Some(desk), Some(observation)) = (desk, response.observation.take()) {
                response.desk_chart_response = Some(crate::ls_overseas_chart::render_history_observation(&owned_state,
                    &request, desk, observation, response.observation_check.take()).await);
            }
            Ok(response)
        })));
        #[cfg(test)]
        let work: Work = if let Some(client) = fixture_client { Box::pin(provider::TEST_COORDINATOR.scope(client, work)) } else { work };
        let a = Arc::new(Acquisition { id: opaque(), binding, request: r, root: state.data_root.clone(), server, end,
            gate, stop, changed, run: tokio::sync::Mutex::new(Run { work: Some(work), first: Some(rx),
                responses: vec![], consumers: BTreeMap::new(), running: false }) });
        { let mut entries = ACQUISITIONS.lock().unwrap();
            // Reservation precedes all provider work. No active state eviction.
            anyhow::ensure!(entries.len() < MAX_ACQUISITIONS, "display acquisition capacity");
            anyhow::ensure!(!entries.iter().any(|e| e.binding == a.binding), "concurrent start; reuse acquisition");
            entries.push(a.clone());
        }
        let expiry = Arc::downgrade(&a);
        let expiry_end = a.end;
        tokio::spawn(async move {
            tokio::time::sleep_until(expiry_end).await;
            if let Some(expiry) = expiry.upgrade() {
                expiry.close().await;
                ACQUISITIONS.lock().unwrap().retain(|e| e.id != expiry.id);
            }
        });
        a
    };
    drop(admission);
    anyhow::ensure!(a.end > tokio::time::Instant::now(), "acquisition expired");
    anyhow::ensure!(!*a.stop.borrow(), "acquisition cancelled");
    let mut run = a.run.lock().await;
    anyhow::ensure!(!*a.stop.borrow(), "acquisition cancelled");
    if let Some(c) = run.consumers.get(&consumer_key(consumer)) {
        anyhow::ensure!(c.control == *consumer && c.generation == option.request_generation, "consumer mismatch");
    } else {
        anyhow::ensure!(option.continuation.is_none(), "consumer detached");
        anyhow::ensure!(run.consumers.len() < 1024, "display consumer capacity");
        control::register(consumer, false)?;
        let c = consumer.clone();
        let timer = tokio::spawn(async move { tokio::time::sleep_until(control::deadline_for(&c)).await; let _ = detach_inner(&c, true).await; });
        run.consumers.insert(consumer_key(consumer), Consumer { control: consumer.clone(),
            generation: option.request_generation, token: opaque(), timer: Some(timer.abort_handle()) });
    }
    let target = if option.continuation.is_some() { 2 } else { 1 };
    loop {
        anyhow::ensure!(a.end > tokio::time::Instant::now(), "acquisition expired");
        anyhow::ensure!(!*a.stop.borrow() && run.consumers.contains_key(&consumer_key(consumer)), "consumer detached");
        let finished = run.responses.last().is_some_and(|r| r.chart_acquisition.as_ref().is_none_or(|e| e.state != "partial"));
        if run.responses.len() >= target || finished {
            let revision = if finished { run.responses.len() } else { target };
            let mut response = run.responses[revision - 1].clone();
            a.envelope(&mut response, &run.consumers[&consumer_key(consumer)], revision);
            return Ok(response);
        }
        let mut changed = a.changed.subscribe();
        if !run.running {
            run.running = true;
            if target == 2 { a.gate.resume.notify_one(); }
            tokio::spawn(a.clone().drive());
        }
        drop(run);
        tokio::select! {
            _ = changed.changed() => (),
            _ = tokio::time::sleep_until(control::deadline_for(consumer)) => { detach(consumer).await?; bail!("acquisition expired"); }
        }
        run = a.run.lock().await;
    }
}

// A stopped HTTP consumer may still read rows checkpointed by its owned query.
pub(super) fn received_after_expiry(root: &str, request: &Request) -> Result<Response> {
    let mut response = Response::new(request).fail(Health::QueryFailed, "history_consumer_expired");
    let path = Path::new(root).join("history-cache").join(format!("{}.json", request.key.file_id()?));
    if let Some(saved) = load_request(&path, request)? {
        response.bars = saved.bars.into_iter().filter(|c|
            c.ts <= request.as_of.timestamp() && provider::bar_date(&request.key, c.ts).is_ok_and(|d| (request.from..=request.to).contains(&d)))
            .map(|c| observed_bar_received(request, c, saved.received_at.get(&c.ts).copied()))
            .collect::<Result<_>>()?;
    }
    Ok(response)
}

#[cfg(test)]
#[path = "tests/page_delta.rs"]
mod page_delta;
