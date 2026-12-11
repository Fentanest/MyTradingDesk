//! Broker fill sources for live watch-bot event entrypoints.
//!
//! Native callbacks and REST gap reconciliation both normalize to the same
//! `WatchBotRuntimeEventEnvelope`. A message is published only after exact
//! provider + account/profile + broker order id ownership is proven against the
//! job's durable pre-submit intent. KIS/LS/Kiwoom native connections reconnect
//! independently from the REST cursor loop; Toss deliberately has REST only.
//! `FILL_NOTICE_SOURCE=gateway` moves both KIS and LS notices to the feed's
//! internal SSE. `socket` retains both broker sockets for rollback.

use std::sync::Arc;

use chrono::{DateTime, NaiveDateTime, Utc};
use futures::{SinkExt, StreamExt};
use serde_json::{json, Value};
use tokio_tungstenite::{connect_async, tungstenite::Message};

use crate::state::EngineState;

use super::*;

const FILL_RECONCILE_SECONDS: u64 = 15;
const FILL_SOURCE_REFRESH_SECONDS: u64 = 30;

#[derive(Debug, Clone, Copy, PartialEq, Eq, serde::Deserialize)]
#[serde(rename_all = "snake_case")]
enum FillDeliveryKind {
    Native,
    Reconciled,
    None,
}

#[derive(Debug, serde::Deserialize)]
struct ExecutionProviderCapability {
    provider: String,
    fill_kind: FillDeliveryKind,
}

#[derive(Debug, serde::Deserialize)]
struct ExecutionProviderCapabilities {
    #[serde(default)]
    providers: Vec<ExecutionProviderCapability>,
}

#[derive(Clone, PartialEq, Eq, Hash)]
enum NativeFillKind {
    Kis {
        hts_id: String,
    },
    Ls {
        ws_url: String,
    },
    Kiwoom {
        rest_url: String,
        ws_url: String,
        app_key: String,
        secret_key: String,
    },
    None,
}

impl NativeFillKind {
    // Transport choice is adapter detail. Both native and reconciled sources
    // still enter the same ownership-checked runtime event consumer.
    fn for_provider(
        state: &EngineState,
        provider: &str,
        account: &str,
        fill_kind: FillDeliveryKind,
    ) -> Result<Self, String> {
        Ok(match fill_kind {
            FillDeliveryKind::None => {
                return Err(format!(
                    "{} 체결 알림 미지원",
                    provider_display_name(provider)
                ));
            }
            FillDeliveryKind::Reconciled => NativeFillKind::None,
            FillDeliveryKind::Native => match provider {
                "kis" => {
                    let hts_id = state
                        .auth
                        .as_ref()
                        .map(|auth| auth.config().my_htsid.trim().to_string())
                        .filter(|value| !value.is_empty())
                        .ok_or_else(|| {
                            "한국투자증권 HTS 아이디 미설정 · 체결 알림 불가".to_string()
                        })?;
                    if account.is_empty() {
                        return Err("한국투자증권 계좌 미설정 · 체결 확인 불가".to_string());
                    }
                    NativeFillKind::Kis { hts_id }
                }
                "ls" => {
                    if state.ls_auth.is_none() {
                        return Err(
                            "LS증권 인증 정보 미설정 · 체결 알림 불가".to_string()
                        );
                    }
                    if account.is_empty() {
                        return Err("LS증권 계좌 미설정 · 체결 확인 불가".to_string());
                    }
                    NativeFillKind::Ls {
                        ws_url: env_or_default(
                            "LS_PROD_WS_URL",
                            "wss://openapi.ls-sec.co.kr:9443/websocket",
                        ),
                    }
                }
                "kiwoom" => {
                    if account.is_empty() {
                        return Err(
                            "키움증권 계좌 미설정 · 체결 확인 불가".to_string()
                        );
                    }
                    NativeFillKind::Kiwoom {
                        rest_url: env_or_default("KIWOOM_PROD_URL", "https://api.kiwoom.com"),
                        ws_url: env_or_default("KIWOOM_PROD_WS_URL", "wss://api.kiwoom.com:10000"),
                        app_key: owner_first_required_credential(
                            owner_credential("kiwoom-prod-app-key"),
                            env_credential("KIWOOM_PROD_APP_KEY"),
                            "kiwoom-prod-app-key",
                        )?,
                        secret_key: owner_first_required_credential(
                            owner_credential("kiwoom-prod-secret-key"),
                            env_credential("KIWOOM_PROD_SECRET_KEY"),
                            "kiwoom-prod-secret-key",
                        )?,
                    }
                }
                other => {
                    return Err(format!("{other} 체결 알림 미지원"));
                }
            },
        })
    }
}

#[derive(Clone)]
pub(super) struct FillSourceSpec {
    pub(super) signature: String,
    provider: String,
    profile: String,
    account: String,
    market: String,
    stocks: Vec<WatchBotStock>,
    money: WatchBotMoney,
    native: NativeFillKind,
}

pub(super) struct FillSourceTask {
    pub(super) signature: String,
    handle: JoinHandle<()>,
}

impl FillSourceTask {
    #[allow(clippy::too_many_arguments)]
    pub(super) fn spawn(
        manager: WatchBotManager,
        state: Arc<EngineState>,
        user_id: String,
        mode: String,
        workspace_kind: String,
        job_id: String,
        spec: FillSourceSpec,
    ) -> Self {
        let signature = spec.signature.clone();
        let handle = tokio::spawn(async move {
            let native = run_native_supervisor(
                manager.clone(),
                state.clone(),
                user_id.clone(),
                mode.clone(),
                workspace_kind.clone(),
                job_id.clone(),
                spec.clone(),
            );
            let reconcile = run_reconcile_supervisor(
                manager,
                state,
                user_id,
                mode,
                workspace_kind,
                job_id,
                spec,
            );
            tokio::join!(native, reconcile);
        });
        Self { signature, handle }
    }
}

impl Drop for FillSourceTask {
    fn drop(&mut self) {
        self.handle.abort();
    }
}

pub(super) fn source_refresh_interval() -> std::time::Duration {
    std::time::Duration::from_secs(FILL_SOURCE_REFRESH_SECONDS)
}

fn has_persisted_owned_pending_order(fills: &[WatchBotFill]) -> bool {
    fills.iter().any(|fill| {
        !fill.dry_run
            && fill.client_intent_id.is_some()
            && fill.submitted_quantity.unwrap_or_default() > 0
            && fill.remaining_quantity.unwrap_or_default() > 0
            && !matches!(
                fill.reconciliation_status.as_deref(),
                Some("filled" | "cancelled" | "partial_cancelled" | "rejected")
            )
    })
}

pub(super) fn validate_fill_entrypoint_startability(
    state: &EngineState,
    snapshot: &WatchBotPersistedJob,
) -> Result<(), String> {
    let ResolvedJobRuntime::Graph(plan) = resolve_job_runtime(state, &snapshot.config)? else {
        return Ok(());
    };
    let has_fill = plan.entrypoints.iter().any(|entrypoint| {
        matches!(
            entrypoint.trigger.as_str(),
            "order_fill" | "position_closed"
        )
    });
    let has_starter = plan.entrypoints.iter().any(|entrypoint| {
        !matches!(
            entrypoint.trigger.as_str(),
            "order_fill" | "position_closed"
        )
    });
    if has_fill && !has_starter && !has_persisted_owned_pending_order(&snapshot.fills) {
        return Err(
            "체결 사건만으로는 시작 불가 · 봉 마감·시세·장 시작·장 마감 중 하나 추가"
                .to_string(),
        );
    }
    Ok(())
}

pub(super) async fn resolve_fill_source_spec(
    state: &EngineState,
    snapshot: &WatchBotPersistedJob,
) -> Result<Option<FillSourceSpec>, String> {
    let runtime = resolve_job_runtime(state, &snapshot.config)?;
    let ResolvedJobRuntime::Graph(plan) = runtime else {
        return Ok(None);
    };
    let authored_fill = plan.entrypoints.iter().any(|entrypoint| matches!(entrypoint.trigger.as_str(), "order_fill" | "position_closed"));
    if !plan.risk.protection.enabled() && !authored_fill { return Ok(None); }
    if snapshot.config.dry_run {
        return if authored_fill { Err("모의 작업은 실제 체결 알림을 받지 않음".to_string()) } else { Ok(None) };
    }
    if has_unresolved_live_order_intent(&snapshot.fills) {
        return Err(
            "주문번호 미확인 주문 확인 전 · 체결 알림 대기"
                .to_string(),
        );
    }

    let provider = snapshot
        .config
        .execution_provider
        .trim()
        .to_ascii_lowercase();
    let profile = snapshot
        .config
        .execution_profile
        .trim()
        .to_ascii_lowercase();
    let fill_kind = fetch_fill_delivery_kind(state, &provider).await?;
    let money = resolve_job_money(&snapshot.config.stocks)?;
    let market = if money.is_us() { "us" } else { "kr" }.to_string();
    let account = live_execution_account_scope(state, &provider);
    let effective_stocks = super::ownership::effective_stocks_with_protected(snapshot);
    let native = NativeFillKind::for_provider(state, &provider, &account, fill_kind)?;
    let signature = format!(
        "{}|{}|{}|{}|{}|{}",
        provider,
        profile,
        normalize_account_scope(&account),
        market,
        native_fingerprint(&native),
        effective_stocks
            .iter()
            .map(|stock| stock.code.trim().to_ascii_uppercase())
            .collect::<Vec<_>>()
            .join(",")
    );
    Ok(Some(FillSourceSpec {
        signature,
        provider,
        profile,
        account: normalize_account_scope(&account),
        market,
        stocks: effective_stocks,
        money,
        native,
    }))
}

async fn fetch_fill_delivery_kind(
    state: &EngineState,
    provider: &str,
) -> Result<FillDeliveryKind, String> {
    let url = format!(
        "{}/api/execution/providers",
        state.gateway_internal_url.trim_end_matches('/')
    );
    let response = state
        .http
        .get(&url)
        .send()
        .await
        .map_err(|error| {
            tracing::warn!(%error, "execution provider capability request");
            "증권사 지원 기능 조회 실패".to_string()
        })?;
    let status = response.status();
    if !status.is_success() {
        tracing::warn!(%status, "execution provider capability status");
        return Err("증권사 지원 기능 조회 실패".to_string());
    }
    let capabilities = response
        .json::<ExecutionProviderCapabilities>()
        .await
        .map_err(|error| {
            tracing::warn!(%error, "execution provider capability decode");
            "증권사 지원 기능 응답 오류".to_string()
        })?;
    capabilities
        .providers
        .into_iter()
        .find(|item| item.provider.eq_ignore_ascii_case(provider))
        .map(|item| item.fill_kind)
        .ok_or_else(|| format!("{} 체결 알림 미지원", provider_display_name(provider)))
}

/// Korean broker name for screen text; an unknown code is not shown raw.
fn provider_display_name(provider: &str) -> &'static str {
    match provider.trim().to_ascii_lowercase().as_str() {
        "kis" => "한국투자증권",
        "kiwoom" => "키움증권",
        "ls" => "LS증권",
        "toss" => "토스증권",
        _ => "이 증권사",
    }
}

fn native_fingerprint(native: &NativeFillKind) -> u64 {
    use std::hash::{Hash as _, Hasher as _};

    let mut hasher = std::collections::hash_map::DefaultHasher::new();
    native.hash(&mut hasher);
    hasher.finish()
}

pub(super) fn live_execution_account_scope(state: &EngineState, provider: &str) -> String {
    match provider {
        "kis" => state
            .auth
            .as_ref()
            .map(|auth| auth.config().account_for(Mode::Prod).0)
            .unwrap_or_default(),
        "ls" => owner_first_account_scope(
            owner_credential("ls-prod-account"),
            env_credential("LS_PROD_ACCOUNT"),
            "ls",
        ),
        "kiwoom" => owner_first_account_scope(
            owner_credential("kiwoom-prod-account"),
            env_credential("KIWOOM_PROD_ACCOUNT"),
            "kiwoom",
        ),
        // Toss has no public account selector; profile/token is the scope.
        "toss" => String::new(),
        _ => String::new(),
    }
}

/// Reads one owner credential file, turning the failure into the string error
/// type these resolvers use. A missing directory/file is `Ok(None)`.
fn owner_credential(filename: &str) -> Result<Option<String>, String> {
    crate::kis_config::read_core_owner_credential(filename).map_err(|error| error.to_string())
}

/// Trimmed non-empty env value; unset or blank reads as absent.
fn env_credential(name: &str) -> Option<String> {
    std::env::var(name)
        .ok()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty())
}

/// Owner file wins; env is the fallback only when the file is absent. A file
/// error (symlink, wrong mode, empty) fails closed to an empty scope after a
/// warning, so the existing ownership check blocks the job instead of silently
/// using a stale env value.
fn owner_first_account_scope(
    owner: Result<Option<String>, String>,
    env_value: Option<String>,
    provider: &str,
) -> String {
    match owner {
        Ok(Some(value)) => value,
        Ok(None) => env_value.unwrap_or_default(),
        Err(error) => {
            tracing::warn!(provider, %error, "owner account credential unavailable");
            String::new()
        }
    }
}

/// Owner file wins; env is the fallback only when the file is absent. A file
/// error or a value missing from both sources fails closed with the operator
/// text, never with a broker call.
fn owner_first_required_credential(
    owner: Result<Option<String>, String>,
    env_value: Option<String>,
    filename: &str,
) -> Result<String, String> {
    match owner {
        Ok(Some(value)) => Ok(value),
        Ok(None) => env_value.ok_or_else(|| {
            tracing::warn!(credential = filename, "native fill credential missing");
            "키움증권 인증 정보 미설정 · 체결 알림 불가".to_string()
        }),
        Err(error) => {
            tracing::warn!(credential = filename, %error, "owner credential unavailable");
            Err("키움증권 인증 정보 미설정 · 체결 알림 불가".to_string())
        }
    }
}

fn env_or_default(name: &str, default: &str) -> String {
    std::env::var(name)
        .ok()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty())
        .unwrap_or_else(|| default.to_string())
}

#[allow(clippy::too_many_arguments)]
async fn run_native_supervisor(
    manager: WatchBotManager,
    state: Arc<EngineState>,
    user_id: String,
    mode: String,
    workspace_kind: String,
    job_id: String,
    spec: FillSourceSpec,
) {
    if spec.native == NativeFillKind::None {
        return;
    }
    let source_name = native_source_name(&spec.provider);
    let mut reconnects = 0u64;
    let mut backoff_seconds = super::helpers::STREAM_RECONNECT_INITIAL_SECONDS;
    loop {
        let _ = manager
            .set_event_source_status(
                &state.data_root,
                &user_id,
                &mode,
                &workspace_kind,
                &job_id,
                &source_name,
                "connecting",
                &format!("{} 체결통보 연결 중", spec.provider),
                reconnects,
            )
            .await;
        let result = run_native_connection(
            &manager,
            state.clone(),
            &user_id,
            &mode,
            &workspace_kind,
            &job_id,
            &spec,
            reconnects,
        )
        .await;
        let error = result
            .err()
            .unwrap_or_else(|| format!("{} native fill stream closed", spec.provider));
        reconnects = reconnects.saturating_add(1);
        let _ = manager
            .set_event_source_status(
                &state.data_root,
                &user_id,
                &mode,
                &workspace_kind,
                &job_id,
                &source_name,
                "reconnecting",
                &error,
                reconnects,
            )
            .await;
        tokio::time::sleep(std::time::Duration::from_secs(backoff_seconds)).await;
        backoff_seconds = super::helpers::next_stream_reconnect_backoff_seconds(backoff_seconds);
    }
}

