//! LS execution notices shared by every live LS job.
//!
//! `FILL_NOTICE_SOURCE=socket` retains the F1 order-key socket and its one-session
//! semaphore. `gateway` consumes the internal, HMAC-authenticated fill SSE without
//! an LS session. Both sources publish the same Registered/Rejected/Notice/Closed
//! events. Every job still accepts only its own fills (`build_owned_native_event`)
//! and the independent REST reconciliation loop covers gaps in this lossy channel.
//!
//! The first subscriber opens the selected source. The last subscriber closes
//! it; a broken source reaches every subscriber and the existing supervisor
//! retries with backoff. SSE `body` can contain account data and is never logged.
//! Gateway seq dedupe is per SSE connection: replay after reconnect may deliver
//! the same fill again. The durable fill ID ledger is the final dedupe boundary.

use std::collections::{BTreeMap, BTreeSet, VecDeque};
use std::future::Future;
use std::pin::Pin;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, OnceLock, Weak};
use std::time::Duration;

use futures::{SinkExt, StreamExt};
use hmac::{Hmac, Mac};
use serde_json::{json, Value};
use sha2::Sha256;
use tokio::sync::{broadcast, mpsc};
use tokio::task::JoinHandle;
use tokio_tungstenite::{connect_async, tungstenite::Message};

/// Sessions core may hold on the LS order key (3 per key − the feed's 2).
pub(super) const LS_FILL_SESSION_BUDGET: usize = 1;
const LS_FILL_BROADCAST_CAPACITY: usize = 1024;
const GATEWAY_HEARTBEAT_TIMEOUT: Duration = Duration::from_secs(15);
const GATEWAY_SSE_FRAME_LIMIT: usize = 1_048_576;
const GATEWAY_PATH: &str = "/internal/fills/stream";
const LS_TOKEN_REJECTED: &str = "LS fill websocket token rejected: IGW00121";
/// LS acknowledges an account registration (tr_type "1") with tr_cd null
/// (production probe 2026-09-26), so the socket source keeps one account
/// registration outstanding and attributes the ACK to it. A missing ACK frees
/// the slot after this bound and reports the TR as unconfirmed.
const LS_ACCOUNT_ACK_TIMEOUT: Duration = Duration::from_secs(5);
/// The only LS account TRs that carry stock fills the ledger consumes.
pub(super) const LS_FILL_TRS: [&str; 2] = ["SC1", "AS1"];
/// LS account TRs the feed also registers (F2-18) that are never fills for
/// the stock ledger: accepted/modified/cancelled/rejected/futures response,
/// and the futures fills C01/TC3 that have no core ledger. The feed drops
/// them; if one still arrives here it is ignored, never parsed as a fill.
pub(super) const LS_NON_FILL_ACCOUNT_TRS: [&str; 14] = [
    "SC0", "SC2", "SC3", "SC4", "AS0", "AS2", "AS3", "AS4", "O01", "C01", "H01", "TC1", "TC2",
    "TC3",
];

fn is_ls_fill_tr(tr_cd: &str) -> bool {
    LS_FILL_TRS.contains(&tr_cd)
}
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum FillNoticeMode {
    Socket,
    Gateway,
}

pub(crate) fn fill_notice_mode() -> Result<FillNoticeMode, String> {
    static MODE: OnceLock<Result<FillNoticeMode, String>> = OnceLock::new();
    MODE.get_or_init(|| match std::env::var("FILL_NOTICE_SOURCE").as_deref() {
        Ok("gateway") => Ok(FillNoticeMode::Gateway),
        Ok("socket") | Err(_) => Ok(FillNoticeMode::Socket),
        Ok(_) => Err("FILL_NOTICE_SOURCE must be socket or gateway".into()),
    })
    .clone()
}

enum FillSource {
    SocketSource,
    GatewaySource(GatewaySource),
    #[cfg(test)]
    GatewayTestSource(&'static str, Mutex<Option<Result<FillByteStream, String>>>),
    Invalid(String),
}

#[derive(Clone)]
struct GatewaySource {
    provider: &'static str,
    url: String,
    secret: Vec<u8>,
    client: reqwest::Client,
}

impl GatewaySource {
    fn from_env(provider: &'static str) -> Result<Self, String> {
        let base = std::env::var("API_GATEWAY_INTERNAL_URL")
            .ok()
            .filter(|value| !value.trim().is_empty())
            .unwrap_or_else(|| "http://api-gateway:2997".to_string());
        let path = std::env::var("FILL_STREAM_SECRET_FILE")
            .map_err(|_| "FILL_STREAM_SECRET_FILE is required for gateway fills".to_string())?;
        let secret = std::fs::read(path)
            .map_err(|_| "fill stream secret file could not be read".to_string())?;
        if secret.len() < 32 {
            return Err("fill stream secret file is too short".to_string());
        }
        Ok(Self {
            url: format!(
                "{}{}?{}",
                base.trim_end_matches('/'),
                GATEWAY_PATH,
                format_args!("provider={provider}")
            ),
            provider,
            secret,
            client: crate::net_egress::ipv4_client_builder()
                .redirect(reqwest::redirect::Policy::none())
                .build()
                .map_err(|_| "fill stream HTTP client could not be built".to_string())?,
        })
    }

    fn signed_request(&self) -> Result<reqwest::RequestBuilder, String> {
        let timestamp = chrono::Utc::now().timestamp().to_string();
        let signature = sign_fill_stream(&self.secret, self.provider, &timestamp)?;
        Ok(self
            .client
            .get(&self.url)
            .header("X-Fill-Timestamp", timestamp)
            .header("X-Fill-Signature", signature))
    }
}

fn sign_fill_stream(secret: &[u8], provider: &str, timestamp: &str) -> Result<String, String> {
    let message = format!("GET\n{GATEWAY_PATH}\nprovider={provider}\n{timestamp}");
    let mut mac = Hmac::<Sha256>::new_from_slice(secret)
        .map_err(|_| "fill stream HMAC key is invalid".to_string())?;
    mac.update(message.as_bytes());
    Ok(hex::encode(mac.finalize().into_bytes()))
}

#[derive(Clone, Debug)]
pub(super) enum LsFillEvent {
    Registered(String),
    /// The registration was sent but no ACK arrived (LS silence). This is not
    /// a rejection and not a registration: the job stays unconfirmed and its
    /// independent REST reconciliation keeps running.
    Unconfirmed(String),
    ClosedTR {
        tr_cd: String,
        code: String,
    },
    Rejected {
        tr_cd: String,
        code: String,
        message: String,
    },
    Notice {
        doc: Arc<Value>,
        // The fill runtime consumes the broker document; transport diagnostics
        // and fixtures retain the gateway metadata on the event boundary.
        #[allow(dead_code)]
        metadata: Option<FillNoticeMetadata>,
    },
    Closed(String),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct FillNoticeMetadata {
    pub(super) seq: u64,
    pub(super) session_id: String,
    pub(super) recv_ts: i64,
}

struct Connection {
    tx: broadcast::Sender<LsFillEvent>,
    register: mpsc::UnboundedSender<String>,
    requested: Arc<Mutex<BTreeSet<String>>>,
    registered: Arc<Mutex<BTreeSet<String>>>,
    closed: Arc<AtomicBool>,
    task: Mutex<Option<JoinHandle<()>>>,
}

impl Drop for Connection {
    fn drop(&mut self) {
        // The last subscriber left: close the socket and free the session.
        if let Some(task) = self.task.lock().ok().and_then(|mut task| task.take()) {
            task.abort();
        }
    }
}

impl Connection {
    fn request(&self, tr_cd: &str) {
        let mut requested = self.requested.lock().unwrap_or_else(|e| e.into_inner());
        if requested.insert(tr_cd.to_string()) {
            let _ = self.register.send(tr_cd.to_string());
        }
    }
}

pub(super) struct LsFillSubscription {
    pub(super) rx: broadcast::Receiver<LsFillEvent>,
    /// The TR was already acknowledged on the shared source before this
    /// subscriber joined, so no Registered event will follow for it.
    pub(super) already_registered: bool,
    _connection: Arc<Connection>,
}

pub(super) struct LsFillHub {
    current: tokio::sync::Mutex<Weak<Connection>>,
    sessions: Arc<tokio::sync::Semaphore>,
    // Kept until central feedback succeeds, including across failed issuance.
    // Never part of events, diagnostics or Debug output.
    rejected_token: Arc<Mutex<Option<String>>>,
    socket_sessions: Option<Arc<crate::ls_socket_sessions::SocketSessions>>,
    source: FillSource,
}

impl LsFillHub {
    pub(super) fn new() -> Self {
        Self::new_for_provider("ls")
    }

    fn new_for_provider(provider: &'static str) -> Self {
        let source = match fill_notice_mode() {
            Ok(FillNoticeMode::Gateway) => GatewaySource::from_env(provider)
                .map(FillSource::GatewaySource)
                .unwrap_or_else(FillSource::Invalid),
            Ok(FillNoticeMode::Socket) => FillSource::SocketSource,
            Err(error) => FillSource::Invalid(error),
        };
        let mut hub = Self::with_source(source);
        if provider == "ls" && matches!(&hub.source, FillSource::SocketSource) {
            match crate::ls_coordinator::Client::from_env().ok_or_else(|| "LS central socket control unavailable".to_string())
                .and_then(crate::ls_socket_sessions::SocketSessions::new) {
                Ok(sessions) => hub.socket_sessions=Some(sessions),
                Err(error) => hub.source=FillSource::Invalid(error),
            }
        }
        hub
    }

    fn with_source(source: FillSource) -> Self {
        Self {
            current: tokio::sync::Mutex::new(Weak::new()),
            sessions: Arc::new(tokio::sync::Semaphore::new(LS_FILL_SESSION_BUDGET)),
            rejected_token: Arc::new(Mutex::new(None)),
            socket_sessions: None, // Pure fixture constructor; production binds above.
            source,
        }
    }

    #[cfg(test)]
    pub(super) fn with_gateway_test_stream(provider: &'static str, stream: FillByteStream) -> Self {
        Self::with_source(FillSource::GatewayTestSource(
            provider,
            Mutex::new(Some(Ok(stream))),
        ))
    }

    pub(super) fn rejected_token(&self) -> Option<String> {
        self.rejected_token
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone()
    }

    pub(super) fn source_label(&self) -> &'static str {
        match &self.source {
            FillSource::GatewaySource(_) => "gateway SSE",
            #[cfg(test)]
            FillSource::GatewayTestSource(_, _) => "gateway SSE",
            FillSource::SocketSource | FillSource::Invalid(_) => "shared socket",
        }
    }

