//! N9-13 wraps existing submission/cancellation futures for timing only.
//! Extra diagnostic broker calls were rejected.
//! N6: every LS slice/replacement resolves a nonempty venue, previews the exact
//! snapshot through gateway preparation and revision revalidation. UI consent never applies to automation.
//! Empty-string defaults and BUY-only best selection were rejected.
use std::collections::HashMap;

use chrono::{DateTime, NaiveDate, Utc};
use serde_json::Value;

use super::workspace::{
    infer_stock_exchange_name, normalize_mode_str, normalize_watch_stocks, sanitize_user_id,
};
use super::gateway_types::GatewayEntryConfirmation;
use super::{
    overseas_order_exchange, GatewayActiveVIResponse, GatewayBalanceSummary,
    GatewayBalanceSummaryResponse, GatewayBatchPrice, GatewayHolding, GatewayHoldingsResponse,
    GatewayOrderHistoryOrder, GatewayOrderHistoryResponse,
    GatewayOrderbook, GatewayOrderbooksResponse, GatewayPendingOrder, GatewayPendingResponse,
    GatewayRealtimeStatusResponse, LsFeedPricesResponse, WatchBotJobConfig, WatchBotMoney,
    WatchBotStock, WatchBotStockRuntime,
};

pub(super) const WATCH_BOT_PRICE_MAX_AGE_MILLIS: i64 = 10_000;


#[derive(Debug)]
pub(super) struct GatewayEntryHaltSnapshot {
    feed: GatewayRealtimeStatusResponse,
    vi: GatewayActiveVIResponse,
    final_feed: GatewayRealtimeStatusResponse,
}

impl GatewayEntryHaltSnapshot {
    pub(super) fn buy_block_reason(
        &self,
        config: &WatchBotJobConfig,
        code: &str,
        listing: &str,
        now: DateTime<Utc>,
    ) -> Option<&'static str> {
        use super::execution_quality::entry_halt_block_reason;

        let unavailable = || entry_halt_block_reason(false, true, false, false);
        let today = now.with_timezone(&chrono_tz::Asia::Seoul).format("%Y%m%d").to_string();
        let now_ms = now.timestamp_millis();
        let feed = &self.feed.entry_safety;
        let vi = &self.vi.entry_safety;
        let final_safety = &self.final_feed.entry_safety;
        if !self.feed.configured
            || !self.final_feed.configured
            || !matches!(listing, "kospi" | "kosdaq")
            || ![feed, vi, final_safety].into_iter().all(|safety| safety.is_fresh(now_ms))
        {
            return unavailable();
        }

        let Some((vi_axis, venues)) = entry_halt_route(config) else {
            return unavailable();
        };
        let vi_key = format!("{vi_axis}:{code}");
        let vi_confirmed = if vi_axis == "krx" {
            matches!(
                (feed.vi.get("krx"), vi.vi.get("krx"), vi.vi.get(&vi_key), final_safety.vi.get("krx")),
                (Some(feed_ack), Some(detail_ack), Some(candidate), Some(final_ack))
                    if matching_krx_vi_registration(
                        feed_ack, detail_ack, (feed.observed_at, vi.observed_at), (&today, now_ms),
                    ) && matching_krx_vi_registration(
                        detail_ack, final_ack, (vi.observed_at, final_safety.observed_at), (&today, now_ms),
                    ) && detail_ack.shares_live_socket(candidate, &today, now_ms)
                        && candidate.registration_revision == detail_ack.registration_revision
                        && candidate.confirmed_at(now_ms)
                        && candidate.last_confirmed_at >= detail_ack.registration_ack_at
            )
        } else {
            matching_entry_confirmation(
                feed.vi.get(&vi_key), vi.vi.get(&vi_key),
                (feed.observed_at, vi.observed_at), (&today, now_ms),
            ) && matching_entry_confirmation(
                vi.vi.get(&vi_key), final_safety.vi.get(&vi_key),
                (vi.observed_at, final_safety.observed_at), (&today, now_ms),
            )
        };
        if !vi_confirmed {
            return unavailable();
        }

        let vi_active = self.vi.active.iter().any(|row| {
            if !row.active || !row.code.trim().eq_ignore_ascii_case(code) || row.axis != vi_axis
                || (!row.business_date.is_empty() && row.business_date != today)
            {
                return false;
            }
            // Only a classified halt on the unused venue can be ignored for UN fixed.
            let vi_venue = match (vi_axis, row.kis_exch_cls_code.as_str()) {
                ("unified", "1") => "krx",
                ("unified", "2") => "nxt",
                _ => return true,
            };
            venues.contains(&vi_venue)
        });
        entry_halt_block_reason(false, true, true, vi_active)
    }
}

pub(super) fn entry_halt_route(config: &WatchBotJobConfig) -> Option<(&'static str, &'static [&'static str])> {
    let policy = &config.execution_policy;
    let session = config.market_session.as_deref().map(str::trim).map(str::to_ascii_uppercase);
    match session.as_deref() {
        Some("J") => Some(("krx", &["krx"])),
        Some("NX") => Some(("nxt", &["nxt"])),
        Some("UN") if policy.venue_routing.as_deref() == Some("fixed") => match policy.fixed_venue.as_deref() {
            Some("KRX") => Some(("unified", &["krx"])),
            Some("NXT") => Some(("unified", &["nxt"])),
            _ => None,
        },
        Some("UN") => Some(("unified", &["krx", "nxt"])),
        _ => None,
    }
}

// The last feed response carries the underlying VI registration as well.
// A change there retires the candidate snapshot from the earlier VI response.
fn matching_krx_vi_registration(
    left: &GatewayEntryConfirmation,
    right: &GatewayEntryConfirmation,
    observed: (i64, i64),
    (today, now_ms): (&str, i64),
) -> bool {
    left.shares_live_socket(right, today, now_ms)
        && left.krx_vi_registration_at(observed.0)
        && right.krx_vi_registration_at(observed.1)
        && left.registration_revision == right.registration_revision
        && left.registration_ack_at == right.registration_ack_at
}

fn matching_entry_confirmation(
    feed: Option<&GatewayEntryConfirmation>,
    detail: Option<&GatewayEntryConfirmation>,
    observed: (i64, i64),
    (today, now_ms): (&str, i64),
) -> bool {
    match (feed, detail) {
        (Some(feed), Some(detail)) => {
            feed.shares_live_socket(detail, today, now_ms)
                && feed.confirmed_at(observed.0)
                && detail.confirmed_at(observed.1)
                && feed.registration_revision == detail.registration_revision
                && detail.registration_revision > 0
                && feed.last_confirmed_at == detail.last_confirmed_at
        }
        _ => false,
    }
}

/// A0 details are independent of the entry-halt Redis liveness read. The
/// gateway owns bounded 20-selector batches; no broker route is involved.
pub(super) async fn fetch_gateway_observations(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    market: &str,
    codes: &[String],
) -> Result<Value, String> {
    let mut url = reqwest::Url::parse(&format!(
        "{}/api/markets/realtime/status",
        gateway_base.trim_end_matches('/')
    ))
    .map_err(|error| error.to_string())?;
    url.query_pairs_mut()
        .append_pair("observations", "1")
        .append_pair("market", market)
        .append_pair("codes", &codes.join(","));
    gateway_get_json(
        client,
        url.to_string(),
        user_id,
        mode,
        "관측 정보",
    )
    .await
}

/// Shared GET scaffold for gateway JSON reads. Every read-path call sends the same
/// header pair (`X-User-Id` sanitized, `X-Trade-Mode` normalized), reports errors as
/// `"{error_label} 조회 실패"` (raw cause logged), and parses the success payload with
/// `serde_json` — only the URL and the error label differ per call site.
async fn gateway_get_json<T: serde::de::DeserializeOwned>(
    client: &reqwest::Client,
    url: String,
    user_id: &str,
    mode: &str,
    error_label: &str,
) -> Result<T, String> {
    let parsed_url = reqwest::Url::parse(&url).ok();
    let account_read = parsed_url
        .as_ref()
        .is_some_and(|url| url.path().starts_with("/api/domestic-stock/account/")
            || url.path().starts_with("/api/overseas-stock/account/")
            || matches!(url.path(), "/api/domestic-stock/order/pending" | "/api/domestic-stock/order/history"));
    let failed = |detail: String| {
        tracing::warn!(label = error_label, %detail, "watch-bot gateway read failed");
        format!("{error_label} 조회 실패")
    };
    let mut request = client
        .get(url)
        .header("X-User-Id", sanitize_user_id(user_id))
        .header("X-Trade-Mode", normalize_mode_str(mode));
    if parsed_url.as_ref().is_some_and(|url| url.path().starts_with("/api/markets/realtime/")) {
        request = request.header("X-MTD-Internal-Caller", "watch-bot");
    }
    let response = request
        .send()
        .await
        .map_err(|err| failed(err.to_string()))?;
    let status = response.status();
    let payload = response.text().await.map_err(|err| failed(err.to_string()))?;
    if !status.is_success() {
        return Err(failed(format!("{status}: {payload}")));
    }
    let value: Value = serde_json::from_str(&payload).map_err(|err| failed(err.to_string()))?;
    if account_read {
        ensure_current_gateway_response(&value)?;
    }
    serde_json::from_value(value).map_err(|err| failed(err.to_string()))
}


fn ensure_current_gateway_response(value: &Value) -> Result<(), String> {
    for scope in [Some(value), value.get("data")].into_iter().flatten() {
        if scope.get("stale").and_then(Value::as_bool) == Some(true)
            || scope.get("partial").and_then(Value::as_bool) == Some(true)
            || scope
                .get("status")
                .and_then(Value::as_str)
                .is_some_and(|status| matches!(status, "error" | "partial" | "unavailable"))
        {
            return Err("조회 미확인".into());
        }
    }
    Ok(())
}

/// Open the Redis-backed LS tick stream. Domestic callers pass the exact
/// J/NX/UN axis as `market`; US callers omit the venue filter and validate the
/// self-describing `session_code` on every frame.
pub(super) async fn connect_gateway_tick_stream(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    stock_codes: &[String],
    market: Option<&str>,
    continuity: bool,
) -> Result<reqwest::Response, String> {
    if stock_codes.is_empty() {
        return Err("watch-bot tick stream requires at least one stock code".to_string());
    }
    let base = gateway_base.trim_end_matches('/');
    let mut url = reqwest::Url::parse(&format!("{base}/api/markets/realtime/stream"))
        .map_err(|err| format!("gateway tick stream URL is invalid: {err}"))?;
    {
        let mut query = url.query_pairs_mut();
        query.append_pair("codes", &stock_codes.join(","));
        if let Some(market) = market.map(str::trim).filter(|value| !value.is_empty()) {
            query.append_pair("market", market);
        }
        if continuity {
            query.append_pair("continuity", "1");
        }
    }
    let response = client
        .get(url)
        .header("X-User-Id", sanitize_user_id(user_id))
        .header("X-Trade-Mode", normalize_mode_str(mode))
        .header("X-MTD-Internal-Caller", "watch-bot")
        .send()
        .await
        .map_err(|err| format!("gateway tick stream connect failed: {err}"))?;
    if !response.status().is_success() {
        let status = response.status();
        let payload = response.text().await.unwrap_or_default();
        return Err(format!("gateway tick stream failed ({status}): {payload}"));
    }
    Ok(response)
}

/// Read scoped VI between feed status reads to fence registration changes.
pub(super) async fn fetch_gateway_entry_halts(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    config: &WatchBotJobConfig,
    code: &str,
) -> Result<Option<GatewayEntryHaltSnapshot>, String> {
    let (axis, venues) = entry_halt_route(config)
        .ok_or_else(|| "VI 조회 시장 경로 미확인".to_string())?;
    let base = gateway_base.trim_end_matches('/');
    let mut vi_url = reqwest::Url::parse(&format!("{base}/api/markets/realtime/vi"))
        .map_err(|error| error.to_string())?;
    vi_url.query_pairs_mut()
        .append_pair("axis", axis)
        .append_pair("venues", &venues.join(","))
        .append_pair("codes", code);
    let feed: GatewayRealtimeStatusResponse = gateway_get_json(
        client,
        format!("{base}/api/markets/realtime/status"),
        user_id,
        "prod",
        "실시간 시세 상태",
    )
    .await?;
    let vi: GatewayActiveVIResponse = gateway_get_json(
        client,
        vi_url.to_string(),
        user_id,
        "prod",
        "VI 발동 현황",
    )
    .await?;
    let final_feed: GatewayRealtimeStatusResponse = gateway_get_json(
        client,
        format!("{base}/api/markets/realtime/status"),
        user_id,
        "prod",
        "실시간 VI 등록 상태",
    )
    .await?;

    Ok(Some(GatewayEntryHaltSnapshot { feed, vi, final_feed }))
}

pub(super) async fn fetch_gateway_holdings(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    execution_provider: &str,
    execution_profile: &str,
) -> Result<Vec<GatewayHolding>, String> {
    let url = format!(
        "{}/api/domestic-stock/account/holdings?mode={}&execution_provider={}&execution_profile={}",
        gateway_base.trim_end_matches('/'),
        normalize_mode_str(mode),
        execution_provider,
        execution_profile,
    );
    let parsed: GatewayHoldingsResponse =
        gateway_get_json(client, url, user_id, mode, "보유 종목").await?;
    Ok(parsed.data)
}

pub(super) async fn fetch_gateway_balance_summary(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    execution_provider: &str,
    execution_profile: &str,
) -> Result<Option<GatewayBalanceSummary>, String> {
    let url = format!(
        "{}/api/domestic-stock/account/balance?mode={}&execution_provider={}&execution_profile={}",
        gateway_base.trim_end_matches('/'),
        normalize_mode_str(mode),
        execution_provider,
        execution_profile,
    );
    let parsed: GatewayBalanceSummaryResponse =
        match gateway_get_json(client, url, user_id, mode, "계좌 잔고").await {
            Ok(parsed) => parsed,
            Err(_) => return Ok(None),
        };
    Ok(parsed.data.confirmed_domestic(execution_provider))
}

/// AU-W-COST-F1: the executing broker's order cost schedule for these symbols
/// (account settings > observed rate > official default, applied by the gateway).
#[allow(clippy::too_many_arguments)]
pub(super) async fn fetch_gateway_order_schedule(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    broker: &str,
    market: &str,
    symbols: &[String],
    basis_dates: &[String],
    trade_dates: &[String],
) -> Result<super::cost_schedule::OrderScheduleResponse, String> {
    let mut merged: Option<super::cost_schedule::OrderScheduleResponse> = None;
    let trade_dates_query = if trade_dates.is_empty() {
        String::new()
    } else {
        format!("&trade_dates={}", trade_dates.join(","))
    };
    for chunk in symbols.chunks(200) {
        let url = format!(
            "{}/api/portfolio/pricing/order-schedule?broker={}&market={}&symbols={}&basis_dates={}{}",
            gateway_base.trim_end_matches('/'),
            broker,
            market,
            chunk.join(","),
            basis_dates.join(","),
            trade_dates_query,
        );
        let parsed: super::cost_schedule::OrderScheduleResponse =
            gateway_get_json(client, url, user_id, mode, "체결 비용표").await?;
        match merged.as_mut() {
            Some(all) => all.extend(parsed),
            None => merged = Some(parsed),
        }
    }
    merged.ok_or_else(|| "체결 비용표 조회 대상 없음".to_string())
}

pub(super) async fn fetch_gateway_pending(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    execution_provider: &str,
    execution_profile: &str,
) -> Result<Vec<GatewayPendingOrder>, String> {
    let url = format!(
        "{}/api/domestic-stock/order/pending?mode={}&execution_provider={}&execution_profile={}",
        gateway_base.trim_end_matches('/'),
        normalize_mode_str(mode),
        execution_provider,
        execution_profile,
    );
    let parsed: GatewayPendingResponse =
        gateway_get_json(client, url, user_id, mode, "미체결 주문").await?;
    Ok(parsed.data.orders)
}

pub(super) async fn fetch_gateway_order_history(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    execution_provider: &str,
    execution_profile: &str,
    start_date: &str,
    end_date: &str,
) -> Result<Vec<GatewayOrderHistoryOrder>, String> {
    let url = format!(
        "{}/api/domestic-stock/order/history?mode={}&execution_provider={}&execution_profile={}&date_from={}&date_to={}",
        gateway_base.trim_end_matches('/'),
        normalize_mode_str(mode),
        execution_provider,
        execution_profile,
        start_date,
        end_date,
    );
    let parsed: GatewayOrderHistoryResponse =
        gateway_get_json(client, url, user_id, mode, "주문 내역").await?;
    if parsed.stale || parsed.data.stale { return Err("주문 내역 미확인".into()); }
    Ok(parsed.data.orders)
}

fn loose_f64(value: Option<&Value>) -> f64 {
    value
        .and_then(|value| match value {
            Value::Number(number) => number.as_f64(),
            Value::String(text) => text.replace(',', "").trim().parse::<f64>().ok(),
            _ => None,
        })
        .filter(|value| value.is_finite())
        .unwrap_or_default()
}

/// Overseas sellable quantity. A blank or unreadable value is unknown (None):
/// the sell ceiling then uses the held quantity and the broker has the final
/// word. It is never confirmed as 0, which would stop SELL and stops.
pub(super) fn overseas_available_quantity(row: &Value) -> Option<u64> {
    optional_f64(row.get("ord_psbl_qty"))
        .filter(|quantity| *quantity >= 0.0)
        .map(|quantity| quantity.trunc() as u64)
}

/// An overseas order quantity; blank or unreadable is unknown (None), never 0.
fn optional_quantity(value: Option<&Value>) -> Option<u64> {
    optional_f64(value).filter(|quantity| *quantity >= 0.0).map(|quantity| quantity.trunc() as u64)
}

/// A missing, blank or non-numeric broker amount stays None (SW-INT2-F2).
fn optional_f64(value: Option<&Value>) -> Option<f64> {
    value
        .and_then(|value| match value {
            Value::Number(number) => number.as_f64(),
            Value::String(text) => text.replace(',', "").trim().parse::<f64>().ok(),
            _ => None,
        })
        .filter(|value| value.is_finite())
}

fn loose_u64(value: Option<&Value>) -> u64 {
    loose_f64(value).round().max(0.0) as u64
}

fn loose_string(value: Option<&Value>) -> String {
    value
        .and_then(|value| match value {
            Value::String(text) => Some(text.trim().to_string()),
            Value::Number(number) => Some(number.to_string()),
            _ => None,
        })
        .unwrap_or_default()
}

fn overseas_rows<'a>(doc: &'a Value, key: &str) -> Result<&'a [Value], String> {
    doc.get(key).and_then(Value::as_array).map(Vec::as_slice)
        .ok_or_else(|| "조회 미확인".into())
}

fn ensure_overseas_success(doc: &Value, label: &str) -> Result<(), String> {
    let code = loose_string(doc.get("rt_cd"));
    if code.is_empty() || code == "0" {
        return Ok(());
    }
    tracing::warn!(label, rt_cd = %code, msg1 = %loose_string(doc.get("msg1")), "watch-bot overseas read rejected");
    Err(format!("{label} 조회 실패"))
}

fn overseas_session_now(require_open: bool) -> Result<&'static str, String> {
    overseas_session_at(Utc::now(), require_open)
}

/// 시장 세션과 별개로 브로커 주문창을 확인한다. 키움은 ET 20:00~20:30 정산
/// 공백에 주문을 접수하지 않는다(공지 seqid=70). 미등록 브로커는 fail-closed.
fn overseas_broker_window_gate(provider: &str, at: DateTime<Utc>) -> Result<(), String> {
    if crate::us_session::broker_order_window_at(provider, at.timestamp()).open {
        Ok(())
    } else {
        Err("브로커 주문 접수 시간이 아닙니다".into())
    }
}

fn overseas_session_at(at: DateTime<Utc>, require_open: bool) -> Result<&'static str, String> {
    let session = crate::us_session::at(at.timestamp());
    if require_open && !session.open {
        return Err(format!(
            "미국 시장 세션이 닫혀 있습니다(ET {} {}).",
            session.et_date, session.et_time
        ));
    }
    Ok(match session.code {
        crate::us_session::DAYTIME => "daytime",
        crate::us_session::PREMARKET => "pre",
        crate::us_session::AFTER => "after",
        _ => "regular",
    })
}

