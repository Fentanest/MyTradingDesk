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
    {
        return Err(format!(
            "history_cache {:?}: {}",
            response.health,
            response.reason.as_deref().unwrap_or("entry blocked")
        ));
    }
    Ok(())
}

pub(super) fn coordinate(
    root: &str,
    symbol: &str,
    target: &str,
    timeframe: &str,
    session: &str,
) -> Result<Key, String> {
    let target = model::normalize_series_target(target);
    let (market, axis, symbol, selected) = match target.as_str() {
        "kospi" => ("kr", "J".into(), "0001".into(), "J"),
        "kosdaq" => ("kr", "J".into(), "1001".into(), "J"),
        "kospi200" => ("kr", "J".into(), "2001".into(), "J"),
        "spx" | "comp" | "dji" => (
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
            if matches!(session, "daytime" | "premarket" | "regular" | "after") {
                session
            } else {
                "regular"
            },
        ),
        "self" => {
            let code = symbol.trim().to_ascii_uppercase();
            let domestic = code.trim_start_matches('A');
            if domestic.len() == 6 && domestic.bytes().all(|b| b.is_ascii_digit()) {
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
                    .ok_or_else(|| format!("history_cache: {code} exchange unavailable"))?;
                ("us", exchange, code, session)
            }
        }
        _ => return Err(format!("history_cache: unsupported series target {target}")),
    };
    let normalized = normalize_signal_timeframe(timeframe);
    let timeframe = match normalized.as_str() {
        "1d" => "D",
        "1w" => "W",
        "1mo" => "M",
        "1y" => "Y",
        other => other,
    }
    .to_string();
    Ok(Key {
        market: market.into(),
        axis,
        symbol,
        adjusted: target != "self" || minute_ncnt(&timeframe).is_none(),
        timeframe,
        session: selected.into(),
    })
}