    /// Joins the shared source for `tr_cd`, opening it when none is live.
    /// `token` is awaited only when a socket must be opened.
    pub(super) async fn subscribe<F>(
        &self,
        ws_url: &str,
        tr_cd: &str,
        token: F,
    ) -> Result<LsFillSubscription, String>
    where
        F: Future<Output = Result<String, String>>,
    {
        let mut current = self.current.lock().await;
        if let Some(connection) = current.upgrade() {
            if !connection.closed.load(Ordering::SeqCst) {
                let rx = connection.tx.subscribe();
                let was_requested = connection
                    .requested
                    .lock()
                    .unwrap_or_else(|e| e.into_inner())
                    .contains(tr_cd);
                connection.request(tr_cd);
                if was_requested && !matches!(&self.source, FillSource::SocketSource) {
                    let _ = connection.register.send(tr_cd.to_string());
                }
                let already_registered = connection
                    .registered
                    .lock()
                    .unwrap_or_else(|e| e.into_inner())
                    .contains(tr_cd);
                return Ok(LsFillSubscription {
                    rx,
                    already_registered,
                    _connection: connection,
                });
            }
        }
        if let FillSource::Invalid(error) = &self.source {
            return Err(error.clone());
        }
        // Only the socket holds an LS session and needs a websocket token.
        let socket_auth = if matches!(&self.source, FillSource::SocketSource) {
            let permit = self
                .sessions
                .clone()
                .try_acquire_owned()
                .map_err(|_| "체결통보 재연결 대기".to_string())?;
            let reservation = match &self.socket_sessions {
                Some(sessions) => Some(sessions.reserve().await?),
                None => None,
            };
            let token = token.await?;
            {
                let mut rejected = self
                    .rejected_token
                    .lock()
                    .unwrap_or_else(|e| e.into_inner());
                if rejected.as_deref() == Some(token.as_str()) {
                    return Err("LS fill token refresh returned the rejected token".into());
                }
                *rejected = None;
            }
            Some((token, permit, reservation))
        } else {
            None
        };
        let (tx, _) = broadcast::channel(LS_FILL_BROADCAST_CAPACITY);
        let (register, register_rx) = mpsc::unbounded_channel();
        let connection = Arc::new(Connection {
            tx: tx.clone(),
            register,
            requested: Arc::new(Mutex::new(BTreeSet::new())),
            registered: Arc::new(Mutex::new(BTreeSet::new())),
            closed: Arc::new(AtomicBool::new(false)),
            task: Mutex::new(None),
        });
        let rx = tx.subscribe();
        connection.request(tr_cd);
        let task = match &self.source {
            FillSource::SocketSource => {
                let (token, permit, reservation) = socket_auth.expect("socket auth prepared");
                tokio::spawn(run_connection(
                    ws_url.to_string(),
                    token,
                    tx,
                    register_rx,
                    connection.requested.clone(),
                    connection.registered.clone(),
                    connection.closed.clone(),
                    self.rejected_token.clone(),
                    reservation,
                    permit,
                ))
            }
            FillSource::GatewaySource(source) => tokio::spawn(run_gateway_connection(
                source.clone(),
                tx,
                register_rx,
                connection.requested.clone(),
                connection.registered.clone(),
                connection.closed.clone(),
            )),
            #[cfg(test)]
            FillSource::GatewayTestSource(provider, stream) => {
                let stream = stream
                    .lock()
                    .unwrap_or_else(|e| e.into_inner())
                    .take()
                    .ok_or_else(|| "test fill stream already consumed".to_string())?;
                match stream {
                    Ok(stream) => tokio::spawn(run_gateway_stream_connection(
                        stream,
                        provider,
                        tx,
                        register_rx,
                        connection.requested.clone(),
                        connection.registered.clone(),
                        connection.closed.clone(),
                    )),
                    Err(error) => {
                        let closed = connection.closed.clone();
                        tokio::spawn(async move { emit_gateway_closed(&tx, &closed, error) })
                    }
                }
            }
            FillSource::Invalid(_) => unreachable!("invalid source was returned above"),
        };
        *connection.task.lock().unwrap_or_else(|e| e.into_inner()) = Some(task);
        *current = Arc::downgrade(&connection);
        Ok(LsFillSubscription {
            rx,
            already_registered: false,
            _connection: connection,
        })
    }
}

pub(super) fn ls_fill_hub() -> &'static LsFillHub {
    static HUB: OnceLock<LsFillHub> = OnceLock::new();
    HUB.get_or_init(LsFillHub::new)
}

pub(super) fn kis_fill_hub() -> &'static LsFillHub {
    static HUB: OnceLock<LsFillHub> = OnceLock::new();
    HUB.get_or_init(|| LsFillHub::new_for_provider("kis"))
}

#[allow(clippy::too_many_arguments)]
async fn run_connection(
    ws_url: String,
    token: String,
    tx: broadcast::Sender<LsFillEvent>,
    mut register_rx: mpsc::UnboundedReceiver<String>,
    requested: Arc<Mutex<BTreeSet<String>>>,
    registered: Arc<Mutex<BTreeSet<String>>>,
    closed: Arc<AtomicBool>,
    rejected_token: Arc<Mutex<Option<String>>>,
    mut reservation: Option<crate::ls_socket_sessions::SocketReservation>,
    _permit: tokio::sync::OwnedSemaphorePermit,
) {
    let error = serve(
        &ws_url,
        &token,
        &tx,
        &mut register_rx,
        &requested,
        &registered,
        reservation.as_mut(),
    )
    .await;
    if error == LS_TOKEN_REJECTED {
        *rejected_token.lock().unwrap_or_else(|e| e.into_inner()) = Some(token);
    }
    closed.store(true, Ordering::SeqCst);
    let _ = tx.send(LsFillEvent::Closed(error));
}

type FillSocket = tokio_tungstenite::WebSocketStream<tokio_tungstenite::MaybeTlsStream<tokio::net::TcpStream>>;
struct ReservedSocket<'a> {
    socket:Option<FillSocket>,
    reservation:Option<&'a mut crate::ls_socket_sessions::SocketReservation>,
}
impl std::ops::Deref for ReservedSocket<'_> {
    type Target=FillSocket;
    fn deref(&self)->&FillSocket {self.socket.as_ref().expect("live socket")}
}
impl std::ops::DerefMut for ReservedSocket<'_> {
    fn deref_mut(&mut self)->&mut FillSocket {self.socket.as_mut().expect("live socket")}
}
impl Drop for ReservedSocket<'_> {
    fn drop(&mut self) {
        // Drop the unique TCP/TLS owner before publishing a completed close.
        drop(self.socket.take());
        if let Some(lease)=self.reservation.as_deref_mut() {lease.socket_closed();}
    }
}

async fn serve(
    ws_url: &str,
    token: &str,
    tx: &broadcast::Sender<LsFillEvent>,
    register_rx: &mut mpsc::UnboundedReceiver<String>,
    requested: &Mutex<BTreeSet<String>>,
    registered: &Mutex<BTreeSet<String>>,
    mut reservation: Option<&mut crate::ls_socket_sessions::SocketReservation>,
) -> String {
    let (socket, _) = match connect_async(ws_url).await {
        Ok(connected) => connected,
        Err(error) => return format!("LS fill websocket connect failed: {error}"),
    };
    if let Some(lease) = reservation.as_deref_mut() { lease.opened(); }
    let mut socket = ReservedSocket { socket:Some(socket), reservation };
    // Account registrations are serialized: the ACK names no TR. After the
    // first missed ACK on this socket, anonymous ACKs are ambiguous (a late
    // ACK of the timed-out TR looks like the next TR's): nothing is attributed
    // until reconnect and later TRs are confirmed only by their own data frame.
    let mut queue = VecDeque::<String>::new();
    let mut outstanding: Option<(String, tokio::time::Instant)> = None;
    let mut ambiguous = false;
    loop {
        while (ambiguous || outstanding.is_none()) && !queue.is_empty() {
            let tr_cd = queue.pop_front().expect("checked non-empty");
            let frame = json!({
                "header": {"token": token, "tr_type": "1"},
                "body": {"tr_cd": tr_cd, "tr_key": ""}
            });
            if let Err(error) = socket.send(Message::Text(frame.to_string())).await {
                return format!("LS {tr_cd} register failed: {error}");
            }
            if ambiguous {
                if !registered
                    .lock()
                    .unwrap_or_else(|e| e.into_inner())
                    .contains(&tr_cd)
                {
                    let _ = tx.send(LsFillEvent::Unconfirmed(tr_cd));
                }
            } else {
                outstanding = Some((tr_cd, tokio::time::Instant::now() + LS_ACCOUNT_ACK_TIMEOUT));
            }
        }
        let deadline = outstanding.as_ref().map(|(_, at)| *at);
        tokio::select! {
            tr_cd = register_rx.recv() => {
                let Some(tr_cd) = tr_cd else {
                    return "LS fill hub stopped".to_string();
                };
                queue.push_back(tr_cd);
            }
            _ = async { tokio::time::sleep_until(deadline.expect("guarded")).await }, if deadline.is_some() => {
                if let Some((tr_cd, _)) = outstanding.take() {
                    ambiguous = true;
                    tracing::warn!(tr_cd, "LS fill socket account ACK missing; ACK attribution disabled until reconnect");
                    // The deadline only bounds ACK attribution. A TR already
                    // confirmed by its data frame is never demoted (F218-R3).
                    if !registered
                        .lock()
                        .unwrap_or_else(|e| e.into_inner())
                        .contains(&tr_cd)
                    {
                        let _ = tx.send(LsFillEvent::Unconfirmed(tr_cd));
                    }
                }
            }
            message = socket.next() => {
                let text = match message {
                    None => return "LS fill websocket closed".to_string(),
                    Some(Err(error)) => return format!("LS fill websocket read failed: {error}"),
                    Some(Ok(Message::Text(text))) => text,
                    Some(Ok(_)) => continue,
                };
                let doc: Value = match serde_json::from_str(&text) {
                    Ok(doc) => doc,
                    Err(error) => return format!("LS fill websocket JSON is invalid: {error}"),
                };
                // A token rejection concerns the socket, even with a nonempty
                // body, no outstanding TR, or ambiguous anonymous ACKs.
                if header_text(&doc, "rsp_cd") == "IGW00121" {
                    let _ = socket.close(None).await;
                    return LS_TOKEN_REJECTED.to_string();
                }
                let body_empty = doc
                    .get("body")
                    .and_then(Value::as_object)
                    .is_none_or(|body| body.is_empty());
                let named = header_text(&doc, "tr_cd");
                if !body_empty {
                    // Only stock fill TRs reach the ledger path; any other
                    // account TR frame is ignored here, never parsed.
                    if !is_ls_fill_tr(&named) {
                        tracing::debug!(tr_cd = %named, "LS fill socket non-fill frame ignored");
                        continue;
                    }
                    // A data frame proves the registration even without an ACK.
                    if registered
                        .lock()
                        .unwrap_or_else(|e| e.into_inner())
                        .insert(named.clone())
                    {
                        let _ = tx.send(LsFillEvent::Registered(named.clone()));
                    }
                    let _ = tx.send(LsFillEvent::Notice {
                        doc: Arc::new(doc),
                        metadata: None,
                    });
                    continue;
                }
                let code = header_text(&doc, "rsp_cd");
                let tr_type = header_text(&doc, "tr_type");
                if ambiguous {
                    // Success and failure alike are unattributable (F218-R1).
                    tracing::warn!(tr_type = %tr_type, rsp_cd = %code, "LS fill socket ACK ignored: ambiguous after an ACK timeout");
                    continue;
                }
                // Attribute only to the outstanding registration: production ACKs
                // carry tr_cd null and tr_type "1"; a named tr_cd must match.
                let attributed = match &outstanding {
                    Some((tr_cd, _))
                        if !code.is_empty()
                            && (named.is_empty() || named == *tr_cd)
                            && (tr_type.is_empty() || tr_type == "1") =>
                    {
                        Some(tr_cd.clone())
                    }
                    _ => None,
                };
                let Some(tr_cd) = attributed else {
                    tracing::debug!(tr_type = %tr_type, rsp_cd = %code, "LS fill socket ACK ignored: nothing attributable outstanding");
                    continue;
                };
                outstanding = None;
                if code == "00000" {
                    registered
                        .lock()
                        .unwrap_or_else(|e| e.into_inner())
                        .insert(tr_cd.clone());
                    let _ = tx.send(LsFillEvent::Registered(tr_cd));
                } else {
                    // Forget the request so the next subscriber asks again.
                    requested
                        .lock()
                        .unwrap_or_else(|e| e.into_inner())
                        .remove(&tr_cd);
                    let _ = tx.send(LsFillEvent::Rejected {
                        tr_cd,
                        code,
                        message: header_text(&doc, "rsp_msg"),
                    });
                }
            }
        }
    }
}

fn header_text(doc: &Value, field: &str) -> String {
    doc.get("header")
        .and_then(|header| header.get(field))
        .and_then(Value::as_str)
        .unwrap_or_default()
        .trim()
        .to_string()
}

pub(super) type FillByteStream =
    Pin<Box<dyn futures::Stream<Item = Result<Vec<u8>, String>> + Send>>;

