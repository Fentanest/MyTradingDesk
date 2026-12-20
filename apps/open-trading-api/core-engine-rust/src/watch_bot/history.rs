//! SPLIT-P3B/P3K4: shared watch-bot / strategy-preview history contract.
//! Health is evaluated anew each cycle; no store/preview cache can grant entry.
//! Realtime protection stays in freshness::observe_protection, never these bars.
use super::*;
use crate::candle::Candle;
use crate::candle_expectations::PeriodState;
use crate::candle_time::{minute_ncnt, normalize_signal_timeframe};
use crate::graph_runtime::model::{self, RuntimeBenchmarkSeries, RuntimeSeriesContext};
use crate::history_cache::{Health, Key, Request, Response};
use crate::series_fetch as series;
use crate::series_fetch::freshness::{MinuteAdvanceError, MinuteContinuity, MinuteCoordinate, NoTradeCoverage, RepairBaseline};
use super::order_candle_guard::{Inputs, RowClocks};
use serde_json::Value;

// Calendar time for the two slow-provider tests; scoped to their evaluation
// future so parallel tests and spawned tasks retain their ordinary clocks.
#[cfg(test)]
tokio::task_local! {
    pub(super) static TEST_CANDLE_NOW: chrono::DateTime<Utc>;
}

pub(crate) fn entry_health(response: &Response) -> Result<(), String> {
    if response.health != Health::Healthy
        || response.block_new_buy
        || response.block_additional_entry
        || !response.protection_requires_fresh_realtime_quote
        || !response.verified
    {
        tracing::warn!(health = ?response.health, reason = ?response.reason, "history_cache entry blocked");
        if response.health == Health::Gap && response.reason.as_deref() == Some("insufficient_closed_history") {
            let count = response.bars.iter().filter(|b| b.state == PeriodState::Closed).count();
            return Err(format!("봉 부족(확보 {count}봉)"));
        }
        return Err("과거 봉 확인 안 됨".to_string());
    }
    Ok(())
}

/// The indicator-input history coordinate (WTS #125 B2). US stock minute bars read the
/// chronological `"all"` line (`"all_with_daytime"` for a `daytime` selection, D528); every other
/// input equals the order coordinate.
pub(crate) fn coordinate(
    root: &str,
    symbol: &str,
    target: &str,
    timeframe: &str,
    session: &str,
) -> Result<Key, String> {
    input_coordinate(root, symbol, target, timeframe, session)
}

/// Coordinate keyed by the selected session: order window, `1m` repair, readiness and
/// trading date. This is the live `coordinate` unchanged.
pub(crate) fn order_coordinate(
    root: &str,
    symbol: &str,
    target: &str,
    timeframe: &str,
    session: &str,
) -> Result<Key, String> {
    let target = model::normalize_series_target(target);
    let normalized = normalize_signal_timeframe(timeframe);
    let timeframe = match normalized.as_str() {
        "1d" => "D",
        "1w" => "W",
        "1mo" => "M",
        "1y" => "Y",
        other => other,
    }
    .to_string();
    let (market, axis, symbol, selected) = match target.as_str() {
        "kospi" | "kosdaq" | "kospi200" => {
            series::validate_index_series_session(
                model::RuntimeBenchmarkMarket::Kospi,
                &timeframe,
                Some(session),
            )?;
            (
                "kr",
                "J".into(),
                match target.as_str() {
                    "kospi" => "0001",
                    "kosdaq" => "1001",
                    _ => "2001",
                }
                .into(),
                "J",
            )
        }
        "spx" | "comp" | "dji" => {
            series::validate_index_series_session(
                model::RuntimeBenchmarkMarket::Us,
                &timeframe,
                Some(session),
            )?;
            (
                "us",
                match target.as_str() {
                    "comp" => "NAS",
                    "dji" => "DJI",
                    _ => "SPI",
                }
                .into(),
                match target.as_str() {
                    "comp" => "NAS@IXIC",
                    "dji" => "DJI@DJI",
                    _ => "SPI@SPX",
                }
                .into(),
                crate::us_session::REGULAR,
            )
        }
        "self" => {
            let code = symbol.trim().to_ascii_uppercase();
            let domestic = code.strip_prefix('A').unwrap_or(&code);
            if crate::domestic_stock_code::is_short_code(domestic) {
                ("kr", session.into(), domestic.into(), session)
            } else {
                let exchange = crate::us_master::load_catalog(root)
                    .and_then(|catalog| {
                        catalog
                            .symbols
                            .into_iter()
                            .find(|e| e.eligible && e.symbol.as_deref() == Some(&code))
                    })
                    .map(|e| e.record.exchange)
                    .ok_or_else(|| format!("{code} 거래소 확인 안 됨"))?;
                ("us", exchange, code, session)
            }
        }
        _ => {
            tracing::warn!(requested = %target, "history_cache: unsupported series target");
            return Err("지원하지 않는 비교 대상입니다".to_string());
        }
    };
    Ok(Key {
        market: market.into(),
        axis,
        symbol,
        adjusted: target != "self" || minute_ncnt(&timeframe).is_none(),
        timeframe,
        session: selected.into(),
    })
}

/// Coordinate of the indicator input history. US stock minute bars read the chronological
/// `"all"` line (pre/regular/after, daytime excluded), or `"all_with_daytime"` when the strategy
/// selected `daytime` (D528: weekly-daytime + pre/regular/after, 1,440 min/day); everything else
/// equals `order_coordinate`.
pub(crate) fn input_coordinate(
    root: &str,
    symbol: &str,
    target: &str,
    timeframe: &str,
    session: &str,
) -> Result<Key, String> {
    let mut key = order_coordinate(root, symbol, target, timeframe, session)?;
    if key.market == "us" && target == "self" && minute_ncnt(&key.timeframe).is_some() {
        key.session = if session == crate::us_session::DAYTIME { "all_with_daytime" } else { "all" }.into();
    }
    Ok(key)
}

pub(super) fn job_protection_keys(state: &EngineState, config: &WatchBotJobConfig) -> Vec<Key> {
    let Some(session) = config.market_session.as_deref() else { return vec![] };
    let base = normalize_signal_timeframe(&config.signal_timeframe);
    let mut refs = vec![model::RuntimeSeriesRef::new("self", &base)];
    let benchmarks = match super::resolve_job_runtime(state, config) {
        Ok(super::ResolvedJobRuntime::Graph(plan)) => {
            refs.extend(model::collect_indicator_series_refs(&plan, &base));
            model::collect_runtime_benchmark_requests(&plan, &base)
        }
        Ok(super::ResolvedJobRuntime::Legacy { .. }) => vec![],
        Err(error) => {
            tracing::warn!(job_id = %config.id, %error, "chart cache job strategy coordinates unavailable");
            vec![]
        }
    };
    // The repair reader consumes its own 1m selected-session (order) key. Every session, the
    // daytime one included (D528), runs `minute_readiness`, so that key stays protected.
    let repair_key = refs.iter().any(|r| r.target == "self" && minute_ncnt(&r.timeframe).is_some());
    let mut keys = Vec::new();
    let add = |keys: &mut Vec<Key>, symbol: &str, target: &str, timeframe: &str| {
        match coordinate(&state.data_root, symbol, target, timeframe, session) {
            Ok(key) if !keys.contains(&key) => keys.push(key),
            Ok(_) => {}
            Err(error) => tracing::warn!(job_id = %config.id, %symbol, %target, %timeframe, %error,
                "chart cache job coordinate unavailable"),
        }
    };
    for stock in &config.stocks {
        for r in &refs {
            add(&mut keys, &stock.code, &r.target, &r.timeframe);
        }
        if repair_key {
            match order_coordinate(&state.data_root, &stock.code, "self", "1m", session) {
                Ok(key) if !keys.contains(&key) => keys.push(key),
                Ok(_) => {}
                Err(error) => tracing::warn!(job_id = %config.id, symbol = %stock.code, %error,
                    "chart cache job repair coordinate unavailable"),
            }
        }
        if !benchmarks.is_empty() {
            match series::benchmark_market_for_symbol(&state.data_root, &stock.code) {
                Ok(market) => for request in &benchmarks {
                    if let Ok(target) = model::resolve_runtime_benchmark_target(&request.requested_target, market) {
                        add(&mut keys, &stock.code, &target, &request.timeframe);
                    }
                },
                Err(error) => tracing::warn!(job_id = %config.id, symbol = %stock.code, %error,
                    "chart cache job benchmark coordinate unavailable"),
            }
        }
    }
    keys
}

pub(super) fn sync_job_protection(data_root: &str, job_id: &str, keys: &[Key]) {
    if let Err(error) = crate::history_cache::set_job_owner(data_root, &format!("job:{job_id}"), keys) {
        tracing::warn!(%job_id, %error, "chart cache job protection update failed");
    }
}

pub(super) fn release_job_protection(data_root: &str, job_id: &str) {
    sync_job_protection(data_root, job_id, &[]);
}

/// Project replay copies onto the same non-calendar end times as history bars.
/// Stored labels and OHLCV remain intact; final period values never appear early.
pub(crate) fn preview_visibility(
    root: &str,
    symbol: &str,
    session: &str,
    now: chrono::DateTime<Utc>,
    plan: &model::RuntimeGraphPlan,
    candles: &[Candle],
    context: &RuntimeSeriesContext,
    timing: crate::history_cache::UsDailySignalTiming,
) -> Result<(Vec<Candle>, RuntimeSeriesContext), String> {
    let mut visible = context.clone();
    let mut decisions = candles.to_vec();
    let shift = |target: &str, timeframe: &str, rows: &mut Vec<Candle>| -> Result<(), String> {
        let key = coordinate(root, symbol, target, timeframe, session)?;
        for row in rows {
            row.ts = crate::history_cache::bar_timing_for_us_daily_signal(&key, row.ts, timing)
                .map_err(|error| error.to_string())?.1;
        }
        Ok(())
    };
    shift("self", &context.base_timeframe, &mut decisions)?;
    if decisions.iter().any(|bar| bar.ts > now.timestamp()) {
        return Err("기본 봉 미확정".into());
    }
    model::collect_series_visibility(plan, &context.base_timeframe)?;
    // Historical data contains final OHLCV, not the forming values observed then.
    // Even explicit forming references must wait for settlement in preview replay.
    for (series_ref, rows) in &mut visible.series {
        shift(&series_ref.target, &series_ref.timeframe, rows)?;
    }
    for benchmark in visible.benchmarks.values_mut() {
        shift(&benchmark.resolved_target, &benchmark.timeframe, &mut benchmark.candles)?;
    }
    Ok((decisions, visible))
}