#[allow(clippy::too_many_arguments)]
async fn run_native_connection(
    manager: &WatchBotManager,
    state: Arc<EngineState>,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job_id: &str,
    spec: &FillSourceSpec,
    reconnects: u64,
) -> Result<(), String> {
    match &spec.native {
        NativeFillKind::Kis { hts_id } => {
            run_kis_connection(
                manager,
                state,
                user_id,
                mode,
                workspace_kind,
                job_id,
                spec,
                hts_id,
                reconnects,
            )
            .await
        }
        NativeFillKind::Ls { ws_url } => {
            run_ls_connection(
                manager,
                &state,
                user_id,
                mode,
                workspace_kind,
                job_id,
                spec,
                ws_url,
                reconnects,
            )
            .await
        }
        NativeFillKind::Kiwoom {
            rest_url,
            ws_url,
            app_key,
            secret_key,
        } => {
            run_kiwoom_connection(
                manager,
                &state,
                user_id,
                mode,
                workspace_kind,
                job_id,
                spec,
                rest_url,
                ws_url,
                app_key,
                secret_key,
                reconnects,
            )
            .await
        }
        NativeFillKind::None => Ok(()),
    }
}

#[allow(clippy::too_many_arguments)]
async fn run_kis_connection(
    manager: &WatchBotManager,
    state: Arc<EngineState>,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job_id: &str,
    spec: &FillSourceSpec,
    hts_id: &str,
    reconnects: u64,
) -> Result<(), String> {
    let tr_id = if spec.market == "us" {
        "H0GSCNI0"
    } else {
        "H0STCNI0"
    };
    if super::ls_fill_hub::fill_notice_mode()? == super::ls_fill_hub::FillNoticeMode::Gateway {
        return run_kis_gateway_connection(
            manager,
            &state,
            user_id,
            mode,
            workspace_kind,
            job_id,
            spec,
            tr_id,
            reconnects,
        )
        .await;
    }
    let mut subscription = state
        .realtime_hub
        .subscribe_internal(state.clone(), user_id, mode, tr_id, hts_id)
        .await
        .map_err(|error| format!("KIS {tr_id} subscribe failed: {error}"))?;
    manager
        .set_event_source_status(
            &state.data_root,
            user_id,
            mode,
            workspace_kind,
            job_id,
            &native_source_name("kis"),
            "connected",
            &format!("KIS {tr_id} native fill notice connected"),
            reconnects,
        )
        .await?;
    loop {
        let message = subscription.recv().await.map_err(|error| match error {
            tokio::sync::broadcast::error::RecvError::Closed => {
                "KIS fill notice stream closed".to_string()
            }
            tokio::sync::broadcast::error::RecvError::Lagged(skipped) => {
                format!("KIS fill notice stream lagged by {skipped} frames")
            }
        })?;
        let Some(snapshot) = manager.get_job(user_id, mode, workspace_kind, job_id).await else {
            return Ok(());
        };
        match normalize_kis_notice(&message, spec, &snapshot, Utc::now().timestamp_millis()) {
            Ok(Some(event)) => {
                manager
                    .publish_runtime_event(user_id, mode, workspace_kind, job_id, event)
                    .await?;
            }
            Ok(None) => {}
            Err(error) => {
                manager
                    .record_event_source_rejection(
                        &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        job_id,
                        &native_source_name("kis"),
                        &error,
                        1,
                    )
                    .await?;
            }
        }
    }
}

#[allow(clippy::too_many_arguments)]
async fn run_kis_gateway_connection(
    manager: &WatchBotManager,
    state: &EngineState,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job_id: &str,
    spec: &FillSourceSpec,
    tr_id: &str,
    reconnects: u64,
) -> Result<(), String> {
    let mut subscription = super::ls_fill_hub::kis_fill_hub()
        .subscribe("", tr_id, async {
            Err("KIS gateway source cannot acquire a socket token".to_string())
        })
        .await?;
    let mark_connected = || async {
        manager
            .set_event_source_status(
                &state.data_root,
                user_id,
                mode,
                workspace_kind,
                job_id,
                &native_source_name("kis"),
                "connected",
                &format!("KIS {tr_id} native fill notice connected (gateway SSE)"),
                reconnects,
            )
            .await
    };
    if subscription.already_registered {
        mark_connected().await?;
    }
    loop {
        let event = subscription.rx.recv().await.map_err(|error| match error {
            tokio::sync::broadcast::error::RecvError::Closed => {
                "KIS fill notice gateway hub closed".to_string()
            }
            tokio::sync::broadcast::error::RecvError::Lagged(skipped) => {
                format!("KIS fill notice gateway stream lagged by {skipped} frames")
            }
        })?;
        let doc = match event {
            super::ls_fill_hub::LsFillEvent::Registered(registered) => {
                if registered == tr_id {
                    mark_connected().await?;
                }
                continue;
            }
            super::ls_fill_hub::LsFillEvent::Rejected { tr_cd, code, .. } => {
                if tr_cd == tr_id {
                    return Err(format!("KIS {tr_id} registration rejected: {code}"));
                }
                continue;
            }
            // KIS ACKs name their TR; the feed never reports KIS as unconfirmed.
            super::ls_fill_hub::LsFillEvent::Unconfirmed(_) => continue,
            super::ls_fill_hub::LsFillEvent::ClosedTR { tr_cd, code } => {
                if tr_cd == tr_id {
                    return Err(format!("KIS {tr_id} registration unavailable: {code}"));
                }
                continue;
            }
            super::ls_fill_hub::LsFillEvent::Closed(error) => return Err(error),
            super::ls_fill_hub::LsFillEvent::Notice { doc, .. } => doc,
        };
        let Some(snapshot) = manager.get_job(user_id, mode, workspace_kind, job_id).await else {
            return Ok(());
        };
        match normalize_kis_notice(
            &doc.to_string(),
            spec,
            &snapshot,
            Utc::now().timestamp_millis(),
        ) {
            Ok(Some(event)) => {
                manager
                    .publish_runtime_event(user_id, mode, workspace_kind, job_id, event)
                    .await?;
            }
            Ok(None) => {}
            Err(error) => {
                manager
                    .record_event_source_rejection(
                        &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        job_id,
                        &native_source_name("kis"),
                        &error,
                        1,
                    )
                    .await?;
            }
        }
    }
}

/// Every live LS job reads the one shared fill source (`ls_fill_hub`).
#[allow(clippy::too_many_arguments)]
async fn run_ls_connection(
    manager: &WatchBotManager,
    state: &EngineState,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job_id: &str,
    spec: &FillSourceSpec,
    ws_url: &str,
    reconnects: u64,
) -> Result<(), String> {
    let tr_cd = if spec.market == "us" { "AS1" } else { "SC1" };
    let hub = super::ls_fill_hub::ls_fill_hub();
    let mut subscription = hub
        .subscribe(ws_url, tr_cd, async {
            // GatewaySource never polls this future and never needs LS auth.
            let auth = state
                .ls_auth
                .as_ref()
                .ok_or_else(|| "LS credentials are unavailable".to_string())?;
            let rejected = hub.rejected_token();
            auth.websocket_token_after_rejection(rejected.as_deref())
                .await
                .map_err(|error| format!("LS fill websocket central token failed: {error}"))
        })
        .await?;
    let mark_connected = || async {
        manager
            .set_event_source_status(
                &state.data_root,
                user_id,
                mode,
                workspace_kind,
                job_id,
                &native_source_name("ls"),
                "connected",
                &format!(
                    "LS {tr_cd} native fill notice connected ({})",
                    hub.source_label()
                ),
                reconnects,
            )
            .await
    };
    if subscription.already_registered {
        mark_connected().await?;
    }
    loop {
        let event = subscription.rx.recv().await.map_err(|error| match error {
            tokio::sync::broadcast::error::RecvError::Closed => {
                "LS fill notice hub closed".to_string()
            }
            tokio::sync::broadcast::error::RecvError::Lagged(skipped) => {
                format!("LS fill notice stream lagged by {skipped} frames")
            }
        })?;
        let doc = match event {
            super::ls_fill_hub::LsFillEvent::Registered(registered) => {
                if registered == tr_cd {
                    mark_connected().await?;
                }
                continue;
            }
            super::ls_fill_hub::LsFillEvent::Unconfirmed(unconfirmed) => {
                if unconfirmed == tr_cd {
                    // Not registered and not rejected: LS sent no ACK. Keep the
                    // source open for a confirming frame; the independent REST
                    // reconciliation (FILL_RECONCILE_SECONDS) runs regardless.
                    manager
                        .set_event_source_status(
                            &state.data_root,
                            user_id,
                            mode,
                            workspace_kind,
                            job_id,
                            &native_source_name("ls"),
                            "unconfirmed",
                            "LS증권 체결 알림 등록 응답 없음 · 주문 내역으로 체결 확인 중",
                            reconnects,
                        )
                        .await?;
                }
                continue;
            }
            super::ls_fill_hub::LsFillEvent::Rejected {
                tr_cd: rejected,
                code,
                message,
            } => {
                if rejected == tr_cd {
                    return Err(format!(
                        "LS {tr_cd} registration rejected: {code} {message}"
                    ));
                }
                continue;
            }
            super::ls_fill_hub::LsFillEvent::ClosedTR {
                tr_cd: unavailable,
                code,
            } => {
                if unavailable == tr_cd {
                    // The supervisor closes this job's native source. Its independent
                    // 15-second REST reconciliation continues across retries.
                    return Err(format!("LS {tr_cd} registration unavailable: {code}"));
                }
                continue;
            }
            super::ls_fill_hub::LsFillEvent::Closed(error) => return Err(error),
            super::ls_fill_hub::LsFillEvent::Notice { doc, .. } => doc,
        };
        let Some(snapshot) = manager.get_job(user_id, mode, workspace_kind, job_id).await else {
            return Ok(());
        };
        match normalize_ls_notice(&doc, spec, &snapshot, Utc::now().timestamp_millis()) {
            Ok(Some(event)) => {
                manager
                    .publish_runtime_event(user_id, mode, workspace_kind, job_id, event)
                    .await?;
            }
            Ok(None) => {}
            Err(error) => {
                manager
                    .record_event_source_rejection(
                        &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        job_id,
                        &native_source_name("ls"),
                        &error,
                        1,
                    )
                    .await?;
            }
        }
    }
}

#[allow(clippy::too_many_arguments)]
async fn run_kiwoom_connection(
    manager: &WatchBotManager,
    state: &EngineState,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job_id: &str,
    spec: &FillSourceSpec,
    rest_url: &str,
    ws_url: &str,
    app_key: &str,
    secret_key: &str,
    reconnects: u64,
) -> Result<(), String> {
    let token = issue_kiwoom_token(&state.http, rest_url, app_key, secret_key).await?;
    let endpoint = kiwoom_ws_endpoint(ws_url, &spec.market);
    let (mut socket, _) = connect_async(&endpoint)
        .await
        .map_err(|error| format!("Kiwoom fill websocket connect failed: {error}"))?;
    socket
        .send(Message::Text(
            json!({"trnm": "LOGIN", "token": token}).to_string(),
        ))
        .await
        .map_err(|error| format!("Kiwoom websocket LOGIN write failed: {error}"))?;
    let mut registration_sent = false;
    let mut registration_accepted = false;
    while let Some(message) = socket.next().await {
        let message =
            message.map_err(|error| format!("Kiwoom fill websocket read failed: {error}"))?;
        let Message::Text(text) = message else {
            continue;
        };
        let doc: Value = serde_json::from_str(&text)
            .map_err(|error| format!("Kiwoom fill websocket JSON is invalid: {error}"))?;
        if text_at(&doc, &["trnm"]).eq_ignore_ascii_case("PING") {
            socket
                .send(Message::Text(text))
                .await
                .map_err(|error| format!("Kiwoom websocket PING echo failed: {error}"))?;
            continue;
        }
        if !registration_sent {
            let code = doc.get("return_code").and_then(Value::as_i64);
            if code != Some(0) {
                return Err(format!(
                    "Kiwoom websocket LOGIN rejected: {}",
                    text_at(&doc, &["return_msg"])
                ));
            }
            let registration = if spec.market == "us" {
                json!({
                    "trnm": "REG", "grp_no": "1", "refresh": "1",
                    "data": [{"type": ["F5"]}]
                })
            } else {
                json!({
                    "trnm": "REG", "grp_no": "1", "refresh": "1",
                    "data": [{"item": [""], "type": ["00"]}]
                })
            };
            socket
                .send(Message::Text(registration.to_string()))
                .await
                .map_err(|error| format!("Kiwoom fill registration write failed: {error}"))?;
            registration_sent = true;
            continue;
        }
        if !registration_accepted {
            let code = doc.get("return_code").and_then(Value::as_i64);
            if code != Some(0) {
                return Err(format!(
                    "Kiwoom fill registration rejected: {}",
                    text_at(&doc, &["return_msg"])
                ));
            }
            registration_accepted = true;
            manager
                .set_event_source_status(
                    &state.data_root,
                    user_id,
                    mode,
                    workspace_kind,
                    job_id,
                    &native_source_name("kiwoom"),
                    "connected",
                    if spec.market == "us" {
                        "Kiwoom F5 native fill notice connected"
                    } else {
                        "Kiwoom 00 native fill notice connected"
                    },
                    reconnects,
                )
                .await?;
            continue;
        }
        if doc.get("return_code").and_then(Value::as_i64).is_some() {
            if doc.get("return_code").and_then(Value::as_i64) != Some(0) {
                return Err(format!(
                    "Kiwoom fill stream control rejected: {}",
                    text_at(&doc, &["return_msg"])
                ));
            }
            continue;
        }
        let Some(snapshot) = manager.get_job(user_id, mode, workspace_kind, job_id).await else {
            return Ok(());
        };
        match normalize_kiwoom_notice(&doc, spec, &snapshot, Utc::now().timestamp_millis()) {
            Ok(events) => {
                for event in events {
                    manager
                        .publish_runtime_event(user_id, mode, workspace_kind, job_id, event)
                        .await?;
                }
            }
            Err(error) => {
                manager
                    .record_event_source_rejection(
                        &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        job_id,
                        &native_source_name("kiwoom"),
                        &error,
                        1,
                    )
                    .await?;
            }
        }
    }
    Ok(())
}

async fn issue_kiwoom_token(
    client: &reqwest::Client,
    rest_url: &str,
    app_key: &str,
    secret_key: &str,
) -> Result<String, String> {
    let response = client
        .post(format!("{}/oauth2/token", rest_url.trim_end_matches('/')))
        .json(&json!({
            "grant_type": "client_credentials",
            "appkey": app_key,
            "secretkey": secret_key,
        }))
        .send()
        .await
        .map_err(|error| format!("Kiwoom oauth request failed: {error}"))?;
    let status = response.status();
    let body: Value = response
        .json()
        .await
        .map_err(|error| format!("Kiwoom oauth response JSON failed: {error}"))?;
    if !status.is_success() {
        return Err(format!(
            "Kiwoom oauth rejected with status {status}: {}",
            text_at(&body, &["return_msg"])
        ));
    }
    let token = text_at(&body, &["token"]);
    if token.is_empty() {
        Err("Kiwoom oauth response has no token".to_string())
    } else {
        Ok(token)
    }
}

fn kiwoom_ws_endpoint(base: &str, market: &str) -> String {
    let suffix = if market == "us" {
        "/api/us/websocket"
    } else {
        "/api/dostk/websocket"
    };
    let base = base.trim_end_matches('/');
    if base.ends_with(suffix) {
        base.to_string()
    } else {
        format!("{base}{suffix}")
    }
}

