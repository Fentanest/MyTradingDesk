//! Minute reproducibility validation shared with the backtester (BT #108): a
//! minute strategy whose indicators cannot be reproduced identically from a
//! bounded input window is rejected before it can be saved or activated.
use std::collections::BTreeMap;

use serde_json::Value;

use crate::dsl::{Condition, Operand};
use crate::graph_runtime::model::{
    is_benchmark_indicator_id, node_series_ref, normalize_series_timeframe, RuntimeGraphNode,
    RuntimeGraphPlan,
};

use super::requirements;

fn minute_tf_minutes(timeframe: &str) -> Option<u64> {
    let tf = normalize_series_timeframe(timeframe, "1d");
    if !crate::indicator_context::is_intraday_timeframe(&tf) {
        return None;
    }
    let n = tf[..tf.len() - 1].parse::<u64>().ok()?;
    Some(if tf.ends_with('h') { n * 60 } else { n })
}

/// Warm-up of one indicator node. A chained indicator (`source` = another indicator's
/// alias) starts at its parent's first finite bar, so its requirement is
/// `required(parent) + required(self) - 1`, summed through the whole chain.
pub(crate) fn node_requirement(
    node: &RuntimeGraphNode,
    plan: &RuntimeGraphPlan,
    depth: usize,
) -> requirements::Checked<requirements::Requirement> {
    let text = |key: &str| node.data.get(key).and_then(Value::as_str);
    let params: BTreeMap<String, Value> = node
        .data
        .get("params")
        .and_then(Value::as_object)
        .map(|params| {
            params
                .iter()
                .map(|(k, v)| (k.clone(), crate::graph_runtime::interpreter::resolve_param_value(v, &plan.params)))
                .collect()
        })
        .unwrap_or_default();
    let mut own = requirements::builder(text("indicator_id").unwrap_or_default(), text("output").unwrap_or("value"), &params, 0)?;
    let Some(source) = params.get("source").and_then(Value::as_str).map(str::trim) else { return Ok(own) };
    if ["", "close", "open", "high", "low", "volume", "hl2", "hlc3", "ohlc4"]
        .contains(&source.to_ascii_lowercase().as_str())
    {
        return Ok(own);
    }
    let Some(parent) = plan
        .nodes
        .values()
        .find(|n| n.kind == "indicator" && n.data.get("alias").and_then(Value::as_str) == Some(source))
    else {
        return Ok(own);
    };
    if depth >= 32 {
        return Err(requirements::Unavailable::RequirementLimit);
    }
    let parent = node_requirement(parent, plan, depth + 1)?;
    own.bars = requirements::add(parent.bars, own.bars.saturating_sub(1))?;
    own.recursive |= parent.recursive;
    own.window_authority |= parent.window_authority;
    own.grouped |= parent.grouped;
    Ok(own)
}

/// Rejects a minute strategy whose indicators cannot be reproduced identically
/// from a bounded input window: `MAX_BARS` overflow, `higher_tf` groups longer
/// than the shortest trading day, and Legacy minute `obv`/`*_divergence`/
/// `higher_tf_*`, which carry no market context. Recursive indicators without a
/// convergence formula (`MinuteRule::Unconfirmed`) are refused here (WTS): the
/// backtester accepts them because its full history computes them.
/// Daily-and-above series are not checked (daily definitions are unchanged).
pub(crate) fn validate_minute_reproducibility(
    interval: &str,
    market: &str,
    venue: Option<&str>,
    conditions: [Option<&Condition>; 2],
    graph: Option<&RuntimeGraphPlan>,
) -> Result<(), String> {
    let line = if market.eq_ignore_ascii_case("us") {
        requirements::MinuteLine::Us
    } else {
        requirements::MinuteLine::kr(venue)
    };
    let check = |name: &str, params: &[f64], tf_min: u64, legacy: bool| -> Result<(), String> {
        let lower = name.to_ascii_lowercase();
        if legacy
            && (lower == "obv" || lower.contains("divergence") || lower.starts_with("higher_tf_"))
        {
            return Err(format!(
                "분봉 전략의 {lower}는 기존 방식(조건식) 전략에서 사용할 수 없습니다. 그래프 전략으로 만들어 주세요."
            ));
        }
        match requirements::minute_reproducibility_bars(&lower, params, line, tf_min) {
            Err(requirements::MinuteRule::Reject(reason)) => {
                Err(format!("MINUTE_REPRODUCIBILITY: {reason}"))
            }
            // Unlike the backtester (full history), a live bounded window cannot prove a
            // recursive indicator without a convergence formula: the watch bot would skip
            // every symbol every cycle, so save/start refuse it with the same reason.
            Err(requirements::MinuteRule::Unconfirmed) => Err(format!(
                "MINUTE_REPRODUCIBILITY: 분봉 {lower}는 과거 봉 한도로 같은 값을 재현할 수 없어(수렴 범위 미확인) 사용할 수 없습니다."
            )),
            Ok(_) => Ok(()),
        }
    };
    if let Some(tf_min) = minute_tf_minutes(interval) {
        for condition in conditions.into_iter().flatten() {
            for expr in &condition.exprs {
                for operand in [&expr.left, &expr.right] {
                    if let Operand::Indicator { name, params } = operand {
                        check(name, params, tf_min, true)?;
                    }
                }
            }
        }
    }
    let Some(plan) = graph else { return Ok(()) };
    for node in plan.nodes.values().filter(|node| node.kind == "indicator") {
        let series = node_series_ref(node, &normalize_series_timeframe(interval, "1d"));
        let Some(tf_min) = minute_tf_minutes(&series.timeframe) else { continue };
        let id = node.data.get("indicator_id").and_then(Value::as_str).unwrap_or_default();
        if is_benchmark_indicator_id(id) || id == "price_source" {
            continue;
        }
        let output = node.data.get("output").and_then(Value::as_str).unwrap_or("value");
        let named: BTreeMap<String, Value> = node
            .data
            .get("params")
            .and_then(Value::as_object)
            .map(|params| {
                params
                    .iter()
                    .map(|(k, v)| (k.clone(), crate::graph_runtime::interpreter::resolve_param_value(v, &plan.params)))
                    .collect()
            })
            .unwrap_or_default();
        let Some(resolved) = crate::indicator_map::resolve_indicator(id, output, &named) else { continue };
        if matches!(resolved.name.as_str(), "open" | "high" | "low" | "close" | "volume" | "change") {
            continue;
        }
        check(&resolved.name, &resolved.params, tf_min, false)?;
    }
    Ok(())
}

