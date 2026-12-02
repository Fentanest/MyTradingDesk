//! LS Redis SSE quote source for the watch-bot `quote_tick` entrypoint.
//!
//! Session is job-authored state, never inferred from wall-clock activity. KR
//! streams prove J/NX/UN through the gateway `axis` control frame; US frames are
//! accepted only when their self-describing session code equals the selected
//! daytime/premarket/regular/after session. Event time forms candles; receive
//! time is only a freshness guard.

use std::collections::HashSet;
use std::sync::Arc;

use chrono::{DateTime, NaiveDate, NaiveDateTime, Utc};
use futures::StreamExt;
use serde::Deserialize;
use serde_json::{Map, Value};

use crate::candle::Candle;
use crate::state::EngineState;

use super::gateway::{connect_gateway_tick_stream, WATCH_BOT_PRICE_MAX_AGE_MILLIS};
use super::*;

pub(super) const QUOTE_SOURCE_NAME: &str = "ls-redis-sse";
const QUOTE_RECV_FUTURE_TOLERANCE_MILLIS: i64 = 2_000;
const QUOTE_EVENT_FUTURE_TOLERANCE_MILLIS: i64 = 2_000;
const QUOTE_SOURCE_REFRESH_SECONDS: u64 = 30;

#[derive(Debug, Clone, PartialEq, Eq)]
pub(super) struct QuoteSourceSpec {
    pub(super) signature: String,
    pub(super) codes: Vec<String>,
    pub(super) market: String,
    pub(super) session: String,
    pub(super) gateway_market: Option<String>,
    pub(super) signal_timeframe: String,
    quotes: bool,
    continuity: bool,
}

pub(super) struct QuoteSourceTask {
    pub(super) signature: String,
    handle: JoinHandle<()>,
}

impl QuoteSourceTask {
    pub(super) fn spawn(
        manager: WatchBotManager,
        state: Arc<EngineState>,
        user_id: String,
        mode: String,
        workspace_kind: String,
        job_id: String,
        spec: QuoteSourceSpec,
    ) -> Self {
        let signature = spec.signature.clone();
        let handle = tokio::spawn(async move {
            run_quote_source_supervisor(
                manager,
                state,
                user_id,
                mode,
                workspace_kind,
                job_id,
                spec,
            )
            .await;
        });
        Self { signature, handle }
    }
}

impl Drop for QuoteSourceTask {
    fn drop(&mut self) {
        self.handle.abort();
    }
}

pub(super) fn source_refresh_interval() -> std::time::Duration {
    std::time::Duration::from_secs(QUOTE_SOURCE_REFRESH_SECONDS)
}

pub(super) fn uses_minute_wakeups(config: &WatchBotJobConfig, runtime: &ResolvedJobRuntime) -> bool {
    let ResolvedJobRuntime::Graph(plan) = runtime else { return false; };
    if config.dry_run || !plan.entrypoints.iter().any(|entrypoint| entrypoint.trigger == "bar_close") {
        return false;
    }
    let timeframe = crate::normalize_signal_timeframe(&config.signal_timeframe);
    let own_minutes = crate::candle_time::minute_ncnt(&timeframe).is_some()
        || crate::graph_runtime::model::collect_indicator_series_refs(plan, &timeframe).iter()
            .any(|series| series.target == "self" && crate::candle_time::minute_ncnt(&series.timeframe).is_some());
    own_minutes && resolve_job_money(&config.stocks).is_ok_and(|money| {
        config.stocks.iter().any(|stock| {
            super::realtime_demand::confirmed_listing(&stock.exchange, &stock.exchange_name, !money.is_us()).is_some()
        })
    })
}

pub(super) async fn resolve_quote_source_spec(
    state: &EngineState,
    snapshot: &WatchBotPersistedJob,
) -> Result<Option<QuoteSourceSpec>, String> {
    let runtime = resolve_job_runtime(state, &snapshot.config)?;
    let signal_timeframe = crate::normalize_signal_timeframe(&snapshot.config.signal_timeframe);
    let quotes = matches!(&runtime, ResolvedJobRuntime::Graph(plan)
        if plan.entrypoints.iter().any(|entrypoint| entrypoint.trigger == "quote_tick"));
    let continuity = uses_minute_wakeups(&snapshot.config, &runtime);
    if !quotes && !continuity {
        return Ok(None);
    }
    if quotes && snapshot.config.dry_run {
        return Err("모의 작업은 실시간 시세 사건을 받지 않음".to_string());
    }

    let money = resolve_job_money(&snapshot.config.stocks)?;
    let session = validate_selected_session(snapshot.config.market_session.as_deref(), money)?;
    let codes = resolve_event_stock_codes(snapshot);
    if codes.is_empty() {
        return Err("시세 받을 감시 종목 없음".to_string());
    }
    let market = if money.is_us() { "us" } else { "kr" }.to_string();
    let gateway_market = if money.is_us() {
        None
    } else {
        Some(
            match session.as_str() {
                "J" => "krx",
                "NX" => "nxt",
                "UN" => "unified",
                _ => unreachable!("validated domestic session"),
            }
            .to_string(),
        )
    };
    let signature = format!(
        "{}|{}|{}|{}|{quotes}|{continuity}",
        market,
        session,
        signal_timeframe,
        codes.join(",")
    );
    Ok(Some(QuoteSourceSpec {
        signature,
        codes,
        market,
        session,
        gateway_market,
        signal_timeframe,
        quotes,
        continuity,
    }))
}

