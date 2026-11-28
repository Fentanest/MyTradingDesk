//! LS connection reservations only. Neither grants nor boot IDs prove data coverage.
use crate::ls_coordinator::Client;
use serde::Deserialize;
use serde_json::{json, Value};
use std::sync::{
    atomic::{AtomicU64, Ordering},
    Arc, OnceLock,
};

pub(crate) fn process_boot_id() -> Result<&'static str, String> {
    static BOOT: OnceLock<Result<String, String>> = OnceLock::new();
    BOOT.get_or_init(|| {
        use std::io::Read;
        let mut bytes = [0_u8; 16];
        std::fs::File::open("/dev/urandom")
            .and_then(|mut file| file.read_exact(&mut bytes))
            .map_err(|_| "LS 연결 기동 식별값 생성 실패".to_string())?;
        Ok(hex::encode(bytes))
    })
    .as_ref()
    .map(String::as_str)
    .map_err(Clone::clone)
}
#[derive(Clone, Deserialize)]
struct Slot {
    caller: String,
    boot_id: String,
    slot: String,
    revision: u64,
    state: String,
}
#[derive(Clone, Deserialize)]
struct Snapshot {
    schema_version: u32,
    limit: u32,
    occupied: u32,
    complete: bool,
    owners: std::collections::BTreeMap<String, String>,
    slots: Vec<Slot>,
}
impl Snapshot {
    fn matches(&self, boot: &str, revision: u64, state: &str) -> bool {
        self.owners.get("core-engine").is_some_and(|v| v == boot)
            && self.slots.iter().any(|row| {
                row.caller == "core-engine"
                    && row.boot_id == boot
                    && row.slot == "fills"
                    && row.revision == revision
                    && row.state == state
            })
    }
}
struct ControlError {
    code: String,
    snapshot: Option<Snapshot>,
    detail: Option<String>,
}
impl std::fmt::Display for ControlError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let label = match self.code.as_str() {
            "ws_session_capacity_unavailable" => "연결 한도 사용 중",
            "owner_unconfirmed" | "ws_session_owner_unconfirmed" => "수신기·코어 기동 미확인",
            "owner_boot_mismatch" => "기동 식별값 불일치",
            "socket_close_unconfirmed" => "이전 연결 종료 미확인",
            "release_unconfirmed" => "연결 반환 미확인",
            "unsupported_ws_session_contract" => "예약 계약 판본 불일치",
            "ws_session_persistence_unavailable" => "중앙 예약 저장 실패",
            _ => "중앙 예약 응답 미확인",
        };
        write!(f, "LS 연결 예약: {label} ({})", self.code)?;
        if let Some(detail) = &self.detail {
            write!(f, " · {detail}")?;
        }
        if let Some(s) = &self.snapshot {
            write!(f, " · 마지막 확인 {}/{}", s.occupied, s.limit)?;
        }
        Ok(())
    }
}
impl ControlError {
    fn not_granted(&self) -> bool {
        self.snapshot.is_some()
            && matches!(
                self.code.as_str(),
                "ws_session_capacity_unavailable"
                    | "owner_unconfirmed"
                    | "owner_boot_mismatch"
                    | "socket_close_unconfirmed"
                    | "stale_socket_revision"
                    | "socket_revision_already_closed"
                    | "invalid_socket_slot"
                    | "invalid_process_boot_id"
                    | "unsupported_ws_session_contract"
                    | "coordinator_unavailable"
            )
    }
}
struct State {
    started: bool,
    predecessor: Option<String>,
    sequence: u64,
    active: Option<u64>,
    last: Option<Snapshot>,
}
pub(crate) struct SocketSessions {
    client: Client,
    boot: String,
    state: tokio::sync::Mutex<State>, // Control only: never held by frame handlers.
    closed: AtomicU64,
}
impl SocketSessions {
    pub(crate) fn new(client: Client) -> Result<Arc<Self>, String> {
        if client.caller() != "core-engine" {
            return Err("LS 연결 예약 호출 주체 미확인".into());
        }
        Ok(Arc::new(Self {
            client,
            boot: process_boot_id()?.into(),
            state: tokio::sync::Mutex::new(State {
                started: false,
                predecessor: None,
                sequence: 0,
                active: None,
                last: None,
            }),
            closed: AtomicU64::new(0),
        }))
    }
    async fn call(
        &self,
        state: &mut State,
        action: &str,
        revision: Option<u64>,
        previous: Option<&str>,
    ) -> Result<(), ControlError> {
        let mut request =
            json!({"schema_version":1,"caller":"core-engine","boot_id":self.boot,"action":action});
        if let Some(previous) = previous {
            request["previous_boot_id"] = json!(previous)
        }
        if let Some(revision) = revision {
            request["slot"] = json!("fills");
            request["revision"] = json!(revision)
        }
        if action == "release" {
            request["close_completed"] = json!(true)
        }
        let (success, reply) = self
            .client
            .socket_session_rpc(&request)
            .await
            .map_err(|error| ControlError {
                code: "control_unavailable".into(),
                snapshot: None,
                detail: Some(format!("{error:#}")),
            })?;
        let data = if success {
            reply.clone()
        } else {
            reply
                .pointer("/details/ws_sessions")
                .cloned()
                .unwrap_or(Value::Null)
        };
        let snapshot = serde_json::from_value::<Snapshot>(data).ok().filter(|s| {
            s.schema_version == 1
                && s.limit == 3
                && s.occupied <= s.limit
                && s.slots.iter().filter(|row| row.state == "reserved").count()
                    == s.occupied as usize
        });
        if let Some(s) = &snapshot {
            state.last = Some(s.clone())
        }
        if !success {
            return Err(ControlError {
                code: reply["code"]
                    .as_str()
                    .unwrap_or("control_unavailable")
                    .into(),
                snapshot,
                detail: None,
            });
        }
        if snapshot.is_none() {
            return Err(ControlError {
                code: "unsupported_ws_session_contract".into(),
                snapshot: None,
                detail: None,
            });
        }
        Ok(())
    }
    async fn ensure_locked(&self, state: &mut State) -> Result<(), String> {
        if state.started {
            return Ok(());
        }
        if state.predecessor.is_none() {
            self.call(state, "status", None, None)
                .await
                .map_err(|e| e.to_string())?;
            state.predecessor = Some(
                state
                    .last
                    .as_ref()
                    .unwrap()
                    .owners
                    .get("core-engine")
                    .cloned()
                    .unwrap_or_default(),
            );
        }
        let previous = state.predecessor.clone().unwrap();
        self.call(state, "start", None, Some(&previous))
            .await
            .map_err(|e| e.to_string())?;
        if state.last.as_ref().unwrap().owners.get("core-engine") != Some(&self.boot) {
            return Err("LS 연결 기동 등록 미확인".into());
        }
        state.started = true;
        Ok(())
    }
    pub(crate) async fn ensure_boot(&self) -> Result<(), String> {
        self.ensure_locked(&mut *self.state.lock().await).await
    }
    async fn flush_locked(&self, state: &mut State) -> Result<(), String> {
        let Some(revision) = state.active else {
            return Ok(());
        };
        if self.closed.load(Ordering::SeqCst) != revision {
            return Err("LS 연결 예약: 이전 연결 종료 미확인".into());
        }
        self.call(state, "release", Some(revision), None)
            .await
            .map_err(|e| e.to_string())?;
        if !state
            .last
            .as_ref()
            .unwrap()
            .matches(&self.boot, revision, "released")
        {
            return Err(ControlError {
                code: "release_unconfirmed".into(),
                snapshot: state.last.clone(),
                detail: None,
            }
            .to_string());
        }
        state.active = None;
        Ok(())
    }
    async fn flush_closed(&self, revision: u64) -> Result<(), String> {
        let mut state = self.state.lock().await;
        if state.active != Some(revision) {
            return Ok(());
        }
        self.flush_locked(&mut state).await
    }
    pub(crate) async fn reserve(self: &Arc<Self>) -> Result<SocketReservation, String> {
        let mut state = self.state.lock().await;
        self.ensure_locked(&mut state).await?;
        self.flush_locked(&mut state).await?;
        state.sequence = state
            .sequence
            .checked_add(1)
            .ok_or_else(|| "LS 연결 예약 순번 소진".to_string())?;
        let revision = state.sequence;
        let result = self.call(&mut state, "reserve", Some(revision), None).await;
        if let Err(error) = result {
            if !error.not_granted() {
                // No dial occurred. Record that the local socket is closed,
                // and explicitly return an uncertain grant (no TTL inference).
                state.active = Some(revision);
                self.closed.store(revision, Ordering::SeqCst);
                if let Err(close) = self.flush_locked(&mut state).await {
                    return Err(format!("{error}; {close}"));
                }
            }
            return Err(error.to_string());
        }
        let snapshot = state.last.as_ref().unwrap();
        if !snapshot.complete || !snapshot.matches(&self.boot, revision, "reserved") {
            state.active = Some(revision);
            self.closed.store(revision, Ordering::SeqCst);
            let close = self
                .flush_locked(&mut state)
                .await
                .err()
                .unwrap_or_default();
            return Err(format!("LS 연결 예약 적용 미확인 {close}"));
        }
        state.active = Some(revision);
        Ok(SocketReservation {
            owner: self.clone(),
            revision,
            closed: true,
        })
    }
}

// The outer connection task owns this guard while serve() borrows it. During
// cancellation, the borrowed connect/stream future is dropped before this guard.
pub(crate) struct SocketReservation {
    owner: Arc<SocketSessions>,
    revision: u64,
    closed: bool,
}
impl SocketReservation {
    pub(crate) fn opened(&mut self) {
        self.closed = false
    }
    pub(crate) fn socket_closed(&mut self) {
        self.closed = true
    }
}
impl Drop for SocketReservation {
    fn drop(&mut self) {
        if !self.closed {
            return;
        } // No affirmative close fact: retain the slot.
        self.owner.closed.store(self.revision, Ordering::SeqCst);
        if let Ok(runtime) = tokio::runtime::Handle::try_current() {
            let owner = self.owner.clone();
            let revision = self.revision;
            runtime.spawn(async move {
                if let Err(error) = owner.flush_closed(revision).await {
                    tracing::warn!(%error,"LS socket close return remains unconfirmed")
                }
            });
        }
    }
}
