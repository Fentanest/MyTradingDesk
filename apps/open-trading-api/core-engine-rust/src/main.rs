//! Rust Core Trading Engine for KIS Open API.
//! N9-13 exports memory-only cycle aggregates in the existing readiness probe;
//! an extra polling endpoint or metrics-dependent readiness gate was rejected.
//! WTS state ownership is acquired before persistent clients or workers start.
//! Bind failures and any unexpected server return are logged nonzero exits.
//!
//! HTTP API consumed by the Go API gateway:
//!   GET  /health/live
//!   GET  /health/ready
//!   GET  /api/health
//!   GET  /api/ws                       — quote stream upgrade (browser-facing)
//!   POST /api/strategy/parse           — YAML/JSON body → AST
//!   POST /api/strategy/validate        — YAML/JSON body → validation report
//!   POST /api/strategy/execute         — { strategy, stocks, ... } → signals
//!   POST /api/orders/execute           — { code, side, qty, price, mode } → KIS
//!   POST /api/orders/cancel
//!   POST /api/symbols/collect          — refresh the LS t8436 domestic master

use std::{
    collections::{BTreeMap, HashMap},
    future::Future,
    net::SocketAddr,
    path::PathBuf,
    sync::Arc,
    time::Duration,
};

use axum::{
    extract::{Path, Query, State},
    http::Method,
    middleware,
    response::IntoResponse,
    routing::{get, post},
    Json, Router,
};
use serde::Deserialize;
use serde_json::{json, Value};
use tower_http::cors::{Any, CorsLayer};
use tracing::info;

// A 60 s docker stop grace was exhausted by the old unbounded runtime drop.
// Bound both HTTP draining and blocking-task shutdown to 10 s each.
const SHUTDOWN_WAIT: Duration = Duration::from_secs(10);

mod backfill_util;
mod c1_preparation;
mod calendar_contract;
mod calendar_rules;
mod candle;
mod candlestick;
#[cfg(test)]
mod candle_cache_budget;
pub mod candle_expectations;
mod candle_time;
mod context_service;
mod cross_sectional;
mod dsl;
mod fundamentals;
mod generated_intraday_bundle;
mod graph_runtime;
mod domestic_stock_code;
mod history_cache;
mod http_error;
mod indicator_map;
mod indicators;
mod intraday_adapter;
mod intraday_evidence;
mod intraday_generation;
mod kis_auth;
mod kis_config;
mod kis_issuance;
mod kis_rest;
mod kis_ws;
mod ls_api;
mod ls_coordinator;
mod ls_socket_sessions;
mod ls_overseas_chart;
mod ls_rest;
mod master;
mod n16_writer_receipt_adapter;
mod net_egress;
mod n18_order_guard;
mod order_response;
mod order_routing_contract;
mod order_execution_window;
mod n18_supervised;
mod observability;
mod order_api;
mod live_orders;
mod parser;
mod param_resolution;
mod persistence_coverage;
mod provider_finality;
mod series_fetch;
mod session;
mod session_authority;
mod session_evaluation;
mod state;
#[cfg(test)]
mod test_temp;
#[cfg(test)]
mod test_latency;
#[cfg(test)]
mod test_chart_clock;
mod strategy;
mod strategy_build;
// 미장 전종목 명단(KIS NAS/NYS/AMS 마스터) — 국장 `master` 의 미장 대응물.
mod us_master;
// 미장 세션 시간표 정본(ET 기준) — 국장 전용 `session.rs` 와 분리된다.
mod us_session;
mod us_session_authority;
// 미장 분봉 ET 격자·chronological 판정. 라우트 모듈 밖의 최하위 공용 시계.
mod us_minute;
mod wts_calendar;
mod wts_official_native;
// N15-R3-4 freezes the shared F contract before R3-1/2/3/5 wire its consumers.
mod session_display_candle;
mod us_chart_lane;
mod chart_observation;
mod chart_view;
mod us_chart_observation;
mod us_forming_provider;
mod us_forming_response;
#[allow(dead_code)]
mod us_forming_session;
mod us_ticker_identity;
mod util;
mod watch_bot;
mod watch_bot_api;
mod ws;
mod ws_generated;

use ls_api::{
    ls_domestic_fundamentals, ls_domestic_future_summary, ls_index_category, ls_index_quote,
    ls_index_trend, ls_investor_flow, ls_investor_ranking,
    ls_investor_trend, ls_member_master, ls_members, ls_overseas_future_proxy, ls_overseas_quote_detail,
    ls_short_loan,
};
use ls_overseas_chart::ls_overseas_candles;
use order_api::{order_cancel, order_execute, order_proxy, order_resolution};
// 시리즈/캔들 페치 헬퍼는 series_fetch로 이동 — 형제 모듈(watch_bot)이
// 기존 `crate::…` 경로 그대로 쓰도록 crate 루트로 재수출한다.
pub(crate) use series_fetch::{merge_store_and_live_minute, normalize_signal_timeframe};
use state::EngineState;
use strategy_build::{build_custom_strategy_artifact, strategy_candidates};
use us_master::us_master_collect;
use watch_bot_api::{
    auto_trading_execution_capabilities,
    auto_trading_admit_approval_policy, auto_trading_admit_ownership, auto_trading_rebase_protection, auto_trading_dashboard,
    auto_trading_decide_approval, auto_trading_delete_job, auto_trading_job_detail,
    auto_trading_jobs, auto_trading_kill_switch, auto_trading_research_outcomes,
    auto_trading_run_job_now, auto_trading_set_kill_switch, auto_trading_set_settings,
    auto_trading_settings, auto_trading_start_job, auto_trading_stock_detail,
    auto_trading_stop_job, auto_trading_upsert_job, auto_trading_upsert_journal,
};

fn main() {
    if let Err(error)=order_response::check_contract(){eprintln!("order response contract startup validation failed: {error}");std::process::exit(1);}
    let runtime = tokio::runtime::Runtime::new().expect("core-engine Tokio runtime");
    let exit_code = runtime.block_on(engine_main());
    // Runtime shutdown requests cancellation of background async tasks. Blocking
    // workers get only this bounded opportunity to finish; they are not joined
    // indefinitely after a signal.
    runtime.shutdown_timeout(SHUTDOWN_WAIT);
    if exit_code != 0 {
        std::process::exit(exit_code);
    }
}