pub(crate) fn forming_references(plan: &model::RuntimeGraphPlan, timeframe: &str) -> Vec<model::RuntimeSeriesRef> {
    let mut seen = std::collections::HashSet::new();
    plan.nodes.values().filter(|node| node.kind == "condition"
        && node.data.get("candle_reference").and_then(serde_json::Value::as_str) == Some("forming"))
        .map(|node| model::node_series_ref(node, timeframe))
        .filter(|reference| seen.insert(reference.clone())).collect()
}

pub(crate) type PreviewFormingRows = HashMap<model::RuntimeSeriesRef, Vec<Option<Candle>>>;

pub(crate) fn preview_forming_rows(
    root: &str, symbol: &str, session: &str, plan: &model::RuntimeGraphPlan,
    base: &[Candle], decisions: &[Candle], context: &RuntimeSeriesContext,
    subbars: &HashMap<String, Vec<Candle>>,
    timing: crate::history_cache::UsDailySignalTiming,
) -> Result<PreviewFormingRows, String> {
    let mut output = HashMap::new();
    for reference in forming_references(plan, &context.base_timeframe) {
        let key = coordinate(root, symbol, &reference.target, &reference.timeframe, session)?;
        let upper = context.series.get(&reference).map(Vec::as_slice).unwrap_or_else(|| {
            if reference == model::RuntimeSeriesRef::new("self", &context.base_timeframe) { base } else { &[] }
        });
        let lower = subbars.get(&reference.target).map(Vec::as_slice).unwrap_or_default();
        let windows = upper.iter().map(|bar|
            crate::history_cache::bar_timing_for_us_daily_signal(&key, bar.ts, timing)
                .map(|(start, end)| (start, end, bar.ts)).map_err(|err| err.to_string()))
            .collect::<Result<Vec<_>, _>>()?;
        let samples = decisions.iter().map(|decision| {
            let at = decision.ts;
            let &(start, end, label) = windows.get(windows.partition_point(|window| window.1 <= at))?;
            if at < start || at >= end || reference.timeframe == "1m" { return None; }
            let rows = &lower[lower.partition_point(|c| c.ts < start)..lower.partition_point(|c| c.ts < start || c.ts + 60 <= at)];
            // A zero-volume stock observation does not set prices for a traded
            // prefix. Index prices remain observable independently of volume.
            let mut rows = rows.iter().filter(|bar| key.index() || bar.volume > 0.0);
            let first = rows.next()?;
            let mut partial = Candle::new(label, first.open, first.high, first.low, first.close, first.volume);
            for bar in rows {
                partial.high = partial.high.max(bar.high);
                partial.low = partial.low.min(bar.low);
                partial.close = bar.close;
                partial.volume += bar.volume;
            }
            Some(partial)
        }).collect();
        output.insert(reference, samples);
    }
    Ok(output)
}

pub(crate) async fn preview_subbars(
    state: &EngineState, symbol: &str, session: &str, now: chrono::DateTime<Utc>,
    plan: &model::RuntimeGraphPlan, timeframe: &str,
) -> Result<HashMap<String, Vec<Candle>>, String> {
    let mut sources = HashMap::new();
    let deadline = Some(tokio::time::Instant::now() + CYCLE_HISTORY_BUDGET);
    for reference in forming_references(plan, timeframe) {
        if reference.timeframe == "1m" || sources.contains_key(&reference.target) { continue; }
        let rows = healthy_closed_rows(state, symbol, &reference.target, "1m", session, now, 1, deadline).await?;
        sources.insert(reference.target, rows.into_iter().map(|row| row.candle).collect());
    }
    Ok(sources)
}

// F4: only capped minute inputs need convergence guards. Source: indicators.rs
// ema: q=1-2/(n+1), Wilder (rsi/atr/adx): q=1-1/n. After k updates the
// seed residual is q^k, so k=ceil(ln(1e-6)/ln(q)), PLUS the seed window.
// Claude's floors ceil(3.5*(n+1)) / ceil(14*n) are retained. The EMA floor
// alone leaves exp(-7) ~= 9e-4, so use the larger exact residual bound.
// This bounds seed weight, not arbitrary cancellation/zero-relative errors.
fn minute_requirement(
    name: &str,
    params: &[f64],
    minimum: usize,
    line: crate::c1_preparation::requirements::MinuteLine,
    tf_min: u64,
) -> Result<usize, String> {
    let requirement = crate::c1_preparation::requirements::native(name, params, 0)
        .map_err(|e| format!("history_requirement:{e:?}"))?;
    // The shared BT rule table decides what is reproducible: save/start-time refusal
    // (`validate_minute_reproducibility`) and this run-time check can never disagree.
    let table = minute_table(name, params, line, tf_min)?;
    let p = |i: usize| params.get(i).copied().unwrap_or(0.0) as usize;
    let ema = |n: usize| {
        let updates = if n <= 1 {
            0
        } else {
            (1e-6_f64.ln() / (1.0 - 2.0 / (n as f64 + 1.0)).ln()).ceil() as usize
        };
        (n + updates).max((3.5 * (n as f64 + 1.0)).ceil() as usize)
    };
    let wilder = |n: usize| {
        let updates = if n <= 1 {
            0
        } else {
            (1e-6_f64.ln() / (1.0 - 1.0 / n as f64).ln()).ceil() as usize
        };
        (n + updates + 1).max(14 * n)
    };
    let extra = match name {
        // Minute `obv` resets at each trading day's first bar, the divergence
        // family reseeds a fixed window and `higher_tf_*` groups by trading day
        // (BT #108): the shared rule table gives the bars that make a bounded
        // window bit-identical to the full history.
        "consecutive_up" | "consecutive_down" | "pivot_high" | "pivot_low" => 0,
        "obv" => table,
        "ema" | "ema_distance_pct" => ema(p(0)),
        "rsi" | "atr" => wilder(p(0)),
        "adx" => 2 * wilder(p(0)), // two successive Wilder smoothers
        "apo" | "macd" => ema(p(0)).max(ema(p(1))),
        "macd_signal" | "macd_hist" => ema(p(0)).max(ema(p(1))) + ema(p(2)),
        "keltner_upper" | "keltner_lower" => ema(p(0)).max(wilder(p(0))),
        "keltner_middle" => ema(p(0)),
        "atr_trailing_stop" => wilder(p(0)),
        "rsi_regime_bull" | "rsi_regime_bear" => wilder(p(0)) + p(1),
        name if name.contains("divergence") || name.starts_with("higher_tf_") => table,
        // ma_gap_* uses SMA, despite the general registry's recursive flag.
        "ma_gap_pct" | "ma_gap_change_pct" => 0,
        name if name.starts_with("adaptive_exit_") => ema(p(2)).max(wilder(p(3)) + p(4)),
        name if name.starts_with("supercycle_") => (ema(p(0)) + p(1))
            .max(wilder(p(2)) + p(3))
            .max(wilder(p(5)))
            .max(wilder(p(6))),
        // Recursive indicators the shared table confirms (e.g. `adx_plus_di`) use its bars;
        // an unconfirmed one was already refused by `minute_table` above.
        _ if requirement.recursive => table,
        _ => 0,
    };
    // Include the existing offsets/lookbacks conservatively as well.
    Ok(minimum.max(extra.saturating_add(minimum)))
}

fn minute_table(
    name: &str,
    params: &[f64],
    line: crate::c1_preparation::requirements::MinuteLine,
    tf_min: u64,
) -> Result<usize, String> {
    use crate::c1_preparation::requirements::{minute_reproducibility_bars_uncapped, MinuteRule};
    match minute_reproducibility_bars_uncapped(name, params, line, tf_min) {
        Ok(bars) => Ok(bars as usize),
        Err(MinuteRule::Reject(reason)) => Err(format!("MINUTE_REPRODUCIBILITY: {reason}")),
        Err(MinuteRule::Unconfirmed) => Err(format!("과거 봉 한도로 재현 불가: {name} (수렴 범위 미확인)")),
    }
}

/// Minute trading-day line of a job: the order session picks the Korean venue;
/// every other selected session is the US `pre+regular+after` input line.
pub(crate) fn minute_line_for_session(session: &str) -> crate::c1_preparation::requirements::MinuteLine {
    use crate::c1_preparation::requirements::MinuteLine;
    match session {
        "premarket" | "regular" | "after" | "daytime" | "all" => MinuteLine::Us,
        other => MinuteLine::kr(Some(other)),
    }
}

fn resolved_node_indicator(
    node: &model::RuntimeGraphNode,
    plan: &model::RuntimeGraphPlan,
) -> Option<crate::indicator_map::ResolvedIndicator> {
    let params = node
        .data
        .get("params")
        .and_then(serde_json::Value::as_object)
        .map(|values| {
            values
                .iter()
                .map(|(k, v)| {
                    (
                        k.clone(),
                        crate::graph_runtime::interpreter::resolve_param_value(v, &plan.params),
                    )
                })
                .collect()
        })
        .unwrap_or_default();
    crate::indicator_map::resolve_indicator(
        node.data
            .get("indicator_id")
            .and_then(serde_json::Value::as_str)
            .unwrap_or_default(),
        node.data
            .get("output")
            .and_then(serde_json::Value::as_str)
            .unwrap_or("value"),
        &params,
    )
}

fn needs_checkpoint(name: &str) -> bool {
    matches!(
        name,
        "consecutive_up" | "consecutive_down" | "pivot_high" | "pivot_low"
    )
}

