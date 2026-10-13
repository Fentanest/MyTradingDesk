//! Browser-facing WebSocket endpoint for shared KIS realtime fanout/dedupe.
//!
//! The legacy 1-second KIS REST polling loop (FHKST01010200) that backed the
//! old orderbook panel was removed: the frontend orderbook moved to the
//! gateway's LS SSE stream (`/api/markets/realtime/orderbook-stream`, md:obtick)
//! and no consumer references the polling path anymore. A `?code=`-only
//! connection now gets an explicit error frame pointing at the SSE stream.
//! The lower-level KIS WebSocket decoder remains available in `kis_ws.rs`.

use std::{
    collections::{HashMap, HashSet},
    sync::Arc,
    time::Duration,
};

use aes::Aes256;
use anyhow::{anyhow, Context, Result};
use axum::{
    extract::{
        ws::{Message, WebSocket, WebSocketUpgrade},
        Query, State,
    },
    response::IntoResponse,
};
use base64::prelude::*;
use cbc::cipher::{block_padding::Pkcs7, BlockDecryptMut, KeyIvInit};
use futures::{sink::SinkExt, stream::StreamExt};
use serde::Deserialize;
use serde_json::{json, Value};
use tokio::{
    sync::{broadcast, mpsc, Mutex},
    task::JoinHandle,
};
use tokio_tungstenite::{connect_async, tungstenite::Message as TungsteniteMessage};
use tracing::{info, warn};

use crate::{kis_rest, kis_ws, state::EngineState};

#[derive(Debug, Deserialize)]
pub struct WsQuery {
    #[serde(default)]
    pub code: Option<String>,
    #[serde(default)]
    pub tr_id: Option<String>,
    #[serde(default)]
    pub tr_key: Option<String>,
    #[serde(default)]
    pub client: String,
    #[serde(default = "default_mode")]
    pub mode: String,
    #[serde(default = "default_user")]
    pub user: String,
}

fn default_mode() -> String {
    "vps".to_string()
}

fn default_user() -> String {
    "default".to_string()
}

type Aes256CbcDec = cbc::Decryptor<Aes256>;
type KISUpstreamSocket =
    tokio_tungstenite::WebSocketStream<tokio_tungstenite::MaybeTlsStream<tokio::net::TcpStream>>;
type KISUpstreamSender = futures::stream::SplitSink<KISUpstreamSocket, TungsteniteMessage>;
type KISUpstreamReceiver = futures::stream::SplitStream<KISUpstreamSocket>;

#[derive(Debug, Clone)]
struct CipherMaterial {
    key: String,
    iv: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Hash)]
struct SubscriptionKey {
    tr_id: String,
    tr_key: String,
}

impl SubscriptionKey {
    fn new(tr_id: &str, tr_key: &str) -> Result<Self> {
        let tr_id = tr_id.trim().to_ascii_uppercase();
        let tr_key = tr_key.trim().to_string();
        if tr_id.is_empty() || tr_key.is_empty() {
            return Err(anyhow!("tr_id and tr_key are required"));
        }
        Ok(Self { tr_id, tr_key })
    }
}

/// KIS WebSocket credentials remain available only for explicit execution
/// notices.  Market-data TRs use LS/store and must never obtain an Approval
/// key merely because they share a browser session with a fill subscription.
fn is_kis_execution_notice_tr_id(tr_id: &str) -> bool {
    kis_ws::is_execution_notice_tr_id(tr_id)
}

fn require_kis_execution_notice(subscription: &SubscriptionKey) -> Result<()> {
    if is_kis_execution_notice_tr_id(&subscription.tr_id) {
        return Ok(());
    }
    Err(anyhow!(
        "KIS realtime market-data subscription is disabled; only explicit execution notices are allowed"
    ))
}

#[derive(Debug, Clone, PartialEq, Eq, Hash)]
struct HubSessionKey {
    user: String,
    mode: String,
}

impl HubSessionKey {
    fn new(user: &str, mode: &str, _client: &str) -> Self {
        let user = if user.trim().is_empty() {
            default_user()
        } else {
            user.trim().to_string()
        };
        let mode = if mode.trim().is_empty() {
            default_mode()
        } else {
            mode.trim().to_string()
        };
        Self { user, mode }
    }
}

#[derive(Debug)]
struct HubSubscription {
    sender: broadcast::Sender<String>,
    ref_count: usize,
}

#[derive(Debug)]
enum HubCommand {
    Subscribe(SubscriptionKey),
    Unsubscribe(SubscriptionKey),
}

#[derive(Clone)]
struct HubSessionHandle {
    session_key: HubSessionKey,
    command_tx: mpsc::UnboundedSender<HubCommand>,
    system_tx: broadcast::Sender<String>,
    subscriptions: Arc<Mutex<HashMap<SubscriptionKey, HubSubscription>>>,
}

impl HubSessionHandle {
    fn is_closed(&self) -> bool {
        self.command_tx.is_closed()
    }

    fn subscribe_system(&self) -> broadcast::Receiver<String> {
        self.system_tx.subscribe()
    }

    async fn subscribe(
        &self,
        subscription: SubscriptionKey,
    ) -> Result<broadcast::Receiver<String>> {
        if crate::watch_bot::fill_notice_mode().map_err(anyhow::Error::msg)?
            == crate::watch_bot::FillNoticeMode::Gateway
        {
            return Err(anyhow!("KIS execution notices use the gateway fill stream"));
        }
        require_kis_execution_notice(&subscription)?;
        let mut subscriptions = self.subscriptions.lock().await;
        if let Some(existing) = subscriptions.get_mut(&subscription) {
            existing.ref_count += 1;
            return Ok(existing.sender.subscribe());
        }

        let (sender, receiver) = broadcast::channel(128);
        subscriptions.insert(
            subscription.clone(),
            HubSubscription {
                sender,
                ref_count: 1,
            },
        );
        drop(subscriptions);

        if self
            .command_tx
            .send(HubCommand::Subscribe(subscription.clone()))
            .is_err()
        {
            let mut subscriptions = self.subscriptions.lock().await;
            subscriptions.remove(&subscription);
            return Err(anyhow!("realtime hub session is closed"));
        }
        Ok(receiver)
    }