async fn engine_main() -> i32 {
    tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info")),
        )
        .init();

    // Explicit offline checkpoint command cannot construct a transport/runtime.
    let args: Vec<_> = std::env::args().skip(1).collect();
    if !args.is_empty() {
        if args.len() == 2 && args[0] == "--checkpoint-workspace" {
            if let Err(error) = watch_bot::checkpoint_workspace(std::path::Path::new(&args[1])) {
                tracing::error!("offline workspace checkpoint failed: {error}");
                return 1;
            }
            return 0;
        }
        tracing::error!(
            "unsupported command; expected --checkpoint-workspace PATH or no arguments for server"
        );
        return 2;
    }

    let started = std::time::Instant::now();
    candle_time::warn_if_settle_configured_early();
    let (engine, wts_owner) = match EngineState::new_with_state_owner() {
        Ok(value) => value,
        Err(error) => {
            tracing::error!("WTS state ownership unavailable: {error:#}");
            return 1;
        }
    };
    let state = Arc::new(engine);
    // Also register the zero-socket gateway mode after acquiring WTS ownership.
    if let Some(auth) = &state.ls_auth {
        if let Err(error) = auth.register_socket_boot().await {
            tracing::warn!(%error, "LS socket owner boot remains unconfirmed");
        }
    }
    state.watch_bot.bootstrap(state.clone()).await;
    watch_bot::spawn_realtime_demand_export(state.clone());

    // SPLIT-P3E: KIS master refresh is coalesced and skips successful same-day downloads.
    {
        let state = state.clone();
        tokio::spawn(async move {
            let mut timer = tokio::time::interval(std::time::Duration::from_secs(3600));
            loop {
                timer.tick().await;
                let catalog_dir = PathBuf::from(&state.data_root).join("shared/catalog/kr");
                let path = catalog_dir.join("symbols.json");
                if let Err(error) = master::refresh_kis_domestic(&state.http, &path).await {
                    tracing::warn!("KIS domestic master refresh: {error}");
                }
                let bonds_path = catalog_dir.join("bonds.json");
                if let Err(error) = master::refresh_kis_bonds(&state.http, &bonds_path).await {
                    tracing::warn!("KIS bonds master refresh: {error}");
                }
                let fo_path = catalog_dir.join("domestic-fo.json");
                if let Err(error) = master::refresh_kis_domestic_fo(&state.http, &fo_path).await {
                    tracing::warn!("KIS domestic FO master refresh: {error}");
                }
                let elw_path = catalog_dir.join("elw.json");
                if let Err(error) = master::refresh_kis_elw(&state.http, &elw_path).await {
                    tracing::warn!("KIS ELW master refresh: {error}");
                }
                if crate::ls_rest::LsAuth::from_env(reqwest::Client::new()).is_some() {
                    if let Err(error) = crate::us_master::fo::refresh_if_due(&state.data_root, false).await {
                        tracing::warn!("LS overseas FO master refresh: {error}");
                    }
                }
            }
        });
    }

    // WTS 달력: 기동 시 1회 워밍 + 가져오기 만료 경계 30초 전 다음 세대 사전 준비.
    wts_calendar::spawn_boundary_prewarmer(state.data_root.clone());

    // 미장 종목 마스터가 없으면(새 설치) 기동 뒤 한 번만 받는다. 기동을 막지 않고 정기 주기는 없다.
    {
        let data_root = state.data_root.clone();
        tokio::spawn(async move {
            match us_master::collect_if_missing(&data_root).await {
                Some(Ok(_)) => tracing::info!("US master bootstrap collected"),
                Some(Err(error)) => tracing::warn!("US master bootstrap: {error:#}"),
                None => {}
            }
        });
    }

    let cors = CorsLayer::new()
        .allow_methods([Method::GET, Method::POST, Method::OPTIONS])
        .allow_origin(Any)
        .allow_headers(Any);

    let app = Router::new()
        .merge(session_authority::routes(state.data_root.clone()))
        .merge(us_session_authority::routes(state.data_root.clone()))
        .route("/health/live", get(health_live))
        .route("/health/ready", get(health_ready))
        .route("/internal/n18/prepare", post(n18_supervised::prepare))
        .route("/internal/n18/submit", post(n18_supervised::submit))
        .route("/api/health", get(health))
        .route("/api/history-cache", post(history_cache::api_with_retained))
        .route("/api/history-cache/window", post(history_cache::after_window::api))
        .route("/api/history-cache/cancel", post(history_cache::control::cancel))
        .merge(history_cache::control::owner_routes(state.data_root.clone()))
        .route("/metrics", get(metrics))
        .route("/api/ws", get(ws::ws_handler))
        .route("/api/realtime/catalog", get(realtime_catalog))
        .route("/api/realtime/catalog/:id", get(realtime_catalog_entry))
        .route("/api/strategy/parse", post(parse_strategy))
        .route("/api/strategy/validate", post(validate_strategy))
        .route("/api/strategy/execute", post(execute_strategy))
        .route("/api/strategy/build", post(build_strategy))
        .route("/api/strategy/preview", post(preview_strategy))
        .route("/api/orders/execute", post(order_execute))
        .route("/api/orders/resolution", post(order_resolution))
        .route("/api/orders/cancel", post(order_cancel))
        .route("/api/orders/proxy", post(order_proxy))
        .route("/api/auto-trading/dashboard", get(auto_trading_dashboard))
        .route("/api/auto-trading/execution-capabilities", get(auto_trading_execution_capabilities))
        .route(
            "/api/auto-trading/research-outcomes/:run_id",
            get(auto_trading_research_outcomes),
        )
        .route(
            "/api/auto-trading/jobs",
            get(auto_trading_jobs).post(auto_trading_upsert_job),
        )
        .route(
            "/api/auto-trading/jobs/:job_id",
            get(auto_trading_job_detail).delete(auto_trading_delete_job),
        )
        .route(
            "/api/auto-trading/jobs/:job_id/start",
            post(auto_trading_start_job),
        )
        .route(
            "/api/auto-trading/jobs/:job_id/stop",
            post(auto_trading_stop_job),
        )
        .route(
            "/api/auto-trading/jobs/:job_id/run-now",
            post(auto_trading_run_job_now),
        )
        .route(
            "/api/auto-trading/jobs/:job_id/stocks/:stock_code",
            get(auto_trading_stock_detail),
        )
        .route(
            "/api/auto-trading/jobs/:job_id/journal",
            post(auto_trading_upsert_journal),
        )
        .route(
            "/api/auto-trading/jobs/:job_id/approvals/:candidate_id",
            post(auto_trading_decide_approval),
        )
        .route(
            "/api/auto-trading/jobs/:job_id/approval-policy",
            post(auto_trading_admit_approval_policy),
        )
        .route(
            "/api/auto-trading/jobs/:job_id/ownership/:stock_code",
            post(auto_trading_admit_ownership),
        )
        .route("/api/auto-trading/jobs/:job_id/protect-rebase/:stock_code", post(auto_trading_rebase_protection))
        .route(
            "/api/auto-trading/kill-switch",
            get(auto_trading_kill_switch).post(auto_trading_set_kill_switch),
        )
        .route(
            "/api/auto-trading/settings",
            get(auto_trading_settings).post(auto_trading_set_settings),
        )
        .route("/api/symbols/collect", post(symbols_collect))
        // 미장 캔들 스토어(candle-store/us/{period}/{SYMBOL}.csv) — 국장 라우트 미러.
        // 읽기 엔드포인트를 따로 두지 않는다: 차트는 기존
        // `/api/ls/overseas/candles/:symbol` 이 스토어를 먼저 읽고 오늘만 LS 를 부른다.
        // 미장 전종목 명단 — KIS 정적 마스터 3파일(무인증·무유량). 국장
        // `/api/symbols/collect` 미러이며 LS 게이트를 지나지 않는다.
        .route("/api/us-symbols/collect", post(us_master_collect))
        // Official Nasdaq Trader parity audit. This never promotes the current
        // KIS public-master manifest until every parity/LS-subscription gate passes.
        // 투자자 매매동향 스토어(t1702 일별 축적) — candle backfill 라우트 미러.
        // LS 시장데이터 REST (투자자·업종·지수) — 게이트웨이가 그대로 프록시.
        // 모든 핸들러는 LsAuth::pace() 글로벌 초당1 게이트 경유(백필과 예산 공유),
        // core-engine은 캐시 없는 순수 fetch(캐시는 게이트웨이 몫).
        .route("/api/ls/investor-flow/:code", get(ls_investor_flow))
        .route("/api/ls/investor-ranking", get(ls_investor_ranking))
        .route("/api/ls/investor-trend", get(ls_investor_trend))
        .route(
            "/api/ls/domestic-fundamentals/:code",
            get(ls_domestic_fundamentals),
        )
        .route("/api/ls/index-trend", get(ls_index_trend))
        .route("/api/ls/members/:code", get(ls_members))
        .route("/api/ls/member-master", get(ls_member_master))
        .route("/api/ls/index-category", get(ls_index_category))
        .route("/api/ls/index-quote/:upcode", get(ls_index_quote))
        .route(
            "/api/ls/overseas-quote/:symbol",
            get(ls_overseas_quote_detail),
        )
        .route("/api/ls/short-loan/:code", get(ls_short_loan))
        .route(
            "/api/ls/domestic-future/summary",
            get(ls_domestic_future_summary),
        )
        .route(
            "/api/ls/overseas-future-proxy/:product",
            get(ls_overseas_future_proxy),
        )
        // 미장(해외주식) 차트 — LS g3203(N분)/g3204(일주월년). 기존 KIS 해외 차트
        // 경로와 **나란히** 추가되는 새 경로다(프론트 전환은 다음 라운드).
        // 게이트웨이가 LS 를 직접 부르면 core-engine 백필과 계정 단위 초당1을
        // 다투므로(gateway ls/client.go 에는 pace 게이트가 없다) 반드시 여기 경유.
        .route(
            "/api/ls/overseas-index-series/:code",
            get(ls_api::overseas_index_series),
        )
        .route(
            "/api/ls/overseas-index-quote/:code",
            get(ls_api::overseas_index_quote),
        )
        .route("/api/ls/overseas/candles/:symbol", get(ls_overseas_candles))
        .layer(middleware::from_fn(http_error::normalize_http_errors))
        .layer(cors)
        .layer(axum::Extension(Arc::new(wts_owner)))
        .with_state(state.clone());

    let port: u16 = std::env::var("PORT")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(2998);
    let addr = SocketAddr::from(([0, 0, 0, 0], port));
    let listener = match tokio::net::TcpListener::bind(&addr).await {
        Ok(listener) => listener,
        Err(error) => {
            tracing::error!("core-engine listener bind failed on {addr}: {error}");
            return 1;
        }
    };
    info!(
        elapsed_ms = started.elapsed().as_millis(),
        "core-engine listening on {addr}"
    );
    let sigterm = match tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate()) {
        Ok(signal) => signal,
        Err(error) => {
            tracing::error!("core-engine SIGTERM registration failed: {error}");
            return 1;
        }
    };
    let outcome = serve_until_shutdown(listener, app, termination_signal(sigterm)).await;
    let exit_code = outcome.exit_code();
    match outcome {
        ServeExit::Graceful => {
            info!("core-engine HTTP connections drained after termination signal");
        }
        ServeExit::Unexpected(result) => {
            tracing::error!(?result, "core-engine HTTP listener terminated unexpectedly");
        }
        ServeExit::DrainTimeout => {
            tracing::error!("core-engine HTTP drain exceeded 10 s shutdown deadline");
        }
    }
    exit_code
}