// Once a reset / fully confirmed pivot is inside the evaluated prefix, later
// values cannot depend on the discarded prefix. Never use a later checkpoint
// to certify an earlier offset or the previous value in a cross comparison.
fn checkpoint_health(
    name: &str,
    params: &[f64],
    candles: &[Candle],
    index: usize,
) -> Result<(), String> {
    if !needs_checkpoint(name) {
        return Ok(());
    }
    let error = || format!("과거 봉 한도로 재현 불가: {name} (평가 지점 이전 리셋/확정 피벗 없음)");
    let prefix = candles.get(..=index).ok_or_else(error)?;
    let known = match name {
        "consecutive_up" => prefix.windows(2).any(|w| w[1].close <= w[0].close),
        "consecutive_down" => prefix.windows(2).any(|w| w[1].close >= w[0].close),
        _ => {
            crate::c1_preparation::requirements::native(name, params, 0)
                .map_err(|e| format!("history_requirement:{e:?}"))?;
            let high = name == "pivot_high";
            let values: Vec<_> = prefix
                .iter()
                .map(|c| if high { c.high } else { c.low })
                .collect();
            crate::indicators::pivot(&values, params[0] as usize, params[1] as usize, high)
                .last()
                .is_some_and(|v| v.is_finite())
        }
    };
    if known {
        Ok(())
    } else {
        Err(error())
    }
}

pub(super) fn legacy_input_health(
    runtime: &ResolvedJobRuntime,
    timeframe: &str,
    candles: &[Candle],
) -> Result<(), String> {
    match runtime {
        ResolvedJobRuntime::Legacy {
            entry,
            trading,
            exit, ..
        } => legacy_conditions_health(
            [entry.as_ref(), trading.as_ref(), exit.as_ref()],
            timeframe,
            candles,
        ),
        ResolvedJobRuntime::Graph(_) => Ok(()),
    }
}

pub(crate) fn legacy_conditions_health<'a>(
    conditions: impl IntoIterator<Item = Option<&'a crate::dsl::Condition>>,
    timeframe: &str,
    candles: &[Candle],
) -> Result<(), String> {
    if minute_ncnt(timeframe).is_none() {
        return Ok(());
    }
    for condition in conditions.into_iter().flatten() {
        for expr in &condition.exprs {
            let offset = usize::from(matches!(
                expr.op,
                crate::dsl::RelOp::CrossAbove | crate::dsl::RelOp::CrossBelow
            ));
            let index = candles.len().checked_sub(1 + offset).unwrap_or(usize::MAX);
            for operand in [&expr.left, &expr.right] {
                if let crate::dsl::Operand::Indicator { name, params } = operand {
                    checkpoint_health(name, params, candles, index)?;
                }
            }
        }
    }
    Ok(())
}

fn graph_input_health(
    plan: &model::RuntimeGraphPlan,
    base: &str,
    wanted: &model::RuntimeSeriesRef,
    base_candles: &[Candle],
    candles: &[Candle],
) -> Result<(), String> {
    if wanted.timeframe == "1d" {
        // Keep this new gate scoped to daily MA inputs. Quote-only/event graphs
        // without an MA retain their existing history requirements.
        if !plan.nodes.values().any(|node| model::is_daily_moving_average_node(node, base)
            && model::node_series_ref(node, base) == *wanted) {
            return Ok(());
        }
        // Daily bars use their actual returned count, including each indicator's
        // existing warmup requirement; minute convergence rules stay separate.
        let minimum = graph_minimum(plan, base, &wanted.target, &wanted.timeframe)?;
        if candles.len() < minimum {
            return Err(format!("봉 부족(확보 {}봉)", candles.len()));
        }
        return Ok(());
    }
    if minute_ncnt(&wanted.timeframe).is_none() {
        return Ok(());
    }
    let indicators: Vec<_> = plan
        .nodes
        .values()
        .filter(|n| n.kind == "indicator" && model::node_series_ref(n, base) == *wanted)
        .filter_map(|n| resolved_node_indicator(n, plan))
        .filter(|r| needs_checkpoint(&r.name))
        .collect();
    if indicators.is_empty() {
        return Ok(());
    }
    // Conservative shared cursor: all condition/state reads, including closed
    // offsets, crosses and expression subscripts. This can block an unrelated
    // older read, but must never authorize a value before its checkpoint.
    let aliases = plan
        .nodes
        .values()
        .filter(|n| n.kind == "indicator")
        .filter_map(|n| {
            n.data
                .get("alias")
                .and_then(serde_json::Value::as_str)
                .map(str::to_string)
        })
        .collect();
    let mut offset = 0;
    let mut auxiliary_offset: Option<usize> = None;
    for node in plan.nodes.values() {
        let expression = match node.kind.as_str() {
            "condition"
                if node.data.get("mode").and_then(serde_json::Value::as_str)
                    == Some("expression") =>
            {
                node.data
                    .get("expression")
                    .and_then(serde_json::Value::as_str)
            }
            "state" => node
                .data
                .get("write_expression")
                .and_then(serde_json::Value::as_str),
            "condition" => {
                let closed_offset = if node
                    .data
                    .get("candle_reference")
                    .and_then(serde_json::Value::as_str)
                    == Some("closed_offset")
                {
                    node.data
                        .get("candle_offset_bars")
                        .and_then(|v| {
                            v.as_f64()
                                .or_else(|| v.as_str().and_then(|s| s.parse().ok()))
                        })
                        .filter(|v| v.is_finite() && *v >= 1.0)
                        .map(|v| v as usize)
                        .unwrap_or(1)
                } else {
                    0
                };
                let cross = node
                    .data
                    .get("operator")
                    .and_then(serde_json::Value::as_str)
                    .is_some_and(|s| s.to_ascii_lowercase().contains("cross"));
                let read_offset = closed_offset
                    .saturating_add(usize::from(cross))
                    .saturating_add(crate::graph_runtime::model::condition_extra_lookback(&node.data));
                offset = offset.max(read_offset);
                if crate::graph_runtime::interpreter::auxiliary_closed_offset_ref(node, base)
                    .as_ref()
                    == Some(wanted)
                {
                    auxiliary_offset = Some(auxiliary_offset.unwrap_or(0).max(read_offset));
                }
                None
            }
            _ => None,
        };
        if let Some(expression) = expression {
            let deps = crate::graph_runtime::expression::observed_series_dependencies(
                expression,
                &plan.params,
                &aliases,
                base_candles.len(),
            )?;
            offset = offset.max(
                deps.indicator_offsets
                    .values()
                    .flat_map(|v| v.iter())
                    .copied()
                    .max()
                    .unwrap_or(0),
            );
        }
    }
    let mut index = base_candles
        .len()
        .checked_sub(offset.saturating_add(1))
        .and_then(|i| base_candles.get(i))
        .and_then(|base| candles.partition_point(|c| c.ts <= base.ts).checked_sub(1));
    if let Some(auxiliary_offset) = auxiliary_offset {
        // The evaluator reads closed offsets on the visible auxiliary source axis.
        // Keep the earlier cursor, and preserve failure if either history is short.
        let auxiliary_index = base_candles.last().and_then(|base| {
            candles
                .partition_point(|c| c.ts <= base.ts)
                .checked_sub(auxiliary_offset.saturating_add(1))
        });
        index = index.zip(auxiliary_index).map(|(a, b)| a.min(b));
    }
    let index = index.unwrap_or(usize::MAX);
    for indicator in indicators {
        checkpoint_health(&indicator.name, &indicator.params, candles, index)?;
    }
    Ok(())
}

/// Warmup requirements reuse the indicator registry used by the interpreter.
pub(crate) fn graph_minimum(
    plan: &model::RuntimeGraphPlan,
    base: &str,
    target: &str,
    timeframe: &str,
) -> Result<usize, String> {
    // Market unknown: take the stricter of the Korean and US lines.
    let kr = graph_minimum_line(plan, base, target, timeframe, crate::c1_preparation::requirements::MinuteLine::KrAny)?;
    let us = graph_minimum_line(plan, base, target, timeframe, crate::c1_preparation::requirements::MinuteLine::Us)?;
    Ok(kr.max(us))
}

pub(crate) fn graph_minimum_line(
    plan: &model::RuntimeGraphPlan,
    base: &str,
    target: &str,
    timeframe: &str,
    line: crate::c1_preparation::requirements::MinuteLine,
) -> Result<usize, String> {
    let wanted = model::RuntimeSeriesRef::new(target, timeframe);
    let mut minimum = 1;
    for node in plan
        .nodes
        .values()
        .filter(|n| n.kind == "indicator" && model::node_series_ref(n, base) == wanted)
    {
        let mut bars =
            crate::graph_runtime::interpreter::resolved_indicator_requirement_bars(node, plan)?;
        if let Some(tf_min) = minute_ncnt(timeframe) {
            if let Some(resolved) = resolved_node_indicator(node, plan) {
                bars = minute_requirement(&resolved.name, &resolved.params, bars, line, u64::from(tf_min))?;
            }
        }
        minimum = minimum.max(bars);
    }
    Ok(minimum)
}

pub(super) fn runtime_minimum(
    runtime: &ResolvedJobRuntime,
    config: &WatchBotJobConfig,
) -> Result<usize, String> {
    let mut minimum = match runtime {
        ResolvedJobRuntime::Graph(plan) => graph_minimum_line(
            plan,
            &config.signal_timeframe,
            "self",
            &config.signal_timeframe,
            minute_line_for_session(config.market_session.as_deref().unwrap_or_default()),
        )?,
        ResolvedJobRuntime::Legacy {
            entry,
            trading,
            exit, ..
        } => legacy_minimum_line(
            [entry.as_ref(), trading.as_ref(), exit.as_ref()],
            &config.signal_timeframe,
            minute_line_for_session(config.market_session.as_deref().unwrap_or_default()),
        )?,
    };
    if config.risk_policy.max_pair_correlation.is_some() {
        minimum =
            minimum.max(config.risk_policy.correlation_lookback_bars.unwrap_or(60) as usize + 1);
    }
    // R5a: warmup covers the D540-merged volatility target (job or YAML) and a YAML `atr_risk`.
    let merged = super::portfolio_risk::merge_portfolio_risk(&runtime.risk().policy, config);
    if merged.volatility_target_annual_pct.is_some() {
        minimum = minimum.max(merged.volatility_lookback_bars.unwrap_or(20) as usize + 1);
    }
    if let Some(crate::graph_runtime::model::PositionSizingRule::AtrRisk { atr_period, .. }) =
        runtime.position_sizing()
    {
        minimum = minimum.max(atr_period);
    }
    if let Some(rule) = runtime.risk().stop_loss_atr {
        minimum = minimum.max(rule.period);
    }
    Ok(minimum)
}