/// 달력 기반 미장 활성 세션 판정. 정적 `us_session::at`은 조기 폐장을 모르므로
/// 주문 라벨과 실행 창 종류를 정할 때는 반드시 이 함수를 쓴다. 달력 부재·휴장·
/// 창 밖·검증 실패·스냅샷 변경은 모두 Err 로 fail-closed 한다.
pub(super) fn overseas_live_session_at(
    data_root: &str,
    at: DateTime<Utc>,
) -> Result<&'static str, String> {
    let snapshot = crate::wts_calendar::load(data_root)
        .map_err(|_| "미국 달력 스냅샷을 확인할 수 없습니다".to_string())?;
    let candidate = crate::us_session::at(at.timestamp()).trading_date;
    let date = NaiveDate::parse_from_str(&candidate, "%Y-%m-%d")
        .map_err(|_| "미국 거래일을 확인할 수 없습니다".to_string())?;
    let entry = snapshot
        .entry("us", "regular", &date.format("%Y%m%d").to_string())
        .map_err(|_| "미국 달력에 거래일 항목이 없습니다".to_string())?;
    crate::wts_calendar::validate_live_entry(&snapshot.contract, &entry)
        .map_err(|_| "미국 달력 항목을 검증할 수 없습니다".to_string())?;
    if !entry.state.is_open() {
        return Err("미국 시장 휴장일입니다".to_string());
    }
    let windows = crate::session_authority::windows(&snapshot.contract, &entry, date)
        .map_err(|_| "미국 세션 창을 확인할 수 없습니다".to_string())?;
    let active = windows
        .iter()
        .find(|window| window.start <= at.timestamp() && at.timestamp() < window.end)
        .ok_or_else(|| "미국 세션 창 밖입니다".to_string())?;
    if !snapshot.is_current().unwrap_or(false) {
        return Err("미국 달력이 변경되었습니다".to_string());
    }
    match active.code.as_str() {
        "daytime" => Ok("daytime"),
        "premarket" => Ok("pre"),
        "regular" => Ok("regular"),
        "after" => Ok("after"),
        _ => Err("미국 세션 라벨을 확인할 수 없습니다".to_string()),
    }
}

/// 실주문 게이트: 달력상 활성 미장 세션과 브로커 주문창을 둘 다 통과해야 한다.
/// dry_run 경로는 이 함수 자체를 호출하지 않는다(2026-11-09 달력 비침해).
pub(super) fn overseas_live_order_gate(
    data_root: &str,
    provider: &str,
    at: DateTime<Utc>,
) -> Result<&'static str, String> {
    let session = overseas_live_session_at(data_root, at)?;
    if !crate::us_session::broker_order_window_at(provider, at.timestamp()).open {
        return Err("브로커 주문 접수 시간이 아닙니다".to_string());
    }
    Ok(session)
}

fn unique_overseas_exchanges(stocks: &[WatchBotStock], provider: &str) -> Result<Vec<String>, String> {
    let mut out = Vec::new();
    for stock in stocks {
        let exchange = overseas_order_exchange(stock)?.to_string();
        if !out.contains(&exchange) {
            out.push(exchange);
        }
    }
    // Kiwoom uses stex_tp="" for account queries and returns all venues.
    if provider.eq_ignore_ascii_case("kiwoom") { out.truncate(1); }
    Ok(out)
}

#[allow(clippy::too_many_arguments)]
pub(super) async fn fetch_gateway_overseas_order_history(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    execution_provider: &str,
    execution_profile: &str,
    stocks: &[WatchBotStock],
    start_date: &str,
    end_date: &str,
    money: WatchBotMoney,
) -> Result<Vec<GatewayOrderHistoryOrder>, String> {
    let session = overseas_session_now(false)?;
    let exchanges = unique_overseas_exchanges(stocks, execution_provider)?;
    let mut history_by_order = HashMap::<(String, String, String), GatewayOrderHistoryOrder>::new();
    for exchange in exchanges {
        let url = format!(
            "{}/api/overseas-stock/account/inquire-ccnl?mode={}&execution_provider={}&execution_profile={}&session={}&PDNO=&ORD_STRT_DT={}&ORD_END_DT={}&SLL_BUY_DVSN=00&CCLD_NCCS_DVSN=00&OVRS_EXCG_CD={}&SORT_SQN=DS&ORD_DT=&ORD_GNO_BRNO=&ODNO=",
            gateway_base.trim_end_matches('/'),
            normalize_mode_str(mode),
            execution_provider,
            execution_profile,
            session,
            start_date,
            end_date,
            exchange,
        );
        let history: Value =
            gateway_get_json(client, url, user_id, mode, "해외 주문 내역").await?;
        ensure_overseas_success(&history, "해외 주문 내역")?;
        for row in overseas_rows(&history, "output")? {
            let order_no = loose_string(row.get("odno"));
            let code = loose_string(row.get("pdno")).to_ascii_uppercase();
            if order_no.is_empty() || code.is_empty() {
                continue;
            }
            let status = loose_string(row.get("prcs_stat_name"));
            let Some(key) = super::reconcile::order_identity(&loose_string(row.get("ord_dt")), &order_no, &code) else { continue; };
            let (Some(order_qty), Some(filled_qty), Some(unfilled_qty)) = (
                optional_quantity(row.get("ft_ord_qty")),
                optional_quantity(row.get("ft_ccld_qty")),
                optional_quantity(row.get("nccs_qty")),
            ) else {
                return Err("해외 주문 내역 수량 미확인".to_string());
            };
            history_by_order.insert(
                key,
                GatewayOrderHistoryOrder {
                    order_no,
                    stock_code: code,
                    stock_name: loose_string(row.get("prdt_name")),
                    order_type: loose_string(row.get("sll_buy_dvsn_cd")),
                    order_qty,
                    order_price: money.to_ledger(loose_f64(row.get("ft_ord_unpr3"))),
                    avg_price: money.to_ledger(loose_f64(row.get("ft_ccld_unpr3"))),
                    total_filled_amount: money.to_ledger(loose_f64(row.get("ft_ccld_amt3"))),
                    filled_qty,
                    unfilled_qty,
                    order_date: loose_string(row.get("ord_dt")),
                    cancelled: status.contains("취소")
                        || status.to_ascii_lowercase().contains("cancel"),
                    status,
                    // Overseas history has no settled cost field: estimate kept.
                    fee_amount: None,
                    tax_amount: None,
                },
            );
        }
    }
    Ok(history_by_order.into_values().collect())
}

/// Read the overseas account through the same normalized gateway contracts used
/// by the US desk. All decimal amounts are converted once into this job's USD
/// fixed-point ledger; quantities remain whole shares.
#[allow(clippy::too_many_arguments)]
pub(super) async fn fetch_gateway_overseas_account(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    execution_provider: &str,
    execution_profile: &str,
    stocks: &[WatchBotStock],
    prices: &HashMap<String, GatewayBatchPrice>,
    start_date: &str,
    end_date: &str,
    money: WatchBotMoney,
) -> Result<
    (
        Vec<GatewayHolding>,
        Option<GatewayBalanceSummary>,
        Vec<GatewayPendingOrder>,
        Vec<GatewayOrderHistoryOrder>,
    ),
    String,
> {
    let session = overseas_session_now(false)?;
    let exchanges = unique_overseas_exchanges(stocks, execution_provider)?;
    let mut holdings_by_code = HashMap::<String, GatewayHolding>::new();
    let mut pending_by_order = HashMap::<(String, String, String), GatewayPendingOrder>::new();
    let mut history_by_order = HashMap::<(String, String, String), GatewayOrderHistoryOrder>::new();
    let mut quantities_unknown = false;

    for exchange in &exchanges {
        let common = format!(
            "mode={}&execution_provider={}&execution_profile={}&session={}",
            normalize_mode_str(mode),
            execution_provider,
            execution_profile,
            session
        );
        let balance_url = format!(
            "{}/api/overseas-stock/account/inquire-balance?{}&OVRS_EXCG_CD={}&TR_CRCY_CD=USD",
            gateway_base.trim_end_matches('/'),
            common,
            exchange
        );
        let balance: Value =
            gateway_get_json(client, balance_url, user_id, mode, "해외 보유 종목").await?;
        ensure_overseas_success(&balance, "해외 보유 종목")?;
        for row in overseas_rows(&balance, "output1")? {
            let code = loose_string(row.get("ovrs_pdno")).to_ascii_uppercase();
            if code.is_empty() {
                continue;
            }
            let quantity = row.get("ovrs_cblc_qty").filter(|v| v.is_number() || v.as_str().is_some_and(|s| s.replace(',', "").parse::<f64>().is_ok()))
                .ok_or("보유 수량 미확인")?;
            let quantity = loose_u64(Some(quantity));
            let available_quantity = overseas_available_quantity(row);
            let avg = optional_f64(row.get("pchs_avg_pric"));
            let current = optional_f64(row.get("now_pric2"));
            let eval = optional_f64(row.get("ovrs_stck_evlu_amt"));
            holdings_by_code.insert(
                code.clone(),
                GatewayHolding {
                    stock_code: code,
                    stock_name: String::new(),
                    quantity,
                    available_quantity,
                    avg_price: avg.map(|value| money.to_ledger(value)),
                    current_price: current.map(|value| money.to_ledger(value)),
                    eval_amount: eval.map(|value| money.to_ledger(value)),
                },
            );
        }

        let pending_url = format!(
            "{}/api/overseas-stock/account/inquire-nccs?{}&OVRS_EXCG_CD={}&SORT_SQN=DS",
            gateway_base.trim_end_matches('/'),
            common,
            exchange
        );
        let pending: Value =
            gateway_get_json(client, pending_url, user_id, mode, "해외 미체결 주문").await?;
        ensure_overseas_success(&pending, "해외 미체결 주문")?;
        for row in overseas_rows(&pending, "output")? {
            let code = loose_string(row.get("pdno")).to_ascii_uppercase();
            let order_no = loose_string(row.get("odno"));
            if code.is_empty() || order_no.is_empty() {
                continue;
            }
            // An unknown remaining quantity leaves the account unconfirmed
            // (BUY only); SELL and protection keep running on holdings.
            let Some(unfilled_qty) = optional_quantity(row.get("nccs_qty")) else {
                quantities_unknown = true;
                continue;
            };
            pending_by_order.insert(
                (loose_string(row.get("ord_dt")), order_no, code.clone()),
                GatewayPendingOrder {
                    stock_code: code,
                    unfilled_qty,
                    ..GatewayPendingOrder::default()
                },
            );
        }

        let history_url = format!(
            "{}/api/overseas-stock/account/inquire-ccnl?{}&PDNO=&ORD_STRT_DT={}&ORD_END_DT={}&SLL_BUY_DVSN=00&CCLD_NCCS_DVSN=00&OVRS_EXCG_CD={}&SORT_SQN=DS&ORD_DT=&ORD_GNO_BRNO=&ODNO=",
            gateway_base.trim_end_matches('/'), common, start_date, end_date, exchange
        );
        let history: Value =
            gateway_get_json(client, history_url, user_id, mode, "해외 주문 내역").await?;
        ensure_overseas_success(&history, "해외 주문 내역")?;
        for row in overseas_rows(&history, "output")? {
            let order_no = loose_string(row.get("odno"));
            let code = loose_string(row.get("pdno")).to_ascii_uppercase();
            if order_no.is_empty() || code.is_empty() {
                continue;
            }
            let status = loose_string(row.get("prcs_stat_name"));
            let cancelled =
                status.contains("취소") || status.to_ascii_lowercase().contains("cancel");
            let Some(key) = super::reconcile::order_identity(&loose_string(row.get("ord_dt")), &order_no, &code) else { continue; };
            let (Some(order_qty), Some(filled_qty), Some(unfilled_qty)) = (
                optional_quantity(row.get("ft_ord_qty")),
                optional_quantity(row.get("ft_ccld_qty")),
                optional_quantity(row.get("nccs_qty")),
            ) else {
                quantities_unknown = true;
                continue;
            };
            history_by_order.insert(
                key,
                GatewayOrderHistoryOrder {
                    order_no,
                    stock_code: code,
                    stock_name: loose_string(row.get("prdt_name")),
                    order_type: loose_string(row.get("sll_buy_dvsn_cd")),
                    order_qty,
                    order_price: money.to_ledger(loose_f64(row.get("ft_ord_unpr3"))),
                    avg_price: money.to_ledger(loose_f64(row.get("ft_ccld_unpr3"))),
                    total_filled_amount: money.to_ledger(loose_f64(row.get("ft_ccld_amt3"))),
                    filled_qty,
                    unfilled_qty,
                    order_date: loose_string(row.get("ord_dt")),
                    cancelled,
                    status,
                    // Overseas history has no settled cost field: estimate kept.
                    fee_amount: None,
                    tax_amount: None,
                },
            );
        }
    }

    let sample = stocks
        .iter()
        .find(|stock| !stock.code.trim().is_empty())
        .ok_or_else(|| "감시 종목 없음".to_string())?;
    let exchange = overseas_order_exchange(sample)?;
    let sample_price = prices
        .get(&sample.code.trim().to_ascii_uppercase())
        .map(|quote| quote.price)
        .filter(|price| price.is_finite() && *price > 0.0)
        .unwrap_or(1.0);
    let buying_url = format!(
        "{}/api/overseas-stock/account/inquire-psamount?mode={}&execution_provider={}&execution_profile={}&session={}&ITEM_CD={}&OVRS_EXCG_CD={}&OVRS_ORD_UNPR={:.4}",
        gateway_base.trim_end_matches('/'), normalize_mode_str(mode), execution_provider,
        execution_profile, session, sample.code.trim(), exchange, sample_price
    );
    let buying: Result<Value, String> =
        gateway_get_json(client, buying_url, user_id, mode, "해외 주문 가능 금액").await;
    let deposit = buying.ok()
        .filter(|value| ensure_overseas_success(value, "해외 주문 가능 금액").is_ok())
        .and_then(|value| value.get("output")?.get("ovrs_ord_psbl_amt").and_then(|amount| match amount {
            Value::Number(n) => n.as_f64(),
            Value::String(s) => s.replace(',', "").trim().parse::<f64>().ok(),
            _ => None,
        }))
        .filter(|amount| amount.is_finite() && *amount >= 0.0)
        .map(|amount| money.to_ledger(amount));

    let holdings = holdings_by_code.into_values().collect::<Vec<_>>();
    // A sum over a row with an unknown amount is unknown: no summary (BUY only).
    let purchase_amount = holdings.iter().try_fold(0_u64, |total, holding| {
        Some(total.saturating_add(holding.avg_price?.saturating_mul(holding.quantity)))
    });
    let eval_amount = holdings.iter().try_fold(0_u64, |total, holding| {
        Some(total.saturating_add(holding.eval_amount?))
    });
    let amounts = purchase_amount.zip(eval_amount);
    if quantities_unknown {
        tracing::warn!("overseas pending or order-history quantity unknown; account unconfirmed (BUY only)");
    }
    let deposit = deposit.filter(|_| !quantities_unknown);
    Ok((
        holdings,
        deposit.zip(amounts).map(|(deposit, (purchase_amount, eval_amount))| GatewayBalanceSummary {
            // Buying power is retained as cash, but neither purchase nor
            // evaluation equity is confirmed. Both sizing bases block BUY only.
            settlement_deposit: None,
            deposit,
            total_eval: None,
            purchase_amount,
            eval_amount,
        }),
        pending_by_order.into_values().collect(),
        history_by_order.into_values().collect(),
    ))
}

/// Ownership diagnostics need holdings only. Keeping this read separate from
/// buying-power, pending, and history endpoints preserves success-empty versus
/// fetch failure without inventing empty account state from an unrelated call.
#[allow(clippy::too_many_arguments)]
pub(super) async fn fetch_gateway_overseas_holdings(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    execution_provider: &str,
    execution_profile: &str,
    stocks: &[WatchBotStock],
    money: WatchBotMoney,
) -> Result<Vec<GatewayHolding>, String> {
    let session = overseas_session_now(false)?;
    let exchanges = unique_overseas_exchanges(stocks, execution_provider)?;
    let mut holdings_by_code = HashMap::<String, GatewayHolding>::new();
    for exchange in &exchanges {
        let common = format!(
            "mode={}&execution_provider={}&execution_profile={}&session={}",
            normalize_mode_str(mode),
            execution_provider,
            execution_profile,
            session
        );
        let url = format!(
            "{}/api/overseas-stock/account/inquire-balance?{}&OVRS_EXCG_CD={}&TR_CRCY_CD=USD",
            gateway_base.trim_end_matches('/'),
            common,
            exchange
        );
        let balance: Value =
            gateway_get_json(client, url, user_id, mode, "해외 보유 종목").await?;
        ensure_overseas_success(&balance, "해외 보유 종목")?;
        for row in overseas_rows(&balance, "output1")? {
            let code = loose_string(row.get("ovrs_pdno")).to_ascii_uppercase();
            if code.is_empty() {
                continue;
            }
            let quantity = row.get("ovrs_cblc_qty").filter(|v| v.is_number() || v.as_str().is_some_and(|s| s.replace(',', "").parse::<f64>().is_ok()))
                .ok_or("보유 수량 미확인")?;
            let quantity = loose_u64(Some(quantity));
            let available_quantity = overseas_available_quantity(row);
            let avg = optional_f64(row.get("pchs_avg_pric"));
            let current = optional_f64(row.get("now_pric2"));
            let eval = optional_f64(row.get("ovrs_stck_evlu_amt"));
            holdings_by_code.insert(
                code.clone(),
                GatewayHolding {
                    stock_code: code,
                    stock_name: String::new(),
                    quantity,
                    available_quantity,
                    avg_price: avg.map(|value| money.to_ledger(value)),
                    current_price: current.map(|value| money.to_ledger(value)),
                    eval_amount: eval.map(|value| money.to_ledger(value)),
                },
            );
        }
    }
    let mut holdings = holdings_by_code.into_values().collect::<Vec<_>>();
    holdings.sort_by(|left, right| left.stock_code.cmp(&right.stock_code));
    Ok(holdings)
}

#[derive(Clone, Copy)]
pub(super) struct GatewayOrderInput<'a> {
    pub request_id: &'a str,
    pub input_until: i64,
}

fn admission_rejected(code: &str, message: &str) -> String {
    serde_json::json!({"sent":false,"blocked":true,"phase":"admission_rejected",
        "code":code,"message":message}).to_string()
}

pub(super) fn check_input_until(input_until: i64) -> Result<(), String> {
    if input_until <= 0 {
        return Err(admission_rejected("order_input_unavailable", "판정 입력 유효시간 미확인"));
    }
    if super::order_candle_guard::now().timestamp() >= input_until {
        return Err(super::order_candle_guard::expired_denial());
    }
    Ok(())
}

#[allow(clippy::too_many_arguments)]
async fn submit_gateway_order_input(
    data_root: &str,
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    profile: &str,
    provider: &str,
    market: &str,
    order: Value,
    input: GatewayOrderInput<'_>,
) -> Result<Value, String> {
    check_input_until(input.input_until)?;
    let now = super::order_candle_guard::now();
    let root = std::path::Path::new(data_root);
    let window = crate::order_execution_window::for_gateway(data_root, market, provider, &order, now)
        .map_err(|error| super::order_outcome::from_anyhow(root, error))?;
    let envelope = serde_json::json!({
        "schema_version":1, "request_id":input.request_id, "issued_at_utc":now.timestamp(),
        "end_utc":window.end_utc, "market":market, "provider":provider, "profile":profile,
        "user_id":sanitize_user_id(user_id), "input_valid_until_utc":input.input_until,
        "input_validity_reason":"decision_input", "order":order,
    });
    let raw = serde_json::to_vec(&envelope).map_err(|error|
        admission_rejected("order_input_unavailable", &error.to_string()))?;
    let signature = crate::order_execution_window::sign_gateway_order_input(&raw).map_err(|error|
        admission_rejected("order_input_auth_unavailable", &error.to_string()))?;
    window.with_input_validity(input.input_until).check(super::order_candle_guard::now())
        .map_err(|error| super::order_outcome::from_anyhow(root, error))?;
    let response = client
        .post(format!("{}/internal/watch-bot/order", gateway_base.trim_end_matches('/')))
        .header("Content-Type", "application/json")
        .header("X-Order-Input-Signature", signature)
        .body(raw)
        .send().await
        .map_err(|error| super::order_outcome::from_anyhow(root, error.into()))?;
    let payload = response.bytes().await
        .map_err(|error| super::order_outcome::from_anyhow(root, error.into()))?;
    super::order_outcome::receive(root, &payload)
}