enum ServeExit {
    Graceful,
    Unexpected(std::io::Result<()>),
    DrainTimeout,
}

impl ServeExit {
    fn exit_code(&self) -> i32 {
        match self {
            Self::Graceful => 0,
            Self::Unexpected(_) | Self::DrainTimeout => 1,
        }
    }
}

async fn termination_signal(mut sigterm: tokio::signal::unix::Signal) {
    tokio::select! {
        _ = sigterm.recv() => info!("core-engine received SIGTERM"),
        result = tokio::signal::ctrl_c() => match result {
            Ok(()) => info!("core-engine received SIGINT"),
            Err(error) => {
                tracing::error!("core-engine SIGINT registration failed: {error}; awaiting SIGTERM");
                sigterm.recv().await;
                info!("core-engine received SIGTERM");
            }
        },
    }
}

async fn serve_until_shutdown<F>(
    listener: tokio::net::TcpListener,
    app: Router,
    shutdown: F,
) -> ServeExit
where
    F: Future<Output = ()>,
{
    let (stop, stopped) = tokio::sync::oneshot::channel::<()>();
    let server = axum::serve(listener, app).with_graceful_shutdown(async move {
        let _ = stopped.await;
    });
    finish_server(async move { server.await }, shutdown, stop).await
}

async fn finish_server<S, F>(
    server: S,
    shutdown: F,
    stop: tokio::sync::oneshot::Sender<()>,
) -> ServeExit
where
    S: Future<Output = std::io::Result<()>>,
    F: Future<Output = ()>,
{
    tokio::pin!(server);
    tokio::select! {
        result = &mut server => ServeExit::Unexpected(result),
        () = shutdown => {
            let _ = stop.send(());
            match tokio::time::timeout(SHUTDOWN_WAIT, &mut server).await {
                Ok(Ok(())) => ServeExit::Graceful,
                Ok(Err(error)) => ServeExit::Unexpected(Err(error)),
                Err(_) => ServeExit::DrainTimeout,
            }
        }
    }
}

#[cfg(test)]
mod shutdown_tests {
    use super::*;

    #[tokio::test]
    async fn shutdown_future_drains_and_exits_zero() {
        let (stop, stopped) = tokio::sync::oneshot::channel();
        let server = async move {
            stopped.await.unwrap();
            Ok(())
        };
        let (signal, received) = tokio::sync::oneshot::channel();
        signal.send(()).unwrap();
        let outcome = finish_server(server, async move { received.await.unwrap() }, stop).await;
        assert_eq!(outcome.exit_code(), 0);
    }

    #[tokio::test]
    async fn unexpected_listener_completion_exits_nonzero() {
        let (stop, _stopped) = tokio::sync::oneshot::channel();
        let outcome = finish_server(async { Ok(()) }, std::future::pending::<()>(), stop).await;
        assert_eq!(outcome.exit_code(), 1);
    }
}

async fn health() -> Json<Value> {
    health_payload("healthy")
}

// Track 12: readiness remains process-local. Coordinator/context failures are
// enforced at their actual call boundaries and aggregated by API Gateway;
// duplicating those probes here would introduce a startup dependency cycle.
async fn health_live() -> Json<Value> {
    health_payload("live")
}

async fn health_ready(State(state): State<Arc<EngineState>>) -> axum::response::Response {
    let mut payload = health_payload("ready").0;
    payload["calendar_reader"] = tokio::task::spawn_blocking({
        let root = state.data_root.clone();
        move || calendar_contract::readiness(&root)
    })
    .await
    .unwrap_or_else(|error| json!({"status":"unavailable","reason":error.to_string()}));
    payload["temporary_order_policy"] = n18_order_guard::readiness();
    payload["n18_supervised"] = n18_supervised::readiness();
    payload["watch_bot_cycles"] = state.watch_bot.cycle_metrics_status();
    health_ready_response(payload, n18_order_guard::policy().supported)
}

fn health_ready_response(mut payload: Value, policy_supported: bool) -> axum::response::Response {
    // Gateway creates the WTS artifact and Compose waits for core health before
    // starting it. Calendar failures stay diagnostic here and fail closed at
    // their WTS consumers; using them as a process gate would deadlock first boot.
    let ready = policy_supported;
    if !ready {
        payload["status"] = json!("not_ready");
    }
    let status = if ready {
        axum::http::StatusCode::OK
    } else {
        axum::http::StatusCode::SERVICE_UNAVAILABLE
    };
    (status, Json(payload)).into_response()
}

fn health_payload(status: &str) -> Json<Value> {
    Json(json!({
        "status": status,
        "service": "core-engine-rust",
        "version": env!("CARGO_PKG_VERSION"),
    }))
}

async fn metrics() -> impl IntoResponse {
    (
        [(
            axum::http::header::CONTENT_TYPE,
            "text/plain; version=0.0.4; charset=utf-8",
        )],
        observability::render(),
    )
}

