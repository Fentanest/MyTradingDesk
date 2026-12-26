//! Desk chart boundary: the market-format history request, the display
//! projection over one acquisition, and the receipt-backed row fallback.
//! history_cache reaches this module for pure projection helpers only.
use super::*;
#[derive(Clone, Debug)]
pub(super) struct DeskChartRequest {
    pub(super) exchange: String,
    pub(super) period: String,
    pub(super) days: Option<u32>,
    pub(super) to: Option<String>,
    pub(super) limit: usize,
    pub(super) include_today: bool,
}

/// Market-format input to the shared history reader; no independent query/cache.
#[derive(Clone, Debug, serde::Deserialize, serde::Serialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct DeskHistoryRequest {
    pub days: Option<u32>,
    pub to: Option<String>,
    pub limit: usize,
    pub include_today: bool,
    pub validation: Option<String>,
}

/// The live one-minute receipt supplements the 1m display. Wider charts use
/// the provider's native timeframe.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(super) enum DeskMinuteDispatch {
    Own,
    Native,
}

pub(crate) fn prepare_history_request(state: &EngineState, request: &mut crate::history_cache::Request, desk: &DeskHistoryRequest) -> anyhow::Result<()> {
    anyhow::ensure!(request.key.all_sessions() && (1..=200_000).contains(&desk.limit), "invalid desk request");
    let edate = desk.to.clone().unwrap_or_else(|| us_session::trading_date_yyyymmdd(request.as_of.timestamp()));
    let n = crate::candle_time::minute_ncnt(&request.key.timeframe).ok_or_else(|| anyhow::anyhow!("invalid minute"))?;
    let range = minute_range_plan_with_calendar(
        Some(std::path::Path::new(&state.data_root)),
        &edate,
        normalize_minute_days(desk.days, n),
        desk.include_today,
        request.as_of.timestamp(),
    ).map_err(anyhow::Error::msg)?;
    request.from = range.from;
    request.to = range.to;
    Ok(())
}

pub(crate) fn apply_desk_days(response: &mut crate::history_cache::Response, desk: &DeskHistoryRequest) {
    let Some(n) = crate::candle_time::minute_ncnt(&response.key.timeframe) else { return; };
    let days = normalize_minute_days(desk.days, n) as usize;
    let mut dates = response.bars.iter().map(|bar| us_session::at(bar.candle.ts).trading_date).collect::<Vec<_>>();
    dates.sort(); dates.dedup();
    if dates.len() > days {
        let floor = &dates[dates.len()-days];
        response.bars.retain(|bar| us_session::at(bar.candle.ts).trading_date >= *floor);
        if let Some(acquisition)=response.chart_acquisition.as_mut() {
            acquisition.display_rows.retain(|c|us_session::at(c.ts).trading_date >= *floor);
        }
    }
}

pub(crate) async fn render_history_observation(state: &Arc<EngineState>, request: &crate::history_cache::Request,
    desk: DeskHistoryRequest, acquisition: OverseasChartFetch, check: Option<crate::history_cache::revalidation::Check>) -> Value {
    let symbol = &request.key.symbol;
    let exchange = normalize_exchcd(Some(&request.key.axis));
    let (n, period) = normalize_period(Some(&request.key.timeframe));
    // The display planner takes an ET local date, independently of owner bounds.
    let edate = desk.to.clone().unwrap_or_else(|| us_session::trading_date_yyyymmdd(request.as_of.timestamp()));
    // Projection reuses the existing range and authority guards, with a supplied
    // acquisition: this call has no second provider leg or market-specific timer.
    let data = Box::pin(build_chart(state, None, symbol, exchange, period, n, &edate,
        desk.days, desk.include_today, MINUTE_BUDGET, Some(MinuteChartInput::Received(Box::new(acquisition))))).await;
    let Ok(data) = data else { return json!({"error":"chart projection failed"}); };
    let view = DeskChartRequest { exchange: request.key.axis.clone(), period: request.key.timeframe.clone(),
        days: desk.days, to: desk.to, limit: desk.limit, include_today: desk.include_today };
    let body = with_exchange_basis(with_desk_chart(render(symbol, exchange, period, n, None, desk.limit,
        &data, false, None), state, symbol, Some(&view), false, &data.prov).await,
        exchange_basis::QUERY);
    if let Some(check) = check {
        let mut body = body;
        if let Some(desk) = body.get_mut("desk_chart").and_then(Value::as_object_mut) {
            desk.insert("periodic_check".into(), json!(check));
        }
        body
    } else { body }
}