#[allow(clippy::too_many_arguments)]
pub(super) async fn submit_gateway_overseas_order(
    data_root: &str,
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    execution_profile: &str,
    execution_provider: &str,
    stock: &WatchBotStock,
    side: &str,
    quantity: u64,
    submission: super::execution_policy::OrderSubmission,
    input: GatewayOrderInput<'_>,
) -> Result<Value, String> {
    crate::live_orders::require()?;
    let _metrics_stage = super::cycle_metrics::enter(super::cycle_metrics::Stage::OrderTransport);
    let now = super::order_candle_guard::now();
    let session = overseas_live_session_at(data_root, now)
        .map_err(|reason| admission_rejected("order_session_ended", &reason))?;
    // 시장 세션과 별개로 브로커 주문창을 한 번 더 확인한다. 키움은 ET
    // 20:00~20:30 정산 공백에 주문을 접수하지 않는다(공지 seqid=70).
    overseas_broker_window_gate(execution_provider, now)
        .map_err(|reason| admission_rejected("order_session_ended", &reason))?;
    let exchange = overseas_order_exchange(stock)
        .map_err(|reason| admission_rejected("order_input_unavailable", &reason))?;
    let payload = overseas_submission_payload(stock, side, quantity, submission, session, exchange)
        .map_err(|reason| admission_rejected("order_input_unavailable", &reason))?;
    submit_gateway_order_input(
        data_root, client, gateway_base, user_id, execution_profile, execution_provider, "us", payload, input,
    ).await
}

fn overseas_submission_payload(
    stock: &WatchBotStock, side: &str, quantity: u64,
    submission: super::execution_policy::OrderSubmission, session: &str, exchange: &str,
) -> Result<Value, String> {
    // The capability plan has already resolved market requests to the verified
    // marketable-limit format. Never send a native market or price-zero limit.
    if !submission.is_limit() || !submission.price.is_finite() || submission.price <= 0.0 {
        return Err("선택한 주문 방식을 지원하지 않습니다".into());
    }
    let limit_price = submission.price;
    Ok(serde_json::json!({
            "OVRS_EXCG_CD": exchange,
            "PDNO": stock.code.trim().to_ascii_uppercase(),
            "ORD_QTY": quantity.to_string(),
            "OVRS_ORD_UNPR": format!("{limit_price:.4}"),
            "ORD_DVSN": "00",
            "ORD_SVR_DVSN_CD": "0",
            "CTAC_TLNO": "",
            "MGCO_APTM_ODNO": "",
            "SLL_TYPE": if side.eq_ignore_ascii_case("SELL") { "00" } else { "" },
            "ord_dv": if side.eq_ignore_ascii_case("SELL") { "sell" } else { "buy" },
            "order_dv": if side.eq_ignore_ascii_case("SELL") { "sell" } else { "buy" },
            "session": session,
        }))
}

/// The live order router defaults to KRX while KRX continuous/auction trading is
/// available and to NXT when only its pre/after session is open. Use the same
/// calendar-backed shared routing contract for the orderbook safety snapshot
/// instead of silently falling back on closed/unverified sessions (M3/D2).
pub(super) fn watch_bot_orderbook_axis_at(
    data_root: &str,
    execution_provider: &str,
    now_ts: i64,
) -> Result<(&'static str, &'static str), String> {
    crate::order_api::resolve_domestic_orderbook_axis(data_root, execution_provider, now_ts)
}

/// Fetch one fresh LS orderbook axis immediately before a live BUY. The gateway
/// returns `present:false` when the requested J/NX/UN axis is absent or belongs
/// to another trading day; the caller then fails closed.
pub(super) async fn fetch_gateway_orderbook(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    stock_code: &str,
    market: &str,
) -> Result<GatewayOrderbook, String> {
    let _metrics_stage = super::cycle_metrics::enter(super::cycle_metrics::Stage::QuotesPrefilter);
    let url = format!(
        "{}/api/markets/realtime/orderbook?codes={}&market={}",
        gateway_base.trim_end_matches('/'),
        stock_code.trim(),
        market,
    );
    let parsed: GatewayOrderbooksResponse =
        gateway_get_json(client, url, user_id, mode, "실시간 호가").await?;
    parsed
        .orderbooks
        .into_iter()
        .find(|book| book.stock_code.eq_ignore_ascii_case(stock_code.trim()))
        .ok_or_else(|| format!("gateway orderbook missing: {stock_code}"))
}

pub(super) fn validate_ls_venue_policy(
    session: Option<&str>,
    policy: &super::WatchBotExecutionPolicy,
) -> Result<(), String> {
    if policy.venue_routing.as_deref() == Some("best_explicit")
        && !matches!(policy.fallback_venue.as_deref(), Some("KRX" | "NXT"))
    {
        return Err("LS 대체 거래소 설정 필요".into());
    }
    match session {
        Some("J" | "NX") => Ok(()),
        Some("UN") => match policy.venue_routing.as_deref() {
            Some("fixed") if matches!(policy.fixed_venue.as_deref(), Some("KRX" | "NXT")) => Ok(()),
            Some("best_explicit")
                if matches!(policy.fallback_venue.as_deref(), Some("KRX" | "NXT")) =>
            {
                Ok(())
            }
            _ => Err(
                "LS 통합 세션은 고정 거래소 또는 대체 거래소 설정 필요"
                    .into(),
            ),
        },
        _ => Err("LS증권 주문은 대상 세션 선택 필요".into()),
    }
}

pub(super) fn choose_allowed_ls_venue(
    allowed: &[String],
    session: Option<&str>,
    policy: &super::WatchBotExecutionPolicy,
    comparison: Result<(String, String), String>,
) -> Result<(String, String), String> {
    validate_ls_venue_policy(session, policy)?;
    let fixed = match session {
        Some("J") => Some("KRX"),
        Some("NX") => Some("NXT"),
        _ if policy.venue_routing.as_deref() == Some("fixed") => policy.fixed_venue.as_deref(),
        _ => None,
    };
    if let Some(venue) = fixed {
        return if allowed.iter().any(|v| v == venue) {
            Ok((venue.into(), format!("fixed {venue}; allowed={allowed:?}")))
        } else {
            Err(format!("이 종목은 {venue}에서 주문할 수 없음"))
        };
    }
    match allowed {
        [] => Err("이 종목을 주문할 수 있는 거래소 없음".into()),
        [only] if matches!(only.as_str(), "KRX" | "NXT") => {
            Ok((only.clone(), format!("single allowed venue={only}")))
        }
        _ => match comparison {
            Ok(choice) if allowed.contains(&choice.0) => Ok(choice),
            result => {
                let fallback = policy.fallback_venue.as_deref().unwrap_or_default();
                if allowed.iter().any(|v| v == fallback) {
                    Ok((
                        fallback.into(),
                        format!("fallback={fallback}; comparison={result:?}"),
                    ))
                } else {
                    Err("대체 거래소에서 이 종목을 주문할 수 없음".into())
                }
            }
        },
    }
}

fn capability_failed(detail: String) -> String {
    tracing::warn!(%detail, "watch-bot LS venue capability read failed");
    "LS증권 주문 가능 거래소 조회 실패".to_string()
}

#[allow(clippy::too_many_arguments)]
pub(super) async fn select_gateway_ls_venue(
    client: &reqwest::Client,
    base: &str,
    user: &str,
    profile: &str,
    code: &str,
    action: &str,
    config: &WatchBotJobConfig,
    // AU-W-COST: user-entered or official KRX/NXT commission in bp; None =
    // unknown, so the comparison is skipped and the fallback venue applies.
    fee_bps: Option<(f64, f64)>,
    input_until: i64,
) -> Result<(String, String), String> {
    check_input_until(input_until)?;
    validate_ls_venue_policy(config.market_session.as_deref(), &config.execution_policy)?;
    let response = client
        .get(format!(
            "{}/api/domestic-stock/order/capability",
            base.trim_end_matches('/')
        ))
        .header("X-User-Id", sanitize_user_id(user))
        .header("X-Execution-Broker", "ls")
        .header("X-Execution-Profile", profile)
        .query(&[("market", "kr"), ("stock_code", code), ("action", action)])
        .send()
        .await
        .map_err(|e| capability_failed(e.to_string()))?;
    let status = response.status();
    let cap: Value = response.json().await.map_err(|e| capability_failed(e.to_string()))?;
    check_input_until(input_until)?;
    if !status.is_success() {
        return Err(capability_failed(format!("{status}: {cap}")));
    }
    let allowed: Vec<String> =
        serde_json::from_value(cap.get("allowed_venues").cloned().unwrap_or(Value::Null))
            .map_err(|e| capability_failed(e.to_string()))?;
    let mut comparison = Err("comparison not required".into());
    if allowed.len() == 2
        && config.market_session.as_deref() == Some("UN")
        && config.execution_policy.venue_routing.as_deref() == Some("best_explicit")
    {
        let krx = fetch_gateway_orderbook(client, base, user, "prod", code, "J").await;
        check_input_until(input_until)?;
        let nxt = fetch_gateway_orderbook(client, base, user, "prod", code, "NX").await;
        check_input_until(input_until)?;
        comparison = match (krx, nxt, fee_bps) {
            (_, _, None) => Err("KRX·NXT 수수료 미확인".into()),
            (Ok(krx), Ok(nxt), Some((krx_fee_bps, nxt_fee_bps))) => {
                let now = Utc::now().timestamp_millis();
                let fresh = |b: &GatewayOrderbook, axis: &str| {
                    b.present
                        && b.axis == axis
                        && b.recv_ts > 0
                        && (0..=WATCH_BOT_PRICE_MAX_AGE_MILLIS).contains(&(now - b.recv_ts))
                };
                if fresh(&krx, "krx") && fresh(&nxt, "nxt") {
                    super::execution_policy::choose_venue(
                        &[("KRX", &krx, krx_fee_bps), ("NXT", &nxt, nxt_fee_bps)],
                        action == "BUY",
                    )
                } else {
                    Err("orderbook not fresh".into())
                }
            }
            _ => Err("orderbook axis unavailable".into()),
        };
    }
    let (venue, evidence) = choose_allowed_ls_venue(
        &allowed,
        config.market_session.as_deref(),
        &config.execution_policy,
        comparison,
    )?;
    Ok((
        venue,
        format!(
            "{evidence}; membership={} capability={}",
            cap["nxt_membership"], cap["capability_revision"]
        ),
    ))
}

pub(super) async fn submit_gateway_live_order(
    data_root: &str,
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    execution_profile: &str,
    stock_code: &str,
    stock_name: &str,
    action: &str,
    quantity: u64,
    execution_provider: &str,
    // B1: "market" (default) or "limit". For "limit", `price` is the
    // slippage-capped marketable-limit price already rounded to a valid tick.
    order_type: &str,
    price: u64,
    venue: Option<&str>,
    // B2: >0이면 브로커 잔류 스톱(트리거가) — 게이트웨이가 KIS CNDT_PRIC / 키움
    // trde_tp=28+cond_uv 로 발주. 0이면 일반 주문.
    stop_price: u64,
    ls_config: Option<&WatchBotJobConfig>,
    ls_fee_bps: Option<(f64, f64)>,
    input: GatewayOrderInput<'_>,
) -> Result<Value, String> {
    crate::live_orders::require()?;
    let _metrics_stage = super::cycle_metrics::enter(super::cycle_metrics::Stage::OrderTransport);
    let normalized_order_type = if order_type.eq_ignore_ascii_case("limit") && price > 0 {
        "limit"
    } else {
        "market"
    };
    let order_price = if normalized_order_type == "limit" {
        price
    } else {
        0
    };
    let payload = serde_json::json!({"stock_code":stock_code,"stock_name":stock_name,"action":action,"order_type":normalized_order_type,"price":order_price,"quantity":quantity,"venue":venue.unwrap_or_default(),"signal_reason":"watch bot auto order","stop_price":stop_price,"use_broker_stop":stop_price>0});
    let mut routing_evidence = None;
    if execution_provider == "ls" {
        if !matches!(venue, Some("KRX" | "NXT")) {
            return Err(admission_rejected("order_venue_unavailable", "LS증권 주문 거래소 미확정"));
        }
        let config = ls_config.ok_or_else(|| admission_rejected("order_venue_unavailable", "LS증권 거래소 선택 설정 없음"))?;
        let choice = select_gateway_ls_venue(
            client,
            gateway_base,
            user_id,
            execution_profile,
            stock_code,
            action,
            config,
            ls_fee_bps,
            input.input_until,
        )
        .await.map_err(|error| {
            if super::order_outcome::denial_code(
                &crate::n18_order_guard::strict_json(error.as_bytes()).unwrap_or(Value::Null)
            ).is_some() {
                error
            } else {
                admission_rejected("order_venue_unavailable", &error)
            }
        })?;
        if venue.is_none_or(|v| v.is_empty() || v != choice.0) {
            return Err(admission_rejected("order_venue_changed", "LS증권 주문 거래소가 바뀌어 다시 평가 필요"));
        }
        // The gateway's prepared execution endpoint now owns the exact
        // snapshot preview and revision recheck for the selected adapter.
        routing_evidence = Some(choice.1);
    }
    let mut result = submit_gateway_order_input(
        data_root, client, gateway_base, user_id, execution_profile, execution_provider, "kr", payload, input,
    ).await?;
    if let Some(evidence) = routing_evidence {
        result["routing_evidence"] = Value::String(evidence);
    }
    Ok(result)
}

/// B2 OCO: 긍정 취소 응답만 확인으로 반환한다. 실패/불명은 참조와 SELL을 보류한다.
/// 키움은 cncl_qty=0이면 전량 취소.
pub(super) async fn cancel_gateway_broker_stop(
    data_root: &str,
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    execution_profile: &str,
    execution_provider: &str,
    order_no: &str,
    stock_code: &str,
    quantity: u64,
    broker_org_no: &str,
) -> Result<(), String> {
    crate::live_orders::require()?;
    let _metrics_stage = super::cycle_metrics::enter(super::cycle_metrics::Stage::OrderTransport);
    let url = format!(
        "{}/api/domestic-stock/order/cancel?execution_provider={}&execution_profile={}",
        gateway_base.trim_end_matches('/'),
        execution_provider,
        execution_profile,
    );
    let response = client
        .post(url)
        .header("X-User-Id", sanitize_user_id(user_id))
        .header(
            "X-Trade-Mode",
            if execution_profile.eq_ignore_ascii_case("paper") {
                "vps"
            } else {
                "prod"
            },
        )
        .header("X-Confirm-Live", "yes")
        .json(&serde_json::json!({
            "order_no": order_no,
            "stock_code": stock_code,
            "qty": quantity,
            "krx_fwdg_ord_orgno": broker_org_no,
            "orgn_odno": order_no,
            "ord_dvsn": "00",
            "rvse_cncl_dvsn_cd": "02",
            "qty_all_ord_yn": "Y",
            "price": 0,
        }))
        .send()
        .await
        .map_err(|error| super::order_outcome::from_anyhow(std::path::Path::new(data_root), error.into()))?;
    let payload = response.bytes().await.map_err(|error| super::order_outcome::from_anyhow(std::path::Path::new(data_root), error.into()))?;
    super::order_outcome::receive(std::path::Path::new(data_root), &payload).map(|_| ())
}

pub(super) fn watch_bot_history_start_date(config: &WatchBotJobConfig) -> String {
    let fallback = Utc::now()
        .checked_sub_signed(chrono::Duration::days(7))
        .unwrap_or_else(Utc::now)
        .format("%Y%m%d")
        .to_string();
    let Ok(parsed) = DateTime::parse_from_rfc3339(&config.created_at) else {
        return fallback;
    };
    let created = parsed.with_timezone(&Utc);
    let min_start = Utc::now()
        .checked_sub_signed(chrono::Duration::days(7))
        .unwrap_or_else(Utc::now);
    created.max(min_start).format("%Y%m%d").to_string()
}

pub(super) async fn fetch_gateway_batch_prices(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    stocks: &[WatchBotStock],
) -> Result<Vec<GatewayBatchPrice>, String> {
    // 현재가는 선택된 LS feed 축 하나에서만 읽는다. 누락·10초 초과 종목은
    // 다른 세션이나 KIS batch로 채우지 않고 평가/신규 진입을 fail-closed한다.
    let prices = fetch_ls_feed_prices(client, gateway_base, user_id, mode, stocks).await?;
    if prices.is_empty() {
        return Err("LS realtime prices unavailable".to_string());
    }
    Ok(prices)
}

pub(super) fn gateway_price_is_fresh(price: &GatewayBatchPrice) -> bool {
    gateway_price_is_fresh_at(price.recv_ts, Utc::now().timestamp_millis())
}

pub(super) fn gateway_price_is_fresh_at(recv_ts: i64, now_millis: i64) -> bool {
    recv_ts > 0
        && now_millis
            .checked_sub(recv_ts)
            .is_some_and(|age| (0..=WATCH_BOT_PRICE_MAX_AGE_MILLIS).contains(&age))
}

/// Fetch current prices from the LS realtime feed via the gateway
/// `/api/markets/realtime/prices` route (Redis md:* bus), mapping each LS quote onto
/// the shared `GatewayBatchPrice` shape. Only subscribed codes return data; others
/// are skipped; the caller treats their live BUY price as unavailable.
async fn fetch_ls_feed_prices(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    stocks: &[WatchBotStock],
) -> Result<Vec<GatewayBatchPrice>, String> {
    let codes = normalize_watch_stocks(stocks.to_vec())
        .into_iter()
        .map(|stock| stock.code)
        .collect::<Vec<_>>();
    if codes.is_empty() {
        return Ok(Vec::new());
    }
    let mut prices = Vec::new();
    for chunk in codes.chunks(50) {
        let url = format!(
            "{}/api/markets/realtime/prices?codes={}",
            gateway_base.trim_end_matches('/'),
            chunk.join(","),
        );
        let parsed: LsFeedPricesResponse =
            gateway_get_json(client, url, user_id, mode, "실시간 현재가").await?;
        for quote in parsed.quotes {
            if quote.code.trim().is_empty()
                || quote.price <= 0.0
                || !gateway_price_is_fresh_at(quote.recv_ts, Utc::now().timestamp_millis())
            {
                continue;
            }
            prices.push(GatewayBatchPrice {
                stock_code: quote.code,
                price: quote.price,
                recv_ts: quote.recv_ts,
                ..Default::default()
            });
        }
    }
    Ok(prices)
}

fn parse_loose_positive_f64(value: &Value) -> Option<f64> {
    match value {
        Value::Number(number) => number.as_f64().filter(|parsed| *parsed > 0.0),
        Value::String(text) => text
            .replace(',', "")
            .trim()
            .parse::<f64>()
            .ok()
            .filter(|parsed| *parsed > 0.0),
        _ => None,
    }
}

fn extract_gateway_index_price(doc: &Value) -> Option<f64> {
    ["output", "output1"]
        .into_iter()
        .filter_map(|key| doc.get(key))
        .find_map(|value| {
            let output = value
                .as_object()
                .or_else(|| value.as_array()?.last()?.as_object())?;
            ["bstp_nmix_prpr", "prpr_nmix", "stck_prpr"]
                .into_iter()
                .find_map(|field| output.get(field).and_then(parse_loose_positive_f64))
        })
}

/// Same quote identities as the indices desk (and history's spx/comp/dji).
struct PerformanceBenchmark {
    label: &'static str,
    code: &'static str,
    exchanges: &'static [&'static str],
    overseas: bool,
}

const US_BENCHMARK_EXCHANGES: &[&str] = &["NAS", "NASD", "NASDAQ", "NYS", "NYSE", "AMS", "AMEX"];
const PERFORMANCE_BENCHMARKS: &[PerformanceBenchmark] = &[
    PerformanceBenchmark { label: "KOSPI", code: "0001", exchanges: &["KOSPI"], overseas: false },
    PerformanceBenchmark { label: "KOSDAQ", code: "1001", exchanges: &["KOSDAQ"], overseas: false },
    PerformanceBenchmark { label: "S&P 500", code: "SPX", exchanges: US_BENCHMARK_EXCHANGES, overseas: true },
    PerformanceBenchmark { label: "NASDAQ", code: "COMP", exchanges: US_BENCHMARK_EXCHANGES, overseas: true },
    PerformanceBenchmark { label: "Dow Jones", code: ".DJI", exchanges: US_BENCHMARK_EXCHANGES, overseas: true },
];