#[derive(Deserialize)]
struct YamlBody {
    yaml: Option<String>,
}

#[derive(Debug, Deserialize)]
struct RealtimeCatalogQuery {
    #[serde(default)]
    category: Option<String>,
    #[serde(default)]
    stream_kind: Option<String>,
}

async fn parse_strategy(body: String) -> Json<Value> {
    let yaml = extract_yaml(&body);
    match parser::parse_yaml_str(&yaml) {
        Ok(s) => Json(json!({"status": "success", "strategy": s})),
        Err(e) => Json(json!({"status": "error", "message": e.to_string()})),
    }
}

async fn realtime_catalog(Query(query): Query<RealtimeCatalogQuery>) -> impl IntoResponse {
    let mut matched: Vec<&'static ws_generated::WsTrSpec> = Vec::new();
    let filter_category = query.category.unwrap_or_default();
    let filter_stream_kind = query
        .stream_kind
        .as_deref()
        .and_then(ws_generated::WsStreamKind::parse);

    if query.stream_kind.is_some() && filter_stream_kind.is_none() {
        return (
            axum::http::StatusCode::BAD_REQUEST,
            Json(json!({
                "status": "error",
                "message": "invalid stream_kind; use notice|trade|expected_trade|program_trade|market_status|member|nav|asking|other",
            })),
        )
            .into_response();
    }

    for spec in ws_generated::all_specs() {
        if !filter_category.is_empty() && !spec.category.eq_ignore_ascii_case(&filter_category) {
            continue;
        }
        if let Some(kind) = filter_stream_kind {
            if spec.stream_kind != kind {
                continue;
            }
        }
        matched.push(spec);
    }

    (
        axum::http::StatusCode::OK,
        Json(json!({
            "status": "success",
            "count": matched.len(),
            "data": matched,
        })),
    )
        .into_response()
}

async fn realtime_catalog_entry(Path(id): Path<String>) -> impl IntoResponse {
    let Some(spec) = ws_generated::find_by_identifier(&id) else {
        return (
            axum::http::StatusCode::NOT_FOUND,
            Json(json!({
                "status": "error",
                "message": "catalog entry not found",
            })),
        )
            .into_response();
    };

    (
        axum::http::StatusCode::OK,
        Json(json!({
            "status": "success",
            "data": spec,
        })),
    )
        .into_response()
}

async fn validate_strategy(body: String) -> Json<Value> {
    let yaml = extract_yaml(&body);
    match parser::parse_yaml_str(&yaml) {
        Ok(s) => Json(json!({"status": "success", "report": parser::validate(&s)})),
        Err(e) => Json(json!({"status": "error", "message": e.to_string()})),
    }
}

#[derive(Debug, Deserialize)]
struct ExecuteRequest {
    #[serde(default)]
    strategy_id: String,
    #[serde(default)]
    stocks: Vec<String>,
    #[serde(default)]
    params: BTreeMap<String, Value>,
    // Legacy request fields are accepted but ignored by market-data preparation.
    #[serde(default, rename = "mode")]
    _mode: String,
    #[serde(default, rename = "access_token")]
    _access_token: Option<String>,
    /// Optional raw .kis.yaml — used when the request comes straight from the
    /// strategy builder without an on-disk file id.
    #[serde(default)]
    yaml: Option<String>,
    /// Or builder_state dict (alternative to yaml).
    #[serde(default)]
    builder_state: Option<Value>,
    #[serde(default = "default_signal_timeframe")]
    signal_timeframe: String,
    /// Required for intraday beta/alpha so a regular-session index can never be
    /// mixed into an NXT/unified or US extended-hours stock series.
    #[serde(default)]
    market_session: Option<String>,
    /// D513: US 일봉 시뮬레이션 미리보기도 잡 설정과 같은 신호 시점을 쓴다.
    #[serde(default)]
    us_daily_signal_timing: history_cache::UsDailySignalTiming,
}

enum ResolvedExecuteRuntime {
    Legacy {
        buy: Option<dsl::Condition>,
        sell: Option<dsl::Condition>,
    },
    Graph(Box<graph_runtime::model::RuntimeGraphPlan>),
}

fn preview_unsupported_reason(runtime: &ResolvedExecuteRuntime) -> Option<String> {
    match runtime {
        ResolvedExecuteRuntime::Graph(plan) => {
            (!graph_runtime::model::live_only_entry_triggers(plan).is_empty())
                .then(|| graph_runtime::model::LIVE_ONLY_SIMULATION_BLOCK_REASON.to_string())
        }
        ResolvedExecuteRuntime::Legacy { .. } => None,
    }
}

fn default_signal_timeframe() -> String {
    "1d".to_string()
}

/// Max concrete symbols a single strategy preview evaluates. A watch-bot job can
/// hold dozens of stocks (plus `@KR`/`@KOSPI` universe tickers that fan out to the
/// whole market), and previewing each one serially — base candles + per-symbol
/// series context — used to take ~1.5s/symbol and time out the browser. Previewing a
/// bounded sample keeps the response fast; the full set is evaluated when the job runs.
const PREVIEW_MAX_SYMBOLS: usize = 12;

async fn execute_strategy(
    State(state): State<Arc<EngineState>>,
    Json(req): Json<ExecuteRequest>,
) -> Json<Value> {
    execute_strategy_at(state, req, chrono::Utc::now()).await
}

