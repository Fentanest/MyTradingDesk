//! Runtime graph interpreter.
//!
//! Runtime evaluation uses the actual received series and its cursor alignment.

use std::borrow::Cow;
use std::collections::{BTreeMap, HashMap, HashSet, VecDeque};

use serde_json::{Map, Value};

use crate::{
    candle::Candle,
    dsl::{self, Operand},
    indicator_map::resolve_indicator,
    indicators,
    strategy::Action,
    watch_bot::WatchBotStockRuntime,
};

use super::{
    explain::{ConditionTrace, ExplainCollector, ExplainIndicatorValue, SignalExplain},
    expression::{eval_to_tri, eval_to_value, ExpressionContext},
    model::{
        node_series_ref, RuntimeGraphNode, RuntimeGraphPlan, RuntimeRiskSettings,
        RuntimeSeriesContext, RuntimeSeriesRef, StopLossBasis,
    },
    state::{
        latest_atr, STATE_ENTRY_ATR, STATE_ENTRY_PRICE, STATE_ENTRY_TP_ATR, STATE_ENTRY_TIME,
        STATE_LAST_EXIT_TIME, STATE_LAST_LOSS_EXIT_TIME, STATE_SCALE_IN_COUNT,
    },
};

mod c1_observation;
mod tail_offsets;
pub(crate) use c1_observation::guard_observation_dependencies;

/// Maximum number of `set_state` convergence passes the interpreter runs within a
/// single `bar_close` cycle before evaluating order actions.
///
/// This is the explicit safety cap required by Phase 1 of the graph runtime plan
/// (`event당 max iteration`). It bounds two things at once:
/// 1. how many times chained `set_state` writes are re-applied until they reach a
///    fixpoint, and
/// 2. how far a `loop` edge can propagate state inside the same bar.
///
/// Order actions (`buy`/`sell`) are evaluated exactly once *after* this loop, and
/// `loop` edges are always dropped from the order-flow traversal, so no value of
/// this cap can ever cause an order to fire more than once per bar. Raising it only
/// allows deeper state dependency chains to settle, never extra trades.
pub(crate) const MAX_GRAPH_STATE_PASSES: usize = 8;

#[derive(Debug, Clone, Default)]
struct NodeEvaluation {
    reached: bool,
    /// Boolean view for edges: `tri_state == Some(true)`.
    predicate: Option<bool>,
    /// Kleene three-valued result of condition/group nodes: `None` = unknown (NaN, missing
    /// history, empty group). `negate` never turns unknown into true.
    tri_state: Option<Option<bool>>,
}

/// How much of a position a buy/sell signal should move. `Full` is the v1
/// all-or-nothing behaviour; `Fraction`/`Quantity` come from `scale_in`/`scale_out`
/// action nodes and are resolved against the episode base quantity by the
/// execution layer (watch-bot decision / backtester portfolio).
#[derive(Debug, Clone, Copy, PartialEq)]
pub enum GraphOrderSize {
    Full,
    /// Ratio of the episode base quantity, e.g. `0.3` = 30%.
    Fraction(f64),
    /// Ratio of the quantity currently held at the decision moment.
    HoldingFraction(f64),
    /// Absolute share count.
    Quantity(u64),
}

impl Default for GraphOrderSize {
    fn default() -> Self {
        GraphOrderSize::Full
    }
}

#[derive(Debug, Clone)]
pub struct RuntimeGraphSignal {
    pub action: Action,
    pub size: GraphOrderSize,
    pub position_adjustment: bool,
    /// The SELL comes from a triggered `risk` node (stop loss, take profit,
    /// trailing stop, break-even, time stop): a protective exit of a held
    /// position, which the "orders only after activation" gate never holds back.
    pub protective_risk_exit: bool,
    pub reason: String,
    pub immediate_state_updates: BTreeMap<String, Value>,
    pub post_fill_state_updates: BTreeMap<String, Value>,
    /// Opt-in decision record (only the explained live evaluation fills it).
    pub explain: Option<SignalExplain>,
}

/// One immutable cause for a graph evaluation. Polling is deliberately not an
/// event kind: callers that have no broker/feed event must use the legacy
/// completed-bar evaluator, which can only open bar/session entrypoints.
#[derive(Debug, Clone, PartialEq)]
pub struct RuntimeGraphEvent {
    pub kind: String,
    pub entrypoint_id: Option<String>,
    pub values: BTreeMap<String, Value>,
}

impl RuntimeGraphEvent {
    #[cfg(test)]
    pub fn new(kind: impl Into<String>) -> Self {
        Self {
            kind: kind.into().trim().to_ascii_lowercase(),
            entrypoint_id: None,
            values: BTreeMap::new(),
        }
    }

    #[cfg(test)]
    pub fn with_value(mut self, key: impl Into<String>, value: Value) -> Self {
        self.values.insert(key.into(), value);
        self
    }
}

/// Read the order-size directive from an action node's data.
/// `size_mode = "fraction"` reads `size_value` as a ratio (0.3 = 30% of the
/// episode base); `size_mode = "quantity"` reads it as an absolute share count.
/// Anything else (including plain `buy`/`sell`) is `Full`.
fn read_order_size(data: &Map<String, Value>, params: &BTreeMap<String, Value>) -> GraphOrderSize {
    let resolved_size = data
        .get("size_value")
        .map(|value| resolve_param_value(value, params))
        .unwrap_or(Value::Null);
    match read_string(data, "size_mode").as_deref() {
        Some("fraction") => value_as_f64(&resolved_size)
            .filter(|value| value.is_finite() && *value > 0.0)
            .map(GraphOrderSize::Fraction)
            .unwrap_or(GraphOrderSize::Full),
        Some("holding_fraction") => value_as_f64(&resolved_size)
            .filter(|value| value.is_finite() && *value > 0.0)
            .map(GraphOrderSize::HoldingFraction)
            .unwrap_or(GraphOrderSize::Full),
        Some("quantity") => value_as_f64(&resolved_size)
            .filter(|value| value.is_finite() && *value >= 1.0)
            .map(|value| GraphOrderSize::Quantity(value as u64))
            .unwrap_or(GraphOrderSize::Full),
        _ => GraphOrderSize::Full,
    }
}

fn read_string(map: &Map<String, Value>, key: &str) -> Option<String> {
    map.get(key)
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(ToOwned::to_owned)
}

fn read_string_list(map: &Map<String, Value>, key: &str) -> Vec<String> {
    match map.get(key) {
        Some(Value::Array(items)) => items
            .iter()
            .filter_map(Value::as_str)
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(ToOwned::to_owned)
            .collect(),
        Some(Value::String(text)) => text
            .split(',')
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(ToOwned::to_owned)
            .collect(),
        _ => Vec::new(),
    }
}

fn latest_candle(candles: &[Candle]) -> Option<&Candle> {
    candles.last()
}

fn price_series(field: &str, candles: &[Candle]) -> Vec<f64> {
    candles
        .iter()
        .map(|candle| match field {
            "close" | "price" => candle.close,
            "open" => candle.open,
            "high" => candle.high,
            "low" => candle.low,
            "volume" => candle.volume,
            "change" => candle.close - candle.open,
            _ => f64::NAN,
        })
        .collect()
}

const BUILTIN_SOURCE_FIELDS: [&str; 8] = ["close", "open", "high", "low", "volume", "hl2", "hlc3", "ohlc4"];
const MAX_SOURCE_CHAIN_DEPTH: usize = 32;

/// One input series from a built-in `source` field.
fn source_field_series(field: &str, candles: &[Candle]) -> Vec<f64> {
    candles
        .iter()
        .map(|c| match field {
            "open" => c.open,
            "high" => c.high,
            "low" => c.low,
            "volume" => c.volume,
            "hl2" => (c.high + c.low) / 2.0,
            "hlc3" => (c.high + c.low + c.close) / 3.0,
            "ohlc4" => (c.open + c.high + c.low + c.close) / 4.0,
            _ => c.close,
        })
        .collect()
}

/// Indicator-on-indicator: a single-series indicator whose `source` is a price field other
/// than `close` or another indicator's alias is computed over that input series. The
/// parent is evaluated on the same `candles` (same target/timeframe as the child), so no
/// alignment is involved. `None` keeps the plain close-line path.
fn chained_source_series(
    plan: &RuntimeGraphPlan,
    params: &BTreeMap<String, Value>,
    mapped: &crate::indicator_map::ResolvedIndicator,
    candles: &[Candle],
    ctx: Option<&crate::indicator_context::IndicatorEvalContext>,
    series_context: Option<&RuntimeSeriesContext>,
    state: Option<&BTreeMap<String, Value>>,
    intraday: bool,
    depth: usize,
) -> Option<Vec<f64>> {
    let name = mapped.name.to_lowercase();
    if !crate::indicators::is_single_series_indicator(&name) {
        return None;
    }
    let raw = params.get("source").and_then(Value::as_str)?.trim();
    let field = raw.to_ascii_lowercase();
    if field.is_empty() || field == "close" {
        return None;
    }
    if BUILTIN_SOURCE_FIELDS.contains(&field.as_str()) {
        return crate::indicators::single_series_on(&name, &mapped.params, &source_field_series(&field, candles));
    }
    if depth >= MAX_SOURCE_CHAIN_DEPTH {
        return Some(vec![f64::NAN; candles.len()]);
    }
    let input = alias_input_series(
        plan, raw, candles, ctx, series_context, state, intraday, depth + 1,
    );
    crate::indicators::single_series_on_chained(&name, &mapped.params, &input)
}

/// The series of the indicator node whose alias is `alias`, computed over `candles`.
#[allow(clippy::too_many_arguments)]
fn alias_input_series(
    plan: &RuntimeGraphPlan,
    alias: &str,
    candles: &[Candle],
    ctx: Option<&crate::indicator_context::IndicatorEvalContext>,
    series_context: Option<&RuntimeSeriesContext>,
    state: Option<&BTreeMap<String, Value>>,
    intraday: bool,
    depth: usize,
) -> Vec<f64> {
    let nan = || vec![f64::NAN; candles.len()];
    let Some(node) = plan
        .nodes
        .values()
        .find(|n| n.kind == "indicator" && read_string(&n.data, "alias").as_deref() == Some(alias))
    else {
        return nan();
    };
    let Some(indicator_id) = read_string(&node.data, "indicator_id") else { return nan() };
    let output = read_string(&node.data, "output").unwrap_or_else(|| "value".to_string());
    if matches!(indicator_id.as_str(), "beta" | "alpha") {
        return nan();
    }
    if indicator_id == "price_source" {
        return price_series(&output, candles);
    }
    let named = node
        .data
        .get("params")
        .and_then(Value::as_object)
        .map(|params| {
            params
                .iter()
                .map(|(name, value)| (name.clone(), resolve_param_value(value, &plan.params)))
                .collect::<BTreeMap<_, _>>()
        })
        .unwrap_or_default();
    if super::model::is_investor_flow_indicator_id(&indicator_id) {
        return investor_flow_series(
            &indicator_id,
            &output,
            &named,
            candles,
            series_context.and_then(|context| context.investor_flow.as_deref()),
            intraday,
        );
    }
    let Some(mapped) = resolve_indicator(&indicator_id, &output, &named) else { return nan() };
    if matches!(mapped.name.as_str(), "open" | "high" | "low" | "close" | "volume" | "change") {
        return price_series(&mapped.name, candles);
    }
    if let Some(series) = chained_source_series(
        plan, &named, &mapped, candles, ctx, series_context, state, intraday, depth,
    ) {
        return series;
    }
    if let Some(series) = state.and_then(|state| {
        opening_range_session_series(&mapped.name, &mapped.params, candles, state)
            .or_else(|| {
                time_window_guard_session_series(
                    &mapped.name, &mapped.params, candles, series_context, state,
                )
            })
    }) {
        return series;
    }
    dsl::resolve_series_with_context(
        &Operand::Indicator { name: mapped.name, params: mapped.params },
        candles,
        ctx,
    )
}

/// Replay prefix stability of a chained indicator also needs every parent to be stable.
fn chain_parents_prefix_stable(plan: &RuntimeGraphPlan, node: &RuntimeGraphNode, depth: usize) -> bool {
    let Some(raw) = node
        .data
        .get("params")
        .and_then(Value::as_object)
        .and_then(|params| params.get("source"))
        .map(|value| resolve_param_value(value, &plan.params))
        .and_then(|value| value.as_str().map(|text| text.trim().to_string()))
    else {
        return true;
    };
    if raw.is_empty() || BUILTIN_SOURCE_FIELDS.contains(&raw.to_ascii_lowercase().as_str()) {
        return true;
    }
    if depth >= MAX_SOURCE_CHAIN_DEPTH {
        return false;
    }
    let Some(parent) = plan
        .nodes
        .values()
        .find(|n| n.kind == "indicator" && read_string(&n.data, "alias").as_deref() == Some(raw.as_str()))
    else {
        return true;
    };
    let id = read_string(&parent.data, "indicator_id").unwrap_or_default();
    let output = read_string(&parent.data, "output").unwrap_or_else(|| "value".to_string());
    let named = parent
        .data
        .get("params")
        .and_then(Value::as_object)
        .map(|params| params.iter().map(|(k, v)| (k.clone(), resolve_param_value(v, &plan.params))).collect::<BTreeMap<_, _>>())
        .unwrap_or_default();
    let name = resolve_indicator(&id, &output, &named).map(|r| r.name).unwrap_or_else(|| id.clone());
    !matches!(id.as_str(), "beta" | "alpha")
        && (id == "price_source" || dsl_indicator_prefix_stable(&name.to_lowercase()))
        && chain_parents_prefix_stable(plan, parent, depth + 1)
}

pub(crate) fn resolve_param_value(value: &Value, params: &BTreeMap<String, Value>) -> Value {
    let Some(raw) = value.as_str() else {
        return value.clone();
    };
    let trimmed = raw.trim();
    if let Some(name) = trimmed.strip_prefix("$params.") {
        return params.get(name).cloned().unwrap_or(Value::Null);
    }
    if let Some(name) = trimmed.strip_prefix('$') {
        return params.get(name).cloned().unwrap_or(Value::Null);
    }
    value.clone()
}

fn value_as_f64(value: &Value) -> Option<f64> {
    match value {
        Value::Number(number) => number.as_f64(),
        Value::String(text) => text.parse::<f64>().ok(),
        Value::Bool(flag) => Some(if *flag { 1.0 } else { 0.0 }),
        _ => None,
    }
}

fn align_series_to_base(
    source_candles: &[Candle],
    source_values: &[f64],
    base_candles: &[Candle],
    index_year_visibility: bool,
) -> Vec<f64> {
    if source_candles.is_empty() || source_values.is_empty() || base_candles.is_empty() {
        return vec![f64::NAN; base_candles.len()];
    }
    let mut aligned = vec![f64::NAN; base_candles.len()];
    let visible_at = |candle: &Candle| {
        if index_year_visibility {
            crate::history_cache::index_year_visible_at(candle.ts)
        } else {
            candle.ts
        }
    };
    let mut source_index = 0usize;
    for (base_index, candle) in base_candles.iter().enumerate() {
        while source_index + 1 < source_candles.len()
            && visible_at(&source_candles[source_index + 1]) <= candle.ts
        {
            source_index += 1;
        }
        if visible_at(&source_candles[source_index]) <= candle.ts {
            aligned[base_index] = source_values.get(source_index).copied().unwrap_or(f64::NAN);
        }
    }
    aligned
}

