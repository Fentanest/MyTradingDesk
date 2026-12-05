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
}
static REQUESTS: LazyLock<Mutex<BTreeMap<(String, String), Entry>>> =
    LazyLock::new(|| Mutex::new(BTreeMap::new()));
pub(super) fn validate(c: &Control) -> Result<()> {
    let now = Utc::now().timestamp_millis();
    if c.owner_id.is_empty()
        || c.request_id.is_empty()
        || c.owner_id.len() > 64
        || c.request_id.len() > 64
        || c.deadline_ms <= now
        || c.deadline_ms.checked_sub(c.started_at_ms) != Some(20_000)
        || c.started_at_ms > now
        || c.deadline_ms - now > 20_000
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
        e.active = false;
        e.stop.send_replace(true);
        e.done.notify_waiters();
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
            tokio::time::timeout_at(deadline_for(&c), notified)
                .await
                .map_err(|_| StatusCode::GATEWAY_TIMEOUT)?;
        }
    }
    Ok(Json(serde_json::json!({"cancelled":true})))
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
    segments::attach_view_owner(&root, &body.owner, body.generation, &body.keys)
        .map(Json).map_err(owner_error)
}

async fn renew_owner(
    State(root): State<String>, Json(body): Json<RenewOwner>,
) -> Result<Json<segments::Renewed>, StatusCode> {
    segments::renew_view_owner(&root, &body.owner, body.generation).map(Json).map_err(owner_error)
}

async fn detach_owner(
    State(root): State<String>, Json(body): Json<DetachOwner>,
) -> Result<Json<segments::Detached>, StatusCode> {
    match (body.owner, body.generation, body.session_prefix) {
        (Some(owner), Some(generation), None) => segments::detach_view_owner(&root, &owner, generation),
        (None, None, Some(prefix)) => segments::detach_view_prefix(&root, &prefix),
        _ => return Err(StatusCode::BAD_REQUEST),
    }.map(Json).map_err(owner_error)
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