#[allow(clippy::too_many_arguments)]
async fn run_reconcile_supervisor(
    manager: WatchBotManager,
    state: Arc<EngineState>,
    user_id: String,
    mode: String,
    workspace_kind: String,
    job_id: String,
    spec: FillSourceSpec,
) {
    let source_name = reconcile_source_name(&spec.provider);
    let mut interval =
        tokio::time::interval(std::time::Duration::from_secs(FILL_RECONCILE_SECONDS));
    interval.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
    loop {
        interval.tick().await;
        let _ = manager
            .set_event_source_status(
                &state.data_root,
                &user_id,
                &mode,
                &workspace_kind,
                &job_id,
                &source_name,
                "reconciling",
                "주문 내역 신규 체결 확인 중",
                0,
            )
            .await;
        match reconcile_once(
            &manager,
            &state,
            &user_id,
            &mode,
            &workspace_kind,
            &job_id,
            &spec,
        )
        .await
        {
            Ok(emitted) => {
                let message = if spec.provider == "toss" {
                    format!("토스증권 주문 내역으로 체결 확인 중 · 신규 사건 {emitted}건")
                } else {
                    format!("주문 내역으로 누락 체결 확인 중 · 신규 사건 {emitted}건")
                };
                let _ = manager
                    .set_event_source_status(
                        &state.data_root,
                        &user_id,
                        &mode,
                        &workspace_kind,
                        &job_id,
                        &source_name,
                        "watching",
                        &message,
                        0,
                    )
                    .await;
            }
            Err(error) => {
                tracing::warn!(%job_id, %error, "order-history fill reconcile failed");
                let _ = manager
                    .set_event_source_status(
                        &state.data_root,
                        &user_id,
                        &mode,
                        &workspace_kind,
                        &job_id,
                        &source_name,
                        "degraded",
                        "주문 내역 확인 실패 · 다음 주기 재시도",
                        0,
                    )
                    .await;
            }
        }
    }
}

#[allow(clippy::too_many_arguments)]
async fn reconcile_once(
    manager: &WatchBotManager,
    state: &EngineState,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job_id: &str,
    spec: &FillSourceSpec,
) -> Result<usize, String> {
    let snapshot = manager
        .get_job(user_id, mode, workspace_kind, job_id)
        .await
        .ok_or_else(|| "작업 없음".to_string())?;
    if has_unresolved_live_order_intent(&snapshot.fills) {
        return Err("미결 주문 확인 전 · 체결 확인 대기".to_string());
    }
    let end = if spec.money.is_us() {
        chrono::NaiveDate::parse_from_str(
            &crate::us_session::at(Utc::now().timestamp()).trading_date,
            "%Y-%m-%d",
        )
        .unwrap_or_else(|_| Utc::now().date_naive())
    } else {
        crate::util::today_kst_date()
    };
    let start = end - chrono::Duration::days(7);
    let history = if spec.money.is_us() {
        fetch_gateway_overseas_order_history(
            &state.http,
            &state.gateway_internal_url,
            user_id,
            mode,
            &spec.provider,
            &spec.profile,
            &spec.stocks,
            &start.format("%Y%m%d").to_string(),
            &end.format("%Y%m%d").to_string(),
            spec.money,
        )
        .await?
    } else {
        fetch_gateway_order_history(
            &state.http,
            &state.gateway_internal_url,
            user_id,
            mode,
            &spec.provider,
            &spec.profile,
            &start.format("%Y%m%d").to_string(),
            &end.format("%Y%m%d").to_string(),
        )
        .await?
    };
    let events = rest_gap_events(&snapshot, spec, &history, Utc::now().timestamp_millis())?;
    let emitted = events.len();
    for event in events {
        manager
            .publish_runtime_event(user_id, mode, workspace_kind, job_id, event)
            .await?;
    }
    Ok(emitted)
}

fn rest_gap_events(
    snapshot: &WatchBotPersistedJob,
    spec: &FillSourceSpec,
    history: &[GatewayOrderHistoryOrder],
    received_at_millis: i64,
) -> Result<Vec<WatchBotRuntimeEventEnvelope>, String> {
    let received_at = rfc3339_from_millis(received_at_millis)?;
    let mut events = Vec::new();
    for fill in snapshot.fills.iter().filter(|fill| {
        !fill.dry_run
            && fill.provider.eq_ignore_ascii_case(&spec.provider)
            && owned_scope_matches(fill, spec)
            && fill.order_id.is_some()
    }) {
        let order_id = fill.order_id.as_deref().unwrap_or_default();
        let Some(order) = super::reconcile::matching_order_history(fill, history)
        else {
            continue;
        };
        if order.filled_qty <= fill.quantity {
            continue;
        }
        let submitted = fill.submitted_quantity.unwrap_or(order.order_qty);
        if submitted == 0 || order.filled_qty > submitted {
            return Err(format!(
                "주문 내역 체결 수량 초과 · 주문번호 {order_id} · 체결 {}주 · 주문 {submitted}주",
                order.filled_qty
            ));
        }
        let delta_qty = order.filled_qty - fill.quantity;
        let previous_gross = fill
            .gross_amount
            .unwrap_or_else(|| fill.price.saturating_mul(fill.quantity));
        // T20: only the broker's native cumulative amount is a native total.
        // Never promote `avg_price × filled_qty` to that field.
        let history_gross = (order.total_filled_amount > 0).then_some(order.total_filled_amount);
        if fill.is_broker_stop_ledger && history_gross.is_none_or(|gross| gross <= previous_gross) {
            return Err(format!("보호 주문의 실제 체결 금액 없음 · 주문번호 {order_id}"));
        }
        let delta_gross = history_gross.map(|gross| gross.saturating_sub(previous_gross));
        // T20: a missing/zero actual fill amount or price is never replaced by
        // the limit/condition price, zero, or the account balance difference.
        if history_gross.is_none() && order.avg_price == 0 {
            return Err(format!(
                "주문 내역 실제 체결 금액·가격 미확인 · 주문번호 {order_id}"
            ));
        }
        if delta_gross == Some(0) {
            return Err(format!(
                "주문 내역 실제 체결 금액·가격 미확인 · 주문번호 {order_id}"
            ));
        }
        let delta_price = match delta_gross {
            Some(gross) if gross > 0 => spec.money.to_display(gross / delta_qty),
            _ if order.avg_price > 0 => spec.money.to_display(order.avg_price),
            _ => {
                return Err(format!(
                    "주문 내역 실제 체결 금액·가격 미확인 · 주문번호 {order_id}"
                ))
            }
        };
        if !delta_price.is_finite() || delta_price <= 0.0 {
            return Err(format!("주문 내역 체결가 없음 · 주문번호 {order_id}"));
        }
        let mut event = WatchBotRuntimeEventEnvelope {
            kind: "order_fill".to_string(),
            provider: spec.provider.clone(),
            profile: spec.profile.clone(),
            account: spec.account.clone(),
            market: spec.market.clone(),
            symbol: fill.stock_code.trim().to_ascii_uppercase(),
            order_id: Some(order_id.to_string()),
            fill_id: Some(format!("rest:{}:{order_id}:{}:{}", super::reconcile::fill_order_date(fill), fill.stock_code, order.filled_qty)),
            side: Some(fill.side.clone()),
            fill_qty: Some(delta_qty),
            fill_price: Some(delta_price),
            event_at: received_at.clone(),
            received_at: received_at.clone(),
            source: reconcile_source_name(&spec.provider),
            ..WatchBotRuntimeEventEnvelope::default()
        };
        event.data.insert("order_date".into(), Value::from(order.order_date.clone()));
        if let Some(id) = &fill.client_intent_id {
            event.data.insert("client_intent_id".into(), Value::from(id.clone()));
        }
        event.data.insert(
            "cumulative_filled_qty".to_string(),
            Value::from(order.filled_qty),
        );
        // T20: only a native cumulative amount crosses into the ledger. A
        // derived `avg_price × qty` is deliberately not presented as one.
        if let Some(gross) = history_gross {
            event.data.insert(
                "cumulative_filled_amount".to_string(),
                Value::from(gross),
            );
        }
        event
            .data
            .insert("detection".to_string(), Value::from("order_history_cursor"));
        events.push(event);
    }
    Ok(events)
}

fn normalize_kis_notice(
    message: &str,
    spec: &FillSourceSpec,
    snapshot: &WatchBotPersistedJob,
    received_at_millis: i64,
) -> Result<Option<WatchBotRuntimeEventEnvelope>, String> {
    let doc: Value = serde_json::from_str(message)
        .map_err(|error| {
            tracing::warn!(%error, "KIS fill notice JSON invalid");
            "한국투자증권 체결 알림 형식 오류".to_string()
        })?;
    if text_at(&doc, &["type"]) != "notice" {
        return Ok(None);
    }
    let expected_tr = if spec.market == "us" {
        "H0GSCNI0"
    } else {
        "H0STCNI0"
    };
    if !text_at(&doc, &["tr_id"]).eq_ignore_ascii_case(expected_tr) {
        return Ok(None);
    }
    if !doc
        .pointer("/data/is_fill")
        .and_then(Value::as_bool)
        .unwrap_or(false)
    {
        return Ok(None);
    }
    let account = normalize_account_scope(&text_at(&doc, &["data", "account_no"]));
    if account != spec.account {
        return Err("한국투자증권 체결 알림 계좌가 작업 계좌와 다름".to_string());
    }
    let order_id = text_at(&doc, &["data", "order_no"]);
    let symbol = normalize_symbol(&text_at(&doc, &["data", "symbol"]), &spec.market);
    let side = normalize_side(&text_at(&doc, &["data", "side"]))?;
    let quantity = u64_at(&doc, &["data", "fill_qty"]);
    let price = f64_at(&doc, &["data", "fill_price"]);
    let fill_time = text_at(&doc, &["data", "fill_time"]);
    if order_id.is_empty() || symbol.is_empty() || quantity == 0 || price <= 0.0 {
        return Err("한국투자증권 체결 알림에 주문번호·종목·수량·가격 없음".to_string());
    }
    let fill_id = format!("{order_id}:{fill_time}:{quantity}:{price:.8}");
    build_owned_native_event(
        snapshot,
        spec,
        order_id,
        fill_id,
        symbol,
        side,
        quantity,
        price,
        &fill_time,
        received_at_millis,
        expected_tr,
        None,
    )
}

fn normalize_ls_notice(
    doc: &Value,
    spec: &FillSourceSpec,
    snapshot: &WatchBotPersistedJob,
    received_at_millis: i64,
) -> Result<Option<WatchBotRuntimeEventEnvelope>, String> {
    let tr_cd = text_at(doc, &["header", "tr_cd"]);
    let body = doc
        .get("body")
        .ok_or_else(|| "LS증권 체결 알림 내용 없음".to_string())?;
    let (pattern, account, order_id, fill_id, symbol, side, quantity, price, fill_time) =
        if spec.market == "us" {
            if tr_cd != "AS1" {
                return Ok(None);
            }
            (
                text_at(body, &["sOrdxctPtnCode"]),
                text_at(body, &["sOrdAcntNo"]),
                text_at(body, &["sOrdNo"]),
                nonempty_first(body, &[&["sAbrdExecId"], &["sExecNO"]]),
                nonempty_first(body, &[&["sShtnIsuNo"], &["sIsuNo"]]),
                text_at(body, &["sBnsTp"]),
                u64_at(body, &["sExecQty"]),
                f64_at(body, &["sExecPrc"]),
                text_at(body, &["sExecTime"]),
            )
        } else {
            if tr_cd != "SC1" {
                return Ok(None);
            }
            (
                text_at(body, &["ordxctptncode"]),
                nonempty_first(body, &[&["ordacntno"], &["accno"]]),
                text_at(body, &["ordno"]),
                text_at(body, &["execno"]),
                nonempty_first(body, &[&["shtnIsuno"], &["Isuno"]]),
                text_at(body, &["bnstp"]),
                u64_at(body, &["execqty"]),
                f64_at(body, &["execprc"]),
                text_at(body, &["exectime"]),
            )
        };
    if pattern != "11" {
        return Ok(None);
    }
    if normalize_account_scope(&account) != spec.account {
        return Err("LS증권 체결 알림 계좌가 작업 계좌와 다름".to_string());
    }
    if order_id.is_empty()
        || fill_id.is_empty()
        || quantity == 0
        || !price.is_finite()
        || price <= 0.0
    {
        return Err("LS증권 체결 알림에 주문번호·체결번호·수량·가격 없음".to_string());
    }
    build_owned_native_event(
        snapshot,
        spec,
        order_id,
        fill_id,
        normalize_symbol(&symbol, &spec.market),
        normalize_side(&side)?,
        quantity,
        price,
        &fill_time,
        received_at_millis,
        &tr_cd,
        None,
    )
}

fn normalize_kiwoom_notice(
    doc: &Value,
    spec: &FillSourceSpec,
    snapshot: &WatchBotPersistedJob,
    received_at_millis: i64,
) -> Result<Vec<WatchBotRuntimeEventEnvelope>, String> {
    if !text_at(doc, &["trnm"]).eq_ignore_ascii_case("REAL") {
        return Ok(Vec::new());
    }
    let rows = doc
        .get("data")
        .and_then(Value::as_array)
        .map(Vec::as_slice)
        .unwrap_or_default();
    let expected_type = if spec.market == "us" { "F5" } else { "00" };
    let mut events = Vec::new();
    for row in rows {
        if !text_at(row, &["type"]).eq_ignore_ascii_case(expected_type) {
            continue;
        }
        let values = row.get("values").unwrap_or(row);
        let status = text_at(values, &["913"]);
        let fill_id = text_at(values, &["909"]);
        let quantity = u64_at(values, &["911"]);
        if !status.contains("체결") || fill_id.is_empty() || quantity == 0 {
            continue;
        }
        let account = normalize_account_scope(&text_at(values, &["9201"]));
        if account != spec.account {
            return Err("키움증권 체결 알림 계좌가 작업 계좌와 다름".to_string());
        }
        let order_id = text_at(values, &["9203"]);
        let symbol = normalize_symbol(&text_at(values, &["9001"]), &spec.market);
        let side = normalize_side(&text_at(values, &["907"]))?;
        let price = f64_at(values, &["910"]);
        let fill_time = text_at(values, &["908"]);
        if order_id.is_empty() || symbol.is_empty() || !price.is_finite() || price <= 0.0 {
            return Err("키움증권 체결 알림에 주문번호·종목·가격 없음".to_string());
        }
        // 주문체결(00) reports the cumulative amount and remaining quantity.
        // A stop fill can join REST's cursor only when both are present.
        let reported = |fid| text_at(values, &[fid]).trim().parse::<u64>().ok();
        let stop_progress = reported("900").zip(reported("902")).zip(reported("903"))
            .and_then(|((ordered, remaining), amount)| ordered.checked_sub(remaining)
                .filter(|cumulative| *cumulative >= quantity && amount > 0)
                .map(|cumulative| (cumulative, amount)));
        if let Some(event) = build_owned_native_event(
            snapshot,
            spec,
            order_id,
            fill_id,
            symbol,
            side,
            quantity,
            price,
            &fill_time,
            received_at_millis,
            expected_type,
            stop_progress,
        )? {
            events.push(event);
        }
    }
    Ok(events)
}

#[allow(clippy::too_many_arguments)]
fn build_owned_native_event(
    snapshot: &WatchBotPersistedJob,
    spec: &FillSourceSpec,
    order_id: String,
    fill_id: String,
    symbol: String,
    side: String,
    quantity: u64,
    price: f64,
    local_fill_time: &str,
    received_at_millis: i64,
    source_code: &str,
    stop_progress: Option<(u64, u64)>,
) -> Result<Option<WatchBotRuntimeEventEnvelope>, String> {
    let owned = snapshot.fills.iter().find(|fill| {
        !fill.dry_run
            && fill.provider.eq_ignore_ascii_case(&spec.provider)
            && owned_scope_matches(fill, spec)
            && fill
                .order_id
                .as_deref()
                .is_some_and(|owned| owned.eq_ignore_ascii_case(&order_id))
            && fill.stock_code.eq_ignore_ascii_case(&symbol)
            && fill.side.eq_ignore_ascii_case(&side)
            && fill.quantity < fill.submitted_quantity.unwrap_or(fill.quantity)
    });
    let Some(owned) = owned else { return Ok(None) };
    let mut data = std::collections::BTreeMap::new();
    if owned.is_broker_stop_ledger {
        let Some((cumulative_qty, amount)) = stop_progress else { return Ok(None) };
        data.insert("cumulative_filled_qty".into(), Value::from(cumulative_qty));
        data.insert("cumulative_filled_amount".into(), Value::from(amount));
    }
    let received_at = rfc3339_from_millis(received_at_millis)?;
    let event_at = event_time_from_local_clock(local_fill_time, &spec.market, received_at_millis)
        .unwrap_or_else(|| received_at.clone());
    Ok(Some(WatchBotRuntimeEventEnvelope {
        kind: "order_fill".to_string(),
        provider: spec.provider.clone(),
        profile: spec.profile.clone(),
        account: spec.account.clone(),
        market: spec.market.clone(),
        symbol,
        order_id: Some(order_id),
        fill_id: Some(fill_id),
        side: Some(side),
        fill_qty: Some(quantity),
        fill_price: Some(price),
        event_at,
        received_at,
        source: format!("{}-{source_code}", native_source_name(&spec.provider)),
        data,
        ..WatchBotRuntimeEventEnvelope::default()
    }))
}

