//! Client for the provider-wide LS REST coordinator.
//!
//! `LsAuth`'s old `pace_gate` protects one Rust process only. The coordinator is
//! the shared pre-send boundary for Rust, Go and Python callers; production sets
//! `LS_COORDINATOR_URL`, and a configured coordinator fails closed rather than
//! silently bypassing it.
//!
//! B2 follow-up: paged LS requests can carry the broker response `tr_cont_key`
//! separately from the body cursor used for scheduling. Dropping that key (or
//! inventing it from an unrelated CTS field) was rejected because LS requires the
//! exact previous response key when the next request sends `tr_cont=Y`.
//! N1 additionally preserves the coordinator's exact payload token and rejects
//! response-body read failures; a missing body is never synthesized as empty JSON.
//! Data queries use the shared coordinator limits on every day; legacy window
//! metadata remains signed but is not required for query admission.

use anyhow::{anyhow, Context, Result};
use hmac::{Hmac, Mac};
use serde::{Deserialize, Serialize};
use serde_json::{value::RawValue, Value};
use sha2::Sha256;
use std::sync::{
    atomic::{AtomicU64, Ordering},
    Arc,
};

/// Signed as part of the exact `/v2/execute` JSON and therefore also bound to
/// the coordinator's request fingerprint.  Epoch seconds are absolute UTC;
/// read-queue and order admission calendars create these bounds upstream.
/// The coordinator only compares the signed immutable window with its clock.
#[derive(Debug, Clone, Copy, Deserialize, Serialize, PartialEq, Eq)]
pub(crate) struct ExecutionWindow {
    pub start_utc: i64,
    pub end_utc: i64,
}

#[derive(Debug, Clone)]
pub struct Client {
    base: String,
    http: reqwest::Client,
    caller: String,
    secret: Arc<Vec<u8>>,
    sequence: Arc<AtomicU64>,
}

/// One coordinator request's LS continuation headers. Keeping the broker key
/// and the Y/N switch together prevents a caller from shifting positional
/// arguments and keeps transport method signatures bounded.
#[derive(Debug, Clone, Copy)]
pub struct Continuation<'a> {
    key: &'a str,
    enabled: bool,
}

pub(crate) struct ExecuteInput<'a> {
    pub(crate) tr: &'a str,
    pub(crate) lane: &'a str,
    pub(crate) cursor: &'a str,
    pub(crate) work_unit: &'a str,
    pub(crate) body: &'a Value,
    pub(crate) continuation: Continuation<'a>,
    pub(crate) execution_window: Option<ExecutionWindow>,
    pub(crate) max_physical_attempts: Option<u8>,
}

impl<'a> Continuation<'a> {
    pub fn new(key: &'a str, enabled: bool) -> Self {
        Self { key, enabled }
    }
}

// Canonical and N1 US equity period ingesters set this task-local context. It is
// serialized inside the signed request; merely using g3204 cannot opt out.
tokio::task_local! { static US_EQUITY_PERIOD: bool; }
pub(crate) async fn us_equity_period_scope<F: std::future::Future>(future: F) -> F::Output {
    US_EQUITY_PERIOD.scope(true, future).await
}
fn us_equity_period() -> bool {
    US_EQUITY_PERIOD.try_with(|v| *v).unwrap_or(false)
}
fn is_false(value: &bool) -> bool {
    !value
}

#[derive(Debug, Clone, Serialize)]
struct ExecuteRequest<'a> {
    request_id: &'a str,
    caller: &'a str,
    tr: &'a str,
    lane: &'a str,
    logical_work_id: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    cursor: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    continuation_key: &'a str,
    profile: &'a str,
    continuation: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    execution_window: Option<ExecutionWindow>,
    #[serde(skip_serializing_if = "Option::is_none")]
    max_physical_attempts: Option<u8>,
    #[serde(skip_serializing_if = "is_false")]
    confirmed_us_equity_period: bool,
    body: &'a Value,
}

#[derive(Clone, Serialize)]
struct WsTokenRequest<'a> {
    caller: &'a str,
    profile: &'a str,
    #[serde(skip_serializing_if = "Option::is_none")]
    rejected_token: Option<&'a str>,
    ws_session_schema_version: u32,
    process_boot_id: &'a str,
}

