//! SPL-S7B-F1 (U11 F12, WTS): the five sizing/job-policy cases through the watch-bot decision
//! chain used by `evaluation.rs` — graph signal → job entry window / force exit
//! (`helpers::is_*_at_minutes`) → `desired_order_for_signal` (job sizing) →
//! `evaluation::protection_order_decision` → entry-window BUY block. Fixture expectations are
//! kept as written; a case whose WTS result differs is a finding, not a new expectation.
use super::*;
use crate::graph_runtime::interpreter;
use serde_json::{json, Value};
use std::collections::BTreeMap;

type Trade = (i64, &'static str, u64, String);

/// Preserve fixture job field presence; YAML supplies omitted defaults.
fn job_config(case: &Value) -> WatchBotJobConfig {
    let mut config = json!({"id": case["id"], "name": "f12", "strategy_name": "f12"});
    if !matches!(case["id"].as_str(), Some("risk_percent" | "fixed_cash_cap")) {
        config["quantity_per_trade"] = case["quantity"].clone();
    }
    for key in ["risk", "auto_sell", "entry_allowed_after_hhmm", "entry_allowed_before_hhmm", "force_exit_at_hhmm", "allow_overnight"] {
        if let Some(value) = case["job"].get(key) {
            config[key] = value.clone();
        }
    }
    serde_json::from_value(config).unwrap()
}

fn run_case(spec: &Value, case: &Value) -> Vec<Trade> {
    let mut doc = spec["base_document"].clone();
    doc["risk"] = case["risk"].clone();
    for (key, target) in [("sizing", "position_sizing"), ("watch_bot", "")] {
        if !case[key].is_null() {
            if target.is_empty() { doc[key] = case[key].clone(); } else { doc["strategy"][target] = case[key].clone(); }
        }
    }
    let strategy = crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap()).unwrap();
    let config = job_config(case);
    let runtime = super::decision::runtime_from_strategy(&strategy, &config).unwrap();
    let super::decision::ResolvedJobRuntime::Graph(plan) = &runtime else { panic!("graph expected") };
    let start = spec["start_ts"].as_i64().unwrap(); // 2026-07-01 09:00 KST, 1m bars
    let mut row = WatchBotStockRuntime::default();
    row.graph_state = BTreeMap::from([("position_state".into(), json!("flat"))]);
    let (mut candles, mut trades, mut holding, mut cash) = (Vec::new(), Vec::new(), 0u64, 1000u64);
    for (i, price) in case["prices"].as_array().unwrap().iter().enumerate() {
        let close = price.as_f64().unwrap();
        candles.push(crate::candle::Candle::new(start + i as i64 * 60, close, close, close, close, 1000.0));
        if let Some(peak) = row.graph_state.get_mut("highest_since_entry") {
            *peak = json!(peak.as_f64().unwrap().max(close));
        }
        let signal = interpreter::evaluate_graph_plan(&plan, &row, &candles).unwrap();
        let minutes = 9 * 60 + i as u32;
        let entry_window_open = plan.risk.policy.entry_open(minutes);
        let force_exit_due = !plan.risk.policy.allow_overnight
            && plan.risk.policy.force_exit.is_some_and(|force| minutes >= force);
        let sizing = PositionSizingSnapshot {
            basis: "purchase".into(), holding_eval_amount: holding * close as u64, holding_purchase_amount: 0,
            holding_basis_amount: 0, total_basis_amount: 1000, available_cash: cash,
            holding_ratio_pct: Some(0.0), estimated_unit_amount: close as u64,
        };
        let order_config = super::effective_policy::order_config(&config, &runtime, &sizing, WatchBotMoney::KRW, None, None);
        let decision = desired_order_for_signal(&order_config, None, &signal.action, holding, 0, Some(&sizing), signal.size,
            None, signal.position_adjustment, 0, WatchBotMoney::KRW);
        let decision = super::effective_policy::cap_order(decision, &runtime, &sizing);
        let decision = super::evaluation::protection_order_decision(&row, &[], decision, &signal.reason,
            &plan.risk.protection, None, holding, true, force_exit_due, None, None);
        if let OrderDecision::Ready { side, quantity, signal_label, .. } = decision {
            let buy = matches!(side, Side::Buy);
            if buy && !entry_window_open { continue; } // evaluation.rs: BUY outside the job window is Blocked
            let reason = if signal_label.ends_with("_SELL") { signal_label.to_string() } else { signal.reason.clone() };
            trades.push((i as i64, if buy { "Buy" } else { "Sell" }, quantity, reason));
            if buy {
                holding += quantity;
                cash = cash.saturating_sub(quantity * close as u64);
                row.graph_state = BTreeMap::from([
                    ("position_state".into(), json!("in_position")),
                    ("entry_price".into(), json!(close)),
                    ("highest_since_entry".into(), json!(close)),
                ]);
            } else {
                break;
            }
        }
    }
    trades
}

/// The fixture expectation for (case, trade), with the contract ③ reason for direct risk SELL.
fn expected(case: &Value) -> Vec<Trade> {
    let id = case["id"].as_str().unwrap();
    case["expected_trades"].as_array().unwrap().iter().map(|t| {
        let direction = if t["direction"] == "Buy" { "Buy" } else { "Sell" };
        let reason = match (id, direction) {
            ("risk_percent", "Sell") => "STOP_LOSS".to_string(),
            _ => t["reason"].as_str().unwrap().to_string(),
        };
        (t["index"].as_i64().unwrap(), direction, t["quantity"].as_u64().unwrap(), reason)
    }).collect()
}

fn results() -> Vec<(String, Vec<Trade>, Vec<Trade>)> {
    let spec: Value = serde_json::from_str(include_str!("../../../../../contracts/strategy/fixtures/F12-risk-policy.wts.json")).unwrap();
    spec["cases"].as_array().unwrap().iter()
        .filter(|c| matches!(c["id"].as_str(), Some("risk_percent" | "fixed_cash_cap" | "request_false_zero" | "entry_window" | "time_stop")))
        .map(|c| (c["id"].as_str().unwrap().to_string(), run_case(&spec, c), expected(c)))
        .collect()
}

fn check(ids: &[&str]) {
    let rows: Vec<_> = results().into_iter().filter(|(id, _, _)| ids.contains(&id.as_str())).collect();
    assert_eq!(rows.len(), ids.len());
    for (id, got, _) in &rows {
        println!("U11_WTS_F12_JOB {id}: {got:?}");
    }
    let mismatched: Vec<_> = rows.iter().filter(|(_, got, want)| got != want)
        .map(|(id, got, want)| format!("{id}: wts={got:?} fixture={want:?}")).collect();
    assert!(mismatched.is_empty(), "{mismatched:#?}");
}

#[test]
fn u11_wts_f12_job_entry_window() {
    check(&["entry_window"]);
}

/// The four S7B-F1 findings now consume the production effective policy adapter.
#[test]
fn u11_wts_f12_job_policy_findings() {
    check(&["risk_percent", "fixed_cash_cap", "request_false_zero", "time_stop"]);
}