fn validate_selected_session(value: Option<&str>, money: WatchBotMoney) -> Result<String, String> {
    let session = value.map(str::trim).filter(|value| !value.is_empty()).ok_or_else(|| {
        "시세 사건 전략은 대상 세션 선택 필요".to_string()
    })?;
    let valid = if money.is_us() {
        matches!(session, "daytime" | "premarket" | "regular" | "after")
    } else {
        matches!(session, "J" | "NX" | "UN")
    };
    if !valid {
        return Err("대상 세션이 감시 종목 시장과 맞지 않음".to_string());
    }
    Ok(session.to_string())
}

fn resolve_event_stock_codes(snapshot: &WatchBotPersistedJob) -> Vec<String> {
    let stocks = super::ownership::effective_stocks_with_protected(snapshot);
    let mut codes = stocks
        .into_iter()
        .map(|stock| stock.code.trim().to_ascii_uppercase())
        .filter(|code| !code.is_empty() && !code.starts_with('@'))
        .collect::<Vec<_>>();
    codes.sort();
    codes.dedup();
    codes
}

#[allow(clippy::too_many_arguments)]
async fn run_quote_source_supervisor(
    manager: WatchBotManager,
    state: Arc<EngineState>,
    user_id: String,
    mode: String,
    workspace_kind: String,
    job_id: String,
    spec: QuoteSourceSpec,
) {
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
                QUOTE_SOURCE_NAME,
                "connecting",
                &format!("LS 시세 스트림 연결 중 · {} {}", spec.market, spec.session),
                reconnects,
            )
            .await;
        let result = run_quote_source_connection(
            &manager,
            &state,
            &user_id,
            &mode,
            &workspace_kind,
            &job_id,
            &spec,
            reconnects,
        )
        .await;
        let error = match result {
            Ok(()) => "LS quote stream closed".to_string(),
            Err(error) => error,
        };
        reconnects = reconnects.saturating_add(1);
        let _ = manager
            .set_event_source_status(
                &state.data_root,
                &user_id,
                &mode,
                &workspace_kind,
                &job_id,
                QUOTE_SOURCE_NAME,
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
async fn run_quote_source_connection(
    manager: &WatchBotManager,
    state: &EngineState,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job_id: &str,
    spec: &QuoteSourceSpec,
    reconnects: u64,
) -> Result<(), String> {
    let response = connect_gateway_tick_stream(
        &state.http,
        &state.gateway_internal_url,
        user_id,
        mode,
        &spec.codes,
        spec.gateway_market.as_deref(),
        spec.continuity,
    )
    .await?;
    let allowed_codes = spec.codes.iter().cloned().collect::<HashSet<_>>();
    let mut stream = response.bytes_stream();
    let mut buffer = Vec::<u8>::new();
    let mut axis_proven = false;
    let mut pending_rejections = 0u64;
    let mut last_rejection_reason = None::<String>;
    let mut last_rejection_flush = tokio::time::Instant::now();
    while let Some(chunk) = stream.next().await {
        let chunk = chunk.map_err(|err| format!("gateway tick stream read failed: {err}"))?;
        buffer.extend_from_slice(&chunk);
        while let Some(end) = find_sse_frame_end(&buffer) {
            let frame = buffer.drain(..end).collect::<Vec<_>>();
            buffer.drain(..2);
            match parse_sse_frame(&frame)? {
                SseFrame::Comment | SseFrame::Heartbeat => {}
                SseFrame::Axis(axis) => {
                    if spec.quotes { validate_axis(&axis, spec)?; }
                    axis_proven = true;
                    let _ = manager
                        .set_event_source_status(
                            &state.data_root,
                            user_id,
                            mode,
                            workspace_kind,
                            job_id,
                            QUOTE_SOURCE_NAME,
                            "connected",
                            &format!("{} {} 축을 구독 중입니다.", spec.market, spec.session),
                            reconnects,
                        )
                        .await;
                }
                SseFrame::Boundary(end) if spec.continuity && axis_proven => {
                    for code in &spec.codes {
                        if let Some(event) = super::event_runtime::continuity_wakeup(
                            super::event_runtime::MINUTE_WAKEUP, &spec.market, &spec.session, code, end, Utc::now(),
                        ) {
                            manager.publish_runtime_event(user_id, mode, workspace_kind, job_id, event).await?;
                        }
                    }
                }
                SseFrame::Boundary(_) => {}
                SseFrame::Tick(tick) => {
                    if !spec.quotes { continue; }
                    if !axis_proven {
                        return Err("gateway tick arrived before axis proof".to_string());
                    }
                    let event = match normalize_tick(
                        *tick,
                        spec,
                        &allowed_codes,
                        Utc::now().timestamp_millis(),
                    ) {
                        Ok(event) => event,
                        Err(error) => {
                            // A stale, malformed, or wrong-session payload is a
                            // rejected frame, not a dead pipe. Reconnecting would
                            // only replay the same bad snapshot in a hot loop.
                            pending_rejections = pending_rejections.saturating_add(1);
                            last_rejection_reason = Some(error.clone());
                            if last_rejection_flush.elapsed() >= std::time::Duration::from_secs(5) {
                                tracing::warn!(job_id, rejected = pending_rejections, error = %error, "watch-bot quote frames rejected");
                                let _ = manager
                                    .record_event_source_rejection(
                                        &state.data_root,
                                        user_id,
                                        mode,
                                        workspace_kind,
                                        job_id,
                                        QUOTE_SOURCE_NAME,
                                        &error,
                                        pending_rejections,
                                    )
                                    .await;
                                pending_rejections = 0;
                                last_rejection_flush = tokio::time::Instant::now();
                            }
                            continue;
                        }
                    };
                    manager
                        .publish_runtime_event(user_id, mode, workspace_kind, job_id, event)
                        .await?;
                }
            }
        }
        if buffer.len() > 1_048_576 {
            return Err("gateway tick SSE frame exceeded 1 MiB".to_string());
        }
    }
    if pending_rejections > 0 {
        let reason = last_rejection_reason
            .as_deref()
            .unwrap_or("시세 거부 뒤 연결 종료");
        let _ = manager
            .record_event_source_rejection(
                &state.data_root,
                user_id,
                mode,
                workspace_kind,
                job_id,
                QUOTE_SOURCE_NAME,
                reason,
                pending_rejections,
            )
            .await;
    }
    Ok(())
}

#[derive(Debug)]
enum SseFrame {
    Comment,
    Heartbeat,
    Axis(GatewaySseAxis),
    Tick(Box<GatewayRealtimeTick>),
    Boundary(i64),
}

#[derive(Debug, Deserialize)]
struct GatewaySseAxis {
    bus_venue: String,
    requested_venue: String,
    serving: bool,
}

#[derive(Debug, Deserialize)]
struct GatewayRealtimeTick {
    code: String,
    #[serde(default)]
    market: String,
    #[serde(default)]
    price: f64,
    #[serde(default)]
    trade_volume: f64,
    #[serde(default)]
    acc_volume: f64,
    #[serde(default)]
    open: f64,
    #[serde(default)]
    high: f64,
    #[serde(default)]
    low: f64,
    #[serde(default)]
    trade_time: String,
    #[serde(default)]
    session_code: String,
    #[serde(default)]
    feed_mode: String,
    #[serde(default)]
    tz: String,
    #[serde(default)]
    date: String,
    #[serde(default)]
    kor_date: String,
    #[serde(default)]
    kor_time: String,
    #[serde(default)]
    recv_ts: i64,
    #[serde(default)]
    present: bool,
}

fn find_sse_frame_end(buffer: &[u8]) -> Option<usize> {
    buffer.windows(2).position(|window| window == b"\n\n")
}

fn parse_sse_frame(frame: &[u8]) -> Result<SseFrame, String> {
    let text =
        std::str::from_utf8(frame).map_err(|_| "gateway tick SSE is not UTF-8".to_string())?;
    let event_name = text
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
        return Ok(SseFrame::Comment);
    }
    match event_name {
        "" => serde_json::from_str(&payload)
            .map(Box::new)
            .map(SseFrame::Tick)
            .map_err(|err| format!("gateway tick JSON is invalid: {err}")),
        "axis" => serde_json::from_str(&payload)
            .map(SseFrame::Axis)
            .map_err(|err| format!("gateway axis JSON is invalid: {err}")),
        "hb" => Ok(SseFrame::Heartbeat),
        "candle_boundary" => {
            #[derive(Deserialize)]
            struct Wakeup { minute_end_utc: i64 }
            serde_json::from_str::<Wakeup>(&payload).map(|event| SseFrame::Boundary(event.minute_end_utc))
                .map_err(|err| format!("gateway candle boundary JSON is invalid: {err}"))
        }
        other => Err(format!("unexpected gateway SSE event: {other}")),
    }
}