/// Preview-only settlement axes. OHLCV and original calculation labels stay intact.
/// Both the base decision and every auxiliary read use the history-cache authority.
pub(crate) fn preview_visibility(
    root: &str,
    symbol: &str,
    session: &str,
    now: chrono::DateTime<Utc>,
    plan: &model::RuntimeGraphPlan,
    candles: &[Candle],
    context: &RuntimeSeriesContext,
) -> Result<(Vec<Candle>, RuntimeSeriesContext), String> {
    use crate::candle_expectations::{DateRange, FormingReason, PeriodOutcome, SlotOutcome};
    let mut visible = context.clone();
    let mut decisions = candles.to_vec();
    if context.series.is_empty() && context.benchmarks.is_empty() {
        return Ok((decisions, visible));
    }
    // Keep the public warning short; retain the authority's reason in tracing.
    let unavailable = |message: &str, cause: &dyn std::fmt::Debug| {
        tracing::warn!(reason = ?cause, "preview visibility: {message}");
        message.to_string()
    };
    let engine = crate::history_cache::expectation_engine(root)
        .map_err(|error| unavailable("봉 확정 달력 미확인", &error))?;
    let shift = |target: &str, timeframe: &str, rows: &mut Vec<Candle>| -> Result<(), String> {
        if rows.is_empty() { return Ok(()); }
        // Preserve the separate U35 year authority, already used by history_cache.
        if timeframe == "1y" && matches!(target, "spx" | "comp" | "dji") {
            for row in rows { row.ts = crate::history_cache::index_year_visible_at(row.ts); }
            return Ok(());
        }
        let key = coordinate(root, symbol, target, timeframe, session)
            .map_err(|error| unavailable("봉 시장 미확인", &error))?;
        let date = |ts| chrono::DateTime::from_timestamp(ts, 0)
            .ok_or_else(|| unavailable("봉 시각 미확인", &ts));
        let mut settlements = std::collections::BTreeMap::new();
        if minute_ncnt(timeframe).is_some() {
            let dates = rows.iter().map(|row| {
                series::freshness::trading_date(&key.session, date(row.ts)?, true)
                    .map_err(|error| unavailable("봉 거래일 미확인", &error))
            }).collect::<Result<std::collections::BTreeSet<_>, String>>()?;
            for day in dates {
                let outcome = engine.expected_slots(&key.session, day, timeframe)
                    .map_err(|error| unavailable("봉 확정 달력 미확인", &error))?;
                let slots = match outcome {
                    SlotOutcome::Available { slots, .. } => slots,
                    // Log the reason only; the calendar proof can be very long.
                    SlotOutcome::Unavailable { reason, .. } => return Err(unavailable("봉 확정 달력 미확인", &reason)),
                    SlotOutcome::KnownClosed { .. } => return Err(unavailable("봉 확정 달력 미확인", &"known_closed")),
                };
                settlements.extend(slots.into_iter().map(|slot| (slot.ts, slot.settled_at)));
            }
        } else {
            let venue = series::freshness::session_venue(&key.session)
                .map_err(|error| unavailable("봉 시장 미확인", &error))?;
            let outcome = engine.expected_periods(
                &key.session, if venue == "us" { "regular" } else { venue }, &key.timeframe,
                DateRange { start: date(rows[0].ts)?.date_naive(),
                    end: date(rows.last().unwrap().ts)?.date_naive(), as_of: now },
            ).map_err(|error| unavailable("봉 확정 달력 미확인", &error))?;
            let periods = match outcome {
                PeriodOutcome::Available { periods, .. } => periods,
                PeriodOutcome::Unavailable { reason, .. } => return Err(unavailable("봉 확정 달력 미확인", &reason)),
                PeriodOutcome::KnownClosed { .. } => return Err(unavailable("봉 확정 달력 미확인", &"known_closed")),
            };
            for period in periods {
                let at = match period.forming_reason {
                    Some(ref reason @ FormingReason::RemainingDatesUnverified { .. }) =>
                        return Err(unavailable("봉 확정 달력 미확인", reason)),
                    Some(FormingReason::NotYetEnded) => i64::MAX,
                    _ => period.settlement_at,
                };
                settlements.insert(period.physical_ts, at);
            }
        }
        for row in rows {
            row.ts = *settlements.get(&row.ts).ok_or_else(|| unavailable("봉 확정 시각 미확인", &row.ts))?;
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

// F4: only capped minute inputs need convergence guards. Source: indicators.rs
// ema: q=1-2/(n+1), Wilder (rsi/atr/adx): q=1-1/n. After k updates the
// seed residual is q^k, so k=ceil(ln(1e-6)/ln(q)), PLUS the seed window.
// Claude's floors ceil(3.5*(n+1)) / ceil(14*n) are retained. The EMA floor
// alone leaves exp(-7) ~= 9e-4, so use the larger exact residual bound.
// This bounds seed weight, not arbitrary cancellation/zero-relative errors.
fn minute_requirement(name: &str, params: &[f64], minimum: usize) -> Result<usize, String> {
    let requirement = crate::c1_preparation::requirements::native(name, params, 0)
        .map_err(|e| format!("history_requirement:{e:?}"))?;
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
        // OBV has no reset. The reset/confirmation indicators are checked on
        // the actual evaluation input below; their first-finite count is not proof.
        "consecutive_up" | "consecutive_down" | "pivot_high" | "pivot_low" => 0,
        "obv" => return Err(format!("캐시 상한으로 재현 불가: {name}")),
        "ema" | "ema_distance_pct" => ema(p(0)),
        "rsi" | "atr" => wilder(p(0)),
        "adx" => 2 * wilder(p(0)), // two successive Wilder smoothers
        "apo" | "macd" => ema(p(0)).max(ema(p(1))),
        "macd_signal" | "macd_hist" => ema(p(0)).max(ema(p(1))) + ema(p(2)),
        "keltner_upper" | "keltner_lower" => ema(p(0)).max(wilder(p(0))),
        "keltner_middle" => ema(p(0)),
        "atr_trailing_stop" => wilder(p(0)),
        "rsi_regime_bull" | "rsi_regime_bear" => wilder(p(0)) + p(1),
        // A bounded pivot search does not remove the oscillator's seed / float
        // accumulation dependency. higher_tf also groups from the input start.
        // No exact-value guarantee: retain the refusal (including stochastic %D).
        name if name.contains("divergence") || name.starts_with("higher_tf_") => {
            return Err(format!(
                "캐시 상한으로 재현 불가: {name} (동일 값 보장 미확인)"
            ));
        }
        // ma_gap_* uses SMA, despite the general registry's recursive flag.
        "ma_gap_pct" | "ma_gap_change_pct" => 0,
        name if name.starts_with("adaptive_exit_") => ema(p(2)).max(wilder(p(3)) + p(4)),
        name if name.starts_with("supercycle_") => (ema(p(0)) + p(1))
            .max(wilder(p(2)) + p(3))
            .max(wilder(p(5)))
            .max(wilder(p(6))),
        // Remaining stateful indicators have no approved convergence bound.
        // Keep the explicit refusal instead of using first-finite only.
        _ if requirement.recursive => {
            return Err(format!(
                "캐시 상한으로 재현 불가: {name} (수렴 범위 미확인)"
            ))
        }
        _ => 0,
    };
    // Include the existing offsets/lookbacks conservatively as well.
    Ok(minimum.max(extra.saturating_add(minimum)))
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
    let error = || format!("캐시 상한으로 재현 불가: {name} (평가 지점 이전 리셋/확정 피벗 없음)");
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
                let read_offset = closed_offset.saturating_add(usize::from(cross));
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
            )
            .map_err(|e| format!("캐시 상한으로 재현 불가: 평가 offset 미확인: {e}"))?;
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
    let wanted = model::RuntimeSeriesRef::new(target, timeframe);
    let mut minimum = 1;
    for node in plan
        .nodes
        .values()
        .filter(|n| n.kind == "indicator" && model::node_series_ref(n, base) == wanted)
    {
        let mut bars =
            crate::graph_runtime::interpreter::resolved_indicator_requirement_bars(node, plan)?;
        if minute_ncnt(timeframe).is_some() {
            if let Some(resolved) = resolved_node_indicator(node, plan) {
                bars = minute_requirement(&resolved.name, &resolved.params, bars)?;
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
        ResolvedJobRuntime::Graph(plan) => graph_minimum(
            plan,
            &config.signal_timeframe,
            "self",
            &config.signal_timeframe,
        )?,
        ResolvedJobRuntime::Legacy {
            entry,
            trading,
            exit, ..
        } => legacy_minimum(
            [entry.as_ref(), trading.as_ref(), exit.as_ref()],
            &config.signal_timeframe,
        )?,
    };
    if config.risk_policy.max_pair_correlation.is_some() {
        minimum =
            minimum.max(config.risk_policy.correlation_lookback_bars.unwrap_or(60) as usize + 1);
    }
    if config.risk_policy.volatility_target_annual_pct.is_some() {
        minimum =
            minimum.max(config.risk_policy.volatility_lookback_bars.unwrap_or(20) as usize + 1);
    }
    Ok(minimum)
}

/// The same warmup/convergence contract for watch-bot and execute conditions.
pub(crate) fn legacy_minimum<'a>(
    conditions: impl IntoIterator<Item = Option<&'a crate::dsl::Condition>>,
    timeframe: &str,
) -> Result<usize, String> {
    let mut minimum = 1;
    for condition in conditions.into_iter().flatten() {
        for expr in &condition.exprs {
            for operand in [&expr.left, &expr.right] {
                if let crate::dsl::Operand::Indicator { name, params } = operand {
                    let required = crate::c1_preparation::requirements::native(name, params, 1)
                        .map_err(|e| format!("history_requirement:{e:?}"))?;
                    let bars = if minute_ncnt(timeframe).is_some() {
                        minute_requirement(name, params, required.bars as usize)?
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
fn request_start(key: &Key, to: chrono::NaiveDate) -> chrono::NaiveDate {
    let days = match key.timeframe.as_str() {
        "W" => 1500,
        "M" | "Y" => 3650,
        tf if key.market == "kr" && key.symbol.len() == 6 && minute_ncnt(tf).is_some() => {
            (i64::from(minute_ncnt(tf).unwrap()) * 8).clamp(30, 400)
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
    if minute_ncnt(timeframe).is_some() && minimum_bars > crate::history_cache::MAX_BARS {
        return Err(format!(
            "캐시 상한으로 예열 불가: 전략 요구 봉 수가 캐시 상한 초과: {minimum_bars} > {}",
            crate::history_cache::MAX_BARS
        ));
    }
    if deadline.is_some_and(|end| tokio::time::Instant::now() >= end) {
        return Err("history_cycle_budget_exhausted".into());
    }
    let key = coordinate(&state.data_root, symbol, target, timeframe, session)?;
    if target != "self" {
        let market = if key.market == "us" {
            model::RuntimeBenchmarkMarket::Us
        } else {
            model::RuntimeBenchmarkMarket::Kospi
        };
        series::validate_benchmark_session(market, timeframe, Some(session))?;
    }
    let mut to = series::freshness::trading_date(&key.session, now, minute_ncnt(timeframe).is_some())?;
    let from = cursor.and_then(|ts| chrono::DateTime::from_timestamp(ts, 0))
        .map(|at| at.with_timezone(&if key.market == "us" { chrono_tz::America::New_York } else { chrono_tz::Asia::Seoul }).date_naive())
        .map_or_else(|| request_start(&key, to), |date| date.min(request_start(&key, to)));
    if key.consumed_index_year() {
        use chrono::Datelike;
        // U35: the live window requests closed years only. The cache itself
        // rejects an explicit forming-year request with YEAR_NOT_CLOSED.
        let year = now.with_timezone(&chrono_tz::America::New_York).year();
        to = chrono::NaiveDate::from_ymd_opt(year - 1, 12, 31).ok_or("invalid year")?;
    }
    crate::history_cache::fetch_for_watch_bot(
        state,
        &Request {
            key,
            from,
            to,
            as_of: now,
            min_bars: minimum_bars.max(1),
        },
        deadline,
    )
    .await
    .map_err(|e| e.to_string())
}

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
    if target != "self"
        && !matches!(model::normalize_series_target(target).as_str(), "spx" | "comp" | "dji")
        && normalize_signal_timeframe(timeframe) == "1y"
    {
        return Err("연봉 benchmark는 제공하지 않습니다".into());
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
        .map(|b| b.candle)
        .collect())
}

/// The base input was admitted by fetch, but a quote event may append today's
/// forming bar. Reuse the calendar authority for its last date, not a wall-clock
/// or 16-hour approximation. Earlier bars retain their admitted closed status.
fn closed_daily_prefix_len(
    state: &EngineState,
    session: &str,
    now: chrono::DateTime<Utc>,
    candles: &[Candle],
) -> Result<usize, String> {
    use crate::candle_expectations::{DateRange, PeriodOutcome};
    let Some(last) = candles.last() else { return Ok(0) };
    let date = chrono::DateTime::from_timestamp(last.ts, 0)
        .ok_or("확보 봉 수 미확인")?.date_naive();
    let engine = crate::history_cache::expectation_engine(&state.data_root)
        .map_err(|e| e.to_string())?;
    let venue = match series::freshness::session_venue(session)? {
        "us" => "regular",
        venue => venue,
    };
    match engine.expected_periods(session, venue, "D",
        DateRange { start: date, end: date, as_of: now }).map_err(|e| e.to_string())? {
        PeriodOutcome::Available { periods, .. } => {
            let period = periods.iter().find(|p| p.physical_ts == last.ts)
                .ok_or("확보 봉 수 미확인")?;
            Ok(if period.state == PeriodState::Closed { candles.len() } else { candles.len() - 1 })
        }
        _ => Err("확보 봉 수 미확인".into()),
    }
}

pub(crate) async fn context(
    state: &EngineState,
    request: series::RuntimeSeriesContextRequest<'_>,
    deadline: Option<tokio::time::Instant>,
) -> Result<RuntimeSeriesContext, String> {
    let series::RuntimeSeriesContextRequest {
        plan,
        symbol,
        base_timeframe,
        base_candles,
        market_session,
        feed_batch,
        now,
        ..
    } = request;
    let session = market_session.ok_or("history_cache: missing market session")?;
    let base = normalize_signal_timeframe(base_timeframe);
    let mut context = RuntimeSeriesContext {
        base_timeframe: base.clone(),
        series: HashMap::new(),
        benchmarks: HashMap::new(),
        benchmark_errors: HashMap::new(),
    };
    let base_count = if plan.nodes.values().any(|node| model::is_daily_moving_average_node(node, &base)
        && model::node_series_ref(node, &base) == model::RuntimeSeriesRef::new("self", &base)) {
        closed_daily_prefix_len(state, session, now, base_candles)?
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
        let response = fetch(
            state,
            symbol,
            &series_ref.target,
            &series_ref.timeframe,
            session,
            now,
            graph_minimum(plan, &base, &series_ref.target, &series_ref.timeframe)?,
            deadline,
        )
        .await?;
        entry_health(&response)?;
        let required = response
            .last_required_closed_ts
            .ok_or("history_cache: required closed bar unavailable")?;
        // Only closed bars visible to this evaluation may authorize a period.
        let closed_count = response.bars.iter().filter(|b| b.state == PeriodState::Closed
            && base_candles.last().is_some_and(|base| b.candle.ts <= base.ts)).count();
        available_bars.insert(series_ref.clone(), closed_count);
        let forming = visibility.get(&series_ref) == Some(&model::SeriesVisibility::Forming);
        let mut candles: Vec<_> = response
            .bars
            .into_iter()
            .filter(|b| forming || b.state == PeriodState::Closed)
            .map(|b| b.candle)
            .collect();
        if series_ref.target == "self" && minute_ncnt(&series_ref.timeframe).is_some() {
            let feed = feed_batch
                .and_then(|batch| batch.get(symbol))
                .cloned()
                .ok_or("forming_candle_source_error: batch_result_missing")??;
            let raw = feed.clone().into_checked_bars()?;
            let engine = crate::history_cache::expectation_engine(&state.data_root)
                .map_err(|e| e.to_string())?;
            let date = series::freshness::trading_date(session, now, true)?;
            let checked = series::validate_auxiliary_feed_minutes(
                &engine,
                symbol,
                session,
                date,
                &raw,
                &series_ref.timeframe,
                now.timestamp(),
            )?;
            candles = crate::merge_store_and_live_minute(candles, &checked, &series_ref.timeframe);
            if !forming {
                candles = series::retain_settled_auxiliary_minutes(
                    &engine,
                    symbol,
                    session,
                    date,
                    candles,
                    &series_ref.timeframe,
                    now.timestamp(),
                )?;
            }
            if series::entry_receipt_store_failure_for_series(
                plan,
                &base,
                &series_ref,
                base_candles,
                &candles,
                &feed,
            )
            .unwrap_or(false)
            {
                return Err(
                    "forming_candle_source_error: writer_receipt_store_failure_in_required_slots"
                        .into(),
                );
            }
        }
        series::freshness::check(&candles, &Ok(required))?;
        let eligible = if series_ref.timeframe == "1d" { &candles[..closed_count] } else { &candles };
        graph_input_health(plan, &base, &series_ref, base_candles, eligible)?;
        context.series.insert(series_ref, candles);
    }
    model::validate_daily_moving_average_periods_with_bars(plan, &base, &available_bars)?;
    for request in model::collect_runtime_benchmark_requests(plan, &base) {
        let result = async {
            let market = series::benchmark_market_for_symbol(&state.data_root, symbol)?;
            series::validate_benchmark_session(market, &request.timeframe, Some(session))?;
            let resolved = model::resolve_runtime_benchmark_target(&request.requested_target, market)?;
            let candles = healthy_candles(state, symbol, &resolved, &request.timeframe, session, now, request.minimum_bars, deadline).await?;
            let source_ref = plan.nodes.get(&request.node_id).map(|n| model::node_series_ref(n, &base)).unwrap_or_else(|| model::RuntimeSeriesRef::new("self", &base));
            let source = context.series.get(&source_ref).map(Vec::as_slice).unwrap_or(base_candles);
            let required = model::retain_completed_bars(source.to_vec(), &request.timeframe, now.timestamp()).last().map(|c| c.ts);
            if required.is_some_and(|ts| !candles.iter().any(|c| c.ts == ts)) {
                return Err("benchmark latest asset timestamp unavailable".into());
            }
            let intersections = model::valid_benchmark_intersection_count(source, &candles);
            if intersections < request.minimum_bars {
                return Err(format!("{resolved}@{} 유효 timestamp 교집합 종가가 {intersections}/{}개라 준비되지 않았습니다", request.timeframe, request.minimum_bars));
            }
            Ok(RuntimeBenchmarkSeries { requested_target: request.requested_target.clone(), resolved_target: resolved, timeframe: request.timeframe.clone(), candles })
        }.await;
        match result {
            Ok(series) => {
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