/// The same warmup/convergence contract for watch-bot and execute conditions.
pub(crate) fn legacy_minimum<'a>(
    conditions: impl IntoIterator<Item = Option<&'a crate::dsl::Condition>> + Clone,
    timeframe: &str,
) -> Result<usize, String> {
    use crate::c1_preparation::requirements::MinuteLine;
    let kr = legacy_minimum_line(conditions.clone(), timeframe, MinuteLine::KrAny)?;
    Ok(kr.max(legacy_minimum_line(conditions, timeframe, MinuteLine::Us)?))
}

pub(crate) fn legacy_minimum_line<'a>(
    conditions: impl IntoIterator<Item = Option<&'a crate::dsl::Condition>>,
    timeframe: &str,
    line: crate::c1_preparation::requirements::MinuteLine,
) -> Result<usize, String> {
    let mut minimum = 1;
    for condition in conditions.into_iter().flatten() {
        for expr in &condition.exprs {
            for operand in [&expr.left, &expr.right] {
                if let crate::dsl::Operand::Indicator { name, params } = operand {
                    let required = crate::c1_preparation::requirements::native(name, params, 1)
                        .map_err(|e| format!("history_requirement:{e:?}"))?;
                    let bars = if let Some(tf_min) = minute_ncnt(timeframe) {
                        // Legacy (condition-text) evaluation carries no market, so the
                        // session-reset minute definitions cannot be applied to it.
                        let lower = name.to_ascii_lowercase();
                        if lower == "obv" || lower.contains("divergence") || lower.starts_with("higher_tf_") {
                            return Err(format!(
                                "과거 봉 한도로 재현 불가: {lower} (기존 방식 전략의 분봉에는 시장 정보가 없습니다. 그래프 전략으로 만들어 주세요)"
                            ));
                        }
                        minute_requirement(name, params, required.bars as usize, line, u64::from(tf_min))?
                    } else {
                        required.bars as usize
                    };
                    minimum = minimum.max(bars);
                }
            }
        }
    }
    Ok(minimum)
}

// F2: preserve the pre-split input span for recursive and finite indicators alike.
// F3: the cache bounds minute requests to its newest MAX_BARS settled slots.
// Source: series_fetch::{signal_timeframe_history_days, fetch_candles_for_session_tagged}.
fn request_start(key: &Key, to: chrono::NaiveDate, min_bars: usize) -> chrono::NaiveDate {
    let days = match key.timeframe.as_str() {
        "W" => 1500,
        "M" | "Y" => 3650,
        tf if key.market == "kr" && key.symbol.len() == 6 && minute_ncnt(tf).is_some() => {
            (i64::from(minute_ncnt(tf).unwrap()) * 8).clamp(30, 400)
        }
        // The chronological US line holds 960 minutes per trading day (1,440 with the weekly
        // daytime session); sizing the span from the strategy's bar need keeps a warm `Tail`
        // read to a page or two instead of re-reading 400 days. x2 + 14 covers weekends and
        // holidays.
        tf if key.chronological_us_minutes() => {
            let minutes = i64::from(minute_ncnt(tf).unwrap_or(1));
            let per_day = if key.all_sessions_with_daytime() { 1440 } else { 960 };
            ((min_bars.max(1) as i64 * minutes) / per_day * 2 + 14).clamp(14, 400)
        }
        _ => 400,
    };
    to - chrono::Duration::days(days)
}

// Shared by every historical input in one evaluation, below the 10s quote limit.
pub(super) const CYCLE_HISTORY_BUDGET: std::time::Duration = std::time::Duration::from_secs(3);

pub(crate) async fn fetch(
    state: &EngineState,
    symbol: &str,
    target: &str,
    timeframe: &str,
    session: &str,
    now: chrono::DateTime<Utc>,
    minimum_bars: usize,
    deadline: Option<tokio::time::Instant>,
) -> Result<Response, String> {
    fetch_from(state, symbol, target, timeframe, session, now, minimum_bars, deadline, None).await
}

/// Protection adds the cursor's calendar date without shortening recursive warmup.
#[allow(clippy::too_many_arguments)]
pub(super) async fn fetch_from(
    state: &EngineState, symbol: &str, target: &str, timeframe: &str, session: &str,
    now: chrono::DateTime<Utc>, minimum_bars: usize, deadline: Option<tokio::time::Instant>,
    cursor: Option<i64>,
) -> Result<Response, String> {
    if deadline.is_some_and(|end| tokio::time::Instant::now() >= end) {
        return Err("history_cycle_budget_exhausted".into());
    }
    let mut request = watch_input_request(state, symbol, target, timeframe, session, now, minimum_bars)?;
    if let Some(at) = cursor.and_then(|ts| chrono::DateTime::from_timestamp(ts, 0)) {
        let zone = if request.key.market == "us" { chrono_tz::America::New_York } else { chrono_tz::Asia::Seoul };
        request.from = request.from.min(at.with_timezone(&zone).date_naive());
    }
    crate::history_cache::fetch_for_watch_bot(state, &request, deadline).await.map_err(|e| e.to_string())
}

/// Indicator-input history request: the input coordinate (`"all"` for US stock minutes).
fn watch_input_request(
    state: &EngineState, symbol: &str, target: &str, timeframe: &str, session: &str,
    now: chrono::DateTime<Utc>, minimum_bars: usize,
) -> Result<Request, String> {
    let key = input_coordinate(&state.data_root, symbol, target, timeframe, session)?;
    watch_request_for(key, target, timeframe, session, now, minimum_bars)
}

/// `1m` continuity-repair request: the selected-session order coordinate, never `"all"`.
fn watch_repair_request(
    state: &EngineState, symbol: &str, session: &str, now: chrono::DateTime<Utc>,
) -> Result<Request, String> {
    let key = order_coordinate(&state.data_root, symbol, "self", "1m", session)?;
    watch_request_for(key, "self", "1m", session, now, 1)
}

fn watch_request_for(
    key: Key, target: &str, timeframe: &str, session: &str,
    now: chrono::DateTime<Utc>, minimum_bars: usize,
) -> Result<Request, String> {
    if minute_ncnt(timeframe).is_some() && minimum_bars > crate::history_cache::MAX_BARS {
        return Err(format!(
            "과거 봉 한도로 준비 불가: 전략 요구 봉 수가 한도 초과: {minimum_bars} > {}",
            crate::history_cache::MAX_BARS
        ));
    }
    if target != "self" {
        let market = if key.market == "us" {
            model::RuntimeBenchmarkMarket::Us
        } else {
            model::RuntimeBenchmarkMarket::Kospi
        };
        series::validate_index_series_session(market, timeframe, Some(session))?;
    }
    // The chronological line is keyed by the US trading date of `now`, not by a session
    // name (`trading_date("all")` does not exist).
    let to = if key.chronological_us_minutes() {
        chrono::NaiveDate::parse_from_str(&crate::us_session::at(now.timestamp()).trading_date, "%Y-%m-%d")
            .map_err(|e| e.to_string())?
    } else {
        series::freshness::trading_date(&key.session, now, minute_ncnt(timeframe).is_some())?
    };
    let from = request_start(&key, to, minimum_bars);
    Ok(Request { key, from, to, as_of: now, min_bars: minimum_bars.max(1) })
}

#[derive(Clone, Copy, Debug)]
pub(crate) struct MinuteReadiness {
    pub(super) no_trade: Option<NoTradeCoverage>,
}

pub(super) const MINUTE_BOUNDARY_PENDING: &str = "continuity_boundary_pending";

pub(super) struct MinuteEvaluation {
    pub(super) at: chrono::DateTime<Utc>,
    pub(super) deadline: tokio::time::Instant,
    pub(super) wake_on_repair: bool,
}

pub(super) struct MinuteInput {
    pub minimum_bars: usize,
    pub deadline: Option<tokio::time::Instant>,
    pub readiness: Option<MinuteReadiness>,
}

/// R2: the warmed shortcut only proves the selected-session `1m` window the readiness proof
/// covered. It is never a source for a chronological line (`"all"` or `"all_with_daytime"`).
fn warmed_shortcut_allowed(key: &Key) -> bool {
    !key.chronological_us_minutes()
}

pub(super) async fn fetch_for_minute_input(
    state: &EngineState, symbol: &str, target: &str, timeframe: &str, session: &str,
    now: chrono::DateTime<Utc>, input: MinuteInput,
) -> Result<Response, String> {
    if input.readiness.is_some() && target == "self" && minute_ncnt(timeframe).is_some() {
        let request = watch_input_request(state, symbol, target, timeframe, session, now, input.minimum_bars)?;
        // R2: the warmed shortcut proves continuity only for the selected-session `1m`
        // window. The chronological line spans sessions the readiness proof never saw, so
        // it always reads through `fetch` (and its `Tail` revalidation).
        if warmed_shortcut_allowed(&request.key) {
            match crate::history_cache::warmed_watch_minute_history(&state.data_root, &request) {
                Ok(rows) if entry_health(&rows).is_ok() => return Ok(rows),
                Err(error) => tracing::debug!(%symbol, %timeframe, %error, "minute warmup requires provider read"),
                _ => {}
            }
        }
    }
    fetch(state, symbol, target, timeframe, session, now, input.minimum_bars, input.deadline).await
}

struct PendingMinuteRepair {
    before: RepairBaseline,
    through: i64,
    finished_at: chrono::DateTime<Utc>,
}

#[derive(Default)]
pub(super) struct MinuteHistory {
    session_start: i64,
    repair_from: i64,
    pub(super) ready: Option<MinuteContinuity>,
    pending: Option<PendingMinuteRepair>,
}

