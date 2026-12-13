//! Screen request and view lifetimes. Host/network trust matches the existing internal history route.
use super::*;
use std::sync::Mutex;
use tokio::sync::{watch, Notify};
#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(deny_unknown_fields)]
pub(crate) struct Control {
    pub request_id: String,
    pub owner_id: String,
    pub started_at_ms: i64,
    pub deadline_ms: i64,
}
tokio::task_local! {
    pub(super) static CURRENT: Control;
    pub(super) static PAGE_END: tokio::time::Instant;
}
struct Entry {
    wire: Control,
    stop: watch::Sender<bool>,
    active: bool,
    done: Arc<Notify>,
    // Detached blocking store writes of this request. The cancel ACK waits for them.
    inflight: usize,
    finishing: bool,
}
static REQUESTS: LazyLock<Mutex<BTreeMap<(String, String), Entry>>> =
    LazyLock::new(|| Mutex::new(BTreeMap::new()));
pub(super) fn validate(c: &Control) -> Result<()> {
    validate_wire(c, false)
}
// An elapsed wire keeps the identity and 20 s lifetime checks; only "already
// over" is allowed, because its cancel still has to be confirmed.
fn validate_wire(c: &Control, elapsed: bool) -> Result<()> {
    let now = Utc::now().timestamp_millis();
    if c.owner_id.is_empty()
        || c.request_id.is_empty()
        || c.owner_id.len() > 64
        || c.request_id.len() > 64
        || c.deadline_ms.checked_sub(c.started_at_ms) != Some(20_000)
        || c.started_at_ms > now
        || (!elapsed && (c.deadline_ms <= now || c.deadline_ms - now > 20_000))
    {
        bail!("invalid minute lifetime")
    }
    Ok(())
}
pub(super) fn register(c: &Control, cancel: bool) -> Result<(watch::Receiver<bool>, Arc<Notify>, bool)> {
    validate(c)?;
    let now = Utc::now().timestamp_millis();
    let mut entries = REQUESTS.lock().unwrap_or_else(|e| e.into_inner());
    entries.retain(|_, e| e.wire.deadline_ms > now || e.active);
    let key = (c.owner_id.clone(), c.request_id.clone());
    if let Some(e) = entries.get_mut(&key) {
        if e.wire != *c || !cancel {
            bail!("minute request already registered")
        }
        e.stop.send_replace(true);
        return Ok((e.stop.subscribe(), e.done.clone(), e.active));
    }
    let (stop, rx) = watch::channel(cancel);
    let done = Arc::new(Notify::new());
    entries.insert(
        key,
        Entry {
            wire: c.clone(),
            stop,
            active: !cancel,
            done: done.clone(),
            inflight: 0,
            finishing: false,
        },
    );
    Ok((rx, done, !cancel))
}
pub(super) fn finish(c: &Control) {
    if let Some(e) = REQUESTS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .get_mut(&(c.owner_id.clone(), c.request_id.clone()))
        .filter(|entry| entry.wire == *c)
    {
        e.stop.send_replace(true);
        e.finishing = true;
        if e.inflight == 0 {
            e.active = false;
            e.done.notify_waiters();
        }
    }
}

