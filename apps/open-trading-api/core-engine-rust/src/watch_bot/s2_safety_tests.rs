//! WTS #139 S2 safety interlock: ATR / R-multiple / time_stop exits must keep the
//! stale-bar order guard, the D536 manual-approval policy and the ATR warm-up fail-safe.
//! Mock gateway only: no broker request is sent.
use super::*;
use std::collections::BTreeMap;
use std::sync::atomic::Ordering;

use crate::candle::Candle;
use crate::graph_runtime::{interpreter, model::build_plan_from_strategy, protection};
use crate::strategy::Action;

const T0: i64 = 1_800_000_000;

fn plan(risk_yaml: &str) -> crate::graph_runtime::model::RuntimeGraphPlan {
    let doc = format!(
        "version: \"1.2\"\nmetadata: {{name: t}}\nstrategy:\n  id: t\n  entry: {{logic: AND, conditions: [{{indicator: close, operator: greater_than, value: 1000000}}]}}\n  exit: {{logic: OR, conditions: [{{indicator: close, operator: less_than, value: 0}}]}}\nrisk:\n{risk_yaml}"
    );
    let strategy = crate::parser::parse_yaml_str(&doc).expect("parse");
    build_plan_from_strategy(&strategy, &BTreeMap::new()).expect("build").expect("plan")
}

fn bars(n: usize, close: f64) -> Vec<Candle> {
    (0..n).map(|i| Candle::new(T0 + i as i64 * 60, close, close + 1.0, close - 1.0, close, 100.0)).collect()
}

fn signal(plan: &crate::graph_runtime::model::RuntimeGraphPlan, state: &[(&str, serde_json::Value)], candles: &[Candle])
    -> crate::graph_runtime::interpreter::RuntimeGraphSignal {
    let mut row = WatchBotStockRuntime::default();
    row.graph_state = state.iter().map(|(k, v)| (k.to_string(), v.clone())).collect();
    interpreter::evaluate_graph_plan(plan, &row, candles).expect("signal")
}

fn held(entry_ts: i64, entry_price: f64) -> Vec<(&'static str, serde_json::Value)> {
    vec![
        ("position_state", "in_position".into()),
        ("entry_price", entry_price.into()),
        ("highest_since_entry", entry_price.into()),
        ("entry_time", entry_ts.into()),
    ]
}

fn manual_config(allow: bool) -> WatchBotJobConfig {
    serde_json::from_value(serde_json::json!({"id":"s2","name":"s2","strategy_name":"s2",
        "dry_run":false,"approval_mode":"manual","allow_auto_protective_exit":allow})).unwrap()
}