async fn run_gateway_connection(
    source: GatewaySource,
    tx: broadcast::Sender<LsFillEvent>,
    register_rx: mpsc::UnboundedReceiver<String>,
    requested: Arc<Mutex<BTreeSet<String>>>,
    registered: Arc<Mutex<BTreeSet<String>>>,
    closed: Arc<AtomicBool>,
) {
    let error = match source.signed_request() {
        Err(error) => error,
        Ok(request) => {
            match tokio::time::timeout(GATEWAY_HEARTBEAT_TIMEOUT, request.send()).await {
                Err(_) => "fill stream connect timed out".to_string(),
                Ok(Err(_)) => "fill stream connect failed".to_string(),
                Ok(Ok(response)) if !response.status().is_success() => {
                    gateway_http_error(response.status())
                }
                Ok(Ok(response)) => {
                    let stream: FillByteStream = Box::pin(response.bytes_stream().map(|chunk| {
                        chunk
                            .map(|bytes| bytes.to_vec())
                            .map_err(|_| "fill stream read failed".to_string())
                    }));
                    let error = serve_gateway_stream(
                        stream,
                        source.provider,
                        register_rx,
                        &tx,
                        &requested,
                        &registered,
                    )
                    .await;
                    emit_gateway_closed(&tx, &closed, error);
                    return;
                }
            }
        }
    };
    emit_gateway_closed(&tx, &closed, error);
}

fn gateway_http_error(status: reqwest::StatusCode) -> String {
    format!("fill stream HTTP {status}")
}

#[cfg(test)]
async fn run_gateway_stream_connection(
    stream: FillByteStream,
    provider: &'static str,
    tx: broadcast::Sender<LsFillEvent>,
    register_rx: mpsc::UnboundedReceiver<String>,
    requested: Arc<Mutex<BTreeSet<String>>>,
    registered: Arc<Mutex<BTreeSet<String>>>,
    closed: Arc<AtomicBool>,
) {
    let error =
        serve_gateway_stream(stream, provider, register_rx, &tx, &requested, &registered).await;
    emit_gateway_closed(&tx, &closed, error);
}

fn emit_gateway_closed(tx: &broadcast::Sender<LsFillEvent>, closed: &AtomicBool, error: String) {
    closed.store(true, Ordering::SeqCst);
    let _ = tx.send(LsFillEvent::Closed(error));
}

/// One provider SSE connection serves every requested TR; the feed owns the socket.
async fn serve_gateway_stream(
    mut stream: FillByteStream,
    provider: &str,
    mut register_rx: mpsc::UnboundedReceiver<String>,
    tx: &broadcast::Sender<LsFillEvent>,
    requested: &Mutex<BTreeSet<String>>,
    registered: &Mutex<BTreeSet<String>>,
) -> String {
    let mut buffer = Vec::new();
    let mut available = BTreeSet::new();
    // The feed session is open: registered, partially registered, or sent but
    // unconfirmed (LS silence). Only `available` TRs are ever Registered.
    let mut status_registered = false;
    // Keep the provider's last state for both TRs, including TRs with no job
    // yet. The gateway sends only heartbeats while its status is unchanged.
    let mut unavailable = BTreeMap::<String, String>::new();
    let mut unconfirmed = BTreeSet::<String>::new();
    let mut last_hb = tokio::time::Instant::now();
    loop {
        tokio::select! {
            tr_cd = register_rx.recv() => {
                let Some(tr_cd) = tr_cd else { return "fill hub stopped".into() };
                if status_registered && available.contains(&tr_cd) {
                    mark_gateway_registered(&tr_cd, tx, registered);
                } else if status_registered {
                    if let Some(code) = unavailable.get(&tr_cd) {
                        let _ = tx.send(LsFillEvent::ClosedTR { tr_cd, code: code.clone() });
                    } else if unconfirmed.contains(&tr_cd) {
                        let _ = tx.send(LsFillEvent::Unconfirmed(tr_cd));
                    }
                }
            }
            chunk = stream.next() => {
                let chunk = match chunk {
                    None => return "fill stream closed".into(),
                    Some(Err(error)) => return error,
                    Some(Ok(chunk)) => chunk,
                };
                buffer.extend_from_slice(&chunk);
                while let Some((end, delimiter_len)) = find_fill_sse_frame_end(&buffer) {
                    if end > GATEWAY_SSE_FRAME_LIMIT {
                        return "fill stream SSE frame exceeded 1 MiB".into();
                    }
                    let frame = buffer.drain(..end).collect::<Vec<_>>();
                    buffer.drain(..delimiter_len);
                    match parse_fill_sse_frame(&frame, provider) {
                        Ok(FillSseFrame::Comment) => {}
                        Ok(FillSseFrame::Ignored { tr_cd }) => {
                            // A non-fill LS account TR: never a Notice, never a fill.
                            tracing::debug!(tr_cd, "fill gateway non-fill account notice ignored");
                        }
                        Ok(FillSseFrame::Heartbeat) => last_hb = tokio::time::Instant::now(),
                        Ok(FillSseFrame::Status(status)) => {
                            if status.get("provider").and_then(Value::as_str) != Some(provider)
                                || status.get("present").and_then(Value::as_bool) != Some(true)
                                || !matches!(status.get("session_state").and_then(Value::as_str), Some("registered" | "registered_partial" | "unconfirmed"))
                            {
                                return "fill gateway status is not registered".into();
                            }
                            available = match parse_fill_registrations(
                                status.get("registrations").and_then(Value::as_str).unwrap_or_default()
                            ) {
                                Ok(registrations) => registrations,
                                Err(error) => return error,
                            };
                            status_registered = true;
                            let requested = requested.lock().unwrap_or_else(|e| e.into_inner());
                            let mut acknowledged = registered.lock().unwrap_or_else(|e| e.into_inner());
                            let lost: Vec<_> = acknowledged.difference(&available).cloned().collect();
                            for tr in &lost {
                                acknowledged.remove(tr);
                            }
                            let mut now_unavailable = BTreeMap::new();
                            let mut now_unconfirmed = BTreeSet::new();
                            let provider_trs: &[&str] = if provider == "kis" {
                                &["H0STCNI0", "H0GSCNI0"]
                            } else {
                                &LS_FILL_TRS
                            };
                            for tr in provider_trs.iter().copied().filter(|tr| !available.contains(*tr)) {
                                let state = gateway_tr_state(&status, tr);
                                if state == Some("unavailable") {
                                    let code = gateway_tr_rsp_cd(&status, tr).unwrap_or("registration unavailable");
                                    now_unavailable.insert(tr.to_string(), code.to_string());
                                } else if state == Some("unconfirmed") {
                                    now_unconfirmed.insert(tr.to_string());
                                }
                            }
                            for tr in &lost {
                                now_unavailable.entry(tr.clone()).or_insert_with(||
                                    gateway_tr_rsp_cd(&status, tr).unwrap_or("registration unavailable").to_string());
                            }
                            for tr in requested.iter() {
                                if let Some(code) = now_unavailable.get(tr) {
                                    if !unavailable.contains_key(tr) {
                                        let _ = tx.send(LsFillEvent::ClosedTR { tr_cd: tr.clone(), code: code.clone() });
                                    }
                                }
                            }
                            unavailable = now_unavailable;
                            for tr in requested.iter().filter(|tr| now_unconfirmed.contains(*tr) && !unconfirmed.contains(*tr)) {
                                let _ = tx.send(LsFillEvent::Unconfirmed(tr.clone()));
                            }
                            unconfirmed = now_unconfirmed;
                            for tr in requested.iter().filter(|tr| available.contains(*tr)) {
                                if acknowledged.insert(tr.clone()) {
                                    let _ = tx.send(LsFillEvent::Registered(tr.clone()));
                                }
                            }
                        }
                        Ok(FillSseFrame::Notice { tr_cd, metadata, body }) => {
                            if requested.lock().unwrap_or_else(|e| e.into_inner()).contains(&tr_cd) {
                                // Metadata stays outside the broker document.
                                let doc = match socket_notice_doc(provider, &tr_cd, body) {
                                    Ok(doc) => doc,
                                    Err(error) => return error,
                                };
                                tracing::debug!(tr_cd, seq = metadata.seq, session_id = %metadata.session_id, "fill gateway notice received");
                                let _ = tx.send(LsFillEvent::Notice {
                                    doc: Arc::new(doc),
                                    metadata: Some(metadata),
                                });
                            }
                        }
                        Err(error) => return error,
                    }
                }
                if buffer.len() > GATEWAY_SSE_FRAME_LIMIT {
                    return "fill stream SSE frame exceeded 1 MiB".into();
                }
            }
            _ = tokio::time::sleep_until(last_hb + GATEWAY_HEARTBEAT_TIMEOUT) => {
                return "fill stream heartbeat missing for 15 seconds".into();
            }
        }
    }
}

fn gateway_tr_state<'a>(status: &'a Value, tr: &str) -> Option<&'a str> {
    let field = format!("{}_state", tr.to_ascii_lowercase());
    status.get(field.as_str()).and_then(Value::as_str)
}

fn gateway_tr_rsp_cd<'a>(status: &'a Value, tr: &str) -> Option<&'a str> {
    let field = format!("{}_rsp_cd", tr.to_ascii_lowercase());
    status.get(field.as_str()).and_then(Value::as_str)
}

fn parse_fill_registrations(raw: &str) -> Result<BTreeSet<String>, String> {
    let raw = raw.trim();
    if raw.starts_with('[') {
        return serde_json::from_str::<Vec<String>>(raw)
            .map(|values| values.into_iter().collect())
            .map_err(|_| "fill gateway registrations JSON array is invalid".to_string());
    }
    // Compatibility with the earlier comma-separated status representation.
    Ok(raw
        .split(',')
        .map(str::trim)
        .filter(|tr| !tr.is_empty())
        .map(str::to_string)
        .collect())
}

fn mark_gateway_registered(
    tr_cd: &str,
    tx: &broadcast::Sender<LsFillEvent>,
    registered: &Mutex<BTreeSet<String>>,
) {
    if registered
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .insert(tr_cd.to_string())
    {
        let _ = tx.send(LsFillEvent::Registered(tr_cd.to_string()));
    }
}

fn socket_notice_doc(provider: &str, tr_cd: &str, body: Value) -> Result<Value, String> {
    if provider == "kis" {
        if body.get("type").is_some() || body.get("data").is_some() {
            if body.get("type").and_then(Value::as_str) != Some("notice")
                || body.get("tr_id").and_then(Value::as_str) != Some(tr_cd)
                || !body.get("data").is_some_and(Value::is_object)
            {
                return Err("fill SSE KIS notice document is invalid".into());
            }
            return Ok(body);
        }
        if body
            .get("tr_id")
            .and_then(Value::as_str)
            .is_some_and(|tr| tr != tr_cd)
        {
            return Err("fill SSE KIS notice TR is invalid".into());
        }
        // The feed publishes decrypted broker columns. Convert them with the
        // very same parser used after socket decryption in kis_ws::decode.
        if body.get("raw_body").is_some() {
            if !body.get("raw_body").is_some_and(Value::is_string) {
                return Err("fill SSE KIS raw_body is invalid".into());
            }
            let fields = body
                .as_object()
                .expect("SSE body was checked as an object")
                .iter()
                .filter(|(key, _)| key.as_str() != "raw_body")
                .map(|(key, value)| {
                    value
                        .as_str()
                        .map(|value| (key.clone(), value.to_string()))
                        .ok_or_else(|| "fill SSE KIS broker column is invalid".to_string())
                })
                .collect::<Result<BTreeMap<_, _>, _>>()?;
            let notice = crate::kis_ws::decode_notice_fields(tr_cd, &fields)
                .map_err(|_| "fill SSE KIS broker columns are invalid".to_string())?;
            return Ok(json!({"type": "notice", "tr_id": tr_cd, "data": notice}));
        }
        // Already normalized documents remain readable for earlier fixtures.
        if body.get("is_fill").is_some() {
            return Ok(json!({"type": "notice", "tr_id": tr_cd, "data": body}));
        }
        return Err("fill SSE KIS notice body is invalid".into());
    }
    if let (Some(header), Some(inner)) = (body.get("header"), body.get("body")) {
        if header.get("tr_cd").and_then(Value::as_str) != Some(tr_cd) || !inner.is_object() {
            return Err("fill SSE broker frame TR or body is invalid".into());
        }
        Ok(body)
    } else {
        Ok(json!({"header": {"tr_cd": tr_cd}, "body": body}))
    }
}