/// Fetch the existing W-E one-minute sidecar, then classify every returned row
/// once more against one W-A1 envelope/body snapshot.  The second read is the
/// N15 publication decision: a concurrent receipt replacement can only make
/// this view unavailable, never mix generations into one chart response.
pub(super) async fn with_desk_chart(
    body: Value,
    state: &EngineState,
    symbol: &str,
    request: Option<&DeskChartRequest>,
    stale: bool,
    prov: &Provenance,
) -> Value {
    with_desk_chart_clocked(
        chrono::Utc::now(),
        body, state, symbol, request, stale, prov,
    )
    .await
}

/// Clock-injected form of [`with_desk_chart`]. `as_of` is the one instant used
/// for the N15 receipt read and the desk projection.
pub(super) async fn with_desk_chart_clocked(
    as_of: chrono::DateTime<chrono::Utc>,
    body: Value,
    state: &EngineState,
    symbol: &str,
    request: Option<&DeskChartRequest>,
    stale: bool,
    prov: &Provenance,
) -> Value {
    let receipt = if !stale
        && request.is_some_and(|request| {
            DeskMinuteDispatch::for_period(&request.period) == DeskMinuteDispatch::Own
        }) {
        let session = us_session::at(as_of.timestamp()).code;
        if matches!(
            session,
            us_session::PREMARKET | us_session::REGULAR | us_session::AFTER
        ) {
            let code = symbol.to_string();
            crate::series_fetch::fetch_feed_minute_candles_batch_checked(
                state,
                std::slice::from_ref(&code),
                session,
                as_of,
            )
            .await
            .remove(symbol)
            .and_then(Result::ok)
            .and_then(|series| n15_receipt_snapshot(series, as_of))
        } else {
            None
        }
    } else {
        None
    };
    let body = with_desk_chart_at(
        body,
        &state.data_root,
        symbol,
        request,
        stale,
        as_of.timestamp(),
        receipt.as_ref(),
    );
    attach_observations(body, symbol, stale, prov)
}