async fn execute_strategy_at(
    state: Arc<EngineState>,
    req: ExecuteRequest,
    now: chrono::DateTime<chrono::Utc>,
) -> Json<Value> {
    use watch_bot::history;
    let runtime = match resolve_execute_runtime(&state, &req) {
        Ok(runtime) => runtime,
        Err(msg) => return Json(json!({"status": "error", "message": msg})),
    };
    // Preview is a candle replay, not a live event engine. Reject before symbol
    // lookup, candle-store access, feed reads, or any LS request.
    if let Some(message) = preview_unsupported_reason(&runtime) {
        return Json(json!({
            "status": "error",
            "error_code": "live_only_preview_unsupported",
            "live_only_triggers": match &runtime {
                ResolvedExecuteRuntime::Graph(plan) => graph_runtime::model::live_only_entry_triggers(plan),
                ResolvedExecuteRuntime::Legacy { .. } => Vec::new(),
            },
            "message": message,
        }));
    }

    let signal_timeframe = normalize_signal_timeframe(&req.signal_timeframe);
    if let ResolvedExecuteRuntime::Graph(plan) = &runtime {
        if let Err(message) =
            graph_runtime::model::validate_daily_moving_average_periods(plan, &signal_timeframe)
        {
            return Json(json!({"status": "error", "message": message}));
        }
    }

    let symbol_names = load_symbol_name_map(&state.data_root);
    let mut results = Vec::new();
    let mut fetched_codes: Vec<String> = Vec::new();
    let mut warnings: Vec<String> = Vec::new();
    let mut logs = Vec::new();
    let selected_session = match req
        .market_session
        .as_deref()
        .map(str::trim)
        .filter(|value| !value.is_empty())
    {
        Some(value) => value,
        None => {
            return Json(json!({
                "status": "error",
                "message": "strategy preview requires an explicit market_session"
            }))
        }
    };
    let session_definition = match session_evaluation::SessionContracts::load()
        .map_err(|error| error.to_string())
        .and_then(|contracts| contracts.session(selected_session).cloned())
    {
        Ok(definition) => definition,
        Err(message) => return Json(json!({"status":"error", "message":message})),
    };
    let minimum = match &runtime {
        ResolvedExecuteRuntime::Legacy { buy, sell } => {
            history::legacy_minimum([buy.as_ref(), sell.as_ref()], &signal_timeframe)
        }
        ResolvedExecuteRuntime::Graph(plan) => {
            history::graph_minimum(plan, &signal_timeframe, "self", &signal_timeframe)
        }
    };
    let mut evaluated = 0usize;
    for code in req.stocks.iter() {
        // Universe tickers (@KR/@KOSPI …) expand to the whole market only at run time
        // via the screener; previewing them per symbol is meaningless and would fan out
        // to thousands of KIS calls, so skip them here.
        if code.trim_start().starts_with('@') {
            logs.push(json!({
                "type": "info",
                "message": format!("{code}: 유니버스 티커는 프리뷰에서 제외됩니다(실행 시 스크리너가 전종목으로 확장)."),
            }));
            continue;
        }
        if evaluated >= PREVIEW_MAX_SYMBOLS {
            logs.push(json!({
                "type": "info",
                "message": format!("프리뷰는 상위 {PREVIEW_MAX_SYMBOLS}종목만 평가합니다(전체는 실행 시 평가)."),
            }));
            break;
        }
        evaluated += 1;
        let canonical = code.trim().to_ascii_uppercase();
        let looks_domestic = domestic_stock_code::is_short_code(
            canonical.strip_prefix('A').unwrap_or(&canonical),
        );
        if looks_domestic == session_definition.is_us() {
            warnings.push(format!(
                "{code}: 종목 시장과 market_session({selected_session})이 일치하지 않습니다."
            ));
            continue;
        }
        // All historical legs share the watch-bot §6 request and admission.
        // Never reuse the old raw/proven preview keys or repair from the store.
        let prepared = async {
            let minimum = *minimum.as_ref().map_err(Clone::clone)?;
            let response = history::fetch(
                &state, code, "self", &signal_timeframe, selected_session, now, minimum, None,
            ).await?;
            logs.push(json!({
                "type": "info",
                "message": format!("{code}: 과거 봉 {} · 연속성 검증 시작 {}",
                    if matches!(response.health, history_cache::Health::Healthy) { "정상" } else { "확인 안 됨" },
                    response.continuity_from.map(|d| d.to_string()).unwrap_or_else(|| "미확인".into())),
            }));
            history::entry_health(&response)?;
            let (mut candles, clocks) = history::observed_history_rows(response.bars, false);
            if matches!(normalize_signal_timeframe(&signal_timeframe).as_str(),
                "1d" | "1w" | "1mo" | "1y")
            {
                let key = history::coordinate(
                    &state.data_root, code, "self", &signal_timeframe, selected_session,
                )?;
                let closed = history::closed_prefix_len_with_timing(
                    &key,
                    &candles,
                    Some(&clocks),
                    now,
                    req.us_daily_signal_timing,
                )?;
                candles.truncate(closed);
            }
            if candles.len() < minimum {
                return Err(format!("봉 부족(확보 {}봉)", candles.len()));
            }
            if let ResolvedExecuteRuntime::Legacy { buy, sell } = &runtime {
                history::legacy_conditions_health([buy.as_ref(), sell.as_ref()], &signal_timeframe, &candles)?;
            }
            Ok((candles, clocks))
        }.await;
        let (candles, candles_clocks) = match prepared {
            Ok(prepared) => {
                fetched_codes.push(code.clone());
                prepared
            }
            Err(reason) => {
                warnings.push(format!("{code}: {reason}"));
                results.push(strategy::SignalResult {
                    code: code.clone(),
                    name: symbol_names
                        .get(code)
                        .cloned()
                        .unwrap_or_else(|| code.clone()),
                    action: strategy::Action::Hold,
                    strength: 0.0,
                    reason,
                });
                continue;
            }
        };
        let mut r = match &runtime {
            ResolvedExecuteRuntime::Legacy { buy, sell } => {
                strategy::evaluate(code, &candles, buy.as_ref(), sell.as_ref())
            }
            ResolvedExecuteRuntime::Graph(plan) => {
                // Preserve the existing auxiliary realtime leg, using the same
                // session-checked batch that the watch-bot supplies to context.
                let needs_feed =
                    graph_runtime::model::collect_indicator_series_refs(plan, &signal_timeframe)
                        .iter()
                        .any(|r| {
                            r.target == "self"
                                && r.timeframe != signal_timeframe
                                && candle_time::minute_ncnt(&r.timeframe).is_some()
                        });
                // US `daytime` minute bars are not an input line (WTS #125 piece 2): no
                // auxiliary feed is read for them, exactly like the watch-bot evaluation.
                let us_minute_preview = session_definition.is_us()
                    && candle_time::minute_ncnt(&signal_timeframe).is_some();
                let feed_batch = if needs_feed
                    && !(us_minute_preview && selected_session == us_session::DAYTIME)
                {
                    series_fetch::fetch_feed_minute_candles_batch_checked(
                        &state,
                        std::slice::from_ref(code),
                        selected_session,
                        now,
                    )
                    .await
                } else {
                    HashMap::new()
                };
                match history::context(
                    &state,
                    series_fetch::RuntimeSeriesContextRequest {
                        plan,
                        symbol: code,
                        base_timeframe: &signal_timeframe,
                        base_candles: &candles,
                        market_session: Some(selected_session),
                        feed_batch: Some(&feed_batch),
                        now,
                        us_daily_signal_timing: req.us_daily_signal_timing,
                        base_clocks: Some(&candles_clocks),
                    },
                    None,
                    None,
                )
                .await
                .and_then(|context| {
                    let mut errors: Vec<_> = context
                        .benchmark_errors
                        .iter()
                        .map(|(id, error)| format!("{id}: {error}"))
                        .collect();
                    errors.sort();
                    if errors.is_empty() {
                        Ok(context)
                    } else {
                        Err(format!(
                            "beta/alpha benchmark unavailable: {}",
                            errors.join("; ")
                        ))
                    }
                }) {
                    Ok(series_context) => {
                        let mut benchmark_snapshot = series_context
                            .benchmarks
                            .values()
                            .map(|series| {
                                format!(
                                    "{}→{}@{}",
                                    series.requested_target,
                                    series.resolved_target,
                                    series.timeframe
                                )
                            })
                            .collect::<Vec<_>>();
                        benchmark_snapshot.sort();
                        benchmark_snapshot.dedup();
                        if !benchmark_snapshot.is_empty() {
                            logs.push(json!({
                                    "type": "info",
                                    "message": format!(
                                        "{code}: beta/alpha benchmark snapshot {}",
                                        benchmark_snapshot.join(", ")
                                    ),
                                    "timestamp": crate::util::now_kst_naive().format("%H:%M:%S").to_string(),
                                }));
                        }
                        let preview = async {
                            let (decisions, visible) = history::preview_visibility(
                                &state.data_root, code, selected_session, now, plan, &candles, &series_context,
                                req.us_daily_signal_timing,
                            )?;
                            let subbars = history::preview_subbars(&state, code, selected_session, now, plan, &signal_timeframe).await?;
                            let forming = history::preview_forming_rows(&state.data_root, code, selected_session,
                                plan, &candles, &decisions, &series_context, &subbars,
                                req.us_daily_signal_timing)?;
                            let replay_session = candle_time::minute_ncnt(&signal_timeframe)
                                .filter(|_| session_definition.is_us())
                                .map(|timeframe_minutes| graph_runtime::replay::ReplaySessionConfig {
                                    data_root: &state.data_root,
                                    market_session: selected_session,
                                    timeframe_minutes,
                                    chronological: true,
                                });
                            graph_runtime::replay::replay_execute_preview_with_session(
                                plan, code, &candles, Some(&series_context), Some((&decisions, &visible)), Some(&forming),
                                replay_session,
                            )
                        }.await;
                        match preview {
                            Ok(preview) => {
                                if let Some(warning) = preview.forming_warning {
                                    warnings.push(format!("{code}: {warning}"));
                                }
                                logs.push(json!({
                                "type": "info",
                                "message": format!(
                                    "{code}: graph preview {}봉 replay · 누적 체결 {}건 · 최종 상태 {}{}",
                                    preview.replayed_bars,
                                    preview.simulated_orders,
                                    preview.position_state.clone().unwrap_or_else(|| "unknown".to_string()),
                                    if preview.position_open { " (포지션 유지)" } else { "" }
                                ),
                                "timestamp": crate::util::now_kst_naive().format("%H:%M:%S").to_string(),
                            }));
                                strategy::SignalResult {
                                    code: code.clone(),
                                    name: code.clone(),
                                    action: preview.action.clone(),
                                    strength: match preview.action {
                                        strategy::Action::Buy => 1.0,
                                        strategy::Action::Sell => -1.0,
                                        strategy::Action::Hold => 0.0,
                                    },
                                    reason: preview.reason,
                                }
                            }
                            Err(err) => {
                                warnings.push(format!("{code}: 미리보기 중단 · {err}"));
                                strategy::SignalResult {
                                    code: code.clone(),
                                    name: code.clone(),
                                    action: strategy::Action::Hold,
                                    strength: 0.0,
                                    reason: format!("미리보기 중단 · {err}"),
                                }
                            }
                        }
                    }
                    Err(err) => {
                        warnings.push(format!("{code}: 보조 계열 준비 실패: {err}"));
                        strategy::SignalResult {
                            code: code.clone(),
                            name: code.clone(),
                            action: strategy::Action::Hold,
                            strength: 0.0,
                            reason: format!("보조 계열 준비 실패: {err}"),
                        }
                    }
                }
            }
        };
        if let Some(name) = symbol_names.get(code) {
            r.name = name.clone();
        }
        results.push(r);
    }
    if !req.strategy_id.is_empty() {
        logs.push(json!({
            "type": "info",
            "message": format!("전략 로드 완료: {}", req.strategy_id),
            "timestamp": crate::util::now_kst_naive().format("%H:%M:%S").to_string(),
        }));
    }
    if matches!(runtime, ResolvedExecuteRuntime::Graph(_)) {
        logs.push(json!({
            "type": "info",
            "message": "algorithm graph 전략은 최근 캔들 replay preview로 마지막 봉 신호를 계산합니다.",
            "timestamp": crate::util::now_kst_naive().format("%H:%M:%S").to_string(),
        }));
    }
    if !fetched_codes.is_empty() {
        logs.push(json!({
            "type": "info",
            "message": format!("캔들 신규 조회: {}", fetched_codes.join(", ")),
            "timestamp": crate::util::now_kst_naive().format("%H:%M:%S").to_string(),
        }));
    }
    for warning in &warnings {
        logs.push(json!({
            "type": "warning",
            "message": warning,
            "timestamp": crate::util::now_kst_naive().format("%H:%M:%S").to_string(),
        }));
    }
    Json(json!({
        "status": "success",
        "strategy_id": req.strategy_id,
        "fetched": fetched_codes,
        "warnings": warnings,
        "results": results,
        "logs": logs,
    }))
}