/// Rolling benchmark statistics on exact timestamp intersections.
///
/// The output follows the asset candle axis.  A value is emitted only at a
/// timestamp present in both series; no last-known benchmark price is carried
/// forward. Invalid/non-positive closes are removed before returns are formed,
/// and `period` counts valid paired returns (therefore needs period+1 valid
/// intersected closes).
pub(crate) fn benchmark_indicator_series(
    asset: &[Candle],
    benchmark: &[Candle],
    period: usize,
    alpha: bool,
) -> Vec<f64> {
    let mut out = vec![f64::NAN; asset.len()];
    if period < 2 || asset.is_empty() || benchmark.is_empty() {
        return out;
    }
    let benchmark_close = benchmark
        .iter()
        .map(|candle| (candle.ts, candle.close))
        .collect::<BTreeMap<_, _>>();
    let mut previous: Option<(f64, f64)> = None;
    let mut returns: VecDeque<(f64, f64)> = VecDeque::with_capacity(period);

    for (index, candle) in asset.iter().enumerate() {
        let Some(benchmark_value) = benchmark_close.get(&candle.ts).copied() else {
            continue;
        };
        if !candle.close.is_finite()
            || !benchmark_value.is_finite()
            || candle.close <= 0.0
            || benchmark_value <= 0.0
        {
            continue;
        }
        if let Some((previous_asset, previous_benchmark)) = previous {
            let asset_return = candle.close / previous_asset - 1.0;
            let benchmark_return = benchmark_value / previous_benchmark - 1.0;
            if asset_return.is_finite() && benchmark_return.is_finite() {
                returns.push_back((asset_return, benchmark_return));
                if returns.len() > period {
                    returns.pop_front();
                }
                if returns.len() == period {
                    let count = period as f64;
                    let mean_asset = returns.iter().map(|pair| pair.0).sum::<f64>() / count;
                    let mean_benchmark = returns.iter().map(|pair| pair.1).sum::<f64>() / count;
                    let covariance = returns
                        .iter()
                        .map(|pair| (pair.0 - mean_asset) * (pair.1 - mean_benchmark))
                        .sum::<f64>()
                        / count;
                    let variance = returns
                        .iter()
                        .map(|pair| (pair.1 - mean_benchmark).powi(2))
                        .sum::<f64>()
                        / count;
                    if variance > f64::EPSILON {
                        let beta = covariance / variance;
                        out[index] = if alpha {
                            100.0 * (mean_asset - beta * mean_benchmark)
                        } else {
                            beta
                        };
                    }
                }
            }
        }
        previous = Some((candle.close, benchmark_value));
    }
    out
}

fn consumed_index_year(target: &str, timeframe: &str) -> bool {
    timeframe == "1y" && matches!(target, "spx" | "comp" | "dji")
}

/// Replay timestamp views: decision cutoff, calculation-source axis, and the
/// condition's output axis (which can be an auxiliary axis for closed_offset).
#[derive(Clone, Copy)]
pub(crate) struct ReplayAlignment<'a> {
    pub context: &'a RuntimeSeriesContext,
    pub base: &'a [Candle],
    pub output: &'a [Candle],
}

/// Per-series context: the market comes from the run (`__n2_*` evaluation state
/// first, else `RuntimeSeriesContext::market`); `is_intraday` comes from the
/// evaluated series' own timeframe, so a daily `obv@1d` inside a minute strategy
/// keeps the daily definition. `None` (market unknown) keeps the daily definition.
fn indicator_eval_context(
    series_context: Option<&RuntimeSeriesContext>,
    state: Option<&BTreeMap<String, Value>>,
    series_timeframe: &str,
) -> Option<crate::indicator_context::IndicatorEvalContext> {
    use crate::indicator_context::{IndicatorEvalContext, MarketTimezone};
    let tz = state
        .and_then(|s| s.get("__n2_session_timezone"))
        .and_then(Value::as_str)
        .and_then(MarketTimezone::from_zone_name)
        .or_else(|| series_context.and_then(|c| c.market.as_ref()).map(|m| m.tz))?;
    Some(IndicatorEvalContext::new(tz, series_timeframe))
}

fn indicator_node_series_for_mode(
    node: &RuntimeGraphNode,
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    replay: bool,
    through: Option<i64>,
    visibility: Option<ReplayAlignment<'_>>,
    state: Option<&BTreeMap<String, Value>>,
    tail_from: usize,
) -> Option<(String, Vec<f64>)> {
    let plan_params = &plan.params;
    let base_timeframe = series_context
        .map(|context| context.base_timeframe.as_str())
        .unwrap_or("1d");
    let alias = read_string(&node.data, "alias")?;
    let indicator_id = read_string(&node.data, "indicator_id")?;
    let output = read_string(&node.data, "output").unwrap_or_else(|| "value".to_string());
    let series_ref = node_series_ref(node, base_timeframe);
    let mut eval_ctx = indicator_eval_context(series_context, state, &series_ref.timeframe);
    if (crate::candlestick::native_warmup(&indicator_id).is_some() || crate::candlestick::warmup(&indicator_id).is_some())
        && (series_ref.target != "self" || series_ref.timeframe != base_timeframe)
        && !series_context.is_some_and(|context| context.series.contains_key(&series_ref)) {
        return Some((alias, vec![f64::NAN; candles.len()]));
    }
    let source_candles = series_context
        .and_then(|context| context.series.get(&series_ref))
        .map(Vec::as_slice)
        .unwrap_or(candles);
    // The tail start indexes the evaluated base candles; any other source or a
    // bounded `through` keeps the full range.
    if let Some(ctx) = eval_ctx.as_mut() {
        if through.is_none() && visibility.is_none() && std::ptr::eq(source_candles, candles) {
            ctx.eval_from = tail_from;
        }
    }
    let alignment_base = visibility.map(|v| v.output).unwrap_or(candles);
    let cutoff = visibility.map(|v| v.base).unwrap_or(candles).last().map(|c| c.ts).unwrap_or(i64::MIN);
    let visible_source = visibility.and_then(|v| v.context.series.get(&series_ref));
    let source_candles = if let Some(axis) = visible_source {
        &source_candles[..axis.partition_point(|c| c.ts <= cutoff)]
    } else { source_candles };
    // Scoped live conditions use only source values visible at this evaluation.
    let source_candles = match through {
        Some(end) => &source_candles[..source_candles.partition_point(|c| c.ts <= end)],
        None => source_candles,
    };
    let year_source = replay && visibility.is_none() && consumed_index_year(&series_ref.target, &series_ref.timeframe);
    let closed_prefix = |rows: &[Candle]| {
        rows.partition_point(|c| crate::history_cache::index_year_visible_at(c.ts) <= cutoff)
    };
    let source_candles = if year_source {
        &source_candles[..closed_prefix(source_candles)]
    } else {
        source_candles
    };
    let params = node
        .data
        .get("params")
        .and_then(Value::as_object)
        .cloned()
        .unwrap_or_default();
    let named_params = params
        .iter()
        .map(|(name, value)| (name.clone(), resolve_param_value(value, plan_params)))
        .collect::<BTreeMap<_, _>>();
    let mapped = resolve_indicator(&indicator_id, &output, &named_params);
    let mut year_benchmark = false;
    let source_series = if matches!(indicator_id.as_str(), "beta" | "alpha") {
        let period = named_params
            .get("period")
            .and_then(value_as_f64)
            .filter(|value| value.is_finite() && *value >= 2.0)
            .map(|value| value.round() as usize)
            .unwrap_or(252);
        series_context
            .and_then(|context| context.benchmarks.get(&node.id))
            .map(|benchmark| {
                year_benchmark = replay && visibility.is_none()
                    && consumed_index_year(&benchmark.resolved_target, &benchmark.timeframe);
                let visible_benchmark = visibility
                    .and_then(|v| v.context.benchmarks.get(&node.id));
                let benchmark_candles = if let Some(axis) = visible_benchmark {
                    &benchmark.candles[..axis.candles.partition_point(|c| c.ts <= cutoff)]
                } else if year_benchmark {
                    &benchmark.candles[..closed_prefix(&benchmark.candles)]
                } else {
                    &benchmark.candles
                };
                benchmark_indicator_series(
                    source_candles,
                    benchmark_candles,
                    period,
                    indicator_id == "alpha",
                )
            })
            .unwrap_or_else(|| vec![f64::NAN; source_candles.len()])
    } else if super::model::is_investor_flow_indicator_id(&indicator_id) {
        investor_flow_series(
            &indicator_id,
            &output,
            &named_params,
            source_candles,
            series_context.and_then(|context| context.investor_flow.as_deref()),
            crate::candle_time::minute_ncnt(&series_ref.timeframe).is_some(),
        )
    } else if indicator_id == "price_source" {
        price_series(&output, source_candles)
    } else if let Some(series) = mapped.as_ref().and_then(|mapped| {
        chained_source_series(
            plan,
            &named_params,
            mapped,
            source_candles,
            eval_ctx.as_ref(),
            series_context,
            state,
            crate::candle_time::minute_ncnt(&series_ref.timeframe).is_some(),
            0,
        )
    }) {
        series
    } else if let Some(mapped) = mapped {
        if matches!(
            mapped.name.as_str(),
            "open" | "high" | "low" | "close" | "volume" | "change"
        ) {
            price_series(&mapped.name, source_candles)
        } else if let Some(series) = state
            .and_then(|state| {
                opening_range_session_series(&mapped.name, &mapped.params, source_candles, state)
                    .or_else(|| {
                        time_window_guard_session_series(
                            &mapped.name, &mapped.params, source_candles, series_context, state,
                        )
                    })
            })
        {
            series
        } else {
            dsl::resolve_series_with_context(
                &Operand::Indicator {
                    name: mapped.name,
                    params: mapped.params,
                },
                source_candles,
                eval_ctx.as_ref(),
            )
        }
    } else {
        dsl::resolve_series_with_context(
            &Operand::Indicator {
                name: indicator_id,
                params: Vec::new(),
            },
            source_candles,
            eval_ctx.as_ref(),
        )
    };
    // Calculate on original labels (including exact benchmark intersections),
    // then align values on settlement timestamps. Never calculate on moved dates.
    let source_axis = visible_source.map(|rows| &rows[..source_candles.len()])
        .unwrap_or_else(|| if std::ptr::eq(source_candles, candles) {
            visibility.map(|v| v.base).unwrap_or(candles)
        } else { source_candles });
    let year_visibility = year_source || year_benchmark;
    let series = if std::ptr::eq(source_axis, alignment_base) && !year_visibility {
        source_series
    } else {
        align_series_to_base(source_axis, &source_series, alignment_base, year_visibility)
    };
    Some((alias, series))
}

/// KR investor net-buy indicators (`foreign_net_buy`/`inst_net_buy`/`retail_net_buy`).
/// Rows come only from `RuntimeSeriesContext::investor_flow`; without them the
/// series is NaN (never 0) so no condition can pass on missing flow data.
fn investor_flow_series(
    indicator_id: &str,
    output: &str,
    params: &BTreeMap<String, Value>,
    candles: &[Candle],
    rows: Option<&[super::model::RuntimeInvestorFlowRow]>,
    intraday: bool,
) -> Vec<f64> {
    use indicators::{InvestorFlowOutput, InvestorFlowSide};
    let side = match indicator_id.trim().to_ascii_lowercase().as_str() {
        "foreign_net_buy" => InvestorFlowSide::Foreign,
        "inst_net_buy" => InvestorFlowSide::Institution,
        _ => InvestorFlowSide::Retail,
    };
    let output = match output {
        "qty" => InvestorFlowOutput::Qty,
        "consecutive_days" => InvestorFlowOutput::ConsecutiveDays,
        _ => InvestorFlowOutput::Value,
    };
    let period = match params.get("period") {
        None | Some(Value::Null) => Some(1usize),
        Some(value) => value_as_f64(value)
            .filter(|value| value.is_finite() && *value >= 1.0 && value.fract() == 0.0)
            .map(|value| value as usize),
    };
    match (rows, period) {
        (Some(rows), Some(period)) => {
            indicators::investor_flow_indicator_series(candles, rows, side, output, period, intraday)
        }
        _ => vec![f64::NAN; candles.len()],
    }
}

/// `opening_range_*` is the one indicator whose value depends on the selected
/// session: US intraday input is a single chronological pre/regular/after line,
/// so the range must be scoped to the selected window and ET trading date. Date
/// bars (`__historical_date_bars`) and non-US selections return `None` and keep
/// the plain KST computation.
fn opening_range_session_series(
    name: &str,
    params: &[f64],
    candles: &[Candle],
    state: &BTreeMap<String, Value>,
) -> Option<Vec<f64>> {
    if state.get("__historical_date_bars").and_then(Value::as_bool) == Some(true) {
        return None;
    }
    let timezone = state.get("__n2_session_timezone").and_then(Value::as_str);
    let session = state.get("__n2_market_session").and_then(Value::as_str);
    indicators::us_opening_session_code(timezone, session)?;
    let opening_bars = (params.first().copied().unwrap_or(0.0) as usize).max(1);
    let (high, low, mid, range_pct) =
        indicators::opening_range_components_for_session(candles, opening_bars, timezone, session);
    match name.to_lowercase().as_str() {
        "opening_range_high" => Some(high),
        "opening_range_low" => Some(low),
        "opening_range_mid" => Some(mid),
        "opening_range_range_pct" => Some(range_pct),
        _ => None,
    }
}

/// `base` with every `opening_range_*` indicator alias replaced by its US
/// session-scoped series, or `None` when nothing needs replacing (no US intraday
/// session in `state`, or the plan has no `opening_range_*` node). Replacing
/// instead of mutating keeps the shared cache untouched.
fn session_opening_range_cache(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    state: &BTreeMap<String, Value>,
    base: &HashMap<String, Vec<f64>>,
    replay_alignment: Option<(&[Candle], &RuntimeSeriesContext)>,
) -> Option<HashMap<String, Vec<f64>>> {
    if state.get("__historical_date_bars").and_then(Value::as_bool) == Some(true)
        || indicators::us_opening_session_code(
            state.get("__n2_session_timezone").and_then(Value::as_str),
            state.get("__n2_market_session").and_then(Value::as_str),
        )
        .is_none()
    {
        return None;
    }
    let mut replaced: Option<HashMap<String, Vec<f64>>> = None;
    for node in plan.nodes.values().filter(|node| node.kind == "indicator") {
        let Some(indicator_id) = read_string(&node.data, "indicator_id") else {
            continue;
        };
        let output = read_string(&node.data, "output").unwrap_or_else(|| "value".to_string());
        let named_params = node
            .data
            .get("params")
            .and_then(Value::as_object)
            .map(|params| {
                params
                    .iter()
                    .map(|(name, value)| (name.clone(), resolve_param_value(value, &plan.params)))
                    .collect::<BTreeMap<_, _>>()
            })
            .unwrap_or_default();
        let is_opening_range = resolve_indicator(&indicator_id, &output, &named_params)
            .is_some_and(|resolved| resolved.name.to_lowercase().starts_with("opening_range_"));
        if !is_opening_range {
            continue;
        }
        // Calendar-aligned replay keeps original bar labels for the calculation and
        // aligns on the visible decision axis, exactly like the indicator cache it replaces.
        let resolved = match (replay_alignment, series_context) {
            (Some((decisions, original)), Some(visible)) => indicator_node_series_for_mode(
                node, plan, candles, Some(original), true, None,
                Some(ReplayAlignment { context: visible, base: decisions, output: decisions }), Some(state), 0,
            ),
            _ => indicator_node_series_with_state(node, plan, candles, series_context, state),
        };
        if let Some((alias, series)) = resolved {
            replaced.get_or_insert_with(|| base.clone()).insert(alias, series);
        }
    }
    replaced
}

/// Zone name `time_window_guard_*` reads: the run's `__n2_session_timezone`
/// first, else the series context's market. Date bars and unknown/invalid
/// zones return `None` (plain KST computation).
fn time_window_guard_timezone<'a>(
    series_context: Option<&RuntimeSeriesContext>,
    state: &'a BTreeMap<String, Value>,
) -> Option<&'a str> {
    use crate::indicator_context::MarketTimezone;
    if state.get("__historical_date_bars").and_then(Value::as_bool) == Some(true) {
        return None;
    }
    state
        .get("__n2_session_timezone")
        .and_then(Value::as_str)
        .or_else(|| {
            series_context.and_then(|c| c.market.as_ref()).map(|m| match m.tz {
                MarketTimezone::Kr => "Asia/Seoul",
                MarketTimezone::Us => crate::us_session::ZONE_NAME,
            })
        })
        .filter(|zone| zone.trim().parse::<chrono_tz::Tz>().is_ok())
}

/// `time_window_guard_*` indicators read the wall clock of the selected market
/// timezone (ET for US, DST-aware) instead of the KST default. Date bars and
/// unselected/invalid timezones return `None` and keep the plain KST computation.
fn time_window_guard_session_series(
    name: &str,
    params: &[f64],
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    state: &BTreeMap<String, Value>,
) -> Option<Vec<f64>> {
    let timezone = time_window_guard_timezone(series_context, state)?;
    let p = |i: usize| params.get(i).copied().unwrap_or(0.0).max(0.0) as usize;
    let (allow_entry, force_exit, overnight) = indicators::time_window_guard_components_in_tz(
        candles,
        p(0),
        p(1),
        p(2),
        params.get(3).copied().unwrap_or(0.0) >= 0.5,
        Some(timezone),
    );
    match name.to_lowercase().as_str() {
        "time_window_guard_allow_entry" => Some(allow_entry),
        "time_window_guard_force_exit" => Some(force_exit),
        "time_window_guard_overnight_allowed" => Some(overnight),
        _ => None,
    }
}