pub(super) type MinuteHistoryByCoordinate = HashMap<(RuntimeKey, MinuteCoordinate), Arc<tokio::sync::Mutex<MinuteHistory>>>;

impl MinuteHistory {
    fn invalidate(&mut self) {
        if let Some(previous) = self.ready.take() {
            self.repair_from = previous.verified_no_trade_through;
        }
        self.pending = None;
    }
}

fn active_minute_window(root: &str, session: &str, now: chrono::DateTime<Utc>) -> Result<Option<(i64, i64)>, String> {
    use crate::candle_expectations::SlotOutcome;
    let date = series::freshness::trading_date(session, now, true)?;
    let engine = crate::history_cache::expectation_engine(root).map_err(|e| e.to_string())?;
    let slots = match engine.expected_slots(session, date, "1m").map_err(|e| e.to_string())? {
        SlotOutcome::Available { slots, .. } => slots,
        SlotOutcome::KnownClosed { .. } => return Ok(None),
        SlotOutcome::Unavailable { reason, .. } => return Err(reason),
    };
    let at = now.timestamp();
    let Some(index) = slots.iter().position(|slot| slot.ts <= at && at < slot.ts_end && slot.ts_end - slot.ts == 60)
        else { return Ok(None); };
    let end = slots[index].ts;
    let mut start = end;
    for slot in slots[..index].iter().rev().take_while(|slot| slot.ts_end - slot.ts == 60) {
        if slot.ts_end != start { break; }
        start = slot.ts;
    }
    Ok(Some((start, end)))
}

impl WatchBotManager {
    pub(super) async fn minute_readiness(
        &self, state: &EngineState, scope: &super::cycle::ObservationScope<'_>,
        coordinate: &MinuteCoordinate, feed: Option<&Result<series::CheckedCandleBatchSeries, String>>,
        evaluation: MinuteEvaluation,
    ) -> Result<Option<MinuteReadiness>, String> {
        let MinuteEvaluation { at, deadline, wake_on_repair } = evaluation;
        let Some((start, end)) = active_minute_window(&state.data_root, &coordinate.session, at)? else { return Ok(None); };
        let request = watch_repair_request(state, &coordinate.symbol, &coordinate.session, at)?;
        if request.key.market != coordinate.market || request.key.symbol != coordinate.symbol
            || (coordinate.market == "us" && super::realtime_demand::confirmed_listing(&request.key.axis, "", false) != Some(coordinate.listing))
        {
            return Err("continuity_repair_coordinate_mismatch".into());
        }
        let key = runtime_key(scope.user_id, scope.mode, scope.workspace_kind, scope.job_id);
        let cell = self.minute_history.lock().await.entry((key, coordinate.clone())).or_default().clone();
        let mut window = tokio::time::timeout_at(deadline, cell.lock()).await.map_err(|_| "continuity_owner_deadline".to_string())?;
        if window.session_start != start {
            *window = MinuteHistory { session_start: start, repair_from: start, ..MinuteHistory::default() };
        }
        let Some(Ok(feed)) = feed else {
            window.invalidate();
            return Err("continuity_candle_batch_unavailable".into());
        };
        let user = sanitize_user_id(scope.user_id);
        let mode = normalize_mode_str(scope.mode);
        let read_facts = || series::feed_continuity(state, &user, &mode, deadline);
        let before = match read_facts().await {
            Ok(facts) => facts,
            Err(error) => { window.invalidate(); return Err(error); }
        };
        let now = super::order_candle_guard::now();
        let Some(baseline) = before.baseline(coordinate, now) else {
            window.invalidate();
            return Err("continuity_registration_unverified".into());
        };
        let mut repaired = false;
        if let Some(pending) = window.pending.take() {
            if pending.before == baseline {
                if !before.sampled_after(pending.finished_at) {
                    window.pending = Some(pending);
                    return Err("continuity_repair_waiting_for_facts".into());
                }
                window.ready = MinuteContinuity::after_repair(pending.through, pending.before, baseline.clone());
                repaired = window.ready.is_some();
            }
        }
        let traded = |ts, owner: &str, provider: &str| {
            if !feed.bars.iter().any(|bar| bar.ts == ts) { return Some(false); }
            let mut receipts = feed.writer_receipts.iter().filter(|row| row.ts == ts);
            let row = receipts.next()?;
            (receipts.next().is_none() && row.owner_id.as_deref() == Some(owner)
                && row.sink.provider == provider && row.finality.as_deref() == Some("final")).then_some(true)
        };
        if let Some(ready) = &mut window.ready {
            match ready.advance(coordinate, &before, end, now, traded) {
                Ok(()) => {
                    let result = MinuteReadiness { no_trade: ready.no_trade() };
                    if repaired && wake_on_repair { self.enqueue_minute_repair(scope, coordinate, end, now).await; }
                    return Ok(Some(result));
                }
                Err(MinuteAdvanceError::BoundaryPending) => return Err(MINUTE_BOUNDARY_PENDING.into()),
                Err(MinuteAdvanceError::Unverified) => window.invalidate(),
            }
        }
        let through = crate::history_cache::repair_watch_minutes(state, &request, window.repair_from, end, deadline)
            .await.map_err(|e| e.to_string())?;
        let finished_at = super::order_candle_guard::now();
        window.pending = Some(PendingMinuteRepair { before: baseline, through, finished_at });
        let after = read_facts().await?;
        let now = super::order_candle_guard::now();
        let pending = window.pending.take().expect("just recorded broker repair");
        let Some(after_baseline) = after.baseline(coordinate, now).filter(|after| *after == pending.before) else {
            return Err("continuity_repair_generation_or_discards_changed".into());
        };
        if !after.sampled_after(finished_at) {
            window.pending = Some(pending);
            return Err("continuity_repair_waiting_for_facts".into());
        }
        let mut ready = MinuteContinuity::after_repair(through, pending.before, after_baseline)
            .ok_or("continuity_repair_unverified")?;
        ready.advance(coordinate, &after, through, now, traded).map_err(|_| "continuity_repair_feed_mismatch")?;
        window.ready = Some(ready);
        if wake_on_repair { self.enqueue_minute_repair(scope, coordinate, through, now).await; }
        Ok(Some(MinuteReadiness { no_trade: None }))
    }
}

#[cfg(test)]
pub(super) async fn healthy_candles(
    state: &EngineState,
    symbol: &str,
    target: &str,
    timeframe: &str,
    session: &str,
    now: chrono::DateTime<Utc>,
    minimum_bars: usize,
    deadline: Option<tokio::time::Instant>,
) -> Result<Vec<Candle>, String> {
    healthy_candles_with_timing(
        state,
        symbol,
        target,
        timeframe,
        session,
        now,
        minimum_bars,
        deadline,
        crate::history_cache::UsDailySignalTiming::AfterSettlement,
    )
    .await
}

/// Same health gate as the evaluation path: keep only the closed prefix proven
/// by the signal timing (including the US daily settlement receipt), then demand
/// the minimum bar count. Callers that compare against held history must supply
/// the job's `us_daily_signal_timing` instead of assuming the default.
#[allow(clippy::too_many_arguments)] // mirrors healthy_candles plus the signal timing
pub(super) async fn healthy_candles_with_timing(
    state: &EngineState,
    symbol: &str,
    target: &str,
    timeframe: &str,
    session: &str,
    now: chrono::DateTime<Utc>,
    minimum_bars: usize,
    deadline: Option<tokio::time::Instant>,
    timing: crate::history_cache::UsDailySignalTiming,
) -> Result<Vec<Candle>, String> {
    let rows =
        healthy_closed_rows(state, symbol, target, timeframe, session, now, minimum_bars, deadline)
            .await?;
    let (mut candles, clocks) = observed_history_rows(rows, false);
    let key = coordinate(&state.data_root, symbol, target, timeframe, session)?;
    let closed_count = closed_prefix_len_with_timing(&key, &candles, Some(&clocks), now, timing)?;
    candles.truncate(closed_count);
    if candles.len() < minimum_bars {
        return Err(format!("봉 부족(확보 {}봉)", candles.len()));
    }
    Ok(candles)
}

async fn healthy_closed_rows(
    state: &EngineState, symbol: &str, target: &str, timeframe: &str, session: &str,
    now: chrono::DateTime<Utc>, minimum_bars: usize, deadline: Option<tokio::time::Instant>,
) -> Result<Vec<crate::history_cache::Bar>, String> {
    if target != "self"
        && !matches!(model::normalize_series_target(target).as_str(), "spx" | "comp" | "dji")
        && normalize_signal_timeframe(timeframe) == "1y"
    {
        return Err("연봉 벤치마크는 제공하지 않습니다".into());
    }
    let response = fetch(
        state,
        symbol,
        target,
        timeframe,
        session,
        now,
        minimum_bars,
        deadline,
    )
    .await?;
    entry_health(&response)?;
    Ok(response
        .bars
        .into_iter()
        .filter(|b| b.state == PeriodState::Closed)
        .collect())
}

pub(crate) fn observed_history_rows(
    rows: Vec<crate::history_cache::Bar>, include_forming: bool,
) -> (Vec<Candle>, RowClocks) {
    let mut clocks = RowClocks::new();
    let candles = rows.into_iter()
        .filter(|bar| bar.state == PeriodState::Closed || (include_forming && bar.current_bar))
        .map(|bar| {
            if let Some(at) = bar.bar_observed_at { clocks.insert(bar.candle.ts, at.timestamp_millis()); }
            bar.candle
        }).collect();
    (candles, clocks)
}

