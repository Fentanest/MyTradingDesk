//! Watch-bot (auto-trading) HTTP handlers.
//!
//! Extracted from `main.rs` to keep the router module thin. These handlers are
//! thin adapters over `EngineState::watch_bot`; they normalize the
//! user/mode/workspace identifiers and forward to the watch-bot runtime.

use std::sync::Arc;

use axum::{
    extract::{Path, Query, State},
    http::StatusCode,
    Json,
};
use serde::Deserialize;
use serde_json::{json, Value};

use crate::state::EngineState;
use crate::watch_bot;

#[derive(Debug, Deserialize)]
pub(crate) struct WatchBotExecutionQuery {
    execution_provider: String,
    market: String,
}

pub(crate) async fn auto_trading_execution_capabilities(
    Query(query): Query<WatchBotExecutionQuery>,
) -> Json<Value> {
    match watch_bot::execution_capability_input(&query.execution_provider, &query.market) {
        Ok(data) => Json(json!({"status": "success", "data": data})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

#[cfg(test)]
mod execution_capability_tests {
    use super::*;

    #[tokio::test]
    async fn form_response_uses_verified_execution_capabilities() {
        for (market, provider, expected) in [
            ("kr", "kis", json!({"broker_stop": true, "bracket_oco": true, "scheduled_order": false, "slicing": true, "cancel": true, "venue_candidates": ["KRX", "NXT"]})),
            ("kr", "ls", json!({"broker_stop": false, "bracket_oco": false, "scheduled_order": false, "slicing": true, "cancel": true, "venue_candidates": ["KRX", "NXT"]})),
            ("kr", "toss", json!({"broker_stop": true, "bracket_oco": true, "scheduled_order": false, "slicing": true, "cancel": true, "venue_candidates": []})),
            ("us", "kis", json!({"broker_stop": false, "bracket_oco": false, "scheduled_order": false, "slicing": true, "cancel": true, "venue_candidates": []})),
            ("us", "ls", json!({"broker_stop": false, "bracket_oco": false, "scheduled_order": false, "slicing": true, "cancel": false, "venue_candidates": []})),
            ("us", "kiwoom", json!({"broker_stop": true, "bracket_oco": true, "scheduled_order": false, "slicing": true, "cancel": true, "venue_candidates": []})),
            ("us", "toss", json!({"broker_stop": true, "bracket_oco": true, "scheduled_order": false, "slicing": true, "cancel": true, "venue_candidates": []})),
            ("us", "unknown", json!({"broker_stop": false, "bracket_oco": false, "scheduled_order": false, "slicing": false, "cancel": false, "venue_candidates": []})),
        ] {
            let Json(response) = auto_trading_execution_capabilities(Query(WatchBotExecutionQuery {
                execution_provider: provider.into(), market: market.into(),
            })).await;
            assert_eq!(response["status"], "success");
            assert_eq!(response["data"], expected);
        }
        let Json(response) = auto_trading_execution_capabilities(Query(WatchBotExecutionQuery {
            execution_provider: "kis".into(), market: "unknown".into(),
        })).await;
        assert_eq!(response["status"], "error");
        assert!(response.get("data").is_none());
    }
}

#[derive(Debug, Default, Deserialize)]
pub(crate) struct WatchBotQuery {
    #[serde(default)]
    user_id: String,
    #[serde(default)]
    mode: String,
    #[serde(default)]
    workspace_kind: String,
}

fn watch_bot_user_id(query: &WatchBotQuery) -> String {
    let trimmed = query.user_id.trim();
    if trimmed.is_empty() {
        "default".to_string()
    } else {
        trimmed.to_string()
    }
}

fn watch_bot_mode(query: &WatchBotQuery) -> String {
    if query.mode.eq_ignore_ascii_case("vps") || query.mode.eq_ignore_ascii_case("paper") {
        "vps".to_string()
    } else {
        "prod".to_string()
    }
}

fn watch_bot_workspace_kind(query: &WatchBotQuery) -> String {
    if query.workspace_kind.eq_ignore_ascii_case("live-order")
        || query.workspace_kind.eq_ignore_ascii_case("live")
    {
        "live-order".to_string()
    } else {
        "dry-run".to_string()
    }
}

trait WatchBotCommandScope {
    fn scope_mut(&mut self) -> (&mut String, &mut String, &mut String);
    fn scope(&self) -> (&str, &str, &str);
}

impl WatchBotCommandScope for watch_bot::JobActionRequest {
    fn scope_mut(&mut self) -> (&mut String, &mut String, &mut String) {
        (&mut self.user_id, &mut self.mode, &mut self.workspace_kind)
    }
    fn scope(&self) -> (&str, &str, &str) {
        (&self.user_id, &self.mode, &self.workspace_kind)
    }
}

impl WatchBotCommandScope for watch_bot::ApprovalPolicyAdmissionRequest {
    fn scope_mut(&mut self) -> (&mut String, &mut String, &mut String) {
        (&mut self.user_id, &mut self.mode, &mut self.workspace_kind)
    }
    fn scope(&self) -> (&str, &str, &str) {
        (&self.user_id, &self.mode, &self.workspace_kind)
    }
}

impl WatchBotCommandScope for watch_bot::KillSwitchRequest {
    fn scope_mut(&mut self) -> (&mut String, &mut String, &mut String) {
        (&mut self.user_id, &mut self.mode, &mut self.workspace_kind)
    }
    fn scope(&self) -> (&str, &str, &str) {
        (&self.user_id, &self.mode, &self.workspace_kind)
    }
}

/// Normalize command scope defaults and wrap the watch-bot call in the shared
/// `{status, data}` / `{status, message}` response envelope.
async fn run_job_action<T, F, Fut>(
    mut request: T,
    default_workspace_kind: &str,
    require_workspace: bool,
    action: F,
) -> Json<Value>
where
    T: WatchBotCommandScope,
    F: FnOnce(T) -> Fut,
    Fut: std::future::Future<Output = Result<Value, String>>,
{
    {
        let (user_id, mode, workspace_kind) = request.scope_mut();
        if user_id.trim().is_empty() {
            *user_id = "default".to_string();
        }
        if mode.trim().is_empty() {
            *mode = "prod".to_string();
        }
        if workspace_kind.trim().is_empty() {
            *workspace_kind = default_workspace_kind.to_string();
        }
    }
    if require_workspace && crate::live_orders::require_workspace(request.scope().2).is_err() {
        return Json(crate::live_orders::error_json());
    }
    match action(request).await {
        Ok(data) => Json(json!({"status": "success", "data": data})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_dashboard(
    State(state): State<Arc<EngineState>>,
    Query(query): Query<WatchBotQuery>,
) -> Json<Value> {
    let user_id = watch_bot_user_id(&query);
    let mode = watch_bot_mode(&query);
    let workspace_kind = watch_bot_workspace_kind(&query);
    match state
        .watch_bot
        .dashboard(&state, &user_id, &mode, &workspace_kind)
        .await
    {
        Ok(dashboard) => Json(json!({"status": "success", "data": dashboard})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_jobs(
    State(state): State<Arc<EngineState>>,
    Query(query): Query<WatchBotQuery>,
) -> Json<Value> {
    let user_id = watch_bot_user_id(&query);
    let mode = watch_bot_mode(&query);
    let workspace_kind = watch_bot_workspace_kind(&query);
    match state
        .watch_bot
        .list_jobs(&state, &user_id, &mode, &workspace_kind)
        .await
    {
        Ok(jobs) => Json(json!({
            "status": "success",
            "data": {
                "user_id": user_id,
                "mode": mode,
                "workspace_kind": workspace_kind,
                "jobs": jobs,
            }
        })),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_research_outcomes(
    State(state): State<Arc<EngineState>>,
    Path(run_id): Path<String>,
) -> Json<Value> {
    let rows = state.watch_bot.research_outcomes(&run_id).await;
    Json(json!({"status": "success", "data": rows}))
}

pub(crate) async fn auto_trading_upsert_job(
    State(state): State<Arc<EngineState>>,
    Json(body): Json<Value>,
) -> Result<Json<Value>, (StatusCode, Json<Value>)> {
    let mut request = watch_bot::UpsertWatchBotJobRequest::from_strict_json(body).map_err(|message| {
        (StatusCode::UNPROCESSABLE_ENTITY, Json(json!({"status": "error", "message": message})))
    })?;
    if request.user_id.trim().is_empty() {
        request.user_id = "default".to_string();
    }
    if request.mode.trim().is_empty() {
        request.mode = "prod".to_string();
    }
    if request.workspace_kind.trim().is_empty() {
        request.workspace_kind = "dry-run".to_string();
    }
    if request.enabled && crate::live_orders::require_workspace(&request.workspace_kind).is_err() {
        return Ok(Json(crate::live_orders::error_json()));
    }
    match state.watch_bot.upsert_job(state.clone(), request).await {
        Ok(job) => Ok(Json(json!({"status": "success", "data": public_json(&job)}))),
        Err(message) => {
            if let Some(status) = watch_bot::upsert_error_http_status(&message) {
                Err((status, Json(json!({"status": "error", "message": message}))))
            } else {
                Ok(Json(json!({"status": "error", "message": message})))
            }
        }
    }
}

pub(crate) async fn auto_trading_job_detail(
    State(state): State<Arc<EngineState>>,
    Path(job_id): Path<String>,
    Query(query): Query<WatchBotQuery>,
) -> Json<Value> {
    let user_id = watch_bot_user_id(&query);
    let mode = watch_bot_mode(&query);
    let workspace_kind = watch_bot_workspace_kind(&query);
    match state
        .watch_bot
        .get_job_checked(&user_id, &mode, &workspace_kind, &job_id)
        .await
    {
        Ok(Some(job)) => Json(json!({"status": "success", "data": public_json(&job)})),
        Ok(None) => Json(json!({"status": "error", "message": "워치봇 작업을 찾을 수 없습니다. 작업 목록을 새로고침해 주세요."})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_delete_job(
    State(state): State<Arc<EngineState>>,
    Path(job_id): Path<String>,
    Query(query): Query<WatchBotQuery>,
) -> Json<Value> {
    let user_id = watch_bot_user_id(&query);
    let mode = watch_bot_mode(&query);
    let workspace_kind = watch_bot_workspace_kind(&query);
    match state
        .watch_bot
        .delete_job(state.clone(), &user_id, &mode, &workspace_kind, &job_id)
        .await
    {
        Ok(()) => Json(json!({"status": "success", "job_id": job_id})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_start_job(
    State(state): State<Arc<EngineState>>,
    Path(job_id): Path<String>,
    Json(request): Json<watch_bot::JobActionRequest>,
) -> Json<Value> {
    auto_trading_start_or_run(state, job_id, request, false).await
}

pub(crate) async fn auto_trading_stop_job(
    State(state): State<Arc<EngineState>>,
    Path(job_id): Path<String>,
    Json(request): Json<watch_bot::JobActionRequest>,
) -> Json<Value> {
    auto_trading_stop_or_kill(state, request, StopOrKill::Stop(job_id)).await
}

pub(crate) async fn auto_trading_run_job_now(
    State(state): State<Arc<EngineState>>,
    Path(job_id): Path<String>,
    Json(request): Json<watch_bot::JobActionRequest>,
) -> Json<Value> {
    auto_trading_start_or_run(state, job_id, request, true).await
}

async fn auto_trading_start_or_run(
    state: Arc<EngineState>,
    job_id: String,
    request: watch_bot::JobActionRequest,
    run_now: bool,
) -> Json<Value> {
    run_job_action(request, "dry-run", true, move |request| async move {
        let action = if run_now {
            state.watch_bot.run_job_now(
                state.clone(), &request.user_id, &request.mode, &request.workspace_kind,
                &job_id, request.live_confirmed, &request.execution_provider,
                &request.execution_profile,
            ).await
        } else {
            state.watch_bot.start_job(
                state.clone(), &request.user_id, &request.mode, &request.workspace_kind,
                &job_id, request.live_confirmed, &request.execution_provider,
                &request.execution_profile,
            ).await
        };
        action.map(|job| public_json(&job))
    }).await
}

enum StopOrKill {
    Stop(String),
    KillSwitch(bool),
}

async fn auto_trading_stop_or_kill<T: WatchBotCommandScope>(
    state: Arc<EngineState>,
    request: T,
    action: StopOrKill,
) -> Json<Value> {
    run_job_action(request, "dry-run", false, move |request| async move {
        let (user_id, mode, workspace_kind) = request.scope();
        match action {
            StopOrKill::Stop(job_id) => state.watch_bot.stop_job_with_state(
                state.clone(), user_id, mode, workspace_kind, &job_id,
            ).await.map(|job| public_json(&job)),
            StopOrKill::KillSwitch(enabled) => state.watch_bot.set_kill_switch(
                state.clone(), user_id, mode, workspace_kind, enabled,
            ).await.map(|workspace| public_json(&workspace)),
        }
    }).await
}

pub(crate) async fn auto_trading_stock_detail(
    State(state): State<Arc<EngineState>>,
    Path((job_id, stock_code)): Path<(String, String)>,
    Query(query): Query<WatchBotQuery>,
) -> Json<Value> {
    let user_id = watch_bot_user_id(&query);
    let mode = watch_bot_mode(&query);
    let workspace_kind = watch_bot_workspace_kind(&query);
    match state
        .watch_bot
        .get_stock_detail(&user_id, &mode, &workspace_kind, &job_id, &stock_code)
        .await
    {
        Ok(Some(detail)) => Json(json!({"status": "success", "data": detail})),
        Ok(None) => Json(json!({
            "status": "error",
            "message": "종목을 찾을 수 없습니다",
        })),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

#[derive(Debug, Default, Deserialize)]
pub(crate) struct WatchBotIndicatorSeriesQuery {
    #[serde(default)]
    timeframe: Option<String>,
    #[serde(default)]
    limit: Option<usize>,
}

/// Read-only: the job's frozen strategy and the cached bars only; no broker call.
pub(crate) async fn auto_trading_indicator_series(
    State(state): State<Arc<EngineState>>,
    Path((job_id, stock_code)): Path<(String, String)>,
    Query(query): Query<WatchBotQuery>,
    Query(series_query): Query<WatchBotIndicatorSeriesQuery>,
) -> Json<Value> {
    let user_id = watch_bot_user_id(&query);
    let mode = watch_bot_mode(&query);
    let workspace_kind = watch_bot_workspace_kind(&query);
    match state
        .watch_bot
        .get_indicator_series(
            state.clone(),
            &user_id,
            &mode,
            &workspace_kind,
            &job_id,
            &stock_code,
            series_query.timeframe,
            series_query.limit,
        )
        .await
    {
        Ok(Some(data)) => Json(json!({"status": "success", "data": data})),
        Ok(None) => Json(json!({"status": "error", "message": "종목을 찾을 수 없습니다"})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_upsert_journal(
    State(state): State<Arc<EngineState>>,
    Path(job_id): Path<String>,
    Json(mut request): Json<watch_bot::JournalUpsertRequest>,
) -> Json<Value> {
    if request.user_id.trim().is_empty() {
        request.user_id = "default".to_string();
    }
    if request.mode.trim().is_empty() {
        request.mode = "prod".to_string();
    }
    if request.workspace_kind.trim().is_empty() {
        request.workspace_kind = "dry-run".to_string();
    }
    let user_id = request.user_id.clone();
    let mode = request.mode.clone();
    let workspace_kind = request.workspace_kind.clone();
    match state
        .watch_bot
        .upsert_journal_entry(
            state.clone(),
            &user_id,
            &mode,
            &workspace_kind,
            &job_id,
            request,
        )
        .await
    {
        Ok(entry) => Json(json!({"status": "success", "data": entry})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_decide_approval(
    State(state): State<Arc<EngineState>>,
    Path((job_id, candidate_id)): Path<(String, String)>,
    Json(mut request): Json<watch_bot::ApprovalDecisionRequest>,
) -> Json<Value> {
    if request.user_id.trim().is_empty() {
        request.user_id = "default".to_string();
    }
    if request.mode.trim().is_empty() {
        request.mode = "prod".to_string();
    }
    if request.workspace_kind.trim().is_empty() {
        request.workspace_kind = "live-order".to_string();
    }
    match state
        .watch_bot
        .decide_approval_candidate(
            state.clone(),
            &request.user_id,
            &request.mode,
            &request.workspace_kind,
            &job_id,
            &candidate_id,
            &request.decision,
            request.quantity,
            request.note,
        )
        .await
    {
        Ok(candidate) => Json(json!({"status": "success", "data": candidate})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_admit_approval_policy(
    State(state): State<Arc<EngineState>>,
    Path(job_id): Path<String>,
    Json(request): Json<watch_bot::ApprovalPolicyAdmissionRequest>,
) -> Json<Value> {
    run_job_action(request, "live-order", false, move |request| async move {
        state
            .watch_bot
            .admit_legacy_approval_policy(
                state.clone(),
                &request.user_id,
                &request.mode,
                &request.workspace_kind,
                &job_id,
                &request.approval_mode,
            )
            .await
            .map(|summary| serde_json::to_value(summary).unwrap_or(Value::Null))
    })
    .await
}

pub(crate) async fn auto_trading_admit_ownership(
    State(state): State<Arc<EngineState>>,
    Path((job_id, stock_code)): Path<(String, String)>,
    Json(mut request): Json<watch_bot::OwnershipAdmissionRequest>,
) -> Json<Value> {
    if request.user_id.trim().is_empty() {
        request.user_id = "default".to_string();
    }
    if request.mode.trim().is_empty() {
        request.mode = "prod".to_string();
    }
    if request.workspace_kind.trim().is_empty() {
        request.workspace_kind = "live-order".to_string();
    }
    match state
        .watch_bot
        .admit_legacy_ownership(
            state.clone(),
            &request.user_id,
            &request.mode,
            &request.workspace_kind,
            &job_id,
            &stock_code,
            &request.decision,
            request.quantity,
            request.avg_entry_price,
            request.confirm_scope,
            request.execution_provider.as_deref(),
            request.execution_profile.as_deref(),
        )
        .await
    {
        Ok(ownership) => Json(json!({"status": "success", "data": ownership})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_kill_switch(
    State(state): State<Arc<EngineState>>,
    Query(query): Query<WatchBotQuery>,
) -> Json<Value> {
    let user_id = watch_bot_user_id(&query);
    let mode = watch_bot_mode(&query);
    let workspace_kind = watch_bot_workspace_kind(&query);
    match state
        .watch_bot
        .dashboard(&state, &user_id, &mode, &workspace_kind)
        .await
    {
        Ok(dashboard) => Json(json!({
            "status": "success",
            "data": {
                "user_id": dashboard.user_id,
                "mode": dashboard.mode,
                "workspace_kind": dashboard.workspace_kind,
                "kill_switch": dashboard.kill_switch,
            }
        })),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

/// 외부 응답용 직렬화: 디스크에만 두는 전략 스냅샷 본문(`strategy_snapshot_yaml`)을 빼고
/// 해시(`strategy_snapshot_sha256`)만 남긴다.
pub(crate) fn public_json<T: serde::Serialize>(value: &T) -> Value {
    fn strip(value: &mut Value) {
        match value {
            Value::Object(map) => {
                map.remove("strategy_snapshot_yaml");
                map.values_mut().for_each(strip);
            }
            Value::Array(items) => items.iter_mut().for_each(strip),
            _ => {}
        }
    }
    let mut out = serde_json::to_value(value).unwrap_or(Value::Null);
    strip(&mut out);
    out
}

pub(crate) async fn auto_trading_set_kill_switch(
    State(state): State<Arc<EngineState>>,
    Json(request): Json<watch_bot::KillSwitchRequest>,
) -> Json<Value> {
    let enabled = request.enabled;
    auto_trading_stop_or_kill(state, request, StopOrKill::KillSwitch(enabled)).await
}

pub(crate) async fn auto_trading_settings(
    State(state): State<Arc<EngineState>>,
    Query(query): Query<WatchBotQuery>,
) -> Json<Value> {
    let user_id = watch_bot_user_id(&query);
    let mode = watch_bot_mode(&query);
    let workspace_kind = watch_bot_workspace_kind(&query);
    match state
        .watch_bot
        .get_settings(&user_id, &mode, &workspace_kind)
        .await
    {
        Ok(settings) => Json(json!({"status": "success", "data": settings})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_set_settings(
    State(state): State<Arc<EngineState>>,
    Json(mut request): Json<watch_bot::WorkspaceSettingsRequest>,
) -> Json<Value> {
    if request.user_id.trim().is_empty() {
        request.user_id = "default".to_string();
    }
    if request.mode.trim().is_empty() {
        request.mode = "prod".to_string();
    }
    if request.workspace_kind.trim().is_empty() {
        request.workspace_kind = "dry-run".to_string();
    }
    match state
        .watch_bot
        .update_settings(state.clone(), request)
        .await
    {
        Ok(settings) => Json(json!({"status": "success", "data": settings})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}


pub(crate) async fn auto_trading_rebase_protection(
    State(state): State<Arc<EngineState>>,
    Path((job_id, stock_code)): Path<(String, String)>,
    Json(mut request): Json<watch_bot::ProtectRebaseRequest>,
) -> Json<Value> {
    if request.user_id.trim().is_empty() { request.user_id = "default".into(); }
    if request.mode.trim().is_empty() { request.mode = "prod".into(); }
    if request.workspace_kind.trim().is_empty() { request.workspace_kind = "live-order".into(); }
    match state.watch_bot.rebase_protection(state.clone(), request, &job_id, &stock_code).await {
        Ok(job) => Json(json!({"status": "success", "data": public_json(&job)})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_notification_settings(
    State(state): State<Arc<EngineState>>,
) -> Json<Value> {
    match watch_bot::notifier::settings_view(&state.data_root) {
        Ok(data) => Json(json!({"status": "success", "data": data})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}

pub(crate) async fn auto_trading_set_notification_settings(
    State(state): State<Arc<EngineState>>,
    Json(request): Json<watch_bot::notifier::NotificationSettingsRequest>,
) -> Json<Value> {
    match watch_bot::notifier::update_settings(&state.data_root, request) {
        Ok(data) => Json(json!({"status": "success", "data": data})),
        Err(message) => Json(json!({"status": "error", "message": message})),
    }
}