/// `base` with every `time_window_guard_*` alias recomputed in the selected
/// non-KST market timezone, or `None` when nothing needs replacing (KST/unset
/// timezone, date bars, or no such node). KST stays allocation-free.
fn session_time_window_guard_cache(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    state: &BTreeMap<String, Value>,
    base: &HashMap<String, Vec<f64>>,
    replay_alignment: Option<(&[Candle], &RuntimeSeriesContext)>,
) -> Option<HashMap<String, Vec<f64>>> {
    let market_context = series_context
        .filter(|c| c.market.is_some())
        .or_else(|| replay_alignment.map(|(_, original)| original));
    let zone = time_window_guard_timezone(market_context, state)
        .and_then(|value| value.trim().parse::<chrono_tz::Tz>().ok())?;
    if zone == chrono_tz::Asia::Seoul {
        return None;
    }
    let mut replaced: Option<HashMap<String, Vec<f64>>> = None;
    for node in plan.nodes.values().filter(|node| node.kind == "indicator") {
        let Some(indicator_id) = read_string(&node.data, "indicator_id") else {
            continue;
        };
        let output = read_string(&node.data, "output").unwrap_or_else(|| "value".to_string());
        let named_params = node
            .data
            .get("params")
            .and_then(Value::as_object)
            .map(|params| {
                params
                    .iter()
                    .map(|(name, value)| (name.clone(), resolve_param_value(value, &plan.params)))
                    .collect::<BTreeMap<_, _>>()
            })
            .unwrap_or_default();
        let is_guard = resolve_indicator(&indicator_id, &output, &named_params)
            .is_some_and(|resolved| resolved.name.to_lowercase().starts_with("time_window_guard_"));
        if !is_guard {
            continue;
        }
        let resolved = match (replay_alignment, series_context) {
            (Some((decisions, original)), Some(visible)) => indicator_node_series_for_mode(
                node, plan, candles, Some(original), true, None,
                Some(ReplayAlignment { context: visible, base: decisions, output: decisions }), Some(state), 0,
            ),
            _ => indicator_node_series_with_state(node, plan, candles, series_context, state),
        };
        if let Some((alias, series)) = resolved {
            replaced.get_or_insert_with(|| base.clone()).insert(alias, series);
        }
    }
    replaced
}

fn indicator_node_series_with_state(
    node: &RuntimeGraphNode,
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    state: &BTreeMap<String, Value>,
) -> Option<(String, Vec<f64>)> {
    indicator_node_series_for_mode(node, plan, candles, series_context, false, None, None, Some(state), 0)
}

fn build_indicator_cache(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
) -> HashMap<String, Vec<f64>> {
    build_indicator_cache_with_state(plan, candles, series_context, None)
}

/// `state` only carries the `__n2_*` market keys that pick the minute indicator
/// definitions (the evaluation's own state is not built yet at cache time).
fn build_indicator_cache_with_state(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    state: Option<&BTreeMap<String, Value>>,
) -> HashMap<String, Vec<f64>> {
    build_indicator_cache_tail(plan, candles, series_context, state, true)
}

/// The cache is read at the last candle (the evaluation cursor) and at the look-back
/// offsets the plan's conditions use, so a minute divergence only needs those bars
/// (`use_tail`); `false` computes every bar (equivalence checks).
fn build_indicator_cache_tail(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    state: Option<&BTreeMap<String, Value>>,
    use_tail: bool,
) -> HashMap<String, Vec<f64>> {
    let tails = if use_tail { tail_offsets::tail_read_offsets(plan) } else { HashMap::new() };
    let mut cache = HashMap::new();
    for node in plan.nodes.values().filter(|node| node.kind == "indicator") {
        let tail_from = tails.get(&node.id).map_or(0, |offset| tail_offsets::tail_start(candles.len(), *offset));
        if let Some((alias, series)) = indicator_node_series_for_mode(
            node, plan, candles, series_context, false, None, None, state, tail_from,
        ) {
            cache.insert(alias, series);
        }
    }
    cache
}

/// Whether a dsl indicator (lowercased `resolve_series` operand name) is
/// *prefix-stable*: computing it once over the full candle range and reading index
/// `i` gives bitwise the same value as computing it over the prefix `[0..=i]`.
/// This holds for every indicator whose implementation is a pure left-to-right
/// recursion or fixed lookback window (output `[i]` depends only on inputs
/// `[..=i]`, and NaN warmup guards trigger at fixed absolute indices).
///
/// Audited per indicator in `indicators.rs`:
/// - rolling windows / pointwise maps (`sma`, `bbands`, `stoch %K`, `roc`,
///   `momentum`, `ibs`, `rolling/shifted high-low`, `vwap`, `volume_*`, `ma_gap_*`,
///   `range_compression`, `lower_high/higher_low_count`, `*_level`,
///   `time_window_guard_*`) read a fixed window ending at `i`;
/// - seeded recursions (`ema`, Wilder `rsi`/`atr`/`adx`, `sar`, `macd` + signal,
///   `stoch %D`) seed from the same fixed leading bars (SMA of bars
///   `[0..period)` etc.), so the prefix recursion replays the identical
///   float-op sequence;
/// - session-scan indicators (`opening_range_*`) freeze on a forward scan;
/// - composites (`atr_trailing_stop`, `rsi_regime_*`, `adaptive_exit_*`,
///   `supercycle_*`, `ema_distance_pct`) are pointwise over the above;
/// - `higher_tf_*` only emits *completed* buckets and maps bar `i` to the last
///   bucket completed at or before `i`, so the bucket series over a prefix is a
///   prefix of the full bucket series.
///
/// NOT listed (⇒ per-prefix recompute): the divergence family
/// (`macd/rsi/stochastic_divergence_*`) — its pivot confirmation checks
/// `index + span >= values.len()`, so a pivot near the end of a prefix is not yet
/// confirmed but becomes confirmed with more data; precomputing over the full
/// range would leak future confirmation into earlier bars. Unknown names also
/// return `false` (fail-safe for indicators added later): they fall back to the
/// per-prefix path, which is always correct.
fn dsl_indicator_prefix_stable(name: &str) -> bool {
    matches!(
        name,
        "ma" | "sma"
            | "ema"
            | "ad" | "adl" | "adxr" | "adx_plus_di" | "adx_minus_di" | "cho" | "cmf"
            | "force" | "kvo" | "kvo_signal" | "mfi" | "natr" | "supertrend"
            | "kst" | "kst_signal" | "ppo" | "ppo_signal" | "ppo_hist"
            | "schaff" | "stochrsi" | "stochrsi_k" | "stochrsi_d"
            | "tsi" | "tsi_signal" | "ultosc" | "regression" | "regression_slope" | "regression_intercept"
            | "ao" | "bop" | "cmo" | "coppock" | "dpo"
            | "fisher" | "logr" | "trix" | "mass_index" | "chop"
            | "alma" | "dema" | "frama" | "hma" | "kama" | "lwma"
            | "t3" | "tema" | "trima" | "vidya" | "wma" | "zlema"
            | "rsi"
            | "roc"
            | "returns"
            | "momentum"
            | "macd"
            | "macd_signal"
            | "macd_hist"
            | "bb_upper"
            | "bb_middle"
            | "bb_lower"
            | "bb_percent_b"
            | "bb_bandwidth"
            | "supertrend_direction"
            | "session_vwap"
            | "volume_ema"
            | "turnover"
            | "atr"
            | "atr_trailing_stop"
            | "adx"
            | "sar"
            | "ibs"
            | "vwap"
            | "std"
            | "variance"
            | "disparity"
            | "apo"
            | "midpoint"
            | "cci"
            | "williams_r"
            | "midprice"
            | "aroon"
            | "aroon_up"
            | "aroon_down"
            | "donchian_upper"
            | "donchian_lower"
            | "keltner_upper"
            | "keltner_middle"
            | "keltner_lower"
            | "accbands_upper"
            | "accbands_middle"
            | "accbands_lower"
            | "vortex_plus"
            | "vortex_minus"
            | "pivot_high"
            | "pivot_low"
            | "obv"
            | "vwma"
            | "eom"
            | "rvi"
            | "ichimoku_tenkan"
            | "ichimoku_kijun"
            | "ichimoku_senkou_a"
            | "ichimoku_senkou_b"
            | "ichimoku_chikou"
            | "augen"
            | "volatility_ind"
            | "consecutive_up"
            | "consecutive_down"
            | "volume_sma"
            | "volume_ratio"
            | "volume_spike"
            | "ema_distance_pct"
            | "ma_gap_pct"
            | "ma_gap_change_pct"
            | "range_compression"
            | "lower_high_count"
            | "higher_low_count"
            | "rsi_regime_bull"
            | "rsi_regime_bear"
            | "adaptive_exit_trail_level"
            | "adaptive_exit_inhibit_exit"
            | "adaptive_exit_allow_exit"
            | "adaptive_exit_overheat_exit"
            | "adaptive_exit_bull_mode"
            | "adaptive_exit_trail_pct"
            | "supercycle_regime_active"
            | "supercycle_regime_score"
            | "higher_tf_ema"
            | "higher_tf_rsi_regime_bull"
            | "higher_tf_rsi_regime_bear"
            | "stoch_k"
            | "stoch_d"
            | "highest"
            | "max"
            | "maximum"
            | "lowest"
            | "min"
            | "minimum"
            | "highest_high"
            | "lowest_low"
            | "opening_range_high"
            | "opening_range_low"
            | "opening_range_mid"
            | "opening_range_range_pct"
            | "time_window_guard_allow_entry"
            | "time_window_guard_force_exit"
            | "time_window_guard_overnight_allowed"
            | "high_pullback_level"
            | "low_rebound_level"
            | "high_breakout_level"
    )
}

/// Prefix-stable indicators are calculated once on original labels, then aligned
/// on visibility timestamps. Divergence and benchmark inputs are bounded and
/// recalculated at each decision; context sourcing does not prove prefix stability.
pub(crate) struct ReplayIndicatorCache {
    cache: HashMap<String, Vec<f64>>,
    /// Node ids of indicator nodes whose alias must be recomputed per prefix.
    prefix_dependent: Vec<String>,
    /// Look-back offsets of minute divergence nodes (see `tail_offsets`).
    tails: HashMap<String, usize>,
}

#[cfg(test)]
pub(crate) fn build_replay_indicator_cache(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
) -> ReplayIndicatorCache {
    build_replay_indicator_cache_with_visibility(plan, candles, series_context, None)
}

pub(crate) fn build_replay_indicator_cache_with_visibility(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    visibility: Option<ReplayAlignment<'_>>,
) -> ReplayIndicatorCache {
    let base_timeframe = series_context
        .map(|context| context.base_timeframe.as_str())
        .unwrap_or("1d");
    // Deduplicate by alias first: with duplicate aliases the plain cache builder
    // lets the LAST node in `plan.nodes.values()` iteration order win the insert,
    // so only that winner may define the alias here as well.
    let mut winners: HashMap<String, &RuntimeGraphNode> = HashMap::new();
    for node in plan.nodes.values().filter(|node| node.kind == "indicator") {
        let Some(alias) = read_string(&node.data, "alias") else {
            continue;
        };
        if read_string(&node.data, "indicator_id").is_none() {
            continue;
        }
        winners.insert(alias, node);
    }

    let mut cache = HashMap::new();
    let mut prefix_dependent = Vec::new();
    for node in winners.into_values() {
        let indicator_id = read_string(&node.data, "indicator_id").unwrap_or_default();
        let output = read_string(&node.data, "output").unwrap_or_else(|| "value".to_string());
        let params = node
            .data
            .get("params")
            .and_then(Value::as_object)
            .map(|params| {
                params
                    .iter()
                    .map(|(name, value)| (name.clone(), resolve_param_value(value, &plan.params)))
                    .collect::<BTreeMap<_, _>>()
            })
            .unwrap_or_default();
        let runtime_name = resolve_indicator(&indicator_id, &output, &params)
            .map(|resolved| resolved.name)
            .unwrap_or_else(|| indicator_id.clone());
        let series_ref = node_series_ref(node, base_timeframe);
        // U35 years are bounded before calculation and aligned at completion,
        // including beta/alpha's separate benchmark.
        let index_year = consumed_index_year(&series_ref.target, &series_ref.timeframe)
            || series_context
                .and_then(|context| context.benchmarks.get(&node.id))
                .is_some_and(|b| consumed_index_year(&b.resolved_target, &b.timeframe));
        let stable = !index_year && !matches!(indicator_id.as_str(), "beta" | "alpha")
            && (indicator_id == "price_source"
                || crate::candlestick::native_warmup(&runtime_name).is_some()
                || runtime_name == "change"
                || dsl_indicator_prefix_stable(&runtime_name.to_lowercase()))
            && chain_parents_prefix_stable(plan, node, 0);
        if stable {
            if let Some((alias, series)) =
                indicator_node_series_for_mode(node, plan, candles, series_context, true, None, visibility, None, 0)
            {
                cache.insert(alias, series);
            }
        } else {
            prefix_dependent.push(node.id.clone());
        }
    }
    ReplayIndicatorCache {
        cache,
        prefix_dependent,
        tails: tail_offsets::tail_read_offsets(plan),
    }
}

impl ReplayIndicatorCache {
    /// Refresh the prefix-dependent aliases for the prefix ending at the current
    /// bar and return the cache to evaluate against. Precomputed aliases are
    /// shared untouched across bars (O(1) per bar); prefix-dependent aliases run
    /// the exact same per-prefix computation as the plain cache builder.
    pub(crate) fn for_prefix(
        &mut self,
        plan: &RuntimeGraphPlan,
        prefix: &[Candle],
        series_context: Option<&RuntimeSeriesContext>,
    ) -> &HashMap<String, Vec<f64>> {
        self.for_visible_prefix(plan, prefix, series_context, None)
    }

    pub(crate) fn for_visible_prefix(
        &mut self,
        plan: &RuntimeGraphPlan,
        prefix: &[Candle],
        series_context: Option<&RuntimeSeriesContext>,
        visibility: Option<ReplayAlignment<'_>>,
    ) -> &HashMap<String, Vec<f64>> {
        for node_id in &self.prefix_dependent {
            let Some(node) = plan.nodes.get(node_id) else {
                continue;
            };
            let tail_from = self
                .tails
                .get(node_id)
                .map_or(0, |offset| tail_offsets::tail_start(prefix.len(), *offset));
            if let Some((alias, series)) = indicator_node_series_for_mode(
                node, plan, prefix, series_context, true, None, visibility, None, tail_from,
            ) {
                self.cache.insert(alias, series);
            }
        }
        &self.cache
    }
}

// Preserve the existing isolated operand test entrypoint without a preview axis.
#[cfg(test)]
fn operand_series<'cache>(
    data: &Map<String, Value>,
    prefix: &str,
    candles: &[Candle],
    indicator_cache: &'cache HashMap<String, Vec<f64>>,
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    state: &BTreeMap<String, Value>,
) -> Cow<'cache, [f64]> {
    operand_series_with_alignment(data, prefix, candles, indicator_cache, series_context,
        fundamentals, state, None)
}