fn owned_scope_matches(fill: &WatchBotFill, spec: &FillSourceSpec) -> bool {
    let account = normalize_account_scope(&fill.account);
    if !account.is_empty() || !spec.account.is_empty() {
        return !account.is_empty() && account == spec.account;
    }
    !fill.profile.trim().is_empty() && fill.profile.eq_ignore_ascii_case(&spec.profile)
}

fn normalize_side(value: &str) -> Result<String, String> {
    let value = value.trim().to_ascii_uppercase();
    if value.contains("매도") || value.contains("SELL") || matches!(value.as_str(), "1" | "01") {
        Ok("SELL".to_string())
    } else if value.contains("매수")
        || value.contains("BUY")
        || matches!(value.as_str(), "2" | "02")
    {
        Ok("BUY".to_string())
    } else {
        tracing::warn!(side = %value, "unknown broker fill side");
        Err("체결 알림 매수·매도 구분 오류".to_string())
    }
}

fn normalize_symbol(value: &str, market: &str) -> String {
    if market == "kr" {
        crate::domestic_stock_code::normalize(value).unwrap_or_default()
    } else {
        value.trim().to_ascii_uppercase()
    }
}

fn event_time_from_local_clock(
    value: &str,
    market: &str,
    received_at_millis: i64,
) -> Option<String> {
    let digits = value
        .chars()
        .filter(char::is_ascii_digit)
        .collect::<String>();
    let hhmmss = digits.get(..6)?;
    let received_epoch = received_at_millis.div_euclid(1_000);
    let epoch = if market == "us" {
        let date = crate::us_session::at(received_epoch)
            .et_date
            .replace('-', "");
        crate::us_session::local_yyyymmdd_hhmmss_to_epoch(&date, hhmmss)
    } else {
        let date = DateTime::<Utc>::from_timestamp(received_epoch.saturating_add(9 * 3600), 0)?
            .format("%Y%m%d")
            .to_string();
        let naive =
            NaiveDateTime::parse_from_str(&format!("{date}{hhmmss}"), "%Y%m%d%H%M%S").ok()?;
        crate::candle_time::kst_naive_to_epoch(naive)
    };
    DateTime::<Utc>::from_timestamp(epoch, 0).map(|value| value.to_rfc3339())
}

fn rfc3339_from_millis(value: i64) -> Result<String, String> {
    DateTime::<Utc>::from_timestamp_millis(value)
        .map(|value| value.to_rfc3339())
        .ok_or_else(|| "체결 수신 시각 오류".to_string())
}

fn text_at(value: &Value, path: &[&str]) -> String {
    path.iter()
        .try_fold(value, |value, key| value.get(*key))
        .and_then(|value| match value {
            Value::String(text) => Some(text.trim().to_string()),
            Value::Number(number) => Some(number.to_string()),
            _ => None,
        })
        .unwrap_or_default()
}

fn nonempty_first(value: &Value, paths: &[&[&str]]) -> String {
    paths
        .iter()
        .map(|path| text_at(value, path))
        .find(|value| !value.is_empty())
        .unwrap_or_default()
}

fn f64_at(value: &Value, path: &[&str]) -> f64 {
    path.iter()
        .try_fold(value, |value, key| value.get(*key))
        .and_then(|value| match value {
            Value::Number(number) => number.as_f64(),
            Value::String(text) => text.replace(',', "").trim().parse::<f64>().ok(),
            _ => None,
        })
        .filter(|value| value.is_finite())
        .unwrap_or_default()
}

fn u64_at(value: &Value, path: &[&str]) -> u64 {
    f64_at(value, path).round().max(0.0) as u64
}

fn native_source_name(provider: &str) -> String {
    format!("broker-fill-{provider}-native")
}