/// Attach desk coordinates without suppressing received provider OHLCV.
/// The receipt-backed display fallback applies only when no provider rows exist.
pub(super) fn with_desk_chart_at(
    mut body: Value,
    data_root: &str,
    symbol: &str,
    request: Option<&DeskChartRequest>,
    stale: bool,
    as_of: i64,
    receipt: Option<&N15ReceiptSnapshot>,
) -> Value {
    let Some(request) = request else {
        return body;
    };
    let base_rows = body
        .get("candles")
        .and_then(Value::as_array)
        .cloned()
        .unwrap_or_default();
    let mut trading_dates: Vec<String> = base_rows
        .iter()
        .filter_map(|row| row.get("trading_date").and_then(Value::as_str))
        .filter(|date| chrono::NaiveDate::parse_from_str(date, "%Y-%m-%d").is_ok())
        .map(str::to_string)
        .collect();
    if let Some(receipt) = receipt {
        let active = us_session::at(as_of);
        if active.code == receipt.session {
            trading_dates.push(active.trading_date);
        }
    }
    trading_dates.sort();
    trading_dates.dedup();

    let calendar = crate::us_session_authority::desk_context(
        data_root,
        &request.exchange,
        as_of,
        &trading_dates,
    );
    let (authority, windows, calendar_generation, slot_generation, calendar_error) = match calendar
    {
        Ok(context) => (
            context.authority,
            context.windows.into_iter().filter(|w| w.session != us_session::DAYTIME).collect(),
            Some(context.calendar_generation),
            Some(context.slot_generation),
            None,
        ),
        Err(error) => {
            let raw = error.to_string();
            let reason = if raw.contains("generation_changed") {
                "generation_changed"
            } else if raw.contains("unknown") || raw.contains("unverified") {
                "calendar_unknown"
            } else {
                "calendar_unavailable"
            };
            (
                crate::us_session_authority::Authority::empty(
                    &request.exchange,
                    as_of,
                    "unknown",
                    reason,
                ),
                Vec::new(),
                None,
                None,
                Some(reason.to_string()),
            )
        }
    };

    let dispatch = DeskMinuteDispatch::for_period(&request.period);
    let mut observed_rows = Vec::with_capacity(base_rows.len());
    let mut projected_rows = Vec::with_capacity(base_rows.len());
    let mut confirmed_session_counts = serde_json::Map::new();
    let mut unconfirmed_count = 0usize;
    for (base_index, row) in base_rows.iter().enumerate() {
        let ts = row.get("ts").and_then(Value::as_i64).unwrap_or(-1);
        let ts_end = row.get("ts_end").and_then(Value::as_i64);
        let (market_session, confirmed) = desk_row_attribution(ts, ts_end, &windows);
        if confirmed {
            if let Some(session) = market_session.as_deref() {
                let current = confirmed_session_counts
                    .get(session)
                    .and_then(Value::as_u64)
                    .unwrap_or(0);
                confirmed_session_counts.insert(session.to_string(), json!(current + 1));
            }
        } else {
            unconfirmed_count += 1;
        }
        let attribution = if confirmed {
            "confirmed"
        } else {
            "unconfirmed"
        };
        let observed_reason = if confirmed {
            "raw_source_observation"
        } else {
            "attribution_unconfirmed"
        };
        let row_generation = crate::intraday_generation::hash(&json!([
            "n15-b-observed-row.v1",
            base_index,
            row.get("ts"),
            row.get("ts_end"),
            row.get("local_date"),
            row.get("local_time"),
            row.get("local_date_end"),
            row.get("local_time_end"),
            row.get("trading_date"),
            row.get("session"),
            row.get("open"),
            row.get("high"),
            row.get("low"),
            row.get("close"),
            row.get("volume"),
            row.get("amount"),
            row.get("origin")
        ]))
        .expect("serialized candle scalars are finite");
        observed_rows.push(json!({
            "base_index": base_index,
            "row_content_generation": row_generation,
            "ts": ts,
            "ts_end": ts_end,
            "market_session": market_session,
            "attribution": attribution,
            "reason": observed_reason,
            "native_verified": false,
            "price_basis": Value::Null,
        }));
        projected_rows.push(json!({
            "ts": ts,
            "ts_end": ts_end,
            "trading_date": row.get("trading_date").cloned().unwrap_or(Value::Null),
            "market_session": market_session,
            "attribution": attribution,
            "kind": if dispatch == DeskMinuteDispatch::Own { "own_minute" } else { "native" },
            "state": if ts_end.is_some_and(|end| end > as_of) { "forming" } else { "final" },
            "reason": "raw_source_observation",
            "price_basis": "raw",
            "o": row.get("open"),
            "h": row.get("high"),
            "l": row.get("low"),
            "c": row.get("close"),
            "v": row.get("volume"),
            "data_as_of": Value::Null,
            "required_count": Value::Null,
            "verified_trade_count": Value::Null,
            "verified_no_trade_count": Value::Null,
            "source_generation": Value::Null,
            "evidence_generation": Value::Null,
            "origin": row.get("origin").cloned().unwrap_or(Value::Null),
        }));
    }

    let range = if windows.is_empty() {
        Value::Null
    } else {
        let from_ts = windows.iter().map(|window| window.session_start_ts).min();
        let to_ts = windows.iter().map(|window| window.end_ts).max();
        match (from_ts, to_ts) {
            (Some(from_ts), Some(to_ts)) => json!({
                "from_ts": from_ts,
                "to_ts": to_ts,
                "observed_to_ts": as_of.min(to_ts),
                "trading_dates": trading_dates,
            }),
            _ => Value::Null,
        }
    };
    let request_identity = json!({
        "symbol": symbol,
        "exchange": request.exchange,
        "period": request.period,
        "days": request.days,
        "to": request.to,
        "limit": request.limit,
        "include_today": request.include_today,
        "session": "all",
        "view": "desk_all_sessions_v1",
    });
    // `observed_to_ts` is a moving reached edge and therefore is not part of
    // request identity.  Re-polling the same fixed window must keep this hash.
    let request_range_identity = range.as_object().map(|resolved| {
        json!({
            "from_ts": resolved.get("from_ts"),
            "to_ts": resolved.get("to_ts"),
            "trading_dates": resolved.get("trading_dates"),
        })
    });
    let request_generation = crate::intraday_generation::hash(&json!([
        "n15-b-request.v1",
        1,
        request_identity,
        request_range_identity
    ]))
    .expect("normalized desk request is hashable");
    let projection = if base_rows.is_empty() && !stale && dispatch == DeskMinuteDispatch::Own {
        receipt.and_then(|receipt| {
            n15_receipt_projection(
                receipt,
                request,
                &windows,
                &authority,
                &request_generation,
                as_of,
            )
        })
    } else {
        None
    };
    if let Some(projection) = projection.as_ref() {
        // The legacy provider rows remain in `observed_rows`. Projected prices
        // come exclusively from the receipt-backed one-minute grid.
        projected_rows = projection.rows.clone();
    }
    let has_available_projection = projected_rows.iter().any(|row| {
        row.get("state")
            .and_then(Value::as_str)
            .is_some_and(|state| matches!(state, "final" | "forming" | "no_trade"))
    });
    let intrinsic_reason = if !base_rows.is_empty() {
        "raw_source_observation"
    } else {
        calendar_error.as_deref().unwrap_or_else(|| {
        if let Some(projection) = projection.as_ref() {
            projection.reason
        } else if base_rows.is_empty() {
            "no_observations"
        } else if dispatch == DeskMinuteDispatch::Native {
            "native_unverified"
        } else {
            "evidence_unavailable"
        }
    })
    };
    let content_generation = projection
        .as_ref()
        .map(|projection| json!(projection.content_generation))
        .unwrap_or(Value::Null);
    let retry_at = body
        .get("retry_at")
        .and_then(Value::as_str)
        .and_then(|raw| chrono::DateTime::parse_from_rfc3339(raw).ok())
        .map(|value| value.timestamp());
    let windows_json: Vec<Value> = windows
        .iter()
        .map(|window| {
            json!({
                "trading_date": window.trading_date,
                "session": window.session,
                "session_start_ts": window.session_start_ts,
                "end_ts": window.end_ts,
                "calendar_generation": window.calendar_generation,
                "slot_generation": window.slot_generation,
            })
        })
        .collect();
    body["desk_chart"] = json!({
        "schema_version": 1,
        "view": "desk_all_sessions_v1",
        "state": if stale { "stale" } else if has_available_projection { "available" } else { "unavailable" },
        "reason": if stale { "authority_expired" } else { intrinsic_reason },
        "request": request_identity,
        "request_generation": request_generation,
        "content_generation": content_generation,
        "as_of": as_of,
        "valid_until": projection.as_ref().and_then(|projection| projection.valid_until),
        "retry_at": retry_at,
        "authority": authority,
        "windows": if calendar_error.is_some() { Value::Null } else { json!(windows_json) },
        "range": range,
        "dispatch": dispatch.wire(),
        "generations": {
            "calendar": calendar_generation,
            "slot": slot_generation,
            "source": projection.as_ref().map(|projection| projection.source_generation.clone()),
            "evidence": projection.as_ref().map(|projection| projection.evidence_generation.clone()),
            "policy": Value::Null,
        },
        "rows": projected_rows,
        "observed_rows": observed_rows,
        "forming": projection.as_ref().and_then(|projection| projection.forming.clone()),
        "confirmed_session_counts": Value::Object(confirmed_session_counts),
        "unconfirmed_count": unconfirmed_count,
    });
    body
}

/// A row ending exactly on a session edge is deliberately unconfirmed.  The
/// preserved 19:59/1m and 19:57/3m observations therefore remain visible but
/// cannot become aggregation atoms, indicator input, or forming authority.
pub(super) fn desk_row_attribution(
    ts: i64,
    ts_end: Option<i64>,
    windows: &[crate::us_session_authority::DeskSessionWindow],
) -> (Option<String>, bool) {
    let Some(end) = ts_end.filter(|end| *end > ts) else {
        return (None, false);
    };
    let candidate = windows
        .iter()
        .find(|window| window.session_start_ts <= ts && ts < window.end_ts);
    let Some(window) = candidate else {
        return (None, false);
    };
    (
        Some(window.session.clone()),
        end < window.end_ts && end <= window.end_ts,
    )
}

impl DeskMinuteDispatch {
    pub(super) fn for_period(period: &str) -> Self {
        if period == "1m" {
            Self::Own
        } else {
            Self::Native
        }
    }

    pub(super) fn wire(self) -> &'static str {
        match self {
            Self::Own => "own",
            Self::Native => "native",
        }
    }
}