    async fn unsubscribe(&self, subscription: &SubscriptionKey) -> bool {
        let mut subscriptions = self.subscriptions.lock().await;
        let mut should_remove = false;
        let mut was_active = false;

        if let Some(entry) = subscriptions.get_mut(subscription) {
            was_active = true;
            if entry.ref_count > 1 {
                entry.ref_count -= 1;
            } else {
                should_remove = true;
            }
        }

        if should_remove {
            subscriptions.remove(subscription);
            drop(subscriptions);
            let _ = self
                .command_tx
                .send(HubCommand::Unsubscribe(subscription.clone()));
        }

        was_active
    }
}

#[derive(Clone, Default)]
pub struct RealtimeHub {
    sessions: Arc<Mutex<HashMap<HubSessionKey, Arc<HubSessionHandle>>>>,
}

impl RealtimeHub {
    pub fn new() -> Self {
        Self::default()
    }

    async fn session(
        &self,
        state: Arc<EngineState>,
        user: &str,
        mode: &str,
        client: &str,
    ) -> Arc<HubSessionHandle> {
        let session_key = HubSessionKey::new(user, mode, client);
        let mut sessions = self.sessions.lock().await;
        if let Some(existing) = sessions.get(&session_key) {
            if !existing.is_closed() {
                return existing.clone();
            }
        }

        let (command_tx, command_rx) = mpsc::unbounded_channel();
        let (system_tx, _) = broadcast::channel(128);
        let handle = Arc::new(HubSessionHandle {
            session_key: session_key.clone(),
            command_tx,
            system_tx,
            subscriptions: Arc::new(Mutex::new(HashMap::new())),
        });
        sessions.insert(session_key, handle.clone());
        tokio::spawn(run_hub_session(state, handle.clone(), command_rx));
        handle
    }

    /// Whether socket mode holds KIS subscriptions and claims the order key's
    /// realtime session. Gateway mode always leaves that session to the feed.
    pub(crate) async fn kis_order_key_in_use(&self) -> bool {
        self.kis_order_key_in_use_for_mode(crate::watch_bot::fill_notice_mode())
            .await
    }

    pub(crate) async fn kis_order_key_in_use_for_mode(
        &self,
        mode: Result<crate::watch_bot::FillNoticeMode, String>,
    ) -> bool {
        if !matches!(mode, Ok(crate::watch_bot::FillNoticeMode::Socket)) {
            return false;
        }
        let handles: Vec<Arc<HubSessionHandle>> =
            self.sessions.lock().await.values().cloned().collect();
        for handle in handles {
            if !handle.is_closed() && !handle.subscriptions.lock().await.is_empty() {
                return true;
            }
        }
        false
    }

    /// Subscribe an in-process runtime to the same ref-counted KIS stream used
    /// by browser clients. Dropping the returned guard releases the reference.
    pub(crate) async fn subscribe_internal(
        &self,
        state: Arc<EngineState>,
        user: &str,
        mode: &str,
        tr_id: &str,
        tr_key: &str,
    ) -> Result<InternalRealtimeSubscription> {
        let session = self.session(state, user, mode, "watch-bot").await;
        let key = SubscriptionKey::new(tr_id, tr_key)?;
        let receiver = session.subscribe(key.clone()).await?;
        Ok(InternalRealtimeSubscription {
            session,
            key: Some(key),
            receiver,
        })
    }
}

pub(crate) struct InternalRealtimeSubscription {
    session: Arc<HubSessionHandle>,
    key: Option<SubscriptionKey>,
    receiver: broadcast::Receiver<String>,
}

impl InternalRealtimeSubscription {
    pub(crate) async fn recv(&mut self) -> Result<String, broadcast::error::RecvError> {
        self.receiver.recv().await
    }
}

impl Drop for InternalRealtimeSubscription {
    fn drop(&mut self) {
        let Some(key) = self.key.take() else {
            return;
        };
        let session = self.session.clone();
        if let Ok(runtime) = tokio::runtime::Handle::try_current() {
            runtime.spawn(async move {
                let _ = session.unsubscribe(&key).await;
            });
        }
    }
}

#[derive(Debug, Deserialize)]
struct BrowserCommandPayload {
    action: String,
    #[serde(default)]
    tr_id: String,
    #[serde(default)]
    tr_key: String,
}

#[derive(Debug, Clone, PartialEq, Eq)]
enum BrowserCommand {
    Subscribe(SubscriptionKey),
    Unsubscribe(SubscriptionKey),
    Ping,
}

pub async fn ws_handler(
    State(state): State<Arc<EngineState>>,
    ws: WebSocketUpgrade,
    Query(q): Query<WsQuery>,
) -> impl IntoResponse {
    ws.on_upgrade(move |socket| handle_socket(state, socket, q))
}