fn operand_series_with_alignment<'cache>(
    data: &Map<String, Value>,
    prefix: &str,
    candles: &[Candle],
    indicator_cache: &'cache HashMap<String, Vec<f64>>,
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    state: &BTreeMap<String, Value>,
    alignment: Option<&[Candle]>,
) -> Cow<'cache, [f64]> {
    let operand_type = read_string(data, &format!("{prefix}_type")).unwrap_or_default();
    match operand_type.as_str() {
        // 테마 E §1.5 Layer1: a `fund.*` value/quality screen operand resolves to a
        // flat series of the fundamental (NaN when missing → condition fails closed
        // via the caller's NaN guard, so a stock without data never trades).
        "fundamental" => {
            let field =
                read_string(data, &format!("{prefix}_fundamental_field")).unwrap_or_default();
            let close = candles.last().map(|c| c.close);
            let value = super::expression::fundamental_value(&field, fundamentals, close)
                .unwrap_or(f64::NAN);
            Cow::Owned(vec![value; candles.len()])
        }
        // 당일(세션) 집계: 고가/저가/시가/거래대금/거래량/등락률 (급등주 탐색).
        "session" => {
            let field = read_string(data, &format!("{prefix}_session_field")).unwrap_or_default();
            let value = super::expression::session_field_value_with_state(candles, &field, state)
                .unwrap_or(f64::NAN);
            Cow::Owned(vec![value; candles.len()])
        }
        // Trading-date weekday per bar (Mon=1..Sun=7), same date rule as `session.*`.
        "calendar" => {
            use chrono::Datelike;
            let field = read_string(data, &format!("{prefix}_calendar_field")).unwrap_or_default();
            if field != "weekday" {
                return Cow::Owned(vec![f64::NAN; candles.len()]);
            }
            Cow::Owned(
                candles
                    .iter()
                    .map(|candle| {
                        super::expression::session_trading_date(candle.ts, state)
                            .map_or(f64::NAN, |date| f64::from(date.weekday().number_from_monday()))
                    })
                    .collect(),
            )
        }
        "event" => {
            let field = read_string(data, &format!("{prefix}_event_field")).unwrap_or_default();
            let value = state
                .get(&format!("event.{field}"))
                .and_then(value_as_f64)
                .unwrap_or(f64::NAN);
            Cow::Owned(vec![value; candles.len()])
        }
        "indicator" => {
            let alias = read_string(data, &format!("{prefix}_indicator_alias")).unwrap_or_default();
            indicator_cache
                .get(&alias)
                .map(|series| Cow::Borrowed(series.as_slice()))
                .unwrap_or_else(|| Cow::Owned(vec![f64::NAN; candles.len()]))
        }
        "price" => {
            let field = read_string(data, &format!("{prefix}_price_field"))
                .unwrap_or_else(|| "close".to_string());
            let base_timeframe = series_context
                .map(|context| context.base_timeframe.as_str())
                .unwrap_or("1d");
            let target = read_string(data, &format!("{prefix}_series_target"))
                .unwrap_or_else(|| "self".to_string());
            let timeframe = read_string(data, &format!("{prefix}_series_timeframe"))
                .unwrap_or_else(|| "context".to_string());
            let series_ref = super::model::RuntimeSeriesRef {
                target: super::model::normalize_series_target(&target),
                timeframe: super::model::normalize_series_timeframe(&timeframe, base_timeframe),
            };
            let source_candles = series_context
                .and_then(|context| context.series.get(&series_ref))
                .map(Vec::as_slice)
                .unwrap_or(candles);
            let source_series = price_series(&field, source_candles);
            Cow::Owned(if std::ptr::eq(source_candles, candles) {
                source_series
            } else {
                align_series_to_base(source_candles, &source_series, alignment.unwrap_or(candles), false)
            })
        }
        "value" => {
            let value = data
                .get(&format!("{prefix}_value"))
                .and_then(value_as_f64)
                .unwrap_or(f64::NAN);
            Cow::Owned(vec![value; candles.len()])
        }
        _ => Cow::Owned(vec![f64::NAN; candles.len()]),
    }
}

pub(crate) fn condition_cursor_index(data: &Map<String, Value>, candles: &[Candle]) -> Option<usize> {
    if candles.is_empty() {
        return None;
    }
    let latest = candles.len() - 1;
    match read_string(data, "candle_reference").as_deref() {
        Some("closed_offset") => {
            let offset = data
                .get("candle_offset_bars")
                .and_then(value_as_f64)
                .filter(|value| value.is_finite() && *value >= 1.0)
                .map(|value| value as usize)
                .unwrap_or(1);
            latest.checked_sub(offset)
        }
        Some("forming") | Some("last_closed") | None => Some(latest),
        _ => Some(latest),
    }
}





pub(crate) fn resolved_indicator_requirement_bars(
    node: &RuntimeGraphNode,
    plan: &RuntimeGraphPlan,
) -> Result<usize, String> {
    let requirement = crate::c1_preparation::preparation::node_requirement(node, plan, 0)
        .map_err(|error| format!("writer_receipt_requirement_unavailable:{error:?}"))?;
    usize::try_from(requirement.bars).map_err(|_| "writer_receipt_requirement_limit".to_string())
}







/// Reuse the replay evaluator's source-axis cursor for live auxiliary offsets.
/// The loader supplies ClosedOnly rows; trim future rows before calculating indicators.
/// Same-series offsets, last_closed and forming retain their existing base-axis path.
pub(crate) fn auxiliary_closed_offset_ref(
    node: &RuntimeGraphNode,
    base_timeframe: &str,
) -> Option<RuntimeSeriesRef> {
    if read_string(&node.data, "candle_reference").as_deref() != Some("closed_offset")
        || read_string(&node.data, "mode").as_deref() == Some("expression")
    {
        return None;
    }
    let series_ref = node_series_ref(node, base_timeframe);
    (series_ref.target != "self" || series_ref.timeframe != base_timeframe).then_some(series_ref)
}

#[cfg(test)]
fn evaluate_scoped_condition_node(
    node: &RuntimeGraphNode,
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    indicator_cache: &HashMap<String, Vec<f64>>,
    state: &BTreeMap<String, Value>,
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    replay_alignment: Option<(&[Candle], &RuntimeSeriesContext)>,
) -> Result<bool, String> {
    evaluate_scoped_condition_tri(
        node, plan, candles, indicator_cache, state, series_context, fundamentals, replay_alignment,
        None,
    )
    .map(|value| value == Some(true))
}

#[allow(clippy::too_many_arguments)]
fn evaluate_scoped_condition_tri(
    node: &RuntimeGraphNode,
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    indicator_cache: &HashMap<String, Vec<f64>>,
    state: &BTreeMap<String, Value>,
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    replay_alignment: Option<(&[Candle], &RuntimeSeriesContext)>,
    trace: Option<&mut ConditionTrace>,
) -> Result<Option<bool>, String> {
    let base_decisions = replay_alignment.map(|(axis, _)| axis).unwrap_or(candles);
    let original_base = candles;
    let base_timeframe = series_context.map(|c| c.base_timeframe.as_str()).unwrap_or("1d");
    let Some(series_ref) = auxiliary_closed_offset_ref(node, base_timeframe) else {
        return evaluate_condition_tri(
            node, candles, indicator_cache, state, &plan.params, series_context, fundamentals,
            replay_alignment.map(|(axis, _)| axis), trace,
        );
    };
    let Some(source) = series_context.and_then(|context| context.series.get(&series_ref)) else {
        if let Some(trace) = trace {
            trace.error = Some(format!(
                "보조 시계열 {}/{} 자료가 없습니다",
                series_ref.target, series_ref.timeframe
            ));
        }
        return Ok(None);
    };
    let end = base_decisions.last().map(|c| c.ts).unwrap_or(i64::MIN);
    let candles = &source[..source.partition_point(|c| c.ts <= end)];
    let aliases: Vec<_> = [
        "left_indicator_alias",
        "right_indicator_alias",
        "low_indicator_alias",
        "high_indicator_alias",
    ]
        .iter()
        .filter_map(|key| read_string(&node.data, key))
        .collect();
    let is_expression = read_string(&node.data, "mode").as_deref() == Some("expression");
    let scoped_cache = plan.nodes.values()
        .filter(|n| n.kind == "indicator")
        .filter(|n| {
            is_expression
                || read_string(&n.data, "alias").is_some_and(|a| aliases.contains(&a))
        })
        .filter_map(|n| match (replay_alignment, series_context) {
            (Some((_, original)), Some(visible)) => indicator_node_series_for_mode(
                n, plan, original_base, Some(original), true, None, Some(ReplayAlignment { context: visible, base: base_decisions, output: candles }), Some(state), 0,
            ),
            _ => indicator_node_series_for_mode(
                n, plan, candles, series_context, false, Some(end), None, Some(state), 0,
            ),
        })
        .collect();
    let original_source = replay_alignment
        .and_then(|(_, original)| original.series.get(&series_ref))
        .map(|rows| &rows[..candles.len()]).unwrap_or(candles);
    evaluate_condition_tri(
        node, original_source, &scoped_cache, state, &plan.params, series_context, fundamentals,
        Some(candles), trace,
    )
}

#[cfg(test)]
fn evaluate_condition_node(
    node: &RuntimeGraphNode,
    candles: &[Candle],
    indicator_cache: &HashMap<String, Vec<f64>>,
    state: &BTreeMap<String, Value>,
    params: &BTreeMap<String, Value>,
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
) -> Result<bool, String> {
    evaluate_condition_tri(node, candles, indicator_cache, state, params,
        series_context, fundamentals, None, None)
        .map(|value| value == Some(true))
}

/// Kleene result: `Some(bool)` or `None` (unknown: NaN, missing history, missing data).
/// `negate` wraps the whole result including `temporal`, but unknown stays unknown, so
/// `NOT(unknown)` can never open a position.
#[allow(clippy::too_many_arguments)]
fn evaluate_condition_tri(
    node: &RuntimeGraphNode,
    candles: &[Candle],
    indicator_cache: &HashMap<String, Vec<f64>>,
    state: &BTreeMap<String, Value>,
    params: &BTreeMap<String, Value>,
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    alignment: Option<&[Candle]>,
    trace: Option<&mut ConditionTrace>,
) -> Result<Option<bool>, String> {
    let result = evaluate_condition_core(
        node, candles, indicator_cache, state, params, series_context, fundamentals, alignment,
        trace,
    )?;
    let negate = node.data.get("negate").and_then(Value::as_bool) == Some(true);
    Ok(result.map(|value| value ^ negate))
}

/// Trend slope per bar over `n` bars: `(x[i] - x[i-(n-1)]) / (n-1)`; NaN until `n`
/// finite values exist (same definition as `trend_slope` in expressions).
fn slope_series(values: &[f64], n: usize) -> Vec<f64> {
    (0..values.len())
        .map(|i| {
            if i + 1 < n || values[i + 1 - n..=i].iter().any(|v| !v.is_finite()) {
                f64::NAN
            } else {
                (values[i] - values[i + 1 - n]) / (n - 1) as f64
            }
        })
        .collect()
}

/// Short operand description for the Explain panel (`rsi14`, `close`, `70`).
fn operand_label(data: &Map<String, Value>, prefix: &str) -> String {
    let field = |suffix: &str| read_string(data, &format!("{prefix}_{suffix}")).unwrap_or_default();
    match field("type").as_str() {
        "indicator" => field("indicator_alias"),
        "price" => if field("price_field").is_empty() { "close".to_string() } else { field("price_field") },
        "fundamental" => field("fundamental_field"),
        "session" => field("session_field"),
        "event" => format!("event.{}", field("event_field")),
        "value" => data.get(&format!("{prefix}_value")).and_then(value_as_f64)
            .map(|v| v.to_string()).unwrap_or_else(|| field("value")),
        other => other.to_string(),
    }
}

#[allow(clippy::too_many_arguments, clippy::needless_option_as_deref)]
fn evaluate_condition_core(
    node: &RuntimeGraphNode,
    candles: &[Candle],
    indicator_cache: &HashMap<String, Vec<f64>>,
    state: &BTreeMap<String, Value>,
    params: &BTreeMap<String, Value>,
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    alignment: Option<&[Candle]>,
    mut trace: Option<&mut ConditionTrace>,
) -> Result<Option<bool>, String> {
    // Records why a condition is unknown (the verdict stays `None`; nothing is decided).
    macro_rules! cannot_judge {
        ($reason:expr) => {{
            if let Some(trace) = trace.as_deref_mut() {
                trace.error = Some($reason.to_string());
            }
            return Ok(None);
        }};
    }
    let mode = read_string(&node.data, "mode").unwrap_or_else(|| "condition".to_string());
    if mode == "expression" {
        let expression = read_string(&node.data, "expression")
            .ok_or_else(|| format!("수식 조건 {}이(가) 비어 있습니다", node.title))?;
        if let Some(trace) = trace.as_deref_mut() {
            trace.operator = Some("expression".to_string());
            trace.left_label = expression.clone();
        }
        let cursor = if candles.is_empty() { 0 } else {
            let Some(cursor) = condition_cursor_index(&node.data, candles) else {
                cannot_judge!("평가할 봉이 부족합니다(조건의 봉 오프셋이 보유 봉 수보다 큼)");
            };
            cursor
        };
        return eval_to_tri(
            &expression,
            &ExpressionContext {
                candles,
                state,
                params,
                indicator_series: indicator_cache,
                fundamentals,
                cursor,
            },
        );
    }
    let normalized_operator = crate::parser::normalization::operator_normalization(
        &serde_yaml::Value::from(read_string(&node.data, "operator").unwrap_or_default()), &node.id)?;
    let operator = normalized_operator.as_str().unwrap();
    if let Some(trace) = trace.as_deref_mut() {
        trace.operator = Some(operator.to_string());
        trace.left_label = operand_label(&node.data, "left");
        trace.right_label = if operator == "between" {
            format!("{} ~ {}", operand_label(&node.data, "low"), operand_label(&node.data, "high"))
        } else {
            operand_label(&node.data, "right")
        };
    }
    if candles.is_empty() {
        cannot_judge!("평가할 봉이 없습니다");
    }
    let scalar_operand = |prefix: &str| -> Option<&Value> {
        match read_string(&node.data, &format!("{prefix}_type"))?.as_str() {
            "event" => {
                let field = read_string(&node.data, &format!("{prefix}_event_field"))?;
                state.get(&format!("event.{field}"))
            }
            "value" => node.data.get(&format!("{prefix}_value")),
            _ => None,
        }
    };
    let scalar_left = scalar_operand("left");
    let scalar_right = scalar_operand("right");
    let has_text_scalar = scalar_left.is_some_and(|value| value_as_f64(value).is_none())
        || scalar_right.is_some_and(|value| value_as_f64(value).is_none());
    if has_text_scalar {
        let Some(left) = scalar_left else {
            cannot_judge!("왼쪽 값이 없습니다");
        };
        let Some(right) = scalar_right else {
            cannot_judge!("오른쪽 값이 없습니다");
        };
        let is_equal = match (left.as_str(), right.as_str()) {
            (Some(left), Some(right)) => left.eq_ignore_ascii_case(right),
            _ => left == right,
        };
        return Ok(match operator {
            "equal" => Some(is_equal),
            "not_equal" => Some(!is_equal),
            _ => None,
        });
    }
    let series_of = |prefix: &str| {
        operand_series_with_alignment(
            &node.data,
            prefix,
            candles,
            indicator_cache,
            series_context,
            fundamentals,
            state,
            alignment,
        )
    };
    let bars_of = |key: &str| {
        node.data
            .get(key)
            .and_then(Value::as_u64)
            .map(|n| n as usize)
    };
    let left = series_of("left");
    let left: Cow<[f64]> = match bars_of("slope_bars") {
        Some(n) if n >= 2 => Cow::Owned(slope_series(&left, n)),
        _ => left,
    };
    let right = series_of("right");
    let (low, high) = if operator == "between" {
        (Some(series_of("low")), Some(series_of("high")))
    } else {
        (None, None)
    };
    let trend_bars = bars_of("lookback_bars").unwrap_or(0);
    let scale = |v| crate::parser::normalization::apply_scalar(v,
        node.data.get("compare_scalar").and_then(Value::as_f64),
        node.data.get("compare_operation").and_then(Value::as_str));
    // Predicate of the condition at one bar. Errors propagate (no silent false).
    let predicate_at = |index: usize| -> Result<Option<bool>, String> {
        let at = |series: &[f64], i: usize| series.get(i).copied().unwrap_or(f64::NAN);
        match operator {
            "rising" | "falling" => {
                if trend_bars < 2 {
                    return Err(format!("TREND_LOOKBACK_INVALID: {}", node.id));
                }
                if index + 1 < trend_bars {
                    return Ok(None);
                }
                let window = &left[index + 1 - trend_bars..=index];
                if window.iter().any(|v| !v.is_finite()) {
                    return Ok(None);
                }
                Ok(Some(window.windows(2).all(|pair| {
                    if operator == "rising" { pair[1] > pair[0] } else { pair[1] < pair[0] }
                })))
            }
            "between" => {
                let (Some(low), Some(high)) = (low.as_deref(), high.as_deref()) else {
                    return Err(format!("BETWEEN_BOUNDS_MISSING: {}", node.id));
                };
                let (lhs, lo, hi) = (at(&left, index), at(low, index), at(high, index));
                // Both ends inclusive; any non-finite operand is unknown.
                if !(lhs.is_finite() && lo.is_finite() && hi.is_finite()) {
                    return Ok(None);
                }
                Ok(Some(lhs >= lo && lhs <= hi))
            }
            _ => {
                if at(&left, index).is_nan() || at(&right, index).is_nan() {
                    return Ok(None);
                }
                let current_left = left[index];
                let current_right = scale(right[index]);
                if !current_left.is_finite() || !current_right.is_finite() { return Ok(None); }
                Ok(Some(match operator {
                    "greater_than" | "breaks" => current_left > current_right,
                    "less_than" => current_left < current_right,
                    "greater_equal" => current_left >= current_right,
                    "less_equal" => current_left <= current_right,
                    "equal" => (current_left - current_right).abs() < 1e-9,
                    "not_equal" => (current_left - current_right).abs() >= 1e-9,
                    "cross_above" => {
                        if index == 0 || !left[index - 1].is_finite() || !scale(right[index - 1]).is_finite() {
                            return Ok(None);
                        } else {
                            left[index - 1] <= scale(right[index - 1]) && current_left > current_right
                        }
                    }
                    "cross_below" => {
                        if index == 0 || !left[index - 1].is_finite() || !scale(right[index - 1]).is_finite() {
                            return Ok(None);
                        } else {
                            left[index - 1] >= scale(right[index - 1]) && current_left < current_right
                        }
                    }
                    _ => return Err(format!("OPERATOR_UNSUPPORTED: {}={operator}", node.id)),
                }))
            }
        }
    };
    let Some(index) = condition_cursor_index(&node.data, candles) else {
        cannot_judge!("평가할 봉이 부족합니다(조건의 봉 오프셋이 보유 봉 수보다 큼)");
    };
    if let Some(trace) = trace.as_deref_mut() {
        let at = |series: &[f64]| series.get(index).copied().and_then(super::explain::finite);
        trace.left_value = at(left.as_ref());
        trace.right_value = if operator == "between" { None } else { at(right.as_ref()).map(scale) };
    }
    let Some(kind) = read_string(&node.data, "temporal_kind") else {
        return predicate_at(index);
    };
    let bars = bars_of("temporal_bars").unwrap_or(0);
    if bars == 0 {
        return Err(format!("TEMPORAL_INVALID: {}", node.id));
    }
    // Not enough history for the whole window: unknown for both quantifiers.
    if index + 1 < bars {
        return Ok(None);
    }
    // Every bar is evaluated (no short-circuit) so an error on any bar surfaces.
    let values = (0..bars)
        .map(|k| predicate_at(index - k))
        .collect::<Result<Vec<_>, _>>()?;
    match kind.as_str() {
        "within_bars" => Ok(kleene_or(values)),
        "consecutive_bars" => Ok(kleene_and(values)),
        _ => Err(format!("TEMPORAL_INVALID: {}", node.id)),
    }
}