fn validate_axis(axis: &GatewaySseAxis, spec: &QuoteSourceSpec) -> Result<(), String> {
    if !axis.serving {
        return Err(format!(
            "gateway cannot serve requested quote axis: bus={}, requested={}",
            axis.bus_venue, axis.requested_venue
        ));
    }
    if spec.market == "kr" {
        let expected = spec
            .gateway_market
            .as_deref()
            .ok_or_else(|| "domestic quote source is missing gateway market".to_string())?;
        if !axis.bus_venue.eq_ignore_ascii_case(expected)
            || !axis.requested_venue.eq_ignore_ascii_case(expected)
        {
            return Err(format!(
                "gateway quote axis mismatch: expected={expected}, bus={}, requested={}",
                axis.bus_venue, axis.requested_venue
            ));
        }
    } else if !axis.bus_venue.eq_ignore_ascii_case(&axis.requested_venue) {
        return Err(format!(
            "gateway US quote bus axis mismatch: bus={}, requested={}",
            axis.bus_venue, axis.requested_venue
        ));
    }
    Ok(())
}

fn normalize_tick(
    tick: GatewayRealtimeTick,
    spec: &QuoteSourceSpec,
    allowed_codes: &HashSet<String>,
    now_millis: i64,
) -> Result<WatchBotRuntimeEventEnvelope, String> {
    let code = tick.code.trim().to_ascii_uppercase();
    if !allowed_codes.contains(&code) {
        return Err(format!("구독하지 않은 종목 시세 수신: {code}"));
    }
    if !tick.present || !tick.price.is_finite() || tick.price <= 0.0 {
        return Err(format!("{code} 시세 값 오류"));
    }
    let recv_age = now_millis.saturating_sub(tick.recv_ts);
    if !(-QUOTE_RECV_FUTURE_TOLERANCE_MILLIS..=WATCH_BOT_PRICE_MAX_AGE_MILLIS).contains(&recv_age) {
        return Err(format!("{code} 시세 수신 시각 범위 밖"));
    }
    if spec.market == "us" {
        if tick.tz != "America/New_York" {
            return Err("미장 시세 시간대 오류".to_string());
        }
        if tick.session_code != spec.session {
            return Err(format!("{code} 시세 세션이 대상 세션과 다름"));
        }
    } else {
        if tick.tz != "Asia/Seoul" {
            return Err("국장 시세 시간대 오류".to_string());
        }
        let expected = spec
            .gateway_market
            .as_deref()
            .ok_or_else(|| "국장 시세 거래소 미지정".to_string())?;
        if !tick.feed_mode.eq_ignore_ascii_case(expected) {
            return Err(format!("{code} 시세 거래소가 대상 세션과 다름"));
        }
    }
    let frame_is_us = tick.market.trim().to_ascii_lowercase().starts_with("us-");
    if tick.market.trim().is_empty() {
        return Err(format!("{code} 시세 시장 정보 없음"));
    }
    if frame_is_us != (spec.market == "us") {
        return Err(format!("{code} 시세 시장이 작업 시장과 다름"));
    }

    let event_epoch = quote_event_epoch(&tick, &spec.market)?;
    if event_epoch <= 0 {
        return Err(format!("{code} 시세 체결 시각 오류"));
    }
    if event_epoch
        .saturating_mul(1_000)
        .saturating_sub(tick.recv_ts)
        > QUOTE_EVENT_FUTURE_TOLERANCE_MILLIS
    {
        return Err(format!("{code} 시세 체결 시각이 수신 시각보다 늦음"));
    }
    let event_age = tick
        .recv_ts
        .saturating_sub(event_epoch.saturating_mul(1_000));
    if event_age > WATCH_BOT_PRICE_MAX_AGE_MILLIS {
        return Err(format!("{code} 시세 체결 시각 지연"));
    }
    let event_at = DateTime::<Utc>::from_timestamp(event_epoch, 0)
        .ok_or_else(|| format!("{code} 시세 체결 시각 범위 밖"))?
        .to_rfc3339();
    let received_at = DateTime::<Utc>::from_timestamp_millis(tick.recv_ts)
        .ok_or_else(|| format!("{code} 시세 수신 시각 범위 밖"))?
        .to_rfc3339();
    let bucket_ts = quote_bucket_ts(event_epoch, &tick.date, &spec.signal_timeframe)?;
    let mut data = Map::new();
    data.insert("price".to_string(), Value::from(tick.price));
    data.insert("open".to_string(), Value::from(tick.open));
    data.insert("high".to_string(), Value::from(tick.high));
    data.insert("low".to_string(), Value::from(tick.low));
    data.insert(
        "trade_volume".to_string(),
        Value::from(tick.trade_volume.max(0.0)),
    );
    data.insert(
        "acc_volume".to_string(),
        Value::from(tick.acc_volume.max(0.0)),
    );
    data.insert("event_epoch".to_string(), Value::from(event_epoch));
    data.insert("bucket_ts".to_string(), Value::from(bucket_ts));
    data.insert("recv_ts".to_string(), Value::from(tick.recv_ts));
    data.insert("local_date".to_string(), Value::from(tick.date));
    data.insert("trade_time".to_string(), Value::from(tick.trade_time));
    data.insert("timezone".to_string(), Value::from(tick.tz));
    data.insert("session_code".to_string(), Value::from(tick.session_code));
    Ok(WatchBotRuntimeEventEnvelope {
        kind: "quote_tick".to_string(),
        provider: "ls".to_string(),
        market: spec.market.clone(),
        session: Some(spec.session.clone()),
        symbol: code,
        event_at,
        received_at,
        source: QUOTE_SOURCE_NAME.to_string(),
        data: data.into_iter().collect(),
        ..WatchBotRuntimeEventEnvelope::default()
    })
}