async fn handle_socket(state: Arc<EngineState>, socket: WebSocket, q: WsQuery) {
    let initial_subscription = match optional_subscription(q.tr_id.as_deref(), q.tr_key.as_deref())
    {
        Ok(subscription) => subscription,
        Err(err) => {
            let (mut sender, _) = socket.split();
            let _ = sender
                .send(Message::Text(
                    json!({"type":"error","message": err.to_string()}).to_string(),
                ))
                .await;
            return;
        }
    };
    let tr_id = initial_subscription
        .as_ref()
        .map(|subscription| subscription.tr_id.clone())
        .unwrap_or_default();
    let tr_key = initial_subscription
        .as_ref()
        .map(|subscription| subscription.tr_key.clone())
        .or_else(|| q.code.clone())
        .unwrap_or_default();
    info!("ws connected (mode={}, tr_id={})", q.mode, tr_id);
    let (mut sender, receiver) = socket.split();

    let hello = json!({
        "type": "hello",
        "service": "core-engine-rust",
        "user": q.user,
        "mode": q.mode,
        "supports_multiplex": true,
        "subscribed": q.code.clone().unwrap_or_default(),
        "tr_id": tr_id,
        "tr_key": tr_key,
    })
    .to_string();
    if sender.send(Message::Text(hello)).await.is_err() {
        return;
    }

    if initial_subscription.is_some() || q.code.is_none() {
        handle_kis_socket(
            state,
            sender,
            receiver,
            &q.user,
            &q.mode,
            &q.client,
            initial_subscription,
        )
        .await;
        return;
    }

    // Legacy `?code=`-only connection: the 1-second KIS FHKST01010200 REST
    // polling loop that used to serve this path was removed — the orderbook
    // panel consumes the gateway's LS SSE stream now. Answer with an explicit
    // error frame (instead of silently polling KIS) and close.
    let code = q.code.unwrap_or(tr_key);
    let notice = json!({
        "type": "error",
        "stock_code": code,
        "message": "legacy KIS orderbook polling removed; use SSE /api/markets/realtime/orderbook-stream",
    })
    .to_string();
    let _ = sender.send(Message::Text(notice)).await;
    let _ = sender.send(Message::Close(None)).await;
    info!(
        "ws legacy orderbook-poll connection rejected (mode={}, tr_id={})",
        q.mode, tr_id
    );
}

async fn handle_kis_socket(
    state: Arc<EngineState>,
    mut sender: futures::stream::SplitSink<WebSocket, Message>,
    mut receiver: futures::stream::SplitStream<WebSocket>,
    user: &str,
    mode_str: &str,
    client: &str,
    initial_subscription: Option<SubscriptionKey>,
) {
    let session = state
        .realtime_hub
        .session(state.clone(), user, mode_str, client)
        .await;
    let (browser_tx, mut browser_rx) = mpsc::unbounded_channel::<String>();
    let mut active_subscriptions: HashMap<SubscriptionKey, JoinHandle<()>> = HashMap::new();

    let system_task = spawn_browser_forwarder(session.subscribe_system(), browser_tx.clone());

    if let Some(subscription) = initial_subscription {
        match session.subscribe(subscription.clone()).await {
            Ok(subscription_rx) => {
                active_subscriptions.insert(
                    subscription.clone(),
                    spawn_browser_forwarder(subscription_rx, browser_tx.clone()),
                );
            }
            Err(err) => {
                let _ = sender
                    .send(Message::Text(
                        json!({"type":"error","message":format!("subscribe failed: {err}")})
                            .to_string(),
                    ))
                    .await;
                system_task.abort();
                return;
            }
        }
    }

    loop {
        tokio::select! {
            outbound = browser_rx.recv() => {
                match outbound {
                    Some(payload) => {
                        if sender.send(Message::Text(payload)).await.is_err() {
                            break;
                        }
                    }
                    None => break,
                }
            }
            msg = receiver.next() => {
                match msg {
                    Some(Ok(Message::Text(text))) => {
                        match parse_browser_command(&text) {
                            Ok(Some(BrowserCommand::Subscribe(subscription))) => {
                                let already_active = active_subscriptions.contains_key(&subscription);
                                if !already_active {
                                    match session.subscribe(subscription.clone()).await {
                                        Ok(subscription_rx) => {
                                            active_subscriptions.insert(
                                                subscription.clone(),
                                                spawn_browser_forwarder(subscription_rx, browser_tx.clone()),
                                            );
                                        }
                                        Err(err) => {
                                            let error = json!({
                                                "type": "error",
                                                "action": "subscribe",
                                                "tr_id": subscription.tr_id,
                                                "tr_key": subscription.tr_key,
                                                "message": err.to_string(),
                                            }).to_string();
                                            if sender.send(Message::Text(error)).await.is_err() {
                                                break;
                                            }
                                            continue;
                                        }
                                    }
                                }
                                let ack = json!({
                                    "type": "subscribed",
                                    "tr_id": subscription.tr_id,
                                    "tr_key": subscription.tr_key,
                                    "already_active": already_active,
                                }).to_string();
                                if sender.send(Message::Text(ack)).await.is_err() {
                                    break;
                                }
                            }
                            Ok(Some(BrowserCommand::Unsubscribe(subscription))) => {
                                if let Some(task) = active_subscriptions.remove(&subscription) {
                                    task.abort();
                                }
                                let was_active = session.unsubscribe(&subscription).await;
                                let ack = json!({
                                    "type": "unsubscribed",
                                    "tr_id": subscription.tr_id,
                                    "tr_key": subscription.tr_key,
                                    "was_active": was_active,
                                }).to_string();
                                if sender.send(Message::Text(ack)).await.is_err() {
                                    break;
                                }
                            }
                            Ok(Some(BrowserCommand::Ping)) => {
                                if sender.send(Message::Text(json!({"type":"pong"}).to_string())).await.is_err() {
                                    break;
                                }
                            }
                            Ok(None) => {}
                            Err(err) => {
                                let error = json!({
                                    "type": "error",
                                    "message": err.to_string(),
                                }).to_string();
                                if sender.send(Message::Text(error)).await.is_err() {
                                    break;
                                }
                            }
                        }
                    }
                    Some(Ok(Message::Ping(bytes))) => match sender.send(Message::Pong(bytes)).await {
                        Ok(()) => {}
                        Err(_) => break,
                    },
                    Some(Ok(Message::Close(_))) | None => break,
                    Some(Err(err)) => {
                        warn!("ws receive error: {}", err);
                        break;
                    }
                    _ => {}
                }
            }
        }
    }

    system_task.abort();
    let active_count = active_subscriptions.len();
    for (subscription, task) in active_subscriptions.into_iter() {
        task.abort();
        let _ = session.unsubscribe(&subscription).await;
    }
    info!(
        "ws disconnected (mode={}, active_subscriptions={})",
        mode_str, active_count
    );
}