/// Kleene OR: any true -> true; else any unknown -> unknown; else false. Empty -> unknown.
fn kleene_or(values: impl IntoIterator<Item = Option<bool>>) -> Option<bool> {
    let mut unknown = false;
    let mut seen = false;
    for value in values {
        seen = true;
        match value {
            Some(true) => return Some(true),
            None => unknown = true,
            Some(false) => {}
        }
    }
    if !seen || unknown { None } else { Some(false) }
}

/// Kleene AND: any false -> false; else any unknown -> unknown; else true. Empty -> unknown.
fn kleene_and(values: impl IntoIterator<Item = Option<bool>>) -> Option<bool> {
    let mut unknown = false;
    let mut seen = false;
    for value in values {
        seen = true;
        match value {
            Some(false) => return Some(false),
            None => unknown = true,
            Some(true) => {}
        }
    }
    if !seen || unknown { None } else { Some(true) }
}

fn state_f64(state: &BTreeMap<String, Value>, key: &str) -> Option<f64> {
    match state.get(key) {
        Some(Value::Number(number)) => number.as_f64(),
        Some(Value::String(text)) => text.parse::<f64>().ok(),
        _ => None,
    }
}

/// Minutes elapsed in the selected session's market timezone. Legacy internal
/// tests without an N2 context retain KST; product entrypoints always inject the
/// contract timezone through `SessionEvaluationContext`.
fn minutes_of_day_selected(ts: i64, state: &BTreeMap<String, Value>) -> u32 {
    use chrono::{TimeZone, Timelike, Utc};
    let zone = state
        .get("__n2_session_timezone")
        .and_then(Value::as_str)
        .and_then(|value| value.parse::<chrono_tz::Tz>().ok())
        .unwrap_or(chrono_tz::Asia::Seoul);
    Utc.timestamp_opt(ts, 0)
        .single()
        .map(|value| {
            let local = value.with_timezone(&zone);
            local.hour() * 60 + local.minute()
        })
        .unwrap_or_default()
}

fn hhmm_to_minutes(raw: &str) -> Option<u32> {
    let (hours, minutes) = raw.trim().split_once(':')?;
    let hours: u32 = hours.trim().parse().ok()?;
    let minutes: u32 = minutes.trim().parse().ok()?;
    if hours > 23 || minutes > 59 {
        return None;
    }
    Some(hours * 60 + minutes)
}

fn within_time_window(now: u32, after: Option<&str>, before: Option<&str>) -> bool {
    let after = after.and_then(hhmm_to_minutes);
    let before = before.and_then(hhmm_to_minutes);
    match (after, before) {
        (Some(after), Some(before)) if after > before => now >= after || now <= before,
        (Some(after), Some(before)) => now >= after && now <= before,
        (Some(after), None) => now >= after,
        (None, Some(before)) => now <= before,
        (None, None) => true,
    }
}

/// Whether new entries (buy / scale_in) are allowed on the current bar given the
/// graph's entry trigger. N2 product callers provide the selected session
/// context; there is no KRX clock fallback in that path. Exits and risk remain
/// outside this entry-only gate.
fn entry_trigger_allows_bar(
    entry_trigger: &str,
    trigger_node: Option<&RuntimeGraphNode>,
    _candles: &[Candle],
    state: &BTreeMap<String, Value>,
    session_context: Option<&crate::session_evaluation::SessionEvaluationContext>,
) -> bool {
    match entry_trigger {
        "session_open" | "session_close" => {
            let Some(context) = session_context else {
                return false;
            };
            let (kind, field) = if entry_trigger == "session_open" {
                (crate::session_evaluation::BoundaryKind::Open, "open")
            } else {
                (crate::session_evaluation::BoundaryKind::Close, "close")
            };
            let override_hhmm = trigger_node.and_then(|node| read_string(&node.data, field));
            let trigger_id = trigger_node.map(|node| node.id.as_str()).unwrap_or("");
            let key = context
                .event_key(
                    &context.job_id,
                    &context.symbol,
                    trigger_id,
                    kind,
                    override_hhmm.as_deref(),
                )
                .ok();
            if key.as_ref().is_some_and(|key| {
                state
                    .get(&format!("__n2_session_event::{key}"))
                    .and_then(Value::as_bool)
                    .unwrap_or(false)
            }) {
                return false;
            }
            context
                .boundary_due(kind, override_hhmm.as_deref())
                .unwrap_or(false)
        }
        _ => true, // bar_close: evaluate every completed bar
    }
}

fn legacy_bar_cycle_entrypoints(plan: &RuntimeGraphPlan) -> HashSet<String> {
    plan.entrypoints
        .iter()
        .filter(|entrypoint| {
            matches!(
                entrypoint.trigger.as_str(),
                "bar_close" | "session_open" | "session_close"
            )
        })
        .map(|entrypoint| entrypoint.id.clone())
        .collect()
}

fn exact_event_entrypoints(
    plan: &RuntimeGraphPlan,
    event: &RuntimeGraphEvent,
) -> Result<HashSet<String>, String> {
    if !matches!(
        event.kind.as_str(),
        "bar_close"
            | "quote_tick"
            | "session_open"
            | "session_close"
            | "order_fill"
            | "position_closed"
    ) {
        tracing::warn!(event = %event.kind, "unsupported graph evaluation event");
        return Err("지원하지 않는 평가 시점입니다".to_string());
    }
    let matching = plan
        .entrypoints
        .iter()
        .filter(|entrypoint| entrypoint.trigger == event.kind)
        .filter(|entrypoint| {
            event
                .entrypoint_id
                .as_deref()
                .map_or(true, |id| entrypoint.id == id)
        })
        .map(|entrypoint| entrypoint.id.clone())
        .collect::<HashSet<_>>();
    if let Some(entrypoint_id) = event.entrypoint_id.as_deref() {
        if matching.is_empty() {
            tracing::warn!(event = %event.kind, entrypoint_id, "graph event does not match entrypoint");
            return Err("평가 시점이 전략의 시작 단계와 맞지 않습니다".to_string());
        }
    }
    Ok(matching)
}

fn action_trigger_ancestors(plan: &RuntimeGraphPlan, action_id: &str) -> HashSet<String> {
    let mut triggers = HashSet::new();
    let mut seen = HashSet::new();
    let mut pending = VecDeque::from([action_id.to_string()]);
    while let Some(node_id) = pending.pop_front() {
        if !seen.insert(node_id.clone()) {
            continue;
        }
        if plan
            .nodes
            .get(&node_id)
            .map(|node| node.kind == "trigger")
            .unwrap_or(false)
        {
            triggers.insert(node_id);
            continue;
        }
        if let Some(edges) = plan.incoming.get(&node_id) {
            pending.extend(
                edges
                    .iter()
                    .filter(|edge| edge.branch.as_deref() != Some("loop"))
                    .map(|edge| edge.source.clone()),
            );
        }
    }
    triggers
}

fn action_entry_allowed_on_legacy_bar(
    plan: &RuntimeGraphPlan,
    action_id: &str,
    active_entrypoints: &HashSet<String>,
    candles: &[Candle],
    state: &BTreeMap<String, Value>,
    session_context: Option<&crate::session_evaluation::SessionEvaluationContext>,
) -> bool {
    let ancestors = action_trigger_ancestors(plan, action_id);
    let candidates = plan.entrypoints.iter().filter(|entrypoint| {
        active_entrypoints.contains(&entrypoint.id)
            && (ancestors.is_empty() || ancestors.contains(&entrypoint.id))
    });
    candidates.into_iter().any(|entrypoint| {
        let trigger_node = plan.nodes.get(&entrypoint.id);
        entry_trigger_allows_bar(
            &entrypoint.trigger,
            trigger_node,
            candles,
            state,
            session_context,
        )
    })
}

fn due_session_event_updates(
    plan: &RuntimeGraphPlan,
    active_entrypoints: &HashSet<String>,
    state: &BTreeMap<String, Value>,
    context: Option<&crate::session_evaluation::SessionEvaluationContext>,
) -> BTreeMap<String, Value> {
    let Some(context) = context else {
        return BTreeMap::new();
    };
    let mut updates = BTreeMap::new();
    for entrypoint in &plan.entrypoints {
        if !active_entrypoints.contains(&entrypoint.id)
            || !matches!(
                entrypoint.trigger.as_str(),
                "session_open" | "session_close"
            )
        {
            continue;
        }
        let Some(node) = plan.nodes.get(&entrypoint.id) else {
            continue;
        };
        let (kind, field) = if entrypoint.trigger == "session_open" {
            (crate::session_evaluation::BoundaryKind::Open, "open")
        } else {
            (crate::session_evaluation::BoundaryKind::Close, "close")
        };
        let override_hhmm = read_string(&node.data, field);
        let Ok(key) = context.event_key(
            &context.job_id,
            &context.symbol,
            &entrypoint.id,
            kind,
            override_hhmm.as_deref(),
        ) else {
            continue;
        };
        let state_key = format!("__n2_session_event::{key}");
        if state
            .get(&state_key)
            .and_then(Value::as_bool)
            .unwrap_or(false)
        {
            continue;
        }
        if context
            .boundary_due(kind, override_hhmm.as_deref())
            .unwrap_or(false)
        {
            updates.insert(state_key, Value::Bool(true));
        }
    }
    updates
}

/// Resolve the price an exit rule measures against. The builder can choose between
/// three anchors for stop-loss / take-profit:
/// - `first_entry`: the original entry price of the episode (survives scale-ins)
/// - `avg_entry` (default): the current volume-weighted average (`entry_price`)
/// - `episode_peak` / `peak`: the highest price seen since entry
fn anchor_base_price(node: &RuntimeGraphNode, state: &BTreeMap<String, Value>) -> Option<f64> {
    let anchor = read_string(&node.data, "anchor").unwrap_or_else(|| "avg_entry".to_string());
    match anchor.as_str() {
        "first_entry" => state_f64(state, "first_entry_price"),
        "episode_peak" | "peak" => state_f64(state, "highest_since_entry"),
        _ => state_f64(state, "entry_price"),
    }
}

/// ATR frozen at entry. Prefers the stamped state value; otherwise recomputes the
/// Wilder ATR at the entry bar (or the latest bar when no entry time is known).
/// Warm-up / NaN / `<= 0` yields `None` so a rule never fires on a bogus ATR.
fn entry_atr_for_period(
    state: &BTreeMap<String, Value>,
    key: &str,
    candles: &[Candle],
    period: usize,
) -> Option<f64> {
    if let Some(value) = state_f64(state, key).filter(|v| v.is_finite() && *v > 0.0) {
        return Some(value);
    }
    let end = match state_f64(state, STATE_ENTRY_TIME) {
        Some(entry_time) => {
            let entry_ts = entry_time as i64;
            candles.iter().rposition(|bar| bar.ts <= entry_ts)?
        }
        None => candles.len().checked_sub(1)?,
    };
    latest_atr(&candles[..=end], period)
}

/// One R (initial risk per share) behind `take_profit.basis = r_multiple`.
fn one_r_per_share(
    state: &BTreeMap<String, Value>,
    candles: &[Candle],
    risk: &RuntimeRiskSettings,
    base_price: f64,
) -> Option<f64> {
    let one_r = if let Some(rule) = risk.stop_loss_atr {
        entry_atr_for_period(state, STATE_ENTRY_ATR, candles, rule.period).map(|a| a * rule.multiplier)
    } else {
        let pct = risk.stop_loss_pct.filter(|v| v.is_finite() && *v > 0.0)?;
        match risk.stop_loss_basis {
            StopLossBasis::EntryPct => Some(base_price * pct / 100.0),
            StopLossBasis::EquityPct => {
                let qty = state_f64(state, "position_qty").filter(|v| *v > 0.0)?;
                let equity = state_f64(state, "account_equity").filter(|v| *v > 0.0)?;
                Some(equity * pct / 100.0 / qty)
            }
        }
    };
    one_r.filter(|v| v.is_finite() && *v > 0.0)
}

/// `reentry_cooldown` / `max_scale_in_count` entry gates. Only ever blocks a buy-side
/// action; exits are never routed through here.
fn entry_gate_block(
    risk: &RuntimeRiskSettings,
    candles: &[Candle],
    state: &BTreeMap<String, Value>,
) -> Option<String> {
    let flat = state
        .get("position_state")
        .and_then(Value::as_str)
        .map(|s| s == "flat")
        .unwrap_or(true);
    if flat {
        let rule = risk.reentry_cooldown?;
        let key = if rule.loss_only { STATE_LAST_LOSS_EXIT_TIME } else { STATE_LAST_EXIT_TIME };
        let exit_ts = state_f64(state, key)?.floor() as i64;
        let elapsed = candles.iter().filter(|bar| bar.ts > exit_ts).count() as u64;
        if elapsed < rule.bars {
            return Some(format!("REENTRY_COOLDOWN: {elapsed}/{} bars since last exit", rule.bars));
        }
        None
    } else {
        let limit = risk.max_scale_in_count?;
        let count = state_f64(state, STATE_SCALE_IN_COUNT).unwrap_or(0.0);
        if count >= limit as f64 {
            return Some(format!("MAX_SCALE_IN_COUNT: {count}/{limit} scale-ins used"));
        }
        None
    }
}