fn reconcile_source_name(provider: &str) -> String {
    format!("broker-fill-{provider}-reconcile")
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    #[tokio::test]
    async fn n5_runtime_feedback_uses_production_entrypoint() {
        const CHILD: &str = "N5_RUNTIME_FEEDBACK_CHILD";
        if std::env::var_os(CHILD).is_some() {
            let central = std::env::var("N5_RUNTIME_CENTRAL").unwrap();
            let ws = std::env::var("N5_RUNTIME_WS").unwrap();
            assert!(central.starts_with("http://127.0.0.1:"));
            assert!(ws.starts_with("ws://127.0.0.1:"));
            let manager = WatchBotManager::default();
            let state = EngineState {
                candles: crate::candle::CandleStore::new(),
                fundamentals: crate::fundamentals::FundamentalsStore::new(),
                http: reqwest::Client::builder().no_proxy().build().unwrap(),
                auth: None,
                ls_auth: Some(
                    crate::ls_rest::LsAuth::from_env(reqwest::Client::new())
                        .expect("fixture central client"),
                ),
                data_root: std::env::var("N5_RUNTIME_ROOT").unwrap(),
                gateway_internal_url: central.clone(),
                context_service_url: central,
                realtime_hub: crate::ws::RealtimeHub::new(),
                watch_bot: manager.clone(),
            };
            // No ACK/notice is emitted by this fixture: neither run may reach
            // a workspace mutation. Both calls use the actual production function.
            for market in ["kr", "us"] {
                let mut source = spec("ls", market, "SYNTHETIC_ACCOUNT_SENTINEL");
                source.native = NativeFillKind::Ls { ws_url: ws.clone() };
                let result = tokio::time::timeout(
                    Duration::from_secs(10),
                    run_ls_connection(
                        &manager,
                        &state,
                        "fixture",
                        "prod",
                        WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                        "no-workspace-required",
                        &source,
                        &ws,
                        0,
                    ),
                )
                .await
                .expect("production runtime completed at the fake socket end");
                let error = result.expect_err("fixture intentionally closes both sockets");
                if market == "kr" {
                    assert!(error.contains("IGW00121"), "{error}");
                }
            }
            return;
        }

        use axum::{body::Bytes, http::HeaderMap};
        use hmac::{Hmac, Mac};
        use sha2::Sha256;
        use std::sync::atomic::{AtomicUsize, Ordering};
        use std::sync::Mutex;
        let held = Arc::new(AtomicUsize::new(0));
        let token_held = held.clone();
        let requests = Arc::new(Mutex::new(Vec::<Option<String>>::new()));
        let captured = requests.clone();
        let app = axum::Router::new().route(
            "/v2/ws-token",
            axum::routing::post(move |headers: HeaderMap, body: Bytes| {
                let captured = captured.clone();
                let held=token_held.clone();
                async move {
                    assert_eq!(held.load(Ordering::SeqCst),1,"token requested without reservation");
                    let mut mac = Hmac::<Sha256>::new_from_slice(&[b'x'; 32]).unwrap();
                    mac.update(&body);
                    assert_eq!(
                        headers["X-LS-Signature"].to_str().unwrap(),
                        hex::encode(mac.finalize().into_bytes())
                    );
                    let request: Value = serde_json::from_slice(&body).unwrap();
                    let rejected = request["rejected_token"].as_str().map(str::to_owned);
                    captured.lock().unwrap().push(rejected.clone());
                    let token = if rejected.as_deref() == Some("fixture-token") {
                        "replacement-token"
                    } else {
                        "fixture-token"
                    };
                    axum::Json(json!({"access_token":token}))
                }
            }),
        );
        let control_held = held.clone();
        let app = app.route("/v2/ws-sessions", axum::routing::post(move |headers:HeaderMap,body:Bytes| {
                let held=control_held.clone();
                async move {
                let mut mac=Hmac::<Sha256>::new_from_slice(&[b'x';32]).unwrap();mac.update(&body);
                assert_eq!(headers["X-LS-Signature"].to_str().unwrap(),hex::encode(mac.finalize().into_bytes()));
                let q:Value=serde_json::from_slice(&body).unwrap();
                let boot=q["boot_id"].as_str().unwrap();
                let mut owners=json!({"ls-market-feed":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"});
                let action=q["action"].as_str().unwrap();
                if action!="status" {owners["core-engine"]=json!(boot)}
                if action=="reserve" {assert_eq!(held.swap(1,Ordering::SeqCst),0,"second core reservation before return")}
                if action=="release" {assert_eq!(held.swap(0,Ordering::SeqCst),1,"return without held reservation")}
                let state=if action=="reserve" {"reserved"} else {"released"};
                let slots=if matches!(action,"reserve"|"release") {json!([{"caller":"core-engine","boot_id":boot,"slot":"fills","revision":q["revision"],"state":state}])} else {json!([])};
                axum::Json(json!({"schema_version":1,"limit":3,"occupied":if action=="reserve"{1}else{0},"complete":action!="status","owners":owners,"slots":slots}))
            }}));
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let central = format!("http://{}", listener.local_addr().unwrap());
        let http = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("ws://{}", listener.local_addr().unwrap());
        let registrations = Arc::new(Mutex::new(Vec::<(String, String)>::new()));
        let observed = registrations.clone();
        let socket_held = held.clone();
        let server = tokio::spawn(async move {
            for index in 0..2 {
                let (stream, _) = listener.accept().await.unwrap();
                assert_eq!(
                    socket_held.load(Ordering::SeqCst),
                    1,
                    "physical socket opened without a reservation"
                );
                let mut socket = tokio_tungstenite::accept_async(stream).await.unwrap();
                let frame = socket.next().await.unwrap().unwrap().into_text().unwrap();
                let frame: Value = serde_json::from_str(&frame).unwrap();
                observed.lock().unwrap().push((
                    frame["header"]["token"].as_str().unwrap().to_owned(),
                    frame["body"]["tr_cd"].as_str().unwrap().to_owned(),
                ));
                if index == 0 {
                    socket
                        .send(Message::Text(
                            json!({"header":{"rsp_cd":"IGW00121","tr_cd":null},"body":null})
                                .to_string(),
                        ))
                        .await
                        .unwrap();
                    while let Some(message) = socket.next().await {
                        if !matches!(message, Ok(Message::Text(_))) {
                            break;
                        }
                    }
                } else {
                    socket.close(None).await.unwrap();
                }
            }
        });
        let test_temp = crate::test_temp::TestTempDir::new("n5-runtime");
        let root = test_temp.path().to_path_buf();
        let secret = root.join("fixture-secret");
        std::fs::write(&secret, [b'x'; 32]).unwrap();
        // Fresh process: the production global hub's source is fixed once. Isolate
        // its socket-mode choice without changing other tests' environment/state.
        let result = tokio::process::Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "watch_bot::fill_runtime::tests::n5_runtime_feedback_uses_production_entrypoint",
                "--test-threads=1",
                "--nocapture",
            ])
            .env(CHILD, "1")
            .env("FILL_NOTICE_SOURCE", "socket")
            .env("N5_RUNTIME_CENTRAL", &central)
            .env("N5_RUNTIME_WS", &url)
            .env("N5_RUNTIME_ROOT", &root)
            .env("LS_COORDINATOR_URL", &central)
            .env("LS_COORDINATOR_AUTH_SECRET_FILE", &secret)
            .env("LS_COORDINATOR_INGESTION_AUTH_SECRET_FILE", &secret)
            .env("LS_COORDINATOR_CALLER", "core-engine")
            .env("NO_PROXY", "127.0.0.1,localhost")
            .output()
            .await
            .unwrap();
        server.abort();
        http.abort();
        assert!(
            result.status.success(),
            "isolated production runtime failed:\n{}\n{}",
            String::from_utf8_lossy(&result.stdout),
            String::from_utf8_lossy(&result.stderr)
        );
        assert_eq!(
            *requests.lock().unwrap(),
            vec![None, Some("fixture-token".into())],
            "actual production callback must report the rejected token"
        );
        assert_eq!(
            *registrations.lock().unwrap(),
            vec![
                ("fixture-token".into(), "SC1".into()),
                ("replacement-token".into(), "AS1".into())
            ]
        );
    }
    #[tokio::test]
    async fn f2_fixture_kis_feed_decoder_gateway_equals_socket_and_reaches_ledger() {
        // This file is generated and SHA-pinned by the feed's
        // TestF2KISNoticeProducerConsumerFixture using decodeKISNotice.
        let producer: Vec<Value> = serde_json::from_str(include_str!(concat!(
            env!("CARGO_MANIFEST_DIR"),
            "/../../../tests/fixtures/f2_kis_notice_decoder.json"
        )))
        .unwrap();
        assert_eq!(producer.len(), 2);
        for row in producer {
            let tr_id = row["tr_cd"].as_str().unwrap();
            let (market, symbol) = match tr_id {
                "H0STCNI0" => ("kr", "005930"),
                "H0GSCNI0" => ("us", "AAPL"),
                other => panic!("unexpected fixture TR {other}"),
            };
            let (send, receive) = tokio::sync::mpsc::unbounded_channel::<Vec<u8>>();
            let stream: super::super::ls_fill_hub::FillByteStream =
                Box::pin(futures::stream::unfold(receive, |mut receive| async {
                    receive.recv().await.map(|bytes| (Ok(bytes), receive))
                }));
            let hub = super::super::ls_fill_hub::LsFillHub::with_gateway_test_stream("kis", stream);
            let mut subscription = hub
                .subscribe("ws://127.0.0.1:9", tr_id, async {
                    panic!("gateway fixture must not open a broker socket")
                })
                .await
                .unwrap();
            send.send(
                format!(
                    "event: status\ndata: {}\n\n",
                    json!({"provider":"kis", "present":true, "session_state":"registered",
                    "registrations":"[\"H0STCNI0\",\"H0GSCNI0\"]",
                    "session_id":"SYNTHETIC_SESSION_SENTINEL"})
                )
                .into_bytes(),
            )
            .unwrap();
            let registered = tokio::time::timeout(Duration::from_secs(2), subscription.rx.recv())
                .await
                .unwrap()
                .unwrap();
            assert!(
                matches!(registered, super::super::ls_fill_hub::LsFillEvent::Registered(ref tr) if tr == tr_id)
            );
            // Gateway SSE forwards the producer JSON envelope unchanged.
            send.send(format!("event: notice\ndata: {row}\n\n").into_bytes())
                .unwrap();
            let event = tokio::time::timeout(Duration::from_secs(2), subscription.rx.recv())
                .await
                .unwrap()
                .unwrap();
            let super::super::ls_fill_hub::LsFillEvent::Notice {
                doc,
                metadata: Some(metadata),
            } = event
            else {
                panic!("gateway notice expected");
            };
            assert_eq!(metadata.seq, row["seq"].as_u64().unwrap());
            assert_eq!(metadata.session_id, "SYNTHETIC_SESSION_SENTINEL");
            assert_eq!(metadata.recv_ts, row["recv_ts"].as_i64().unwrap());
            let raw = row["body"]["raw_body"].as_str().unwrap();
            let socket_frame = crate::kis_ws::decode(&format!("0|{tr_id}|001|{raw}"))
                .expect("socket parser must decode the same plaintext");
            let socket_doc = json!({"type":"notice", "tr_id":tr_id,
                "data":socket_frame.notice.expect("socket notice")});
            assert_eq!(*doc, socket_doc, "{tr_id} normalized broker document");
            assert_eq!(doc["data"]["is_fill"], true);
            assert_eq!(doc["data"]["order_no"], "1001");
            assert_eq!(doc["data"]["account_no"], "SYNTHETIC_ACCOUNT_SENTINEL");
            assert_eq!(doc["data"]["fill_qty"], 3);
            assert_eq!(doc["data"]["is_rejected"], false);
            assert_eq!(doc["data"]["is_accepted"], true);

            let spec = spec("kis", market, "SYNTHETIC_ACCOUNT_SENTINEL");
            let mut job = owned_job("kis", "SYNTHETIC_ACCOUNT_SENTINEL", symbol, "BUY");
            let at = row["recv_ts"].as_i64().unwrap();
            let gateway_event = normalize_kis_notice(&doc.to_string(), &spec, &job, at)
                .unwrap()
                .expect("gateway fill must reach the event ledger");
            let socket_event = normalize_kis_notice(&socket_doc.to_string(), &spec, &job, at)
                .unwrap()
                .expect("socket fill");
            assert_eq!(gateway_event, socket_event, "{tr_id} normalized fill event");
            assert_eq!(gateway_event.market, market);
            assert_eq!(gateway_event.symbol, symbol);
            assert_eq!(gateway_event.order_id.as_deref(), Some("1001"));
            assert_eq!(gateway_event.side.as_deref(), Some("BUY"));
            assert_eq!(gateway_event.fill_qty, Some(3));
            assert_eq!(
                gateway_event.fill_price,
                Some(if market == "kr" { 71000.0 } else { 211.25 })
            );
            assert_eq!(
                super::super::event_runtime::accept_runtime_event(&mut job, gateway_event).unwrap(),
                super::super::event_runtime::RuntimeEventAccept::Accepted
            );
            assert_eq!(job.runtime_events.len(), 1);
            assert_eq!(job.runtime_events[0].event, socket_event);

            // CNTG_YN=1 is a non-fill even when the broker leaves quantity in
            // the record. Preserve the socket parser's rejection/acceptance bits.
            let rejected_raw = raw.replacen("^N^2^Y^", "^Y^1^N^", 1);
            assert_ne!(rejected_raw, raw);
            let mut rejected_row = row.clone();
            rejected_row["seq"] = Value::from(metadata.seq + 10);
            rejected_row["body"]["raw_body"] = Value::from(rejected_raw.clone());
            rejected_row["body"]["RFUS_YN"] = Value::from("Y");
            rejected_row["body"]["CNTG_YN"] = Value::from("1");
            rejected_row["body"]["ACPT_YN"] = Value::from("N");
            send.send(format!("event: notice\ndata: {rejected_row}\n\n").into_bytes())
                .unwrap();
            let rejected = tokio::time::timeout(Duration::from_secs(2), subscription.rx.recv())
                .await
                .unwrap()
                .unwrap();
            let super::super::ls_fill_hub::LsFillEvent::Notice {
                doc: rejected_doc, ..
            } = rejected
            else {
                panic!("rejected gateway notice expected");
            };
            let rejected_socket =
                crate::kis_ws::decode(&format!("0|{tr_id}|001|{rejected_raw}")).unwrap();
            assert_eq!(
                *rejected_doc,
                json!({"type":"notice", "tr_id":tr_id,
                "data":rejected_socket.notice.unwrap()})
            );
            assert_eq!(rejected_doc["data"]["is_fill"], false);
            assert_eq!(rejected_doc["data"]["is_rejected"], true);
            assert_eq!(rejected_doc["data"]["is_accepted"], false);
            assert!(
                normalize_kis_notice(&rejected_doc.to_string(), &spec, &job, at)
                    .unwrap()
                    .is_none()
            );
        }
    }

    #[tokio::test]
    async fn kis_gateway_status_and_decrypted_notice_match_socket_parser_without_socket() {
        let (send, receive) = tokio::sync::mpsc::unbounded_channel::<Vec<u8>>();
        let stream: super::super::ls_fill_hub::FillByteStream =
            Box::pin(futures::stream::unfold(receive, |mut receive| async {
                receive.recv().await.map(|bytes| (Ok(bytes), receive))
            }));
        let hub = super::super::ls_fill_hub::LsFillHub::with_gateway_test_stream("kis", stream);
        let mut subscription = hub
            .subscribe("ws://127.0.0.1:9", "H0STCNI0", async {
                panic!("gateway must not acquire a KIS socket token")
            })
            .await
            .unwrap();
        let push = |event: &str, data: Value| {
            send.send(format!("event: {event}\ndata: {data}\n\n").into_bytes())
                .unwrap();
        };
        push(
            "status",
            json!({"provider":"kis", "present":true, "session_state":"registered",
                "registrations":"H0STCNI0,H0GSCNI0", "session_id":"synthetic-session"}),
        );
        let registered = tokio::time::timeout(Duration::from_secs(2), subscription.rx.recv())
            .await
            .unwrap()
            .unwrap();
        assert!(
            matches!(registered, super::super::ls_fill_hub::LsFillEvent::Registered(tr) if tr == "H0STCNI0")
        );

        let decrypted_body = json!({
            "account_no":"ACCT_SENTINEL_01", "order_no":"1001", "symbol":"005930",
            "side":"02", "fill_qty":3, "fill_price":71000,
            "fill_time":"101530", "is_fill":true
        });
        push(
            "notice",
            json!({"provider":"kis", "tr_cd":"H0STCNI0", "recv_ts":1700000000000_i64, "seq":7,
                "session_id":"synthetic-session", "body":decrypted_body}),
        );
        let notice = tokio::time::timeout(Duration::from_secs(2), subscription.rx.recv())
            .await
            .unwrap()
            .unwrap();
        let super::super::ls_fill_hub::LsFillEvent::Notice {
            doc,
            metadata: Some(metadata),
        } = notice
        else {
            panic!("gateway notice expected");
        };
        assert_eq!(metadata.seq, 7);
        assert_eq!(metadata.session_id, "synthetic-session");
        assert_eq!(metadata.recv_ts, 1_700_000_000_000);
        let socket_doc = json!({"type":"notice", "tr_id":"H0STCNI0", "data":decrypted_body});
        assert_eq!(*doc, socket_doc);
        push(
            "notice",
            json!({"provider":"kis", "tr_cd":"H0STCNI0", "recv_ts":1700000000001_i64, "seq":7,
                "session_id":"synthetic-session", "body":socket_doc}),
        );
        let forwarded = tokio::time::timeout(Duration::from_secs(2), subscription.rx.recv())
            .await
            .unwrap()
            .unwrap();
        let super::super::ls_fill_hub::LsFillEvent::Notice {
            doc: forwarded_doc,
            metadata: Some(forwarded_meta),
        } = forwarded
        else {
            panic!("replayed gateway notice expected");
        };
        assert_eq!(*forwarded_doc, socket_doc);
        assert_eq!(forwarded_meta.seq, metadata.seq);
        assert_eq!(forwarded_meta.session_id, metadata.session_id);
        let spec = spec("kis", "kr", "ACCT_SENTINEL_01");
        let job = owned_job("kis", "ACCT_SENTINEL_01", "005930", "BUY");
        let gateway_event = normalize_kis_notice(&doc.to_string(), &spec, &job, 1_777_000_000_000)
            .unwrap()
            .expect("gateway fill");
        let socket_event =
            normalize_kis_notice(&socket_doc.to_string(), &spec, &job, 1_777_000_000_000)
                .unwrap()
                .expect("socket fill");
        assert_eq!(gateway_event.fill_id, socket_event.fill_id);
        assert_eq!(gateway_event.fill_qty, socket_event.fill_qty);
        let replayed_event =
            normalize_kis_notice(&forwarded_doc.to_string(), &spec, &job, 1_777_000_000_001)
                .unwrap()
                .expect("replayed gateway fill");
        let mut ledger_job = job.clone();
        assert_eq!(
            super::super::event_runtime::accept_runtime_event(&mut ledger_job, gateway_event)
                .unwrap(),
            super::super::event_runtime::RuntimeEventAccept::Accepted
        );
        assert_eq!(
            super::super::event_runtime::accept_runtime_event(&mut ledger_job, replayed_event)
                .unwrap(),
            super::super::event_runtime::RuntimeEventAccept::Duplicate
        );
        assert!(
            !crate::ws::RealtimeHub::new()
                .kis_order_key_in_use_for_mode(Ok(
                    super::super::ls_fill_hub::FillNoticeMode::Gateway
                ))
                .await
        );
    }

    #[test]
    fn execution_provider_fill_kind_contract_is_strict() {
        let parsed: ExecutionProviderCapabilities = serde_json::from_value(serde_json::json!({
            "providers": [
                {"provider": "kis", "fill_kind": "native"},
                {"provider": "toss", "fill_kind": "reconciled"},
                {"provider": "future", "fill_kind": "none"}
            ]
        }))
        .unwrap();
        assert_eq!(parsed.providers[0].fill_kind, FillDeliveryKind::Native);
        assert_eq!(parsed.providers[1].fill_kind, FillDeliveryKind::Reconciled);
        assert_eq!(parsed.providers[2].fill_kind, FillDeliveryKind::None);
        assert!(serde_json::from_value::<ExecutionProviderCapabilities>(
            serde_json::json!({"providers": [{"provider": "bad", "fill_kind": "poll"}]})
        )
        .is_err());
    }

    fn spec(provider: &str, market: &str, account: &str) -> FillSourceSpec {
        FillSourceSpec {
            signature: String::new(),
            provider: provider.to_string(),
            profile: "prod".to_string(),
            account: normalize_account_scope(account),
            market: market.to_string(),
            stocks: Vec::new(),
            money: if market == "us" {
                WatchBotMoney::USD
            } else {
                WatchBotMoney::KRW
            },
            native: NativeFillKind::None,
        }
    }

    #[test]
    fn persisted_owned_pending_order_is_the_only_fill_only_restart_exception() {
        let pending = WatchBotFill {
            dry_run: false,
            client_intent_id: Some("intent-1".to_string()),
            submitted_quantity: Some(3),
            remaining_quantity: Some(1),
            reconciliation_status: Some("partial".to_string()),
            ..WatchBotFill::default()
        };
        assert!(has_persisted_owned_pending_order(std::slice::from_ref(
            &pending
        )));
        assert!(!has_persisted_owned_pending_order(&[WatchBotFill {
            remaining_quantity: Some(0),
            reconciliation_status: Some("filled".to_string()),
            ..pending.clone()
        }]));
        assert!(!has_persisted_owned_pending_order(&[WatchBotFill {
            client_intent_id: None,
            ..pending
        }]));
    }

    fn owned_job(provider: &str, account: &str, symbol: &str, side: &str) -> WatchBotPersistedJob {
        let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
            "currency": if symbol.len() == 6 { "KRW" } else { "USD" },
            "money_scale": if symbol.len() == 6 { 1 } else { 10000 },
            "config": {"id": "job", "name": "job", "strategy_name": "strategy"}
        }))
        .expect("minimal persisted job fixture");
        job.fills = vec![WatchBotFill {
            id: "intent-1".to_string(),
            timestamp: "2026-08-25T01:00:00+00:00".to_string(),
            stock_code: symbol.to_string(),
            side: side.to_string(),
            provider: provider.to_string(),
            profile: "prod".to_string(),
            account: normalize_account_scope(account),
            client_intent_id: Some("intent-1".to_string()),
            order_id: Some("1001".to_string()),
            submitted_quantity: Some(10),
            remaining_quantity: Some(10),
            ..WatchBotFill::default()
        }];
        job
    }

    #[test]
    fn kis_h0stcni0_accepts_only_actual_owned_notice() {
        let spec = spec("kis", "kr", "123-45");
        let job = owned_job("kis", "12345", "005930", "BUY");
        let actual = json!({
            "type": "notice",
            "tr_id": "H0STCNI0",
            "data": {
                "account_no": "123-45", "order_no": "1001", "symbol": "005930",
                "side": "02", "fill_qty": 3, "fill_price": 71000,
                "fill_time": "101530", "is_fill": true
            }
        });
        let event = normalize_kis_notice(&actual.to_string(), &spec, &job, 1_777_000_000_000)
            .unwrap()
            .expect("actual fill");
        assert_eq!(event.fill_qty, Some(3));
        assert_eq!(event.side.as_deref(), Some("BUY"));

        let mut accepted = actual;
        accepted["data"]["is_fill"] = Value::Bool(false);
        assert!(
            normalize_kis_notice(&accepted.to_string(), &spec, &job, 1_777_000_000_000)
                .unwrap()
                .is_none()
        );
    }

    #[test]
    fn kis_h0gscni0_raw_25_columns_normalize_as_us_fill() {
        // KIS 공식 H0GSCNI0 스키마의 25개 컬럼을 그대로 거친다. 특히 끝의
        // CNTG_UNPR12가 빠지거나 국내 통보 스키마로 잘못 읽히는 회귀를 막는다.
        let body = [
            "cust1",
            "12345678",
            "1001",
            "0999",
            "02",
            "00",
            "2",
            "AAPL",
            "3",
            "211.25",
            "101530",
            "0",
            "2",
            "1",
            "001",
            "10",
            "account",
            "APPLE INC",
            "NASD",
            "10",
            "",
            "040000",
            "200000",
            "0",
            "211.250000000000",
        ]
        .join("^");
        assert_eq!(body.split('^').count(), 25);

        let decoded = crate::kis_ws::decode(&format!("0|H0GSCNI0|001|{body}"))
            .expect("raw overseas notice must decode");
        let notice = decoded.notice.expect("H0GSCNI0 notice payload");
        assert_eq!(
            notice.fields.get("CNTG_UNPR12").map(String::as_str),
            Some("211.250000000000")
        );

        let browser_message = json!({
            "type": "notice",
            "tr_id": decoded.tr_id,
            "data": notice,
        });
        let spec = spec("kis", "us", "12345678");
        let job = owned_job("kis", "12345678", "AAPL", "BUY");
        let event =
            normalize_kis_notice(&browser_message.to_string(), &spec, &job, 1_777_000_000_000)
                .unwrap()
                .expect("actual overseas fill");

        assert_eq!(event.market, "us");
        assert_eq!(event.symbol, "AAPL");
        assert_eq!(event.side.as_deref(), Some("BUY"));
        assert_eq!(event.fill_qty, Some(3));
        assert_eq!(event.fill_price, Some(211.25));
    }

    #[test]
    fn kr_fill_clock_preserves_kst_date_at_utc_midnight_boundary() {
        let received = DateTime::parse_from_rfc3339("2026-09-18T23:30:00Z")
            .unwrap()
            .timestamp_millis();
        assert_eq!(
            event_time_from_local_clock("083000000", "kr", received).as_deref(),
            Some("2026-09-18T23:30:00+00:00")
        );
    }

    #[test]
    fn ls_sc1_accepts_only_actual_owned_incremental_fill() {
        let spec = spec("ls", "kr", "123-45");
        let job = owned_job("ls", "12345", "005930", "BUY");
        let actual = json!({
            "header": {"tr_cd": "SC1"},
            "body": {
                "ordxctptncode": "11", "ordacntno": "123-45", "ordno": "1001",
                "execno": "F001", "shtnIsuno": "A005930", "bnstp": "2",
                "execqty": "3", "execprc": "71000", "exectime": "101530000"
            }
        });
        let event = normalize_ls_notice(&actual, &spec, &job, 1_777_000_000_000)
            .unwrap()
            .expect("actual fill");
        assert_eq!(event.fill_qty, Some(3));
        assert_eq!(event.fill_id.as_deref(), Some("F001"));

        let mut accepted = actual.clone();
        accepted["body"]["ordxctptncode"] = Value::from("01");
        assert!(
            normalize_ls_notice(&accepted, &spec, &job, 1_777_000_000_000)
                .unwrap()
                .is_none()
        );
    }

    /// F2-18: every LS account TR other than SC1/AS1 (accepted, modified,
    /// cancelled, rejected, futures response, futures fills) must never become
    /// a fill event or a ledger entry, even with a body that looks like a fill.
    fn fill_like_ls_body() -> Value {
        json!({
            "ordxctptncode": "11", "ordacntno": "123-45", "accno": "123-45", "ordno": "1001",
            "execno": "F001", "shtnIsuno": "A005930", "bnstp": "2",
            "execqty": "3", "execprc": "71000", "exectime": "101530000",
            "sOrdxctPtnCode": "11", "sOrdAcntNo": "12345", "sOrdNo": "1001",
            "sExecNO": "E01", "sAbrdExecId": "ABRD-1", "sShtnIsuNo": "AAPL",
            "sBnsTp": "1", "sExecQty": "2", "sExecPrc": "211.25", "sExecTime": "101530000"
        })
    }

    #[test]
    fn ls_non_fill_account_trs_never_normalize_to_fills_or_ledger_entries() {
        for (market, account, symbol, side) in [
            ("kr", "123-45", "005930", "BUY"),
            ("us", "12345", "AAPL", "SELL"),
        ] {
            let spec = spec("ls", market, account);
            let mut job = owned_job("ls", account, symbol, side);
            for tr in super::super::ls_fill_hub::LS_NON_FILL_ACCOUNT_TRS {
                let doc = json!({"header": {"tr_cd": tr}, "body": fill_like_ls_body()});
                assert!(
                    normalize_ls_notice(&doc, &spec, &job, 1_777_000_000_000)
                        .unwrap()
                        .is_none(),
                    "{tr} produced a fill for {market}"
                );
            }
            assert!(job.runtime_events.is_empty());
            let fill_tr = if market == "us" { "AS1" } else { "SC1" };
            let doc = json!({"header": {"tr_cd": fill_tr}, "body": fill_like_ls_body()});
            let event = normalize_ls_notice(&doc, &spec, &job, 1_777_000_000_000)
                .unwrap()
                .expect("the stock fill TR still produces the fill");
            assert_eq!(
                super::super::event_runtime::accept_runtime_event(&mut job, event).unwrap(),
                super::super::event_runtime::RuntimeEventAccept::Accepted
            );
            assert_eq!(job.runtime_events.len(), 1);
        }
    }

    /// The core path end to end: gateway SSE → LsFillHub → normalize →
    /// ledger. SC0 and every other non-fill account TR yield zero fills.
    #[tokio::test]
    async fn ls_gateway_sc0_and_non_fill_account_frames_produce_zero_fills() {
        let (send, receive) = tokio::sync::mpsc::unbounded_channel::<Vec<u8>>();
        let stream: super::super::ls_fill_hub::FillByteStream =
            Box::pin(futures::stream::unfold(receive, |mut receive| async {
                receive.recv().await.map(|bytes| (Ok(bytes), receive))
            }));
        let hub = super::super::ls_fill_hub::LsFillHub::with_gateway_test_stream("ls", stream);
        let mut subscription = hub
            .subscribe("ws://127.0.0.1:9", "SC1", async {
                panic!("gateway fixture must not open a broker socket")
            })
            .await
            .unwrap();
        let sse = |event: &str, doc: Value| format!("event: {event}\ndata: {doc}\n\n").into_bytes();
        send.send(sse("status", json!({"provider":"ls", "present":true, "session_state":"registered",
            "registrations":"[\"SC1\",\"AS1\",\"SC0\"]", "session_id":"SYNTHETIC_SESSION_SENTINEL"})))
            .unwrap();
        let mut seq = 0u64;
        for tr in super::super::ls_fill_hub::LS_NON_FILL_ACCOUNT_TRS {
            seq += 1;
            send.send(sse("notice", json!({"provider":"ls", "tr_cd": tr, "recv_ts": 1_777_000_000_000_i64,
                "seq": seq, "session_id": "SYNTHETIC_SESSION_SENTINEL", "body": fill_like_ls_body()})))
                .unwrap();
        }
        send.send(sse(
            "notice",
            json!({"provider":"ls", "tr_cd": "SC1", "recv_ts": 1_777_000_000_000_i64,
            "seq": 999, "session_id": "SYNTHETIC_SESSION_SENTINEL", "body": fill_like_ls_body()}),
        ))
        .unwrap();
        let spec = spec("ls", "kr", "123-45");
        let mut job = owned_job("ls", "123-45", "005930", "BUY");
        let mut notices = 0;
        loop {
            let event = tokio::time::timeout(Duration::from_secs(2), subscription.rx.recv())
                .await
                .unwrap()
                .unwrap();
            let doc = match event {
                super::super::ls_fill_hub::LsFillEvent::Registered(_) => continue,
                super::super::ls_fill_hub::LsFillEvent::Notice { doc, metadata } => {
                    notices += 1;
                    assert_eq!(
                        doc["header"]["tr_cd"], "SC1",
                        "only SC1 may reach the runtime"
                    );
                    assert_eq!(metadata.unwrap().seq, 999);
                    doc
                }
                other => panic!("unexpected {other:?}"),
            };
            if let Some(event) = normalize_ls_notice(&doc, &spec, &job, 1_777_000_000_000).unwrap()
            {
                super::super::event_runtime::accept_runtime_event(&mut job, event).unwrap();
            }
            break;
        }
        assert_eq!(notices, 1);
        assert_eq!(
            job.runtime_events.len(),
            1,
            "exactly the SC1 fill reaches the ledger"
        );
        assert_eq!(
            job.runtime_events[0].event.source,
            "broker-fill-ls-native-SC1"
        );
        assert!(subscription.rx.try_recv().is_err());
    }

    #[test]
    fn ls_as1_normalizes_us_fill_without_domestic_field_guessing() {
        let spec = spec("ls", "us", "12345");
        let job = owned_job("ls", "12345", "AAPL", "SELL");
        let actual = json!({
            "header": {"tr_cd": "AS1"},
            "body": {
                "sOrdxctPtnCode": "11", "sOrdAcntNo": "12345", "sOrdNo": "1001",
                "sExecNO": "E01", "sAbrdExecId": "ABRD-1", "sShtnIsuNo": "AAPL",
                "sBnsTp": "1", "sExecQty": "2", "sExecPrc": "211.25",
                "sExecTime": "101530000"
            }
        });
        let event = normalize_ls_notice(&actual, &spec, &job, 1_777_000_000_000)
            .unwrap()
            .expect("actual fill");
        assert_eq!(event.fill_id.as_deref(), Some("ABRD-1"));
        assert_eq!(event.side.as_deref(), Some("SELL"));
        assert_eq!(event.fill_price, Some(211.25));
    }

    #[test]
    fn kiwoom_00_and_f5_require_fill_id_quantity_status_and_owned_account() {
        let kr_spec = spec("kiwoom", "kr", "12345");
        let kr_job = owned_job("kiwoom", "12345", "005930", "BUY");
        let kr = json!({
            "trnm": "REAL",
            "data": [{"type": "00", "values": {
                "9201": "12345", "9203": "1001", "9001": "A005930", "907": "02",
                "908": "101530", "913": "체결", "909": "K1", "910": "71000", "911": "3"
            }}]
        });
        assert_eq!(
            normalize_kiwoom_notice(&kr, &kr_spec, &kr_job, 1_777_000_000_000)
                .unwrap()
                .len(),
            1
        );

        let us_spec = spec("kiwoom", "us", "12345");
        let us_job = owned_job("kiwoom", "12345", "AAPL", "SELL");
        let us = json!({
            "trnm": "REAL",
            "data": [{"type": "F5", "values": {
                "9201": "12345", "9203": "1001", "9001": "AAPL", "907": "01",
                "908": "101530", "913": "부분체결", "909": "U1", "910": "211.25", "911": "2"
            }}]
        });
        assert_eq!(
            normalize_kiwoom_notice(&us, &us_spec, &us_job, 1_777_000_000_000).unwrap()[0]
                .fill_id
                .as_deref(),
            Some("U1")
        );
    }

    #[test]
    fn rest_gap_is_incremental_and_deterministically_keyed() {
        let spec = spec("toss", "kr", "");
        let mut job = owned_job("toss", "", "005930", "BUY");
        job.fills[0].quantity = 2;
        job.fills[0].gross_amount = Some(140_000);
        let history = vec![GatewayOrderHistoryOrder {
            order_no: "1001".to_string(),
            stock_code: "005930".to_string(),
            order_type: "매수".to_string(),
            order_date: "20260825".to_string(),
            order_qty: 10,
            avg_price: 71_000,
            total_filled_amount: 355_000,
            filled_qty: 5,
            unfilled_qty: 5,
            ..GatewayOrderHistoryOrder::default()
        }];
        let mut unrelated = history[0].clone();
        unrelated.order_date = "20260826".into();
        assert!(rest_gap_events(&job, &spec, &[unrelated.clone()], 1_777_000_000_000).unwrap().is_empty());
        unrelated.order_date = "20260825".into();
        unrelated.stock_code = "000660".into();
        assert!(rest_gap_events(&job, &spec, &[unrelated], 1_777_000_000_000).unwrap().is_empty());
        let events = rest_gap_events(&job, &spec, &history, 1_777_000_000_000).unwrap();
        assert_eq!(events.len(), 1);
        assert_eq!(events[0].fill_qty, Some(3));
        assert_eq!(events[0].fill_id.as_deref(), Some("rest:20260825:1001:005930:5"));
        assert_eq!(events[0].fill_price, Some(71_666.0));
        assert_eq!(
            events[0].data["cumulative_filled_amount"],
            Value::from(355_000)
        );
    }

    // T20: a missing native amount/price must fail closed — never the limit
    // price, zero, or a balance difference — and the later exact facts apply
    // exactly once through the existing cumulative dedupe.
    #[test]
    fn t20_rest_gap_never_invents_fill_price_and_applies_actual_once() {
        let spec = spec("toss", "kr", "");
        let mut job = owned_job("toss", "", "005930", "BUY");
        job.fills[0].quantity = 2;
        job.fills[0].gross_amount = Some(140_000);
        let mut history = vec![GatewayOrderHistoryOrder {
            order_no: "1001".to_string(),
            stock_code: "005930".to_string(),
            order_type: "매수".to_string(),
            order_date: "20260825".to_string(),
            order_qty: 10,
            order_price: 50_000,
            avg_price: 0,
            total_filled_amount: 0,
            filled_qty: 5,
            unfilled_qty: 5,
            ..GatewayOrderHistoryOrder::default()
        }];
        let error = rest_gap_events(&job, &spec, &history, 1_777_000_000_000).unwrap_err();
        assert!(error.contains("실제 체결 금액·가격 미확인"), "{error}");
        assert!(!error.contains("50000"));

        // The broker later supplies the real cumulative amount and average.
        history[0].avg_price = 70_000;
        history[0].total_filled_amount = 352_000;
        let events = rest_gap_events(&job, &spec, &history, 1_777_000_000_000).unwrap();
        assert_eq!(events.len(), 1);
        assert_eq!(events[0].fill_qty, Some(3));
        assert_eq!(events[0].data["cumulative_filled_amount"], Value::from(352_000));
        assert_eq!(events[0].fill_price, Some(70_666.0));

        let costs = super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        assert!(super::super::reconcile::apply_runtime_fill_event(
            &mut job.fills,
            &events[0],
            &costs,
            super::super::WatchBotMoney::KRW,
        )
        .unwrap());
        assert_eq!(job.fills[0].quantity, 5);
        assert_eq!(job.fills[0].gross_amount, Some(352_000));
        assert!(!super::super::reconcile::apply_runtime_fill_event(
            &mut job.fills,
            &events[0],
            &costs,
            super::super::WatchBotMoney::KRW,
        )
        .unwrap());
        assert_eq!(job.fills[0].quantity, 5);
        assert_eq!(job.fills[0].gross_amount, Some(352_000));
    }

    #[tokio::test]
    async fn f2_fixture_closed_gap_reads_mock_rest_history() {
        assert_eq!(FILL_RECONCILE_SECONDS, 15);
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move {
            let (mut socket, _) = listener.accept().await.unwrap();
            let mut request = [0_u8; 8192];
            let n = socket.read(&mut request).await.unwrap();
            let text = std::str::from_utf8(&request[..n]).unwrap();
            assert!(text.starts_with("GET /api/domestic-stock/order/history?"));
            assert!(text.contains("execution_provider=ls"));
            let body = json!({"data":{"orders":[{
                "order_no":"1001", "stock_code":"005930", "order_qty":10, "order_date":"20260825",
                "avg_price":71000, "total_filled_amount":355000,
                "filled_qty":5, "unfilled_qty":5
            }]}})
            .to_string();
            let response = format!("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}", body.len());
            socket.write_all(response.as_bytes()).await.unwrap();
            socket.shutdown().await.unwrap();
        });
        let history = fetch_gateway_order_history(
            &reqwest::Client::new(),
            &base,
            "synthetic-user",
            "live",
            "ls",
            "prod",
            "20260917",
            "20260924",
        )
        .await
        .unwrap();
        server.await.unwrap();
        let spec = spec("ls", "kr", "SYNTHETIC_ACCOUNT_SENTINEL");
        let mut job = owned_job("ls", "SYNTHETIC_ACCOUNT_SENTINEL", "005930", "BUY");
        job.fills[0].quantity = 2;
        job.fills[0].gross_amount = Some(140_000);
        let events = rest_gap_events(&job, &spec, &history, 1_777_000_000_000).unwrap();
        assert_eq!(events.len(), 1);
        assert_eq!(events[0].fill_id.as_deref(), Some("rest:20260825:1001:005930:5"));
        assert_eq!(events[0].fill_qty, Some(3));
        assert_eq!(events[0].data["detection"], "order_history_cursor");
    }

    /// Drives the paused current-thread runtime until `probe` yields a value.
    ///
    /// A `tokio::time::timeout` on a paused clock is not a time budget: every
    /// idle park while loopback I/O is in flight auto-advances the clock to
    /// the next timer, so the timeout can expire before the exchange ends.
    /// Here the test future stays runnable through `yield_now`, so while it
    /// waits the scheduler only parks with a zero timeout: I/O keeps
    /// progressing, but the paused clock is never auto-advanced. Virtual time
    /// therefore moves only through explicit `advance` calls. The std-clock
    /// deadline is a deadlock watchdog only; no assertion depends on it.
    async fn drive_until<T>(stage: &str, mut probe: impl FnMut() -> Option<T>) -> T {
        let watchdog = std::time::Instant::now() + Duration::from_secs(30);
        loop {
            if let Some(value) = probe() {
                return value;
            }
            assert!(
                std::time::Instant::now() < watchdog,
                "real-time watchdog expired while waiting for {stage}"
            );
            tokio::task::yield_now().await;
        }
    }

    // The clock is paused before the supervisor creates its interval, so the
    // 0 s and 15 s ticks are logical instants rather than wall-clock ones.
    #[tokio::test(start_paused = true)]
    async fn f2_fixture_reconcile_loop_fills_gap_on_fifteen_second_tick() {
        use std::sync::atomic::AtomicU64;
        assert_eq!(FILL_RECONCILE_SECONDS, 15);
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let (request_tx, mut request_rx) = tokio::sync::mpsc::unbounded_channel();
        let server = tokio::spawn(async move {
            for (index, filled_qty, total) in [(1, 2, 140_000), (2, 5, 355_000)] {
                let (mut socket, _) = listener.accept().await.unwrap();
                let mut request = [0_u8; 8192];
                let size = socket.read(&mut request).await.unwrap();
                let requested_at = tokio::time::Instant::now();
                assert!(std::str::from_utf8(&request[..size])
                    .unwrap()
                    .starts_with("GET /api/domestic-stock/order/history?"));
                let body = json!({"data":{"orders":[{
                    "order_no":"1001", "stock_code":"005930", "order_qty":10, "order_date":"20260825",
                    "avg_price":71000, "total_filled_amount":total,
                    "filled_qty":filled_qty, "unfilled_qty":10-filled_qty
                }]}})
                .to_string();
                let response = format!("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}", body.len());
                socket.write_all(response.as_bytes()).await.unwrap();
                socket.shutdown().await.unwrap();
                // HTTP response completion only; the reconcile round that
                // consumes this response is observed separately below.
                request_tx.send((index, requested_at)).unwrap();
            }
        });
        let test_temp = crate::test_temp::TestTempDir::new("f2-fixture-reconcile");
        let root = test_temp.path().to_path_buf();
        let manager = WatchBotManager::default();
        let user = "synthetic-user";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
        let mut job = owned_job("ls", "SYNTHETIC_ACCOUNT_SENTINEL", "005930", "BUY");
        job.fills[0].quantity = 2;
        job.fills[0].gross_amount = Some(140_000);
        job.fills[0].remaining_quantity = Some(8);
        let job_id = job.config.id.clone();
        let mut workspace = empty_workspace(user, mode, kind);
        upsert_workspace_job(&mut workspace, job);
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user, mode, kind), workspace);
        let (event_tx, mut event_rx) = tokio::sync::mpsc::channel(4);
        manager.event_senders.lock().await.insert(
            runtime_key(user, mode, kind, &job_id),
            RuntimeEventIngress {
                sender: event_tx,
                saturations: Arc::new(AtomicU64::new(0)),
            },
        );
        let state = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::builder().no_proxy().build().unwrap(),
            auth: None,
            ls_auth: None,

            data_root: root.to_str().unwrap().into(),
            gateway_internal_url: base.clone(),
            context_service_url: base,
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: manager.clone(),
        });
        let spec = spec("ls", "kr", "SYNTHETIC_ACCOUNT_SENTINEL");
        assert!(manager.get_job(user, mode, kind, &job_id).await.is_some());
        let observer = manager.clone();
        let observed_workspace = workspace_key(user, mode, kind);
        let observed_job_id = job_id.clone();
        let observed_source = reconcile_source_name("ls");
        let reconcile_source = move || {
            let state = observer.inner.try_lock().ok()?;
            let source = state
                .workspaces
                .get(&observed_workspace)?
                .jobs
                .iter()
                .find(|job| job.config.id == observed_job_id)?
                .runtime
                .event_sources
                .get(&observed_source)?;
            Some((source.status.clone(), source.message.clone()))
        };
        // `watching` is the supervisor's last write in a successful round; its
        // next await is `interval.tick()`, so observing it on this
        // single-threaded runtime means the round is complete and parked.
        let round_complete = || {
            let (status, message) = reconcile_source()?;
            assert_ne!(status, "degraded", "reconciliation failed: {message}");
            (status == "watching").then_some(message)
        };
        let t0 = tokio::time::Instant::now();
        let task = tokio::spawn(run_reconcile_supervisor(
            manager,
            state,
            user.into(),
            mode.into(),
            kind.into(),
            job_id,
            spec,
        ));

        // Logical 0 s: the first tick is immediate. Wait for the HTTP response
        // to complete, then for the reconcile round, before moving time.
        let (index, requested_at) =
            drive_until("first HTTP response", || request_rx.try_recv().ok()).await;
        assert_eq!(index, 1);
        assert_eq!(
            requested_at - t0,
            Duration::ZERO,
            "first reconciliation request at logical 0 s"
        );
        let message = drive_until("first reconciliation round", &round_complete).await;
        assert!(message.ends_with("신규 사건 0건"), "{message}");
        assert!(
            event_rx.try_recv().is_err(),
            "no fill before REST history advances"
        );
        assert_eq!(
            tokio::time::Instant::now(),
            t0,
            "clock moved without advance"
        );

        // Logical 1..=14 s: the next deadline is t0 + 15 s. After each step the
        // ready tasks run a few times, so an early tick would already have
        // replaced `watching` with `reconciling`.
        for second in 1..=14 {
            tokio::time::advance(Duration::from_secs(1)).await;
            for _ in 0..8 {
                tokio::task::yield_now().await;
            }
            assert_eq!(
                tokio::time::Instant::now() - t0,
                Duration::from_secs(second)
            );
            assert!(
                request_rx.try_recv().is_err(),
                "REST loop ran at {second} s, before 15 seconds"
            );
            assert_eq!(
                reconcile_source().map(|(status, _)| status).as_deref(),
                Some("watching"),
                "reconciliation tick fired at {second} s"
            );
        }

        // Logical 15 s: the second tick. Again the HTTP response first, then
        // the reconcile round that restores the missed 3 shares.
        tokio::time::advance(Duration::from_secs(1)).await;
        let (index, requested_at) =
            drive_until("second HTTP response", || request_rx.try_recv().ok()).await;
        assert_eq!(index, 2);
        assert_eq!(
            requested_at - t0,
            Duration::from_secs(15),
            "second reconciliation request at logical 15 s"
        );
        let message = drive_until("second reconciliation round", &round_complete).await;
        assert!(message.ends_with("신규 사건 1건"), "{message}");
        let event = event_rx.try_recv().expect("missed fill restored from REST");
        assert_eq!(event.fill_id.as_deref(), Some("rest:20260825:1001:005930:5"));
        assert_eq!(event.fill_qty, Some(3));
        assert_eq!(event.data["cumulative_filled_qty"], Value::from(5));
        assert!(
            event_rx.try_recv().is_err(),
            "exactly one restoring fill event"
        );
        assert_eq!(tokio::time::Instant::now() - t0, Duration::from_secs(15));
        task.abort();
        assert!(task.await.unwrap_err().is_cancelled());
        server.await.unwrap();
    }

    #[tokio::test(start_paused = true)]
    #[ignore = "requires compiled Go helpers and loopback Redis DB 15; run the F2 E2E command"]
    async fn f2_e2e_feed_gateway_runtime_ledger_and_gap() {
        // Go helpers run on wall time. Resume for their startup/control phases;
        // only the two reconciliation windows below use explicit virtual time.
        tokio::time::resume();
        use std::process::{Child, Command, Stdio};
        use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};

        struct ChildGuard(Child);
        impl Drop for ChildGuard {
            fn drop(&mut self) {
                let _ = self.0.kill();
                let _ = self.0.wait();
            }
        }
        async fn ready(path: &std::path::Path) -> String {
            for _ in 0..500 {
                if let Ok(value) = std::fs::read_to_string(path) {
                    if !value.is_empty() {
                        return value;
                    }
                }
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
            panic!("Go helper did not become ready: {}", path.display());
        }
        fn start_child(
            binary: &str,
            ready_path: &std::path::Path,
            ready_env: &str,
            redis: &str,
            log_path: &std::path::Path,
            extra: &[(&str, &str)],
        ) -> ChildGuard {
            let _ = std::fs::remove_file(ready_path);
            let log = std::fs::File::create(log_path).unwrap();
            let stderr = log.try_clone().unwrap();
            let mut cmd = Command::new(binary);
            cmd.args(["-test.run", "^TestF2E2E.*Helper$", "-test.v"])
                .env("REDIS_TEST_URL", redis)
                .env(ready_env, ready_path)
                .stdout(Stdio::from(log))
                .stderr(Stdio::from(stderr));
            for (key, value) in extra {
                cmd.env(key, value);
            }
            ChildGuard(cmd.spawn().unwrap())
        }
        async fn control(client: &reqwest::Client, base: &str, path: &str) -> Value {
            client
                .get(format!("{base}{path}"))
                .send()
                .await
                .unwrap()
                .error_for_status()
                .unwrap()
                .json::<Value>()
                .await
                .unwrap()
        }
        async fn command(client: &reqwest::Client, base: &str, path: &str) {
            client
                .get(format!("{base}{path}"))
                .send()
                .await
                .unwrap()
                .error_for_status()
                .unwrap();
        }
        async fn connected(
            manager: &WatchBotManager,
            job_id: &str,
            source: &str,
            min_reconnects: u64,
        ) {
            for _ in 0..3000 {
                if manager
                    .get_job(
                        "synthetic-user",
                        "prod",
                        WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                        job_id,
                    )
                    .await
                    .and_then(|job| job.runtime.event_sources.get(source).cloned())
                    .is_some_and(|entry| {
                        entry.status == "connected" && entry.reconnects >= min_reconnects
                    })
                {
                    return;
                }
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
            let last = manager
                .get_job(
                    "synthetic-user",
                    "prod",
                    WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                    job_id,
                )
                .await
                .and_then(|job| job.runtime.event_sources.get(source).cloned());
            panic!("{job_id} {source} did not connect after {min_reconnects} reconnects: {last:?}");
        }

        let redis = std::env::var("REDIS_TEST_URL").expect("REDIS_TEST_URL is required");
        assert!(redis == "redis://127.0.0.1:6379/15" || redis == "redis://127.0.0.1:6416/15");
        let feed_bin =
            std::env::var("F2_E2E_FEED_BINARY").expect("compiled feed Go test binary required");
        let gateway_bin = std::env::var("F2_E2E_GATEWAY_BINARY")
            .expect("compiled gateway Go test binary required");
        let test_temp = crate::test_temp::TestTempDir::new("f2-e2e");
        let root = test_temp.path().to_path_buf();
        let secret_path = root.join("secret");
        std::fs::write(&secret_path, b"f2-e2e-synthetic-hmac-key-32bytes-minimum").unwrap();
        let secret = secret_path.to_str().unwrap();
        let client = reqwest::Client::builder().no_proxy().build().unwrap();
        let reserved = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let gateway_addr = reserved.local_addr().unwrap().to_string();
        drop(reserved);

        for repetition in 1..=3 {
            let run = root.join(format!("run-{repetition}"));
            std::fs::create_dir_all(&run).unwrap();
            let feed_ready = run.join("feed.ready");
            let gateway_ready = run.join("gateway.ready");
            let feed = start_child(
                &feed_bin,
                &feed_ready,
                "F2_E2E_FEED_READY",
                &redis,
                &run.join("feed.log"),
                &[],
            );
            let feed_base = ready(&feed_ready).await;
            let mut gateway = start_child(
                &gateway_bin,
                &gateway_ready,
                "F2_E2E_GATEWAY_READY",
                &redis,
                &run.join("gateway.log"),
                &[
                    ("F2_E2E_SECRET_FILE", secret),
                    ("F2_E2E_GATEWAY_ADDR", &gateway_addr),
                ],
            );
            let gateway_base = ready(&gateway_ready).await;
            std::env::set_var("FILL_NOTICE_SOURCE", "gateway");
            std::env::set_var("API_GATEWAY_INTERNAL_URL", &gateway_base);
            std::env::set_var("FILL_STREAM_SECRET_FILE", &secret_path);

            let gap_open = Arc::new(AtomicBool::new(false));
            let us_gap_open = Arc::new(AtomicBool::new(false));
            let rest_calls = Arc::new(AtomicU64::new(0));
            let rest_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
            let rest_base = format!("http://{}", rest_listener.local_addr().unwrap());
            let gap_for_server = gap_open.clone();
            let us_gap_for_server = us_gap_open.clone();
            let calls_for_server = rest_calls.clone();
            let rest_server = tokio::spawn(async move {
                loop {
                    let (mut socket, _) = rest_listener.accept().await.unwrap();
                    let mut request = [0_u8; 8192];
                    let size = socket.read(&mut request).await.unwrap();
                    let line = std::str::from_utf8(&request[..size]).unwrap();
                    let is_ls_kr = line.contains("GET /api/domestic-stock/order/history?")
                        && line.contains("execution_provider=ls");
                    let is_ls_us = line.contains("GET /api/overseas-stock/account/inquire-ccnl?")
                        && line.contains("execution_provider=ls");
                    calls_for_server.fetch_add(1, Ordering::SeqCst);
                    if is_ls_us {
                        let output = if us_gap_for_server.swap(false, Ordering::SeqCst) {
                            json!([{"odno":"1001", "pdno":"AAPL", "ord_dt":"20260824", "sll_buy_dvsn_cd":"01",
                                "ft_ord_qty":"10", "ft_ord_unpr3":"211.25", "ft_ccld_unpr3":"211.25",
                                "ft_ccld_amt3":"845.0", "ft_ccld_qty":"4", "nccs_qty":"6"}])
                        } else {
                            json!([])
                        };
                        let body = json!({"rt_cd":"0","output":output}).to_string();
                        let response = format!("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}", body.len());
                        socket.write_all(response.as_bytes()).await.unwrap();
                        let _ = socket.shutdown().await;
                        continue;
                    }
                    let orders = if gap_for_server.load(Ordering::SeqCst) && is_ls_kr {
                        json!([{"order_no":"1001","stock_code":"005930","order_qty":10,"order_date":"20260825",
                            "avg_price":71000,"total_filled_amount":355000,"filled_qty":5,"unfilled_qty":5}])
                    } else {
                        json!([])
                    };
                    let body = json!({"data":{"orders":orders}}).to_string();
                    let response = format!("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}", body.len());
                    socket.write_all(response.as_bytes()).await.unwrap();
                    let _ = socket.shutdown().await;
                }
            });

            let manager = WatchBotManager::default();
            let user = "synthetic-user";
            let mode = "prod";
            let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
            let mut jobs = [
                owned_job("ls", "SYNTHETIC_ACCOUNT_SENTINEL", "005930", "BUY"),
                owned_job("ls", "SYNTHETIC_ACCOUNT_SENTINEL", "AAPL", "SELL"),
                owned_job("kis", "SYNTHETIC_ACCOUNT_SENTINEL", "005930", "BUY"),
            ];
            let job_ids = ["f2-ls-kr", "f2-ls-us", "f2-kis-kr"];
            for (job, id) in jobs.iter_mut().zip(job_ids) {
                job.config.id = id.to_string();
            }
            jobs[0].fills[0].quantity = 2;
            jobs[0].fills[0].gross_amount = Some(140_000);
            jobs[0].fills[0].remaining_quantity = Some(8);
            jobs[1].fills[0].quantity = 2;
            jobs[1].fills[0].gross_amount = Some(4_225_000);
            jobs[1].fills[0].remaining_quantity = Some(8);
            let mut ledgers = jobs.clone();
            let mut workspace = empty_workspace(user, mode, kind);
            for job in jobs {
                upsert_workspace_job(&mut workspace, job);
            }
            manager
                .inner
                .lock()
                .await
                .workspaces
                .insert(workspace_key(user, mode, kind), workspace);
            let mut receivers = Vec::new();
            for id in job_ids {
                let (tx, rx) = tokio::sync::mpsc::channel(32);
                manager.event_senders.lock().await.insert(
                    runtime_key(user, mode, kind, id),
                    RuntimeEventIngress {
                        sender: tx,
                        saturations: Arc::new(AtomicU64::new(0)),
                    },
                );
                receivers.push(rx);
            }
            let state = Arc::new(EngineState {
                candles: crate::candle::CandleStore::new(),

                fundamentals: crate::fundamentals::FundamentalsStore::new(),
                http: reqwest::Client::builder().no_proxy().build().unwrap(),
                auth: None,
                ls_auth: None,

                data_root: run.to_str().unwrap().into(),
                gateway_internal_url: rest_base.clone(),
                context_service_url: rest_base,
                realtime_hub: crate::ws::RealtimeHub::new(),
                watch_bot: manager.clone(),
            });
            let mut ls_kr_spec = spec("ls", "kr", "SYNTHETIC_ACCOUNT_SENTINEL");
            ls_kr_spec.native = NativeFillKind::Ls {
                ws_url: "ws://127.0.0.1:9".into(),
            };
            assert!(manager
                .get_job(user, mode, kind, job_ids[0])
                .await
                .is_some());
            manager
                .set_event_source_status(
                    &state.data_root,
                    user,
                    mode,
                    kind,
                    job_ids[0],
                    "fixture-start",
                    "ready",
                    "fixture ready",
                    0,
                )
                .await
                .unwrap();
            let task = FillSourceTask::spawn(
                manager.clone(),
                state.clone(),
                user.into(),
                mode.into(),
                kind.into(),
                job_ids[0].into(),
                ls_kr_spec,
            );
            let mut ls_us_spec = spec("ls", "us", "SYNTHETIC_ACCOUNT_SENTINEL");
            ls_us_spec.native = NativeFillKind::Ls {
                ws_url: "ws://127.0.0.1:9".into(),
            };
            ls_us_spec.stocks =
                vec![serde_json::from_value(json!({"code":"AAPL","exchange":"NAS"})).unwrap()];
            let us_task = FillSourceTask::spawn(
                manager.clone(),
                state.clone(),
                user.into(),
                mode.into(),
                kind.into(),
                job_ids[1].into(),
                ls_us_spec,
            );
            let mut kis_spec = spec("kis", "kr", "SYNTHETIC_ACCOUNT_SENTINEL");
            kis_spec.native = NativeFillKind::Kis {
                hts_id: "SYNTHETIC_HTS_SENTINEL".into(),
            };
            let kis_task = tokio::spawn(run_native_supervisor(
                manager.clone(),
                state.clone(),
                user.into(),
                mode.into(),
                kind.into(),
                job_ids[2].into(),
                kis_spec,
            ));
            for (index, id) in job_ids.iter().enumerate() {
                connected(
                    &manager,
                    id,
                    native_source_name(if index == 2 { "kis" } else { "ls" }).as_str(),
                    0,
                )
                .await;
            }
            for (provider, index, job_index) in [
                ("ls", 1, 0),
                ("ls", 2, 1),
                ("ls", 3, 0),
                ("kis", 1, 2),
                ("kis", 2, 2),
                ("kis", 3, 2),
            ] {
                command(
                    &client,
                    &feed_base,
                    &format!("/emit?provider={provider}&index={index}"),
                )
                .await;
                let event =
                    tokio::time::timeout(Duration::from_secs(3), receivers[job_index].recv())
                        .await
                        .unwrap()
                        .unwrap();
                assert_eq!(event.provider, provider);
                assert_eq!(
                    super::super::event_runtime::accept_runtime_event(
                        &mut ledgers[job_index],
                        event
                    )
                    .unwrap(),
                    super::super::event_runtime::RuntimeEventAccept::Accepted
                );
            }
            assert_eq!(
                ledgers
                    .iter()
                    .map(|job| job.runtime_events.len())
                    .sum::<usize>(),
                6
            );
            for provider in ["ls", "kis"] {
                command(
                    &client,
                    &feed_base,
                    &format!("/duplicate?provider={provider}"),
                )
                .await;
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
            for receiver in &mut receivers {
                assert!(
                    receiver.try_recv().is_err(),
                    "duplicate seq leaked within one SSE connection"
                );
            }
            println!("F2 E2E run={repetition} LS=3 KIS=3 ledger=6");

            drop(gateway); // Existing SSE streams break; the same URL is rebound.
            let addr = gateway_base.trim_start_matches("http://");
            gateway = start_child(
                &gateway_bin,
                &gateway_ready,
                "F2_E2E_GATEWAY_READY",
                &redis,
                &run.join("gateway-reconnect.log"),
                &[
                    ("F2_E2E_SECRET_FILE", secret),
                    ("F2_E2E_GATEWAY_ADDR", addr),
                ],
            );
            assert_eq!(ready(&gateway_ready).await, gateway_base);
            connected(&manager, job_ids[0], &native_source_name("ls"), 1).await;
            connected(&manager, job_ids[2], &native_source_name("kis"), 1).await;
            let mut replayed = 0;
            for (job_index, expected) in [(0, 2), (1, 1), (2, 3)] {
                for _ in 0..expected {
                    let event =
                        tokio::time::timeout(Duration::from_secs(3), receivers[job_index].recv())
                            .await
                            .unwrap()
                            .unwrap();
                    assert_eq!(
                        super::super::event_runtime::accept_runtime_event(
                            &mut ledgers[job_index],
                            event
                        )
                        .unwrap(),
                        super::super::event_runtime::RuntimeEventAccept::Duplicate
                    );
                    replayed += 1;
                }
            }
            assert_eq!(replayed, 6);
            println!("F2 E2E run={repetition} SSE reconnect replay=6 ledger duplicate=6");

            for provider in ["ls", "kis"] {
                let before =
                    control(&client, &feed_base, &format!("/status?provider={provider}")).await;
                if provider == "ls" {
                    let mut watch = super::super::ls_fill_hub::ls_fill_hub()
                        .subscribe("", "AS1", async {
                            panic!("gateway must not open a broker socket")
                        })
                        .await
                        .unwrap();
                    command(&client, &feed_base, "/close?provider=ls").await;
                    let closed = tokio::time::timeout(Duration::from_secs(3), watch.rx.recv())
                        .await
                        .unwrap()
                        .unwrap();
                    assert!(matches!(
                        closed,
                        super::super::ls_fill_hub::LsFillEvent::Closed(_)
                    ));
                    us_gap_open.store(true, Ordering::SeqCst);
                    tokio::time::pause();
                    tokio::time::advance(Duration::from_secs(15)).await;
                    let recovered =
                        drive_until("US REST gap recovery", || receivers[1].try_recv().ok()).await;
                    assert_eq!(recovered.fill_id.as_deref(), Some("rest:20260824:1001:AAPL:4"));
                    assert_eq!(recovered.fill_qty, Some(2));
                    assert_eq!(
                        super::super::event_runtime::accept_runtime_event(
                            &mut ledgers[1],
                            recovered
                        )
                        .unwrap(),
                        super::super::event_runtime::RuntimeEventAccept::Accepted
                    );
                    assert_eq!(ledgers[1].runtime_events.len(), 2);
                    tokio::time::resume();
                    command(&client, &feed_base, "/open?provider=ls").await;
                    connected(&manager, job_ids[1], &native_source_name("ls"), 1).await;
                    println!("F2 E2E run={repetition} 07:55 AS1 Closed -> supervisor reconnect; same US job REST gap=2 at 15s");
                } else {
                    command(&client, &feed_base, "/rebuild?provider=kis").await;
                }
                let after =
                    control(&client, &feed_base, &format!("/status?provider={provider}")).await;
                assert_ne!(before["session_id"], after["session_id"]);
                // The fake broker lists every registration it received: the
                // feed's 16 LS account TRs (F2-18), each ACKed with tr_cd null.
                let expected: Vec<&str> = if provider == "ls" {
                    vec![
                        "SC1", "AS1", "SC0", "SC2", "SC3", "SC4", "AS0", "AS2", "AS3", "AS4",
                        "O01", "C01", "H01", "TC1", "TC2", "TC3",
                    ]
                } else {
                    vec!["H0STCNI0", "H0GSCNI0"]
                };
                assert_eq!(after["registrations"], json!(expected));
                assert_eq!(after["session_state"], "registered");
                command(
                    &client,
                    &feed_base,
                    &format!("/emit?provider={provider}&index=1"),
                )
                .await;
                let job_index = if provider == "ls" { 0 } else { 2 };
                let event =
                    tokio::time::timeout(Duration::from_secs(3), receivers[job_index].recv())
                        .await
                        .unwrap()
                        .unwrap();
                assert_eq!(
                    super::super::event_runtime::accept_runtime_event(
                        &mut ledgers[job_index],
                        event
                    )
                    .unwrap(),
                    super::super::event_runtime::RuntimeEventAccept::Duplicate
                );
                println!("F2 E2E run={repetition} 07:55 {provider} session_changed=true first={expected:?}");
            }

            drop(gateway);
            gateway = start_child(
                &gateway_bin,
                &gateway_ready,
                "F2_E2E_GATEWAY_READY",
                &redis,
                &run.join("gateway-halfopen.log"),
                &[
                    ("F2_E2E_SECRET_FILE", secret),
                    ("F2_E2E_GATEWAY_ADDR", addr),
                    ("F2_E2E_NO_HB", "1"),
                ],
            );
            assert_eq!(ready(&gateway_ready).await, gateway_base);
            connected(&manager, job_ids[0], &native_source_name("ls"), 2).await;
            gap_open.store(true, Ordering::SeqCst);
            let calls_before = rest_calls.load(Ordering::SeqCst);
            tokio::time::pause();
            tokio::time::advance(Duration::from_secs(15)).await;
            let restored = loop {
                let event =
                    drive_until("KR REST gap recovery", || receivers[0].try_recv().ok()).await;
                if event.fill_id.as_deref() == Some("rest:20260825:1001:005930:5") {
                    break event;
                }
                assert_eq!(
                    super::super::event_runtime::accept_runtime_event(&mut ledgers[0], event)
                        .unwrap(),
                    super::super::event_runtime::RuntimeEventAccept::Duplicate
                );
            };
            assert_eq!(restored.fill_id.as_deref(), Some("rest:20260825:1001:005930:5"));
            assert_eq!(restored.fill_qty, Some(3));
            assert!(rest_calls.load(Ordering::SeqCst) > calls_before);
            assert_eq!(
                super::super::event_runtime::accept_runtime_event(&mut ledgers[0], restored)
                    .unwrap(),
                super::super::event_runtime::RuntimeEventAccept::Accepted
            );
            assert_eq!(ledgers[0].runtime_events.len(), 3);
            let source = manager
                .get_job(user, mode, kind, job_ids[0])
                .await
                .unwrap()
                .runtime
                .event_sources[&native_source_name("ls")]
                .clone();
            assert_eq!(
                source.status, "reconnecting",
                "half-open gateway must close the native source"
            );
            println!("F2 E2E run={repetition} hb stop -> Closed/reconnecting; same job REST gap=3 at 15s");
            tokio::time::resume();
            drop(task);
            drop(us_task);
            kis_task.abort();
            rest_server.abort();
            drop(gateway);
            drop(feed);
        }
    }

    // CREDENTIAL-OWNER: owner files are the primary source; env is only the
    // fallback when the file is absent. A file error fails closed without ever
    // reaching a broker.
    #[test]
    fn owner_credential_resolution_prefers_files_and_fails_closed() {
        assert_eq!(
            owner_first_account_scope(
                Ok(Some("file-account".into())),
                Some("env-account".into()),
                "ls"
            ),
            "file-account"
        );
        assert_eq!(
            owner_first_account_scope(Ok(None), Some("env-account".into()), "ls"),
            "env-account"
        );
        assert_eq!(owner_first_account_scope(Ok(None), None, "ls"), "");
        assert_eq!(
            owner_first_account_scope(
                Err("synthetic-violation".into()),
                Some("env-account".into()),
                "ls"
            ),
            ""
        );
        assert_eq!(
            owner_first_required_credential(
                Ok(Some("file-key".into())),
                Some("env-key".into()),
                "f"
            )
            .unwrap(),
            "file-key"
        );
        assert_eq!(
            owner_first_required_credential(Ok(None), Some("env-key".into()), "f").unwrap(),
            "env-key"
        );
        assert!(owner_first_required_credential(Ok(None), None, "f").is_err());
        assert!(owner_first_required_credential(
            Err("synthetic-violation".into()),
            Some("env-key".into()),
            "f"
        )
        .is_err());
    }

    fn credential_test_state(data_root: &std::path::Path) -> EngineState {
        EngineState {
            candles: crate::candle::CandleStore::new(),
            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::builder().no_proxy().build().unwrap(),
            auth: None,
            ls_auth: None,
            data_root: data_root.to_str().unwrap().to_string(),
            gateway_internal_url: "http://127.0.0.1:1".to_string(),
            context_service_url: "http://127.0.0.1:1".to_string(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: WatchBotManager::default(),
        }
    }

    struct RestoreVar(&'static str, Option<std::ffi::OsString>);

    impl RestoreVar {
        fn set(name: &'static str, value: impl AsRef<std::ffi::OsStr>) -> Self {
            let previous = std::env::var_os(name);
            std::env::set_var(name, value);
            Self(name, previous)
        }
        fn unset(name: &'static str) -> Self {
            let previous = std::env::var_os(name);
            std::env::remove_var(name);
            Self(name, previous)
        }
    }

    impl Drop for RestoreVar {
        fn drop(&mut self) {
            match &self.1 {
                Some(value) => std::env::set_var(self.0, value),
                None => std::env::remove_var(self.0),
            }
        }
    }

    #[test]
    fn owner_files_scope_ls_and_kiwoom_without_broker_env() {
        // Serialize with the other live-order fixtures that mutate process env.
        let _fixture = crate::history_cache::lock_owner_tests();
        let test_temp = crate::test_temp::TestTempDir::new("fill-owner-files");
        let dir = test_temp.path();
        let write = |name: &str, value: &str| {
            let path = dir.join(name);
            std::fs::write(&path, value).unwrap();
            use std::os::unix::fs::PermissionsExt;
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o600)).unwrap();
        };
        write("ls-prod-account", "file-ls-account\n");
        write("kiwoom-prod-account", "file-kiwoom-account\n");
        write("kiwoom-prod-app-key", "file-kiwoom-app\n");
        write("kiwoom-prod-secret-key", "file-kiwoom-secret\n");
        let _dir = RestoreVar::set("CORE_ENGINE_CREDENTIALS_DIR", dir);
        let _ls_env = RestoreVar::unset("LS_PROD_ACCOUNT");
        let _kiwoom_account_env = RestoreVar::unset("KIWOOM_PROD_ACCOUNT");
        let _kiwoom_app_env = RestoreVar::unset("KIWOOM_PROD_APP_KEY");
        let _kiwoom_secret_env = RestoreVar::unset("KIWOOM_PROD_SECRET_KEY");

        let state = credential_test_state(dir);
        assert_eq!(
            live_execution_account_scope(&state, "ls"),
            "file-ls-account"
        );
        assert_eq!(
            live_execution_account_scope(&state, "kiwoom"),
            "file-kiwoom-account"
        );
        let native = NativeFillKind::for_provider(
            &state,
            "kiwoom",
            "file-kiwoom-account",
            FillDeliveryKind::Native,
        )
        .expect("owner files must satisfy kiwoom without env");
        match native {
            NativeFillKind::Kiwoom {
                app_key,
                secret_key,
                ..
            } => {
                assert_eq!(app_key, "file-kiwoom-app");
                assert_eq!(secret_key, "file-kiwoom-secret");
            }
            other => panic!(
                "unexpected native kind fingerprint {}",
                native_fingerprint(&other)
            ),
        }
    }

    #[test]
    fn bad_owner_file_mode_fails_closed_for_scope_and_kiwoom() {
        let _fixture = crate::history_cache::lock_owner_tests();
        let test_temp = crate::test_temp::TestTempDir::new("fill-owner-files-bad");
        let dir = test_temp.path();
        use std::os::unix::fs::PermissionsExt;
        let write = |name: &str, value: &str, mode: u32| {
            let path = dir.join(name);
            std::fs::write(&path, value).unwrap();
            std::fs::set_permissions(&path, std::fs::Permissions::from_mode(mode)).unwrap();
        };
        write("ls-prod-account", "file-ls-account", 0o644);
        write("kiwoom-prod-account", "file-kiwoom-account", 0o600);
        write("kiwoom-prod-app-key", "file-kiwoom-app", 0o644);
        write("kiwoom-prod-secret-key", "file-kiwoom-secret", 0o600);
        let _dir = RestoreVar::set("CORE_ENGINE_CREDENTIALS_DIR", dir);
        let _ls_env = RestoreVar::unset("LS_PROD_ACCOUNT");
        let _kiwoom_app_env = RestoreVar::unset("KIWOOM_PROD_APP_KEY");

        let state = credential_test_state(dir);
        assert_eq!(
            live_execution_account_scope(&state, "ls"),
            "",
            "a world-readable owner file must fail closed, not fall back to env"
        );
        assert!(
            NativeFillKind::for_provider(
                &state,
                "kiwoom",
                "file-kiwoom-account",
                FillDeliveryKind::Native
            )
            .is_err(),
            "a world-readable kiwoom app key must fail closed"
        );
    }
}