fn spawn_browser_forwarder(
    mut receiver: broadcast::Receiver<String>,
    sender: mpsc::UnboundedSender<String>,
) -> JoinHandle<()> {
    tokio::spawn(async move {
        loop {
            match receiver.recv().await {
                Ok(message) => {
                    if sender.send(message).is_err() {
                        break;
                    }
                }
                Err(broadcast::error::RecvError::Lagged(_)) => continue,
                Err(broadcast::error::RecvError::Closed) => break,
            }
        }
    })
}

async fn run_hub_session(
    state: Arc<EngineState>,
    handle: Arc<HubSessionHandle>,
    mut command_rx: mpsc::UnboundedReceiver<HubCommand>,
) {
    let Some(auth) = state.auth.as_ref() else {
        broadcast_system(
            &handle.system_tx,
            &handle.session_key,
            "error",
            Some("KIS environment credentials not loaded".to_string()),
            0,
        );
        return;
    };

    let mode = match kis_rest::Mode::from_str(&handle.session_key.mode) {
        Ok(mode) => mode,
        Err(error) => {
            broadcast_system(
                &handle.system_tx,
                &handle.session_key,
                "error",
                Some(error.to_string()),
                0,
            );
            return;
        }
    };
    let Some((app_key, app_sec)) = auth.config().creds_for(mode) else {
        broadcast_system(
            &handle.system_tx,
            &handle.session_key,
            "error",
            Some("missing KIS app credentials for requested mode".to_string()),
            0,
        );
        return;
    };

    let mut active_subscriptions: HashSet<SubscriptionKey> = HashSet::new();
    let mut cipher_by_tr_id: HashMap<String, CipherMaterial> = HashMap::new();
    let mut approval_key = String::new();
    let mut upstream_sender: Option<KISUpstreamSender> = None;
    let mut upstream_receiver: Option<KISUpstreamReceiver> = None;

    loop {
        if !active_subscriptions.is_empty()
            && (upstream_sender.is_none() || upstream_receiver.is_none())
        {
            if !matches!(
                crate::watch_bot::fill_notice_mode(),
                Ok(crate::watch_bot::FillNoticeMode::Socket)
            ) {
                broadcast_system(
                    &handle.system_tx,
                    &handle.session_key,
                    "reconnect_failed",
                    Some("KIS execution notices use the gateway fill stream".to_string()),
                    active_subscriptions.len(),
                );
                break;
            }
            // subscribe() already enforces the execution-notice allowlist.  Keep
            // a second defensive check here so a future internal command path
            // cannot turn a mixed subscription set into an Approval request.
            if let Some(disallowed) = active_subscriptions
                .iter()
                .find(|subscription| !is_kis_execution_notice_tr_id(&subscription.tr_id))
            {
                broadcast_system(
                    &handle.system_tx,
                    &handle.session_key,
                    "reconnect_failed",
                    Some(format!("disallowed KIS realtime TR: {}", disallowed.tr_id)),
                    active_subscriptions.len(),
                );
                break;
            }
            match connect_kis_upstream(&state, mode, &app_key, &app_sec, "execution").await {
                Ok((new_approval_key, mut new_upstream_sender, new_upstream_receiver)) => {
                    for subscription in active_subscriptions.iter() {
                        if let Err(err) = send_subscription_message(
                            &mut new_upstream_sender,
                            &new_approval_key,
                            subscription,
                            true,
                        )
                        .await
                        {
                            warn!("hub subscribe replay failed: {}", err);
                        }
                    }
                    approval_key = new_approval_key;
                    upstream_sender = Some(new_upstream_sender);
                    upstream_receiver = Some(new_upstream_receiver);
                    broadcast_system(
                        &handle.system_tx,
                        &handle.session_key,
                        "connected",
                        None,
                        active_subscriptions.len(),
                    );
                }
                Err(err) => {
                    broadcast_system(
                        &handle.system_tx,
                        &handle.session_key,
                        "reconnect_failed",
                        Some(err.to_string()),
                        active_subscriptions.len(),
                    );
                    tokio::time::sleep(Duration::from_millis(500)).await;
                    continue;
                }
            }
        }

        tokio::select! {
            command = command_rx.recv() => {
                match command {
                    Some(HubCommand::Subscribe(subscription)) => {
                        let is_new = active_subscriptions.insert(subscription.clone());
                        if is_new {
                            if let Some(upstream_sender) = upstream_sender.as_mut() {
                                if let Err(err) = send_subscription_message(
                                    upstream_sender,
                                    &approval_key,
                                    &subscription,
                                    true,
                                ).await {
                                    warn!("hub subscribe failed: {}", err);
                                    broadcast_system(
                                        &handle.system_tx,
                                        &handle.session_key,
                                        "subscribe_failed",
                                        Some(err.to_string()),
                                        active_subscriptions.len(),
                                    );
                                }
                            }
                        }
                    }
                    Some(HubCommand::Unsubscribe(subscription)) => {
                        if active_subscriptions.remove(&subscription) {
                            if let Some(upstream_sender) = upstream_sender.as_mut() {
                                if let Err(err) = send_subscription_message(
                                    upstream_sender,
                                    &approval_key,
                                    &subscription,
                                    false,
                                ).await {
                                    warn!("hub unsubscribe failed: {}", err);
                                }
                            }
                            if active_subscriptions.is_empty() {
                                cipher_by_tr_id.clear();
                                approval_key.clear();
                                upstream_sender = None;
                                upstream_receiver = None;
                            }
                        }
                    }
                    None => break,
                }
            }
            upstream_message = async {
                match upstream_receiver.as_mut() {
                    Some(receiver) => receiver.next().await,
                    None => std::future::pending().await,
                }
            } => {
                match upstream_message {
                    Some(Ok(TungsteniteMessage::Text(text))) => {
                        if is_pingpong_frame(&text) {
                            if let Some(upstream_sender) = upstream_sender.as_mut() {
                                let _ = upstream_sender
                                    .send(TungsteniteMessage::Pong(text.clone().into_bytes()))
                                    .await;
                            }
                        }
                        if let Some((cipher_tr_id, cipher)) = extract_cipher_material(&text) {
                            cipher_by_tr_id.insert(cipher_tr_id, cipher);
                        }
                        let normalized = match maybe_decrypt_frame(&text, &cipher_by_tr_id) {
                            Ok(value) => value,
                            Err(err) => {
                                warn!("kis ws decrypt failed: {}", err);
                                text
                            }
                        };
                        fanout_upstream_frame(&handle, &normalized, &active_subscriptions).await;
                    }
                    Some(Ok(TungsteniteMessage::Close(_))) | None => {
                        broadcast_system(
                            &handle.system_tx,
                            &handle.session_key,
                            "reconnecting",
                            None,
                            active_subscriptions.len(),
                        );
                        cipher_by_tr_id.clear();
                        approval_key.clear();
                        upstream_sender = None;
                        upstream_receiver = None;
                    }
                    Some(Ok(_)) => {}
                    Some(Err(err)) => {
                        warn!("kis hub ws receive error: {}", err);
                        broadcast_system(
                            &handle.system_tx,
                            &handle.session_key,
                            "reconnecting",
                            Some(err.to_string()),
                            active_subscriptions.len(),
                        );
                        cipher_by_tr_id.clear();
                        approval_key.clear();
                        upstream_sender = None;
                        upstream_receiver = None;
                    }
                }
            }
        }
    }

    broadcast_system(
        &handle.system_tx,
        &handle.session_key,
        "session_closed",
        None,
        active_subscriptions.len(),
    );
}