fn quote_event_epoch(tick: &GatewayRealtimeTick, market: &str) -> Result<i64, String> {
    if market == "us" && !tick.kor_date.trim().is_empty() && !tick.kor_time.trim().is_empty() {
        return parse_kst_event_epoch(&tick.kor_date, &tick.kor_time);
    }
    if market == "us" {
        let epoch = crate::us_session::local_yyyymmdd_hhmmss_to_epoch(&tick.date, &tick.trade_time);
        return (epoch > 0)
            .then_some(epoch)
            .ok_or_else(|| "미장 시세 체결 시각 오류".to_string());
    }
    parse_kst_event_epoch(&tick.date, &tick.trade_time)
}

fn parse_kst_event_epoch(date: &str, time: &str) -> Result<i64, String> {
    let naive =
        NaiveDateTime::parse_from_str(&format!("{}{}", date.trim(), time.trim()), "%Y%m%d%H%M%S")
            .map_err(|_| "국장 시세 체결 시각 오류".to_string())?;
    Ok(crate::candle::kst_naive_to_epoch(naive))
}

fn quote_bucket_ts(event_epoch: i64, local_date: &str, timeframe: &str) -> Result<i64, String> {
    if let Some(minutes) = crate::candle_time::minute_ncnt(timeframe) {
        let width = i64::from(minutes) * 60;
        return Ok(event_epoch.div_euclid(width) * width);
    }
    let daily_ts = daily_timestamp(local_date)?;
    let (year, first, second) = crate::candle_time::calendar_bucket_key(daily_ts, timeframe)
        .ok_or_else(|| "시세 봉 구간 계산 실패".to_string())?;
    Ok(i64::from(year) * 10_000 + i64::from(first) * 100 + i64::from(second))
}