fn resolve_execute_runtime(
    state: &EngineState,
    req: &ExecuteRequest,
) -> Result<ResolvedExecuteRuntime, String> {
    if let Some(bs) = &req.builder_state {
        if let Some(plan) = graph_runtime::model::build_plan_from_builder_state(bs, &req.params)? {
            return Ok(ResolvedExecuteRuntime::Graph(Box::new(plan)));
        }
        strategy::ensure_builder_state_runtime_supported(bs)?;
        let (buy, sell) = strategy::conditions_from_builder_state(bs)?;
        return Ok(ResolvedExecuteRuntime::Legacy { buy, sell });
    }
    if let Some(y) = &req.yaml {
        let s = parser::parse_yaml_str(y).map_err(|e| e.to_string())?;
        if let Some(plan) = graph_runtime::model::build_plan_from_strategy(&s, &req.params)? {
            return Ok(ResolvedExecuteRuntime::Graph(Box::new(plan)));
        }
        strategy::ensure_strategy_runtime_supported(&s)?;
        let (buy, sell) = strategy::conditions_from_strategy_with_params(&s, &req.params)?;
        return Ok(ResolvedExecuteRuntime::Legacy { buy, sell });
    }
    if !req.strategy_id.is_empty() {
        let s = load_strategy_doc(state, &req.strategy_id).map_err(|e| e.to_string())?;
        if let Some(plan) = graph_runtime::model::build_plan_from_strategy(&s, &req.params)? {
            return Ok(ResolvedExecuteRuntime::Graph(Box::new(plan)));
        }
        strategy::ensure_strategy_runtime_supported(&s)?;
        let (buy, sell) = strategy::conditions_from_strategy_with_params(&s, &req.params)?;
        return Ok(ResolvedExecuteRuntime::Legacy { buy, sell });
    }
    Err("provide one of: yaml, builder_state, strategy_id".to_string())
}

#[derive(Debug, Deserialize)]
struct BuildRequest {
    name: String,
    buy_condition: String,
    #[serde(default)]
    sell_condition: Option<String>,
}

async fn build_strategy(Json(req): Json<BuildRequest>) -> Json<Value> {
    match build_custom_strategy_artifact(
        &req.name,
        &req.buy_condition,
        req.sell_condition.as_deref(),
    ) {
        Ok(artifact) => Json(json!({
            "status": "success",
            "message": format!("전략 생성 완료: {}", artifact.file_name),
            "strategy_name": artifact.name,
            "strategy_id": artifact.strategy_id,
            "file_name": artifact.file_name,
            "buy_dsl": artifact.buy_dsl,
            "sell_dsl": artifact.sell_dsl,
            "required_days": artifact.required_days,
            "yaml": artifact.yaml,
        })),
        Err(message) => Json(json!({
            "status": "error",
            "message": format!("전략 생성 실패: {message}"),
        })),
    }
}

async fn preview_strategy(Json(req): Json<BuildRequest>) -> Json<Value> {
    match build_custom_strategy_artifact(
        &req.name,
        &req.buy_condition,
        req.sell_condition.as_deref(),
    ) {
        Ok(artifact) => Json(json!({
            "status": "success",
            "yaml": artifact.yaml,
            "required_days": artifact.required_days,
            "buy_dsl": artifact.buy_dsl,
            "sell_dsl": artifact.sell_dsl,
            "strategy_id": artifact.strategy_id,
        })),
        Err(message) => Json(json!({
            "status": "error",
            "message": message,
        })),
    }
}

// ────────────────────── orders ──────────────────────
//
// Body shape (sent by the Go gateway, originating from the UI):
//   { "mode": "vps", "code": "005930", "side": "buy", "qty": 1, "price": 70000 }
// Credentials and account number are resolved internally from environment variables.