fn to_browser_frame(text: &str, active_subscriptions: &HashSet<SubscriptionKey>) -> Value {
    match kis_ws::decode(text) {
        Ok(frame) => match frame.kind.clone() {
            kis_ws::FrameKind::Trade => {
                let tr_key = resolve_browser_tr_key(&frame, text, active_subscriptions);
                let tr_id = frame.tr_id.clone();
                let data = frame.trade;
                json!({
                    "type": "trade",
                    "tr_id": tr_id,
                    "tr_key": tr_key,
                    "data": data,
                })
            }
            kis_ws::FrameKind::Asking => {
                let tr_key = resolve_browser_tr_key(&frame, text, active_subscriptions);
                let tr_id = frame.tr_id.clone();
                let data = frame.asking;
                json!({
                    "type": "orderbook",
                    "tr_id": tr_id,
                    "tr_key": tr_key,
                    "stock_code": tr_key,
                    "timestamp": crate::util::now_kst_naive().format("%Y-%m-%d %H:%M:%S").to_string(),
                    "data": data,
                })
            }
            kis_ws::FrameKind::System => json!({
                "type": "system",
                "tr_id": system_frame_tr_id(text).unwrap_or_default(),
                "tr_key": resolve_browser_tr_key(&frame, text, active_subscriptions),
                "data": frame.raw_body,
            }),
            kis_ws::FrameKind::Notice => {
                let tr_key = resolve_browser_tr_key(&frame, text, active_subscriptions);
                let tr_id = frame.tr_id.clone();
                let data = frame.notice;
                json!({
                    "type": "notice",
                    "tr_id": tr_id,
                    "tr_key": tr_key,
                    "data": data,
                })
            }
            other => {
                let tr_key = resolve_browser_tr_key(&frame, text, active_subscriptions);
                json!({
                    "type": "kis_frame",
                    "tr_id": frame.tr_id,
                    "tr_key": tr_key,
                    "kind": other,
                    "raw_body": frame.raw_body,
                })
            }
        },
        Err(err) => json!({
            "type": "raw",
            "tr_id": pipe_frame_tr_id(text).unwrap_or_default(),
            "tr_key": infer_subscription_key(
                active_subscriptions,
                &pipe_frame_tr_id(text).unwrap_or_default(),
            ),
            "raw_body": text,
            "warning": err.to_string(),
        }),
    }
}

async fn fanout_upstream_frame(
    handle: &HubSessionHandle,
    text: &str,
    active_subscriptions: &HashSet<SubscriptionKey>,
) {
    let frame = to_browser_frame(text, active_subscriptions);
    let payload = frame.to_string();
    let frame_type = frame
        .get("type")
        .and_then(|value| value.as_str())
        .unwrap_or_default();

    if frame_type == "system" {
        let _ = handle.system_tx.send(payload.clone());
    }

    let targets = resolve_subscription_targets(&frame, active_subscriptions);
    if targets.is_empty() {
        return;
    }

    let senders = {
        let subscriptions = handle.subscriptions.lock().await;
        targets
            .iter()
            .filter_map(|target| subscriptions.get(target).map(|entry| entry.sender.clone()))
            .collect::<Vec<_>>()
    };

    for sender in senders {
        let _ = sender.send(payload.clone());
    }
}