fn daily_timestamp(local_date: &str) -> Result<i64, String> {
    let date = NaiveDate::parse_from_str(local_date.trim(), "%Y%m%d")
        .map_err(|_| "시세 일자 오류".to_string())?;
    Ok(date
        .and_hms_opt(0, 0, 0)
        .ok_or_else(|| "시세 일자 오류".to_string())?
        .and_utc()
        .timestamp())
}

#[derive(Debug, Clone, PartialEq)]
pub(super) struct QuoteTickEvent {
    pub(super) price: f64,
    pub(super) open: f64,
    pub(super) high: f64,
    pub(super) low: f64,
    pub(super) trade_volume: f64,
    pub(super) accumulated_volume: f64,
    pub(super) event_epoch: i64,
    pub(super) received_at_millis: i64,
    pub(super) local_date: String,
    pub(super) timezone: String,
}

pub(super) fn quote_tick_from_event(
    event: &WatchBotRuntimeEventEnvelope,
) -> Result<QuoteTickEvent, String> {
    if event.kind != "quote_tick" {
        return Err("시세 사건 아님".to_string());
    }
    let positive = |key: &str| {
        event
            .data
            .get(key)
            .and_then(Value::as_f64)
            .filter(|value| value.is_finite() && *value > 0.0)
            .ok_or_else(|| "시세 사건 가격 오류".to_string())
    };
    let number = |key: &str| {
        event
            .data
            .get(key)
            .and_then(Value::as_f64)
            .filter(|value| value.is_finite())
            .unwrap_or_default()
    };
    let text = |key: &str| {
        event
            .data
            .get(key)
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(ToOwned::to_owned)
            .ok_or_else(|| "시세 사건 정보 누락".to_string())
    };
    Ok(QuoteTickEvent {
        price: positive("price")?,
        open: number("open"),
        high: number("high"),
        low: number("low"),
        trade_volume: number("trade_volume").max(0.0),
        accumulated_volume: number("acc_volume").max(0.0),
        event_epoch: event
            .data
            .get("event_epoch")
            .and_then(Value::as_i64)
            .filter(|value| *value > 0)
            .ok_or_else(|| "시세 사건 체결 시각 누락".to_string())?,
        received_at_millis: event
            .data
            .get("recv_ts")
            .and_then(Value::as_i64)
            .filter(|value| *value > 0)
            .ok_or_else(|| "시세 사건 수신 시각 누락".to_string())?,
        local_date: text("local_date")?,
        timezone: text("timezone")?,
    })
}

pub(super) fn quote_gateway_price(
    event: &WatchBotRuntimeEventEnvelope,
) -> Result<GatewayBatchPrice, String> {
    let tick = quote_tick_from_event(event)?;
    Ok(GatewayBatchPrice {
        stock_code: event.symbol.trim().to_ascii_uppercase(),
        price: tick.price,
        recv_ts: tick.received_at_millis,
        ..GatewayBatchPrice::default()
    })
}