/// Held by a blocking store write. It outlives a dropped caller future, so the
/// request is not ACKed as stopped (and its coordinate lease is not released,
/// see `hold`) before the write has finished.
pub(super) struct InFlight {
    key: Option<(Control, (String, String))>,
    pub(super) lease: Option<Arc<ownership::Lease>>,
}
impl InFlight {
    pub(super) fn enter() -> Self {
        let lease = ownership::LEASE.try_with(Clone::clone).ok();
        let key = CURRENT.try_with(|c| {
            let k = (c.owner_id.clone(), c.request_id.clone());
            let mut entries = REQUESTS.lock().unwrap_or_else(|e| e.into_inner());
            entries.get_mut(&k).filter(|e| e.wire == *c).map(|e| { e.inflight += 1; (c.clone(), k) })
        }).ok().flatten();
        Self { key, lease }
    }
    /// True when this request was already cancelled before the write started.
    pub(super) fn cancelled(&self) -> bool {
        self.key.as_ref().is_some_and(|(c, k)| {
            REQUESTS.lock().unwrap_or_else(|e| e.into_inner()).get(k)
                .is_some_and(|e| e.wire == *c && *e.stop.borrow())
        })
    }
}
impl Drop for InFlight {
    fn drop(&mut self) {
        // Release the coordinate lease before waking the cancel ACK waiters, so a
        // caller that observed the ACK already finds the lease free.
        drop(self.lease.take());
        if let Some((c, k)) = &self.key {
            if let Some(e) = REQUESTS.lock().unwrap_or_else(|e| e.into_inner()).get_mut(k).filter(|e| e.wire == *c) {
                e.inflight -= 1;
                if e.inflight == 0 && e.finishing {
                    e.active = false;
                    e.done.notify_waiters();
                }
            }
        }
    }
}
pub(super) fn deadline() -> Option<tokio::time::Instant> {
    PAGE_END.try_with(|end| *end).ok().or_else(|| CURRENT.try_with(deadline_for).ok())
}

struct Running(Control);
impl Drop for Running {
    fn drop(&mut self) {
        finish(&self.0)
    }
}
pub(super) async fn controlled(
    c: Control,
    work: impl std::future::Future<Output = Result<Response>>,
) -> Result<Response> {
    let (mut stop, _, _) = register(&c, false)?;
    let _running = Running(c.clone());
    let end = deadline_for(&c);
    // Dropping this owned read future releases only its cache-key guard; no detached worker survives ACK.
    let result = CURRENT
        .scope(c.clone(), async {
            tokio::select! {
                biased;
                _=stop.changed()=>Err(anyhow::anyhow!("minute cancelled")),
                _=tokio::time::sleep_until(end)=>Err(anyhow::anyhow!("minute expired")),
                result=work=>result,
            }
        })
        .await;
    if Utc::now().timestamp_millis() >= c.deadline_ms {
        bail!("minute expired")
    }
    result
}
pub(crate) async fn cancel(Json(c): Json<Control>) -> Result<Json<serde_json::Value>, StatusCode> {
    let admission = super::display_acquisition::ADMISSION.lock().await;
    if super::display_acquisition::detach(&c).await.map_err(|_| StatusCode::BAD_REQUEST)? {
        return Ok(Json(serde_json::json!({"cancelled":true})));
    }
    if c.deadline_ms <= Utc::now().timestamp_millis() {
        // The wire's own work has already reached its deadline. Confirm the stop
        // without opening a gate for it; a never-registered wire stays unknown.
        drop(admission);
        validate_wire(&c, true).map_err(|_| StatusCode::BAD_REQUEST)?;
        let entry = REQUESTS
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .get(&(c.owner_id.clone(), c.request_id.clone()))
            .map(|e| (e.wire == c, e.active, e.done.clone()));
        let Some((same, active, done)) = entry else {
            return Ok(Json(serde_json::json!({"cancelled":true})));
        };
        if !same {
            return Err(StatusCode::BAD_REQUEST);
        }
        if !active {
            return Ok(Json(serde_json::json!({"cancelled":true})));
        }
        // Register the notification before checking active, avoiding a lost completion wakeup.
        let notified = done.notified();
        tokio::pin!(notified);
        notified.as_mut().enable();
        let still_active = REQUESTS
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .get(&(c.owner_id.clone(), c.request_id.clone()))
            .is_some_and(|e| e.active);
        if still_active {
            #[cfg(test)]
            cancel_wait_entered(&c);
            tokio::time::timeout(std::time::Duration::from_secs(5), notified)
                .await
                .map_err(|_| StatusCode::GATEWAY_TIMEOUT)?;
        }
        return Ok(Json(serde_json::json!({"cancelled":true})));
    }
    let (_, done, active) = register(&c, true).map_err(|_| StatusCode::BAD_REQUEST)?;
    drop(admission);
    if active {
        // Register the notification before checking active, avoiding a lost completion wakeup.
        let notified = done.notified();
        tokio::pin!(notified);
        notified.as_mut().enable();
        let still_active = REQUESTS
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .get(&(c.owner_id.clone(), c.request_id.clone()))
            .is_some_and(|e| e.active);
        if still_active {
            #[cfg(test)]
            cancel_wait_entered(&c);
            tokio::time::timeout_at(deadline_for(&c), notified)
                .await
                .map_err(|_| StatusCode::GATEWAY_TIMEOUT)?;
        }
    }
    Ok(Json(serde_json::json!({"cancelled":true})))
}
/// Test-only: signals that `cancel` is about to wait for a running store write.
#[cfg(test)]
pub(super) static CANCEL_WAIT: LazyLock<Mutex<BTreeMap<(String, String), std::sync::mpsc::Sender<()>>>> =
    LazyLock::new(|| Mutex::new(BTreeMap::new()));