fn resolve_subscription_targets(
    frame: &Value,
    active_subscriptions: &HashSet<SubscriptionKey>,
) -> Vec<SubscriptionKey> {
    let tr_id = frame
        .get("tr_id")
        .and_then(|value| value.as_str())
        .unwrap_or_default();
    let tr_key = frame
        .get("tr_key")
        .and_then(|value| value.as_str())
        .or_else(|| frame.get("stock_code").and_then(|value| value.as_str()))
        .unwrap_or_default();

    if !tr_id.is_empty() && !tr_key.is_empty() {
        if let Ok(target) = SubscriptionKey::new(tr_id, tr_key) {
            if active_subscriptions.contains(&target) {
                return vec![target];
            }
        }
    }

    let matching = active_subscriptions
        .iter()
        .filter(|subscription| !tr_id.is_empty() && subscription.tr_id == tr_id)
        .cloned()
        .collect::<Vec<_>>();

    if matching.len() == 1 {
        return matching;
    }

    Vec::new()
}

fn broadcast_system(
    system_tx: &broadcast::Sender<String>,
    session_key: &HubSessionKey,
    event: &str,
    message: Option<String>,
    subscription_count: usize,
) {
    let payload = json!({
        "type": "system",
        "event": event,
        "user": session_key.user,
        "mode": session_key.mode,
        "subscriptions": subscription_count,
        "message": message,
    })
    .to_string();
    let _ = system_tx.send(payload);
}

async fn send_subscription_message(
    upstream_sender: &mut KISUpstreamSender,
    approval_key: &str,
    subscription: &SubscriptionKey,
    on: bool,
) -> Result<()> {
    let payload =
        kis_ws::subscribe_payload(approval_key, &subscription.tr_id, &subscription.tr_key, on)
            .to_string();
    upstream_sender
        .send(TungsteniteMessage::Text(payload))
        .await
        .map_err(|err| anyhow!("upstream subscribe write failed: {err}"))
}

async fn connect_kis_upstream(
    state: &Arc<EngineState>,
    mode: kis_rest::Mode,
    app_key: &str,
    app_sec: &str,
    origin: &str,
) -> Result<(String, KISUpstreamSender, KISUpstreamReceiver)> {
    let approval_key = kis_rest::issue_approval_key(&state.http, mode, app_key, app_sec, origin)
        .await
        .context("approval key failed")?;
    let (upstream, _) = connect_async(mode.ws_host())
        .await
        .context("kis ws connect failed")?;
    let (upstream_sender, upstream_receiver) = upstream.split();
    Ok((approval_key, upstream_sender, upstream_receiver))
}

fn optional_subscription(
    tr_id: Option<&str>,
    tr_key: Option<&str>,
) -> Result<Option<SubscriptionKey>> {
    match (tr_id, tr_key) {
        (None, None) => Ok(None),
        (Some(tr_id), Some(tr_key)) => Ok(Some(SubscriptionKey::new(tr_id, tr_key)?)),
        _ => Err(anyhow!("tr_id and tr_key must be provided together")),
    }
}

fn parse_browser_command(text: &str) -> Result<Option<BrowserCommand>> {
    let trimmed = text.trim();
    if !trimmed.starts_with('{') {
        return Ok(None);
    }
    let payload: BrowserCommandPayload =
        serde_json::from_str(trimmed).context("invalid realtime command json")?;
    match payload.action.as_str() {
        "subscribe" => Ok(Some(BrowserCommand::Subscribe(SubscriptionKey::new(
            &payload.tr_id,
            &payload.tr_key,
        )?))),
        "unsubscribe" => Ok(Some(BrowserCommand::Unsubscribe(SubscriptionKey::new(
            &payload.tr_id,
            &payload.tr_key,
        )?))),
        "ping" => Ok(Some(BrowserCommand::Ping)),
        other => Err(anyhow!("unsupported realtime action: {other}")),
    }
}

fn resolve_browser_tr_key(
    frame: &kis_ws::Frame,
    text: &str,
    active_subscriptions: &HashSet<SubscriptionKey>,
) -> String {
    match frame.kind {
        kis_ws::FrameKind::Trade => frame
            .trade
            .as_ref()
            .map(|trade| trade.code.clone())
            .unwrap_or_else(|| infer_subscription_key(active_subscriptions, &frame.tr_id)),
        kis_ws::FrameKind::Asking => frame
            .asking
            .as_ref()
            .map(|asking| asking.stock_code.clone())
            .unwrap_or_else(|| infer_subscription_key(active_subscriptions, &frame.tr_id)),
        kis_ws::FrameKind::Notice => {
            let subscribed_key = infer_subscription_key(active_subscriptions, &frame.tr_id);
            if subscribed_key.is_empty() {
                frame
                    .notice
                    .as_ref()
                    .map(|notice| notice.symbol.clone())
                    .unwrap_or_default()
            } else {
                subscribed_key
            }
        }
        kis_ws::FrameKind::System => system_frame_tr_key(text).unwrap_or_else(|| {
            infer_subscription_key(
                active_subscriptions,
                &system_frame_tr_id(text).unwrap_or_default(),
            )
        }),
        _ => infer_subscription_key(active_subscriptions, &frame.tr_id),
    }
}

fn infer_subscription_key(active_subscriptions: &HashSet<SubscriptionKey>, tr_id: &str) -> String {
    let mut keys: Vec<String> = active_subscriptions
        .iter()
        .filter(|subscription| subscription.tr_id == tr_id)
        .map(|subscription| subscription.tr_key.clone())
        .collect();
    keys.sort();
    keys.dedup();
    keys.into_iter().next().unwrap_or_default()
}