/// D536 matrix on real interpreter signals: hard exits wait for manual approval by
/// default and bypass only with the opt-in; targets (take_profit, any basis) always wait.
#[test]
fn s2_manual_approval_matrix_for_atr_r_multiple_and_time_stop() {
    // 6 flat bars => Wilder ATR 2.0; entry_atr 2 * 2 => 1R = 4.
    let atr_stop_plan = plan("  stop_loss: {enabled: true, basis: atr, atr_period: 3, atr_multiplier: 2}\n");
    let tp_plan = plan("  stop_loss: {enabled: true, basis: atr, atr_period: 3, atr_multiplier: 2}\n  take_profit: {enabled: true, basis: r_multiple, r_multiple: 2}\n");
    let atr_tp_plan = plan("  take_profit: {enabled: true, basis: atr, atr_period: 3, atr_multiplier: 2}\n");
    let time_plan = plan("  time_stop: {enabled: false, max_bars: 2}\n");
    let days_plan = plan("  time_stop: {enabled: false, max_days: 1}\n");
    let flat = bars(6, 100.0);
    let mut crash = flat.clone();
    crash.push(Candle::new(T0 + 6 * 60, 90.0, 90.0, 90.0, 90.0, 1.0));
    let mut rally = flat.clone();
    rally.push(Candle::new(T0 + 6 * 60, 112.0, 112.0, 112.0, 112.0, 1.0));
    let mut day_bars = bars(1, 100.0);
    day_bars.push(Candle::new(T0 + 90_000, 100.0, 101.0, 99.0, 100.0, 1.0));
    day_bars.push(Candle::new(T0 + 180_000, 100.0, 101.0, 99.0, 100.0, 1.0));

    let mut entry = held(T0 + 5 * 60, 100.0);
    entry.push(("entry_atr", 2.0.into()));
    let mut tp_entry = held(T0 + 5 * 60, 100.0);
    tp_entry.push(("entry_atr", 2.0.into()));
    tp_entry.push(("entry_tp_atr", 2.0.into()));
    let mut days_state = held(T0, 100.0);
    days_state.push(("__historical_date_bars", true.into()));

    // (name, signal, expected hard protective exit)
    let cases = [
        ("ATR STOP_LOSS", signal(&atr_stop_plan, &entry, &crash), true),
        ("TIME_STOP max_bars", signal(&time_plan, &held(T0, 100.0), &flat), true),
        ("TIME_STOP max_days", signal(&days_plan, &days_state, &day_bars), true),
        ("R-multiple take_profit", signal(&tp_plan, &entry, &rally), false),
        ("ATR take_profit", signal(&atr_tp_plan, &tp_entry, &rally), false),
    ];
    for (name, sig, hard_expected) in &cases {
        assert!(matches!(sig.action, Action::Sell), "{name}: {:?} {}", sig.action, sig.reason);
        let hard = protect_ledger::is_hard_protective_exit(Side::Sell, false, "SELL", &sig.reason, false);
        assert_eq!(hard, *hard_expected, "{name}: reason={}", sig.reason);
        for allow in [false, true] {
            let mut rows = Vec::new();
            let gate = approval::gate_order(&manual_config(allow), &mut rows, &format!("k-{name}-{allow}"), "005930", "SELL", 5, hard);
            let bypass = matches!(gate, approval::ApprovalGate::ApprovedAutoProtective(5));
            assert_eq!(bypass, allow && *hard_expected, "{name} allow={allow}");
            if !bypass {
                assert!(matches!(gate, approval::ApprovalGate::Awaiting), "{name} allow={allow} must wait for manual approval");
            }
        }
    }
    // ATR trailing exit is a latch: PROTECT_TRAIL under a latched ledger is hard.
    for allow in [false, true] {
        let hard = protect_ledger::is_hard_protective_exit(Side::Sell, true, "PROTECT_TRAIL", "x", false);
        assert!(hard);
        let gate = approval::gate_order(&manual_config(allow), &mut Vec::new(), "k-trail", "005930", "SELL", 5, hard);
        assert_eq!(matches!(gate, approval::ApprovalGate::ApprovedAutoProtective(5)), allow);
    }
}

/// ATR warm-up / NaN / non-positive: no stop, no target, no ATR-trail latch.
#[test]
fn s2_atr_warmup_and_invalid_atr_never_fire() {
    let stop = plan("  stop_loss: {enabled: true, basis: atr, atr_period: 14, atr_multiplier: 2}\n  take_profit: {enabled: true, basis: r_multiple, r_multiple: 1}\n");
    let short = bars(5, 50.0); // 5 < 14 bars: ATR unknown although far below the 100 entry
    assert!(matches!(signal(&stop, &held(T0, 100.0), &short).action, Action::Hold));
    let mut rally = bars(5, 500.0);
    rally.push(Candle::new(T0 + 600, 500.0, 500.0, 500.0, 500.0, 1.0));
    assert!(matches!(signal(&stop, &held(T0, 100.0), &rally).action, Action::Hold));
    // Zero ATR (flat high==low==close) is non-positive: no fire either.
    let flat_line: Vec<Candle> = (0..20).map(|i| Candle::new(T0 + i * 60, 90.0, 90.0, 90.0, 90.0, 1.0)).collect();
    assert!(matches!(signal(&stop, &held(T0, 100.0), &flat_line).action, Action::Hold));
    // ATR trailing line stays unset on NaN / 0 / negative ATR even after a deep drop.
    let config = protection::ProtectConfig {
        trail: Some(protection::TrailConfig { percent: 0.0, bull_percent: None, activation_profit_pct: None, atr_period: Some(14), atr_multiplier: Some(2.0) }),
        ..Default::default()
    };
    for atr in [None, Some(f64::NAN), Some(0.0), Some(-3.0)] {
        let mut row = WatchBotStockRuntime::default();
        row.strategy_qty = Some(10);
        row.strategy_cost_amount = Some(1_000);
        protect_ledger::on_fill(&mut row, Side::Buy, 0, 100.0);
        let out = protect_ledger::on_bar(&mut row, &config, WatchBotMoney::KRW, protection::BarInput {
            ts: 10, settled_at: 11, high: 120.0, close: 80.0, bull: None, atr });
        assert_eq!(out.trail_line, None, "{atr:?}");
        assert!(!row.protect.latched, "{atr:?}");
    }
}