async fn fetch_gateway_index_price(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    benchmark: &PerformanceBenchmark,
) -> Result<f64, String> {
    let base = gateway_base.trim_end_matches('/');
    let url = if benchmark.overseas {
        format!("{base}/api/overseas-stock/quote/index-quote/{}", benchmark.code)
    } else {
        format!("{base}/api/domestic-stock/quote/inquire-index-timeprice?mode={}&FID_COND_MRKT_DIV_CODE=U&FID_INPUT_HOUR_1=60&FID_INPUT_ISCD={}", normalize_mode_str(mode), benchmark.code)
    };
    let parsed: Value = gateway_get_json(client, url, user_id, mode, "지수 현재가").await?;
    let price = if benchmark.overseas {
        parsed.pointer("/data/t3521OutBlock/close").and_then(parse_loose_positive_f64)
    } else {
        extract_gateway_index_price(&parsed)
    };
    price.filter(|value| value.is_finite()).ok_or_else(|| {
        format!("gateway index price missing current value for {}", benchmark.code)
    })
}

pub(super) async fn fetch_gateway_benchmark_prices(
    client: &reqwest::Client,
    gateway_base: &str,
    user_id: &str,
    mode: &str,
    rows: &[WatchBotStockRuntime],
    config_stocks: &[WatchBotStock],
) -> HashMap<String, f64> {
    let _metrics_stage = super::cycle_metrics::enter(super::cycle_metrics::Stage::QuotesPrefilter);
    let exchanges: Vec<String> = rows.iter().flat_map(|row| {
        let config = config_stocks.iter().find(|stock| stock.code.eq_ignore_ascii_case(&row.code));
        [infer_stock_exchange_name(row, config_stocks),
         if row.exchange.trim().is_empty() { config.map(|stock| stock.exchange.clone()).unwrap_or_default() } else { row.exchange.clone() }]
    }).collect();
    let mut out = HashMap::new();
    for benchmark in PERFORMANCE_BENCHMARKS {
        if !exchanges.iter().any(|exchange| benchmark.exchanges.iter().any(|candidate| exchange.trim().eq_ignore_ascii_case(candidate))) {
            continue;
        }
        if let Ok(price) = fetch_gateway_index_price(client, gateway_base, user_id, mode, benchmark).await {
            out.insert(benchmark.label.to_string(), price);
        }
    }
    out
}

#[cfg(test)]
mod signed_gateway_fixture {
    use super::*;
    pub(in crate::watch_bot) struct GatewayInputFixture {
        pub(super) root: std::path::PathBuf,
        previous_key: Option<std::ffi::OsString>,
        owns_root: bool,
    }

    impl GatewayInputFixture {
        pub(super) fn new() -> Self {
            let root = std::env::temp_dir().join(format!(
                "w8b-signed-order-{}-{}",
                std::process::id(),
                Utc::now().timestamp_nanos_opt().unwrap(),
            ));
            let mut fixture = Self::for_root(&root);
            fixture.owns_root = true;
            fixture
        }

        pub(in crate::watch_bot) fn for_root(root: &std::path::Path) -> Self {
            std::fs::create_dir_all(root.join("shared")).unwrap();
            std::fs::write(
                root.join("shared/wts-calendar.json"),
                include_bytes!("../../../contracts/fixtures/wts-calendar/parity.json"),
            )
            .unwrap();
            let key = root.join("fixture-key");
            std::fs::write(&key, [b'k'; 64]).unwrap();
            let previous_key = std::env::var_os("FILL_STREAM_SECRET_FILE");
            std::env::set_var("FILL_STREAM_SECRET_FILE", key);
            Self {
                root: root.to_owned(),
                previous_key,
                owns_root: false,
            }
        }

        pub(in crate::watch_bot) fn at() -> DateTime<Utc> {
            chrono::DateTime::parse_from_rfc3339("2026-10-06T10:00:59+09:00")
                .unwrap()
                .with_timezone(&Utc)
        }
    }

    impl Drop for GatewayInputFixture {
        fn drop(&mut self) {
            if let Some(key) = self.previous_key.take() {
                std::env::set_var("FILL_STREAM_SECRET_FILE", key);
            } else {
                std::env::remove_var("FILL_STREAM_SECRET_FILE");
            }
            if self.owns_root {
                let _ = std::fs::remove_dir_all(&self.root);
            }
        }
    }
}

#[cfg(test)]
pub(super) use signed_gateway_fixture::GatewayInputFixture;

#[cfg(test)]
mod tests {
    use super::watch_bot_orderbook_axis_at;
    use chrono::NaiveDate;

    fn kst_ts_on(year: i32, month: u32, day: u32, hour: u32, minute: u32) -> i64 {
        let wall = NaiveDate::from_ymd_opt(year, month, day)
            .and_then(|date| date.and_hms_opt(hour, minute, 0))
            .expect("valid KST wall clock");
        crate::candle_time::kst_naive_to_epoch(wall)
    }

    #[test]
    fn orderbook_axis_follows_the_live_order_router() {
        use crate::wts_calendar::types::CalendarState;
        let temp = crate::test_temp::TestTempDir::new("cm02-orderbook-axis");
        let root = temp.path().to_path_buf();
        let d_open = NaiveDate::from_ymd_opt(2026, 10, 6).unwrap();
        let d_legacy = NaiveDate::from_ymd_opt(2026, 8, 24).unwrap();
        let d_holiday = NaiveDate::from_ymd_opt(2026, 10, 9).unwrap();
        let entries = vec![
            crate::candle_expectations::tests::entry("kr", "krx", d_open, CalendarState::RuleProjectedOpen),
            crate::candle_expectations::tests::entry("kr", "nxt", d_open, CalendarState::RuleProjectedOpen),
            crate::candle_expectations::tests::entry("kr", "krx", d_legacy, CalendarState::RuleProjectedOpen),
            crate::candle_expectations::tests::entry("kr", "nxt", d_legacy, CalendarState::RuleProjectedOpen),
            crate::candle_expectations::tests::entry("kr", "krx", d_holiday, CalendarState::ConfirmedClosed),
            crate::candle_expectations::tests::entry("kr", "nxt", d_holiday, CalendarState::ConfirmedClosed),
        ];
        crate::wts_calendar::write_fixture(&root, entries);
        let root_str = root.to_str().unwrap();

        // Ordinary post-cutover trading day (2026-10-06):
        assert_eq!(watch_bot_orderbook_axis_at(root_str, "kis", kst_ts_on(2026, 10, 6, 10, 0)), Ok(("J", "krx")));
        // D515: 08:35 unspecified routes to KRX across brokers.
        assert_eq!(watch_bot_orderbook_axis_at(root_str, "kis", kst_ts_on(2026, 10, 6, 8, 35)), Ok(("J", "krx")));
        assert_eq!(watch_bot_orderbook_axis_at(root_str, "kiwoom", kst_ts_on(2026, 10, 6, 8, 35)), Ok(("J", "krx")));
        // NXT-only pre (08:10) and after order entry (15:35).
        assert_eq!(watch_bot_orderbook_axis_at(root_str, "kis", kst_ts_on(2026, 10, 6, 8, 10)), Ok(("NX", "nxt")));
        assert_eq!(watch_bot_orderbook_axis_at(root_str, "kis", kst_ts_on(2026, 10, 6, 15, 35)), Ok(("NX", "nxt")));
        // D516: 17:00 aftermarket — KIS=KRX, Kiwoom/LS unspecified=Err, Toss=NXT.
        assert_eq!(watch_bot_orderbook_axis_at(root_str, "kis", kst_ts_on(2026, 10, 6, 17, 0)), Ok(("J", "krx")));
        assert!(watch_bot_orderbook_axis_at(root_str, "kiwoom", kst_ts_on(2026, 10, 6, 17, 0)).is_err());
        assert!(watch_bot_orderbook_axis_at(root_str, "ls", kst_ts_on(2026, 10, 6, 17, 0)).is_err());
        assert_eq!(watch_bot_orderbook_axis_at(root_str, "toss", kst_ts_on(2026, 10, 6, 17, 0)), Ok(("NX", "nxt")));

        // Pre-cutover (2026-08-24) 17:00 routes to NXT.
        assert_eq!(watch_bot_orderbook_axis_at(root_str, "kis", kst_ts_on(2026, 8, 24, 17, 0)), Ok(("NX", "nxt")));

        // Fail-closed counterexamples: holiday (2026-10-09 10:00), closed (23:00), absent calendar.
        assert!(watch_bot_orderbook_axis_at(root_str, "kis", kst_ts_on(2026, 10, 9, 10, 0)).is_err());
        assert!(watch_bot_orderbook_axis_at(root_str, "kis", kst_ts_on(2026, 10, 6, 23, 0)).is_err());
        let absent = crate::test_temp::TestTempDir::new("cm02-orderbook-axis-absent");
        assert!(watch_bot_orderbook_axis_at(absent.path().to_str().unwrap(), "kis", kst_ts_on(2026, 10, 6, 10, 0)).is_err());
    }