#[cfg(test)]
fn cancel_wait_entered(c: &Control) {
    if let Some(tx) = CANCEL_WAIT.lock().unwrap_or_else(|e| e.into_inner()).get(&(c.owner_id.clone(), c.request_id.clone())) {
        let _ = tx.send(());
    }
}
pub(super) fn deadline_for(c: &Control) -> tokio::time::Instant {
    // Capture monotonic before UTC; conversion/processing can only shorten the remaining budget.
    let mono = tokio::time::Instant::now();
    let remaining = DateTime::from_timestamp_millis(c.deadline_ms).unwrap() - Utc::now();
    mono + remaining.to_std().unwrap_or_default()
}

pub(crate) fn owner_routes<S: Clone + Send + Sync + 'static>(root: String) -> axum::Router<S> {
    use axum::routing::{get, post};
    axum::Router::new()
        .route("/api/history-cache/owners/attach", post(attach_owner))
        .route("/api/history-cache/owners/renew", post(renew_owner))
        .route("/api/history-cache/owners/detach", post(detach_owner))
        .route("/api/history-cache/status", get(cache_status))
        .with_state(root)
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct AttachOwner {
    owner: String,
    generation: u64,
    keys: Vec<Key>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct RenewOwner {
    owner: String,
    generation: u64,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct DetachOwner {
    owner: Option<String>,
    generation: Option<u64>,
    session_prefix: Option<String>,
}

async fn attach_owner(
    State(root): State<String>, Json(body): Json<AttachOwner>,
) -> Result<Json<segments::Attached>, StatusCode> {
    off_worker(move || segments::attach_view_owner(&root, &body.owner, body.generation, &body.keys)).await
}

async fn renew_owner(
    State(root): State<String>, Json(body): Json<RenewOwner>,
) -> Result<Json<segments::Renewed>, StatusCode> {
    off_worker(move || segments::renew_view_owner(&root, &body.owner, body.generation)).await
}

async fn detach_owner(
    State(root): State<String>, Json(body): Json<DetachOwner>,
) -> Result<Json<segments::Detached>, StatusCode> {
    match (body.owner, body.generation, body.session_prefix) {
        (Some(owner), Some(generation), None) => off_worker(move || segments::detach_view_owner(&root, &owner, generation)).await,
        (None, None, Some(prefix)) => off_worker(move || segments::detach_view_prefix(&root, &prefix)).await,
        _ => Err(StatusCode::BAD_REQUEST),
    }
}

// Cache protection takes the global store lock and may evict files: keep it off
// the async workers.
async fn off_worker<T: Send + 'static>(
    work: impl FnOnce() -> anyhow::Result<T> + Send + 'static,
) -> Result<Json<T>, StatusCode> {
    match tokio::task::spawn_blocking(work).await {
        Ok(result) => result.map(Json).map_err(owner_error),
        Err(error) => {
            tracing::error!(%error, "history cache protection task failed");
            Err(StatusCode::INTERNAL_SERVER_ERROR)
        }
    }
}

async fn cache_status(State(root): State<String>) -> Json<segments::Status> {
    Json(history_cache_status(&root))
}

fn owner_error(error: anyhow::Error) -> StatusCode {
    if error.is::<segments::InvalidView>() {
        return StatusCode::BAD_REQUEST;
    }
    tracing::error!(%error, "history cache protection update failed");
    StatusCode::INTERNAL_SERVER_ERROR
}

#[derive(Clone, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct HttpRequest {
    #[serde(default)]
    pub retained_snapshot: Option<super::traded_snapshot::Selection>,
    pub key: Key,
    pub from: NaiveDate,
    pub to: NaiveDate,
    pub as_of: DateTime<Utc>,
    pub min_bars: usize,
    #[serde(default, deserialize_with = "some_control")]
    pub control: Option<Control>,
    #[serde(default)]
    pub desk: Option<crate::ls_overseas_chart::desk::DeskHistoryRequest>,
    #[serde(default)]
    pub display_acquisition: Option<super::display_acquisition::Input>,
    #[serde(default)]
    pub call_lane: Option<String>,
    #[serde(default)]
    pub max_pages: Option<usize>,
}
fn some_control<'de, D: serde::Deserializer<'de>>(
    d: D,
) -> std::result::Result<Option<Control>, D::Error> {
    Control::deserialize(d).map(Some)
}
impl HttpRequest {
    pub fn request(&self) -> Request {
        Request {
            key: self.key.clone(),
            from: self.from,
            to: self.to,
            as_of: self.as_of,
            min_bars: self.min_bars,
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn wire(id: &str, started: i64) -> Control {
        Control { request_id: id.into(), owner_id: format!("cancel-{id}"), started_at_ms: started, deadline_ms: started + 20_000 }
    }

    fn insert(c: &Control, active: bool) {
        let (stop, _) = watch::channel(false);
        REQUESTS.lock().unwrap().insert(
            (c.owner_id.clone(), c.request_id.clone()),
            Entry { wire: c.clone(), stop, active, done: Arc::new(Notify::new()), inflight: 0, finishing: false },
        );
    }

    fn remove(c: &Control) {
        REQUESTS.lock().unwrap().remove(&(c.owner_id.clone(), c.request_id.clone()));
    }

    #[tokio::test]
    async fn elapsed_cancel_confirms_without_registering_unknown_or_finished_wires() {
        let now = Utc::now().timestamp_millis();
        let unknown = wire("unknown", now - 40_000);
        assert!(cancel(Json(unknown.clone())).await.is_ok());
        assert!(!REQUESTS.lock().unwrap().contains_key(&(unknown.owner_id.clone(), unknown.request_id.clone())),
            "an elapsed cancel registered a new wire");

        let finished = wire("finished", now - 40_000);
        insert(&finished, false);
        assert!(cancel(Json(finished.clone())).await.is_ok());
        remove(&finished);
    }

    #[tokio::test]
    async fn elapsed_cancel_waits_for_active_work_then_confirms() {
        let now = Utc::now().timestamp_millis();
        let c = wire("active", now - 40_000);
        insert(&c, true);
        let key = (c.owner_id.clone(), c.request_id.clone());
        let finishing = c.clone();
        let release = tokio::spawn(async move {
            tokio::time::sleep(std::time::Duration::from_millis(50)).await;
            finish(&finishing);
        });
        assert!(cancel(Json(c)).await.is_ok());
        assert_eq!(REQUESTS.lock().unwrap().get(&key).map(|e| e.active), Some(false),
            "cancel confirmed before the active work finished");
        release.await.unwrap();
        REQUESTS.lock().unwrap().remove(&key);
    }

    #[tokio::test(start_paused = true)]
    async fn elapsed_cancel_does_not_wait_forever() {
        let now = Utc::now().timestamp_millis();
        let c = wire("stuck", now - 40_000);
        insert(&c, true);
        assert_eq!(cancel(Json(c.clone())).await.unwrap_err(), StatusCode::GATEWAY_TIMEOUT);
        remove(&c);
    }

    #[tokio::test]
    async fn elapsed_cancel_keeps_wire_validation() {
        let now = Utc::now().timestamp_millis();
        let mut shape = wire("shape", now - 40_000);
        shape.deadline_ms += 1;
        assert_eq!(cancel(Json(shape)).await.unwrap_err(), StatusCode::BAD_REQUEST);

        let mut empty = wire("", now - 40_000);
        empty.request_id.clear();
        assert_eq!(cancel(Json(empty)).await.unwrap_err(), StatusCode::BAD_REQUEST);
    }
}