fn atr_risk_job(id: &str, risk: serde_json::Value, state: serde_json::Value) -> WatchBotPersistedJob {
    super::w1_safety_tests::job_for_s2(id, risk, state)
}

/// Same S2 exit, same job: a STALE bar blocks it (no fill, no cooldown clock, no broker
/// write); the FRESH-bar control fills — so the block is the guard, not a missing signal.
#[tokio::test]
async fn s2_exits_are_blocked_on_stale_bars_and_fill_on_fresh_bars() {
    let risks = [
        ("atr-stop", serde_json::json!({"stopLoss":{"enabled":true,"basis":"atr","atrPeriod":3,"atrMultiplier":2}}),
            serde_json::json!({"entry_price":100.0,"highest_since_entry":100.0,"entry_atr":2.0,"entry_time":1})),
        ("time-stop", serde_json::json!({"timeStop":{"enabled":false,"maxBars":1}}),
            serde_json::json!({"entry_price":100.0,"highest_since_entry":100.0,"entry_time":1})),
        ("r-tp", serde_json::json!({"stopLoss":{"enabled":true,"basis":"atr","atrPeriod":3,"atrMultiplier":2},
            "takeProfit":{"enabled":true,"basis":"r_multiple","rMultiple":1}}),
            serde_json::json!({"entry_price":80.0,"highest_since_entry":80.0,"entry_atr":2.0,"entry_time":1})),
    ];
    for (name, risk, state) in risks {
        let fresh = super::w1_safety_tests::harness_for_s2(Some(90.0)).await;
        let after = super::w1_safety_tests::run_for_s2(&fresh, atr_risk_job(&format!("s2-fresh-{name}"), risk.clone(), state.clone())).await;
        assert_eq!(after.fills.len(), 1, "{name}: fresh-bar control must fill: {:?} state={:?} err={:?} stock={:?}", after.events, after.stocks[0].graph_state, after.runtime.last_error, after.stocks[0]);
        assert_eq!(fresh.non_get_count(), 0);
        fresh.abort();
        let stale = super::w1_safety_tests::harness_for_s2(None).await;
        let after = super::w1_safety_tests::run_for_s2(&stale, atr_risk_job(&format!("s2-stale-{name}"), risk.clone(), state.clone())).await;
        assert!(after.fills.is_empty(), "{name}: stale bar must block: {:?}", after.events);
        assert!(after.stocks[0].last_attempt_at.is_none(), "{name}: blocked attempt must not start cooldown");
        assert_eq!(after.runtime.total_dry_runs, 0, "{name}");
        assert_eq!(stale.non_get_count(), 0);
        stale.abort();
    }
    let _ = Ordering::SeqCst;
}

/// A broker that splits the initial entry order into two partial fills must not make the
/// second partial look like a scale-in; a genuine later add (no entry stamp) still counts.
#[test]
fn s2_split_initial_entry_fill_does_not_count_as_scale_in() {
    let entry_updates = BTreeMap::from([("entry_time".to_string(), serde_json::Value::from(T0))]);
    let fill = |qty: u64, updates: BTreeMap<String, serde_json::Value>| WatchBotFill {
        side: "BUY".into(), quantity: qty, price: 100, gross_amount: Some(100 * qty),
        fee_amount: Some(0), tax_amount: Some(0), graph_state_updates: updates, ..Default::default()
    };
    let mut row = WatchBotStockRuntime::default();
    row.strategy_qty = Some(0);
    row.strategy_cost_amount = Some(0);
    let count = |row: &WatchBotStockRuntime| row.graph_state.get("scale_in_count").cloned();
    reconcile::apply_reconciled_fill_to_row(&mut row, &mut fill(4, entry_updates.clone()), WatchBotMoney::KRW);
    assert_eq!(count(&row), Some(serde_json::Value::from(0)));
    reconcile::apply_reconciled_fill_to_row(&mut row, &mut fill(6, entry_updates), WatchBotMoney::KRW);
    assert_eq!(row.strategy_qty, Some(10));
    assert_eq!(count(&row), Some(serde_json::Value::from(0)), "second partial of the initial order");
    reconcile::apply_reconciled_fill_to_row(&mut row, &mut fill(2, BTreeMap::new()), WatchBotMoney::KRW);
    assert_eq!(count(&row), Some(serde_json::Value::from(1)), "a real add is a scale-in");
}