#[derive(Debug, Clone, Deserialize)]
struct WsTokenResponse {
    access_token: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ExecuteResponse {
    pub order_response:Option<crate::order_response::Decision>,
    pub status: u16,
    pub headers: std::collections::HashMap<String, String>,
    /// Exact JSON token carried in the coordinator `payload` member. The parsed
    /// Consumers may parse it independently; this byte representation is the
    /// audit hash target and must not be reconstructed from the parsed value.
    pub raw_payload: String,
    pub attempts: u32,
    pub result: String,
    pub outcome_unknown: bool,
    pub error: Option<String>,
}

/// A key-local authentication failure must survive anyhow context without the
/// broker's raw 401/403 text turning it into a provider-wide outage.
#[derive(Debug, thiserror::Error)]
#[error("credential_unavailable")]
pub(crate) struct CredentialUnavailable {
    pub(crate) all_eligible_unavailable: bool,
}

#[derive(Debug, Deserialize)]
struct ExecuteResponseWire {
    #[serde(default)]
    order_response:Option<crate::order_response::Decision>,
    #[serde(default)]
    all_eligible_unavailable: bool,
    status: u16,
    headers: std::collections::HashMap<String, String>,
    payload: Box<RawValue>,
    #[serde(default)]
    attempts: u32,
    result: String,
    outcome_unknown: bool,
    error: Option<String>,
}

// Diagnostics must never turn a valid broker result into a provider failure.

impl TryFrom<ExecuteResponseWire> for ExecuteResponse {
    type Error = serde_json::Error;

    fn try_from(wire: ExecuteResponseWire) -> Result<Self, Self::Error> {
        let raw_payload = wire.payload.get().to_string();
        let _: Value = serde_json::from_str(&raw_payload)?;
        Ok(Self {
            order_response:wire.order_response,
            status: wire.status,
            headers: wire.headers,
            raw_payload,
            attempts: wire.attempts,
            result: wire.result,
            outcome_unknown: wire.outcome_unknown,
            error: wire.error,
        })
    }
}

impl Client {
    #[cfg(test)]
    pub(crate) fn test_fixture(base: String) -> Self {
        Self {
            base,
            http: reqwest::Client::new(),
            caller: "fixture".into(),
            secret: Arc::new(vec![b'x'; 32]),
            sequence: Arc::new(AtomicU64::new(0)),
        }
    }

    #[cfg(test)]
    pub(crate) fn test_core_fixture(base:String)->Self {
        let mut client=Self::test_fixture(base);
        client.caller="core-engine".into();
        client
    }

    pub fn from_env() -> Option<Self> {
        Self::from_env_for(
            None,
            "LS_COORDINATOR_AUTH_SECRET_FILE",
            "/run/secrets/ls_coordinator_core_engine",
        )
    }

    /// Construct a separately authenticated coordinator principal on the same
    /// network endpoint. Track E ingestion uses this instead of relabeling the
    /// broad core-engine principal, so the server can enforce a narrow TR/lane
    /// allowlist before any broker request is admitted.
    pub fn from_env_for(
        caller_override: Option<&str>,
        secret_env: &str,
        default_secret_path: &str,
    ) -> Option<Self> {
        let base = std::env::var("LS_COORDINATOR_URL")
            .ok()
            .map(|value| value.trim().trim_end_matches('/').to_string())
            .filter(|value| !value.is_empty())?;
        let caller = caller_override
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(str::to_string)
            .or_else(|| {
                std::env::var("LS_COORDINATOR_CALLER")
                    .ok()
                    .map(|value| value.trim().to_string())
                    .filter(|value| !value.is_empty())
            })
            .unwrap_or_else(|| "core-engine".to_string());
        let secret_path = std::env::var(secret_env)
            .ok()
            .filter(|value| !value.trim().is_empty())
            .unwrap_or_else(|| default_secret_path.to_string());
        let secret = std::fs::read(secret_path).ok()?;
        let secret = secret
            .into_iter()
            .filter(|byte| !byte.is_ascii_whitespace())
            .collect::<Vec<_>>();
        if secret.len() < 32 {
            return None;
        }
        let http = crate::net_egress::ipv4_client_builder()
            .timeout(std::time::Duration::from_secs(300))
            .build()
            .expect("LS coordinator HTTP client");
        Some(Self {
            base,
            http,
            caller,
            secret: Arc::new(secret),
            sequence: Arc::new(AtomicU64::new(0)),
        })
    }