/// Merge one genuine quote into the graph's forming candle. Poll-based triggers
/// exclude this candle; only the exact quote event sees it.
pub(super) fn apply_quote_to_forming_bar(
    candles: &mut Vec<Candle>,
    timeframe: &str,
    tick: &QuoteTickEvent,
) -> Result<(), String> {
    let calendar_family = crate::candle_time::minute_ncnt(timeframe).is_none();
    let tick_ts = if let Some(minutes) = crate::candle_time::minute_ncnt(timeframe) {
        if tick.timezone == "America/New_York" {
            crate::ls_overseas_chart::expected_minute_bucket(tick.event_epoch, minutes)
        } else {
            let width = i64::from(minutes) * 60;
            tick.event_epoch.div_euclid(width) * width
        }
    } else {
        if !matches!(tick.timezone.as_str(), "Asia/Seoul" | "America/New_York") {
            return Err("시세 사건 시간대 오류".to_string());
        }
        daily_timestamp(&tick.local_date)?
    };
    let tick_bucket = calendar_family
        .then(|| crate::candle_time::calendar_bucket_key(tick_ts, timeframe))
        .flatten();
    let existing_index = candles.iter().rposition(|candle| {
        if calendar_family {
            crate::candle_time::calendar_bucket_key(candle.ts, timeframe) == tick_bucket
        } else {
            candle.ts == tick_ts
        }
    });
    let daily_open = positive_or(tick.open, tick.price);
    let daily_high = positive_or(tick.high, tick.price).max(tick.price);
    let daily_low = positive_or(tick.low, tick.price).min(tick.price);
    let volume = if tick.accumulated_volume.is_finite() && tick.accumulated_volume > 0.0 {
        tick.accumulated_volume
    } else {
        tick.trade_volume
    };
    if let Some(index) = existing_index {
        let candle = &mut candles[index];
        candle.high = candle.high.max(if calendar_family {
            daily_high
        } else {
            tick.price
        });
        candle.low = positive_or(candle.low, tick.price).min(if calendar_family {
            daily_low
        } else {
            tick.price
        });
        candle.close = tick.price;
        if calendar_family {
            candle.volume = candle.volume.max(volume);
        } else if tick.trade_volume > 0.0 {
            candle.volume += tick.trade_volume;
        }
    } else {
        candles.push(Candle::new(
            tick_ts,
            if calendar_family {
                daily_open
            } else {
                tick.price
            },
            if calendar_family {
                daily_high
            } else {
                tick.price
            },
            if calendar_family {
                daily_low
            } else {
                tick.price
            },
            tick.price,
            if calendar_family {
                volume
            } else {
                tick.trade_volume
            },
        ));
        candles.sort_by_key(|candle| candle.ts);
    }
    Ok(())
}

fn positive_or(value: f64, fallback: f64) -> f64 {
    if value.is_finite() && value > 0.0 {
        value
    } else {
        fallback
    }
}

