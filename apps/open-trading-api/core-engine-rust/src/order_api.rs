//! Order HTTP handlers: execute / cancel / generic broker proxy.
//!
//! Extracted from `main.rs`. Credentials/account are resolved internally via
//! the shared `credentials_for_request` helper (kept in `main.rs`).

use std::sync::Arc;

use axum::{extract::State, Json};
use serde::Deserialize;
use serde_json::{json, Value};

use crate::n18_order_guard::{self as n18, Operation};
use crate::state::EngineState;
use crate::{credentials_for_request, default_mode, kis_rest};

#[derive(Deserialize)]
pub(crate) struct UiOrderRequest {
    #[serde(default, rename = "_watch_bot_order_input")]
    order_input: Option<crate::order_execution_window::roundtrip::Proof>,
    #[serde(default = "default_mode")]
    mode: String,
    #[serde(default)]
    access_token: Option<String>,
    #[serde(default, alias = "stock_code")]
    code: String,
    #[serde(default)]
    side: Option<String>,
    #[serde(default)]
    action: Option<String>,
    #[serde(default, alias = "quantity")]
    qty: u64,
    #[serde(default)]
    price: u64,
    #[serde(default = "default_dvsn")]
    ord_dvsn: String,
    #[serde(default)]
    order_type: Option<String>,
    #[serde(default)]
    intent: Option<String>,
    /// B2 — KIS 스톱지정가 조건가격. When >0 the order is submitted as a
    /// broker-resident stop (ord_dvsn forced to the configured stop division).
    #[serde(default, alias = "cndt_pric")]
    stop_price: u64,
    /// Override account if multi-account; otherwise resolved from config.
    #[serde(default)]
    account: Option<String>,
    #[serde(default)]
    product_code: Option<String>,
    /// 요청 거래소: "KRX"|"NXT"|"SOR" 또는 데스크 세션코드 "J"/"NX"/"UN". 미지정 시
    /// 세션 라우터가 시각에 맞춰 자동 선택(정규=KRX, KRX 마감·NXT 개장 시 NXT).
    #[serde(default, alias = "exchange", alias = "market")]
    venue: Option<String>,
}

fn default_dvsn() -> String {
    "00".to_string()
}

// N6 preview shares the existing KIS resolver without obtaining credentials or
// constructing a broker client. Routing policy itself remains unchanged.
pub(crate) async fn order_resolution(
    State(state): State<Arc<EngineState>>,
    Json(req): Json<UiOrderRequest>,
) -> Json<Value> {
    if let Err(e) = n18::check(Operation::New) {
        return Json(n18::error_json(&e));
    }
    if stop_conflicts_with_price_intent(req.stop_price, req.intent.as_deref()) {
        return Json(json!({
            "blocked": true,
            "block_reason": "broker_stop_price_conflicts_with_explicit_price_intent"
        }));
    }
    let now = chrono::Utc::now().timestamp();
    order_resolution_with_clock(&state.data_root, &req, now)
}

// Preview must consume the same calendar/session plan as execution. Missing or
// unverified calendar evidence blocks instead of falling back to an empty
// holiday set and a static clock schedule.
fn order_resolution_with_clock(root: &str, req: &UiOrderRequest, now: i64) -> Json<Value> {
    let plan = match live_order_plan(root, req, now) {
        Ok(plan) => plan,
        Err(reason) => return Json(json!({"blocked": true, "block_reason": reason})),
    };
    Json(
        json!({"resolved_venue":plan.excg_id,"resolved_order_type_code":plan.ord_dvsn,"resolved_order_type_label":format!("{} · {}",plan.session_label,if cndt_is_market(req) {"시장가"} else {"지정가"}),"normalized_price":if plan.zero_price || plan.ord_dvsn=="01" {0} else {req.price},"blocked":plan.blocked.is_some(),"block_reason":plan.blocked}),
    )
}

pub(crate) async fn order_execute(
    State(state): State<Arc<EngineState>>,
    Json(req): Json<UiOrderRequest>,
) -> Json<Value> {
    let window_root = state.data_root.clone();
    execute_with(
        state,
        req,
        || chrono::Utc::now().timestamp(),
        move |mode, creds, order, bounds| async move {
            let now = chrono::Utc::now();
            let window =
                kis_rest::order_execution_window(&window_root, &order, now)?;
            // Deadlines are judged at the moment of sending, not at admission.
            let window = match bounds {
                Some(bounds) => bounds.apply_execute(Some(window), now)?.unwrap_or(window),
                None => window,
            };
            kis_rest::submit_order_in_window(mode, &creds, &order, window).await
        },
    )
    .await
}