fn evaluate_risk_node(
    node: &RuntimeGraphNode,
    candles: &[Candle],
    state: &BTreeMap<String, Value>,
    risk: &RuntimeRiskSettings,
) -> bool {
    let Some(candle) = latest_candle(candles) else {
        return false;
    };
    let close = candle.close;
    let position_state = state
        .get("position_state")
        .and_then(Value::as_str)
        .unwrap_or("flat");
    if position_state == "flat" {
        return false;
    }
    let rule = read_string(&node.data, "rule").unwrap_or_else(|| "stop_loss".to_string());
    match rule.as_str() {
        "stop_loss" => {
            let Some(base_price) = anchor_base_price(node, state) else {
                return false;
            };
            if let Some(rule) = risk.stop_loss_atr {
                let Some(atr) = entry_atr_for_period(state, STATE_ENTRY_ATR, candles, rule.period) else {
                    return false;
                };
                return close <= base_price - atr * rule.multiplier;
            }
            let Some(percent) = risk
                .stop_loss_pct
                .filter(|value| value.is_finite() && *value >= 0.0)
            else {
                return false;
            };
            match risk.stop_loss_basis {
                StopLossBasis::EntryPct => close <= base_price * (1.0 - percent / 100.0),
                StopLossBasis::EquityPct => {
                    // 미실현 손실액이 **총자본의 N%** 에 닿으면 청산한다.
                    // 종목 비중이 작으면 같은 하락률이어도 안 터진다 — 계좌
                    // 관점의 손실 한도다.
                    //
                    // 수량·자본을 모르면(실행 문맥 밖) 판정할 수 없으므로
                    // 발동시키지 않는다 — 모르면서 자르는 쪽이 더 나쁘다.
                    let Some(qty) = state_f64(state, "position_qty").filter(|v| *v > 0.0) else {
                        return false;
                    };
                    let Some(equity) = state_f64(state, "account_equity").filter(|v| *v > 0.0)
                    else {
                        return false;
                    };
                    let loss = (base_price - close) * qty;
                    loss > 0.0 && loss >= equity * percent / 100.0
                }
            }
        }
        "take_profit" => {
            let Some(base_price) = anchor_base_price(node, state) else {
                return false;
            };
            if let Some(rule) = risk.take_profit_atr {
                let Some(atr) = entry_atr_for_period(state, STATE_ENTRY_TP_ATR, candles, rule.period) else {
                    return false;
                };
                return close >= base_price + atr * rule.multiplier;
            }
            if let Some(multiple) = risk.take_profit_r_multiple {
                let Some(one_r) = one_r_per_share(state, candles, risk, base_price) else {
                    return false;
                };
                return close >= base_price + multiple * one_r;
            }
            let Some(percent) = risk
                .take_profit_pct
                .filter(|value| value.is_finite() && *value >= 0.0)
            else {
                return false;
            };
            close >= base_price * (1.0 + percent / 100.0)
        }
        "trailing_stop" => {
            let Some(highest_since_entry) = state_f64(state, "highest_since_entry") else {
                return false;
            };
            if let Some(rule) = risk.trailing_stop_atr {
                // Warm-up / NaN / non-positive ATR never fires.
                let Some(atr) = latest_atr(candles, rule.period) else {
                    return false;
                };
                return close <= highest_since_entry - atr * rule.multiplier;
            }
            let Some(percent) = risk
                .trailing_stop_pct
                .filter(|value| value.is_finite() && *value >= 0.0)
            else {
                return false;
            };
            close <= highest_since_entry * (1.0 - percent / 100.0)
        }
        "break_even" => {
            // 본전 이동: 고점이 진입가 × (1 + pct) 이상 도달해 이익보호가 발동한 뒤에는
            // 가격이 진입가까지 되돌아오면 청산(승자를 손실로 만들지 않음).
            let Some(base_price) = anchor_base_price(node, state) else {
                return false;
            };
            let Some(percent) = risk
                .break_even_pct
                .filter(|value| value.is_finite() && *value >= 0.0)
            else {
                return false;
            };
            let Some(highest_since_entry) = state_f64(state, "highest_since_entry") else {
                return false;
            };
            highest_since_entry >= base_price * (1.0 + percent / 100.0) && close <= base_price
        }
        "time_stop" => {
            // Exit once the position has been held for at least `max_bars` bars.
            // Bars held is derived from the immutable candle history relative to the
            // stored `entry_time`, so the result is independent of how often the
            // engine polls (a watch-bot may evaluate many times per bar).
            let Some(entry_time) = state_f64(state, "entry_time") else {
                return false;
            };
            let positive = |value: f64| value.is_finite() && value >= 1.0;
            let max_bars = node
                .data
                .get("max_bars")
                .and_then(value_as_f64)
                .filter(|v| positive(*v))
                .or(risk.time_stop_max_bars.map(|v| v as f64));
            let max_days = node
                .data
                .get("max_days")
                .and_then(value_as_f64)
                .filter(|v| positive(*v))
                .or(risk.time_stop_max_days.map(|v| v as f64));
            let entry_ts = entry_time as i64;
            // Bars held counts completed bars strictly after the entry bar, so
            // `max_bars = N` exits after N bars have followed the entry bar.
            let bars_hit = max_bars.is_some_and(|max| {
                candles.iter().filter(|bar| bar.ts > entry_ts).count() as f64 >= max
            });
            let days_hit = max_days.is_some_and(|max| {
                let Some(entry_date) = super::expression::session_trading_date(entry_ts, state) else {
                    return false;
                };
                let days = candles
                    .iter()
                    .filter(|bar| bar.ts > entry_ts)
                    .filter_map(|bar| super::expression::session_trading_date(bar.ts, state))
                    .filter(|date| *date > entry_date)
                    .collect::<std::collections::BTreeSet<_>>();
                days.len() as f64 >= max
            });
            bars_hit || days_hit
        }
        "time_window_guard" => {
            // Force an exit when the current bar falls outside the allowed trading
            // window (e.g. flatten before the close). With no bounds configured the
            // guard never fires.
            let after = read_string(&node.data, "after");
            let before = read_string(&node.data, "before");
            if after.is_none() && before.is_none() {
                return false;
            }
            let now = minutes_of_day_selected(candle.ts, state);
            !within_time_window(now, after.as_deref(), before.as_deref())
        }
        _ => false,
    }
}

fn evaluate_trading_window_flow(node: &RuntimeGraphNode, state: &BTreeMap<String, Value>) -> bool {
    let position_state = state
        .get("position_state")
        .and_then(Value::as_str)
        .unwrap_or("flat");
    let mut allowed_states = read_string_list(&node.data, "position_states");
    if let Some(single_state) = read_string(&node.data, "position_state") {
        allowed_states.push(single_state);
    }
    if allowed_states.is_empty() {
        return position_state != "flat";
    }
    allowed_states.iter().any(|value| value == position_state)
}

/// A cooldown flow gate passes once `bars` bars have elapsed since entry (a
/// post-entry cooldown — e.g. "do not scale in / re-act again for N bars after the
/// entry"). Bars elapsed is derived from the immutable candle history relative to the
/// stored `entry_time`, like `time_stop`, so it is independent of polling frequency.
/// While flat (no entry) or with no `bars` configured the gate passes.
fn evaluate_cooldown_flow(
    node: &RuntimeGraphNode,
    candles: &[Candle],
    state: &BTreeMap<String, Value>,
) -> bool {
    let bars = node
        .data
        .get("bars")
        .and_then(value_as_f64)
        .filter(|value| value.is_finite() && *value >= 1.0);
    let Some(bars) = bars else {
        return true;
    };
    let Some(entry_time) = state_f64(state, "entry_time") else {
        return true;
    };
    let entry_ts = entry_time as i64;
    let bars_elapsed = candles.iter().filter(|bar| bar.ts >= entry_ts).count();
    bars_elapsed as f64 >= bars
}

struct EvalSession<'a> {
    plan: &'a RuntimeGraphPlan,
    candles: &'a [Candle],
    series_context: Option<&'a RuntimeSeriesContext>,
    /// Preview settlement axis plus original source labels for scoped calculations.
    replay_alignment: Option<(&'a [Candle], &'a RuntimeSeriesContext)>,
    /// Shared, read-only indicator cache. The cache is a pure function of
    /// (plan, candles, series_context) — never of `state` — so every session of
    /// one evaluation cycle shares a single borrowed instance instead of
    /// rebuilding + deep-cloning it per state pass.
    indicator_cache: &'a HashMap<String, Vec<f64>>,
    state: &'a BTreeMap<String, Value>,
    fundamentals: &'a BTreeMap<String, f64>,
    active_entrypoints: &'a HashSet<String>,
    memo: HashMap<String, NodeEvaluation>,
    /// Opt-in; `None` on every backtest / replay / state pass (no cost).
    explain: Option<&'a mut ExplainCollector>,
}

impl<'a> EvalSession<'a> {
    fn new(
        plan: &'a RuntimeGraphPlan,
        candles: &'a [Candle],
        series_context: Option<&'a RuntimeSeriesContext>,
        indicator_cache: &'a HashMap<String, Vec<f64>>,
        state: &'a BTreeMap<String, Value>,
        fundamentals: &'a BTreeMap<String, f64>,
        active_entrypoints: &'a HashSet<String>,
    ) -> Self {
        Self {
            plan,
            candles,
            series_context,
            replay_alignment: None,
            indicator_cache,
            state,
            fundamentals,
            active_entrypoints,
            memo: HashMap::new(),
            explain: None,
        }
    }

    fn edge_reaches_target(&mut self, source: &NodeEvaluation, branch: Option<&str>) -> bool {
        match branch.unwrap_or("default") {
            "true" => source.reached
                && match source.tri_state {
                    Some(tri) => tri == Some(true),
                    None => source.predicate == Some(true),
                },
            "false" => source.reached
                && match source.tri_state {
                    Some(tri) => tri == Some(false),
                    None => source.predicate == Some(false),
                },
            "loop" => false,
            _ => source.reached,
        }
    }

    fn input_reached(&mut self, node_id: &str) -> Result<bool, String> {
        let Some(edges) = self.plan.incoming.get(node_id).cloned() else {
            return Ok(true);
        };
        let mut reached = false;
        for edge in edges {
            let source = self.evaluate_node(&edge.source)?;
            if self.edge_reaches_target(&source, edge.branch.as_deref()) {
                reached = true;
            }
        }
        Ok(reached)
    }

    fn predicate_inputs(&mut self, node_id: &str) -> Result<Vec<bool>, String> {
        let Some(edges) = self.plan.incoming.get(node_id).cloned() else {
            return Ok(Vec::new());
        };
        let mut results = Vec::new();
        for edge in edges {
            if edge.branch.as_deref() == Some("loop") {
                continue;
            }
            let source = self.evaluate_node(&edge.source)?;
            if source.reached {
                if let Some(value) = source.predicate {
                    results.push(value);
                }
            }
        }
        Ok(results)
    }

    /// Kleene inputs of a logic group: every reached source contributes its three-valued
    /// result (`None` = unknown). Sources without one (flow/risk nodes) contribute their boolean.
    fn tri_inputs(&mut self, node_id: &str) -> Result<Vec<Option<bool>>, String> {
        let Some(edges) = self.plan.incoming.get(node_id).cloned() else {
            return Ok(Vec::new());
        };
        let mut results = Vec::new();
        for edge in edges {
            if edge.branch.as_deref() == Some("loop") {
                continue;
            }
            let source = self.evaluate_node(&edge.source)?;
            if source.reached {
                if let Some(tri) = source.tri_state {
                    results.push(tri);
                } else if let Some(value) = source.predicate {
                    results.push(Some(value));
                }
            }
        }
        Ok(results)
    }

    fn evaluate_node(&mut self, node_id: &str) -> Result<NodeEvaluation, String> {
        if let Some(cached) = self.memo.get(node_id) {
            return Ok(cached.clone());
        }
        let Some(node) = self.plan.nodes.get(node_id) else {
            return Ok(NodeEvaluation::default());
        };
        let reached = if node.kind == "trigger" {
            self.active_entrypoints.contains(node_id)
        } else {
            self.input_reached(node_id)?
        };

        let evaluation = match node.kind.as_str() {
            "trigger" => NodeEvaluation {
                reached,
                predicate: None,
                tri_state: None,
            },
            "condition" => {
                let mode =
                    read_string(&node.data, "mode").unwrap_or_else(|| "condition".to_string());
                if mode == "logic_group" {
                    let inputs = self.tri_inputs(node_id)?;
                    let logic =
                        read_string(&node.data, "logic").unwrap_or_else(|| "AND".to_string());
                    // An empty group is unknown, so NOT(empty group) stays unknown (never true).
                    let base = if logic.eq_ignore_ascii_case("OR") {
                        kleene_or(inputs)
                    } else {
                        kleene_and(inputs)
                    };
                    let negate = node.data.get("negate").and_then(Value::as_bool) == Some(true);
                    let tri = base.map(|value| value ^ negate);
                    NodeEvaluation {
                        reached,
                        predicate: Some(tri == Some(true)),
                        tri_state: Some(tri),
                    }
                } else {
                    let tri = if reached {
                        let mut trace = self.explain.is_some().then(ConditionTrace::default);
                        let outcome = evaluate_scoped_condition_tri(
                            node,
                            self.plan,
                            self.candles,
                            self.indicator_cache,
                            self.state,
                            self.series_context,
                            self.fundamentals,
                            self.replay_alignment,
                            trace.as_mut(),
                        );
                        if let (Some(collector), Some(trace)) = (self.explain.as_deref_mut(), trace) {
                            collector.record_trace(&node.id, &node.title, outcome.clone(), trace);
                        }
                        outcome.map_err(|error| {
                            format!("조건 노드 {} 평가 실패: {error}", node.id)
                        })?
                    } else {
                        if let Some(collector) = self.explain.as_deref_mut() {
                            collector.record_unreached(&node.id, &node.title);
                        }
                        Some(false)
                    };
                    NodeEvaluation {
                        reached,
                        predicate: Some(tri == Some(true)),
                        tri_state: Some(tri),
                    }
                }
            }
            "flow" => {
                let flow = read_string(&node.data, "flow").unwrap_or_else(|| "if".to_string());
                let predicate = match flow.as_str() {
                    "if" => {
                        // OR of incoming predicates (any branch true).
                        let inputs = self.predicate_inputs(node_id)?;
                        Some(inputs.into_iter().any(|value| value))
                    }
                    "gate" => {
                        // AND gate: pass only when every incoming predicate is true.
                        let inputs = self.predicate_inputs(node_id)?;
                        Some(inputs.iter().all(|value| *value))
                    }
                    "parallel" => Some(true), // fan-out: pass through to every branch
                    "merge" => {
                        // Join: pass when any incoming branch is true, or when it is a
                        // purely structural merge with no predicate inputs.
                        let inputs = self.predicate_inputs(node_id)?;
                        Some(inputs.is_empty() || inputs.into_iter().any(|value| value))
                    }
                    "trading_window" => Some(evaluate_trading_window_flow(node, self.state)),
                    "cooldown" => Some(evaluate_cooldown_flow(node, self.candles, self.state)),
                    _ => None,
                };
                NodeEvaluation { reached, predicate, tri_state: None }
            }
            "risk" => {
                let predicate = if reached {
                    Some(evaluate_risk_node(
                        node,
                        self.candles,
                        self.state,
                        &self.plan.risk,
                    ))
                } else {
                    Some(false)
                };
                NodeEvaluation { reached, predicate, tri_state: None }
            }
            _ => NodeEvaluation {
                reached,
                predicate: None,
                tri_state: None,
            },
        };
        self.memo.insert(node_id.to_string(), evaluation.clone());
        Ok(evaluation)
    }
}

fn node_state_write_value(
    node: &RuntimeGraphNode,
    candles: &[Candle],
    state: &BTreeMap<String, Value>,
    params: &BTreeMap<String, Value>,
    indicator_cache: &HashMap<String, Vec<f64>>,
    fundamentals: &BTreeMap<String, f64>,
) -> Result<Option<(String, Value)>, String> {
    if node.kind != "state" {
        return Ok(None);
    }
    let Some(variable) = read_string(&node.data, "variable") else {
        return Ok(None);
    };
    let state_action = read_string(&node.data, "state_action").unwrap_or_default();
    let expression = if state_action == "write" {
        read_string(&node.data, "write_expression")
    } else if let Some(raw_state) = read_string(&node.data, "state") {
        Some(format!(r#""{}""#, raw_state))
    } else {
        None
    };
    let Some(expression) = expression else {
        return Ok(None);
    };
    // "stamp_once" write mode: only write while the variable is still empty
    // (null/unset). Once it holds a value the write is skipped on later passes, so
    // it stays frozen until a reset node writes it back to null. This lets a builder
    // freeze e.g. a breakout anchor at the first occurrence without hand-writing a
    // `state.x ?? ...` guard around every write.
    if read_string(&node.data, "write_mode").as_deref() == Some("stamp_once")
        && state
            .get(&variable)
            .map(|existing| !existing.is_null())
            .unwrap_or(false)
    {
        return Ok(None);
    }
    let value = eval_to_value(
        &expression,
        &ExpressionContext {
            candles,
            state,
            params,
            indicator_series: indicator_cache,
            fundamentals,
            cursor: candles.len().saturating_sub(1),
        },
    )?;
    Ok(Some((variable, value)))
}

fn collect_action_state_updates(
    plan: &RuntimeGraphPlan,
    action_id: &str,
    candles: &[Candle],
    base_state: &BTreeMap<String, Value>,
    indicator_cache: &HashMap<String, Vec<f64>>,
    fundamentals: &BTreeMap<String, f64>,
) -> Result<BTreeMap<String, Value>, String> {
    let mut overlay = base_state.clone();
    let mut updates = BTreeMap::new();
    let mut queue = VecDeque::from([action_id.to_string()]);
    let mut seen = HashSet::new();

    while let Some(node_id) = queue.pop_front() {
        if !seen.insert(node_id.clone()) {
            continue;
        }
        let Some(edges) = plan.outgoing.get(&node_id) else {
            continue;
        };
        for edge in edges {
            // `loop` edges are followed here so a "트레이딩 구간 -> ... -> loop back"
            // graph can re-apply its `state` writes within the same bar. This is safe
            // because (a) the `seen` set below makes the traversal terminate on the
            // first revisit, and (b) this function only ever applies `state` node
            // writes — it never emits buy/sell intents. Order-flow traversal still
            // drops `loop` edges (see `edge_reaches_target` / `predicate_inputs`), so
            // honoring them for state never produces a repeated order.
            let Some(target) = plan.nodes.get(&edge.target) else {
                continue;
            };
            if let Some((variable, value)) = node_state_write_value(
                target,
                candles,
                &overlay,
                &plan.params,
                indicator_cache,
                fundamentals,
            )? {
                overlay.insert(variable.clone(), value.clone());
                updates.insert(variable, value);
            }
            if target.kind != "risk" {
                queue.push_back(target.id.clone());
            }
        }
    }

    Ok(updates)
}

/// Among same-side actions that fired on a bar, a full exit/entry takes precedence
/// over a partial `scale_out`/`scale_in`: if any `Full`-size action is present pick
/// it, otherwise fall back to the first (deterministic by id order).
fn pick_preferred_action<'a>(
    actions: &'a [RuntimeGraphNode],
    params: &BTreeMap<String, Value>,
) -> Option<&'a RuntimeGraphNode> {
    actions
        .iter()
        .find(|action| read_order_size(&action.data, params) == GraphOrderSize::Full)
        .or_else(|| actions.first())
}