impl WatchBotManager {
    #[allow(clippy::too_many_arguments)]
    pub(super) async fn set_event_source_status(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        source_name: &str,
        status: &str,
        message: &str,
        reconnects: u64,
    ) -> Result<(), String> {
        // Transport diagnostics stay in logs; event_sources is a public DTO.
        let has_korean = message.chars().any(|c| ('가'..='힣').contains(&c));
        let display_message = match status {
            "connecting" => "연결 중",
            "connected" => "연결됨",
            "reconnecting" => "재연결 중",
            // A raw (non-Korean) cause never reaches the screen as is, but the
            // status still says what happened instead of an omitted detail.
            "blocked" if !has_korean => "연결 불가 — 설정 확인 필요",
            "degraded" if !has_korean => "확인 실패 · 다음 주기 재시도",
            _ if !has_korean && !message.is_empty() => "상태 확인 필요",
            _ => message,
        };
        if display_message != message {
            tracing::debug!(source_name, status, detail = message, "event source status");
        }
        let message = display_message;
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| format!("job not found: {job_id}"))?;
        let current = job.runtime.event_sources.get(source_name);
        if current.is_some_and(|current| {
            current.status == status
                && current.message == message
                && current.reconnects == reconnects
        }) {
            return Ok(());
        }
        let mut source = job
            .runtime
            .event_sources
            .get(source_name)
            .cloned()
            .unwrap_or_default();
        source.status = status.to_string();
        source.message = message.to_string();
        source.updated_at = now_rfc3339();
        source.reconnects = reconnects;
        job.runtime
            .event_sources
            .insert(source_name.to_string(), source);
        // Event-source health is telemetry owned by this writer. Evaluation
        // CAS must not be invalidated by a status heartbeat; whole-job commits
        // merge this map from the current job before replacement.
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)
    }

    #[allow(clippy::too_many_arguments)]
    pub(super) async fn record_event_source_rejection(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        source_name: &str,
        reason: &str,
        count: u64,
    ) -> Result<(), String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| format!("job not found: {job_id}"))?;
        let source = job
            .runtime
            .event_sources
            .entry(source_name.to_string())
            .or_default();
        source.rejected_frames = source.rejected_frames.saturating_add(count);
        source.last_rejected_at = Some(now_rfc3339());
        source.last_rejected_reason = Some(reason.to_string());
        source.updated_at = now_rfc3339();
        // Rejection counters are telemetry and do not change evaluation input.
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn only_eligible_jobs_connect_and_quote_only_keeps_its_existing_stream() {
        use serde_json::json;

        let requests = Arc::new(tokio::sync::Mutex::new(Vec::new()));
        let app = axum::Router::new().route("/api/markets/realtime/stream", axum::routing::get({
            let requests = requests.clone();
            move |uri: axum::http::Uri| {
                let requests = requests.clone();
                async move {
                    requests.lock().await.push(uri.query().unwrap().to_string());
                    ([("content-type", "text/event-stream")],
                        "event: axis\ndata: {\"bus_venue\":\"krx\",\"requested_venue\":\"krx\",\"serving\":true}\n\n")
                }
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let root = std::env::temp_dir().join(format!("minute-stream-{}-{}",
            std::process::id(), Utc::now().timestamp_nanos_opt().unwrap()));
        let strategies = root.join("shared/strategies");
        std::fs::create_dir_all(&strategies).unwrap();
        std::fs::write(strategies.join("fixture_legacy.kis.yaml"),
            "version: '1.2'\nmetadata:\n  name: fixture\nstrategy:\n  id: fixture_legacy\n").unwrap();
        let state = crate::series_fetch::tests::n7f_test_state(&root, &base);

        for (trigger, timeframe, dry_run, listing, want_connection) in [
            ("legacy", "1m", false, "KOSPI", None),
            ("bar_close", "1m", true, "KOSPI", None),
            ("bar_close", "1m", false, "", None),
            ("bar_close", "1d", false, "KOSPI", None),
            ("quote_tick", "1m", false, "KOSPI", Some(false)),
            ("bar_close", "1m", false, "KOSPI", Some(true)),
        ] {
            let builder = (trigger != "legacy").then(|| json!({"algorithm":{"graph":{
                "entryTrigger":trigger,"nodes":[{"id":"start","kind":"trigger","data":{"trigger":trigger}},
                {"id":"sell","kind":"action","data":{"action":"sell"}}],
                "edges":[{"source":"start","target":"sell"}]}}}));
            let job: WatchBotPersistedJob = serde_json::from_value(json!({"config":{
                "id":trigger,"name":"fixture","strategy_id":"fixture_legacy","strategy_name":"fixture",
                "dry_run":dry_run,"signal_timeframe":timeframe,"market_session":"J","builder_state":builder,
                "stocks":[{"code":"005930","exchange_name":listing}]}})).unwrap();
            if trigger == "legacy" {
                assert!(matches!(resolve_job_runtime(&state, &job.config).unwrap(), ResolvedJobRuntime::Legacy { .. }));
            }
            let spec = resolve_quote_source_spec(&state, &job).await.unwrap();
            assert_eq!(spec.as_ref().map(|spec| spec.continuity), want_connection,
                "{trigger} / {timeframe} / dry={dry_run} / {listing}");
            if let Some(spec) = spec {
                run_quote_source_connection(&state.watch_bot, &state, "fixture", "prod",
                    WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, &job.config.id, &spec, 0).await.unwrap();
            }
        }
        assert_eq!(*requests.lock().await, ["codes=005930&market=krx", "codes=005930&market=krx&continuity=1"]);
        server.abort();
        std::fs::remove_dir_all(root).unwrap();
    }

    fn spec(market: &str, session: &str, timeframe: &str) -> QuoteSourceSpec {
        let gateway_market = if market == "kr" {
            Some(
                match session {
                    "J" => "krx",
                    "NX" => "nxt",
                    "UN" => "unified",
                    _ => panic!("unsupported domestic test session: {session}"),
                }
                .to_string(),
            )
        } else {
            None
        };
        QuoteSourceSpec {
            signature: String::new(),
            codes: vec!["005930".to_string()],
            market: market.to_string(),
            session: session.to_string(),
            gateway_market,
            signal_timeframe: timeframe.to_string(),
            quotes: true,
            continuity: false,
        }
    }

    #[test]
    fn axis_frame_must_prove_the_selected_domestic_session() {
        for (session, gateway_market) in [("J", "krx"), ("NX", "nxt"), ("UN", "unified")] {
            let good = GatewaySseAxis {
                bus_venue: gateway_market.to_string(),
                requested_venue: gateway_market.to_string(),
                serving: true,
            };
            assert!(validate_axis(&good, &spec("kr", session, "1m")).is_ok());
        }
        let wrong = GatewaySseAxis {
            bus_venue: "unified".to_string(),
            requested_venue: "unified".to_string(),
            serving: true,
        };
        assert!(validate_axis(&wrong, &spec("kr", "J", "1m")).is_err());
    }

    #[test]
    fn us_frame_rejects_a_different_selected_session() {
        let now = 1_787_609_401_000i64;
        let tick = GatewayRealtimeTick {
            code: "005930".to_string(),
            market: "us-nasdaq".to_string(),
            price: 100.0,
            trade_volume: 1.0,
            acc_volume: 10.0,
            open: 99.0,
            high: 101.0,
            low: 98.0,
            trade_time: "200001".to_string(),
            session_code: "after".to_string(),
            feed_mode: String::new(),
            tz: "America/New_York".to_string(),
            date: "20260824".to_string(),
            kor_date: "20260825".to_string(),
            kor_time: "090001".to_string(),
            recv_ts: now,
            present: true,
        };
        let allowed = HashSet::from(["005930".to_string()]);
        assert!(normalize_tick(tick, &spec("us", "regular", "1m"), &allowed, now).is_err());
    }

    fn domestic_tick(recv_ts: i64) -> GatewayRealtimeTick {
        GatewayRealtimeTick {
            code: "005930".to_string(),
            market: "kospi".to_string(),
            price: 72_500.0,
            trade_volume: 3.0,
            acc_volume: 30.0,
            open: 72_000.0,
            high: 73_000.0,
            low: 71_500.0,
            trade_time: "090001".to_string(),
            session_code: "regular".to_string(),
            feed_mode: "unified".to_string(),
            tz: "Asia/Seoul".to_string(),
            date: "20260825".to_string(),
            kor_date: String::new(),
            kor_time: String::new(),
            recv_ts,
            present: true,
        }
    }

    #[test]
    fn domestic_frame_must_match_the_selected_feed_mode() {
        let event_millis = parse_kst_event_epoch("20260825", "090001").unwrap() * 1_000;
        let allowed = HashSet::from(["005930".to_string()]);
        let good = domestic_tick(event_millis);
        assert!(normalize_tick(good, &spec("kr", "UN", "1m"), &allowed, event_millis,).is_ok());

        let mut wrong = domestic_tick(event_millis);
        wrong.feed_mode = "krx".to_string();
        let err =
            normalize_tick(wrong, &spec("kr", "UN", "1m"), &allowed, event_millis).unwrap_err();
        assert!(err.contains("거래소가 대상 세션과 다름"), "{err}");
    }

    #[test]
    fn stale_and_future_receive_times_are_rejected() {
        let event_millis = parse_kst_event_epoch("20260825", "090001").unwrap() * 1_000;
        let allowed = HashSet::from(["005930".to_string()]);
        assert!(normalize_tick(
            domestic_tick(event_millis),
            &spec("kr", "UN", "1m"),
            &allowed,
            event_millis + WATCH_BOT_PRICE_MAX_AGE_MILLIS + 1,
        )
        .is_err());
        assert!(normalize_tick(
            domestic_tick(event_millis + QUOTE_RECV_FUTURE_TOLERANCE_MILLIS + 1),
            &spec("kr", "UN", "1m"),
            &allowed,
            event_millis,
        )
        .is_err());
    }

    #[test]
    fn stale_event_time_is_rejected_even_with_a_fresh_receive_time() {
        let event_millis = parse_kst_event_epoch("20260825", "090001").unwrap() * 1_000;
        let allowed = HashSet::from(["005930".to_string()]);
        assert!(normalize_tick(
            domestic_tick(event_millis + WATCH_BOT_PRICE_MAX_AGE_MILLIS + 1),
            &spec("kr", "UN", "1m"),
            &allowed,
            event_millis + WATCH_BOT_PRICE_MAX_AGE_MILLIS + 1,
        )
        .is_err());
    }

    #[test]
    fn minute_forming_bar_uses_event_time_not_receive_time() {
        let tick = QuoteTickEvent {
            price: 101.0,
            open: 0.0,
            high: 0.0,
            low: 0.0,
            trade_volume: 3.0,
            accumulated_volume: 30.0,
            event_epoch: 1_787_587_261,
            received_at_millis: 1_787_590_999_000,
            local_date: "20260825".to_string(),
            timezone: "Asia/Seoul".to_string(),
        };
        let mut candles = Vec::new();
        apply_quote_to_forming_bar(&mut candles, "1m", &tick).unwrap();
        assert_eq!(candles[0].ts, tick.event_epoch.div_euclid(60) * 60);
        assert_ne!(
            candles[0].ts,
            tick.received_at_millis.div_euclid(1_000).div_euclid(60) * 60
        );
    }

    #[test]
    fn wb_base_est_quote_updates_the_same_forming_bar_as_the_minute_feed() {
        let at = |time: &str| chrono::DateTime::parse_from_rfc3339(time).unwrap().timestamp();
        let event_epoch = at("2026-01-15T14:45:00Z");
        let tick = QuoteTickEvent {
            price: 151., open: 0., high: 0., low: 0.,
            trade_volume: 2., accumulated_volume: 0.,
            event_epoch, received_at_millis: (event_epoch + 1) * 1000,
            local_date: "20260115".into(), timezone: "America/New_York".into(),
        };
        for (minutes, timeframe) in [(120, "120m"), (240, "240m")] {
            let feed = [Candle::new(event_epoch - 60, 148., 150., 147., 149., 10.)];
            let mut bars = crate::merge_store_and_live_minute(vec![], &feed, minutes,
                crate::candle_expectations::MarketSession::Regular, event_epoch, |_, _| {});
            assert_eq!(bars[0].ts, at("2026-01-15T13:00:00Z")); // 08:00 EST
            apply_quote_to_forming_bar(&mut bars, timeframe, &tick).unwrap();
            assert_eq!(bars, vec![Candle::new(at("2026-01-15T13:00:00Z"),
                148., 151., 147., 151., 12.)]);
        }
    }

    #[test]
    fn daily_forming_bar_uses_date_as_utc_midnight() {
        let tick = QuoteTickEvent {
            price: 101.0,
            open: 99.0,
            high: 102.0,
            low: 98.0,
            trade_volume: 3.0,
            accumulated_volume: 30.0,
            event_epoch: 1_787_587_261,
            received_at_millis: 1_787_587_262_000,
            local_date: "20260825".to_string(),
            timezone: "Asia/Seoul".to_string(),
        };
        let mut candles = Vec::new();
        apply_quote_to_forming_bar(&mut candles, "1d", &tick).unwrap();
        assert_eq!(
            candles[0].ts,
            NaiveDate::from_ymd_opt(2026, 8, 25)
                .unwrap()
                .and_hms_opt(0, 0, 0)
                .unwrap()
                .and_utc()
                .timestamp()
        );
        assert_eq!(
            (candles[0].open, candles[0].high, candles[0].low),
            (99.0, 102.0, 98.0)
        );
    }
}