    pub(crate) async fn execute(&self, input: ExecuteInput<'_>) -> Result<ExecuteResponse> {
        let ExecuteInput {
            tr,
            lane,
            cursor,
            work_unit,
            body,
            continuation,
            execution_window,
            max_physical_attempts,
        } = input;
        let request_id = format!(
            "{}-{}-{}",
            self.caller,
            chrono::Utc::now().timestamp_nanos_opt().unwrap_or_default(),
            self.sequence.fetch_add(1, Ordering::Relaxed),
        );
        let request = ExecuteRequest {
            confirmed_us_equity_period: us_equity_period(),
            request_id: &request_id,
            caller: &self.caller,
            tr,
            lane,
            logical_work_id: work_unit,
            cursor,
            continuation_key: continuation.key,
            profile: "prod",
            continuation: continuation.enabled,
            execution_window,
            max_physical_attempts,
            body,
        };
        let encoded = serde_json::to_vec(&request).context("LS coordinator execute encode")?;
        let mut mac = Hmac::<Sha256>::new_from_slice(&self.secret)
            .map_err(|_| anyhow!("LS coordinator HMAC secret invalid"))?;
        mac.update(&encoded);
        let signature = hex::encode(mac.finalize().into_bytes());

        let transport_attempts = max_physical_attempts.unwrap_or(3).clamp(1, 3);
        for attempt in 1..=transport_attempts {
            let sent = self
                .http
                .post(format!("{}/v2/execute", self.base))
                .header("content-type", "application/json")
                .header("X-LS-Signature", &signature)
                .body(encoded.clone())
                .send()
                .await;
            let response = match sent {
                Ok(response) => response,
                Err(error) if attempt < transport_attempts => {
                    tokio::time::sleep(coordinator_retry_delay(u32::from(attempt))).await;
                    tracing::warn!("LS coordinator execute retry {attempt}: {error}");
                    continue;
                }
                Err(error) => {
                    return Err(error).context("LS coordinator execute");
                }
            };
            let status = response.status();
            let text = if crate::history_cache::display_acquisition::active() {
                crate::history_cache::display_acquisition::body(response).await?
            } else {
                response
                    .text()
                    .await
                    .context("LS coordinator execute response body")?
            };
            if status.is_server_error() && attempt < transport_attempts {
                tokio::time::sleep(coordinator_retry_delay(u32::from(attempt))).await;
                continue;
            }
            if !status.is_success() {
                return Err(anyhow!(
                    "LS coordinator v2 rejected {tr}: status={status} body={}",
                    text.chars().take(240).collect::<String>()
                ));
            }
            let wire: ExecuteResponseWire =
                serde_json::from_str(&text).context("LS coordinator execute json")?;
            if wire.result == "credential_unavailable" {
                return Err(CredentialUnavailable {
                    all_eligible_unavailable: wire.all_eligible_unavailable,
                }
                .into());
            }
            let parsed =
                ExecuteResponse::try_from(wire).context("LS coordinator execute payload json")?;
            if parsed.result == "queued_outside_window" {
                return Err(anyhow!("queued_outside_window"));
            }
            if let Some(saved)=&parsed.order_response {
                let decision=if !saved.supported(){crate::order_response::decide(crate::order_response::Input::default())}else if parsed.outcome_unknown{saved.unproven()}else{saved.clone()};
                if decision.outcome!=crate::order_response::ACCEPTED {return Err(crate::order_response::ResponseError::new(decision,parsed.raw_payload.as_bytes().to_vec()).into());}
            }
            if parsed.outcome_unknown {
                return Err(anyhow!(
                    "LS {tr} outcome_unknown after central send: {}",
                    parsed.result
                ));
            }
            return Ok(parsed);
        }
        Err(anyhow!("LS coordinator execute retries exhausted for {tr}"))
    }