fn is_pingpong_frame(text: &str) -> bool {
    system_frame_tr_id(text)
        .map(|tr_id| tr_id == "PINGPONG")
        .unwrap_or(false)
}

fn extract_cipher_material(text: &str) -> Option<(String, CipherMaterial)> {
    let value: Value = serde_json::from_str(text).ok()?;
    let tr_id = value
        .get("header")?
        .get("tr_id")?
        .as_str()?
        .to_ascii_uppercase();
    let output = value.get("body")?.get("output")?;
    let key = output.get("key")?.as_str()?.to_string();
    let iv = output.get("iv")?.as_str()?.to_string();
    Some((tr_id, CipherMaterial { key, iv }))
}

fn maybe_decrypt_frame(text: &str, ciphers: &HashMap<String, CipherMaterial>) -> Result<String> {
    let parts: Vec<&str> = text.splitn(4, '|').collect();
    if parts.len() < 4 || parts[0] != "1" {
        return Ok(text.to_string());
    }

    let tr_id = parts[1].to_ascii_uppercase();
    let count = parts[2];
    let payload = parts[3];
    let cipher = ciphers
        .get(&tr_id)
        .with_context(|| format!("missing cipher material for tr_id={tr_id}"))?;
    let decrypted = decrypt_aes256_cbc_base64(&cipher.key, &cipher.iv, payload)?;
    Ok(format!("0|{tr_id}|{count}|{decrypted}"))
}

fn decrypt_aes256_cbc_base64(key: &str, iv: &str, cipher_text: &str) -> Result<String> {
    let mut decoded = BASE64_STANDARD
        .decode(cipher_text)
        .context("base64 decode failed")?;
    let decryptor = Aes256CbcDec::new_from_slices(key.as_bytes(), iv.as_bytes())
        .map_err(|err| anyhow!("cipher init failed: {err}"))?;
    let plaintext = decryptor
        .decrypt_padded_mut::<Pkcs7>(&mut decoded)
        .map_err(|err| anyhow!("pkcs7 decrypt failed: {err}"))?;
    String::from_utf8(plaintext.to_vec()).context("plaintext is not valid utf-8")
}

fn system_frame_tr_id(text: &str) -> Option<String> {
    let value: Value = serde_json::from_str(text).ok()?;
    value
        .get("header")?
        .get("tr_id")?
        .as_str()
        .map(|tr_id| tr_id.to_string())
}

fn system_frame_tr_key(text: &str) -> Option<String> {
    let value: Value = serde_json::from_str(text).ok()?;
    value
        .get("header")?
        .get("tr_key")?
        .as_str()
        .map(|tr_key| tr_key.to_string())
}

