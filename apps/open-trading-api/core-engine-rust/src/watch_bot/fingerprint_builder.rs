//! BuilderState -> contract document for fingerprinting. Mirrors the existing
//! frontend buildYamlStrategy; never hashes editor state or substitutes an AST.
use serde_json::{json, Map, Value};

fn items(v: &Value) -> &[Value] { v.as_array().map(Vec::as_slice).unwrap_or(&[]) }
fn fields(v: &Value, mapping: &str) -> Value {
    let mut out = Map::new();
    for pair in mapping.split_whitespace() {
        let (to, from) = pair.split_once(':').unwrap_or((pair, pair));
        if let Some(value) = v.get(from).filter(|v| !v.is_null()) { out.insert(to.into(), value.clone()); }
    }
    Value::Object(out)
}
fn operand(v: &Value) -> Value {
    match v["type"].as_str().unwrap_or("") {
        "indicator" => v["indicatorAlias"].as_str().unwrap_or("").into(),
        "price" => v["priceField"].as_str().unwrap_or("close").into(),
        "fundamental" => format!("fund.{}", v["fundamentalField"].as_str().unwrap_or("per")).into(),
        "session" => format!("session.{}", v["sessionField"].as_str().unwrap_or("high")).into(),
        "event" => format!("event.{}", v["eventField"].as_str().unwrap_or("side")).into(),
        _ => v.get("value").cloned().unwrap_or(json!(0)),
    }
}
fn condition(c: &Value, candles: &[Value]) -> Value {
    let left = &c["left"];
    let candle = if c["isCandlestick"] == true { c["candlestickAlias"].as_str() }
        else { left["indicatorAlias"].as_str().filter(|a| candles.iter().any(|i| i["alias"] == *a)) };
    let mut out = if let Some(alias) = candle {
        let signal = c["candlestickSignal"].as_str().unwrap_or_else(|| match (c["operator"].as_str(), c["right"]["value"].as_i64()) {
            (Some("greater_than"), Some(0)) => "bullish", (Some("less_than"), Some(0)) => "bearish", _ => "detected",
        });
        json!({"candlestick": alias, "signal": signal})
    } else {
        let mut out = fields(c, "operator compare_scalar:compareScalar compare_operation:compareOperation");
        out["indicator"] = operand(left);
        out[if c["rhsKey"] == "value" { "value" } else { "compare_to" }] = operand(&c["right"]);
        for (key, side) in [("output", "left"), ("compare_output", "right")] {
            if let Some(output) = c[side]["indicatorOutput"].as_str().filter(|s| *s != "value") { out[key] = output.into(); }
        }
        out
    };
    if let Some(scope) = c.get("candleScope").filter(|v| v.is_object()) {
        let mapped = fields(scope, "series_target:seriesTarget series_timeframe:timeframe candle_reference:reference");
        out.as_object_mut().unwrap().extend(mapped.as_object().unwrap().clone());
        if scope["reference"].as_str().is_some_and(|s| s == "closed_offset" || s.starts_with('$'))
            || scope["offsetBars"].as_str().is_some_and(|s| s.contains('$')) {
            if let Some(offset) = scope.get("offsetBars") { out["candle_offset_bars"] = offset.clone(); }
        }
    }
    if let Some(action) = c.get("stageAction").filter(|v| v["type"] != "none") {
        let mapped = fields(action, "action:type sizing_basis:sizingBasis sizing_value:value");
        out.as_object_mut().unwrap().extend(mapped.as_object().unwrap().clone());
    }
    out
}