pub(crate) fn default_mode() -> String {
    "prod".to_string()
}
async fn symbols_collect(State(state): State<Arc<EngineState>>) -> Json<Value> {
    let catalog_dir = PathBuf::from(&state.data_root).join("shared/catalog/kr");
    let path = catalog_dir.join("symbols.json");
    match master::refresh_kis_domestic(&state.http, &path).await {
        Ok(count) => {
            let mut warnings = Vec::new();
            let bonds_count = match master::refresh_kis_bonds(
                &state.http,
                &catalog_dir.join("bonds.json"),
            )
            .await
            {
                Ok(n) => Some(n),
                Err(error) => {
                    tracing::warn!("KIS bonds master refresh: {error}");
                    warnings.push(format!("bonds: {error}"));
                    None
                }
            };
            let fo_count = match master::refresh_kis_domestic_fo(
                &state.http,
                &catalog_dir.join("domestic-fo.json"),
            )
            .await
            {
                Ok(n) => Some(n),
                Err(error) => {
                    tracing::warn!("KIS domestic FO master refresh: {error}");
                    warnings.push(format!("domestic_fo: {error}"));
                    None
                }
            };
            let elw_count = match master::refresh_kis_elw(
                &state.http,
                &catalog_dir.join("elw.json"),
            )
            .await
            {
                Ok(n) => Some(n),
                Err(error) => {
                    tracing::warn!("KIS ELW master refresh: {error}");
                    warnings.push(format!("elw: {error}"));
                    None
                }
            };
            let mut resp = json!({
                "status": "success",
                "source": "kis-master",
                "count": count,
                "path": path.display().to_string(),
            });
            if let Some(obj) = resp.as_object_mut() {
                if let Some(n) = bonds_count {
                    obj.insert("bonds_count".to_string(), json!(n));
                }
                if let Some(n) = fo_count {
                    obj.insert("fo_count".to_string(), json!(n));
                }
                if let Some(n) = elw_count {
                    obj.insert("elw_count".to_string(), json!(n));
                }
                if !warnings.is_empty() {
                    obj.insert("catalog_warnings".to_string(), json!(warnings));
                }
            }
            Json(resp)
        }
        Err(e) => Json(json!({"status": "error", "message": e.to_string()})),
    }
}

fn extract_yaml(body: &str) -> String {
    if let Ok(v) = serde_json::from_str::<YamlBody>(body) {
        if let Some(t) = v.yaml {
            return t;
        }
    }
    body.to_string()
}

pub(crate) async fn credentials_for_request(
    auth: &kis_auth::AuthManager,
    mode: kis_rest::Mode,
    access_token: Option<&str>,
) -> anyhow::Result<kis_rest::Credentials> {
    if let Some(token) = access_token.filter(|token| !token.trim().is_empty()) {
        let (app_key, app_sec) = auth
            .config()
            .creds_for(mode)
            .ok_or_else(|| anyhow::anyhow!("missing credentials for mode={:?}", mode))?;
        return Ok(kis_rest::Credentials {
            app_key,
            app_sec,
            access_token: token.to_string(),
        });
    }
    auth.credentials(mode, "execution").await
}

pub(crate) fn load_strategy_doc(
    state: &EngineState,
    id: &str,
) -> anyhow::Result<parser::KisStrategy> {
    for path in strategy_candidates(&state.data_root, id) {
        if let Ok(raw) = std::fs::read_to_string(&path) {
            return parser::parse_yaml_str(&raw).map_err(|e| anyhow::anyhow!(e.to_string()));
        }
    }
    anyhow::bail!("전략을 찾을 수 없습니다: {}", id)
}

pub(crate) fn load_symbol_name_map(data_root: &str) -> HashMap<String, String> {
    let path = PathBuf::from(data_root).join("shared/catalog/kr/symbols.json");
    let Ok(raw) = std::fs::read_to_string(path) else {
        return HashMap::new();
    };
    let Ok(symbols) = serde_json::from_str::<Vec<master::Symbol>>(&raw) else {
        return HashMap::new();
    };
    symbols
        .into_iter()
        .map(|symbol| (symbol.code, symbol.name))
        .collect()
}