// The HTTP execute path and its mock sender exercise the same admission and payload.
async fn execute_with<F, Fut>(
    state: Arc<EngineState>,
    req: UiOrderRequest,
    now: impl Fn() -> i64,
    submit: F,
) -> Json<Value>
where
    F: FnOnce(
        kis_rest::Mode,
        kis_rest::Credentials,
        kis_rest::OrderRequest,
        Option<crate::order_execution_window::roundtrip::DomesticBounds>,
    ) -> Fut,
    Fut: std::future::Future<Output = anyhow::Result<Value>>,
{
    if !crate::live_orders::enabled() {
        return Json(crate::live_orders::error_json());
    }
    if let Err(e) = n18::check(Operation::New) {
        return Json(n18::error_json(&e));
    }
    if stop_conflicts_with_price_intent(req.stop_price, req.intent.as_deref()) {
        return Json(json!({
            "status": "error",
            "sent": false,
            "message": "스톱 조건가격과 주문 가격 조건을 함께 사용할 수 없습니다. 주문 조건을 확인해 주세요."
        }));
    }
    let Some(code) = crate::domestic_stock_code::normalize_order_code(&req.code) else {
        return Json(json!({"status":"error", "sent":false, "message":"종목코드를 확인해 주세요"}));
    };
    let Some(auth) = state.auth.as_ref() else {
        return Json(
            json!({"status": "error", "sent": false, "message": "한국투자증권 연결 정보가 없습니다. 계좌 설정을 확인해 주세요."}),
        );
    };
    let side = match parse_order_side(&req) {
        Some(side) => side,
        None => {
            return Json(
                json!({"status":"error","sent":false,"message":"매수 또는 매도를 선택해 주세요.","logs":[] }),
            )
        }
    };
    let mode = match kis_rest::Mode::from_str(&req.mode) {
        Ok(mode) => mode,
        Err(error) => {
            return Json(json!({"status": "error", "sent": false, "message": error.to_string()}))
        }
    };
    let creds = match credentials_for_request(auth, mode, req.access_token.as_deref()).await {
        Ok(c) => c,
        Err(e) => return Json(json!({"status": "error", "sent": false, "message": e.to_string()})),
    };
    let (cfg_account, cfg_prod) = auth.config().account_for(mode);
    let now_ts = now();
    let now_at = match chrono::DateTime::from_timestamp(now_ts, 0) {
        Some(now) => now,
        None => {
            return Json(json!({"status":"error","sent":false,"message":"주문 시각을 확인할 수 없습니다"}))
        }
    };
    let authenticated_input = match req
        .order_input
        .as_ref()
        .map(|proof| crate::order_execution_window::roundtrip::authenticate(proof, now_at))
        .transpose()
    {
        Ok(input) => input,
        Err(_) => {
            return Json(
                json!({"status":"error","code":"order_input_auth_failed","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"내부 주문 요청을 확인할 수 없습니다"}),
            )
        }
    };
    // 세션 라우팅: 진입 시각의 세션에 맞는 거래소(KRX/NXT/SOR)·주문구분을 고르고,
    // 그 시간에 수용되지 않는 주문은 차단해 브로커 튕김을 막는다(session.rs).
    let plan = match live_order_plan(&state.data_root, &req, now_ts) {
        Ok(plan) => plan,
        Err(reason) => {
            return Json(json!({"status":"error", "sent":false, "message":reason, "logs":[]}))
        }
    };
    if let Some(reason) = plan.blocked {
        return Json(json!({
            "status": "error",
            "sent": false,
            "message": format!("{reason} (세션: {})", plan.session_label),
            "session": plan.session_label,
            "logs": []
        }));
    }
    // B2: a non-zero stop_price makes this a broker-resident stop — force the
    // configured stop division and keep the limit price; otherwise use the
    // session-resolved division (정규 00/01 · 장전 05 · 장후 06 · 시간외단일가 07).
    let cndt_pric = (req.stop_price > 0).then_some(req.stop_price);
    let ord_dvsn = if cndt_pric.is_some() {
        kis_rest::kis_stop_ord_dvsn()
    } else {
        plan.ord_dvsn.clone()
    };
    // 시간외 종가(05/06)는 종가 체결이라 가격 0, 시장가(01)도 0.
    let price = if plan.zero_price || ord_dvsn == "01" {
        0
    } else {
        req.price
    };
    let order = kis_rest::OrderRequest {
        _mode: req.mode.clone(),
        account: req.account.unwrap_or_else(|| cfg_account.clone()),
        product_code: req.product_code.unwrap_or_else(|| cfg_prod.clone()),
        code,
        side,
        qty: req.qty,
        price,
        ord_dvsn,
        cndt_pric,
        excg_id: plan.excg_id.to_string(),
    };
    let signed_input = match authenticated_input.as_ref() {
        Some(input) => {
            let bounds = match input.bind_domestic_execute(&order, &cfg_account, &cfg_prod) {
                Ok(bounds) => bounds,
                Err(_) => {
                    return Json(
                        json!({"status":"error","code":"order_input_command_mismatch","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"내부 주문 요청을 확인할 수 없습니다"}),
                    )
                }
            };
            if let Err(e) = bounds.check_deadlines(now_at) {
                return Json(n18::error_json(&e));
            }
            Some(bounds)
        }
        None => None,
    };
    let response_venue = order.excg_id.clone();
    let response_dvsn = order.ord_dvsn.clone();
    match submit(mode, creds, order, signed_input).await {
        Ok(v) => {
            let order_id = v
                .get("output")
                .and_then(|o| o.get("ODNO"))
                .and_then(|v| v.as_str())
                .or_else(|| {
                    v.get("output")
                        .and_then(|o| o.get("odno"))
                        .and_then(|v| v.as_str())
                })
                .unwrap_or_default();
            Json(json!({
                "status": "success",
                "message": "주문이 접수되었습니다",
                "data": {
                    "order_id": order_id,
                    "status": "submitted",
                    "message": "주문이 접수되었습니다",
                    "excg_id": response_venue,
                    "ord_dvsn": response_dvsn
                },
                "logs": [],
                "kis": v
            }))
        }
        Err(e) if e.downcast_ref::<crate::order_response::ResponseError>().is_some() => Json(
            e.downcast_ref::<crate::order_response::ResponseError>()
                .unwrap()
                .json_with_evidence(std::path::Path::new(&state.data_root)),
        ),
        Err(e) if e.downcast_ref::<n18::Denial>().is_some() => Json(n18::error_json(&e)),
        Err(_) if authenticated_input.is_some() => Json(
            json!({"status":"error","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"주문 전송 결과를 확인할 수 없습니다. 주문 내역을 확인해 주세요."}),
        ),
        Err(e) => Json(json!({"status": "error", "message": e.to_string()})),
    }
}

pub(crate) struct DomesticCalendarAxes {
    pub(crate) krx_state: String,
    pub(crate) krx_phase: String,
    pub(crate) nxt_state: String,
    pub(crate) nxt_phase: String,
    pub(crate) krx_pre_offhours_active: bool,
    errors: std::collections::HashMap<&'static str, String>,
}

// Existing immutable order-calendar snapshot, independent of candle admission.
fn apply_boundary_windows(
    axis_phase: &mut String,
    krx_pre_offhours_active: &mut bool,
    axis: &str,
    boundaries: &crate::calendar_contract::BoundaryOverrides,
    seconds: i64,
) -> Result<(), String> {
    for w in &boundaries.windows {
        // Suppression is keyed by the declared window code. Skip before the
        // after_execution/after_order_entry rename below so a suppressed window cannot open.
        if boundaries.suppressed_windows.contains(&w.window_code) {
            continue;
        }
        let start = crate::calendar_contract::clock_seconds(&w.start).map_err(|e| e.to_string())?;
        let end = crate::calendar_contract::clock_seconds(&w.end).map_err(|e| e.to_string())?;
        if start <= seconds && seconds < end {
            if axis == "krx" {
                if w.window_code == "pre_offhours_close" {
                    *krx_pre_offhours_active = true;
                    // Never overwrite a primary auction/regular phase with pre_offhours_close.
                    if axis_phase == "closed" {
                        *axis_phase = "pre_offhours_close".to_string();
                    }
                } else if matches!(
                    w.window_code.as_str(),
                    "opening_auction"
                        | "regular"
                        | "closing_auction"
                        | "post_offhours_close"
                        | "post_offhours_single"
                        | "krx_aftermarket"
                ) {
                    *axis_phase = w.window_code.clone();
                }
            } else {
                match w.window_code.as_str() {
                    "pre" => *axis_phase = "pre".to_string(),
                    "main" => *axis_phase = "main".to_string(),
                    "after_order_entry" | "after_execution" => *axis_phase = "after".to_string(),
                    "restricted_order_entry" if axis_phase != "after" => {
                        *axis_phase = "restricted_order_entry".to_string();
                    }
                    // closing_price must never overwrite an already-open NXT after phase.
                    "closing_price" => {}
                    _ => {}
                }
            }
        }
    }
    Ok(())
}

pub(crate) fn project_domestic_calendar_axes(root: &str, now: i64) -> Result<DomesticCalendarAxes, String> {
    use crate::session::{krx_phase_code, nxt_phase_code, MarketSession};
    use chrono::Timelike;
    let snapshot =
        crate::wts_calendar::load(root).map_err(|_| "calendar_unverified".to_string())?;
    if !snapshot.is_current().unwrap_or(false) {
        return Err("calendar_unverified".to_string());
    }
    let local = chrono::DateTime::from_timestamp(now, 0)
        .ok_or("calendar_unverified")?
        .with_timezone(&chrono_tz::Asia::Seoul);
    let date = local.format("%Y%m%d").to_string();
    let iso_date = local.format("%Y-%m-%d").to_string();
    let seconds = local.num_seconds_from_midnight() as i32;
    let ordinary = MarketSession::from_seconds_on(seconds, true, &iso_date);

    let mut axes = DomesticCalendarAxes {
        krx_state: "Unknown".to_string(),
        krx_phase: "unknown".to_string(),
        nxt_state: "Unknown".to_string(),
        nxt_phase: "unknown".to_string(),
        krx_pre_offhours_active: false,
        errors: std::collections::HashMap::new(),
    };

    for axis in ["krx", "nxt"] {
        let entry = snapshot.entry("kr", axis, &date).and_then(|entry| {
            crate::wts_calendar::validate_live_entry(&snapshot.contract, &entry)?;
            if entry.state.is_open()
                && entry.boundary_overrides.is_none()
                && ((crate::wts_official_native::tagged(&entry)
                    && !crate::wts_official_native::ordinary(&entry))
                    || (axis == "krx"
                        && entry.state.is_confirmed()
                        && !crate::wts_calendar::ordinary_kr_schedule(&entry)
                        && !crate::wts_calendar::import::ordinary(&entry)))
            {
                anyhow::bail!("boundary_history_unverified");
            }
            Ok(entry)
        });
        let entry = match entry {
            Ok(e) => e,
            Err(e) => {
                axes.errors.insert(axis, e.to_string());
                continue;
            }
        };
        if !entry.state.is_open() {
            if axis == "krx" {
                axes.krx_state = "KnownClosed".to_string();
                axes.krx_phase = "closed".to_string();
            } else {
                axes.nxt_state = "KnownClosed".to_string();
                axes.nxt_phase = "closed".to_string();
            }
            continue;
        }
        if let Some(boundaries) = entry.boundary_overrides {
            let mut phase = "closed".to_string();
            let mut pre_active = false;
            if apply_boundary_windows(&mut phase, &mut pre_active, axis, &boundaries, seconds as i64)
                .is_err()
            {
                axes.errors
                    .insert(axis, "boundary_history_unverified".to_string());
                continue;
            }
            if axis == "krx" {
                axes.krx_state = "KnownOpen".to_string();
                axes.krx_phase = phase;
                axes.krx_pre_offhours_active = pre_active;
            } else {
                axes.nxt_state = "KnownOpen".to_string();
                axes.nxt_phase = phase;
            }
        } else if axis == "krx" {
            axes.krx_state = "KnownOpen".to_string();
            axes.krx_phase = krx_phase_code(ordinary.krx).to_string();
            axes.krx_pre_offhours_active =
                crate::order_routing_contract::krx_pre_offhours_active_for_ordinary(seconds);
        } else {
            axes.nxt_state = "KnownOpen".to_string();
            axes.nxt_phase = nxt_phase_code(ordinary.nxt).to_string();
        }
    }
    Ok(axes)
}

/// Calendar-backed domestic routing helper for watch-bot / live order callers.
pub(crate) fn resolve_domestic_live_routing(
    root: &str,
    broker: &str,
    now: i64,
    intent: &str,
    requested_venue: &str,
) -> Result<crate::order_routing_contract::DomesticRoutingOutput, String> {
    let axes = project_domestic_calendar_axes(root, now)?;
    let input = crate::order_routing_contract::DomesticRoutingInput {
        broker: broker.to_string(),
        krx_state: axes.krx_state,
        krx_phase: axes.krx_phase,
        nxt_state: axes.nxt_state,
        nxt_phase: axes.nxt_phase,
        krx_pre_offhours_active: axes.krx_pre_offhours_active,
        requested_venue: requested_venue.to_string(),
        intent: intent.to_string(),
    };
    Ok(crate::order_routing_contract::evaluate_domestic_routing(
        &input,
    ))
}

/// Calendar-backed orderbook axis selector for watch-bot live BUY pre-checks (M3/D2).
pub(crate) fn resolve_domestic_orderbook_axis(
    root: &str,
    broker: &str,
    now: i64,
) -> Result<(&'static str, &'static str), String> {
    let axes = project_domestic_calendar_axes(root, now)?;
    let input = crate::order_routing_contract::DomesticRoutingInput {
        broker: broker.to_string(),
        krx_state: axes.krx_state.clone(),
        krx_phase: axes.krx_phase.clone(),
        nxt_state: axes.nxt_state.clone(),
        nxt_phase: axes.nxt_phase.clone(),
        krx_pre_offhours_active: axes.krx_pre_offhours_active,
        requested_venue: String::new(),
        intent: "limit".to_string(),
    };
    let out = crate::order_routing_contract::evaluate_domestic_routing(&input);
    if !out.allowed {
        let reason = if out.block_reason_code == "calendar_unverified" {
            axes.errors
                .get("krx")
                .or_else(|| axes.errors.get("nxt"))
                .cloned()
                .unwrap_or(out.block_reason_code)
        } else {
            out.block_reason_code
        };
        return Err(reason);
    }
    match out.resolved_venue.as_str() {
        "KRX" => Ok(("J", "krx")),
        "NXT" => Ok(("NX", "nxt")),
        "SOR" => Ok(("UN", "unified")),
        _ if out.decision == "account_level" => {
            if axes.krx_state == "KnownOpen"
                && matches!(
                    axes.krx_phase.as_str(),
                    "opening_auction" | "regular" | "closing_auction"
                )
            {
                Ok(("J", "krx"))
            } else if axes.nxt_state == "KnownOpen"
                && matches!(axes.nxt_phase.as_str(), "pre" | "main" | "after")
            {
                Ok(("NX", "nxt"))
            } else {
                Err("session_closed".to_string())
            }
        }
        _ => Err("session_closed".to_string()),
    }
}

fn live_order_plan(
    root: &str,
    req: &UiOrderRequest,
    now: i64,
) -> Result<crate::session::KisOrderPlan, String> {
    use crate::session::Venue;
    let intent = order_price_intent(req).map_err(|e| e.to_string())?;
    let requested_owned = match req.venue.as_deref().map(str::trim) {
        None | Some("") => String::new(),
        Some(raw) => match Venue::parse(raw) {
            Some(v) => v.kis_excg_id().to_string(),
            None => raw.to_string(),
        },
    };
    let axes = project_domestic_calendar_axes(root, now)?;
    let plan = crate::session::resolve_kis_order_from_axes(
        &axes.krx_state,
        &axes.krx_phase,
        &axes.nxt_state,
        &axes.nxt_phase,
        axes.krx_pre_offhours_active,
        intent,
        &requested_owned,
    );
    if plan.blocked.as_deref() == Some("calendar_unverified") {
        let reason = match requested_owned.as_str() {
            "KRX" => axes.errors.get("krx"),
            "NXT" => axes.errors.get("nxt"),
            _ => axes.errors.get("krx").or_else(|| axes.errors.get("nxt")),
        }
        .cloned()
        .unwrap_or_else(|| "calendar_unverified".to_string());
        return Err(reason);
    }
    Ok(plan)
}

#[derive(Deserialize)]
pub(crate) struct UiCancelRequest {
    #[serde(default, rename = "_watch_bot_order_input")]
    order_input: Option<crate::order_execution_window::roundtrip::Proof>,
    #[serde(default, alias = "code")]
    stock_code: String,

    #[serde(default = "default_mode")]
    mode: String,
    #[serde(default)]
    access_token: Option<String>,
    #[serde(default)]
    krx_fwdg_ord_orgno: String,
    #[serde(default)]
    orgn_odno: String,
    #[serde(default, alias = "org_no")]
    org_no: String,
    #[serde(default, alias = "order_no")]
    order_no: String,
    /// None = 수동 요청에서 생략(원주문 확인값 우선), Some("") = 워치봇 자동 취소
    /// (원주문 주문구분 확인 필수), Some("00") = 명시 지정가.
    #[serde(default)]
    ord_dvsn: Option<String>,
    #[serde(default = "default_rvse")]
    rvse_cncl_dvsn_cd: String,
    #[serde(default, alias = "qty")]
    qty: u64,
    #[serde(default)]
    price: u64,
    #[serde(default)]
    account: Option<String>,
    #[serde(default)]
    product_code: Option<String>,
    // Hint only: picks one leg of a KIS SOR split order; never evidence by itself.
    #[serde(default)]
    venue: String,
    #[serde(default)]
    qty_all_ord_yn: String,
}

/// Resolve QTY_ALL_ORD_YN: empty keeps the legacy rule (qty 0 = all), explicit
/// "Y"/"N" is honoured, "N" without a quantity and unknown values fail closed.
fn resolve_qty_all_ord_yn(raw: &str, qty: u64) -> Result<String, &'static str> {
    match raw.trim().to_ascii_uppercase().as_str() {
        "" => Ok(if qty == 0 { "Y" } else { "N" }.to_string()),
        "Y" => Ok("Y".to_string()),
        "N" if qty > 0 => Ok("N".to_string()),
        _ => Err("전량 취소·정정 구분 값이 올바르지 않습니다"),
    }
}

fn default_rvse() -> String {
    "02".to_string()
} // 02 = 취소

/// 취소 주문구분 확정. 워치봇 자동 취소(`Some("")`)는 원주문 구분이 확인되어야
/// 하고, 명시 구분은 확인된 원주문 구분과 같아야 하며, 수동 생략(`None`)만
/// 원주문 구분이 없을 때 기존 기본값을 쓴다.
fn resolve_cancel_ord_dvsn(
    requested: Option<&str>,
    original: Option<String>,
) -> Result<String, &'static str> {
    let original = original.filter(|dvsn| !dvsn.trim().is_empty());
    match requested.map(str::trim) {
        Some("") => original.ok_or("원주문 주문구분 확인 실패"),
        Some(dvsn) => match original {
            Some(original) if original != dvsn => Err("원주문 주문구분 불일치"),
            _ => Ok(dvsn.to_string()),
        },
        None => Ok(original.unwrap_or_else(default_dvsn)),
    }
}

pub(crate) async fn order_cancel(
    State(state): State<Arc<EngineState>>,
    headers: axum::http::HeaderMap,
    raw: axum::body::Bytes,
) -> Json<Value> {
    order_cancel_with(
        state,
        headers,
        raw,
        chrono::Utc::now,
        move |mode, creds, body, window| async move {
            kis_rest::submit_raw_post_in_window(
                &creds,
                kis_rest::cancel_path(),
                kis_rest::cancel_tr_id(mode),
                &body,
                window,
            )
            .await
        },
    )
    .await
}

// Same injection pattern as execute_with: the sender and clock are explicit so
// boundary tests exercise the real parsing, original lookup and window checks.
async fn order_cancel_with<F, Fut>(
    state: Arc<EngineState>,
    headers: axum::http::HeaderMap,
    raw: axum::body::Bytes,
    clock: impl Fn() -> chrono::DateTime<chrono::Utc>,
    submit: F,
) -> Json<Value>
where
    F: FnOnce(kis_rest::Mode, kis_rest::Credentials, Value, Option<n18::ExecutionWindow>) -> Fut,
    Fut: std::future::Future<Output = anyhow::Result<Value>>,
{
    if !crate::live_orders::enabled() {
        return Json(crate::live_orders::error_json());
    }
    let req: UiCancelRequest = match n18::strict_json(&raw).and_then(|value| {
        let fields = value.as_object().ok_or_else(n18::invalid)?;
        if fields.iter().any(|(key, v)| {
            let signed = key == "_watch_bot_order_input";
            if signed {
                // The internal proof is the only object accepted at this boundary.
                return !v.is_object();
            }
            v.is_object()
                || v.is_array()
                || (key.eq_ignore_ascii_case("rvse_cncl_dvsn_cd") && key != "rvse_cncl_dvsn_cd")
                || (key.eq_ignore_ascii_case("_watch_bot_order_input")
                    && key != "_watch_bot_order_input")
        }) {
            return Err(n18::invalid());
        }
        Ok(serde_json::from_value(value)?)
    }) {
        Ok(req) => req,
        Err(e) => return Json(n18::error_json(&e)),
    };
    if let Err(e) = n18::cancel_operation(&req.rvse_cncl_dvsn_cd).and_then(n18::check) {
        return Json(n18::error_json(&e));
    }
    let Some(auth) = state.auth.as_ref() else {
        return Json(
            json!({"status": "error", "sent": false, "message": "한국투자증권 연결 정보가 없습니다. 계좌 설정을 확인해 주세요."}),
        );
    };
    let mode = match kis_rest::Mode::from_str(&req.mode) {
        Ok(mode) => mode,
        Err(error) => {
            return Json(json!({"status": "error", "sent": false, "message": error.to_string()}))
        }
    };
    let (cfg_account, cfg_prod) = auth.config().account_for(mode);
    // Pending lookup uses the configured account, so overrides cannot borrow its venue.
    if req.account.as_ref().is_some_and(|a| a != &cfg_account)
        || req.product_code.as_ref().is_some_and(|p| p != &cfg_prod)
    {
        return Json(json!({"status":"error", "sent": false, "message":"원주문 거래소 확인 실패"}));
    }
    let order_no = if req.orgn_odno.is_empty() {
        &req.order_no
    } else {
        &req.orgn_odno
    };
    let org_no = if req.krx_fwdg_ord_orgno.is_empty() {
        &req.org_no
    } else {
        &req.krx_fwdg_ord_orgno
    };
    let user_id = headers
        .get("x-user-id")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("default");
    let stock_code = if req.stock_code.is_empty() {
        String::new()
    } else if let Some(code) = crate::domestic_stock_code::normalize_order_code(&req.stock_code) {
        code
    } else {
        return Json(json!({"status":"error", "sent":false, "message":"원주문 종목코드 확인 실패"}));
    };
    let qty_all_ord_yn = match resolve_qty_all_ord_yn(&req.qty_all_ord_yn, req.qty) {
        Ok(v) => v,
        Err(message) => return Json(json!({"status":"error", "sent": false, "message":message})),
    };
    let now = clock();
    let authenticated_input = match req
        .order_input
        .as_ref()
        .map(|proof| crate::order_execution_window::roundtrip::authenticate(proof, now))
        .transpose()
    {
        Ok(input) => input,
        Err(_) => {
            return Json(
                json!({"status":"error","code":"order_input_auth_failed","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"내부 주문 요청을 확인할 수 없습니다"}),
            )
        }
    };
    // A signed registered-stop cancel carries the verified original venue and
    // division. The public request's venue is never evidence. Everything else
    // uses the original fill or the gateway's pending rows (and `req.venue`
    // only selects or confirms an existing broker leg).
    let signed_cancel = authenticated_input.as_ref().filter(|input| {
        matches!(input.reason(), "dependent_stop_cancel" | "orphan_cancel")
    });
    let (excg_id, original_ord_dvsn) = match signed_cancel {
        Some(input) => {
            let venue = match input.signed_venue() {
                Some(venue) => match kis_rest::verified_cancel_venue(venue) {
                    Ok(venue) => venue.to_string(),
                    Err(_) => {
                        return Json(
                            json!({"status":"error", "sent": false, "message":"원주문 거래소 확인 실패"}),
                        )
                    }
                },
                None => {
                    return Json(
                        json!({"status":"error", "sent": false, "message":"원주문 거래소 확인 실패"}),
                    )
                }
            };
            (
                venue,
                input
                    .signed_ord_dvsn()
                    .filter(|dvsn| !dvsn.trim().is_empty())
                    .map(str::to_string),
            )
        }
        None => {
            match state
                .watch_bot
                .kis_cancel_original(
                    &state,
                    user_id,
                    &cfg_account,
                    order_no,
                    org_no,
                    &stock_code,
                    &req.venue,
                )
                .await
            {
                Ok(original) => original,
                Err(message) => {
                    return Json(json!({"status":"error", "sent": false, "message":message}))
                }
            }
        }
    };
    let original_ord_dvsn = original_ord_dvsn.filter(|dvsn| !dvsn.trim().is_empty());
    let ord_dvsn = match resolve_cancel_ord_dvsn(req.ord_dvsn.as_deref(), original_ord_dvsn) {
        Ok(dvsn) => dvsn,
        Err(message) => {
            return Json(json!({"status":"error", "sent": false, "message":message}))
        }
    };
    let creds = match credentials_for_request(auth, mode, req.access_token.as_deref()).await {
        Ok(c) => c,
        Err(e) => return Json(json!({"status": "error", "sent": false, "message": e.to_string()})),
    };
    // OAuth and gateway lookups above can take time: judge deadlines now.
    let submit_now = clock();
    let cancel = kis_rest::CancelRequest {
        excg_id,
        _mode: req.mode.clone(),
        account: req.account.unwrap_or_else(|| cfg_account.clone()),
        product_code: req.product_code.unwrap_or_else(|| cfg_prod.clone()),
        krx_fwdg_ord_orgno: if req.krx_fwdg_ord_orgno.is_empty() {
            req.org_no
        } else {
            req.krx_fwdg_ord_orgno
        },
        orgn_odno: if req.orgn_odno.is_empty() {
            req.order_no.clone()
        } else {
            req.orgn_odno
        },
        ord_dvsn,
        rvse_cncl_dvsn_cd: req.rvse_cncl_dvsn_cd,
        qty_all_ord_yn,
        qty: req.qty,
        price: req.price,
    };
    if let Some(input) = authenticated_input.as_ref() {
        let bounds = match input.bind_domestic_cancel(&cancel, &cfg_account, &cfg_prod) {
            Ok(bounds) => bounds,
            Err(_) => {
                return Json(
                    json!({"status":"error","code":"order_input_command_mismatch","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"내부 주문 요청을 확인할 수 없습니다"}),
                )
            }
        };
        if bounds.reason() == "dependent_stop_cancel" {
            if let Err(e) = bounds.check_deadlines(submit_now) {
                return Json(n18::error_json(&e));
            }
        }
    }
    let body = match kis_rest::cancel_body(&cancel) {
        Ok(b) => b,
        Err(e) => return Json(n18::error_json(&e)),
    };
    let window = match crate::order_execution_window::resolve(
        &state.data_root,
        kis_rest::cancel_path(),
        kis_rest::cancel_tr_id(mode),
        &body,
        submit_now,
    ) {
        Ok(w) => w,
        Err(e) => return Json(n18::error_json(&e)),
    };
    match submit(mode, creds, body, window).await {
        Ok(v) => Json(json!({
            "status": "success",
            "success": true,
            "order_no": cancel.orgn_odno,
            "message": "주문이 취소되었습니다",
            "kis": v
        })),
        Err(e) if e.downcast_ref::<crate::order_response::ResponseError>().is_some() => Json(
            e.downcast_ref::<crate::order_response::ResponseError>()
                .unwrap()
                .json_with_evidence(std::path::Path::new(&state.data_root)),
        ),
        Err(e) if e.downcast_ref::<n18::Denial>().is_some() => Json(n18::error_json(&e)),
        Err(_) if authenticated_input.is_some() => Json(
            json!({"status":"error","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"주문 취소 전송 결과를 확인할 수 없습니다. 주문 내역을 확인해 주세요."}),
        ),
        Err(e) => Json(json!({"status": "error", "message": e.to_string()})),
    }
}

#[derive(Deserialize)]
pub(crate) struct GenericOrderProxyRequest {
    #[serde(default, rename = "_watch_bot_order_input")]
    order_input: Option<crate::order_execution_window::roundtrip::Proof>,
    #[serde(default = "default_mode")]
    mode: String,
    #[serde(default)]
    access_token: Option<String>,
    api_url: String,
    #[serde(default)]
    tr_id_real: String,
    // Registry/codegen compatibility metadata is intentionally retained even
    // though the runtime never selects it.
    #[serde(default, rename = "tr_id_paper")]
    _tr_id_paper: String,
    #[serde(default)]
    request: Option<Value>,
    #[serde(flatten)]
    extra: std::collections::BTreeMap<String, Value>,
}

pub(crate) async fn order_proxy(
    State(state): State<Arc<EngineState>>,
    raw: axum::body::Bytes,
) -> Json<Value> {
    order_proxy_with(
        state,
        raw,
        chrono::Utc::now,
        |_mode, creds, path, tr, body, window| async move {
            kis_rest::submit_raw_post_in_window(&creds, &path, &tr, &body, window)
                .await
        },
    )
    .await
}
// Same injection pattern as execute_with: production uses the order transport,
// while boundary tests can only choose an explicit loopback sender.
async fn order_proxy_with<F, Fut>(
    state: Arc<EngineState>,
    raw: axum::body::Bytes,
    now: impl Fn() -> chrono::DateTime<chrono::Utc>,
    submit: F,
) -> Json<Value>
where
    F: FnOnce(
        kis_rest::Mode,
        kis_rest::Credentials,
        String,
        String,
        Value,
        Option<n18::ExecutionWindow>,
    ) -> Fut,
    Fut: std::future::Future<Output = anyhow::Result<Value>>,
{
    if !crate::live_orders::enabled() {
        return Json(crate::live_orders::error_json());
    }
    let req: GenericOrderProxyRequest =
        match n18::strict_json(&raw).and_then(|v| Ok(serde_json::from_value(v)?)) {
            Ok(v) => v,
            Err(e) => return Json(n18::error_json(&e)),
        };
    let authenticated_input = match req
        .order_input
        .as_ref()
        .map(|p| crate::order_execution_window::roundtrip::authenticate(p, now()))
        .transpose()
    {
        Ok(v) => v,
        Err(_) => {
            return Json(
                json!({"status":"error","code":"order_input_auth_failed","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"내부 주문 요청을 확인할 수 없습니다"}),
            )
        }
    };
    let mut preflight = match req.request.as_ref() {
        Some(Value::Object(m)) => m.clone(),
        None => serde_json::Map::new(),
        _ => return Json(n18::error_json(&n18::invalid())),
    };
    for (key, value) in &req.extra {
        if preflight.keys().any(|k| k.eq_ignore_ascii_case(key)) {
            return Json(n18::error_json(&n18::invalid()));
        };
        preflight.insert(key.clone(), value.clone());
    }
    if let Err(e) = n18::classify(&req.api_url, &req.tr_id_real, &Value::Object(preflight))
        .and_then(|(domestic, op)| n18::policy().check(now(), domestic, op))
    {
        return Json(n18::error_json(&e));
    }
    let Some(auth) = state.auth.as_ref() else {
        return Json(
            json!({"status": "error", "sent": false, "message": "한국투자증권 연결 정보가 없습니다. 계좌 설정을 확인해 주세요."}),
        );
    };
    let mode = match kis_rest::Mode::from_str(&req.mode) {
        Ok(mode) => mode,
        Err(error) => {
            return Json(json!({"status": "error", "sent": false, "message": error.to_string()}))
        }
    };
    let creds = match credentials_for_request(auth, mode, req.access_token.as_deref()).await {
        Ok(c) => c,
        Err(e) => return Json(json!({"status": "error", "sent": false, "message": e.to_string()})),
    };
    let (cfg_account, cfg_prod) = auth.config().account_for(mode);

    let mut body = match req.request {
        Some(Value::Object(map)) => map,
        _ => serde_json::Map::new(),
    };
    for (key, value) in req.extra {
        if matches!(
            key.as_str(),
            "mode" | "access_token" | "api_url" | "tr_id_real" | "tr_id_paper"
        ) {
            continue;
        }
        body.insert(key, value);
    }
    if !body.contains_key("CANO") && !cfg_account.is_empty() {
        body.insert("CANO".to_string(), Value::String(cfg_account.clone()));
    }
    if !body.contains_key("ACNT_PRDT_CD") && !cfg_prod.is_empty() {
        body.insert("ACNT_PRDT_CD".to_string(), Value::String(cfg_prod.clone()));
    }

    let tr_id = req.tr_id_real;
    let body_value = Value::Object(body);
    let input_bounds = if let Some(input) = authenticated_input.as_ref() {
        let bounds = match input.bind(&req.api_url, &tr_id, &body_value, &cfg_account, &cfg_prod) {
            Ok(b) => b,
            Err(_) => {
                return Json(
                    json!({"status":"error","code":"order_input_command_mismatch","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"내부 주문 요청을 확인할 수 없습니다"}),
                )
            }
        };
        if let Err(e) = bounds.check_deadlines(now()) {
            return Json(n18::error_json(&e));
        }
        Some(bounds)
    } else {
        None
    };
    let window = match crate::order_execution_window::resolve(
        &state.data_root,
        &req.api_url,
        &tr_id,
        &body_value,
        now(),
    ) {
        Ok(w) => w,
        Err(e) => return Json(n18::error_json(&e)),
    };
    let window = if let Some(bounds) = input_bounds {
        match bounds.apply(window, now()) {
            Ok(w) => w,
            Err(e) => return Json(n18::error_json(&e)),
        }
    } else {
        window
    };
    match submit(mode, creds, req.api_url, tr_id.clone(), body_value, window).await {
        Ok(v) => Json(json!({
            "status": "success",
            "tr_id": tr_id,
            "data": v,
            "warnings": [],
            "kis_raw": v
        })),
        Err(e) if e.downcast_ref::<crate::order_response::ResponseError>().is_some() => Json(
            e.downcast_ref::<crate::order_response::ResponseError>()
                .unwrap()
                .json_with_evidence(std::path::Path::new(&state.data_root)),
        ),
        Err(e) if e.downcast_ref::<n18::Denial>().is_some() => Json(n18::error_json(&e)),
        Err(_) if authenticated_input.is_some() => Json(
            json!({"status":"error","sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate","message":"주문 전송 결과를 확인할 수 없습니다. 주문 내역을 확인해 주세요."}),
        ),
        Err(e) => Json(json!({
            "status": "error",
            "tr_id": tr_id,
            "sent":null,"outcome":"outcome_unknown","error_code":"result_indeterminate",
            "message": format!("{e:#}")
        })),
    }
}

fn parse_order_side(req: &UiOrderRequest) -> Option<kis_rest::Side> {
    match req
        .side
        .as_deref()
        .or(req.action.as_deref())
        .unwrap_or_default()
        .to_ascii_lowercase()
        .as_str()
    {
        "buy" => Some(kis_rest::Side::Buy),
        "sell" => Some(kis_rest::Side::Sell),
        _ => None,
    }
}

fn normalize_ord_dvsn(req: &UiOrderRequest) -> String {
    if req.ord_dvsn != default_dvsn() {
        return req.ord_dvsn.clone();
    }
    match req
        .order_type
        .as_deref()
        .unwrap_or_default()
        .trim()
        .to_ascii_lowercase()
        .as_str()
    {
        "market" => "01".to_string(),
        "limit" => "00".to_string(),
        _ => req.ord_dvsn.clone(),
    }
}

/// 요청이 시장가 의도인지(세션 라우터 입력). 스톱은 항상 지정가 성격이라 false.
fn cndt_is_market(req: &UiOrderRequest) -> bool {
    req.stop_price == 0 && normalize_ord_dvsn(req) == "01"
}

fn order_price_intent(req: &UiOrderRequest) -> Result<&str, &'static str> {
    if let Some(raw_type) = req.order_type.as_deref() {
        let normalized = raw_type.trim();
        if !normalized.eq_ignore_ascii_case("limit") && !normalized.eq_ignore_ascii_case("market") {
            return Err("invalid_order_type");
        }
    }
    let explicit = req.intent.as_deref().unwrap_or_default().trim();
    let is_market_order = req
        .order_type
        .as_deref()
        .is_some_and(|raw| raw.trim().eq_ignore_ascii_case("market"))
        || req.ord_dvsn.trim() == "01";
    let is_limit_only_price_intent = matches!(
        explicit,
        "limit"
            | "pre_offhours_close"
            | "limit_ioc"
            | "limit_fok"
            | "best_limit"
            | "best_limit_ioc"
            | "best_limit_fok"
            | "priority_limit"
            | "limit_gtp"
            | "best_limit_gtp"
            | "priority_limit_gtp"
    ) || explicit.ends_with("_gtp");
    if is_limit_only_price_intent {
        if is_market_order {
            return Err("invalid_order_intent");
        }
        return Ok(explicit);
    }
    if cndt_is_market(req) {
        Ok("market")
    } else {
        Ok("limit")
    }
}

fn stop_conflicts_with_price_intent(stop_price: u64, intent: Option<&str>) -> bool {
    stop_price > 0
        && matches!(
            intent.unwrap_or_default(),
            "pre_offhours_close"
                | "limit_ioc"
                | "limit_fok"
                | "best_limit"
                | "best_limit_ioc"
                | "best_limit_fok"
                | "priority_limit"
                | "limit_gtp"
                | "best_limit_gtp"
                | "priority_limit_gtp"
        )
}

#[cfg(test)]
mod n18_order_intent_tests {
    use super::stop_conflicts_with_price_intent;

    #[test]
    fn broker_stop_does_not_overwrite_n18_price_intent() {
        assert!(stop_conflicts_with_price_intent(10_000, Some("limit_ioc")));
        assert!(stop_conflicts_with_price_intent(10_000, Some("limit_gtp")));
        assert!(!stop_conflicts_with_price_intent(10_000, Some("limit")));
        assert!(!stop_conflicts_with_price_intent(0, Some("limit_gtp")));
    }
}

#[cfg(test)]
mod qty_all_ord_yn_tests {
    use super::resolve_qty_all_ord_yn;

    #[test]
    fn explicit_flag_is_honoured_and_invalid_combinations_fail_closed() {
        assert_eq!(resolve_qty_all_ord_yn("", 0).unwrap(), "Y");
        assert_eq!(resolve_qty_all_ord_yn("", 3).unwrap(), "N");
        assert_eq!(resolve_qty_all_ord_yn(" y ", 3).unwrap(), "Y");
        assert_eq!(resolve_qty_all_ord_yn("n", 3).unwrap(), "N");
        assert!(resolve_qty_all_ord_yn("N", 0).is_err());
        assert!(resolve_qty_all_ord_yn("X", 3).is_err());
    }
}

#[cfg(test)]
#[path = "order_api_tests.rs"]
mod tests;