    /// WTS #33: `fetch_gateway_order_schedule` forwards `trade_dates` when
    /// present (omitting the parameter when empty), parses `schedules_by_date`,
    /// and `JobCostPolicy::for_stock_on_date` selects the fill-date rate.
    #[tokio::test]
    async fn wts33_order_schedule_forwards_trade_dates_and_selects_fill_date_rate() {
        use axum::{extract::OriginalUri, routing::get, Json, Router};
        use std::sync::{Arc, Mutex};

        let captured = Arc::new(Mutex::new(Vec::<String>::new()));
        let seen = captured.clone();
        let app = Router::new().route(
            "/api/portfolio/pricing/order-schedule",
            get(move |OriginalUri(uri): OriginalUri| {
                let seen = seen.clone();
                async move {
                    let query = uri.query().unwrap_or_default().to_string();
                    let has_trade_date = query.contains("trade_dates=20261015");
                    seen.lock().unwrap().push(query);
                    let mut item = serde_json::json!({
                        "symbol": "005930",
                        "status": "classified",
                        "instrument_type": "stock",
                        "schedule": {
                            "commission": {
                                "KRX": {
                                    "status": "resolved",
                                    "charge": {
                                        "notional_rate": "0.0005",
                                        "rounding_mode": "down",
                                        "rounding_increment": "1",
                                        "calculation_order": ["rate", "round"]
                                    }
                                }
                            },
                            "sell_status": "available",
                            "sell_charges": []
                        }
                    });
                    if has_trade_date {
                        item["schedules_by_date"] = serde_json::json!({
                            "20261015": {
                                "commission": {
                                    "KRX": {
                                        "status": "resolved",
                                        "charge": {
                                            "notional_rate": "0.0003",
                                            "rounding_mode": "down",
                                            "rounding_increment": "1",
                                            "calculation_order": ["rate", "round"]
                                        }
                                    }
                                },
                                "sell_status": "available",
                                "sell_charges": []
                            }
                        });
                    }
                    Json(serde_json::json!({
                        "data": {
                            "basis": "latest",
                            "items": [item]
                        }
                    }))
                }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let client = reqwest::Client::builder().no_proxy().build().unwrap();
        let symbols = vec!["005930".to_string()];
        let basis_dates = vec!["20261115".to_string()];
        let trade_dates = vec!["20261015".to_string(), "20261115".to_string()];

        let dated_response = super::fetch_gateway_order_schedule(
            &client,
            &base,
            "fixture",
            "prod",
            "kiwoom",
            "kr",
            &symbols,
            &basis_dates,
            &trade_dates,
        )
        .await
        .unwrap();
        let policy = super::super::cost_schedule::JobCostPolicy::scheduled_for_test(
            Some(false),
            Some("KRX"),
            dated_response,
        );
        assert_eq!(
            policy
                .for_stock_on_date("005930", None, Some("20261015"))
                .fee_amount(1_000_000, 1),
            Some(300)
        );
        assert_eq!(
            policy
                .for_stock_on_date("005930", None, Some("20261115"))
                .fee_amount(1_000_000, 1),
            Some(500)
        );

        let empty_trade_dates: Vec<String> = Vec::new();
        super::fetch_gateway_order_schedule(
            &client,
            &base,
            "fixture",
            "prod",
            "kiwoom",
            "kr",
            &symbols,
            &basis_dates,
            &empty_trade_dates,
        )
        .await
        .unwrap();

        server.abort();
        let queries = captured.lock().unwrap();
        assert_eq!(queries.len(), 2);
        assert!(
            queries[0].contains("trade_dates=20261015,20261115"),
            "query={}",
            queries[0]
        );
        assert!(
            !queries[1].contains("trade_dates="),
            "empty trade_dates must omit parameter: {}",
            queries[1]
        );
    }
}

#[cfg(test)]
mod n6_tests {
    use super::*;

    #[tokio::test]
    async fn swp4f2_freshness_rejection_is_account_scoped() {
        use axum::{routing::get, Json, Router};
        let payload = serde_json::json!({"stale":true,"partial":true,"data":[]});
        let app = Router::new().fallback(get(move || {
            let payload = payload.clone();
            async move { Json(payload) }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
        let client = reqwest::Client::new();
        for path in ["/api/domestic-stock/account/holdings", "/api/overseas-stock/account/inquire-balance", "/api/domestic-stock/order/pending", "/api/domestic-stock/order/history"] {
            assert!(gateway_get_json::<Value>(&client, format!("{base}{path}"), "fixture", "prod", "fixture").await.is_err());
        }
        let quote: Value = gateway_get_json(&client, format!("{base}/api/markets/realtime/status"), "fixture", "prod", "fixture").await.unwrap();
        assert_eq!(quote["stale"], true, "non-account metadata stays available to its own consumer");
        server.abort();
    }

    #[tokio::test]
    async fn swp4f6_overseas_equity_unknown_blocks_buys_keeps_protection() {
        use axum::{Json, Router};
        use super::super::{sizing::build_position_sizing_snapshot, analytics::build_gateway_account_snapshot,
            decision::desired_order_for_signal, evaluation::protection_order_decision,
            JobExecutionCostSettings, WatchBotJobConfig, WatchBotStockRuntime, OrderDecision, Side};
        use crate::{strategy::Action, graph_runtime::interpreter::GraphOrderSize};
        // Local synthetic gateway only. No order submission endpoint exists.
        let app = Router::new().fallback(|request: axum::extract::Request| async move {
            assert_eq!(request.method(), axum::http::Method::GET);
            let value = match request.uri().path() {
                "/api/overseas-stock/account/inquire-balance" => serde_json::json!({"rt_cd":"0","output1":[
                    {"ovrs_pdno":"AAPL","ovrs_cblc_qty":"10","ord_psbl_qty":"10",
                     "pchs_avg_pric":"10","now_pric2":"10","ovrs_stck_evlu_amt":"100"}]}),
                "/api/overseas-stock/account/inquire-nccs" | "/api/overseas-stock/account/inquire-ccnl" =>
                    serde_json::json!({"rt_cd":"0","output":[]}),
                "/api/overseas-stock/account/inquire-psamount" =>
                    serde_json::json!({"rt_cd":"0","output":{"ovrs_ord_psbl_amt":"125"}}),
                path => panic!("unexpected mock path: {path}"),
            };
            Json(value)
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
        let stocks = vec![WatchBotStock { code:"AAPL".into(),exchange:"NAS".into(),..Default::default() }];
        let (holdings, summary, _, _) = fetch_gateway_overseas_account(&reqwest::Client::new(), &base,
            "fixture","prod","kiwoom","prod",&stocks,&HashMap::new(),"20261020","20261021",WatchBotMoney::USD).await.unwrap();
        server.abort();
        let summary = summary.unwrap();
        assert_eq!(summary.deposit, WatchBotMoney::USD.to_ledger(125.0));
        assert_eq!(summary.total_eval, None);
        let costs = JobExecutionCostSettings::flat(Some(0.0), Some(0.0), 0.0);
        let mut config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f6","name":"fixture","strategy_name":"fixture","dry_run":false,
            "execution_provider":"kiwoom","auto_sell":true,"quantity_per_trade":1
        })).unwrap();
        config.stocks = stocks;
        for basis in ["purchase", "evaluation"] {
            config.position_limit_basis = basis.into();
            let sizing = build_position_sizing_snapshot(&config,&costs,holdings.first(),&summary,true,10.0,WatchBotMoney::USD);
            assert!(sizing.is_none());
            for held in [0,10] {
                assert!(matches!(desired_order_for_signal(&config,None,&Action::Buy,held,0,sizing.as_ref(),GraphOrderSize::Full,None,true,0,WatchBotMoney::USD),
                    OrderDecision::Blocked { message, .. } if message == "해외 계좌 평가 기준 미확인 · 매수 보류"));
            }
            assert!(matches!(desired_order_for_signal(&config,None,&Action::Sell,10,0,sizing.as_ref(),GraphOrderSize::Full,None,true,0,WatchBotMoney::USD),
                OrderDecision::Ready { side:Side::Sell,quantity:10,.. }));
        }
        let account = build_gateway_account_snapshot(&config,&summary,true);
        assert_eq!(account.total_equity,None);
        assert_eq!(account.total_eval,None);
        assert_eq!(account.available_cash,Some(summary.deposit));
        let stop = protection_order_decision(&WatchBotStockRuntime::default(),&[],OrderDecision::None,"",
            &Default::default(),None,10,true,false,Some("stop"),None);
        assert!(matches!(stop,OrderDecision::Ready { side:Side::Sell,quantity:10,.. }));
    }

    /// SW-INT2-F4 A N-F3-1: a blank overseas pending quantity is unknown, not
    /// 0. The account is unconfirmed (BUY of that symbol blocked), holdings
    /// stay, so SELL keeps its quantity.
    #[tokio::test]
    async fn swint2_f4_blank_overseas_pending_quantity_blocks_buy_keeps_sell() {
        use axum::{Json, Router};
        use super::super::{decision::desired_order_for_signal, WatchBotJobConfig, OrderDecision, Side};
        use crate::{strategy::Action, graph_runtime::interpreter::GraphOrderSize};
        let app = Router::new().fallback(|request: axum::extract::Request| async move {
            let value = match request.uri().path() {
                "/api/overseas-stock/account/inquire-balance" => serde_json::json!({"rt_cd":"0","output1":[
                    {"ovrs_pdno":"AAPL","ovrs_cblc_qty":"10","ord_psbl_qty":"10",
                     "pchs_avg_pric":"10","now_pric2":"10","ovrs_stck_evlu_amt":"100"}]}),
                "/api/overseas-stock/account/inquire-nccs" =>
                    serde_json::json!({"rt_cd":"0","output":[{"pdno":"AAPL","odno":"1","ord_dt":"20261021","nccs_qty":""}]}),
                "/api/overseas-stock/account/inquire-ccnl" => serde_json::json!({"rt_cd":"0","output":[]}),
                "/api/overseas-stock/account/inquire-psamount" =>
                    serde_json::json!({"rt_cd":"0","output":{"ovrs_ord_psbl_amt":"125"}}),
                path => panic!("unexpected mock path: {path}"),
            };
            Json(value)
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
        let stocks = vec![WatchBotStock { code:"AAPL".into(),exchange:"NAS".into(),..Default::default() }];
        let (holdings, summary, pending, _) = fetch_gateway_overseas_account(&reqwest::Client::new(), &base,
            "fixture","prod","kiwoom","prod",&stocks,&HashMap::new(),"20261020","20261021",WatchBotMoney::USD).await.unwrap();
        server.abort();
        assert!(summary.is_none(), "unknown pending quantity leaves the account unconfirmed");
        assert!(pending.is_empty(), "an unknown quantity is never stored as 0");
        assert_eq!(holdings[0].quantity, 10);
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f4","name":"fixture","strategy_name":"fixture","dry_run":false,
            "execution_provider":"kiwoom","auto_sell":true,"quantity_per_trade":1
        })).unwrap();
        assert!(matches!(desired_order_for_signal(&config,None,&Action::Buy,10,0,None,GraphOrderSize::Full,None,true,0,WatchBotMoney::USD),
            OrderDecision::Blocked { .. }));
        assert!(matches!(desired_order_for_signal(&config,None,&Action::Sell,10,0,None,GraphOrderSize::Full,None,true,0,WatchBotMoney::USD),
            OrderDecision::Ready { side:Side::Sell,quantity:10,.. }));
    }

    /// SW-INT2-F6 A N-F5-0: a blank history quantity fails the fill-poll
    /// history read and leaves the account read unconfirmed (never 0).
    #[tokio::test]
    async fn swint2_f6_blank_overseas_history_quantity_fails_history_and_unconfirms_account() {
        use axum::{Json, Router};
        let app = Router::new().fallback(|request: axum::extract::Request| async move {
            let value = match request.uri().path() {
                "/api/overseas-stock/account/inquire-balance" => serde_json::json!({"rt_cd":"0","output1":[
                    {"ovrs_pdno":"AAPL","ovrs_cblc_qty":"10","ord_psbl_qty":"10",
                     "pchs_avg_pric":"10","now_pric2":"10","ovrs_stck_evlu_amt":"100"}]}),
                "/api/overseas-stock/account/inquire-nccs" => serde_json::json!({"rt_cd":"0","output":[]}),
                "/api/overseas-stock/account/inquire-ccnl" => serde_json::json!({"rt_cd":"0","output":[
                    {"pdno":"AAPL","odno":"1","ord_dt":"20261021","ft_ord_qty":"2","ft_ccld_qty":"2","nccs_qty":""}]}),
                "/api/overseas-stock/account/inquire-psamount" =>
                    serde_json::json!({"rt_cd":"0","output":{"ovrs_ord_psbl_amt":"125"}}),
                path => panic!("unexpected mock path: {path}"),
            };
            Json(value)
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
        let stocks = vec![WatchBotStock { code:"AAPL".into(),exchange:"NAS".into(),..Default::default() }];
        let history = fetch_gateway_overseas_order_history(&reqwest::Client::new(), &base,
            "fixture","prod","kiwoom","prod",&stocks,"20261020","20261021",WatchBotMoney::USD).await;
        assert_eq!(history.unwrap_err(), "해외 주문 내역 수량 미확인");
        let (holdings, summary, _, history) = fetch_gateway_overseas_account(&reqwest::Client::new(), &base,
            "fixture","prod","kiwoom","prod",&stocks,&HashMap::new(),"20261020","20261021",WatchBotMoney::USD).await.unwrap();
        server.abort();
        assert!(summary.is_none(), "unknown history quantity leaves the account unconfirmed");
        assert!(history.is_empty(), "an unknown quantity row is never stored with 0");
        assert_eq!(holdings[0].quantity, 10);
    }

    #[tokio::test]
    async fn swp4_partial_cash_is_unknown_then_complete_zero_recovers() {
        use axum::{routing::get, Json, Router};
        let payload = std::sync::Arc::new(std::sync::Mutex::new(serde_json::json!({"data":{
            "deposit":null,"total_eval":null,"purchase_amount":100,"eval_amount":120,
            "cash_state":"unavailable","valuation_status":"partial"}})));
        let shared = payload.clone();
        let app = Router::new().route(
            "/api/domestic-stock/account/balance",
            get(move || {
                let shared = shared.clone();
                async move { Json(shared.lock().unwrap().clone()) }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move {
            axum::serve(listener, app).await.unwrap();
        });
        let client = reqwest::Client::new();
        assert!(
            fetch_gateway_balance_summary(&client, &base, "fixture", "prod", "toss", "prod")
                .await
                .unwrap()
                .is_none()
        );
        // Old gateways can still send numeric zero with unavailable/partial flags.
        payload.lock().unwrap()["data"]["deposit"] = serde_json::json!(0);
        assert!(
            fetch_gateway_balance_summary(&client, &base, "fixture", "prod", "toss", "prod")
                .await
                .unwrap()
                .is_none()
        );
        payload.lock().unwrap()["stale"] = serde_json::json!(true);
        assert!(fetch_gateway_balance_summary(&client, &base, "fixture", "prod", "toss", "prod")
            .await.unwrap().is_none(), "cash-read rejection must not stop holdings-based exits");
        *payload.lock().unwrap() = serde_json::json!({"data":{"deposit":0,"total_eval":0,"purchase_amount":0,"eval_amount":0,"cash_state":"actual","valuation_status":"complete"}});
        assert_eq!(
            fetch_gateway_balance_summary(&client, &base, "fixture", "prod", "toss", "prod")
                .await
                .unwrap()
                .unwrap()
                .deposit,
            0
        );
        server.abort();
    }

    #[test]
    fn swp4_missing_or_stale_holdings_are_not_confirmed_empty() {
        assert!(serde_json::from_value::<GatewayHoldingsResponse>(serde_json::json!({})).is_err());
        assert!(ensure_current_gateway_response(&serde_json::json!({"stale":true,"data":[]})).is_err());
        assert!(ensure_current_gateway_response(
            &serde_json::json!({"data":{"partial":true,"orders":[]}})
        )
        .is_err());
        let empty: GatewayHoldingsResponse =
            serde_json::from_value(serde_json::json!({"data":[]})).unwrap();
        assert!(empty.data.is_empty());
        assert!(overseas_rows(&serde_json::json!({}), "output1").is_err());
        assert!(overseas_rows(&serde_json::json!({"output1":[]}), "output1")
            .unwrap()
            .is_empty());
    }

    #[tokio::test]
    async fn swp4_history_keeps_reused_numbers_and_kiwoom_queries_once() {
        use axum::{routing::get, Json, Router};
        use std::sync::{
            atomic::{AtomicUsize, Ordering},
            Arc,
        };
        let calls = Arc::new(AtomicUsize::new(0));
        let seen = calls.clone();
        let app = Router::new().route(
            "/api/overseas-stock/account/inquire-ccnl",
            get(move || {
                let seen = seen.clone();
                async move {
                    seen.fetch_add(1, Ordering::SeqCst);
                    Json(serde_json::json!({"rt_cd":"0","output":[
                        {"ord_dt":"20261020","odno":"141","pdno":"AAPL","ft_ord_qty":"1","ft_ccld_qty":"0","nccs_qty":"1"},
                        {"ord_dt":"20261021","odno":"141","pdno":"AAPL","ft_ord_qty":"1","ft_ccld_qty":"0","nccs_qty":"1"},
                        {"ord_dt":"20261021","odno":"141","pdno":"KO","ft_ord_qty":"1","ft_ccld_qty":"0","nccs_qty":"1"},
                        {"ord_dt":"","odno":"142","pdno":"AAPL"}
                    ]}))
                }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move {
            axum::serve(listener, app).await.unwrap();
        });
        let stocks = vec![
            WatchBotStock {
                code: "AAPL".into(),
                exchange: "NAS".into(),
                ..Default::default()
            },
            WatchBotStock {
                code: "KO".into(),
                exchange: "NYS".into(),
                ..Default::default()
            },
        ];
        let history = fetch_gateway_overseas_order_history(
            &reqwest::Client::new(),
            &base,
            "fixture",
            "prod",
            "kiwoom",
            "prod",
            &stocks,
            "20261014",
            "20261021",
            WatchBotMoney::USD,
        )
        .await
        .unwrap();
        assert_eq!(history.len(), 3);
        assert_eq!(calls.load(Ordering::SeqCst), 1);
        assert_eq!(unique_overseas_exchanges(&stocks, "ls").unwrap().len(), 2);
        server.abort();
    }

    use axum::{
        routing::{get, post},
        Json, Router,
    };
    use std::sync::{
        atomic::{AtomicUsize, Ordering},
        Arc, Mutex,
    };

    #[test]
    fn n6_fixed_best_and_fallback_never_guess_an_unavailable_venue() {
        let real_sends = AtomicUsize::new(0);
        let fixed = super::super::WatchBotExecutionPolicy {
            venue_routing: Some("fixed".into()),
            fixed_venue: Some("NXT".into()),
            ..Default::default()
        };
        let best = super::super::WatchBotExecutionPolicy {
            venue_routing: Some("best_explicit".into()),
            fallback_venue: Some("KRX".into()),
            ..Default::default()
        };
        for side in ["BUY", "SELL", "scale-out", "take-profit", "forced-exit"] {
            assert!(
                choose_allowed_ls_venue(&["KRX".into()], Some("UN"), &fixed, Err(side.into()))
                    .is_err()
            );
            assert_eq!(
                choose_allowed_ls_venue(&["NXT".into()], Some("UN"), &best, Err(side.into()))
                    .unwrap()
                    .0,
                "NXT"
            );
            assert_eq!(
                choose_allowed_ls_venue(
                    &["KRX".into(), "NXT".into()],
                    Some("UN"),
                    &best,
                    Err(side.into())
                )
                .unwrap()
                .0,
                "KRX"
            );
            assert!(choose_allowed_ls_venue(&[], Some("UN"), &best, Err(side.into())).is_err());
            assert_eq!(real_sends.load(Ordering::SeqCst), 0, "실전송 0");
        }
        assert!(validate_ls_venue_policy(Some("UN"), &Default::default()).is_err());
        assert_eq!(real_sends.load(Ordering::SeqCst), 0, "실전송 0");
    }

    #[tokio::test]
    async fn prepared_transport_preserves_slices_and_propagates_gateway_rejection() {
        let _consent = super::super::tests::MockLiveConsent::enable();
        let fixture = GatewayInputFixture::new();
        let at = GatewayInputFixture::at();
        use axum::http::StatusCode;
        for blocked in [false, true] {
            let orders = Arc::new(Mutex::new(Vec::<Value>::new()));
            let captured = orders.clone();
            let app=Router::new()
                .route("/api/domestic-stock/order/capability",get(|| async { Json(serde_json::json!({"allowed_venues":["KRX"],"nxt_membership":"NotListed","capability_revision":"cap"})) }))
                .route("/internal/watch-bot/order",post(move |Json(body):Json<Value>| { let captured=captured.clone(); async move { captured.lock().unwrap().push(body["order"].clone()); (if blocked {StatusCode::BAD_REQUEST} else {StatusCode::OK}, Json(if blocked {serde_json::json!({"status":"error"})} else {super::super::order_outcome::fixture_accepted("ls", "CSPAT00601", br#"{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":17}}"#)})) } }));
            let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
            let base = format!("http://{}", listener.local_addr().unwrap());
            let task = tokio::spawn(async move {
                axum::serve(listener, app).await.unwrap();
            });
            let config:WatchBotJobConfig=serde_json::from_value(serde_json::json!({"id":"n6","name":"n6","strategy_name":"test","market_session":"J"})).unwrap();
            let client = reqwest::Client::builder().no_proxy().build().unwrap();
            for (side, quantity) in [("BUY", 3), ("SELL", 2), ("SELL", 1)] {
                let request_id = super::super::reconcile::new_attempt_id().unwrap();
                let result = super::super::history::TEST_CANDLE_NOW.scope(at, submit_gateway_live_order(
                    fixture.root.to_str().unwrap(),
                    &client,
                    &base,
                    "n6-test",
                    "prod",
                    "005930",
                    "test",
                    side,
                    quantity,
                    "ls",
                    "limit",
                    70000,
                    Some("KRX"),
                    0,
                    Some(&config),
                    None,
                    GatewayOrderInput { request_id: &request_id, input_until: at.timestamp() + 1 },
                )).await;
                assert_eq!(result.is_err(), blocked);
            }
            let sent = orders.lock().unwrap();
            assert_eq!(sent.len(), 3);
            for (order, (side, quantity)) in sent.iter().zip([("BUY", 3), ("SELL", 2), ("SELL", 1)])
            {
                assert_eq!(order["venue"], "KRX");
                assert_eq!(order["action"], side);
                assert_eq!(order["quantity"], quantity);
                assert_eq!(order["price"], 70000);
                assert_eq!(order["stock_code"], "005930");
                assert_eq!(order["order_type"], "limit");
                assert!(
                    order.get("capability_revision").is_none(),
                    "gateway owns preview"
                );
            }
            task.abort();
        }
    }
}

#[cfg(test)]
mod entry_halt_tests {
    use super::*;
    use crate::watch_bot::evaluation::{candidate_entry_halt_block_reason, EntryHaltCycle};
    use crate::watch_bot::OrderDecision;
    use crate::watch_bot::Side;
    use axum::{extract::OriginalUri, http::HeaderMap, routing::get, Json, Router};
    use serde_json::json;
    use std::sync::{Arc, Mutex};

    const X: &str = "005930";
    const Y: &str = "247540";
    const TODAY: &str = "20261112";

    fn at() -> DateTime<Utc> {
        "2026-11-12T01:05:30Z".parse().unwrap()
    }

    fn config(session: &str, enabled: bool, routing: &str, venue: &str) -> WatchBotJobConfig {
        serde_json::from_value(json!({
            "id":"rt3", "name":"rt3", "strategy_name":"fixture",
            "market_session":session, "dry_run":false,
            "block_buy_on_vi":enabled,
            "execution_policy":{"venue_routing":routing, "fixed_venue":venue}
        })).unwrap()
    }

    fn wire() -> [Value; 3] {
        let stamp = at().timestamp_millis();
        let socket = json!({
            "generation":3,"business_date":TODAY,"connected":true,"last_received_at":stamp
        });
        let signal = json!({"state":"confirmed","measured":true,"last_confirmed_at":stamp,"socket":socket});
        let mut dynamic = signal.clone();
        dynamic["registration_revision"] = json!(17);
        let krx_registration = json!({
            "state":"unconfirmed","reason":"waiting_for_vi_snapshot",
            "registration_ack_at":stamp,"registration_revision":18,"socket":socket
        });
        let mut krx_candidate = signal.clone();
        krx_candidate["registration_revision"] = json!(18);
        let safety = json!({
            "provider":"kis","connected":true,"observed_at":stamp,
            "last_received_at":stamp,"business_date":TODAY,"socket_generation":3,
            "vi":{"krx":krx_registration,"nxt:005930":dynamic,"unified:005930":dynamic},
            "markets":{"krx:kospi":signal,"krx:kosdaq":signal,"nxt:kospi":signal}
        });
        let mut candidate_safety = safety.clone();
        candidate_safety["vi"]["krx:005930"] = krx_candidate.clone();
        candidate_safety["vi"]["krx:247540"] = krx_candidate;
        [
            json!({"configured":true,"reachable":false,"entry_safety":safety}),
            json!({"active":[],"entry_safety":candidate_safety}),
            json!({"configured":true,"entry_safety":safety}),
        ]
    }

    fn parse([feed, vi, final_feed]: [Value; 3]) -> Result<Option<GatewayEntryHaltSnapshot>, String> {
        let parse_error = |e: serde_json::Error| e.to_string();
        Ok(Some(GatewayEntryHaltSnapshot {
            feed: serde_json::from_value(feed).map_err(parse_error)?,
            vi: serde_json::from_value(vi).map_err(parse_error)?,
            final_feed: serde_json::from_value(final_feed).map_err(parse_error)?,
        }))
    }

    async fn serve_entry_halt_responses(
        wire: [Value; 3],
    ) -> (String, Arc<Mutex<Vec<String>>>, tokio::task::JoinHandle<()>) {
        let paths = Arc::new(Mutex::new(Vec::new()));
        let observed_paths = paths.clone();
        let app = Router::new().fallback(get(move |OriginalUri(uri): OriginalUri, headers: HeaderMap| {
            let wire = wire.clone();
            let observed_paths = observed_paths.clone();
            async move {
                assert_eq!(headers["X-MTD-Internal-Caller"], "watch-bot");
                let mut paths = observed_paths.lock().unwrap();
                let index = match uri.path() {
                    "/api/markets/realtime/status"
                        if paths.last().is_some_and(|path: &String| path.starts_with("/api/markets/realtime/vi?")) => 2,
                    "/api/markets/realtime/status" => 0,
                    "/api/markets/realtime/vi" => 1,
                    path => panic!("unexpected route: {path}"),
                };
                paths.push(uri.to_string());
                Json(wire[index].clone())
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        (base, paths, server)
    }

    #[tokio::test]
    async fn candidate_entry_halt_cycle_scopes_reads_and_caches_by_symbol() {
        let mut wire = wire();
        wire[1]["active"] = json!([
            {"code":X,"market":"kospi","axis":"nxt","active":true,"business_date":TODAY}
        ]);
        let (base, paths, server) = serve_entry_halt_responses(wire).await;
        let client = reqwest::Client::builder().no_proxy().build().unwrap();
        let off = config("J", false, "selected_session", "");
        let on = config("J", true, "selected_session", "");
        let mut paper = on.clone();
        paper.dry_run = true;
        let ready = |side| OrderDecision::Ready { side, quantity: 1, signal_label: "fixture", note: None };
        let buy = ready(Side::Buy);
        let sell = ready(Side::Sell);
        let mut cycle = EntryHaltCycle::new(&client, &base, "fixture");
        for (config, money, decision, code) in [
            (&off, WatchBotMoney::KRW, &buy, X),
            (&paper, WatchBotMoney::KRW, &buy, X),
            (&on, WatchBotMoney::USD, &buy, "AAPL"),
            (&on, WatchBotMoney::KRW, &sell, "000660"),
            (&on, WatchBotMoney::KRW, &OrderDecision::None, "035420"),
        ] {
            assert!(cycle.read(config, money, decision, code).await.is_none());
        }
        assert!(paths.lock().unwrap().is_empty());

        let snapshot = cycle.read(&on, WatchBotMoney::KRW, &buy, X).await.unwrap();
        let reason = |code, listing| candidate_entry_halt_block_reason(
            snapshot, &on, &Side::Buy, code, listing, at(),
        );
        assert_eq!(reason(X, Some("kospi")), None, "NXT VI leaked to KOSPI J");
        assert_eq!(reason(Y, Some("kosdaq")), None);
        assert!(reason(X, None).unwrap().contains("확인"));
        assert!(cycle.read(&on, WatchBotMoney::KRW, &buy, "A005930").await.unwrap().is_ok());
        assert!(cycle.read(&on, WatchBotMoney::KRW, &buy, Y).await.unwrap().is_ok());

        for (session, routing, venue) in [
            ("NX", "selected_session", ""),
            ("UN", "fixed", "KRX"),
            ("UN", "fixed", "NXT"),
            ("UN", "best_explicit", ""),
        ] {
            let mut cycle = EntryHaltCycle::new(&client, &base, "fixture");
            let config = config(session, true, routing, venue);
            assert!(cycle.read(&config, WatchBotMoney::KRW, &buy, X).await.unwrap().is_ok());
        }
        let reads = paths.lock().unwrap();
        assert_eq!(reads.len(), 18);
        let queries: Vec<_> = reads.iter().filter_map(|path| path.strip_prefix("/api/markets/realtime/vi?")).collect();
        assert_eq!(queries, [
            "axis=krx&venues=krx&codes=005930",
            "axis=krx&venues=krx&codes=247540",
            "axis=nxt&venues=nxt&codes=005930",
            "axis=unified&venues=krx&codes=005930",
            "axis=unified&venues=nxt&codes=005930",
            "axis=unified&venues=krx%2Cnxt&codes=005930",
        ]);
        server.abort();
    }

    #[test]
    fn unified_routes_and_incomplete_safety_are_isolated() {
        let route = |routing, venue| config("UN", true, routing, venue);
        let fixed = route("fixed", "KRX");
        let nxt_fixed = route("fixed", "NXT");
        let best = route("best_explicit", "");
        let time = route("selected_session", "");
        let reason = |snapshot: [Value; 3], config, side| candidate_entry_halt_block_reason(
            &parse(snapshot), config, side, X, Some("kospi"), at(),
        );
        let mut missing_nxt = wire();
        for i in [0, 2] {
            missing_nxt[i]["entry_safety"]["markets"]["nxt:kospi"]["state"] = json!("unconfirmed");
            missing_nxt[i]["entry_safety"]["markets"]["unified:kospi"] =
                wire()[i]["entry_safety"]["markets"]["krx:kospi"].clone();
        }
        for route in [&fixed, &best, &time, &nxt_fixed] {
            assert_eq!(reason(missing_nxt.clone(), route, &Side::Buy), None);
            assert_eq!(reason(wire(), route, &Side::Buy), None);
        }

        for (index, pointer, value) in [
            (0, "/configured", json!(false)),
            (1, "/entry_safety/vi/unified:005930/socket/connected", json!(false)),
            (2, "/entry_safety/provider", json!("ls")),
            (1, "/entry_safety/vi/unified:005930/socket/generation", json!(4)),
            (0, "/entry_safety/observed_at", json!(at().timestamp_millis() - 20_001)),
            (1, "/entry_safety/vi/unified:005930/socket/last_received_at", json!(at().timestamp_millis() - 90_001)),
            (1, "/entry_safety/vi/unified:005930/state", json!("unconfirmed")),
            (0, "/entry_safety/vi/unified:005930/measured", json!(false)),
            (1, "/entry_safety/vi", json!({})),
            (1, "/entry_safety/vi/unified:005930/registration_revision", json!(18)),
        ] {
            let mut invalid = wire();
            *invalid[index].pointer_mut(pointer).unwrap() = value;
            assert!(reason(invalid.clone(), &fixed, &Side::Buy).unwrap().contains("확인"), "{pointer}");
            assert_eq!(reason(invalid, &fixed, &Side::Sell), None, "{pointer}");
        }
        let mut revision_zero = wire();
        for i in [0, 1] {
            revision_zero[i]["entry_safety"]["vi"]["unified:005930"]["registration_revision"] = json!(0);
        }
        assert!(reason(revision_zero, &fixed, &Side::Buy).unwrap().contains("확인"));

        for (exchange, krx, nxt) in [("1", true, false), ("2", false, true), ("", true, true)] {
            let mut active = wire();
            active[1]["active"] = json!([
                {"code":X,"axis":"unified","active":true,"business_date":TODAY,"kis_exch_cls_code":exchange}
            ]);
            for (route, blocked) in [(&fixed, krx), (&nxt_fixed, nxt), (&best, true), (&time, true)] {
                assert_eq!(reason(active.clone(), route, &Side::Buy).map(|r| r.contains("종목 VI")), blocked.then_some(true));
                assert_eq!(reason(active.clone(), route, &Side::Sell), None);
            }
        }
    }

    #[tokio::test]
    async fn issue_85_rechecks_candidate_registration_in_final_feed_response() {
        let client = reqwest::Client::builder().no_proxy().build().unwrap();
        let buy = OrderDecision::Ready { side: Side::Buy, quantity: 1, signal_label: "fixture", note: None };
        let final_time = at() + chrono::Duration::seconds(1);
        let final_ms = final_time.timestamp_millis();

        for (session, vi_key) in [
            ("J", "krx"),
            ("NX", "nxt:005930"),
            ("UN", "unified:005930"),
        ] {
            let on = config(session, true, "fixed", "KRX");
            let mut baseline = wire();
            for response in &mut baseline {
                let safety = &mut response["entry_safety"];
                safety["vi"][vi_key]["registration_revision"] = json!(4);
                safety["vi"][vi_key]["socket"]["generation"] = json!(2);
            }
            if session == "J" {
                // The candidate confirmation is returned only by /vi.
                let candidate = &mut baseline[1]["entry_safety"]["vi"]["krx:005930"];
                candidate["registration_revision"] = json!(4);
                candidate["socket"]["generation"] = json!(2);
            }
            baseline[2]["entry_safety"]["observed_at"] = json!(final_ms);
            let mut final_registration = baseline[2]["entry_safety"]["vi"][vi_key].clone();
            final_registration["socket"]["last_received_at"] = json!(final_ms);
            let mut disconnected = final_registration.clone();
            disconnected["socket"]["connected"] = json!(false);
            disconnected["state"] = json!("unconfirmed");
            disconnected["reason"] = json!("socket_disconnected");
            disconnected["registration_ack_at"] = json!(0);
            disconnected["registration_revision"] = json!(0);
            let mut new_revision = final_registration.clone();
            new_revision["registration_revision"] = json!(5);
            let mut new_generation = final_registration.clone();
            new_generation["socket"]["generation"] = json!(3);
            let mut new_socket = new_generation.clone();
            new_socket["registration_revision"] = json!(5);
            if session == "J" {
                new_socket["registration_ack_at"] = json!(final_ms);
            } else {
                new_socket["last_confirmed_at"] = json!(final_ms);
            }

            for (label, registration, blocked) in [
                ("same registration with newer receive time", final_registration, false),
                ("disconnected", disconnected, true),
                ("new revision on the same socket", new_revision, true),
                ("new socket with the same revision", new_generation, true),
                ("new socket and revision", new_socket, true),
            ] {
                let mut responses = baseline.clone();
                responses[2]["entry_safety"]["vi"][vi_key] = registration;
                let (base, paths, server) = serve_entry_halt_responses(responses).await;
                let mut cycle = EntryHaltCycle::new(&client, &base, "fixture");
                let snapshot = cycle.read(&on, WatchBotMoney::KRW, &buy, X).await.unwrap();
                assert!(matches!(snapshot, Ok(Some(_))), "{session}: {label}: {snapshot:?}");
                let reason = candidate_entry_halt_block_reason(
                    snapshot, &on, &Side::Buy, X, Some("kospi"), final_time,
                );
                assert_eq!(reason.map(|reason| reason.contains("확인")), blocked.then_some(true),
                    "{session}: {label}: {reason:?}");

                let paths = paths.lock().unwrap();
                let reads: Vec<_> = paths.iter().map(|path| path.split('?').next().unwrap()).collect();
                assert_eq!(reads, [
                    "/api/markets/realtime/status",
                    "/api/markets/realtime/vi",
                    "/api/markets/realtime/status",
                ]);
                server.abort();
            }
        }
    }

    #[test]
    fn issue_85_krx_requires_candidate_snapshot_for_current_registration() {
        let on = config("J", true, "", "");
        let block = |wire, code| parse(wire).unwrap().unwrap()
            .buy_block_reason(&on, code, "kospi", at());
        assert_eq!(block(wire(), X), None);
        let mut ack_only = wire();
        ack_only[1]["entry_safety"]["vi"].as_object_mut().unwrap().remove("krx:005930");
        assert!(block(ack_only.clone(), X).is_some(), "another candidate must not verify this one");
        assert_eq!(block(ack_only, Y), None);

        let mut old_snapshot = wire();
        for i in [0, 1] {
            old_snapshot[i]["entry_safety"]["vi"]["krx"]["registration_revision"] = json!(19);
        }
        assert!(block(old_snapshot, X).is_some(), "old snapshot confirmed a new registration");
        let mut damaged = wire();
        damaged[0]["entry_safety"]["vi"]["krx"]["reason"] = json!("damaged_vi_frame");
        assert!(block(damaged, X).is_some(), "snapshot outlived socket damage");
    }

    #[test]
    fn issue_85_unrelated_disconnected_krx_socket_does_not_mask_nxt() {
        let nxt = config("NX", true, "", "");
        let krx = config("J", true, "", "");
        let block = |snapshot, config| parse(snapshot).unwrap().unwrap()
            .buy_block_reason(config, X, "kospi", at());
        let mut snapshot = wire();
        for entry in &mut snapshot {
            let safety = &mut entry["entry_safety"];
            safety["connected"] = json!(false);
            safety["socket_generation"] = json!(6);
            safety["last_received_at"] = json!(0);
            safety["vi"]["krx"]["socket"]["connected"] = json!(false);
            safety["vi"]["krx"]["socket"]["generation"] = json!(6);
            safety["vi"]["nxt:005930"]["socket"]["generation"] = json!(5);
        }
        assert_eq!(block(snapshot.clone(), &nxt), None);
        assert!(block(snapshot.clone(), &krx).is_some());

        let mut stale_vi = snapshot.clone();
        stale_vi[2]["entry_safety"]["vi"]["nxt:005930"]["socket"]["last_received_at"] =
            json!(at().timestamp_millis() - 90_001);
        assert!(block(stale_vi, &nxt).is_some());
        snapshot[1]["entry_safety"]["vi"]["nxt:005930"]["socket"]["connected"] = json!(false);
        assert!(block(snapshot, &nxt).is_some());
    }

    #[test]
    fn market_halt_fields_do_not_gate_candidate_vi() {
        let on = config("J", true, "", "");
        let reason = |snapshot| candidate_entry_halt_block_reason(
            &parse(snapshot), &on, &Side::Buy, X, Some("kospi"), at(),
        );
        for flag in ["temporary_halt", "sidecar", "circuit"] {
            for value in [json!("on"), json!("unknown"), json!(null)] {
                let mut w = wire();
                w[2]["markets"] = json!([{ "axis":"krx", "market":"kospi", "business_date":TODAY }]);
                w[2]["markets"][0][flag] = value;
                w[2]["entry_safety"]["markets"]["krx:kospi"]["state"] = json!("unconfirmed");
                assert_eq!(reason(w.clone()), None, "{flag}");
                w[1]["active"] = json!([{"code":X,"axis":"krx","active":true,"business_date":TODAY}]);
                assert!(reason(w).unwrap().contains("종목 VI"), "{flag}");
            }
        }
    }

    #[test]
    fn nx_vi_overflow_does_not_reach_unrelated_orders_or_candle_freshness() {
        use crate::series_fetch::{freshness::FeedContinuity, minute_coordinate};
        use crate::watch_bot::order_candle_guard::Inputs;

        let mut overflow = wire();
        for index in [0, 1] {
            overflow[index]["entry_safety"]["vi"].as_object_mut().unwrap().remove("nxt:005930");
        }
        let snapshots = [Ok(None), parse(overflow)];
        let jobs = [
            config("NX", false, "selected_session", ""),
            config("NX", true, "selected_session", ""),
        ];
        let coord = minute_coordinate(X, "kospi", "NX").unwrap();
        let now = at();
        let facts = json!({
            "schema_version":1,"observed_at_unix_ms":now.timestamp_millis(),"complete":true,
            "registrations_complete":true,"internal_discard_tracking_complete":true,
            "registrations":[{
                "sink":{"market":"kr","listing_exchange":"kospi","symbol":X,"feed_axis":"nxt",
                    "provider":"kis","tr":"H0NXCNT0","channel":"trade"},
                "owner_id":"nxt-owner","generation_id":"current","registration_revision":3,
                "apply_state":"confirmed","confirmed_at":now - chrono::Duration::minutes(10),
                "discard_count":0,"ended_at":null
            }],
            "generations":[{"generation_id":"current","ended_at":null,"last_read_at":now,"discard_count":0}]
        });
        let mut status = HashMap::from([
            ("bot_demand_state".into(), "ok".into()),
            ("demand_overflow_list_complete".into(), "true".into()),
            ("subscription_facts".into(), facts.to_string()),
            ("minute_boundaries".into(), "[]".into()),
            ("demand_unserved_tuples".into(), "[]".into()),
            ("demand_overflow_tuples".into(), "[]".into()),
        ]);
        let has_continuity = |status: &HashMap<String, String>| {
            FeedContinuity::from_status(status).unwrap().baseline(&coord, now).is_some()
        };
        let mut tuple = json!({"market":"kr","confirmed_listing":"kospi","symbol":X,"market_session":"NX"});
        for (channel, expected) in [(Some("vi"), true), (Some("orderbook"), true), (Some("trade"), false), (None, false)] {
            if let Some(channel) = channel {
                tuple["channel"] = json!(channel);
            } else {
                tuple.as_object_mut().unwrap().remove("channel");
            }
            status.insert("demand_overflow_tuples".into(), json!([tuple]).to_string());
            assert_eq!(has_continuity(&status), expected, "{channel:?}");
        }

        let test_temp = crate::test_temp::TestTempDir::new("rt3-nx-freshness");
        let root = test_temp.path().to_path_buf();
        let day = now.date_naive();
        crate::wts_calendar::write_fixture(&root, vec![
            crate::candle_expectations::tests::ordinary("kr", "krx", day),
            crate::candle_expectations::tests::ordinary("kr", "nxt", day),
        ]);
        let mut decisions = Vec::new();
        for (channel, extra_minutes) in [("vi", 0), ("trade", 0), ("vi", 1)] {
            tuple["channel"] = json!(channel);
            status.insert("demand_overflow_tuples".into(), json!([tuple]).to_string());
            let health = if has_continuity(&status) { Ok(()) } else { Err("continuity_facts_unverified".into()) };
            let ts = (now.timestamp() / 60 - 1 - extra_minutes) * 60;
            let candle = crate::candle::Candle::new(ts, 100.0, 101.0, 99.0, 100.0, 10.0);
            let inputs = Inputs::primary("1m", &[candle], health);
            let fresh = inputs.check(root.to_str().unwrap(), X, "NX", now).is_ok();
            for (job, snapshot) in jobs.iter().zip(snapshots.iter()) {
                for side in [Side::Buy, Side::Sell] {
                    let halt = candidate_entry_halt_block_reason(snapshot, job, &side, X, Some("kospi"), now);
                    decisions.push(fresh && halt.is_none());
                }
            }
        }
        assert_eq!(decisions, [
            true, true, false, true, // VI-only overflow: off BUY/SELL, on BUY/SELL
            false, false, false, false, // trade overflow
            false, false, false, false, // actual stale candle
        ]);
    }

    #[test]
    fn legacy_core_requires_date_keys_and_reduced_budget_before_rollback() {
        // The old consumer checks fixed VI keys plus both listing MKO keys.
        // The prior 41-slot KIS setup reserves 1 desk book, 2 notices and
        // 9 fixed safety registrations (7 after removing the two date keys).
        let permits_legacy_buy = |safety: &super::super::gateway_types::GatewayEntrySafety, markets: &HashMap<String, GatewayEntryConfirmation>, axis: &str| {
            let confirmed = |field: Option<&GatewayEntryConfirmation>| {
                field.is_some_and(|entry| entry.confirmed_at(safety.observed_at))
            };
            safety.is_current(TODAY, at().timestamp_millis())
                && confirmed(safety.vi.get(axis))
                && ["kospi", "kosdaq"].iter().all(|listing| {
                    confirmed(markets.get(&format!("{axis}:{listing}")))
                })
        };
        let mut before = wire()[0]["entry_safety"].clone();
        let legacy_via_ack = before["vi"]["nxt:005930"].clone();
        before["vi"]["krx"] = legacy_via_ack;
        for axis in ["nxt", "unified"] {
            before["vi"][axis] = before["vi"]["krx"].clone();
            for listing in ["kospi", "kosdaq"] {
                before["markets"][format!("{axis}:{listing}")] = before["markets"]["krx:kospi"].clone();
            }
        }
        let mut reduced = before.clone();
        for axis in ["nxt", "unified"] {
            reduced["vi"].as_object_mut().unwrap().remove(axis);
        }
        let covered = |snapshot: Value, ordinary_registrations: usize| {
            let fixed_vi = ["krx", "nxt", "unified"].iter().filter(|axis| snapshot["vi"].get(**axis).is_some()).count();
            let total = fixed_vi + 6 + 1 + 2 + ordinary_registrations;
            let markets = serde_json::from_value(snapshot["markets"].clone()).unwrap();
            let decoded = serde_json::from_value(snapshot).unwrap();
            ["nxt", "unified"].map(|axis| total <= 41 && permits_legacy_buy(&decoded, &markets, axis))
        };
        let baseline = covered(before.clone(), 29);
        assert_eq!(baseline, [true, true]);
        assert_eq!(covered(reduced, 31), [false, false], "fixed VI keys missing");
        assert_eq!(covered(before.clone(), 31), [false, false], "budget not restored");
        assert_eq!(covered(before, 29), baseline);
    }
}

#[cfg(test)]
mod performance_benchmark_tests {
    use super::*;
    use axum::{extract::OriginalUri, routing::get, Json, Router};
    use std::sync::{Arc, Mutex};

    #[tokio::test]
    async fn market_inputs_collect_each_benchmark_once_and_keep_missing_values_absent() {
        let calls = Arc::new(Mutex::new(Vec::new()));
        let captured = calls.clone();
        let app = Router::new().fallback(get(move |uri: OriginalUri| {
            let captured = captured.clone();
            async move {
                let path = uri.0.to_string();
                captured.lock().unwrap().push(path.clone());
                let value = if path.contains("inquire-index-timeprice") {
                    serde_json::json!({"output": {"bstp_nmix_prpr": "2,500.5"}})
                } else if path.ends_with("/SPX") {
                    serde_json::json!({"data": {"t3521OutBlock": {"close": "5,900.25"}}})
                } else if path.ends_with("/COMP") {
                    serde_json::json!({"data": {"t3521OutBlock": {"close": 19000.75}}})
                } else {
                    serde_json::json!({"data": {"t3521OutBlock": {"close": 0}}})
                };
                Json(value)
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let stocks: Vec<WatchBotStock> = serde_json::from_value(serde_json::json!([
            {"code":"005930", "exchange_name":"KOSPI"},
            {"code":"035720", "exchange_name":"KOSDAQ"},
            {"code":"AAPL", "exchange":"NAS"},
            {"code":"IBM", "exchange":"NYS"}
        ])).unwrap();
        let rows: Vec<WatchBotStockRuntime> = stocks.iter().map(|stock| WatchBotStockRuntime {
            code: stock.code.clone(), ..Default::default()
        }).collect();
        let prices = fetch_gateway_benchmark_prices(&reqwest::Client::new(), &base, "b1", "paper", &rows, &stocks).await;
        assert_eq!(prices.len(), 4);
        assert_eq!(prices.get("KOSPI"), Some(&2500.5));
        assert_eq!(prices.get("KOSDAQ"), Some(&2500.5));
        assert_eq!(prices.get("S&P 500"), Some(&5900.25));
        assert_eq!(prices.get("NASDAQ"), Some(&19000.75));
        assert!(!prices.contains_key("Dow Jones"));
        let paths = calls.lock().unwrap();
        assert_eq!(paths.len(), 5, "one quote per required identity, irrespective of stock count");
        assert!(paths.iter().any(|path| path.ends_with("/.DJI")));
        assert!(paths.iter().any(|path| path.contains("FID_INPUT_ISCD=0001")));
        assert!(paths.iter().any(|path| path.contains("FID_INPUT_ISCD=1001")));
        let mut curves = std::collections::BTreeMap::new();
        super::super::analytics::push_benchmark_curve_points(&mut curves, &prices);
        assert_eq!(curves.len(), 4);
        assert_eq!(curves["S&P 500"].values().next(), Some(&5900.25));
        server.abort();
    }
}

#[cfg(test)]
mod b4_tests {
    use super::*;
    use super::super::execution_policy::{execution_capabilities, OrderSubmission};

    #[tokio::test]
    async fn normalized_plan_matches_mock_submit_and_failed_cancel_keeps_pending() {
        let _consent = super::super::tests::MockLiveConsent::enable();
        let fixture = GatewayInputFixture::new();
        let evidence_root = &fixture.root;
        let at = GatewayInputFixture::at();
        use axum::{routing::post, Json, Router};
        use std::sync::{Arc, Mutex};
        let sent = Arc::new(Mutex::new(Vec::<Value>::new()));
        let sink = sent.clone();
        let app = Router::new()
            .route("/internal/watch-bot/order", post(move |Json(body): Json<Value>| {
                let sink = sink.clone();
                async move { sink.lock().unwrap().push(body["order"].clone()); Json(super::super::order_outcome::fixture_accepted("kiwoom", "kt10000", br#"{"return_code":0,"ord_no":"1234567"}"#)) }
            }))
            .route("/api/domestic-stock/order/cancel", post(|| async {
                Json(serde_json::json!({"success":false}))
            }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let client = reqwest::Client::new();
        for requested in [None, Some("market"), Some("default"), Some("limit")] {
            let plan = OrderSubmission::build(execution_capabilities("kiwoom", WatchBotMoney::KRW), requested, 50000.0, true, 0.5).unwrap();
            let request_id = super::super::reconcile::new_attempt_id().unwrap();
            super::super::history::TEST_CANDLE_NOW.scope(at, submit_gateway_live_order(
                evidence_root.to_str().unwrap(), &client, &base, "fixture", "prod", "005930", "fixture", "BUY", 2,
                "kiwoom", plan.order_type(), plan.price as u64, None, 0, None, None,
                GatewayOrderInput { request_id: &request_id, input_until: at.timestamp() + 1 },
            )).await.unwrap();
            let sent = sent.lock().unwrap();
            let wire = sent.last().unwrap();
            assert_eq!(wire["order_type"], plan.order_type());
            assert_eq!(wire["price"], plan.price as u64);
        }
        let us = execution_capabilities("ls", WatchBotMoney::USD);
        let plan = OrderSubmission::build(us, Some("limit"), 12.3456, true, 0.5).unwrap();
        let stock = WatchBotStock { code: "AAPL".into(), ..Default::default() };
        let wire = overseas_submission_payload(&stock, "BUY", 2, plan, "regular", "NASD").unwrap();
        assert_eq!(wire["ORD_DVSN"], "00");
        assert_eq!(wire["OVRS_ORD_UNPR"], format!("{:.4}", plan.price));
        let market = OrderSubmission::build(execution_capabilities("kis", WatchBotMoney::KRW), None, 100.0, true, 0.5).unwrap();
        assert!(overseas_submission_payload(&stock, "BUY", 2, market, "regular", "NASD").is_err());
        assert!(cancel_gateway_broker_stop(evidence_root.to_str().unwrap(), &client, &base, "fixture", "prod", "kiwoom", "mock", "005930", 2, "").await.is_err());
        assert_eq!(sent.lock().unwrap().len(), 4);
        server.abort();
    }

    #[tokio::test]
    async fn stored_market_requests_and_protective_exit_keep_legacy_overseas_payload() {
        use axum::{routing::post, Json, Router};
        use super::super::execution_types::OrderDecision;
        use crate::kis_rest::Side;
        use std::sync::{Arc, Mutex};

        let sent = Arc::new(Mutex::new(Vec::<Value>::new()));
        let sink = sent.clone();
        let app = Router::new().route("/order", post(move |Json(body): Json<Value>| {
            let sink = sink.clone();
            async move {
                sink.lock().unwrap().push(body);
                Json(super::super::order_outcome::fixture_accepted("kiwoom", "kt10000", br#"{"return_code":0,"ord_no":"1234567"}"#))
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}/order", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let client = reqwest::Client::new();
        for requested in [Some("market"), None, Some("default")] {
            // Deserialize saved jobs too: evaluation does not normalize them
            // through the upsert API. None exercises serde's missing default.
            let mut stored = serde_json::json!({
                "id":"fixture", "name":"fixture", "strategy_name":"fixture",
                "execution_provider":"ls", "protective_stop_price":13.0,
                "stocks":[{"code":"AAPL","exchange":"NAS"}],
            });
            if let Some(requested) = requested {
                stored["order_price_type"] = requested.into();
            }
            let config: WatchBotJobConfig = serde_json::from_value(stored).unwrap();
            let capabilities = execution_capabilities(&config.execution_provider, WatchBotMoney::USD);
            capabilities.validate_policy(&config.execution_policy).unwrap();
            let reason = super::super::execution_quality::protective_exit_reason(
                2, 12.3456, config.protective_stop_price, None,
            );
            assert!(reason.is_some());
            let exit = super::super::evaluation::protection_order_decision(
                &WatchBotStockRuntime::default(), &[], OrderDecision::None, "",
                &Default::default(), None, 2, true, false, reason, None,
            );
            let OrderDecision::Ready { side: Side::Sell, quantity, signal_label: "PROTECTIVE_SELL", .. } = exit else {
                panic!("protective exit must remain ready");
            };
            for (side, quantity, expected_price) in [("BUY", 2, "12.4074"), ("SELL", quantity, "12.2838")] {
                let plan = OrderSubmission::build(capabilities, config.order_price_type.as_deref(),
                    12.3456, side == "BUY", config.limit_slippage_cap_pct.unwrap_or(0.5)).unwrap();
                assert_eq!(plan.order_type(), "limit");
                let payload = overseas_submission_payload(&config.stocks[0], side, quantity, plan, "regular", "NASD").unwrap();
                // Frozen payload from the pre-233f5f9a marketable-limit behavior.
                let expected = serde_json::json!({
                    "OVRS_EXCG_CD":"NASD", "PDNO":"AAPL", "ORD_QTY":"2",
                    "OVRS_ORD_UNPR":expected_price, "ORD_DVSN":"00",
                    "ORD_SVR_DVSN_CD":"0", "CTAC_TLNO":"", "MGCO_APTM_ODNO":"",
                    "SLL_TYPE":if side == "SELL" {"00"} else {""},
                    "ord_dv":if side == "SELL" {"sell"} else {"buy"},
                    "order_dv":if side == "SELL" {"sell"} else {"buy"}, "session":"regular",
                });
                assert_eq!(payload, expected);
                // Exercise the production payload's JSON wire boundary against
                // loopback only, independent of today's live session clock.
                client.post(&url).json(&payload).send().await.unwrap().error_for_status().unwrap();
                assert_eq!(sent.lock().unwrap().last(), Some(&expected));
            }
        }
        assert_eq!(sent.lock().unwrap().len(), 6);
        assert!(OrderSubmission::build(execution_capabilities("ls", WatchBotMoney::USD),
            Some("limit"), f64::NAN, false, 0.5).is_err());
        assert_eq!(sent.lock().unwrap().len(), 6, "missing limit price cannot submit a market fallback");
        server.abort();
    }
}

/// The N21 service verifies the account and operation against its durable
/// registration. HTTP errors are never an order disposition.
pub(in crate::watch_bot) struct StopGateway<'a> {
    pub state: &'a crate::state::EngineState,
    pub user_id: &'a str,
    pub mode: &'a str,
    pub provider: &'a str,
    pub profile: &'a str,
    pub account: &'a str,
    pub job_id: &'a str,
}

struct KisStopConnection<'a> {
    transport: &'a crate::kis_rest::OrderTransport,
    credentials: &'a crate::kis_rest::Credentials,
    account: String,
    product_code: String,
}

impl StopGateway<'_> {
    pub(in crate::watch_bot) fn scope(&self, symbol: &str, date: &str) -> String {
        serde_json::json!([self.user_id, self.job_id, self.provider, self.profile, self.account, symbol, date]).to_string()
    }

    pub(in crate::watch_bot) async fn request(
        &self, action: &str, mut payload: Value,
    ) -> Result<reqwest::Response, String> {
        payload["endpoint"] = Value::from(action);
        let raw = serde_json::to_vec(&payload).map_err(|error| error.to_string())?;
        let signature = crate::order_execution_window::sign_gateway_order_input(&raw)
            .map_err(|_| "보호 주문 내부 인증을 사용할 수 없습니다".to_string())?;
        self.state.http
            .post(format!("{}/internal/watch-bot/stop/{action}", self.state.gateway_internal_url.trim_end_matches('/')))
            .header("X-User-Id", sanitize_user_id(self.user_id))
            .header("X-Trade-Mode", self.mode)
            .header("X-Execution-Broker", self.provider)
            .header("X-Execution-Profile", self.profile)
            .header("Content-Type", "application/json")
            .header("X-Order-Input-Signature", signature)
            .body(raw)
            .send().await.map_err(|error| error.to_string())
    }

    pub(in crate::watch_bot) async fn read<T: serde::de::DeserializeOwned>(
        &self, action: &str, payload: Value,
    ) -> Result<T, String> {
        if action == "reconcile" && self.provider == "kis" {
            self.recover_kis_receipt(&payload).await?;
        }
        self.request(action, payload).await?
            .error_for_status().map_err(|error| error.to_string())?
            .json().await.map_err(|error| error.to_string())
    }

    pub(in crate::watch_bot) async fn dispatch(&self, purpose: &str, payload: Value) -> Result<Value, String> {
        if self.provider == "kis" {
            let root = std::path::Path::new(&self.state.data_root);
            let auth = self.state.auth.as_ref().ok_or("KIS execution account unavailable")?;
            let (account, product_code) = auth.config().account_for(crate::kis_rest::Mode::Prod);
            if account != self.account || account.is_empty() {
                return Err("KIS execution account mismatch".into());
            }
            let credentials = auth.credentials(crate::kis_rest::Mode::Prod, "execution")
                .await.map_err(|error| super::order_outcome::from_anyhow(root, error))?;
            let connection = KisStopConnection {
                transport: crate::kis_rest::OrderTransport::production(),
                credentials: &credentials, account, product_code,
            };
            return self.dispatch_kis(purpose, payload, connection).await;
        }
        self.dispatch_gateway(purpose, payload).await
    }

    async fn dispatch_gateway(&self, purpose: &str, payload: Value) -> Result<Value, String> {
        let bytes = self.request(purpose, payload).await?
            .bytes().await.map_err(|error| error.to_string())?;
        super::order_outcome::receive(std::path::Path::new(&self.state.data_root), &bytes)
    }

    pub(in crate::watch_bot) async fn record_exit_no_send(
        &self, operation: &str, scope: Value, proof: Value,
    ) -> Result<(), String> {
        let receipt: Value = self.read("receipt", serde_json::json!({
            "scope": scope, "operation_id": operation, "receipt": proof,
        })).await?;
        if receipt["operation_id"] != operation || receipt["scope"] != scope {
            return Err("보호 주문 미전송 기록 불일치".into());
        }
        Ok(())
    }

    async fn publish_kis_receipt(&self, identity: &Value, receipt: &Value) -> Result<(), String> {
        let ack: Value = self.request("receipt", serde_json::json!({
            "scope": identity["scope"], "operation_id": identity["operation_id"], "receipt": receipt,
        })).await?.error_for_status().map_err(|error| error.to_string())?
            .json().await.map_err(|error| error.to_string())?;
        if ack["scope"] != identity["scope"] || ack["operation_id"] != identity["operation_id"] {
            return Err("보호 주문 영수증 기록 불일치".into());
        }
        Ok(())
    }

    fn kis_receipt_path(&self, identity: &Value) -> std::path::PathBuf {
        use sha2::Digest;
        let scope = &identity["scope"];
        let operation = &identity["operation_id"];
        let digest = sha2::Sha256::digest(format!("{scope}\n{operation}").as_bytes());
        std::path::Path::new(&self.state.data_root)
            .join("order-reconcile-receipts").join(format!("{digest:x}.json"))
    }

    async fn recover_kis_receipt(&self, identity: &Value) -> Result<(), String> {
        let path = self.kis_receipt_path(identity);
        match std::fs::symlink_metadata(&path) {
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(()),
            Err(error) => return Err(error.to_string()),
            Ok(_) => {}
        }
        let raw = crate::n18_supervised::private_read(&path, 8 << 20)
            .map_err(|error| error.to_string())?;
        let receipt = crate::order_response::read_wire_value(&raw).map_err(|error| error.to_string())?;
        self.publish_kis_receipt(identity, &receipt).await?;
        if let Err(error) = std::fs::remove_file(path) {
            if error.kind() != std::io::ErrorKind::NotFound {
                tracing::warn!(%error, "published KIS stop receipt could not be removed locally");
            }
        }
        Ok(())
    }

    async fn dispatch_kis(
        &self, purpose: &str, payload: Value, connection: KisStopConnection<'_>,
    ) -> Result<Value, String> {
        let root = std::path::Path::new(&self.state.data_root);
        let result = super::order_outcome::native(root, self.kis_stop_wire(purpose, &payload, connection).await);
        let receipt = match &result {
            Ok(value) => value.clone(),
            Err(error) => {
                let Ok(receipt) = crate::n18_order_guard::strict_json(error.as_bytes()) else {
                    return result;
                };
                receipt
            }
        };
        if let Err(error) = self.publish_kis_receipt(&payload, &receipt).await {
            tracing::warn!(%error, "KIS stop receipt publication failed");
            if let Some(pending) = pending_kis_receipt(&receipt) {
                let path = self.kis_receipt_path(&payload);
                let raw = serde_json::to_vec(&receipt).map_err(|error| error.to_string())?;
                match crate::n18_supervised::private_dir(path.parent().expect("receipt directory"))
                    .and_then(|()| crate::n18_supervised::exclusive(&path, &raw))
                {
                    Ok(()) => return Err(pending.error_json().to_string()),
                    Err(save_error) => tracing::error!(%save_error, "KIS stop receipt recovery storage failed"),
                }
                return Err(crate::order_response::ResponseError::new(pending, raw).json_with_evidence(root).to_string());
            }
            return Err(error);
        }
        result
    }

    fn kis_egress<'a>(&'a self, payload: &'a Value) -> crate::kis_rest::StopEgress<'a> {
        Box::pin(async move {
            let confirmed = self.read::<Value>("egress", payload.clone()).await
                .map_err(anyhow::Error::msg)?;
            anyhow::ensure!(confirmed["operation_id"] == payload["operation_id"]
                && confirmed["scope"] == payload["scope"], "KIS stop egress identity mismatch");
            Ok(())
        })
    }

    async fn kis_stop_wire(
        &self, purpose: &str, payload: &Value, connection: KisStopConnection<'_>,
    ) -> anyhow::Result<Value> {
        use anyhow::Context;
        use crate::kis_rest::{self, CancelRequest, OrderRequest, Side};
        let KisStopConnection { transport, credentials, account, product_code } = connection;
        let now = super::order_candle_guard::now();
        let today = now.with_timezone(&chrono_tz::Asia::Seoul).format("%Y%m%d").to_string();
        anyhow::ensure!(
            payload["trading_date"].as_str() == Some(today.as_str()),
            "KIS stop trading date mismatch"
        );
        let persist = self.kis_egress(payload);
        let until = payload["input_valid_until_utc"].as_i64();
        if matches!(purpose, "dependent_stop_cancel" | "orphan_cancel") {
            let stop = &payload["stop"];
            let req = CancelRequest {
                _mode: "prod".into(), account, product_code,
                krx_fwdg_ord_orgno: stop["organization_no"].as_str().context("KIS stop organization unavailable")?.into(),
                orgn_odno: stop["order_no"].as_str().context("KIS stop order number unavailable")?.into(),
                excg_id: stop["venue"].as_str().context("KIS stop venue unavailable")?.into(),
                ord_dvsn: kis_rest::kis_stop_ord_dvsn(), rvse_cncl_dvsn_cd: "02".into(),
                qty_all_ord_yn: "Y".into(), qty: 0, price: 0,
            };
            if purpose == "dependent_stop_cancel" && until.is_none_or(|end| end <= 0) {
                return Err(crate::n18_order_guard::input_denial(false));
            }
            return transport.submit_cancel_with_input_window(credentials, &req, until, persist).await;
        }
        let cndt_pric = payload["trigger_price"].as_u64();
        let ord_dvsn = if cndt_pric.is_some() {
            kis_rest::kis_stop_ord_dvsn()
        } else {
            payload["order_division"].as_str().context("KIS exit order division unavailable")?.into()
        };
        let order = OrderRequest {
            _mode: "prod".into(), account, product_code,
            code: payload["symbol"].as_str().context("KIS stop symbol unavailable")?.into(),
            side: Side::Sell,
            qty: payload["quantity"].as_u64().context("KIS stop quantity unavailable")?,
            price: payload["limit_price"].as_u64().context("KIS stop limit price unavailable")?,
            ord_dvsn, cndt_pric,
            excg_id: payload["venue"].as_str().context("KIS stop venue unavailable")?.into(),
        };
        let window = kis_rest::order_execution_window(&self.state.data_root, &order, now)?;
        let window = match purpose {
            "stop_restore" => window.for_stop_restore(),
            "decision_input" => window.with_input_validity(until.ok_or_else(|| crate::n18_order_guard::input_denial(false))?),
            _ => return Err(crate::n18_order_guard::invalid()),
        };
        transport.submit_registered_stop_order(credentials, &order, window, persist).await
    }
}

fn pending_kis_receipt(receipt: &Value) -> Option<crate::order_response::Decision> {
    use super::order_outcome::Outcome;
    let decision = match super::order_outcome::outcome(receipt) {
        Outcome::Accepted(mut decision) => {
            decision.received_order_id = std::mem::take(&mut decision.order_id);
            decision
        }
        Outcome::Rejected(decision) => decision,
        Outcome::Unknown => {
            // native() already projected the producer's unknown result here.
            let decision: crate::order_response::Decision =
                serde_json::from_value(receipt["order_response"].clone()).ok()?;
            if !decision.supported()
                || decision.outcome != crate::order_response::UNKNOWN
                || !decision.identifier_valid
                || decision.invalid_identifier
                || decision.received_order_id.is_empty()
            {
                return None;
            }
            decision
        }
        Outcome::NotSent => return None,
    };
    let mut pending = decision.unproven();
    pending.reason = "stop_receipt_unavailable".into();
    Some(pending)
}

#[cfg(test)]
mod kis_stop_wire_tests {
    use super::*;
    use crate::kis_rest::{self, OrderRequest, Side};
    use crate::n18_order_guard::ExecutionWindow;
    use crate::watch_bot::{history::TEST_CANDLE_NOW, tests::MockLiveConsent};
    use std::os::unix::fs::PermissionsExt;
    use std::path::{Path, PathBuf};
    use std::process::{Child, Command, Stdio};
    use std::sync::{
        atomic::{AtomicI64, AtomicUsize, Ordering},
        Arc, Mutex,
    };
    use std::time::Duration;

    struct FixtureRoot(PathBuf);
    impl Drop for FixtureRoot {
        fn drop(&mut self) {
            let ledger = self.0.join("gateway/order-reconcile");
            if ledger.is_dir() {
                let _ = std::fs::set_permissions(ledger, std::fs::Permissions::from_mode(0o700));
            }
            let _ = std::fs::remove_dir_all(&self.0);
        }
    }

    struct Handle(Child);
    impl Drop for Handle {
        fn drop(&mut self) {
            let _ = self.0.kill();
            let _ = self.0.wait();
        }
    }

    fn start_gateway_peer(root: &Path, selected: &str, root_env: &str) -> Handle {
        let module = Path::new(env!("CARGO_MANIFEST_DIR")).join("../api-gateway-go");
        let exe = root.join("gateway-fixture");
        let compile = Command::new("go")
            .current_dir(&module)
            .args(["test", "-p", "1", "-c", "./handlers", "-o"])
            .arg(&exe)
            .output()
            .unwrap();
        assert!(
            compile.status.success(),
            "{}",
            String::from_utf8_lossy(&compile.stderr)
        );
        let output = std::fs::File::create(root.join("gateway.log")).unwrap();
        Handle(
            Command::new(exe)
                .current_dir(module)
                .args(["-test.run", selected])
                .env(root_env, root)
                .stdin(Stdio::null())
                .stdout(output.try_clone().unwrap())
                .stderr(output)
                .spawn()
                .unwrap(),
        )
    }

    struct KeyEnv(Option<std::ffi::OsString>);
    impl Drop for KeyEnv {
        fn drop(&mut self) {
            if let Some(value) = self.0.take() {
                std::env::set_var("FILL_STREAM_SECRET_FILE", value);
            } else {
                std::env::remove_var("FILL_STREAM_SECRET_FILE");
            }
        }
    }

    #[tokio::test]
    async fn kis_stop_wire_uses_durable_gateway_egress_and_preserves_receipts() {
        let _consent = MockLiveConsent::enable();
        let now = chrono::DateTime::parse_from_rfc3339("2026-10-06T10:00:00+09:00")
            .unwrap()
            .with_timezone(&Utc);
        let root = FixtureRoot(std::env::temp_dir().join(format!(
            "kis-stop-wire-{}-{}",
            std::process::id(),
            Utc::now().timestamp_nanos_opt().unwrap()
        )));
        std::fs::create_dir_all(root.0.join("shared")).unwrap();
        std::fs::write(
            root.0.join("shared/wts-calendar.json"),
            include_bytes!("../../../contracts/fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let secret = root.0.join("fixture-key");
        std::fs::write(&secret, [b'k'; 64]).unwrap();
        let _secret = KeyEnv(std::env::var_os("FILL_STREAM_SECRET_FILE"));
        std::env::set_var("FILL_STREAM_SECRET_FILE", &secret);

        let mut peer = start_gateway_peer(
            &root.0, "^TestKisStopEgressServer$", "WTS_KIS_STOP_FIXTURE_ROOT",
        );
        let ready = tokio::time::timeout(Duration::from_secs(10), async {
            loop {
                if let Ok(raw) = std::fs::read(root.0.join("gateway-ready.json")) {
                    break serde_json::from_slice::<Value>(&raw).unwrap();
                }
                assert!(
                    peer.0.try_wait().unwrap().is_none(),
                    "gateway fixture exited: {}",
                    std::fs::read_to_string(root.0.join("gateway.log")).unwrap()
                );
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .unwrap();
        let address: std::net::SocketAddr = ready["address"].as_str().unwrap().parse().unwrap();
        assert!(address.ip().is_loopback());

        let ledger = root.0.join("gateway/order-reconcile");
        let orders = Arc::new(Mutex::new(Vec::<(String, Value)>::new()));
        let fail_receipt = Arc::new(AtomicUsize::new(0));
        let hash_requests = Arc::new(AtomicUsize::new(0));
        let app = axum::Router::new().fallback({
            let orders = orders.clone();
            let fail_receipt = fail_receipt.clone();
            let hash_requests = hash_requests.clone();
            let ledger = ledger.clone();
            move |request: axum::extract::Request| {
                let (orders, fail_receipt, ledger) = (orders.clone(), fail_receipt.clone(), ledger.clone());
                let hash_requests = hash_requests.clone();
                async move {
                    if request.uri().path() == "/uapi/hashkey" {
                        hash_requests.fetch_add(1, Ordering::SeqCst);
                        panic!("unexpected KIS hashkey request");
                    }
                    assert!(!request.headers().contains_key("hashkey"));
                    assert_eq!(request.method(), reqwest::Method::POST);
                    let (parts, body) = request.into_parts();
                    let raw = axum::body::to_bytes(body, 65_536).await.unwrap();
                    let command = serde_json::from_slice::<Value>(&raw).unwrap();
                    assert!(matches!(parts.uri.path(), p if p == kis_rest::order_path() || p == kis_rest::cancel_path()));
                    let tr = parts.headers["tr_id"].to_str().unwrap().to_owned();
                    orders.lock().unwrap().push((tr, command));
                    let receipt_failure = fail_receipt.swap(0, Ordering::SeqCst);
                    if receipt_failure != 0 {
                        std::fs::set_permissions(ledger, std::fs::Permissions::from_mode(0o500)).unwrap();
                    }
                    if receipt_failure == 2 {
                        // A failure code with a valid identifier is contradictory.
                        return axum::Json(serde_json::json!({"rt_cd":"1","output":{"ODNO":"0000000018"}}));
                    }
                    axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"0000000017","KRX_FWDG_ORD_ORGNO":"06010"}}))
                }
            }
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let broker = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let send_clock = Arc::new(AtomicI64::new(now.timestamp()));
        let clock = send_clock.clone();
        let (transport, client, credentials) = kis_rest::loopback_order_transport(
            &broker,
            Arc::new(move || chrono::DateTime::from_timestamp(clock.load(Ordering::SeqCst), 0).unwrap()),
        ).unwrap();
        let mut engine =
            crate::series_fetch::tests::n7f_test_state(&root.0, &format!("http://{address}"));
        engine.http = client.clone();
        let gateway = StopGateway {
            state: &engine,
            user_id: "fixture",
            mode: "prod",
            provider: "kis",
            profile: "prod",
            account: "12345678",
            job_id: "job",
        };
        let connection = || KisStopConnection {
            transport: &transport,
            credentials: &credentials,
            account: "12345678".into(),
            product_code: "01".into(),
        };
        let commands = &ready["commands"];

        TEST_CANDLE_NOW
            .scope(now, async {
                let result = gateway
                    .dispatch_kis("stop_restore", commands["restore"].clone(), connection())
                    .await;
                {
                    let captured = orders.lock().unwrap();
                    assert_eq!(captured.len(), 1);
                    let (tr, wire) = &captured[0];
                    assert_eq!(tr, "TTTC0011U");
                    assert_eq!(wire["ORD_DVSN"], "22");
                    assert_eq!(wire["EXCG_ID_DVSN_CD"], "KRX");
                    assert_eq!(wire["ORD_QTY"], "5");
                    assert_eq!(wire["CNDT_PRIC"], "93");
                    assert_eq!(wire["ORD_UNPR"], "92");
                }
                let replay = gateway
                    .dispatch_kis("stop_restore", commands["restore"].clone(), connection())
                    .await;
                assert_eq!(
                    orders.lock().unwrap().len(),
                    1,
                    "duplicate egress reached physical POST"
                );
                assert!(replay.is_err());
                assert_eq!(
                    super::super::order_outcome::accepted_order_id(&result.unwrap()).as_deref(),
                    Some("0000000017")
                );

                std::fs::set_permissions(&ledger, std::fs::Permissions::from_mode(0o500)).unwrap();
                let denied = gateway
                    .dispatch_kis(
                        "stop_restore",
                        commands["storage-failure"].clone(),
                        connection(),
                    )
                    .await;
                std::fs::set_permissions(&ledger, std::fs::Permissions::from_mode(0o700)).unwrap();
                assert_eq!(
                    orders.lock().unwrap().len(),
                    1,
                    "attempt persistence failure reached physical POST"
                );
                assert!(denied.is_err());

                let invalid_kind = gateway
                    .dispatch_kis(
                        "stop_restore",
                        commands["invalid-kind"].clone(),
                        connection(),
                    )
                    .await;
                assert_eq!(
                    orders.lock().unwrap().len(),
                    1,
                    "non-stop restore order reached physical POST"
                );
                assert_eq!(
                    crate::watch_bot::model::broker_stop::denial(&invalid_kind.unwrap_err())
                        .as_deref(),
                    Some("order_input_unavailable")
                );

                // Supply a session window on purpose to exercise the final N18
                // venue restriction independently of earlier calendar admission.
                let invalid_venue = OrderRequest {
                    _mode: "prod".into(),
                    account: "12345678".into(),
                    product_code: "01".into(),
                    code: "005930".into(),
                    side: Side::Sell,
                    qty: 5,
                    price: 92,
                    ord_dvsn: "22".into(),
                    cndt_pric: Some(93),
                    excg_id: "NXT".into(),
                };
                let rejected = transport
                    .submit_registered_stop_order(
                        &credentials,
                        &invalid_venue,
                        ExecutionWindow::new(now.timestamp() - 1, now.timestamp() + 60)
                            .for_stop_restore(),
                        gateway.kis_egress(&commands["invalid-wire"]),
                    )
                    .await;
                assert_eq!(
                    orders.lock().unwrap().len(),
                    1,
                    "NXT restore reached physical POST"
                );
                assert_eq!(
                    rejected
                        .unwrap_err()
                        .downcast_ref::<crate::n18_order_guard::Denial>()
                        .unwrap()
                        .code,
                    "order_input_unavailable"
                );

                // Advance time only after the gateway durably marks the attempt.
                let restore = OrderRequest {
                    excg_id: "KRX".into(),
                    ..invalid_venue
                };
                let persist = gateway.kis_egress(&commands["storage-failure"]);
                let expired = transport
                    .submit_registered_stop_order(
                        &credentials,
                        &restore,
                        ExecutionWindow::new(now.timestamp() - 1, now.timestamp() + 1)
                            .for_stop_restore(),
                        Box::pin(async {
                            persist.await?;
                            send_clock.store(now.timestamp() + 1, Ordering::SeqCst);
                            Ok(())
                        }),
                    )
                    .await
                    .unwrap_err();
                let denial = expired.downcast_ref::<crate::n18_order_guard::Denial>().unwrap();
                assert_eq!(denial.code, "order_session_ended");
                assert!(!denial.sent);
                assert_eq!(send_clock.swap(now.timestamp(), Ordering::SeqCst), now.timestamp() + 1);
                assert_eq!(orders.lock().unwrap().len(), 1, "expired restore reached POST");

                for (failure, id, field, outcome, order) in [
                    (
                        1,
                        "receipt-failure",
                        "_order_response",
                        "accepted",
                        "0000000017",
                    ),
                    (
                        2,
                        "unknown-receipt-failure",
                        "order_response",
                        "outcome_unknown",
                        "0000000018",
                    ),
                ] {
                    let command = &commands[id];
                    fail_receipt.store(failure, Ordering::SeqCst);
                    let pending = gateway
                        .dispatch_kis("stop_restore", command.clone(), connection())
                        .await
                        .unwrap_err();
                    std::fs::set_permissions(&ledger, std::fs::Permissions::from_mode(0o700))
                        .unwrap();
                    let pending: Value = serde_json::from_str(&pending).unwrap();
                    assert_eq!(pending["code"], "stop_receipt_unavailable");
                    assert_eq!(pending["received_order_id"], order);
                    assert!(gateway.kis_receipt_path(command).is_file());
                    let observation: Value = gateway
                        .read(
                            "reconcile",
                            serde_json::json!({
                                "scope": command["scope"], "operation_id": id,
                            }),
                        )
                        .await
                        .unwrap();
                    let decision = &observation["receipt"][field];
                    assert_eq!(decision["outcome"], outcome);
                    assert_eq!(decision["received_order_id"], order);
                    assert!(!gateway.kis_receipt_path(command).exists());
                    assert_eq!(
                        orders.lock().unwrap().len(),
                        failure + 1,
                        "receipt recovery resubmitted the stop"
                    );
                }

                gateway
                    .dispatch_kis(
                        "dependent_stop_cancel",
                        commands["cancel"].clone(),
                        connection(),
                    )
                    .await
                    .unwrap();
                let captured = orders.lock().unwrap();
                assert_eq!(captured.len(), 4);
                assert_eq!(hash_requests.load(Ordering::SeqCst), 0);
                assert_eq!(captured[3].0, kis_rest::cancel_tr_id(kis_rest::Mode::Prod));
                assert_eq!(captured[3].1["ORGN_ODNO"], "0000011");
            })
            .await;
        server.abort();
    }

    #[tokio::test]
    async fn minute_decision_59_blocked_after_adapter_wait_00_across_adapters() {
        let _consent = MockLiveConsent::enable();
        let fixture = GatewayInputFixture::new();
        let mut peer = start_gateway_peer(
            &fixture.root, "^TestWave2GatewayLoopbackPeer$", "WTS_WAVE2_PEER_ROOT",
        );
        let ready_path = fixture.root.join("wave2-ready");
        let address = tokio::time::timeout(Duration::from_secs(10), async {
            loop {
                if let Ok(raw) = std::fs::read_to_string(&ready_path) {
                    break raw.parse::<std::net::SocketAddr>().unwrap();
                }
                assert!(peer.0.try_wait().unwrap().is_none(), "gateway fixture exited: {}",
                    std::fs::read_to_string(fixture.root.join("gateway.log")).unwrap());
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        }).await.unwrap();
        assert!(address.ip().is_loopback());
        let gateway = format!("http://{address}");
        let client = reqwest::Client::builder().no_proxy().build().unwrap();
        let at = chrono::DateTime::parse_from_rfc3339("2026-10-06T15:45:59+09:00")
            .unwrap().with_timezone(&Utc);
        let input_until = at.timestamp() + 1;
        let data_root = fixture.root.to_str().unwrap();
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"fixture","name":"fixture","strategy_name":"fixture","market_session":"J"
        })).unwrap();
        let order = serde_json::json!({"venue":"KRX"});
        let end = chrono::DateTime::parse_from_rfc3339("2026-10-06T16:00:00+09:00")
            .unwrap().timestamp();
        assert!(crate::order_execution_window::for_gateway(data_root, "kr", "kis", &order, at).is_err());

        let mut sent = 0;
        for provider in ["kiwoom", "ls"] {
            let window = crate::order_execution_window::for_gateway(data_root, "kr", provider, &order, at).unwrap();
            assert_eq!(window.end_utc, end);
            assert_eq!(window.with_input_validity(input_until)
                .expiry_code(chrono::DateTime::from_timestamp(input_until, 0).unwrap()),
                Some("order_input_expired"));

            for mode in ["inside", "late", "closed"] {
                let initial: Value = client.post(format!("{gateway}/fixture/{mode}"))
                    .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
                assert_eq!(initial["posts"], sent);
                let request = super::super::reconcile::new_attempt_id().unwrap();
                let result = TEST_CANDLE_NOW.scope(at, submit_gateway_live_order(
                    data_root, &client, &gateway, "fixture", "prod", "005930", "fixture", "SELL",
                    5, provider, "limit", 92, Some("KRX"), 0, Some(&config), None,
                    GatewayOrderInput { request_id: &request, input_until },
                )).await;
                match mode {
                    "inside" => {
                        assert!(result.is_ok(), "{provider}: {result:?}");
                        sent += 1;
                    }
                    "late" => assert_eq!(crate::watch_bot::model::broker_stop::denial(&result.unwrap_err()).as_deref(),
                        Some("order_input_expired"), "{provider}"),
                    _ => assert_eq!(crate::watch_bot::model::broker_stop::denial(&result.unwrap_err()).as_deref(),
                        Some("order_session_unavailable"), "{provider}"),
                }
                let actual: Value = client.post(format!("{gateway}/fixture/inside"))
                    .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
                assert_eq!(actual["posts"], sent, "{provider}/{mode}");
            }
        }

        let at = GatewayInputFixture::at();
        for mode in ["regular-inside", "regular-late"] {
            client.post(format!("{gateway}/fixture/{mode}"))
                .send().await.unwrap().error_for_status().unwrap();
            let request = super::super::reconcile::new_attempt_id().unwrap();
            let result = TEST_CANDLE_NOW.scope(at, submit_gateway_live_order(
                data_root, &client, &gateway, "fixture", "prod", "005930", "fixture", "SELL",
                5, "toss", "limit", 92, None, 0, None, None,
                GatewayOrderInput { request_id: &request, input_until: at.timestamp() + 1 },
            )).await;
            if mode == "regular-inside" {
                result.unwrap();
                sent += 1;
            } else {
                assert_eq!(crate::watch_bot::model::broker_stop::denial(&result.unwrap_err()).as_deref(),
                    Some("order_input_expired"));
            }
            let actual: Value = client.post(format!("{gateway}/fixture/inside"))
                .send().await.unwrap().error_for_status().unwrap().json().await.unwrap();
            assert_eq!(actual["posts"], sent, "Toss/{mode}");
        }

        // The ordinary typed KIS order constrains the real last-Do guard.
        let posts = Arc::new(AtomicUsize::new(0));
        let app = axum::Router::new().fallback({
            let posts = posts.clone();
            move |req: axum::extract::Request| {
                let posts = posts.clone();
                async move {
                    posts.fetch_add(1, Ordering::SeqCst);
                    assert_ne!(req.uri().path(), "/uapi/hashkey");
                    assert_eq!(req.uri().path(), kis_rest::order_path());
                    assert!(!req.headers().contains_key("hashkey"));
                    axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"0000000017"}}))
                }
            }
        });
        let socket = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let broker = format!("http://{}", socket.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(socket, app).await.unwrap() });
        let mut order = OrderRequest {
            _mode:"prod".into(), account:"12345678".into(), product_code:"01".into(),
            code:"005930".into(), side:Side::Buy, qty:5, price:92,
            ord_dvsn:"00".into(), cndt_pric:None, excg_id:"KRX".into(),
        };
        for (kind, side, trigger) in [("00", Side::Buy, None), ("22", Side::Sell, Some(93))] {
            order.ord_dvsn = kind.into();
            order.side = side;
            order.cndt_pric = trigger;
            let window = kis_rest::order_execution_window(data_root, &order, at).unwrap()
                .with_input_validity(at.timestamp() + 1);
            assert!(kis_rest::order_execution_window(data_root, &order,
                chrono::DateTime::parse_from_rfc3339("2026-10-06T15:45:59+09:00")
                    .unwrap().with_timezone(&Utc)).is_err());
            for expire in [false, true] {
                let clock = AtomicI64::new(at.timestamp());
                let next = at.timestamp() + i64::from(expire);
                let clock = Arc::new(move || {
                    chrono::DateTime::from_timestamp(clock.swap(next, Ordering::SeqCst), 0).unwrap()
                });
                let before = posts.load(Ordering::SeqCst);
                let result = kis_rest::submit_order_in_window_at_loopback(&broker, clock, &order, window).await;
                if expire {
                    assert_eq!(posts.load(Ordering::SeqCst), before,
                        "KIS {kind} reached POST after input expiration");
                    assert_eq!(result.unwrap_err().downcast_ref::<crate::n18_order_guard::Denial>().unwrap().code,
                        "order_input_expired");
                } else {
                    result.unwrap();
                    assert_eq!(posts.load(Ordering::SeqCst), before + 1);
                }
            }
        }
        server.abort();
    }

    #[test]
    fn overseas_broker_window_gate_blocks_kiwoom_settlement_gap() {
        let at = |s: &str| chrono::DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        assert!(super::overseas_broker_window_gate("kiwoom", at("2026-12-07T20:15:00-05:00")).is_err());
        assert!(super::overseas_broker_window_gate("kiwoom", at("2026-12-07T20:00:00-05:00")).is_err());
        assert!(super::overseas_broker_window_gate("kiwoom", at("2026-12-07T20:29:59-05:00")).is_err());
        assert!(super::overseas_broker_window_gate("kiwoom", at("2026-12-07T20:30:00-05:00")).is_ok());
        assert!(super::overseas_broker_window_gate("kiwoom", at("2026-12-07T19:59:59-05:00")).is_ok());
        // 미등록 브로커는 fail-closed.
        assert!(super::overseas_broker_window_gate("unknown", at("2026-12-07T21:00:00-05:00")).is_err());
    }

    fn hotfix_a_us_calendar(root: &std::path::Path, extra_dates: &[&str]) {
        std::fs::create_dir_all(root.join("shared")).unwrap();
        let raw = std::fs::read(
            crate::calendar_contract::contract_dir()
                .join("fixtures/wts-calendar/parity.json"),
        )
        .unwrap();
        let mut doc: Value = serde_json::from_slice(&raw).unwrap();
        let entries = doc["entries"].as_array_mut().unwrap();
        let template = entries
            .iter()
            .find(|row| row["entry"]["market"] == "us" && row["entry"]["date"] == "20261006")
            .expect("us 20261006 template")
            .clone();
        for date in extra_dates {
            let mut clone = template.clone();
            clone["entry"]["date"] = serde_json::json!(date);
            entries.push(clone);
        }
        std::fs::write(
            root.join("shared/wts-calendar.json"),
            serde_json::to_vec(&doc).unwrap(),
        )
        .unwrap();
    }

    /// A4: 조기 폐장일 13:30 EST 는 달력으로 after, 17:30 은 창 밖(fail-closed).
    #[test]
    fn overseas_live_session_uses_calendar_early_close() {
        let temp = crate::test_temp::TestTempDir::new("us-live-session");
        hotfix_a_us_calendar(temp.path(), &[]);
        let root = temp.path().to_str().unwrap();
        let at = |s: &str| chrono::DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        assert_eq!(
            super::overseas_live_session_at(root, at("2026-11-27T13:30:00-05:00")).unwrap(),
            "after"
        );
        assert!(
            super::overseas_live_session_at(root, at("2026-11-27T17:30:00-05:00")).is_err()
        );
        let missing = crate::test_temp::TestTempDir::new("us-live-session-missing");
        assert!(super::overseas_live_session_at(
            missing.path().to_str().unwrap(),
            at("2026-11-27T13:30:00-05:00"),
        )
        .is_err());
    }

    /// A4: 달력상 daytime 이어도 브로커 주문창이 닫혔으면 실주문 게이트가 막는다.
    /// (§3 evaluation 게이트가 이 함수를 영속 intent 생성 전에 호출한다.)
    #[test]
    fn overseas_live_order_gate_blocks_closed_broker_windows() {
        let temp = crate::test_temp::TestTempDir::new("us-live-gate");
        hotfix_a_us_calendar(temp.path(), &["20261208", "20270806"]);
        let root = temp.path().to_str().unwrap();
        let at = |s: &str| chrono::DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc);
        assert_eq!(
            super::overseas_live_session_at(root, at("2026-12-07T20:15:00-05:00")).unwrap(),
            "daytime"
        );
        assert!(
            super::overseas_live_order_gate(root, "kiwoom", at("2026-12-07T20:15:00-05:00"))
                .is_err()
        );
        assert!(
            super::overseas_live_order_gate(root, "ls", at("2026-12-07T20:35:00-05:00")).is_err()
        );
        assert!(
            super::overseas_live_order_gate(root, "kis", at("2027-08-05T20:30:00-04:00"))
                .is_err()
        );
        // 키움 20:30 은 브로커 창이 열리므로 같은 순간 달력 세션도 통과한다.
        assert!(
            super::overseas_live_order_gate(root, "kiwoom", at("2026-12-07T20:30:00-05:00"))
                .is_ok()
        );
    }
}