pub(super) fn document(s: &Value) -> Result<Value, String> {
    let algorithm = &s["algorithm"];
    let mut strategy = json!({"builder_mode": algorithm["builderMode"], "params": {}, "indicators": [], "candlesticks": []});
    for param in items(&algorithm["runtimeParams"]) {
        let name = param["name"].as_str().ok_or("전략 파라미터 이름이 비어 있습니다")?;
        strategy["params"][name] = fields(param, "default:defaultValue type options min max step");
    }
    if !items(&algorithm["stateVariables"]).is_empty() || s.get("stateScope").is_some() {
        strategy["state"] = json!({"scope": s["stateScope"], "variables": items(&algorithm["stateVariables"]).iter().map(|v| fields(v, "name value_type:valueType initial_value:initialValue scope")).collect::<Vec<_>>()});
    }
    let graph = &algorithm["graph"];
    let mut nodes = items(&graph["nodes"]).to_vec();
    let mut edges = items(&graph["edges"]).to_vec();
    let mut entrypoints = items(&graph["entrypoints"]).to_vec();
    if entrypoints.is_empty() {
        // Same legacy hydration as build_plan_from_builder_state.
        entrypoints = nodes.iter().filter(|n| n["kind"] == "trigger").map(|n| json!({"id": n["id"], "trigger": n["data"]["trigger"]})).collect();
    }
    if algorithm["builderMode"] == "stage_builder" {
        nodes = entrypoints.iter().map(|e| nodes.iter().find(|n| n["id"] == e["id"] && n["kind"] == "trigger").cloned().unwrap_or_else(|| json!({"id": e["id"], "kind": "trigger", "data": {"mode": "trigger", "trigger": e["trigger"]}}))).collect();
        edges.clear();
    }
    strategy["graph"] = json!({"entry_trigger": entrypoints.first().map(|e| e["trigger"].clone()).unwrap_or_else(|| graph["entryTrigger"].clone()), "entrypoints": entrypoints, "nodes": nodes, "edges": edges});
    // The runtime indicator registry identifies candlestick primitives too.
    let mut indicators = Vec::new();
    let mut candles = Vec::new();
    for i in items(&s["indicators"]) {
        let id = i["indicatorId"].as_str().unwrap_or("");
        if crate::candlestick::warmup(id).is_some() || crate::candlestick::native_warmup(id).is_some() {
            candles.push(fields(i, "id:indicatorId alias"));
        } else {
            let mut item = fields(i, "id:indicatorId alias params output");
            if matches!(id, "beta" | "alpha") { item["benchmark_target"] = i["benchmarkTarget"].as_str().filter(|s| !s.is_empty()).unwrap_or("auto").into(); }
            indicators.push(item);
        }
    }
    for stage in ["entry", "trading", "exit"] {
        if stage == "trading" && items(&s[stage]["conditions"]).is_empty() { continue; }
        strategy[stage] = json!({"logic": s[stage]["logic"].as_str().unwrap_or(if stage == "exit" {"OR"} else {"AND"}), "conditions": items(&s[stage]["conditions"]).iter().map(|c| condition(c, &candles)).collect::<Vec<_>>()});
    }
    strategy["indicators"] = indicators.into();
    strategy["candlesticks"] = candles.into();
    let sizing = &s["positionSizing"];
    if sizing["enabled"] == true {
        if sizing["fixedCash"].as_f64().is_some_and(|n| n.is_finite() && n > 0.0) {
            let basis = sizing.get("declaredBasis").filter(|v| !v.is_null()).cloned().unwrap_or_else(|| json!("fixed_cash"));
            let value = sizing.get("declaredValue").filter(|v| !v.is_null()).cloned().unwrap_or_else(|| sizing["fixedCash"].clone());
            strategy["position_sizing"] = json!({"basis": basis, "value": value, "fixed_cash": sizing["fixedCash"]});
        } else if sizing["value"].as_f64().is_some_and(|n| n.is_finite() && n > 0.0) {
            let mut ps = fields(sizing, "basis value");
            if sizing["basis"].as_str().and_then(crate::parser::normalization::canonical_sizing_basis) == Some("atr_risk") {
                if let Some(p) = sizing.get("atrPeriod").filter(|v| !v.is_null()) { ps["atr_period"] = p.clone(); }
                if let Some(m) = sizing.get("atrMultiplier").filter(|v| !v.is_null()) { ps["atr_multiplier"] = m.clone(); }
            }
            strategy["position_sizing"] = ps;
        }
    }
    // O1: 전략 주문 유형은 실행 의미를 바꾸므로 지문에 들어간다(생략 = 키 없음, 기존 지문 불변).
    if !s["strategyOrder"].is_null() { strategy["order"] = s["strategyOrder"].clone(); }
    let mut risk = json!({"max_position_size": s["maxPositionSize"], "max_daily_buys_per_symbol": s["risk"]["maxDailyBuysPerSymbol"]});
    for (name, source, mapping) in [
        ("stop_loss", "stopLoss", "enabled percent basis"),
        ("take_profit", "takeProfit", "enabled percent basis"),
        ("trailing_stop", "trailingStop", "enabled percent basis bull_percent:bullPercent activation_profit_pct:activationProfitPct"),
        ("break_even", "breakEven", "enabled percent basis"),
        ("time_stop", "timeStop", "enabled force_exit_at_hhmm:forceExitAtHhmm"),
        ("entry_window", "entryWindow", "enabled allow_entry_after_hhmm:allowEntryAfterHhmm allow_entry_before_hhmm:allowEntryBeforeHhmm allow_overnight:allowOvernight"),
        ("profit_protect", "profitProtect", "enabled activation_profit_pct:activationProfitPct protect_profit_pct:protectProfitPct"),
        ("regime_guard", "regimeGuard", "enabled bull_floor:bullFloor regime_lookback:regimeLookback rsi_period:rsiPeriod trend_period:trendPeriod bull_sell_fraction:bullSellFraction"),
    ] {
        let block = &s["risk"][source];
        let declared = s["riskDeclaredKeys"].get(name);
        if block["enabled"] != true && declared.is_none() { continue; }
        let mut mapped = fields(block, mapping);
        mapped.as_object_mut().unwrap().retain(|key, value| {
            let explicit = declared.is_some_and(|keys| items(keys).iter().any(|k| k == key));
            key == "enabled" || explicit || (block["enabled"] == true && (key != "basis" || (name == "stop_loss" && value == "equity_pct")))
        });
        risk[name] = mapped;
    }
    Ok(json!({"version": "1.2", "strategy": strategy, "risk": risk, "watch_bot": s["watchBot"]}))
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn o1_strategy_order_is_part_of_the_builder_fingerprint_only_when_set() {
        let plain = document(&json!({})).unwrap();
        assert!(plain["strategy"].get("order").is_none());
        let with = document(&json!({"strategyOrder": {"type": "limit", "time_in_force": "DAY"}})).unwrap();
        assert_eq!(with["strategy"]["order"], json!({"type": "limit", "time_in_force": "DAY"}));
        let digest = |doc| super::super::fingerprint::document_digest(doc, &Default::default(), "1d", "regular");
        assert_ne!(digest(plain).unwrap_or_default(), digest(with).unwrap_or_default());
    }

    #[test]
    fn builder_f10_frontend_save_matches_watch_bot_fingerprint() {
        let frontend = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../strategy_builder/frontend");
        let output = std::process::Command::new("node").current_dir(frontend)
            .args(["--conditions=import", "--import", "tsx", "src/lib/builder/testdata/fingerprint-roundtrip.ts"])
            .output().expect("run the frontend importer and serializer (npm ci required)");
        assert!(output.status.success(), "{}", String::from_utf8_lossy(&output.stderr));
        let rows: Vec<Value> = serde_json::from_slice(&output.stdout).unwrap();
        assert!(!rows.is_empty());
        for row in rows {
            let builder = document(&row["state"]).unwrap();
            let digest = |doc| super::super::fingerprint::document_digest(doc, &Default::default(), "1d", "regular");
            match (digest(builder), digest(row["saved"].clone())) {
                (Ok(left), Ok(right)) => {
                    assert_eq!(left, right, "{}: frontend/Rust fingerprint", row["id"]);
                    println!("{}: frontend/Rust fingerprint match", row["id"]);
                }
                (Err(left), Err(right)) => {
                    assert_eq!(left, right, "{}: rejection preserved", row["id"]);
                    println!("{}: both fingerprint paths reject: {left}", row["id"]);
                }
                (left, right) => panic!("{}: {left:?} != {right:?}", row["id"]),
            }
        }
    }
}