pub(super) fn merge_observed_minutes(
    store: Vec<Candle>, clocks: &mut RowClocks, minutes: &[Candle], timeframe: &str,
    feed: &series::CheckedCandleBatchSeries, session: &str, now: i64,
) -> Result<Vec<Candle>, String> {
    let selected = crate::candle_expectations::MarketSession::parse(session).map_err(|err| err.to_string())?;
    let feed_clocks: RowClocks = feed.writer_receipts.iter().filter_map(|row| {
        let observed = chrono::DateTime::parse_from_rfc3339(row.observed_at.as_deref()?).ok()?;
        Some((row.ts, observed.timestamp_millis()))
    }).collect();
    let interval = minute_ncnt(timeframe).expect("minute feed uses a minute timeframe");
    let latest_clock = |rows: &[Candle]| rows.iter().try_fold(i64::MIN, |latest, bar| {
        feed_clocks.get(&bar.ts).map(|at| latest.max(*at))
    });
    let adopted = |clocks: &mut RowClocks, ts: i64, rows: &[Candle]| {
        clocks.remove(&ts);
        if let Some(at) = latest_clock(rows) {
            clocks.insert(ts, at);
        }
    };
    // KR sessions and every non-chronological input keep the original merge untouched.
    let is_us_line = matches!(session, crate::us_session::DAYTIME | crate::us_session::PREMARKET
        | crate::us_session::REGULAR | crate::us_session::AFTER);
    if !is_us_line {
        return Ok(crate::merge_store_and_live_minute(store, minutes, interval, selected, now, |ts, rows| {
            adopted(clocks, ts, rows)
        }));
    }
    // US stock minutes read the chronological pre/regular/after line; a `daytime` selection
    // reads the line with the weekly-daytime session included (D528).
    let admits = |ts: i64| if session == crate::us_session::DAYTIME {
        crate::us_minute::is_us_chronological_minute_bar_with_daytime(ts, 1)
    } else {
        crate::us_minute::is_us_chronological_minute_bar(ts, 1)
    };
    let mut direct = Vec::new();
    let mut crossing: Vec<(i64, Vec<Candle>)> = Vec::new();
    for bar in minutes.iter().filter(|bar| admits(bar.ts)) {
        let bucket = crate::us_minute::expected_minute_bucket(bar.ts, interval);
        if interval > 1 && crate::us_session::at(bucket).code != session {
            match crossing.last_mut() {
                Some((start, rows)) if *start == bucket => rows.push(*bar),
                _ => crossing.push((bucket, vec![*bar])),
            }
        } else {
            direct.push(*bar);
        }
    }
    let mut merged = crate::merge_store_and_live_minute(store, &direct, interval, selected, now, |ts, rows| {
        adopted(clocks, ts, rows)
    });
    // A bucket that begins before the selected session (e.g. a `regular` 09:00 60m or
    // 09:20 15m bar) is formed from the earlier session's history prefix plus this
    // session's realtime minutes. Without a stored prefix row there is no honest
    // formation: no fake bucket is made from the session's minutes alone. A settled
    // direct bar is never overwritten.
    for (bucket, rows) in crossing {
        if crate::us_minute::chronological_minute_end(bucket, interval) <= now {
            continue;
        }
        let Some(prefix) = merged.iter_mut().find(|bar| bar.ts == bucket) else { continue };
        // Only whole feed minutes after the prefix's own receipt can add volume without
        // counting a minute twice; a prefix without a receipt clock cannot be extended.
        let Some(observed_at) = clocks.get(&bucket).copied() else { continue };
        let cutoff = (observed_at.div_euclid(1000).div_euclid(60) + 1) * 60;
        for bar in &rows {
            prefix.high = prefix.high.max(bar.high);
            prefix.low = prefix.low.min(bar.low);
            if bar.ts >= cutoff {
                prefix.volume += bar.volume;
            }
        }
        prefix.close = rows.last().expect("crossing group is non-empty").close;
        adopted(clocks, bucket, &rows);
    }
    Ok(merged)
}

fn primary_condition(node: &model::RuntimeGraphNode, timeframe: &str) -> bool {
    node.kind == "condition" && model::node_series_ref(node, timeframe)
        == model::RuntimeSeriesRef::new("self", timeframe)
}

pub(super) fn primary_forming_requested(plan: &model::RuntimeGraphPlan, timeframe: &str) -> bool {
    plan.nodes.values().any(|node| primary_condition(node, timeframe)
        && node.data.get("candle_reference").and_then(Value::as_str) == Some("forming"))
}

pub(super) fn require_primary_forming(requested: bool, candles: &[Candle], closed: usize) -> Result<(), String> {
    if requested && candles.len() == closed { Err("필요한 기본 형성 봉이 없습니다".into()) } else { Ok(()) }
}

/// Explicit forming rows stay visible to forming conditions. All other primary
/// conditions keep the cursor they would have on just the actual closed prefix.
pub(crate) fn align_primary_condition_cursors(
    plan: &mut model::RuntimeGraphPlan, timeframe: &str, candles: &[Candle], closed: usize,
) {
    if candles.len() == closed { return; }
    for node in plan.nodes.values_mut().filter(|node| primary_condition(node, timeframe)) {
        if node.data.get("candle_reference").and_then(Value::as_str) == Some("forming") { continue; }
        let offset = crate::graph_runtime::interpreter::condition_cursor_index(&node.data, &candles[..closed])
            .map_or(candles.len(), |i| candles.len() - 1 - i);
        node.data.insert("candle_reference".into(), Value::String("closed_offset".into()));
        node.data.insert("candle_offset_bars".into(), serde_json::json!(offset));
    }
}

/// Quote-appended daily bars use the same end time as fetched history.
fn closed_daily_prefix_len(
    session: &str,
    now: chrono::DateTime<Utc>,
    candles: &[Candle],
    clocks: Option<&RowClocks>,
    timing: crate::history_cache::UsDailySignalTiming,
) -> Result<usize, String> {
    let market = if series::freshness::session_venue(session)? == "us" { "us" } else { "kr" };
    let key = Key { market: market.into(), axis: session.into(), symbol: String::new(),
        adjusted: true, timeframe: "D".into(), session: session.into() };
    closed_prefix_len_with_timing(&key, candles, clocks, now, timing)
}

/// Legacy unit entry point: no receipt clocks. Live/evaluation paths must call
/// [`closed_prefix_len_with_timing`] with the actual `RowClocks`.
#[allow(dead_code)] // legacy unit entry point; live paths pass RowClocks
pub(super) fn closed_prefix_len(
    key: &Key, candles: &[Candle], now: chrono::DateTime<Utc>,
) -> Result<usize, String> {
    closed_prefix_len_with_timing(
        key,
        candles,
        None,
        now,
        crate::history_cache::UsDailySignalTiming::AfterSettlement,
    )
}

pub(crate) fn closed_prefix_len_with_timing(
    key: &Key,
    candles: &[Candle],
    clocks: Option<&RowClocks>,
    now: chrono::DateTime<Utc>,
    timing: crate::history_cache::UsDailySignalTiming,
) -> Result<usize, String> {
    let requires_receipt = crate::history_cache::requires_settlement_receipt(key, timing);
    let us_after_settlement = timing == crate::history_cache::UsDailySignalTiming::AfterSettlement
        && key.market == "us"
        && !key.index()
        && matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y");
    for (i, bar) in candles.iter().enumerate() {
        let (_, end) = crate::history_cache::bar_timing_for_us_daily_signal(key, bar.ts, timing)
            .map_err(|e| e.to_string())?;
        if end > now.timestamp() {
            return Ok(i);
        }
        if requires_receipt {
            match clocks {
                Some(clocks)
                    if clocks
                        .get(&bar.ts)
                        .is_none_or(|observed| *observed < end.saturating_mul(1000)) =>
                {
                    return Ok(i);
                }
                Some(_) => {}
                // KR keeps its legacy timing-only unit contract when clocks are
                // not supplied; US `after_settlement` is fail-closed without them.
                None if us_after_settlement => return Ok(i),
                None => {}
            }
        }
    }
    Ok(candles.len())
}

/// Market (KR KST day vs US ET trading date) of a symbol, by the same code rule as
/// `order_coordinate` / `benchmark_market_for_symbol`. It reads no master file; the real
/// `"self"` bar lookup (`coordinate`) keeps its own fail-closed exchange validation.
pub(crate) fn eval_market_for_symbol(
    symbol: &str,
) -> Result<crate::indicator_context::EvalMarket, String> {
    let code = symbol.trim().to_ascii_uppercase();
    let domestic = code.strip_prefix('A').unwrap_or(&code);
    if crate::domestic_stock_code::is_short_code(domestic) {
        return Ok(crate::indicator_context::EvalMarket::new(false));
    }
    if !code.is_empty()
        && code
            .bytes()
            .all(|byte| byte.is_ascii_alphanumeric() || matches!(byte, b'.' | b'-' | b'/' | b'_'))
    {
        return Ok(crate::indicator_context::EvalMarket::new(true));
    }
    Err(format!("{symbol}의 시장을 판별할 수 없습니다"))
}

/// KR-only gate for the investor-flow indicators (foreign/institution/retail net buy).
/// The only investor-flow source is KIS KR `FHPTJ04160001`; a US symbol is refused,
/// never answered with zeros.
pub(crate) fn validate_investor_flow_market(is_us: bool) -> Result<(), String> {
    if is_us {
        return Err("INVESTOR_FLOW_MARKET_UNSUPPORTED: 투자자 수급 지표(외국인·기관·개인 순매수)는 국내(KR) 시장 전용입니다. 미국(US) 시장은 투자자별 수급 원천을 제공하지 않습니다.".into());
    }
    Ok(())
}

/// Newest `YYYYMMDD` the investor-flow rows must reach for the last confirmed
/// candle (KST). Daily bars need the candle's own day `D`. Intraday bars need `D`
/// only once KIS's day figure is final (now on a later day, or `>= 15:40` KST);
/// before that the indicator reads `< D`, so the previous confirmed trading day
/// (`prior_candle_day`, else the previous weekday) is required. Pure.
pub(crate) fn required_investor_flow_date(
    last_candle_ts: i64,
    prior_candle_day: Option<&str>,
    intraday: bool,
    now_ts: i64,
) -> Option<String> {
    use chrono::{Datelike, Timelike};
    let kst = |ts: i64| {
        chrono::DateTime::from_timestamp(ts, 0).map(|utc| utc.with_timezone(&chrono_tz::Asia::Seoul))
    };
    let last = kst(last_candle_ts)?;
    let day = last.format("%Y%m%d").to_string();
    if !intraday {
        return Some(day);
    }
    let now = kst(now_ts)?;
    let now_day = now.format("%Y%m%d").to_string();
    if now_day > day || now.hour() * 100 + now.minute() >= 1540 {
        return Some(day);
    }
    if let Some(prior) = prior_candle_day.filter(|prior| *prior < day.as_str()) {
        return Some(prior.to_string());
    }
    let mut date = last.date_naive();
    loop {
        date = date.pred_opt()?;
        if !matches!(date.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun) {
            return Some(date.format("%Y%m%d").to_string());
        }
    }
}