    pub(crate) fn caller(&self) -> &str { &self.caller }

    async fn signed_socket_post(&self,path:&str,encoded:Vec<u8>)->Result<reqwest::Response> {
        let mut mac=Hmac::<Sha256>::new_from_slice(&self.secret).map_err(|_|anyhow!("LS coordinator HMAC secret invalid"))?;
        mac.update(&encoded);
        self.http.post(format!("{}{path}",self.base)).header("content-type","application/json")
            .header("X-LS-Signature",hex::encode(mac.finalize().into_bytes())).body(encoded)
            .send().await.context("LS coordinator signed socket control")
    }

    pub(crate) async fn socket_session_rpc(&self,request:&Value)->Result<(bool,Value)> {
        let encoded=serde_json::to_vec(request).context("LS socket reservation encode")?;
        let response=self.signed_socket_post("/v2/ws-sessions",encoded).await?;
        let success=response.status().is_success();
        let value=response.json::<Value>().await.context("LS socket reservation response")?;
        Ok((success,value))
    }

    /// Secret feedback is signed in the existing request body, never logged.
    /// The coordinator invalidates only its matching token generation (CAS).
    pub async fn ws_token_after_rejection(&self, rejected_token: Option<&str>) -> Result<String> {
        let boot = crate::ls_socket_sessions::process_boot_id().map_err(anyhow::Error::msg)?;
        let request = WsTokenRequest {
            caller: &self.caller,
            profile: "prod",
            rejected_token,
            ws_session_schema_version: 1,
            process_boot_id: boot,
        };
        let encoded = serde_json::to_vec(&request).context("LS coordinator ws-token encode")?;
        let response = self.signed_socket_post("/v2/ws-token", encoded).await.context("LS coordinator ws-token")?;
        let status = response.status();
        let text = response
            .text()
            .await
            .context("LS coordinator ws-token response body")?;
        if !status.is_success() {
            return Err(anyhow!(
                "LS coordinator ws-token rejected: status={status} body={}",
                text.chars().take(160).collect::<String>()
            ));
        }
        let parsed: WsTokenResponse =
            serde_json::from_str(&text).context("LS coordinator ws-token json")?;
        if parsed.access_token.trim().is_empty() {
            return Err(anyhow!("LS coordinator ws-token response is empty"));
        }
        if rejected_token == Some(parsed.access_token.as_str()) {
            return Err(anyhow!("LS coordinator returned the rejected websocket token"));
        }
        Ok(parsed.access_token)
    }
}

/// Bounded exponential retry with per-process/time jitter. This only retries
/// coordinator admission; it never resends an already-issued broker request.
fn coordinator_retry_delay(attempt: u32) -> std::time::Duration {
    let exponent = attempt.saturating_sub(1).min(5);
    let base_ms = (200u64.saturating_mul(1u64 << exponent)).min(3_200);
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .subsec_nanos() as u64;
    let jitter_percent = 80 + nanos % 41;
    std::time::Duration::from_millis(base_ms * jitter_percent / 100)
}

#[cfg(test)]
mod tests {
    use super::{coordinator_retry_delay, ExecuteRequest, ExecuteResponse, ExecuteResponseWire};
    use serde_json::json;

    #[tokio::test]
    async fn mk1_credential_wire_survives_rpc_and_context() {
        use super::*;
        for all in [false, true] {
            let app = axum::Router::new().route("/v2/execute", axum::routing::post(move || async move {
                axum::Json(json!({"status":401,"headers":{},"payload":{"error":"invalid token"},"attempts":1,"result":"credential_unavailable","all_eligible_unavailable":all,"outcome_unknown":false}))
            }));
            let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
            let address = listener.local_addr().unwrap();
            let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
            let client = Client::test_fixture(format!("http://{address}"));
            let body = json!({"t8451InBlock":{}});
            let error = client
                .execute(ExecuteInput {
                    tr: "t8451",
                    lane: "interactive",
                    cursor: "",
                    work_unit: "mk1",
                    body: &body,
                    continuation: Continuation::new("", false),
                    execution_window: None,
                    max_physical_attempts: Some(1),
                })
                .await
                .unwrap_err()
                .context("LS invalid token status=401 outer context");
            assert_eq!(
                error
                    .downcast_ref::<CredentialUnavailable>()
                    .unwrap()
                    .all_eligible_unavailable,
                all
            );
            server.abort();
        }
    }