fn merge_state_patch(
    target: &mut BTreeMap<String, Value>,
    updates: &BTreeMap<String, Value>,
) -> bool {
    let mut changed = false;
    for (key, value) in updates {
        if target.get(key) != Some(value) {
            target.insert(key.clone(), value.clone());
            changed = true;
        }
    }
    changed
}

#[cfg(test)]
pub fn evaluate_graph_plan_with_context(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
) -> Result<RuntimeGraphSignal, String> {
    // The indicator cache depends only on (plan, candles, series_context), all of
    // which are constant for this call — build it once and share it across every
    // state pass + the final order pass.
    let indicator_cache = build_indicator_cache(plan, candles, series_context);
    let active_entrypoints = legacy_bar_cycle_entrypoints(plan);
    evaluate_graph_plan_with_prepared_cache_internal(
        plan,
        row,
        candles,
        series_context,
        fundamentals,
        &indicator_cache,
        &active_entrypoints,
        &BTreeMap::new(),
        true,
        None,
        None,
        false,
    )
}

pub fn evaluate_graph_plan_with_session_context(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    session_context: &crate::session_evaluation::SessionEvaluationContext,
    dry_run: bool,
) -> Result<RuntimeGraphSignal, String> {
    let indicator_cache = build_indicator_cache(plan, candles, series_context);
    let active_entrypoints = legacy_bar_cycle_entrypoints(plan);
    evaluate_graph_plan_with_prepared_cache_internal(
        plan,
        row,
        candles,
        series_context,
        fundamentals,
        &indicator_cache,
        &active_entrypoints,
        &BTreeMap::new(),
        true,
        Some(session_context),
        None,
        dry_run,
    )
}

#[cfg(test)]
fn evaluate_graph_plan_for_event_with_context(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    event: &RuntimeGraphEvent,
) -> Result<RuntimeGraphSignal, String> {
    let indicator_cache = build_indicator_cache(plan, candles, series_context);
    let active_entrypoints = exact_event_entrypoints(plan, event)?;
    evaluate_graph_plan_with_prepared_cache_internal(
        plan,
        row,
        candles,
        series_context,
        fundamentals,
        &indicator_cache,
        &active_entrypoints,
        &event.values,
        false,
        None,
        None,
        false,
    )
}

pub fn evaluate_graph_plan_for_event_with_session_context(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    event: &RuntimeGraphEvent,
    session_context: &crate::session_evaluation::SessionEvaluationContext,
    dry_run: bool,
) -> Result<RuntimeGraphSignal, String> {
    let indicator_cache = build_indicator_cache(plan, candles, series_context);
    let active_entrypoints = exact_event_entrypoints(plan, event)?;
    evaluate_graph_plan_with_prepared_cache_internal(
        plan,
        row,
        candles,
        series_context,
        fundamentals,
        &indicator_cache,
        &active_entrypoints,
        &event.values,
        false,
        Some(session_context),
        None,
        dry_run,
    )
}

/// Evaluate a graph plan against a prepared indicator cache. The cache must map
/// each alias to a series whose entries at indices `<= candles.len() - 1` are
/// supplied by ReplayIndicatorCache (including U35 completion visibility) — series
/// MAY be longer than `candles` (replay precompute over the full range); every
/// cache read in the interpreter and expression evaluator is cursor-bounded, so
/// trailing entries beyond the current bar are never observed.
#[cfg(test)]
pub(crate) fn evaluate_graph_plan_with_prepared_cache(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    indicator_cache: &HashMap<String, Vec<f64>>,
) -> Result<RuntimeGraphSignal, String> {
    evaluate_graph_plan_with_prepared_cache_and_session(
        plan, row, candles, series_context, fundamentals, indicator_cache, None,
    )
}

/// Preview replay with the selected-session context of the evaluated bar. Preview is a
/// paper evaluation, so an unknown calendar does not block (known-closed still does).
pub(crate) fn evaluate_graph_plan_with_prepared_cache_and_session(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    indicator_cache: &HashMap<String, Vec<f64>>,
    session_context: Option<&crate::session_evaluation::SessionEvaluationContext>,
) -> Result<RuntimeGraphSignal, String> {
    // This wrapper is preview-only. Direct price operands also need the U35
    // completion axis; indicator/benchmark calculations retain original labels
    // in ReplayIndicatorCache so exact timestamp intersections stay intact.
    let replay_context = series_context.map(|context| {
        if !context.series.keys().any(|r| consumed_index_year(&r.target, &r.timeframe)) {
            return Cow::Borrowed(context);
        }
        let mut context = context.clone();
        for (series_ref, rows) in &mut context.series {
            if consumed_index_year(&series_ref.target, &series_ref.timeframe) {
                for row in rows {
                    row.ts = crate::history_cache::index_year_visible_at(row.ts);
                }
            }
        }
        Cow::Owned(context)
    });
    let series_context = replay_context.as_deref();
    let active_entrypoints = legacy_bar_cycle_entrypoints(plan);
    evaluate_graph_plan_with_prepared_cache_internal(
        plan,
        row,
        candles,
        series_context,
        fundamentals,
        indicator_cache,
        &active_entrypoints,
        &BTreeMap::new(),
        true,
        session_context,
        None,
        session_context.is_some(),
    )
}

/// Calendar-aligned preview entrypoint; live evaluation remains unchanged.
/// Original bar labels drive all evaluation/state time semantics. Settlement
/// timestamps are only the cutoff/alignment axis for auxiliary reads.
#[cfg(test)]
pub(crate) fn evaluate_graph_plan_with_visibility(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    decisions: &[Candle],
    original: (&[Candle], &RuntimeSeriesContext),
    visible: &RuntimeSeriesContext,
    cache: &HashMap<String, Vec<f64>>,
) -> Result<RuntimeGraphSignal, String> {
    evaluate_graph_plan_with_visibility_and_session(plan, row, decisions, original, visible, cache, None)
}

pub(crate) fn evaluate_graph_plan_with_visibility_and_session(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    decisions: &[Candle],
    original: (&[Candle], &RuntimeSeriesContext),
    visible: &RuntimeSeriesContext,
    cache: &HashMap<String, Vec<f64>>,
    session_context: Option<&crate::session_evaluation::SessionEvaluationContext>,
) -> Result<RuntimeGraphSignal, String> {
    evaluate_graph_plan_with_prepared_cache_internal(
        plan, row, original.0, Some(visible), &BTreeMap::new(), cache,
        &legacy_bar_cycle_entrypoints(plan), &BTreeMap::new(), true, session_context,
        Some((decisions, original.1)),
        session_context.is_some(),
    )
}

fn evaluate_graph_plan_with_prepared_cache_internal(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    indicator_cache: &HashMap<String, Vec<f64>>,
    active_entrypoints: &HashSet<String>,
    event_values: &BTreeMap<String, Value>,
    legacy_bar_cycle: bool,
    session_context: Option<&crate::session_evaluation::SessionEvaluationContext>,
    replay_alignment: Option<(&[Candle], &RuntimeSeriesContext)>,
    dry_run: bool,
) -> Result<RuntimeGraphSignal, String> {
    evaluate_graph_plan_inner(
        plan, row, candles, series_context, fundamentals, indicator_cache, active_entrypoints,
        event_values, legacy_bar_cycle, session_context, replay_alignment, dry_run, None,
    )
}

/// The final order pass of a live watch-bot evaluation with an Explain record.
/// The record is returned even when the evaluation fails, so an erroring condition
/// stays visible. Indicators are read from the evaluation's own cache (no recompute).
#[allow(clippy::too_many_arguments)]
pub fn evaluate_graph_plan_with_session_context_explained(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    session_context: &crate::session_evaluation::SessionEvaluationContext,
    dry_run: bool,
    evaluated_len: usize,
) -> (Result<RuntimeGraphSignal, String>, SignalExplain) {
    let indicator_cache = build_indicator_cache(plan, candles, series_context);
    let active_entrypoints = legacy_bar_cycle_entrypoints(plan);
    explained_evaluation(
        plan, row, candles, series_context, fundamentals, &indicator_cache, &active_entrypoints,
        &BTreeMap::new(), true, Some(session_context), dry_run, evaluated_len,
    )
}

#[allow(clippy::too_many_arguments)]
pub fn evaluate_graph_plan_for_event_with_session_context_explained(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    event: &RuntimeGraphEvent,
    session_context: &crate::session_evaluation::SessionEvaluationContext,
    dry_run: bool,
    evaluated_len: usize,
) -> (Result<RuntimeGraphSignal, String>, SignalExplain) {
    let indicator_cache = build_indicator_cache(plan, candles, series_context);
    match exact_event_entrypoints(plan, event) {
        Ok(active_entrypoints) => explained_evaluation(
            plan, row, candles, series_context, fundamentals, &indicator_cache, &active_entrypoints,
            &event.values, false, Some(session_context), dry_run, evaluated_len,
        ),
        Err(error) => {
            let explain = SignalExplain {
                evaluated_bar_ts: evaluated_bar(candles, evaluated_len).map(|c| c.ts),
                signal_action: "hold".to_string(),
                signal_reason: error.clone(),
                ..SignalExplain::default()
            };
            (Err(error), explain)
        }
    }
}

/// The bar the evaluation judged: the last of the first `evaluated_len` candles.
fn evaluated_bar(candles: &[Candle], evaluated_len: usize) -> Option<&Candle> {
    candles.get(evaluated_len.min(candles.len()).checked_sub(1)?)
}

#[allow(clippy::too_many_arguments)]
fn explained_evaluation(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    indicator_cache: &HashMap<String, Vec<f64>>,
    active_entrypoints: &HashSet<String>,
    event_values: &BTreeMap<String, Value>,
    legacy_bar_cycle: bool,
    session_context: Option<&crate::session_evaluation::SessionEvaluationContext>,
    dry_run: bool,
    evaluated_len: usize,
) -> (Result<RuntimeGraphSignal, String>, SignalExplain) {
    let mut collector = ExplainCollector {
        primary_index: evaluated_len.min(candles.len()).checked_sub(1),
        ..Default::default()
    };
    let outcome = evaluate_graph_plan_inner(
        plan, row, candles, series_context, fundamentals, indicator_cache, active_entrypoints,
        event_values, legacy_bar_cycle, session_context, None, dry_run, Some(&mut collector),
    );
    // Conditions that were judged or blocked keep their verdict; guard-blocked ones are errors,
    // and every other condition node (also behind a failed one) is shown as unreached.
    record_guard_blocked_conditions(plan, &mut collector);
    let mut remaining = plan
        .nodes
        .values()
        .filter(|node| node.kind == "condition")
        .filter(|node| read_string(&node.data, "mode").as_deref() != Some("logic_group"))
        .filter(|node| !collector.has(&node.id))
        .map(|node| (node.id.clone(), node.title.clone()))
        .collect::<Vec<_>>();
    remaining.sort();
    for (id, title) in remaining {
        collector.record_unreached(&id, &title);
    }
    let (signal_action, signal_reason) = match &outcome {
        Ok(signal) => (
            match signal.action {
                Action::Buy => "buy",
                Action::Sell => "sell",
                Action::Hold => "hold",
            }
            .to_string(),
            signal.reason.clone(),
        ),
        Err(error) => ("hold".to_string(), error.clone()),
    };
    let explain = SignalExplain {
        evaluated_bar_ts: evaluated_bar(candles, evaluated_len).map(|c| c.ts),
        signal_action,
        signal_reason,
        conditions: collector.conditions,
        indicators: collector.indicators,
    };
    let outcome = outcome.map(|mut signal| {
        signal.explain = Some(explain.clone());
        signal
    });
    (outcome, explain)
}