/// Rejects empty or stale KIS investor-flow rows (`rows` ascending by date).
pub(crate) fn validate_investor_flow_freshness(
    symbol: &str,
    rows: &[model::RuntimeInvestorFlowRow],
    required_date: &str,
) -> Result<(), String> {
    let Some(latest) = rows.last().map(|row| row.date.as_str()) else {
        return Err(format!("INVESTOR_FLOW_UNAVAILABLE: {symbol}의 KIS 일별 투자자 수급(FHPTJ04160001) 데이터를 확보하지 못했습니다."));
    };
    if latest < required_date {
        return Err(format!("INVESTOR_FLOW_STALE: {symbol}의 투자자 수급 데이터가 최신 기준일({required_date}) 대비 낡았습니다(확보 최신일: {latest})."));
    }
    Ok(())
}

pub(crate) async fn context(
    state: &EngineState,
    request: series::RuntimeSeriesContextRequest<'_>,
    deadline: Option<tokio::time::Instant>,
    mut inputs: Option<&mut Inputs>,
) -> Result<RuntimeSeriesContext, String> {
    let series::RuntimeSeriesContextRequest {
        plan,
        symbol,
        base_timeframe,
        base_candles,
        market_session,
        feed_batch,
        now,
        us_daily_signal_timing,
        base_clocks,
    } = request;
    let session = market_session.ok_or("시장 세션 확인 안 됨")?;
    let readiness = inputs.as_ref().and_then(|inputs| inputs.minute_readiness());
    let base = normalize_signal_timeframe(base_timeframe);
    // The market decides the trading-day boundary of minute `obv`/divergence/
    // `higher_tf_*` (KST calendar day vs ET trading date); the order session does not.
    let eval_market = eval_market_for_symbol(symbol)?;
    let uses_investor_flow = model::plan_uses_investor_flow(plan);
    if uses_investor_flow {
        validate_investor_flow_market(eval_market.is_us())?;
    }
    let mut context = RuntimeSeriesContext {
        base_timeframe: base.clone(),
        series: HashMap::new(),
        benchmarks: HashMap::new(),
        benchmark_errors: HashMap::new(),
        market: Some(eval_market),
        investor_flow: None,
    };
    let base_count = if plan.nodes.values().any(|node| model::is_daily_moving_average_node(node, &base)
        && model::node_series_ref(node, &base) == model::RuntimeSeriesRef::new("self", &base)) {
        closed_daily_prefix_len(session, now, base_candles, base_clocks, us_daily_signal_timing)?
    } else { base_candles.len() };
    let mut available_bars = HashMap::from([
        (model::RuntimeSeriesRef::new("self", &base), base_count),
    ]);
    graph_input_health(
        plan,
        &base,
        &model::RuntimeSeriesRef::new("self", &base),
        base_candles,
        &base_candles[..base_count],
    )?;
    let visibility = model::collect_series_visibility(plan, &base)?;
    for series_ref in model::collect_indicator_series_refs(plan, &base) {
        if series_ref.target == "self" && series_ref.timeframe == base {
            continue;
        }
        let response = fetch_for_minute_input(
            state,
            symbol,
            &series_ref.target,
            &series_ref.timeframe,
            session,
            now,
            MinuteInput { minimum_bars: graph_minimum_line(plan, &base, &series_ref.target, &series_ref.timeframe, minute_line_for_session(session))?, deadline, readiness },
        )
        .await?;
        entry_health(&response)?;
        let forming = visibility.get(&series_ref) == Some(&model::SeriesVisibility::Forming);
        let closed_state_count = response.bars.iter().filter(|b| b.state == PeriodState::Closed
            && base_candles.last().is_some_and(|base| b.candle.ts <= base.ts)).count();
        let (mut candles, mut clocks) = observed_history_rows(response.bars, forming);
        let series_key = coordinate(
            &state.data_root,
            symbol,
            &series_ref.target,
            &series_ref.timeframe,
            session,
        )?;
        let daily_series = matches!(
            normalize_signal_timeframe(&series_ref.timeframe).as_str(),
            "1d" | "1w" | "1mo" | "1y"
        );
        // US 일봉 보조 계열의 확정 수는 저장 16:00이 아니라 신호 시점 계약
        // (`next_weekday 09:30 ET` + 실제 수신)으로 다시 센다. 확정 경계를
        // 넘지 않은 부분 거래량 봉은 `!forming` 계열에서 즉시 절단해
        // context.series·inputs 어디에도 들어가지 않게 한다.
        let raw_closed = if daily_series {
            let count = closed_prefix_len_with_timing(
                &series_key,
                &candles,
                Some(&clocks),
                now,
                us_daily_signal_timing,
            )?;
            if !forming {
                candles.truncate(count);
                let kept: std::collections::BTreeSet<i64> =
                    candles.iter().map(|candle| candle.ts).collect();
                clocks.retain(|ts, _| kept.contains(ts));
            }
            count
        } else {
            closed_state_count
        };
        let closed_count = candles
            .iter()
            .take(raw_closed)
            .filter(|candle| base_candles.last().is_some_and(|base| candle.ts <= base.ts))
            .count();
        let required = if daily_series {
            closed_count
                .checked_sub(1)
                .and_then(|index| candles.get(index))
                .map(|candle| candle.ts)
                .ok_or_else(|| "필요한 확정 봉이 아직 없습니다".to_string())?
        } else {
            closed_count
                .checked_sub(1)
                .and_then(|index| candles.get(index))
                .map(|candle| candle.ts)
                .or(response.last_required_closed_ts)
                .ok_or("필요한 확정 봉이 아직 없습니다")?
        };
        available_bars.insert(series_ref.clone(), closed_count);
        if series_ref.target == "self" && minute_ncnt(&series_ref.timeframe).is_some() {
            let feed = feed_batch
                .and_then(|batch| batch.get(symbol))
                .cloned()
                .ok_or("현재 봉 시세 확인 안 됨")??;
            let raw = feed.clone().into_checked_bars()?;
            let date = series::freshness::trading_date(session, now, true)?;
            let checked = series::validate_auxiliary_feed_minutes(
                symbol,
                session,
                date,
                &raw,
                &series_ref.timeframe,
                now.timestamp(),
            )?;
            candles = merge_observed_minutes(candles, &mut clocks, &checked,
                &series_ref.timeframe, &feed, session, now.timestamp())?;
            if !forming {
                candles = series::retain_settled_auxiliary_minutes(
                    candles,
                    &series_ref.timeframe,
                    now.timestamp(),
                )?;
            }

        }
        series::freshness::check(&candles, &Ok(required))?;
        if forming
            && inputs.is_some()
            && closed_prefix_len_with_timing(
                &series_key,
                &candles,
                Some(&clocks),
                now,
                us_daily_signal_timing,
            )? == candles.len()
        {
            return Err("필요한 보조 형성 봉이 없습니다".into());
        }
        let eligible = if series_ref.timeframe == "1d" { &candles[..closed_count] } else { &candles };
        graph_input_health(plan, &base, &series_ref, base_candles, eligible)?;
        if let Some(inputs) = inputs.as_deref_mut() {
            inputs.add_series(&series_ref.target, &series_ref.timeframe, &candles, clocks);
            if readiness.is_some() && series_ref.target == "self" && minute_ncnt(&series_ref.timeframe).is_some() {
                inputs.check(&state.data_root, symbol, session, now)?;
            }
        }
        context.series.insert(series_ref, candles);
    }
    if uses_investor_flow {
        let code = symbol.trim().to_ascii_uppercase();
        let code = code.strip_prefix('A').unwrap_or(&code);
        let to = chrono::DateTime::from_timestamp(now.timestamp(), 0)
            .map(|utc| utc.with_timezone(&chrono_tz::Asia::Seoul))
            .ok_or("INVESTOR_FLOW_UNAVAILABLE: 현재 시각을 확인할 수 없습니다.")?;
        let from = to - chrono::Duration::days(400);
        let rows = crate::ls_api::load_watch_bot_investor_flow(
            state,
            code,
            "U",
            &from.format("%Y%m%d").to_string(),
            &to.format("%Y%m%d").to_string(),
        )
        .await?;
        let confirmed = &base_candles[..base_count];
        let kst_day = |ts: i64| {
            chrono::DateTime::from_timestamp(ts, 0)
                .map(|utc| utc.with_timezone(&chrono_tz::Asia::Seoul).format("%Y%m%d").to_string())
        };
        let last_ts = confirmed.last().map(|candle| candle.ts).ok_or("INVESTOR_FLOW_UNAVAILABLE: 확정 봉이 없어 수급 기준일을 정할 수 없습니다.")?;
        let last_day = kst_day(last_ts).unwrap_or_default();
        let prior_day = confirmed.iter().rev().filter_map(|c| kst_day(c.ts)).find(|d| *d < last_day);
        let required = required_investor_flow_date(last_ts, prior_day.as_deref(), minute_ncnt(&base).is_some(), now.timestamp())
            .ok_or("INVESTOR_FLOW_UNAVAILABLE: 수급 기준일을 계산할 수 없습니다.")?;
        validate_investor_flow_freshness(symbol, &rows, &required)?;
        context.investor_flow = Some(rows);
    }
    model::validate_daily_moving_average_periods_with_bars(plan, &base, &available_bars)?;
    for request in model::collect_runtime_benchmark_requests(plan, &base) {
        let result = async {
            let market = series::benchmark_market_for_symbol(&state.data_root, symbol)?;
            series::validate_benchmark_session(market, &request.timeframe, Some(session))?;
            let resolved = model::resolve_runtime_benchmark_target(&request.requested_target, market)?;
            let rows = healthy_closed_rows(state, symbol, &resolved, &request.timeframe, session, now, request.minimum_bars, deadline).await?;
            let (candles, clocks) = observed_history_rows(rows, false);
            let source_ref = plan.nodes.get(&request.node_id).map(|n| model::node_series_ref(n, &base)).unwrap_or_else(|| model::RuntimeSeriesRef::new("self", &base));
            let source = context.series.get(&source_ref).map(Vec::as_slice).unwrap_or(base_candles);
            let required = model::retain_completed_bars(source.to_vec(), &request.timeframe, now.timestamp()).last().map(|c| c.ts);
            if required.is_some_and(|ts| !candles.iter().any(|c| c.ts == ts)) {
                return Err("벤치마크의 최근 봉이 종목 봉 시각과 맞지 않습니다".into());
            }
            let intersections = model::valid_benchmark_intersection_count(source, &candles);
            if intersections < request.minimum_bars {
                return Err(format!("벤치마크 봉 부족(종목과 시각이 맞는 봉 {intersections}/{}개)", request.minimum_bars));
            }
            Ok((RuntimeBenchmarkSeries { requested_target: request.requested_target.clone(), resolved_target: resolved, timeframe: request.timeframe.clone(), candles }, clocks))
        }.await;
        match result {
            Ok((series, clocks)) => {
                if let Some(inputs) = inputs.as_deref_mut() {
                    inputs.add_series(&series.resolved_target, &series.timeframe, &series.candles, clocks);
                }
                context.benchmarks.insert(request.node_id, series);
            }
            Err(error) => {
                context.benchmark_errors.insert(request.node_id, error);
            }
        }
    }
    Ok(context)
}