    #[tokio::test]
    async fn explicit_unknown_preserves_typed_unknown_even_with_saved_known_decision() {
        use super::*;
        for rejected in [false,true] {
            let body=if rejected {json!({"rsp_cd":"01234"})} else {json!({"CSPAT00601OutBlock2":{"OrdNo":17}})};
            let decision=crate::order_response::classify("ls","/stock/order","CSPAT00601",200,body.to_string().as_bytes(),true);
            assert_eq!(decision.outcome,if rejected{crate::order_response::REJECTED}else{crate::order_response::ACCEPTED});
            let app=axum::Router::new().route("/v2/execute",axum::routing::post(move||{let body=body.clone();let decision=decision.clone();async move {axum::Json(json!({"status":200,"headers":{},"payload":body,"attempts":1,"result":"outcome_unknown","outcome_unknown":true,"order_response":decision}))}}));
            let listener=tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();let address=listener.local_addr().unwrap();assert!(address.ip().is_loopback());
            let server=tokio::spawn(async move {axum::serve(listener,app).await.unwrap()});
            let client=Client::test_fixture(format!("http://{address}"));let request=json!({"CSPAT00601InBlock1":{}});
            let error=client.execute(ExecuteInput{tr:"CSPAT00601",lane:"execution/account-critical",cursor:"",work_unit:"unknown-proof",body:&request,continuation:Continuation::new("",false),execution_window:None,max_physical_attempts:Some(1)}).await.unwrap_err();
            let typed=error.downcast_ref::<crate::order_response::ResponseError>().expect("explicit unknown retains structured result");
            assert_eq!(typed.decision.outcome,crate::order_response::UNKNOWN);
            assert!(typed.decision.error_json()["sent"].is_null());
            if !rejected {assert_eq!(typed.decision.received_order_id,"17");assert!(typed.decision.order_id.is_empty());}
            server.abort();
        }
    }

    #[tokio::test]
    async fn execute_http_failure_obeys_retry_budget() {
        use super::*;
        use axum::http::StatusCode;
        use std::sync::{
            atomic::{AtomicUsize, Ordering},
            Arc,
        };

        for (status, code, limit, calls_expected) in [
            (StatusCode::SERVICE_UNAVAILABLE, "service_unavailable", None, 3),
            (StatusCode::GATEWAY_TIMEOUT, "upstream_timeout", None, 3),
            (StatusCode::SERVICE_UNAVAILABLE, "service_unavailable", Some(1), 1),
            (StatusCode::GATEWAY_TIMEOUT, "upstream_timeout", Some(1), 1),
            (StatusCode::UNPROCESSABLE_ENTITY, "validation_error", None, 1),
        ] {
            let calls = Arc::new(AtomicUsize::new(0));
            let observed = Arc::clone(&calls);
            let app = axum::Router::new().route(
                "/v2/execute",
                axum::routing::post(move || {
                    let call = observed.fetch_add(1, Ordering::Relaxed) + 1;
                    async move {
                        if call == 3 {
                            return (
                                StatusCode::OK,
                                axum::Json(json!({
                                    "status": 200, "headers": {}, "payload": {}, "attempts": 1,
                                    "result": "success", "outcome_unknown": false
                                })),
                            );
                        }
                        (status, axum::Json(json!({"code": code})))
                    }
                }),
            );
            let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
            let address = listener.local_addr().unwrap();
            let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
            let client = Client::test_fixture(format!("http://{address}"));
            let body = json!({"t8454InBlock": {}});
            let result = client
                .execute(ExecuteInput {
                    tr: "t8454",
                    lane: "interactive-market-data",
                    cursor: "",
                    work_unit: "retry-budget",
                    body: &body,
                    continuation: Continuation::new("", false),
                    execution_window: None,
                    max_physical_attempts: limit,
                })
                .await;
            server.abort();

            assert_eq!(calls.load(Ordering::Relaxed), calls_expected, "{status}");
            if calls_expected == 3 {
                assert_eq!(result.unwrap().status, 200);
            } else {
                let error = result.unwrap_err().to_string();
                assert!(error.contains(&format!("status={}", status.as_u16())), "{error}");
                assert!(error.contains(code), "{error}");
            }
        }
    }