fn pipe_frame_tr_id(text: &str) -> Option<String> {
    let mut parts = text.splitn(4, '|');
    parts.next()?;
    parts.next().map(|tr_id| tr_id.to_ascii_uppercase())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn gateway_mode_never_claims_kis_order_key_even_with_live_socket_subscriptions() {
        let hub = RealtimeHub::new();
        let (command_tx, _command_rx) = mpsc::unbounded_channel();
        let (system_tx, _) = broadcast::channel(1);
        let (sender, _) = broadcast::channel(1);
        let key = SubscriptionKey::new("H0STCNI0", "SYNTHETIC_HTS").unwrap();
        let session_key = HubSessionKey::new("synthetic-user", "prod", "fixture");
        let handle = Arc::new(HubSessionHandle {
            session_key: session_key.clone(),
            command_tx,
            system_tx,
            subscriptions: Arc::new(Mutex::new(HashMap::from([(
                key,
                HubSubscription {
                    sender,
                    ref_count: 1,
                },
            )]))),
        });
        hub.sessions.lock().await.insert(session_key, handle);
        assert!(
            hub.kis_order_key_in_use_for_mode(Ok(crate::watch_bot::FillNoticeMode::Socket))
                .await
        );
        assert!(
            !hub.kis_order_key_in_use_for_mode(Ok(crate::watch_bot::FillNoticeMode::Gateway))
                .await
        );
    }
    use cbc::cipher::BlockEncryptMut;

    type Aes256CbcEnc = cbc::Encryptor<Aes256>;

    #[test]
    fn browser_frame_maps_trade_tick() {
        let body = "005930^093015^70000^0^150^0.21^0^0^0^0^0^0^100";
        let raw = format!("0|H0STCNT0|001|{body}");
        let subscriptions = HashSet::new();
        let frame = to_browser_frame(&raw, &subscriptions);

        assert_eq!(frame["type"], "trade");
        assert_eq!(frame["tr_id"], "H0STCNT0");
        assert_eq!(frame["tr_key"], "005930");
        assert_eq!(frame["data"]["code"], "005930");
    }

    #[test]
    fn browser_frame_n18_a1f_preserves_optional_market_metadata() {
        let mut fields = vec!["0"; 47];
        fields[0] = "005930";
        fields[1] = "160001";
        fields[2] = "70000";
        fields[46] = "3";
        let raw = format!("0|H0STCNT0|1|{}", fields.join("^"));
        let frame = to_browser_frame(&raw, &HashSet::new());

        assert_eq!(frame["data"]["market_class_code"], "3");
        assert_eq!(frame["data"]["market_phase"], "after");
    }

    #[test]
    fn browser_frame_preserves_unknown_payloads() {
        let subscriptions = HashSet::new();
        let frame = to_browser_frame("unexpected payload", &subscriptions);

        assert_eq!(frame["type"], "raw");
        assert_eq!(frame["tr_id"], "");
        assert_eq!(frame["tr_key"], "");
    }

    #[test]
    fn browser_frame_maps_asking_book() {
        let body = "005930^093015^0^70100^70200^70300^70400^70500^70600^70700^70800^70900^71000^70000^69900^69800^69700^69600^69500^69400^69300^69200^69100^100^90^80^70^60^50^40^30^20^10^110^120^130^140^150^160^170^180^190^200^550^650^0^0^70500^300^0^0^0^1000";
        let raw = format!("0|H0STASP0|001|{body}");
        let subscriptions = HashSet::new();
        let frame = to_browser_frame(&raw, &subscriptions);

        assert_eq!(frame["type"], "orderbook");
        assert_eq!(frame["tr_id"], "H0STASP0");
        assert_eq!(frame["tr_key"], "005930");
        assert_eq!(frame["data"]["stock_code"], "005930");
        assert_eq!(frame["data"]["ask_prices"][0], 70100.0);
    }

    #[test]
    fn resolve_targets_prefers_exact_subscription_key() {
        let active = HashSet::from([
            SubscriptionKey::new("H0STASP0", "005930").unwrap(),
            SubscriptionKey::new("H0STASP0", "000660").unwrap(),
        ]);
        let frame = json!({
            "type": "orderbook",
            "tr_id": "H0STASP0",
            "tr_key": "000660",
            "stock_code": "000660",
        });

        let targets = resolve_subscription_targets(&frame, &active);

        assert_eq!(targets.len(), 1);
        assert_eq!(
            targets[0],
            SubscriptionKey::new("H0STASP0", "000660").unwrap()
        );
    }

    #[test]
    fn extracts_cipher_material_from_system_response() {
        let raw = r#"{"header":{"tr_id":"H0STCNI0","tr_key":"dttest11"},"body":{"rt_cd":"0","msg1":"SUBSCRIBE SUCCESS","output":{"iv":"1234567890abcdef","key":"12345678901234567890123456789012"}}}"#;
        let (tr_id, cipher) = extract_cipher_material(raw).unwrap();

        assert_eq!(tr_id, "H0STCNI0");
        assert_eq!(cipher.iv, "1234567890abcdef");
        assert_eq!(cipher.key, "12345678901234567890123456789012");
    }

    #[test]
    fn decrypts_notice_frames() {
        let key = "12345678901234567890123456789012";
        let iv = "1234567890abcdef";
        let plaintext = "cust1^12345678^1001^0999^02^00^00^00^005930^3^70100^093015^N^2^Y^001^3^acct^0^KRX^N^^00^^Samsung Elec^70100";
        let encrypted = encrypt_test_payload(key, iv, plaintext);
        let raw = format!("1|H0STCNI0|001|{encrypted}");
        let ciphers = HashMap::from([(
            "H0STCNI0".to_string(),
            CipherMaterial {
                key: key.to_string(),
                iv: iv.to_string(),
            },
        )]);

        let normalized = maybe_decrypt_frame(&raw, &ciphers).unwrap();
        assert_eq!(normalized, format!("0|H0STCNI0|001|{plaintext}"));

        let subscriptions = HashSet::from([SubscriptionKey::new("H0STCNI0", "dttest11").unwrap()]);
        let frame = to_browser_frame(&normalized, &subscriptions);
        assert_eq!(frame["type"], "notice");
        assert_eq!(frame["data"]["account_no"], "12345678");
        assert_eq!(frame["data"]["symbol"], "005930");
        assert_eq!(frame["data"]["fill_qty"], 3);
        assert_eq!(frame["tr_key"], "dttest11");
    }

    #[test]
    fn parses_subscribe_command() {
        let command =
            parse_browser_command(r#"{"action":"subscribe","tr_id":"h0stcnt0","tr_key":"005930"}"#)
                .unwrap();

        assert_eq!(
            command,
            Some(BrowserCommand::Subscribe(
                SubscriptionKey::new("H0STCNT0", "005930").unwrap(),
            ))
        );
    }

    #[test]
    fn approval_allowlist_accepts_execution_notices_and_rejects_market_data() {
        for tr_id in kis_ws::KIS_EXECUTION_NOTICE_TR_IDS {
            let subscription = SubscriptionKey::new(tr_id, "customer").unwrap();
            assert!(require_kis_execution_notice(&subscription).is_ok());
            let decoded = kis_ws::decode(&format!("0|{tr_id}|001|fixture")).unwrap();
            assert!(matches!(decoded.kind, kis_ws::FrameKind::Notice));
        }

        for tr_id in ["HDFSASP0", "H0STASP0", "H0STCNT0"] {
            let subscription = SubscriptionKey::new(tr_id, "005930").unwrap();
            let error = require_kis_execution_notice(&subscription).unwrap_err();
            assert!(error
                .to_string()
                .contains("market-data subscription is disabled"));
        }
    }

    #[test]
    fn hub_session_key_ignores_client_id() {
        let left = HubSessionKey::new("alice", "prod", "client-a");
        let right = HubSessionKey::new("alice", "prod", "client-b");

        assert_eq!(left, right);
    }

    fn encrypt_test_payload(key: &str, iv: &str, plaintext: &str) -> String {
        let cipher = Aes256CbcEnc::new_from_slices(key.as_bytes(), iv.as_bytes()).unwrap();
        let mut buf = plaintext.as_bytes().to_vec();
        let msg_len = buf.len();
        buf.resize(msg_len + 16, 0u8);
        let ciphertext = cipher
            .encrypt_padded_mut::<Pkcs7>(&mut buf, msg_len)
            .unwrap()
            .to_vec();
        BASE64_STANDARD.encode(ciphertext)
    }
}