#[cfg(test)]
mod strategy_preview_tests;
#[cfg(test)]
mod restore_r57_w1_preview_tests;

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn standard_health_payloads_preserve_the_legacy_service_shape() {
        for status in ["live", "ready", "healthy"] {
            let payload = health_payload(status).0;
            assert_eq!(payload["status"], status);
            assert_eq!(payload["service"], "core-engine-rust");
        }
    }

    fn preview_plan_with_triggers(triggers: &[&str]) -> graph_runtime::model::RuntimeGraphPlan {
        graph_runtime::model::RuntimeGraphPlan {
            entrypoints: triggers
                .iter()
                .enumerate()
                .map(
                    |(index, trigger)| graph_runtime::model::RuntimeGraphEntrypoint {
                        id: format!("trigger_{index}"),
                        trigger: (*trigger).to_string(),
                    },
                )
                .collect(),
            params: BTreeMap::new(),
            state_defaults: BTreeMap::new(),
            risk: graph_runtime::model::RuntimeRiskSettings::default(),
            position_sizing: None,
            nodes: HashMap::new(),
            incoming: HashMap::new(),
            outgoing: HashMap::new(),
        }
    }

    #[test]
    fn strategy_preview_blocks_live_only_triggers() {
        for trigger in ["quote_tick", "order_fill", "position_closed"] {
            let runtime =
                ResolvedExecuteRuntime::Graph(Box::new(preview_plan_with_triggers(&[trigger])));
            let reason = preview_unsupported_reason(&runtime)
                .unwrap_or_else(|| panic!("{trigger} must be rejected before candle fetch"));
            assert_eq!(
                reason,
                graph_runtime::model::LIVE_ONLY_SIMULATION_BLOCK_REASON
            );
        }

        let mixed = ResolvedExecuteRuntime::Graph(Box::new(preview_plan_with_triggers(&[
            "bar_close",
            "position_closed",
            "order_fill",
        ])));
        let reason = preview_unsupported_reason(&mixed).expect("mixed plan is live-only");
        assert_eq!(
            reason,
            graph_runtime::model::LIVE_ONLY_SIMULATION_BLOCK_REASON
        );

        let historical = ResolvedExecuteRuntime::Graph(Box::new(preview_plan_with_triggers(&[
            "bar_close",
            "session_open",
            "session_close",
        ])));
        assert!(preview_unsupported_reason(&historical).is_none());
        assert!(preview_unsupported_reason(&ResolvedExecuteRuntime::Legacy {
            buy: None,
            sell: None,
        })
        .is_none());
    }

    #[test]
    fn preview_guard_covers_builder_state_and_saved_strategy_shapes() {
        let builder_state = json!({
            "algorithm": {"graph": {
                "entryTrigger": "bar_close",
                "entrypoints": [
                    {"id": "on_bar", "trigger": "bar_close"},
                    {"id": "on_fill", "trigger": "order_fill"}
                ],
                "nodes": [
                    {"id": "on_bar", "kind": "trigger", "data": {"trigger": "bar_close"}},
                    {"id": "on_fill", "kind": "trigger", "data": {"trigger": "order_fill"}}
                ],
                "edges": []
            }}
        });
        let builder_plan =
            graph_runtime::model::build_plan_from_builder_state(&builder_state, &BTreeMap::new())
                .expect("builder state")
                .expect("builder graph");
        let builder_reason =
            preview_unsupported_reason(&ResolvedExecuteRuntime::Graph(Box::new(builder_plan)))
                .expect("mixed builder state must be rejected");
        assert_eq!(
            builder_reason,
            graph_runtime::model::LIVE_ONLY_SIMULATION_BLOCK_REASON
        );

        let saved_yaml = r#"
metadata:
  name: "Saved live strategy"
strategy:
  id: saved_live_strategy
  graph:
    entry_trigger: quote_tick
    nodes:
      - id: on_quote
        kind: trigger
        title: Quote
        data: { trigger: quote_tick }
    edges: []
"#;
        let saved = parser::parse_yaml_str(saved_yaml).expect("saved strategy yaml");
        let saved_plan = graph_runtime::model::build_plan_from_strategy(&saved, &BTreeMap::new())
            .expect("saved strategy")
            .expect("saved graph");
        let saved_reason =
            preview_unsupported_reason(&ResolvedExecuteRuntime::Graph(Box::new(saved_plan)))
                .expect("saved live strategy must be rejected");
        assert_eq!(
            saved_reason,
            graph_runtime::model::LIVE_ONLY_SIMULATION_BLOCK_REASON
        );
    }

    #[test]
    fn ws_stream_kind_parse_recognizes_known_kinds() {
        assert_eq!(
            ws_generated::WsStreamKind::parse("notice"),
            Some(ws_generated::WsStreamKind::Notice)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("trade"),
            Some(ws_generated::WsStreamKind::Trade)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("expected_trade"),
            Some(ws_generated::WsStreamKind::ExpectedTrade)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("program_trade"),
            Some(ws_generated::WsStreamKind::ProgramTrade)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("market_status"),
            Some(ws_generated::WsStreamKind::MarketStatus)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("member"),
            Some(ws_generated::WsStreamKind::Member)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("nav"),
            Some(ws_generated::WsStreamKind::Nav)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("asking"),
            Some(ws_generated::WsStreamKind::Asking)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("other"),
            Some(ws_generated::WsStreamKind::Other)
        );
    }

    #[test]
    fn ws_stream_kind_parse_is_case_insensitive() {
        assert_eq!(
            ws_generated::WsStreamKind::parse("ASKING"),
            Some(ws_generated::WsStreamKind::Asking)
        );
        assert_eq!(
            ws_generated::WsStreamKind::parse("Trade"),
            Some(ws_generated::WsStreamKind::Trade)
        );
        assert!(ws_generated::WsStreamKind::parse("unsupported").is_none());
    }

    #[test]
    fn ws_catalog_lookup_supports_key_slug_and_tr_ids() {
        let first = ws_generated::all_specs()
            .first()
            .expect("ws catalog should not be empty");

        assert!(ws_generated::find_by_identifier(first.key).is_some());
        assert!(ws_generated::find_by_identifier(first.slug).is_some());
        assert!(ws_generated::find_by_identifier(first.tr_id_real).is_some());
        assert!(ws_generated::find_by_identifier(first.tr_id_paper).is_some());

        let unknown = ws_generated::find_by_identifier("not-found");
        assert!(unknown.is_none());
    }

    #[test]
    fn ws_catalog_keys_are_unique() {
        let all = ws_generated::all_specs();
        let mut keys = std::collections::HashSet::new();

        for spec in all {
            assert!(keys.insert(spec.key), "duplicate catalog key: {}", spec.key);
        }

        assert!(!all.is_empty());
    }

    #[test]
    fn build_custom_strategy_artifact_generates_yaml_only() {
        let artifact = build_custom_strategy_artifact(
            "골든 크로스",
            "ma(5) crosses_above ma(20)",
            Some("ma(5) crosses_below ma(20)"),
        )
        .expect("artifact");
        assert_eq!(artifact.strategy_id, "custom_builder");
        assert!(artifact.yaml.contains("cross_above"));
        assert!(artifact.required_days >= 30);
    }

    #[test]
    fn strategy_candidates_supports_legacy_custom_prefix() {
        let candidates = strategy_candidates("/tmp/data", "custom:mean_reversion");
        let rendered = candidates
            .iter()
            .map(|path| path.display().to_string())
            .collect::<Vec<_>>();
        assert!(rendered
            .iter()
            .any(|path| path.contains("custom_mean_reversion.kis.yaml")));
    }

    #[test]
    fn ws_catalog_matches_registry_entries_and_counts() {
        let registry: Value =
            serde_json::from_str(include_str!("../../tr_registry.json")).expect("registry json");
        let entries = registry["entries"]
            .as_object()
            .expect("registry entries should be an object");
        let websocket_entries = entries
            .iter()
            .filter_map(|(key, entry)| {
                (entry["protocol"].as_str() == Some("websocket")).then_some((key.clone(), entry))
            })
            .collect::<std::collections::HashMap<_, _>>();

        assert_eq!(ws_generated::all_specs().len(), 60);
        assert_eq!(ws_generated::all_specs().len(), websocket_entries.len());

        let mut by_category = std::collections::HashMap::new();
        for spec in ws_generated::all_specs() {
            *by_category.entry(spec.category).or_insert(0usize) += 1;
            assert!(!spec.columns.is_empty(), "columns missing for {}", spec.key);
            assert!(
                !spec.title.trim().is_empty(),
                "title missing for {}",
                spec.key
            );
            assert!(
                !spec.tr_id_real.trim().is_empty(),
                "real tr_id missing for {}",
                spec.key
            );
            assert!(
                !spec.tr_id_paper.trim().is_empty(),
                "paper tr_id missing for {}",
                spec.key
            );

            let entry = websocket_entries
                .get(spec.key)
                .unwrap_or_else(|| panic!("missing registry entry for {}", spec.key));
            let columns = entry["columns"]
                .as_array()
                .expect("registry columns should be array")
                .iter()
                .map(|value| value.as_str().expect("column should be string"))
                .collect::<Vec<_>>();

            assert_eq!(entry["slug"].as_str(), Some(spec.slug), "slug mismatch");
            assert_eq!(
                entry["category"].as_str(),
                Some(spec.category),
                "category mismatch for {}",
                spec.key
            );
            assert_eq!(
                entry["title"].as_str(),
                Some(spec.title),
                "title mismatch for {}",
                spec.key
            );
            assert_eq!(
                entry["tr_id"]["real"].as_str(),
                Some(spec.tr_id_real),
                "real tr_id mismatch for {}",
                spec.key
            );
            assert_eq!(
                entry["tr_id"]["paper"].as_str(),
                Some(spec.tr_id_paper),
                "paper tr_id mismatch for {}",
                spec.key
            );
            assert_eq!(
                entry["stream_kind"].as_str(),
                Some(spec.stream_kind.as_str()),
                "stream kind mismatch for {}",
                spec.key
            );
            assert_eq!(
                columns,
                spec.columns.to_vec(),
                "column mismatch for {}",
                spec.key
            );
        }

        assert_eq!(by_category.get("domestic_stock"), Some(&25));
        assert_eq!(by_category.get("domestic_futureoption"), Some(&20));
        assert_eq!(by_category.get("overseas_stock"), Some(&4));
        assert_eq!(by_category.get("overseas_futureoption"), Some(&4));
        assert_eq!(by_category.get("domestic_bond"), Some(&3));
        assert_eq!(by_category.get("elw"), Some(&3));
        assert_eq!(by_category.get("etfetn"), Some(&1));
    }
}

#[cfg(test)]
mod wts_readiness_tests {
    use super::*;
    #[test]
    fn readiness_preserves_process_gate_and_does_not_wait_for_gateway_calendar() {
        let payload = json!({"status":"ready","calendar_reader":{"status":"healthy"}});
        assert_eq!(
            health_ready_response(payload.clone(), true).status(),
            axum::http::StatusCode::OK
        );
        assert_eq!(
            health_ready_response(payload, false).status(),
            axum::http::StatusCode::SERVICE_UNAVAILABLE
        );
        assert_eq!(
            health_ready_response(json!({"calendar_reader":{"status":"unavailable"}}), true)
                .status(),
            axum::http::StatusCode::OK
        );
    }
}