    #[test]
    fn retry_delay_is_exponential_jittered_and_bounded() {
        for attempt in 1..=8 {
            let delay = coordinator_retry_delay(attempt).as_millis();
            let exponent = attempt.saturating_sub(1).min(5);
            let base = (200u128 * (1u128 << exponent)).min(3_200);
            assert!((base * 80 / 100..=base * 120 / 100).contains(&delay));
        }
    }

    #[test]
    fn execute_request_keeps_continuation_key_separate_from_body_cursor() {
        let body = json!({"o3101InBlock": {"gubun": ""}});
        let request = ExecuteRequest {
            confirmed_us_equity_period: false,
            request_id: "test-request",
            caller: "core-engine",
            tr: "o3101",
            lane: "live-refresh",
            logical_work_id: "o3101",
            cursor: "",
            continuation_key: "broker-page-key",
            profile: "prod",
            continuation: true,
            execution_window: None,
            max_physical_attempts: None,
            body: &body,
        };
        let encoded = serde_json::to_value(request).expect("serialize execute request");

        assert!(encoded.get("cursor").is_none());
        assert_eq!(encoded["continuation_key"], "broker-page-key");
        assert_eq!(encoded["continuation"], true);
    }

    #[tokio::test]
    async fn background_period_without_window_reaches_coordinator() {
        use super::*;
        let app = axum::Router::new().route("/v2/execute", axum::routing::post(|| async {
            axum::Json(json!({"status":200,"headers":{},"payload":{"close":123},"attempts":1,"result":"success","outcome_unknown":false}))
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let client = Client::test_fixture(format!("http://{address}"));
        let body = json!({"g3204InBlock":{"gubun":"3"}});
        let response = client
            .execute(ExecuteInput {
                tr: "g3204",
                lane: "background-repair/backfill",
                cursor: "",
                work_unit: "week",
                body: &body,
                continuation: Continuation::new("", false),
                execution_window: None,
                max_physical_attempts: Some(1),
            })
            .await
            .unwrap();
        assert_eq!(response.status, 200);
        assert_eq!(
            serde_json::from_str::<Value>(&response.raw_payload).unwrap()["close"],
            123
        );
        server.abort();
    }

    #[test]
    fn execute_response_preserves_the_exact_payload_token() {
        let wire: ExecuteResponseWire = serde_json::from_str(
            r#"{"status":200,"headers":{},"payload": { "rsp_cd" : "00000", "rows" : [] },"sent_at":"2026-09-04T00:00:00Z","attempts":1,"result":"success","outcome_unknown":false,"error":null}"#,
        )
        .unwrap();
        let response = ExecuteResponse::try_from(wire).unwrap();
        assert_eq!(
            response.raw_payload,
            r#"{ "rsp_cd" : "00000", "rows" : [] }"#
        );
    }

    #[test]
    fn cal0_wire_attempts_survive_optional_diagnostics() {
        let mut value = serde_json::json!({"status":200,"headers":{},"payload":{},"attempts":3,"result":"success","outcome_unknown":false,"error":null});
        let _old: ExecuteResponseWire = serde_json::from_value(value.clone()).unwrap();
        value["queue_wait_ms"] = serde_json::json!(1100);
        value["broker_wait_ms"] = serde_json::json!(25);
        let measured: ExecuteResponseWire = serde_json::from_value(value.clone()).unwrap();
        assert_eq!(ExecuteResponse::try_from(measured).unwrap().attempts, 3);
        value["queue_wait_ms"] = serde_json::json!(-1);
        value["broker_wait_ms"] = serde_json::json!("unavailable");
        let _invalid: ExecuteResponseWire = serde_json::from_value(value).unwrap();
    }
}