#[cfg(test)]
#[path = "history_tests.rs"]
mod tests;

#[cfg(test)]
#[path = "investor_flow_tests.rs"]
mod investor_flow_tests;

#[cfg(test)]
#[path = "w125_p2_tests.rs"]
mod w125_p2_tests;

#[cfg(test)]
#[path = "w125_p3_tests.rs"]
mod w125_p3_tests;

#[cfg(test)]
mod wb_base_tests {
    use super::*;

    #[test]
    fn eval_market_for_symbol_splits_kr_us_and_rejects_unknown() {
        use crate::indicator_context::EvalMarket;
        for kr in ["005930", "A005930", " a005930 ", "0030R0"] {
            assert_eq!(eval_market_for_symbol(kr).unwrap(), EvalMarket::new(false), "{kr}");
        }
        for us in ["AAPL", "BRK.B", "brk-b"] {
            assert_eq!(eval_market_for_symbol(us).unwrap(), EvalMarket::new(true), "{us}");
        }
        for bad in ["", "  ", "AA PL", "삼성전자"] {
            assert!(eval_market_for_symbol(bad).is_err(), "{bad:?}");
        }
    }

    #[test]
    fn wb_base_preserves_closed_native_values_and_receipts() {
        let instant = |s: &str| s.parse::<chrono::DateTime<chrono::Utc>>().unwrap();
        let closed_ts = instant("2026-01-15T13:00:00Z").timestamp(); // 08:00 EST
        let forming_ts = closed_ts + 120 * 60;
        let stored_at = instant("2026-01-15T15:00:01Z").timestamp_millis();
        let feed_at = instant("2026-01-15T15:01:01Z");
        let closed = Candle::new(closed_ts, 147., 154., 145., 150., 500.);
        let minutes = vec![
            Candle::new(closed_ts + 60 * 60, 149., 150., 148., 149., 10.),
            Candle::new(forming_ts, 148., 150., 147., 149., 10.),
            Candle::new(forming_ts + 60, 149., 152., 148., 151., 12.),
        ];
        let feed = series::CheckedCandleBatchSeries {
            bars: minutes.clone(),
            source: None,
            session: Some("regular".into()),
            capture_coverage: None,
            finality: None,
            observed_at: None,
            newest_ts: None,
            writer_failure_windows: vec![],
            writer_receipts: minutes.iter().map(|bar| series::WriterReceiptBarState {
                ts: bar.ts,
                owner_id: None,
                flush_seq: None,
                origin: None,
                sink: crate::n16_writer_receipt_adapter::EvidenceSink {
                    provider: "fixture".into(),
                    market: "us".into(),
                    listing_exchange: "NAS".into(),
                    symbol: "AAPL".into(),
                    feed_axis: "regular".into(),
                    tr: String::new(),
                    channel: "trade".into(),
                },
                state: None,
                source: None,
                session: Some("regular".into()),
                capture_coverage: None,
                finality: None,
                observed_at: Some(feed_at.to_rfc3339()),
                collection_generation: None,
            }).collect(),
        };
        let mut clocks = [(closed_ts, stored_at)].into();
        let first = merge_observed_minutes(vec![closed], &mut clocks, &minutes, "120m",
            &feed, "regular", feed_at.timestamp()).unwrap();
        assert_eq!(first, vec![closed, Candle::new(forming_ts, 148., 152., 147., 151., 22.)]);
        assert_eq!(clocks, [(closed_ts, stored_at), (forming_ts, feed_at.timestamp_millis())].into());

        let next_close = forming_ts + 120 * 60;
        let confirmed = Candle::new(forming_ts, 150., 155., 145., 153., 900.);
        let confirmed_at = (next_close + 1) * 1000;
        let mut clocks = [(closed_ts, stored_at), (forming_ts, confirmed_at)].into();
        let settled = merge_observed_minutes(vec![closed, confirmed], &mut clocks, &minutes,
            "120m", &feed, "regular", next_close + 1).unwrap();
        assert_eq!(settled, vec![closed, confirmed]);
        assert_eq!(clocks, [(closed_ts, stored_at), (forming_ts, confirmed_at)].into());

        let mut clocks = [(closed_ts, stored_at)].into();
        let pending = merge_observed_minutes(vec![closed], &mut clocks, &minutes, "120m",
            &feed, "regular", next_close).unwrap();
        assert_eq!(pending, vec![closed]);
        assert_eq!(clocks, [(closed_ts, stored_at)].into());
    }
}

#[cfg(test)]
mod coordinate_split_tests {
    use super::*;

    fn us_catalog_root(name: &str) -> crate::test_temp::TestTempDir {
        let dir = crate::test_temp::TestTempDir::new(name);
        let master = crate::us_master::catalog_path(dir.path().to_str().unwrap());
        std::fs::create_dir_all(master.parent().unwrap()).unwrap();
        std::fs::write(
            master,
            serde_json::to_vec(&serde_json::json!({
                "synced_at":"2026-12-01T00:00:00Z", "sources":[],
                "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
                "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
                    "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
                    "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
                    "exchcd":"82","eligible":true}]
            })).unwrap(),
        ).unwrap();
        dir
    }

    fn assert_all_equal(root: &str, symbol: &str, target: &str, timeframe: &str, session: &str) {
        let order = order_coordinate(root, symbol, target, timeframe, session).unwrap();
        let input = input_coordinate(root, symbol, target, timeframe, session).unwrap();
        let live = coordinate(root, symbol, target, timeframe, session).unwrap();
        assert_eq!(input, order, "{symbol} {target} {timeframe} {session}");
        assert_eq!(live, order, "{symbol} {target} {timeframe} {session}");
    }

    #[test]
    fn input_coordinate_equals_order_and_live_coordinate_outside_us_stock_minutes() {
        let dir = us_catalog_root("w125-coords-same");
        let root = dir.path().to_str().unwrap();
        for session in ["J", "NX", "UN"] {
            for timeframe in ["1m", "5m", "1d"] {
                assert_all_equal(root, "005930", "self", timeframe, session);
            }
        }
        for timeframe in ["5m", "1d"] {
            assert_all_equal(root, "005930", "kospi", timeframe, "J");
        }
        for timeframe in ["1d", "1w", "1mo", "1y"] {
            for session in ["premarket", "regular", "after", "daytime"] {
                assert_all_equal(root, "AAPL", "self", timeframe, session);
            }
        }
        for target in ["spx", "comp", "dji"] {
            assert_all_equal(root, "AAPL", target, "5m", "regular");
            for session in ["premarket", "regular", "after", "daytime"] {
                assert_all_equal(root, "AAPL", target, "1d", session);
            }
            for session in ["premarket", "after", "daytime"] {
                assert!(order_coordinate(root, "AAPL", target, "5m", session).is_err());
                assert!(input_coordinate(root, "AAPL", target, "5m", session).is_err());
                assert!(coordinate(root, "AAPL", target, "5m", session).is_err());
            }
        }
    }

    #[test]
    fn us_stock_minutes_read_the_chronological_line_but_keep_the_selected_order_session() {
        let dir = us_catalog_root("w125-coords-us-minute");
        let root = dir.path().to_str().unwrap();
        for timeframe in ["1m", "5m", "15m", "60m", "120m", "240m"] {
            for session in ["premarket", "regular", "after", "daytime"] {
                let order = order_coordinate(root, "AAPL", "self", timeframe, session).unwrap();
                let input = input_coordinate(root, "AAPL", "self", timeframe, session).unwrap();
                let live = coordinate(root, "AAPL", "self", timeframe, session).unwrap();
                assert_eq!(order.session, session, "{timeframe} {session}");
                // The live history coordinate is the indicator-input line (WTS #125 B2).
                assert_eq!(live, input, "{timeframe} {session}");
                // D528: only the `daytime` selection reads the weekly-daytime-inclusive line.
                let daytime = session == "daytime";
                assert_eq!(input.session, if daytime { "all_with_daytime" } else { "all" }, "{timeframe} {session}");
                assert_eq!(input.all_sessions(), !daytime, "{timeframe} {session}");
                assert_eq!(input.all_sessions_with_daytime(), daytime, "{timeframe} {session}");
                assert!(input.chronological_us_minutes(), "{timeframe} {session}");
                assert!(!order.chronological_us_minutes(), "{timeframe} {session}");
                assert_eq!(Key { session: session.into(), ..input }, order, "{timeframe} {session}");
            }
        }
    }
}