fn find_fill_sse_frame_end(buffer: &[u8]) -> Option<(usize, usize)> {
    let lf = buffer.windows(2).position(|window| window == b"\n\n");
    let crlf = buffer.windows(4).position(|window| window == b"\r\n\r\n");
    match (lf, crlf) {
        (Some(a), Some(b)) if a < b => Some((a, 2)),
        (Some(_), Some(b)) => Some((b, 4)),
        (Some(a), None) => Some((a, 2)),
        (None, Some(b)) => Some((b, 4)),
        (None, None) => None,
    }
}

enum FillSseFrame {
    Comment,
    /// A notice for a known LS account TR that is not a stock fill.
    Ignored {
        tr_cd: String,
    },
    Heartbeat,
    Status(Value),
    Notice {
        tr_cd: String,
        metadata: FillNoticeMetadata,
        body: Value,
    },
}

fn parse_fill_sse_frame(frame: &[u8], provider: &str) -> Result<FillSseFrame, String> {
    let text = std::str::from_utf8(frame).map_err(|_| "fill SSE is not UTF-8".to_string())?;
    let event = text
        .lines()
        .find_map(|line| line.trim_end_matches('\r').strip_prefix("event:"))
        .map(str::trim)
        .unwrap_or_default();
    let payload = text
        .lines()
        .filter_map(|line| line.trim_end_matches('\r').strip_prefix("data:"))
        .map(str::trim_start)
        .collect::<Vec<_>>()
        .join("\n");
    if payload.is_empty() {
        return Ok(FillSseFrame::Comment);
    }
    let doc: Value =
        serde_json::from_str(&payload).map_err(|_| "fill SSE JSON is invalid".to_string())?;
    match event {
        "hb" if doc.get("t").and_then(Value::as_i64).is_some() => Ok(FillSseFrame::Heartbeat),
        "status" => Ok(FillSseFrame::Status(doc)),
        "notice" => {
            if doc.get("provider").and_then(Value::as_str) != Some(provider) {
                return Err("fill SSE notice provider mismatch".into());
            }
            if let Some(tr) = doc
                .get("tr_cd")
                .and_then(Value::as_str)
                .filter(|tr| provider == "ls" && LS_NON_FILL_ACCOUNT_TRS.contains(tr))
            {
                return Ok(FillSseFrame::Ignored {
                    tr_cd: tr.to_string(),
                });
            }
            let tr_cd = doc
                .get("tr_cd")
                .and_then(Value::as_str)
                .filter(|tr| match provider {
                    "ls" => is_ls_fill_tr(tr),
                    "kis" => matches!(*tr, "H0STCNI0" | "H0GSCNI0"),
                    _ => false,
                })
                .ok_or_else(|| "fill SSE notice TR is invalid".to_string())?;
            let seq = doc
                .get("seq")
                .and_then(Value::as_u64)
                .ok_or_else(|| "fill SSE notice seq is invalid".to_string())?;
            let session_id = doc
                .get("session_id")
                .and_then(Value::as_str)
                .filter(|id| !id.is_empty())
                .ok_or_else(|| "fill SSE notice session_id is invalid".to_string())?;
            let recv_ts = doc
                .get("recv_ts")
                .and_then(Value::as_i64)
                .ok_or_else(|| "fill SSE notice recv_ts is invalid".to_string())?;
            let body = doc
                .get("body")
                .filter(|body| body.is_object())
                .ok_or_else(|| "fill SSE notice body is invalid".to_string())?;
            Ok(FillSseFrame::Notice {
                tr_cd: tr_cd.to_string(),
                metadata: FillNoticeMetadata {
                    seq,
                    session_id: session_id.to_string(),
                    recv_ts,
                },
                body: body.clone(),
            })
        }
        _ => Err("fill SSE event is invalid".into()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::atomic::AtomicUsize;
    use std::time::Duration;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    fn socket_hub() -> LsFillHub {
        LsFillHub::with_source(FillSource::SocketSource)
    }

    fn gateway_hub() -> (LsFillHub, mpsc::UnboundedSender<Vec<u8>>) {
        let (send, receive) = mpsc::unbounded_channel();
        let stream: FillByteStream =
            Box::pin(futures::stream::unfold(receive, |mut receive| async {
                receive.recv().await.map(|chunk| (Ok(chunk), receive))
            }));
        (LsFillHub::with_gateway_test_stream("ls", stream), send)
    }

    fn send_sse(send: &mpsc::UnboundedSender<Vec<u8>>, event: &str, doc: Value) {
        send.send(format!("event: {event}\ndata: {doc}\n\n").into_bytes())
            .unwrap();
    }

    fn registered_status() -> Value {
        json!({"provider":"ls", "present":true, "session_state":"registered",
            "registrations":"SC1,AS1", "session_id":"fixture-session"})
    }

    // Feed noticeStatus serializes registrations with json.Marshal([]string).
    // This fixture deliberately keeps the producer's exact Redis HASH value.
    async fn assert_feed_json_registration(
        provider: &'static str,
        tr_cd: &str,
        registrations: &str,
    ) {
        let (send, receive) = mpsc::unbounded_channel();
        let stream: FillByteStream =
            Box::pin(futures::stream::unfold(receive, |mut receive| async {
                receive.recv().await.map(|chunk| (Ok(chunk), receive))
            }));
        let hub = LsFillHub::with_gateway_test_stream(provider, stream);
        let mut sub = hub
            .subscribe("ws://127.0.0.1:9", tr_cd, async {
                panic!("gateway source must not request a socket token")
            })
            .await
            .unwrap();
        send_sse(
            &send,
            "status",
            json!({"provider":provider, "present":true,
            "session_state":"registered", "registrations":registrations,
            "session_id":"fixture-session"}),
        );
        let event = tokio::time::timeout(Duration::from_millis(200), sub.rx.recv()).await;
        assert!(
            matches!(event, Ok(Ok(LsFillEvent::Registered(actual))) if actual == tr_cd),
            "{provider} {tr_cd}: feed-encoded registration did not reach core"
        );
    }

    #[tokio::test]
    async fn f2_fixture_feed_json_registrations_reach_ls_gateway_source() {
        assert_feed_json_registration("ls", "SC1", r#"["SC1","AS1"]"#).await;
    }

    #[tokio::test]
    async fn f2_fixture_feed_json_registrations_reach_kis_gateway_source() {
        assert_feed_json_registration("kis", "H0STCNI0", r#"["H0STCNI0","H0GSCNI0"]"#).await;
    }

    #[tokio::test]
    async fn partial_ls_status_keeps_domestic_open_and_marks_only_as1_unavailable() {
        let (hub, send) = gateway_hub();
        let mut domestic = hub.subscribe("unused", "SC1", token()).await.unwrap();
        let mut overseas = hub.subscribe("unused", "AS1", token()).await.unwrap();
        send_sse(
            &send,
            "status",
            json!({"provider":"ls", "present":true,
            "session_state":"registered_partial", "registrations":r#"["SC1"]"#,
            "sc1_state":"registered", "as1_state":"unavailable", "as1_rsp_cd":"fixture-denied"}),
        );
        let mut saw_sc1 = false;
        for _ in 0..2 {
            if let LsFillEvent::Registered(tr) = next_event(&mut domestic).await {
                saw_sc1 = tr == "SC1";
            }
        }
        assert!(saw_sc1);
        // Broadcast events are shared. The AS1 job filters the SC1 registration,
        // then closes only its own source on the matching unavailable event.
        let mut saw_as1 = false;
        for _ in 0..2 {
            if let LsFillEvent::ClosedTR { tr_cd, code } = next_event(&mut overseas).await {
                assert_eq!(tr_cd, "AS1");
                assert_eq!(code, "fixture-denied");
                saw_as1 = true;
            }
        }
        assert!(saw_as1);
        send_sse(
            &send,
            "notice",
            json!({"provider":"ls", "tr_cd":"SC1", "recv_ts":1,
            "seq":1, "session_id":"fixture", "body":{"ordno":"synthetic"}}),
        );
        loop {
            if let LsFillEvent::Notice { doc, .. } = next_event(&mut domestic).await {
                assert_eq!(doc["header"]["tr_cd"], "SC1");
                break;
            }
        }
        send_sse(
            &send,
            "status",
            json!({"provider":"ls", "present":true,
            "session_state":"registered", "registrations":r#"["SC1","AS1"]"#}),
        );
        loop {
            if let LsFillEvent::Registered(tr) = next_event(&mut overseas).await {
                assert_eq!(tr, "AS1");
                break;
            }
        }
    }

    #[tokio::test]
    async fn late_overseas_subscriber_gets_cached_unavailable_then_registered() {
        for (provider, domestic_tr, overseas_tr) in
            [("ls", "SC1", "AS1"), ("kis", "H0STCNI0", "H0GSCNI0")]
        {
            let (send, receive) = mpsc::unbounded_channel();
            let stream: FillByteStream =
                Box::pin(futures::stream::unfold(receive, |mut receive| async {
                    receive.recv().await.map(|chunk| (Ok(chunk), receive))
                }));
            let hub = LsFillHub::with_gateway_test_stream(provider, stream);
            let mut domestic = hub.subscribe("unused", domestic_tr, token()).await.unwrap();
            let mut partial = json!({
                "provider": provider, "present": true,
                "session_state": "registered_partial",
                "registrations": format!("[\"{domestic_tr}\"]"),
            });
            partial[format!("{}_state", domestic_tr.to_ascii_lowercase())] = json!("registered");
            partial[format!("{}_state", overseas_tr.to_ascii_lowercase())] = json!("unavailable");
            partial[format!("{}_rsp_cd", overseas_tr.to_ascii_lowercase())] =
                json!("fixture-denied");
            send_sse(&send, "status", partial);
            assert!(
                matches!(next_event(&mut domestic).await, LsFillEvent::Registered(tr) if tr == domestic_tr)
            );
            let late_domestic = hub.subscribe("unused", domestic_tr, token()).await.unwrap();
            assert!(
                late_domestic.already_registered,
                "{provider}: current available state was not returned"
            );

            let mut overseas = hub.subscribe("unused", overseas_tr, token()).await.unwrap();
            send_sse(&send, "hb", json!({"t": 1}));
            assert!(
                matches!(next_event(&mut overseas).await,
                LsFillEvent::ClosedTR { tr_cd, code } if tr_cd == overseas_tr && code == "fixture-denied"),
                "{provider}: late overseas job did not receive current unavailable state"
            );
            assert!(!domestic._connection.closed.load(Ordering::SeqCst));

            send_sse(
                &send,
                "status",
                json!({
                    "provider": provider, "present": true,
                    "session_state": "registered",
                    "registrations": format!("[\"{domestic_tr}\",\"{overseas_tr}\"]"),
                }),
            );
            assert!(
                matches!(next_event(&mut overseas).await,
                LsFillEvent::Registered(tr) if tr == overseas_tr),
                "{provider}: overseas registration recovery was not delivered"
            );
        }
    }

    #[tokio::test]
    async fn f2_fixture_gateway_http_hmac_three_notices_per_provider() {
        let producer: Vec<Value> = serde_json::from_str(include_str!(concat!(
            env!("CARGO_MANIFEST_DIR"),
            "/../../../tests/fixtures/f2_kis_notice_decoder.json"
        )))
        .unwrap();
        let kis_body = producer[0]["body"].clone();
        for (provider, tr_cd, registrations) in [
            ("ls", "SC1", r#"["SC1","AS1"]"#),
            ("kis", "H0STCNI0", r#"["H0STCNI0","H0GSCNI0"]"#),
        ] {
            let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
            let secret = b"f2-fixture-32-byte-test-secret-only".to_vec();
            let url = format!(
                "http://{}{GATEWAY_PATH}?provider={provider}",
                listener.local_addr().unwrap()
            );
            let source = GatewaySource {
                provider,
                url,
                secret: secret.clone(),
                client: reqwest::Client::new(),
            };
            let provider_owned = provider.to_string();
            let tr_owned = tr_cd.to_string();
            let server_kis_body = kis_body.clone();
            let server = tokio::spawn(async move {
                let (mut socket, _) = listener.accept().await.unwrap();
                let mut request = vec![0; 8192];
                let size = socket.read(&mut request).await.unwrap();
                let request = std::str::from_utf8(&request[..size]).unwrap();
                assert!(request.starts_with(&format!(
                    "GET {GATEWAY_PATH}?provider={provider_owned} HTTP/1.1"
                )));
                let header = |name: &str| {
                    request.lines().find_map(|line| {
                        let (key, value) = line.split_once(':')?;
                        key.eq_ignore_ascii_case(name)
                            .then(|| value.trim().to_string())
                    })
                };
                let timestamp = header("X-Fill-Timestamp").unwrap();
                assert_eq!(
                    header("X-Fill-Signature").unwrap(),
                    sign_fill_stream(&secret, &provider_owned, &timestamp).unwrap()
                );
                let mut stream = format!(
                    "event: status\ndata: {}\n\n",
                    json!({
                    "provider":provider_owned, "present":true, "session_state":"registered",
                    "registrations":registrations, "session_id":"f2-http-session"})
                );
                for seq in 1..=3 {
                    let body = if provider_owned == "kis" {
                        server_kis_body.clone()
                    } else {
                        json!({"account":"SYNTHETIC_ACCOUNT_SENTINEL", "order":seq})
                    };
                    stream.push_str(&format!(
                        "event: notice\ndata: {}\n\n",
                        json!({
                        "provider":provider_owned, "tr_cd":tr_owned, "recv_ts":1700000000000_i64,
                        "seq":seq, "session_id":"f2-http-session", "body":body})
                    ));
                }
                let response = format!("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{stream}", stream.len());
                socket.write_all(response.as_bytes()).await.unwrap();
                socket.shutdown().await.unwrap();
            });
            let hub = LsFillHub::with_source(FillSource::GatewaySource(source));
            let mut sub = hub
                .subscribe("ws://127.0.0.1:9", tr_cd, async {
                    panic!("gateway source must not request a socket token")
                })
                .await
                .unwrap();
            assert!(
                matches!(next_event(&mut sub).await, LsFillEvent::Registered(actual) if actual == tr_cd)
            );
            for seq in 1..=3 {
                let LsFillEvent::Notice {
                    doc,
                    metadata: Some(metadata),
                } = next_event(&mut sub).await
                else {
                    panic!("notice {seq} missing")
                };
                assert_eq!(metadata.seq, seq, "{provider} seq");
                assert_eq!(
                    metadata.session_id, "f2-http-session",
                    "{provider} session_id"
                );
                assert_eq!(metadata.recv_ts, 1_700_000_000_000, "{provider} recv_ts");
                let socket_doc = if provider == "ls" {
                    json!({"header":{"tr_cd":tr_cd},
                        "body":{"account":"SYNTHETIC_ACCOUNT_SENTINEL", "order":seq}})
                } else {
                    let raw = kis_body["raw_body"].as_str().unwrap();
                    let socket = crate::kis_ws::decode(&format!("0|{tr_cd}|001|{raw}")).unwrap();
                    json!({"type":"notice", "tr_id":tr_cd, "data":socket.notice.unwrap()})
                };
                assert_eq!(*doc, socket_doc, "{provider} socket-shaped body seq={seq}");
            }
            assert!(matches!(next_event(&mut sub).await, LsFillEvent::Closed(_)));
            server.await.unwrap();
        }
    }

    #[tokio::test]
    async fn f2_fixture_0755_closed_then_new_gateway_generation() {
        let (hub, send) = gateway_hub();
        let mut first = hub.subscribe("unused", "SC1", token()).await.unwrap();
        send_sse(&send, "status", registered_status());
        assert!(matches!(
            next_event(&mut first).await,
            LsFillEvent::Registered(_)
        ));
        send_sse(
            &send,
            "status",
            json!({"provider":"ls", "present":true,
            "session_state":"closed", "session_id":"old-0755", "registrations":""}),
        );
        assert!(matches!(
            next_event(&mut first).await,
            LsFillEvent::Closed(_)
        ));
        drop(first);
        let (new_hub, new_send) = gateway_hub();
        let mut second = new_hub.subscribe("unused", "SC1", token()).await.unwrap();
        send_sse(
            &new_send,
            "status",
            json!({"provider":"ls", "present":true,
            "session_state":"registered", "session_id":"new-0755",
            "registrations":"SC1,AS1"}),
        );
        assert!(matches!(
            next_event(&mut second).await,
            LsFillEvent::Registered(_)
        ));
    }

    #[tokio::test(start_paused = true)]
    async fn f2_fixture_five_second_heartbeat_halts_then_closed_at_fifteen() {
        let (hub, send) = gateway_hub();
        let mut sub = hub.subscribe("unused", "SC1", token()).await.unwrap();
        send_sse(&send, "status", registered_status());
        assert!(matches!(
            next_event(&mut sub).await,
            LsFillEvent::Registered(_)
        ));
        for second in [5_u64, 10] {
            tokio::time::advance(Duration::from_secs(5)).await;
            send_sse(&send, "hb", json!({"t":second * 1000}));
            tokio::task::yield_now().await;
        }
        tokio::time::advance(Duration::from_secs(14)).await;
        assert!(
            sub.rx.try_recv().is_err(),
            "closed before 15 seconds without hb"
        );
        tokio::time::advance(Duration::from_secs(1)).await;
        assert!(
            matches!(next_event(&mut sub).await, LsFillEvent::Closed(error)
            if error.contains("heartbeat missing for 15 seconds"))
        );
    }

    struct FakeLs {
        url: String,
        connections: Arc<AtomicUsize>,
        registrations: Arc<Mutex<Vec<String>>>,
        tokens: Arc<Mutex<Vec<String>>>,
        push: broadcast::Sender<String>,
        disconnected: Arc<AtomicUsize>,
    }

    /// Accepts websocket clients, records registrations, ACKs each TR and
    /// forwards whatever the test pushes.
    async fn fake_ls() -> FakeLs {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("ws://{}", listener.local_addr().unwrap());
        let connections = Arc::new(AtomicUsize::new(0));
        let disconnected = Arc::new(AtomicUsize::new(0));
        let registrations = Arc::new(Mutex::new(Vec::new()));
        let tokens = Arc::new(Mutex::new(Vec::new()));
        let observed_tokens = tokens.clone();
        let (push, _) = broadcast::channel::<String>(16);
        let (c, d, r, p) = (
            connections.clone(),
            disconnected.clone(),
            registrations.clone(),
            push.clone(),
        );
        tokio::spawn(async move {
            while let Ok((stream, _)) = listener.accept().await {
                c.fetch_add(1, Ordering::SeqCst);
                let (d, r, mut pushed) = (d.clone(), r.clone(), p.subscribe());
                let observed_tokens = observed_tokens.clone();
                tokio::spawn(async move {
                    let mut ws = tokio_tungstenite::accept_async(stream).await.unwrap();
                    loop {
                        tokio::select! {
                            message = ws.next() => {
                                let Some(Ok(Message::Text(text))) = message else { break };
                                let doc: Value = serde_json::from_str(&text).unwrap();
                                let tr = doc["body"]["tr_cd"].as_str().unwrap().to_string();
                                r.lock().unwrap().push(tr.clone());
                                observed_tokens.lock().unwrap().push(doc["header"]["token"].as_str().unwrap().to_string());
                                let code = if tr == "XX1" { "IGW00001" } else { "00000" };
                                // Production account ACK shape (2026-09-26 probe): tr_cd null.
                                let ack = json!({"header": {"tr_cd": null, "tr_type": "1", "rsp_cd": code, "rsp_msg": "fixture"}, "body": null});
                                if ws.send(Message::Text(ack.to_string())).await.is_err() { break }
                            }
                            text = pushed.recv() => {
                                let Ok(text) = text else { break };
                                if text == "CLOSE" { let _ = ws.close(None).await; break }
                                if ws.send(Message::Text(text)).await.is_err() { break }
                            }
                        }
                    }
                    d.fetch_add(1, Ordering::SeqCst);
                });
            }
        });
        FakeLs {
            url,
            connections,
            registrations,
            tokens,
            push,
            disconnected,
        }
    }

    async fn next_event(sub: &mut LsFillSubscription) -> LsFillEvent {
        tokio::time::timeout(Duration::from_secs(5), sub.rx.recv())
            .await
            .expect("event in time")
            .expect("event")
    }

    async fn wait_until(check: impl Fn() -> bool) {
        for _ in 0..200 {
            if check() {
                return;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        panic!("condition not reached");
    }

    async fn token() -> Result<String, String> {
        Ok("fixture-token".to_string())
    }

    #[tokio::test]
    async fn n6_shared_capacity_denial_does_not_fetch_token_or_open_socket() {
        use axum::{http::StatusCode, response::IntoResponse};
        let app=axum::Router::new().route("/v2/ws-sessions",axum::routing::post(|axum::Json(q):axum::Json<Value>|async move {
            let boot=q["boot_id"].as_str().unwrap();
            let mut snapshot=json!({"schema_version":1,"limit":3,"occupied":0,"complete":true,"owners":{"core-engine":boot,"ls-market-feed":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"slots":[]});
            if q["action"]=="reserve" {
                snapshot["occupied"]=json!(3);
                snapshot["slots"]=json!([
                    {"caller":"ls-market-feed","boot_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","slot":"0","revision":1,"state":"reserved"},
                    {"caller":"ls-market-feed","boot_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","slot":"1","revision":2,"state":"reserved"},
                    {"caller":"ls-market-feed","boot_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","slot":"2","revision":3,"state":"reserved"}
                ]);
                return (StatusCode::CONFLICT,axum::Json(json!({"code":"ws_session_capacity_unavailable","details":{"ws_sessions":snapshot}}))).into_response();
            }
            axum::Json(snapshot).into_response()
        }));
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let control = crate::ls_socket_sessions::SocketSessions::new(
            crate::ls_coordinator::Client::test_core_fixture(format!(
                "http://{}",
                listener.local_addr().unwrap()
            )),
        )
        .unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let ls = fake_ls().await;
        let mut hub = socket_hub();
        hub.socket_sessions = Some(control);
        let token_polled = Arc::new(AtomicBool::new(false));
        let polled = token_polled.clone();
        let result = hub
            .subscribe(&ls.url, "SC1", async move {
                polled.store(true, Ordering::SeqCst);
                Err("token must not be fetched".into())
            })
            .await;
        match result {
            Err(error) => assert!(
                error.contains("연결 한도 사용 중") && error.contains("3/3"),
                "{error}"
            ),
            Ok(_) => panic!("capacity denial opened a connection"),
        }
        assert!(!token_polled.load(Ordering::SeqCst));
        assert_eq!(ls.connections.load(Ordering::SeqCst), 0);
        assert!(ls.registrations.lock().unwrap().is_empty());
        server.abort();
    }

    #[tokio::test]
    async fn n5_same_token_is_rejected_by_client_and_hub_before_any_new_socket() {
        use axum::{body::Bytes, http::HeaderMap};
        let app = axum::Router::new().route(
            "/v2/ws-token",
            axum::routing::post(|headers: HeaderMap, body: Bytes| async move {
                let mut mac = Hmac::<Sha256>::new_from_slice(&[b'x'; 32]).unwrap();
                mac.update(&body);
                assert_eq!(
                    headers["X-LS-Signature"].to_str().unwrap(),
                    hex::encode(mac.finalize().into_bytes())
                );
                let request: Value = serde_json::from_slice(&body).unwrap();
                assert_eq!(request["rejected_token"], "fixture-token");
                // Valid HTTP/JSON, but central deliberately returns the rejected value.
                axum::Json(json!({"access_token":"fixture-token"}))
            }),
        );
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let client = crate::ls_coordinator::Client::test_fixture(format!(
            "http://{}",
            listener.local_addr().unwrap()
        ));
        let http = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let ls = fake_ls().await;
        let hub = socket_hub();
        let mut first = hub.subscribe(&ls.url, "SC1", token()).await.unwrap();
        assert!(matches!(
            next_event(&mut first).await,
            LsFillEvent::Registered(_)
        ));
        ls.push
            .send(json!({"header":{"rsp_cd":"IGW00121","tr_cd":null},"body":null}).to_string())
            .unwrap();
        assert!(
            matches!(next_event(&mut first).await,LsFillEvent::Closed(error) if error==LS_TOKEN_REJECTED)
        );
        wait_until(|| {
            ls.disconnected.load(Ordering::SeqCst) == 1 && hub.sessions.available_permits() == 1
        })
        .await;
        let error = client
            .ws_token_after_rejection(Some("fixture-token"))
            .await
            .expect_err("client must reject an unchanged token");
        assert!(
            error
                .to_string()
                .contains("returned the rejected websocket token"),
            "{error}"
        );
        assert_eq!(
            ls.connections.load(Ordering::SeqCst),
            1,
            "client failure opened a new socket"
        );
        // Exercise the independent hub fence too: bypass the client deliberately
        // as a bad token supplier, not as a duplicate of the runtime callback.
        match hub
            .subscribe(&ls.url, "AS1", async { Ok("fixture-token".into()) })
            .await
        {
            Err(error) => assert!(
                error.contains("token refresh returned the rejected token"),
                "{error}"
            ),
            Ok(_) => panic!("hub accepted the rejected token"),
        }
        assert_eq!(
            ls.connections.load(Ordering::SeqCst),
            1,
            "hub failure opened a new socket"
        );
        assert_eq!(ls.registrations.lock().unwrap().as_slice(), ["SC1"]);
        assert_eq!(hub.rejected_token().as_deref(), Some("fixture-token"));
        http.abort();
    }

    #[tokio::test]
    async fn n5_token_rejection_recovers_through_signed_central_feedback() {
        use axum::{
            body::Bytes,
            http::{HeaderMap, StatusCode},
            response::IntoResponse,
        };
        let requests = Arc::new(Mutex::new(Vec::<Option<String>>::new()));
        let captured = requests.clone();
        let failed_once = Arc::new(AtomicBool::new(false));
        let app = axum::Router::new().route(
            "/v2/ws-token",
            axum::routing::post(move |headers: HeaderMap, body: Bytes| {
                let (captured, failed_once) = (captured.clone(), failed_once.clone());
                async move {
                    let mut mac = Hmac::<Sha256>::new_from_slice(&[b'x'; 32]).unwrap();
                    mac.update(&body);
                    assert_eq!(
                        headers["X-LS-Signature"],
                        hex::encode(mac.finalize().into_bytes())
                    );
                    let request: Value = serde_json::from_slice(&body).unwrap();
                    let rejected = request["rejected_token"].as_str().map(str::to_string);
                    captured.lock().unwrap().push(rejected.clone());
                    if rejected.is_some() && !failed_once.swap(true, Ordering::SeqCst) {
                        return (StatusCode::SERVICE_UNAVAILABLE, "fixture issuance failed")
                            .into_response();
                    }
                    let token = if rejected.as_deref() == Some("fixture-token") {
                        "replacement-token"
                    } else {
                        "fixture-token"
                    };
                    axum::Json(json!({"access_token":token})).into_response()
                }
            }),
        );
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let auth = crate::ls_rest::LsAuth::test_fixture_at(&format!(
            "http://{}",
            listener.local_addr().unwrap()
        ));
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let ls = fake_ls().await;
        let hub = socket_hub();
        let fetch = || async {
            let rejected = hub.rejected_token();
            auth.websocket_token_after_rejection(rejected.as_deref())
                .await
                .map_err(|e| e.to_string())
        };
        let mut first = hub.subscribe(&ls.url, "SC1", fetch()).await.unwrap();
        assert!(matches!(
            next_event(&mut first).await,
            LsFillEvent::Registered(_)
        ));
        // No outstanding account TR: this is a socket rejection, not a TR ACK.
        ls.push
            .send(json!({"header":{"tr_cd":null,"rsp_cd":"IGW00121"},"body":null}).to_string())
            .unwrap();
        assert!(
            matches!(next_event(&mut first).await, LsFillEvent::Closed(error) if error == LS_TOKEN_REJECTED)
        );
        wait_until(|| {
            ls.disconnected.load(Ordering::SeqCst) == 1 && hub.sessions.available_permits() == 1
        })
        .await;
        assert_eq!(hub.rejected_token().as_deref(), Some("fixture-token"));
        assert!(hub.subscribe(&ls.url, "SC1", fetch()).await.is_err());
        assert_eq!(
            hub.rejected_token().as_deref(),
            Some("fixture-token"),
            "failed feedback must remain available"
        );
        assert_eq!(
            ls.connections.load(Ordering::SeqCst),
            1,
            "no socket on failed central issuance"
        );
        let mut replacement = hub.subscribe(&ls.url, "SC1", fetch()).await.unwrap();
        assert!(matches!(
            next_event(&mut replacement).await,
            LsFillEvent::Registered(_)
        ));
        assert_eq!(hub.rejected_token(), None);
        assert_eq!(
            *requests.lock().unwrap(),
            vec![
                None,
                Some("fixture-token".into()),
                Some("fixture-token".into())
            ]
        );
        assert_eq!(
            *ls.tokens.lock().unwrap(),
            vec!["fixture-token", "replacement-token"]
        );
        ls.push
            .send(json!({"header":{"tr_cd":"SC1"},"body":{"execno":"new-token-fill"}}).to_string())
            .unwrap();
        assert!(
            matches!(next_event(&mut replacement).await, LsFillEvent::Notice {doc,..} if doc["body"]["execno"] == "new-token-fill")
        );
        server.abort();
    }

    #[tokio::test]
    async fn n5_ambiguous_account_ack_does_not_hide_token_rejection() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("ws://{}", listener.local_addr().unwrap());
        let (send, receive) = tokio::sync::oneshot::channel();
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.unwrap();
            let mut ws = tokio_tungstenite::accept_async(stream).await.unwrap();
            ws.next().await.unwrap().unwrap();
            receive.await.unwrap(); // The test first observes the missed ACK.
            ws.send(Message::Text(
                json!({"header":{"rsp_cd":"IGW00121","tr_cd":null,"tr_type":"1"},"body":{}})
                    .to_string(),
            ))
            .await
            .unwrap();
            while let Some(message) = ws.next().await {
                if !matches!(message, Ok(Message::Text(_))) {
                    break;
                }
            }
        });
        let hub = socket_hub();
        let mut sub = hub.subscribe(&url, "SC1", token()).await.unwrap();
        let event = tokio::time::timeout(
            LS_ACCOUNT_ACK_TIMEOUT + Duration::from_secs(2),
            sub.rx.recv(),
        )
        .await
        .unwrap()
        .unwrap();
        assert!(matches!(event, LsFillEvent::Unconfirmed(tr) if tr == "SC1"));
        send.send(()).unwrap();
        assert!(
            matches!(next_event(&mut sub).await, LsFillEvent::Closed(error) if error == LS_TOKEN_REJECTED)
        );
        assert_eq!(hub.rejected_token().as_deref(), Some("fixture-token"));
        server.await.unwrap();
    }

    #[tokio::test]
    async fn live_jobs_share_one_socket_and_both_see_every_notice() {
        let ls = fake_ls().await;
        let hub = socket_hub();
        let mut first = hub.subscribe(&ls.url, "SC1", token()).await.unwrap();
        assert!(matches!(next_event(&mut first).await, LsFillEvent::Registered(tr) if tr == "SC1"));
        let mut second = hub
            .subscribe(&ls.url, "SC1", async {
                Err("token must not be fetched again".into())
            })
            .await
            .unwrap();
        assert!(second.already_registered);
        let mut us = hub.subscribe(&ls.url, "AS1", token()).await.unwrap();
        assert!(matches!(next_event(&mut us).await, LsFillEvent::Registered(tr) if tr == "AS1"));
        assert_eq!(ls.connections.load(Ordering::SeqCst), 1);
        assert_eq!(*ls.registrations.lock().unwrap(), vec!["SC1", "AS1"]);

        let notice = json!({"header": {"tr_cd": "SC1"}, "body": {"ordno": "1", "execno": "9"}});
        ls.push.send(notice.to_string()).unwrap();
        for sub in [&mut first, &mut second] {
            loop {
                match next_event(sub).await {
                    LsFillEvent::Notice { doc, metadata } => {
                        assert!(metadata.is_none());
                        assert_eq!(doc["body"]["execno"], "9");
                        break;
                    }
                    LsFillEvent::Registered(_) => continue,
                    other => panic!("unexpected {other:?}"),
                }
            }
        }
    }

    #[tokio::test]
    async fn the_socket_closes_with_the_last_subscriber_and_reopens_on_demand() {
        let ls = fake_ls().await;
        let hub = socket_hub();
        let first = hub.subscribe(&ls.url, "SC1", token()).await.unwrap();
        let second = hub.subscribe(&ls.url, "SC1", token()).await.unwrap();
        drop(first);
        tokio::time::sleep(Duration::from_millis(50)).await;
        assert_eq!(
            ls.disconnected.load(Ordering::SeqCst),
            0,
            "one subscriber still holds it"
        );
        drop(second);
        wait_until(|| ls.disconnected.load(Ordering::SeqCst) == 1).await;
        // The aborted task releases the session once it is dropped.
        let mut again = None;
        for _ in 0..100 {
            match hub.subscribe(&ls.url, "SC1", token()).await {
                Ok(sub) => {
                    again = Some(sub);
                    break;
                }
                Err(_) => tokio::time::sleep(Duration::from_millis(10)).await,
            }
        }
        let mut again = again.expect("a new socket after the old one closed");
        assert!(matches!(
            next_event(&mut again).await,
            LsFillEvent::Registered(_)
        ));
        assert_eq!(ls.connections.load(Ordering::SeqCst), 2);
    }

    #[tokio::test]
    async fn a_broken_socket_reaches_every_subscriber_and_a_rejected_tr_is_asked_again() {
        let ls = fake_ls().await;
        let hub = socket_hub();
        let mut first = hub.subscribe(&ls.url, "SC1", token()).await.unwrap();
        let mut rejected = hub.subscribe(&ls.url, "XX1", token()).await.unwrap();
        loop {
            if let LsFillEvent::Rejected { tr_cd, code, .. } = next_event(&mut rejected).await {
                assert_eq!((tr_cd.as_str(), code.as_str()), ("XX1", "IGW00001"));
                break;
            }
        }
        let _retry = hub.subscribe(&ls.url, "XX1", token()).await.unwrap();
        wait_until(|| {
            ls.registrations
                .lock()
                .unwrap()
                .iter()
                .filter(|tr| *tr == "XX1")
                .count()
                == 2
        })
        .await;

        ls.push.send("CLOSE".into()).unwrap();
        loop {
            if let LsFillEvent::Closed(error) = next_event(&mut first).await {
                assert!(
                    error.contains("closed") || error.contains("read failed"),
                    "{error}"
                );
                break;
            }
        }
        let mut reopened = None;
        for _ in 0..100 {
            match hub.subscribe(&ls.url, "SC1", token()).await {
                Ok(sub) => {
                    reopened = Some(sub);
                    break;
                }
                Err(_) => tokio::time::sleep(Duration::from_millis(10)).await,
            }
        }
        let mut reopened = reopened.expect("a closed socket is replaced");
        assert!(!reopened.already_registered);
        assert!(
            matches!(next_event(&mut reopened).await, LsFillEvent::Registered(tr) if tr == "SC1")
        );
        assert_eq!(ls.connections.load(Ordering::SeqCst), 2);
    }

    #[tokio::test]
    async fn gateway_status_registers_and_notices_keep_socket_shape_and_filter_tr() {
        let (hub, send) = gateway_hub();
        let mut sub = hub
            .subscribe("unused", "SC1", async {
                panic!("gateway must not fetch token")
            })
            .await
            .unwrap();
        assert_eq!(hub.sessions.available_permits(), LS_FILL_SESSION_BUDGET);
        send_sse(&send, "status", registered_status());
        assert!(matches!(next_event(&mut sub).await, LsFillEvent::Registered(tr) if tr == "SC1"));
        send_sse(
            &send,
            "notice",
            json!({"provider":"ls", "tr_cd":"AS1", "recv_ts":1700000000000_i64, "seq":1,
            "session_id":"fixture-session", "body":{"account":"private"}}),
        );
        send_sse(
            &send,
            "notice",
            json!({"provider":"ls", "tr_cd":"SC1", "recv_ts":1700000000000_i64, "seq":2,
            "session_id":"fixture-session", "body":{"ordno":"fixture-order", "execno":"9"}}),
        );
        match next_event(&mut sub).await {
            LsFillEvent::Notice {
                doc,
                metadata: Some(metadata),
            } => {
                assert_eq!(doc["header"]["tr_cd"], "SC1");
                assert_eq!(doc["body"]["execno"], "9");
                assert_eq!(metadata.seq, 2);
            }
            other => panic!("unexpected {other:?}"),
        }
        assert_eq!(hub.sessions.available_permits(), LS_FILL_SESSION_BUDGET);
        drop(send);
        assert!(
            matches!(next_event(&mut sub).await, LsFillEvent::Closed(error) if error == "fill stream closed")
        );
    }

    #[tokio::test(start_paused = true)]
    async fn gateway_missing_heartbeat_closes_after_fifteen_seconds() {
        let (hub, send) = gateway_hub();
        let mut sub = hub
            .subscribe("unused", "SC1", async {
                panic!("gateway must not fetch token")
            })
            .await
            .unwrap();
        send_sse(&send, "status", registered_status());
        assert!(matches!(
            next_event(&mut sub).await,
            LsFillEvent::Registered(_)
        ));
        tokio::time::advance(Duration::from_secs(14)).await;
        send_sse(&send, "hb", json!({"t": 1_000}));
        tokio::task::yield_now().await;
        tokio::time::advance(Duration::from_secs(14)).await;
        assert!(sub.rx.try_recv().is_err());
        tokio::time::advance(Duration::from_secs(1)).await;
        assert!(
            matches!(next_event(&mut sub).await, LsFillEvent::Closed(error) if error.contains("heartbeat missing"))
        );
        assert_eq!(hub.sessions.available_permits(), LS_FILL_SESSION_BUDGET);
    }

    #[tokio::test]
    async fn gateway_http_403_closes_for_existing_supervisor_backoff() {
        let secret = b"01234567890123456789012345678901";
        let expected = sign_fill_stream(secret, "ls", "1700000000").unwrap();
        let wrong =
            sign_fill_stream(b"wrong-key-wrong-key-wrong-key-1234", "ls", "1700000000").unwrap();
        assert_ne!(wrong, expected);
        // Channel injection models the gateway's 403 for this bad signature.
        let status = if wrong == expected {
            reqwest::StatusCode::OK
        } else {
            reqwest::StatusCode::FORBIDDEN
        };
        let hub = LsFillHub::with_source(FillSource::GatewayTestSource(
            "ls",
            Mutex::new(Some(Err(gateway_http_error(status)))),
        ));
        let mut sub = hub
            .subscribe("unused", "SC1", async {
                panic!("gateway must not fetch token")
            })
            .await
            .unwrap();
        assert!(
            matches!(next_event(&mut sub).await, LsFillEvent::Closed(error) if error == "fill stream HTTP 403 Forbidden")
        );
        assert!(sub._connection.closed.load(Ordering::SeqCst));
        assert_eq!(hub.sessions.available_permits(), LS_FILL_SESSION_BUDGET);
        assert!(
            super::super::helpers::next_stream_reconnect_backoff_seconds(
                super::super::helpers::STREAM_RECONNECT_INITIAL_SECONDS
            ) > 0
        );
    }

    #[test]
    fn gateway_signature_covers_exact_method_path_query_and_second() {
        assert_eq!(
            sign_fill_stream(b"01234567890123456789012345678901", "ls", "1700000000").unwrap(),
            "7219f7eec38898f6f388b76f6c6fa628e1971af9bb2c4bf5ea282408efccae43"
        );
        let source = GatewaySource {
            provider: "ls",
            url: "http://fixture/internal/fills/stream?provider=ls".into(),
            secret: b"01234567890123456789012345678901".to_vec(),
            client: reqwest::Client::new(),
        };
        let request = source.signed_request().unwrap().build().unwrap();
        let timestamp = request.headers()["X-Fill-Timestamp"].to_str().unwrap();
        let signature = request.headers()["X-Fill-Signature"].to_str().unwrap();
        let mut mac = Hmac::<Sha256>::new_from_slice(&source.secret).unwrap();
        mac.update(format!("GET\n/internal/fills/stream\nprovider=ls\n{timestamp}").as_bytes());
        assert_eq!(signature, hex::encode(mac.finalize().into_bytes()));
        assert_eq!(request.url().query(), Some("provider=ls"));

        let kis_source = GatewaySource {
            provider: "kis",
            url: "http://fixture/internal/fills/stream?provider=kis".into(),
            ..source
        };
        let kis_request = kis_source.signed_request().unwrap().build().unwrap();
        let kis_timestamp = kis_request.headers()["X-Fill-Timestamp"].to_str().unwrap();
        let mut kis_mac = Hmac::<Sha256>::new_from_slice(&kis_source.secret).unwrap();
        kis_mac.update(
            format!("GET\n/internal/fills/stream\nprovider=kis\n{kis_timestamp}").as_bytes(),
        );
        assert_eq!(
            kis_request.headers()["X-Fill-Signature"].to_str().unwrap(),
            hex::encode(kis_mac.finalize().into_bytes())
        );
        assert_eq!(kis_request.url().query(), Some("provider=kis"));
    }

    #[test]
    fn gateway_broker_body_accepts_raw_fields_or_full_socket_document() {
        let fields = json!({"execno":"9"});
        let wrapped = socket_notice_doc("ls", "SC1", fields).unwrap();
        assert_eq!(wrapped["header"]["tr_cd"], "SC1");
        assert_eq!(wrapped["body"]["execno"], "9");
        let frame = json!({"header":{"tr_cd":"SC1"},"body":{"execno":"9"}});
        assert_eq!(
            socket_notice_doc("ls", "SC1", frame.clone()).unwrap(),
            frame
        );
        assert!(socket_notice_doc("ls", "AS1", frame).is_err());
    }

    #[tokio::test]
    async fn gateway_reconnecting_status_closes_all_subscribers() {
        let (hub, send) = gateway_hub();
        let mut first = hub
            .subscribe("unused", "SC1", async { panic!("no token") })
            .await
            .unwrap();
        send_sse(&send, "status", registered_status());
        assert!(matches!(
            next_event(&mut first).await,
            LsFillEvent::Registered(_)
        ));
        let mut second = hub
            .subscribe("unused", "AS1", async { panic!("no token") })
            .await
            .unwrap();
        assert!(
            matches!(next_event(&mut second).await, LsFillEvent::Registered(tr) if tr == "AS1")
        );
        send_sse(
            &send,
            "status",
            json!({"provider":"ls", "present":true,
            "session_state":"reconnecting", "registrations":""}),
        );
        for sub in [&mut first, &mut second] {
            loop {
                if let LsFillEvent::Closed(error) = next_event(sub).await {
                    assert!(error.contains("not registered"));
                    break;
                }
            }
        }
    }

    /// One LS socket peer driven step by step by the test.
    async fn scripted_ls() -> (
        String,
        mpsc::UnboundedReceiver<(String, String)>,
        mpsc::UnboundedSender<String>,
    ) {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("ws://{}", listener.local_addr().unwrap());
        let (seen_tx, seen_rx) = mpsc::unbounded_channel::<(String, String)>();
        let (out_tx, mut out_rx) = mpsc::unbounded_channel::<String>();
        tokio::spawn(async move {
            let (stream, _) = listener.accept().await.unwrap();
            let mut ws = tokio_tungstenite::accept_async(stream).await.unwrap();
            loop {
                tokio::select! {
                    message = ws.next() => {
                        let Some(Ok(Message::Text(text))) = message else { break };
                        let doc: Value = serde_json::from_str(&text).unwrap();
                        let _ = seen_tx.send((
                            doc["header"]["tr_type"].as_str().unwrap_or_default().to_string(),
                            doc["body"]["tr_cd"].as_str().unwrap_or_default().to_string(),
                        ));
                    }
                    out = out_rx.recv() => {
                        let Some(out) = out else { break };
                        if ws.send(Message::Text(out)).await.is_err() { break }
                    }
                }
            }
        });
        (url, seen_rx, out_tx)
    }

    fn production_account_ack(code: &str) -> String {
        json!({"header": {"rsp_cd": code, "rsp_msg": "정상처리되었습니다", "tr_cd": null, "tr_type": "1"}, "body": null})
            .to_string()
    }

    #[tokio::test]
    async fn socket_attributes_null_tr_cd_acks_to_one_outstanding_registration() {
        let (url, mut seen, out) = scripted_ls().await;
        let hub = socket_hub();
        let mut domestic = hub.subscribe(&url, "SC1", token()).await.unwrap();
        let mut overseas = hub.subscribe(&url, "AS1", token()).await.unwrap();
        let first = tokio::time::timeout(Duration::from_secs(2), seen.recv())
            .await
            .unwrap()
            .unwrap();
        assert_eq!(first, ("1".to_string(), "SC1".to_string()));
        // AS1 must not be sent while SC1's ACK is outstanding.
        assert!(
            tokio::time::timeout(Duration::from_millis(150), seen.recv())
                .await
                .is_err()
        );
        out.send(production_account_ack("00000")).unwrap();
        assert!(
            matches!(next_event(&mut domestic).await, LsFillEvent::Registered(tr) if tr == "SC1")
        );
        let second = tokio::time::timeout(Duration::from_secs(2), seen.recv())
            .await
            .unwrap()
            .unwrap();
        assert_eq!(second, ("1".to_string(), "AS1".to_string()));
        // A TR rejection (not the socket-level IGW00121 token error) belongs to AS1 only.
        out.send(production_account_ack("IGW00001")).unwrap();
        loop {
            match next_event(&mut overseas).await {
                LsFillEvent::Rejected { tr_cd, code, .. } => {
                    assert_eq!((tr_cd.as_str(), code.as_str()), ("AS1", "IGW00001"));
                    break;
                }
                LsFillEvent::Registered(tr) => assert_eq!(tr, "SC1"),
                other => panic!("unexpected {other:?}"),
            }
        }
        // An extra ACK with nothing outstanding is ignored, never attributed.
        out.send(production_account_ack("00000")).unwrap();
        tokio::time::sleep(Duration::from_millis(100)).await;
        assert!(matches!(
            domestic.rx.try_recv(),
            Err(_) | Ok(LsFillEvent::Rejected { .. })
        ));
        assert!(!hub_registered(&hub, "AS1").await);
    }

    async fn hub_registered(hub: &LsFillHub, tr_cd: &str) -> bool {
        let current = hub.current.lock().await;
        current.upgrade().is_some_and(|connection| {
            connection
                .registered
                .lock()
                .unwrap_or_else(|e| e.into_inner())
                .contains(tr_cd)
        })
    }

    #[tokio::test]
    async fn socket_silence_is_unconfirmed_then_a_data_frame_registers() {
        let (url, mut seen, out) = scripted_ls().await;
        let hub = socket_hub();
        let mut sub = hub.subscribe(&url, "SC1", token()).await.unwrap();
        let first = tokio::time::timeout(Duration::from_secs(2), seen.recv())
            .await
            .unwrap()
            .unwrap();
        assert_eq!(first.1, "SC1");
        // No ACK at all: Unconfirmed after the bound, never Registered or Closed.
        let event = tokio::time::timeout(
            LS_ACCOUNT_ACK_TIMEOUT + Duration::from_secs(2),
            sub.rx.recv(),
        )
        .await
        .unwrap()
        .unwrap();
        assert!(
            matches!(event, LsFillEvent::Unconfirmed(ref tr) if tr == "SC1"),
            "{event:?}"
        );
        assert!(!hub_registered(&hub, "SC1").await);
        // Non-fill account frames are ignored even with a fill-like body.
        for tr in LS_NON_FILL_ACCOUNT_TRS {
            out.send(json!({"header": {"tr_cd": tr}, "body": {"ordxctptncode": "11", "execno": "F1", "execqty": "3"}}).to_string())
                .unwrap();
        }
        out.send(
            json!({"header": {"tr_cd": "SC1"}, "body": {"ordno": "1", "execno": "9"}}).to_string(),
        )
        .unwrap();
        assert!(matches!(next_event(&mut sub).await, LsFillEvent::Registered(tr) if tr == "SC1"));
        match next_event(&mut sub).await {
            LsFillEvent::Notice { doc, .. } => assert_eq!(doc["header"]["tr_cd"], "SC1"),
            other => panic!("unexpected {other:?}"),
        }
        assert!(sub.rx.try_recv().is_err());
    }

    /// F218-R1 counterexample on the socket source: SC1 times out, AS1 is sent,
    /// then SC1's delayed anonymous success and a delayed anonymous failure
    /// arrive. Neither may register or reject AS1; its data frame confirms it.
    #[tokio::test]
    async fn socket_late_anonymous_acks_after_timeout_are_never_attributed() {
        let (url, mut seen, out) = scripted_ls().await;
        let hub = socket_hub();
        let domestic = hub.subscribe(&url, "SC1", token()).await.unwrap();
        let mut overseas = hub.subscribe(&url, "AS1", token()).await.unwrap();
        let first = tokio::time::timeout(Duration::from_secs(2), seen.recv())
            .await
            .unwrap()
            .unwrap();
        assert_eq!(first.1, "SC1");
        // No ACK for SC1: after the bound it is unconfirmed and AS1 follows.
        let second =
            tokio::time::timeout(LS_ACCOUNT_ACK_TIMEOUT + Duration::from_secs(2), seen.recv())
                .await
                .unwrap()
                .unwrap();
        assert_eq!(second, ("1".to_string(), "AS1".to_string()));
        let mut unconfirmed = BTreeSet::new();
        while unconfirmed.len() < 2 {
            match next_event(&mut overseas).await {
                LsFillEvent::Unconfirmed(tr) => {
                    unconfirmed.insert(tr);
                }
                other => panic!("unexpected {other:?}"),
            }
        }
        assert_eq!(
            unconfirmed,
            BTreeSet::from(["SC1".to_string(), "AS1".to_string()])
        );
        // SC1's delayed success, then a delayed TR failure: both anonymous.
        out.send(production_account_ack("00000")).unwrap();
        out.send(production_account_ack("IGW00001")).unwrap();
        tokio::time::sleep(Duration::from_millis(200)).await;
        assert!(!hub_registered(&hub, "AS1").await);
        assert!(!hub_registered(&hub, "SC1").await);
        if let Ok(event) = overseas.rx.try_recv() {
            panic!("anonymous ACK after timeout produced {event:?}");
        }
        // AS1's own data frame is the only confirmation.
        out.send(
            json!({"header": {"tr_cd": "AS1"}, "body": {"sOrdNo": "1", "sExecNO": "E1"}})
                .to_string(),
        )
        .unwrap();
        assert!(
            matches!(next_event(&mut overseas).await, LsFillEvent::Registered(tr) if tr == "AS1")
        );
        assert!(matches!(
            next_event(&mut overseas).await,
            LsFillEvent::Notice { .. }
        ));
        drop(domestic);
    }

    /// F218-R3: a data frame before the ACK deadline registers SC1; the deadline
    /// must not demote it to Unconfirmed, and later frames keep it registered.
    #[tokio::test]
    async fn socket_deadline_never_demotes_a_frame_confirmed_registration() {
        let (url, mut seen, out) = scripted_ls().await;
        let hub = socket_hub();
        let mut sub = hub.subscribe(&url, "SC1", token()).await.unwrap();
        let first = tokio::time::timeout(Duration::from_secs(2), seen.recv())
            .await
            .unwrap()
            .unwrap();
        assert_eq!(first.1, "SC1");
        out.send(json!({"header": {"tr_cd": "SC1"}, "body": {"ordno": "1"}}).to_string())
            .unwrap();
        assert!(matches!(next_event(&mut sub).await, LsFillEvent::Registered(tr) if tr == "SC1"));
        assert!(matches!(
            next_event(&mut sub).await,
            LsFillEvent::Notice { .. }
        ));
        // Past the ACK deadline with no ACK at all.
        tokio::time::sleep(LS_ACCOUNT_ACK_TIMEOUT + Duration::from_millis(500)).await;
        out.send(json!({"header": {"tr_cd": "SC1"}, "body": {"ordno": "2"}}).to_string())
            .unwrap();
        match next_event(&mut sub).await {
            LsFillEvent::Notice { doc, .. } => assert_eq!(doc["body"]["ordno"], "2"),
            other => panic!("registered SC1 was demoted or re-announced: {other:?}"),
        }
        assert!(sub.rx.try_recv().is_err());
        assert!(hub_registered(&hub, "SC1").await);
    }

    #[tokio::test]
    async fn gateway_non_fill_account_notices_are_ignored_and_stream_stays_open() {
        let (hub, send) = gateway_hub();
        let mut sub = hub
            .subscribe("unused", "SC1", async {
                panic!("gateway must not fetch token")
            })
            .await
            .unwrap();
        let mut us = hub
            .subscribe("unused", "AS1", async {
                panic!("gateway must not fetch token")
            })
            .await
            .unwrap();
        send_sse(&send, "status", registered_status());
        let fill_like = json!({"ordxctptncode": "11", "ordacntno": "SYNTHETIC_ACCOUNT_SENTINEL", "ordno": "1001",
            "execno": "F001", "shtnIsuno": "A005930", "bnstp": "2", "execqty": "3", "execprc": "71000",
            "sOrdxctPtnCode": "11", "sOrdNo": "1001", "sExecQty": "2", "sExecPrc": "211.25"});
        for (seq, tr) in LS_NON_FILL_ACCOUNT_TRS.iter().enumerate() {
            send_sse(
                &send,
                "notice",
                json!({"provider":"ls", "tr_cd": tr, "recv_ts": 1_700_000_000_000_i64,
                "seq": seq + 1, "session_id": "fixture-session", "body": fill_like}),
            );
        }
        send_sse(
            &send,
            "notice",
            json!({"provider":"ls", "tr_cd": "SC1", "recv_ts": 1_700_000_000_000_i64,
            "seq": 100, "session_id": "fixture-session", "body": fill_like}),
        );
        for sub in [&mut sub, &mut us] {
            loop {
                match next_event(sub).await {
                    LsFillEvent::Registered(_) => continue,
                    LsFillEvent::Notice { doc, metadata } => {
                        // The first and only notice is the SC1 sentinel.
                        assert_eq!(doc["header"]["tr_cd"], "SC1");
                        assert_eq!(metadata.unwrap().seq, 100);
                        break;
                    }
                    other => panic!("non-fill notice produced {other:?}"),
                }
            }
        }
        assert!(sub.rx.try_recv().is_err());
        // An unknown TR is still a contract error, not silently ignored.
        send_sse(
            &send,
            "notice",
            json!({"provider":"ls", "tr_cd": "ZZ9", "recv_ts": 1, "seq": 101,
            "session_id": "fixture-session", "body": {}}),
        );
        assert!(
            matches!(next_event(&mut sub).await, LsFillEvent::Closed(error) if error.contains("TR is invalid"))
        );
    }

    #[test]
    fn sse_parser_classifies_every_non_fill_ls_account_tr_as_ignored() {
        for tr in LS_NON_FILL_ACCOUNT_TRS {
            let frame = format!(
                "event: notice\ndata: {}",
                json!({"provider":"ls", "tr_cd": tr, "recv_ts": 1, "seq": 1,
                    "session_id": "fixture-session", "body": {"ordxctptncode": "11"}})
            );
            assert!(
                matches!(parse_fill_sse_frame(frame.as_bytes(), "ls"), Ok(FillSseFrame::Ignored { tr_cd }) if tr_cd == tr),
                "{tr} must be ignored, not a notice or a stream error"
            );
        }
        for tr in LS_FILL_TRS {
            let frame = format!(
                "event: notice\ndata: {}",
                json!({"provider":"ls", "tr_cd": tr, "recv_ts": 1, "seq": 1,
                    "session_id": "fixture-session", "body": {}})
            );
            assert!(matches!(
                parse_fill_sse_frame(frame.as_bytes(), "ls"),
                Ok(FillSseFrame::Notice { .. })
            ));
        }
        // KIS streams never treat LS account TRs as ignorable.
        let frame = format!(
            "event: notice\ndata: {}",
            json!({"provider":"kis", "tr_cd": "SC0", "recv_ts": 1, "seq": 1,
                "session_id": "fixture-session", "body": {}})
        );
        assert!(parse_fill_sse_frame(frame.as_bytes(), "kis").is_err());
    }

    #[tokio::test]
    async fn gateway_unconfirmed_status_is_open_but_never_registered() {
        let (hub, send) = gateway_hub();
        let mut sub = hub
            .subscribe("unused", "SC1", async {
                panic!("gateway must not fetch token")
            })
            .await
            .unwrap();
        send_sse(
            &send,
            "status",
            json!({"provider":"ls", "present":true, "session_state":"unconfirmed",
            "registrations":"[]", "sc1_state":"unconfirmed", "as1_state":"unconfirmed", "session_id":"fixture-session"}),
        );
        assert!(matches!(next_event(&mut sub).await, LsFillEvent::Unconfirmed(tr) if tr == "SC1"));
        // A late subscriber sees the cached unconfirmed state, not a registration.
        let mut late = hub
            .subscribe("unused", "SC1", async {
                panic!("gateway must not fetch token")
            })
            .await
            .unwrap();
        assert!(!late.already_registered);
        assert!(matches!(next_event(&mut late).await, LsFillEvent::Unconfirmed(tr) if tr == "SC1"));
        // Notices still flow while unconfirmed (lossy channel + REST reconciliation).
        send_sse(
            &send,
            "notice",
            json!({"provider":"ls", "tr_cd": "SC1", "recv_ts": 1_700_000_000_000_i64,
            "seq": 1, "session_id": "fixture-session", "body": {"ordno": "1"}}),
        );
        // The broadcast is shared and a register request may repeat the
        // cached state, so Unconfirmed can appear more than once (idempotent).
        loop {
            match next_event(&mut sub).await {
                LsFillEvent::Unconfirmed(tr) => assert_eq!(tr, "SC1"),
                LsFillEvent::Notice { .. } => break,
                other => panic!("unexpected {other:?}"),
            }
        }
        // The feed flips SC1 to registered after its first frame.
        send_sse(
            &send,
            "status",
            json!({"provider":"ls", "present":true, "session_state":"registered_partial",
            "registrations":"[\"SC1\"]", "sc1_state":"registered", "sc1_frame_confirmed":"1",
            "as1_state":"unconfirmed", "session_id":"fixture-session"}),
        );
        assert!(matches!(next_event(&mut sub).await, LsFillEvent::Registered(tr) if tr == "SC1"));
        assert!(sub.rx.try_recv().is_err());
    }
}