#[allow(clippy::too_many_arguments)]
fn evaluate_graph_plan_inner(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    fundamentals: &BTreeMap<String, f64>,
    indicator_cache: &HashMap<String, Vec<f64>>,
    active_entrypoints: &HashSet<String>,
    event_values: &BTreeMap<String, Value>,
    legacy_bar_cycle: bool,
    session_context: Option<&crate::session_evaluation::SessionEvaluationContext>,
    replay_alignment: Option<(&[Candle], &RuntimeSeriesContext)>,
    dry_run: bool,
    mut explain: Option<&mut ExplainCollector>,
) -> Result<RuntimeGraphSignal, String> {
    if active_entrypoints.is_empty() {
        return Ok(RuntimeGraphSignal {
            action: Action::Hold,
            size: GraphOrderSize::Full,
            position_adjustment: false,
            protective_risk_exit: false,
            reason: "이 평가 시점에 해당하는 조건 없음".to_string(),
            immediate_state_updates: BTreeMap::new(),
            post_fill_state_updates: BTreeMap::new(),
            explain: None,
        });
    }
    let mut effective_state = plan.state_defaults.clone();
    for (key, value) in &row.graph_state {
        effective_state.insert(key.clone(), value.clone());
    }
    for (key, value) in event_values {
        effective_state.insert(format!("event.{key}"), value.clone());
    }
    if let Some(context) = session_context {
        context.apply_expression_state(&mut effective_state);
    }
    // The prepared/plain caches are built without the session selection. When the
    // evaluation carries a US session, re-resolve only the session-dependent
    // `opening_range_*` aliases from the current visible prefix.
    let session_indicator_cache =
        session_opening_range_cache(plan, candles, series_context, &effective_state, indicator_cache, replay_alignment);
    let indicator_cache = session_indicator_cache.as_ref().unwrap_or(indicator_cache);
    let session_guard_cache = session_time_window_guard_cache(
        plan, candles, series_context, &effective_state, indicator_cache, replay_alignment,
    );
    let indicator_cache = session_guard_cache.as_ref().unwrap_or(indicator_cache);
    if let Some(collector) = explain.as_mut() {
        collect_indicator_values(plan, candles, series_context, indicator_cache, collector);
    }
    let mut actions = plan
        .nodes
        .values()
        .filter(|node| node.kind == "action")
        .cloned()
        .collect::<Vec<_>>();
    actions.sort_by(|left, right| left.id.cmp(&right.id));

    let mut triggered_buys = Vec::new();
    let mut triggered_sells = Vec::new();
    let mut entry_block_reason = None;
    // Session events are consumed once even when no downstream condition or
    // order matches. Their lifetime is independent from order success.
    let mut immediate_state_updates =
        due_session_event_updates(plan, active_entrypoints, &effective_state, session_context);
    for _ in 0..MAX_GRAPH_STATE_PASSES {
        let mut state_session = EvalSession::new(
            plan,
            candles,
            series_context,
            indicator_cache,
            &effective_state,
            fundamentals,
            active_entrypoints,
        );
        state_session.replay_alignment = replay_alignment;
        let mut pass_updates = BTreeMap::new();

        for action in &actions {
            let kind = read_string(&action.data, "action").unwrap_or_default();
            if kind != "set_state" || !state_session.evaluate_node(&action.id)?.reached {
                continue;
            }
            let mut overlay = effective_state.clone();
            overlay.extend(pass_updates.clone());
            let updates = collect_action_state_updates(
                plan,
                &action.id,
                candles,
                &overlay,
                indicator_cache,
                fundamentals,
            )?;
            pass_updates.extend(updates);
        }

        if pass_updates.is_empty() {
            break;
        }
        merge_state_patch(&mut effective_state, &pass_updates);
        immediate_state_updates.extend(pass_updates);
    }

    let mut session = EvalSession::new(
        plan,
        candles,
        series_context,
        indicator_cache,
        &effective_state,
        fundamentals,
        active_entrypoints,
    );

    session.replay_alignment = replay_alignment;
    #[allow(clippy::needless_option_as_deref)]
    {
        session.explain = explain.as_deref_mut();
    }
    let mut entry_error: Option<String> = None;
    for action in &actions {
        let kind = read_string(&action.data, "action").unwrap_or_default();
        if kind == "set_state" {
            continue;
        }
        let reached = match session.evaluate_node(&action.id) {
            Ok(evaluation) => evaluation.reached,
            // An entry path whose expression fails must not block an
            // independently reached protective exit; it fails the cycle below
            // when no exit fires.
            Err(error) if matches!(kind.as_str(), "buy" | "scale_in") => {
                entry_error.get_or_insert(error);
                continue;
            }
            Err(error) => return Err(error),
        };
        if !reached {
            continue;
        }
        match kind.as_str() {
            "buy" | "scale_in" => {
                if let Some(reason) = entry_gate_block(&plan.risk, candles, &effective_state) {
                    entry_block_reason = Some(reason);
                    continue;
                }
                let calendar_allows = match session_context.map(|context| context.entry_allowed_for_evaluation(dry_run)) {
                    Some(Err(reason)) => {
                        entry_block_reason = Some(reason);
                        false
                    }
                    _ => true,
                };
                if calendar_allows
                    && (!legacy_bar_cycle
                        || action_entry_allowed_on_legacy_bar(
                            plan,
                            &action.id,
                            active_entrypoints,
                            candles,
                            &effective_state,
                            session_context,
                        ))
                {
                    triggered_buys.push(action.clone());
                }
            }
            "sell" | "scale_out" => triggered_sells.push(action.clone()),
            _ => {}
        }
    }
    if let Some(error) = entry_error {
        if triggered_sells.is_empty() {
            return Err(error);
        }
    }
    // Conditions no action path reached still get a verdict (unreached / judged).
    if session.explain.is_some() {
        let mut unvisited = plan
            .nodes
            .values()
            .filter(|node| node.kind == "condition")
            .filter(|node| read_string(&node.data, "mode").as_deref() != Some("logic_group"))
            .map(|node| node.id.clone())
            .collect::<Vec<_>>();
        unvisited.sort();
        for id in unvisited {
            // A failing node is already recorded as `error`; its propagation is not needed here.
            let _ = session.evaluate_node(&id);
        }
    }
    // Classify only risk predicates that actually reached a triggered SELL.
    // This preserves graph reachability and the risk node's original anchor.
    let mut risk_reasons = HashMap::new();
    let mut protective_sells = HashSet::new();
    for action in &triggered_sells {
        for edge in plan.incoming.get(&action.id).into_iter().flatten() {
            let Some(node) = plan.nodes.get(&edge.source).filter(|n| n.kind == "risk") else { continue; };
            if edge.branch.as_deref() != Some("true")
                || session.evaluate_node(&node.id)?.predicate != Some(true) { continue; }
            // Protective exits (loss limit, profit protection, trailing, holding-period cap,
            // trading-window flatten) win over a simultaneous buy. `take_profit` is
            // deliberately excluded from that precedence: it is a strategy profit-taking
            // signal, not a defensive/forced exit, so a simultaneous buy still holds.
            let rule = read_string(&node.data, "rule").unwrap_or_else(|| "stop_loss".to_string());
            // Every risk rule (take profit included) is a protective exit of a held position
            // and therefore exempt from the activation gate.
            if matches!(
                rule.as_str(),
                "stop_loss" | "take_profit" | "trailing_stop" | "break_even" | "time_stop" | "time_window_guard"
            ) {
                protective_sells.insert(action.id.clone());
            }
            let reason = match rule.as_str() {
                "stop_loss" => "STOP_LOSS",
                "break_even" => "BREAK_EVEN",
                "trailing_stop" => "TRAILING_STOP",
                "time_stop" => "TIME_STOP",
                "time_window_guard" => "TIME_WINDOW_GUARD",
                _ => continue,
            };
            risk_reasons.entry(action.id.clone()).or_insert(reason);
        }
    }
    drop(session);

    if !immediate_state_updates.is_empty() {
        effective_state.extend(immediate_state_updates.clone());
    }

    let full_risk_sells = triggered_sells.iter()
        .filter(|action| risk_reasons.contains_key(&action.id)).cloned().collect::<Vec<_>>();
    if !triggered_buys.is_empty() && !triggered_sells.is_empty() && full_risk_sells.is_empty() {
        return Ok(RuntimeGraphSignal {
            action: Action::Hold,
            size: GraphOrderSize::Full,
            position_adjustment: false,
            protective_risk_exit: false,
            reason: "매수·매도 조건 동시 충족 — 주문 안 함".to_string(),
            immediate_state_updates,
            post_fill_state_updates: BTreeMap::new(),
            explain: None,
        });
    }

    if let Some(action) = pick_preferred_action(&full_risk_sells, &plan.params)
        .or_else(|| pick_preferred_action(&triggered_sells, &plan.params)) {
        let size = read_order_size(&action.data, &plan.params);
        let position_adjustment =
            read_string(&action.data, "action").as_deref() == Some("scale_out");
        let mut post_fill_state_updates = collect_action_state_updates(
            plan,
            &action.id,
            candles,
            &effective_state,
            indicator_cache,
            fundamentals,
        )?;
        // Only a full exit closes the position and clears the entry timestamp so a
        // later re-entry starts its own `time_stop` clock. A partial `scale_out`
        // leaves the position (and therefore `entry_time`) intact. (Builtin sync also
        // clears this when the row actually goes flat.)
        if size == GraphOrderSize::Full {
            post_fill_state_updates.insert("entry_time".to_string(), Value::Null);
            if plan.risk.stop_loss_atr.is_some() {
                post_fill_state_updates.insert(STATE_ENTRY_ATR.to_string(), Value::Null);
            }
            if plan.risk.take_profit_atr.is_some() {
                post_fill_state_updates.insert(STATE_ENTRY_TP_ATR.to_string(), Value::Null);
            }
            if plan.risk.reentry_cooldown.is_some() {
                if let Some(candle) = latest_candle(candles) {
                    // Provisional (signal-time close); the executor overwrites it with the real fill.
                    let loss = state_f64(&effective_state, STATE_ENTRY_PRICE)
                        .is_some_and(|entry| candle.close < entry);
                    post_fill_state_updates
                        .insert(STATE_LAST_EXIT_TIME.to_string(), Value::from(candle.ts));
                    post_fill_state_updates.insert(
                        STATE_LAST_LOSS_EXIT_TIME.to_string(),
                        if loss { Value::from(candle.ts) } else { Value::Null },
                    );
                }
            }
        }
        return Ok(RuntimeGraphSignal {
            action: Action::Sell,
            size,
            position_adjustment,
            protective_risk_exit: protective_sells.contains(&action.id),
            reason: risk_reasons.get(&action.id).map_or_else(|| format!("청산 조건 충족: {}", action.title), |reason| (*reason).to_string()),
            immediate_state_updates,
            post_fill_state_updates,
            explain: None,
        });
    }
    if let Some(action) = pick_preferred_action(&triggered_buys, &plan.params) {
        let size = read_order_size(&action.data, &plan.params);
        let position_adjustment =
            read_string(&action.data, "action").as_deref() == Some("scale_in");
        let mut post_fill_state_updates = collect_action_state_updates(
            plan,
            &action.id,
            candles,
            &effective_state,
            indicator_cache,
            fundamentals,
        )?;
        // Stamp the entry bar only on a fresh entry (position currently flat) so the
        // `time_stop` clock measures from the first fill, not from later pyramiding.
        let is_fresh_entry = effective_state
            .get("position_state")
            .and_then(Value::as_str)
            .map(|state| state == "flat")
            .unwrap_or(true);
        if is_fresh_entry {
            if let Some(candle) = latest_candle(candles) {
                post_fill_state_updates.insert("entry_time".to_string(), Value::from(candle.ts));
                if let Some(rule) = plan.risk.stop_loss_atr {
                    post_fill_state_updates.insert(
                        STATE_ENTRY_ATR.to_string(),
                        latest_atr(candles, rule.period).map_or(Value::Null, Value::from),
                    );
                }
                if let Some(rule) = plan.risk.take_profit_atr {
                    post_fill_state_updates.insert(
                        STATE_ENTRY_TP_ATR.to_string(),
                        latest_atr(candles, rule.period).map_or(Value::Null, Value::from),
                    );
                }
            }
        }
        return Ok(RuntimeGraphSignal {
            action: Action::Buy,
            size,
            position_adjustment,
            protective_risk_exit: false,
            reason: format!("진입 조건 충족: {}", action.title),
            immediate_state_updates,
            post_fill_state_updates,
            explain: None,
        });
    }

    let reason = if let Some(reason) = entry_block_reason {
        reason
    } else if immediate_state_updates.is_empty() {
        "신호 없음".to_string()
    } else {
        "상태만 갱신 — 주문 없음".to_string()
    };
    Ok(RuntimeGraphSignal {
        action: Action::Hold,
        size: GraphOrderSize::Full,
        position_adjustment: false,
        protective_risk_exit: false,
        reason,
        immediate_state_updates,
        post_fill_state_updates: BTreeMap::new(),
        explain: None,
    })
}

/// One strategy indicator over the whole candle range, for the chart overlay.
pub(crate) struct ChartIndicatorLine {
    pub node_id: String,
    pub title: String,
    pub indicator_id: String,
    pub output: String,
    pub values: Vec<f64>,
}

/// Every plottable indicator node of `plan` over `candles`, computed by the same
/// `build_indicator_cache_tail` the watch bot evaluates with (full range, no tail
/// shortcut). Only base-series (`self` at the evaluated timeframe) indicators are
/// returned: an auxiliary series / benchmark needs a loaded series context that this
/// read-only path deliberately does not fetch, and a base-candle fallback would plot a
/// wrong line.
pub(crate) fn chart_indicator_lines(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    base_timeframe: &str,
    market: Option<crate::indicator_context::EvalMarket>,
    state: Option<&BTreeMap<String, Value>>,
) -> Vec<ChartIndicatorLine> {
    chart_indicator_lines_with_investor_flow(plan, candles, base_timeframe, market, state, None)
}

pub(crate) fn chart_indicator_lines_with_investor_flow(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    base_timeframe: &str,
    market: Option<crate::indicator_context::EvalMarket>,
    state: Option<&BTreeMap<String, Value>>,
    investor_flow: Option<Vec<super::model::RuntimeInvestorFlowRow>>,
) -> Vec<ChartIndicatorLine> {
    let context = RuntimeSeriesContext {
        base_timeframe: base_timeframe.to_string(),
        market,
        investor_flow,
        ..Default::default()
    };
    let cache = build_indicator_cache_tail(plan, candles, Some(&context), state, false);
    let mut nodes = plan.nodes.values().filter(|node| node.kind == "indicator").collect::<Vec<_>>();
    nodes.sort_by(|a, b| a.id.cmp(&b.id));
    nodes
        .into_iter()
        .filter_map(|node| {
            let alias = read_string(&node.data, "alias")?;
            let indicator_id = read_string(&node.data, "indicator_id")?;
            let series_ref = node_series_ref(node, base_timeframe);
            if series_ref.target != "self"
                || series_ref.timeframe != base_timeframe
                || super::model::is_benchmark_indicator_id(&indicator_id)
            {
                return None;
            }
            Some(ChartIndicatorLine {
                node_id: node.id.clone(),
                title: node.title.clone(),
                output: read_string(&node.data, "output").unwrap_or_else(|| "value".to_string()),
                values: cache.get(&alias)?.clone(),
                indicator_id,
            })
        })
        .collect()
}

/// Last-bar value of every indicator node, straight from the evaluation's cache.
fn collect_indicator_values(
    plan: &RuntimeGraphPlan,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    indicator_cache: &HashMap<String, Vec<f64>>,
    collector: &mut ExplainCollector,
) {
    let base_timeframe = series_context.map(|c| c.base_timeframe.as_str()).unwrap_or("1d");
    let mut nodes = plan.nodes.values().filter(|node| node.kind == "indicator").collect::<Vec<_>>();
    nodes.sort_by(|a, b| a.id.cmp(&b.id));
    for node in nodes {
        let Some(alias) = read_string(&node.data, "alias") else { continue };
        let series_ref = node_series_ref(node, base_timeframe);
        // A base-series indicator is read at the bar the conditions judge (the closed bar when
        // a forming bar is appended); any other series keeps the base axis' last position.
        let primary = series_ref.target == "self" && series_ref.timeframe == base_timeframe;
        let value = collector
            .primary_index
            .filter(|_| primary)
            .or(candles.len().checked_sub(1))
            .and_then(|at| indicator_cache.get(&alias)?.get(at).copied())
            .and_then(super::explain::finite);
        collector.indicators.push(ExplainIndicatorValue {
            node_id: node.id.clone(),
            title: node.title.clone(),
            indicator_id: read_string(&node.data, "indicator_id").unwrap_or_default(),
            series_target: series_ref.target,
            series_timeframe: series_ref.timeframe,
            value,
        });
    }
}

/// Conditions the C1 observation guard turned into inert nodes are errors, not "unmet".
fn record_guard_blocked_conditions(plan: &RuntimeGraphPlan, collector: &mut ExplainCollector) {
    let mut blocked = plan
        .nodes
        .values()
        .filter(|node| node.data.get(c1_observation::BLOCKED_KIND_KEY).and_then(Value::as_str) == Some("condition"))
        .filter(|node| read_string(&node.data, "mode").as_deref() != Some("logic_group"))
        .filter(|node| !collector.has(&node.id))
        .map(|node| (node.id.clone(), node.title.clone()))
        .collect::<Vec<_>>();
    blocked.sort();
    for (id, title) in blocked {
        collector.record_trace(
            &id,
            &title,
            Err("필요한 관측 자료를 쓸 수 없어 이 조건을 평가하지 못했습니다".to_string()),
            ConditionTrace::default(),
        );
    }
}

#[cfg(test)]
#[path = "s1c1_tests.rs"]
mod s1c1_tests;

#[cfg(test)]
#[path = "indicator_chain_tests.rs"]
mod indicator_chain_tests;

#[cfg(test)]
pub fn evaluate_graph_plan(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
) -> Result<RuntimeGraphSignal, String> {
    evaluate_graph_plan_with_context(plan, row, candles, None, &BTreeMap::new())
}

#[cfg(test)]
pub fn evaluate_graph_plan_for_event(
    plan: &RuntimeGraphPlan,
    row: &WatchBotStockRuntime,
    candles: &[Candle],
    event: &RuntimeGraphEvent,
) -> Result<RuntimeGraphSignal, String> {
    evaluate_graph_plan_for_event_with_context(plan, row, candles, None, &BTreeMap::new(), event)
}

#[cfg(test)]
#[path = "interpreter_tests.rs"]
mod test_suite;

#[cfg(test)]
#[path = "u2_tests.rs"]
mod u2_tests;

#[cfg(test)]
#[path = "s2_tests.rs"]
mod s2_tests;

#[cfg(test)]
#[path = "u3_tests.rs"]
mod u3_tests;

#[cfg(test)]
#[path = "candlestick_tests.rs"]
mod candlestick_tests;

#[cfg(test)]
#[path = "candlestick_u10b_tests.rs"]
mod candlestick_u10b_tests;

#[cfg(test)]
#[path = "candlestick_u10c_tests.rs"]
mod candlestick_u10c_tests;
#[cfg(test)]
#[path = "candlestick_u10d_tests.rs"]
mod candlestick_u10d_tests;
#[cfg(test)]
#[path = "candlestick_u10e_tests.rs"]
mod candlestick_u10e_tests;

#[cfg(test)]
#[path = "u5_tests.rs"]
mod u5_tests;

#[cfg(test)]
#[path = "investor_flow_tests.rs"]
mod investor_flow_tests;

#[cfg(test)]
#[path = "u9_f1_tests.rs"]
mod u9_f1_tests;

#[cfg(test)]
#[path = "u11_wts_tests.rs"]
mod u11_wts_tests;

#[cfg(test)]
#[path = "w134_p2_tests.rs"]
mod w134_p2_tests;

#[cfg(test)]
#[path = "explain_tests.rs"]
mod explain_tests;
