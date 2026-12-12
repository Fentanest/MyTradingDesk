//! WTS #127: `stop_loss.basis: equity_pct` — BT 공식(`cash + qty * close`)과 워치봇 경로가
//! 같은 YAML·같은 봉에서 같은 봉에 손절을 발동하는지, 총자산 미확인 시 낡은 값이 남지 않는지.
use std::collections::BTreeMap;

use chrono::{Duration, Utc};
use serde_json::{json, Value};

use super::account_equity::{
    dry_run_account_equity, live_account_equity, AccountEquity, WATCH_BOT_ACCOUNT_EQUITY_MAX_AGE_SECS,
};
use super::gateway_types::GatewayBalanceSummary;
use super::ledger::refresh_strategy_row_metrics;
use super::{WatchBotMoney, WatchBotStockRuntime};
use crate::candle::Candle;
use crate::graph_runtime::interpreter::evaluate_graph_plan;
use crate::graph_runtime::model::{build_plan_from_strategy, RuntimeGraphPlan};
use crate::graph_runtime::state::{sync_account_equity, sync_builtin_state_from_fill, sync_builtin_state_from_price};
use crate::kis_rest::Side;
use crate::strategy::Action;

fn plan(basis: &str) -> RuntimeGraphPlan {
    let doc = json!({
        "metadata": {"name": "t127"},
        "strategy": {"id": "t127", "indicators": [],
            "entry": {"logic": "AND", "conditions": [{"indicator": "close", "operator": "greater_than", "value": 0}]}},
        "risk": {"stop_loss": {"enabled": true, "percent": 2.0, "basis": basis}}
    });
    let strategy = crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap()).unwrap();
    build_plan_from_strategy(&strategy, &BTreeMap::new()).unwrap().unwrap()
}

/// 10주 보유(진입 `entry`), 현금 `cash`. 종가 열의 어느 봉에서 처음 Sell 이 나오는가.
/// bt=true: BT 공식 그대로. bt=false: 워치봇 경로(원장 단위 + `to_display`).
fn first_sell(plan: &RuntimeGraphPlan, money: WatchBotMoney, entry: f64, cash: f64, closes: &[f64], bt: bool) -> Option<usize> {
    let mut row = WatchBotStockRuntime::default();
    row.strategy_qty = Some(10);
    row.strategy_avg_entry_price = Some(entry);
    row.strategy_cost_amount = Some(money.to_ledger(entry) * 10);
    let cash_ledger = money.to_ledger(cash);
    let mut candles = vec![];
    for (i, close) in closes.iter().enumerate() {
        candles.push(Candle::new(i as i64 * 60, *close, *close, *close, *close, 1000.0));
        row.strategy_peak_price = Some(row.strategy_peak_price.map_or(*close, |p| p.max(*close)));
        let equity = if bt {
            sync_builtin_state_from_price(&mut row, Some(*close));
            Some(cash + 10.0 * close)
        } else {
            refresh_strategy_row_metrics(&mut row, *close, money);
            dry_run_account_equity(cash_ledger, row.strategy_market_value.unwrap(), money, Utc::now()).display()
        };
        sync_account_equity(&mut row, equity);
        if matches!(evaluate_graph_plan(plan, &row, &candles).unwrap().action, Action::Sell) {
            return Some(i);
        }
    }
    None
}

#[test]
fn equity_pct_stop_fires_on_same_bar_in_bt_and_wts_krw_and_usd() {
    let eq = plan("equity_pct");
    // 종목 하락률 3% 는 entry_pct 손절선(2%)을 넘지만 총자본(1,000만원) 대비 손실은 6만원(0.6%)이다.
    let krw = [100_000.0, 97_000.0, 85_000.0, 82_000.0, 80_000.0];
    let usd = krw.map(|v| v / 1000.0);
    let krw_bt = first_sell(&eq, WatchBotMoney::KRW, 100_000.0, 9_000_000.0, &krw, true);
    let krw_wts = first_sell(&eq, WatchBotMoney::KRW, 100_000.0, 9_000_000.0, &krw, false);
    let usd_bt = first_sell(&eq, WatchBotMoney::USD, 100.0, 9_000.0, &usd, true);
    let usd_wts = first_sell(&eq, WatchBotMoney::USD, 100.0, 9_000.0, &usd, false);
    assert_eq!(krw_bt, Some(4));
    assert_eq!((krw_wts, usd_bt, usd_wts), (Some(4), Some(4), Some(4)));
    // 같은 봉에서 진입가 대비(entry_pct) 손절은 3% 하락 봉(index 1)에서 먼저 터진다 — 두 기준은 다르다.
    assert_eq!(first_sell(&plan("entry_pct"), WatchBotMoney::KRW, 100_000.0, 9_000_000.0, &krw, true), Some(1));
}

#[test]
fn missing_or_stale_equity_never_leaves_previous_cycle_value_and_never_fires_stop() {
    let eq = plan("equity_pct");
    assert!(eq.requires_account_equity());
    assert!(!plan("entry_pct").requires_account_equity());

    let mut row = WatchBotStockRuntime::default();
    row.strategy_qty = Some(10);
    row.strategy_avg_entry_price = Some(100.0);
    sync_builtin_state_from_price(&mut row, Some(10.0));
    sync_account_equity(&mut row, Some(1_000.0));
    assert_eq!(row.graph_state["account_equity"], json!(1_000.0));
    let candles = [Candle::new(0, 10.0, 10.0, 10.0, 10.0, 1.0)];
    assert!(matches!(evaluate_graph_plan(&eq, &row, &candles).unwrap().action, Action::Sell));

    // 이번 사이클 총자산 미확인 → 낡은 값이 Null 로 지워지고 손절은 발동하지 않는다(조용히 보류).
    let now = Utc::now();
    let unknown = live_account_equity(Some(&GatewayBalanceSummary { total_eval: None, observed_at: Some(now), ..Default::default() }), true, WatchBotMoney::USD, now);
    assert_eq!(unknown, AccountEquity::Unknown);
    sync_account_equity(&mut row, unknown.display());
    assert_eq!(row.graph_state["account_equity"], Value::Null);
    assert!(!matches!(evaluate_graph_plan(&eq, &row, &candles).unwrap().action, Action::Sell));

    sync_account_equity(&mut row, Some(1_000.0));
    let old = now - Duration::seconds(WATCH_BOT_ACCOUNT_EQUITY_MAX_AGE_SECS + 1);
    let stale = live_account_equity(Some(&GatewayBalanceSummary { total_eval: Some(1), observed_at: Some(old), ..Default::default() }), true, WatchBotMoney::KRW, now);
    assert!(stale.buy_block_reason().unwrap().contains("갱신 지연"));
    sync_account_equity(&mut row, stale.display());
    assert_eq!(row.graph_state["account_equity"], Value::Null);
    assert!(unknown.buy_block_reason().unwrap().contains("미확인"));
}

#[test]
fn fill_sync_updates_position_qty_immediately() {
    let mut row = WatchBotStockRuntime::default();
    row.strategy_qty = Some(7);
    row.strategy_avg_entry_price = Some(100.0);
    sync_builtin_state_from_fill(&mut row, Side::Buy, 0, 100.0);
    assert_eq!(row.graph_state["position_qty"], json!(7.0));
    row.strategy_qty = Some(0);
    sync_builtin_state_from_fill(&mut row, Side::Sell, 7, 90.0);
    assert_eq!(row.graph_state["position_qty"], json!(0.0));
}

#[test]
fn gateway_balance_cached_at_alias_sets_observed_at_for_staleness_check() {
    use super::gateway_types::GatewayBalanceSummaryResponse;
    let now = Utc::now();
    let stale_ts = (now - Duration::seconds(WATCH_BOT_ACCOUNT_EQUITY_MAX_AGE_SECS + 30)).to_rfc3339();
    for payload in [
        json!({"cached_at": stale_ts, "data": {"deposit": 1000, "total_eval": 1000, "purchase_amount": 0, "eval_amount": 0}}),
        json!({"data": {"cached_at": stale_ts, "deposit": 1000, "total_eval": 1000, "purchase_amount": 0, "eval_amount": 0}}),
    ] {
        let mut parsed: GatewayBalanceSummaryResponse = serde_json::from_value(payload).unwrap();
        parsed.data.updated_at = parsed.data.updated_at.or(parsed.updated_at);
        let summary = parsed.data.confirmed_domestic("kis").unwrap();
        let eq = live_account_equity(Some(&summary), false, WatchBotMoney::KRW, now);
        assert!(matches!(eq, AccountEquity::Stale { observed_at: Some(_) }), "{eq:?}");
    }
}

#[test]
fn saved_builder_state_equity_pct_stop_resolves_to_a_plan_that_needs_account_equity() {
    let state = crate::state::EngineState {
        data_root: std::env::temp_dir().to_string_lossy().into_owned(),
        ..Default::default()
    };
    let config: super::WatchBotJobConfig = serde_json::from_value(json!({
        "id":"b","name":"b","strategy_name":"b","stocks":[{"code":"005930"}],
        "builder_state":{
            "risk":{"stopLoss":{"enabled":true,"percent":2,"basis":"equity_pct"}},
            "algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}},
                    {"id":"risk","kind":"risk","data":{"rule":"stop_loss"}},
                    {"id":"sell","kind":"action","data":{"action":"sell"}}],
                "edges":[{"source":"trigger","target":"buy"},{"source":"trigger","target":"risk"},
                    {"source":"risk","target":"sell","branch":"true"}]}}}
    })).unwrap();
    let runtime = super::decision::resolve_job_runtime(&state, &config).unwrap();
    let super::decision::ResolvedJobRuntime::Graph(plan) = runtime else { panic!("graph expected") };
    assert_eq!(plan.risk.stop_loss_pct, Some(2.0));
    assert!(plan.requires_account_equity(), "{:?}", plan.risk.stop_loss_basis);
}

#[test]
fn requires_account_equity_detects_only_state_references_not_incidental_text() {
    use crate::graph_runtime::model::RuntimeGraphNode;
    let node = |id: &str, title: &str, data: Value| RuntimeGraphNode {
        id: id.into(), kind: "condition".into(), title: title.into(),
        data: data.as_object().cloned().unwrap_or_default(),
    };
    let mut p = plan("entry_pct");
    assert!(!p.requires_account_equity());
    // 제목·설명에 단어가 우연히 들어간 것만으로는 필요하다고 보지 않는다.
    let n = node("memo", "account_equity 메모", json!({"description": "account_equity 설명"}));
    p.nodes.insert(n.id.clone(), n);
    assert!(!p.requires_account_equity());
    let n = node("uses", "x", json!({"expression": "state.account_equity > 0"}));
    p.nodes.insert(n.id.clone(), n);
    assert!(p.requires_account_equity());
}

/// WTS #145: 미국 실계좌 — 게이트웨이 `inquire-balance` output2 에서 확정한 총자산(live)이
/// BT 공식(`cash + qty * close`)과 같은 봉에서 equity_pct 손절을 발동시키는가.
/// 낡거나 미확인인 총자산은 손절을 발동시키지 않는다(조용한 보류).
#[test]
fn us_live_account_equity_from_gateway_output2_fires_stop_on_same_bar_as_bt() {
    use super::gateway_types::GatewayBalanceSummaryInput;
    let eq = plan("equity_pct");
    let money = WatchBotMoney::USD;
    let (entry, cash) = (100.0, 1_000.0);
    let closes = [100.0, 97.5, 95.0, 90.0];
    let now = Utc::now();

    // WTS: 봉마다 게이트웨이가 "그 시점의 총자산"을 output2 로 주는 것을 흉내낸다.
    let wts_first_sell = |cached_at: String, status: &str| -> Option<usize> {
        let mut row = WatchBotStockRuntime::default();
        row.strategy_qty = Some(10);
        row.strategy_avg_entry_price = Some(entry);
        row.strategy_cost_amount = Some(money.to_ledger(entry) * 10);
        let mut candles = vec![];
        for (i, close) in closes.iter().enumerate() {
            candles.push(Candle::new(i as i64 * 60, *close, *close, *close, *close, 1000.0));
            row.strategy_peak_price = Some(row.strategy_peak_price.map_or(*close, |p| p.max(*close)));
            refresh_strategy_row_metrics(&mut row, *close, money);
            let eval = 10.0 * close;
            let balance = json!({"output2": {
                "tot_evlu_amt": eval, "cash_amount": cash, "total_eval": eval + cash,
                "valuation_status": status, "cash_state": "actual", "cached_at": cached_at}});
            let summary = GatewayBalanceSummaryInput::confirmed_overseas(&balance, money, Some(0), Some(0));
            let equity = live_account_equity(summary.as_ref(), true, money, now);
            sync_account_equity(&mut row, equity.display());
            if matches!(evaluate_graph_plan(&eq, &row, &candles).unwrap().action, Action::Sell) {
                return Some(i);
            }
        }
        None
    };
    let bt = first_sell(&eq, money, entry, cash, &closes, true);
    assert_eq!(bt, Some(2), "총자산 2,000달러의 2% = 40달러 → 95달러 봉에서 손절");
    assert_eq!(wts_first_sell(now.to_rfc3339(), "complete"), bt);
    // 낡은 관측 시각(> 120초), 해석 불가 시각, 미확정 상태 — 어느 경우도 손절을 발동하지 않는다.
    let old = (now - Duration::seconds(WATCH_BOT_ACCOUNT_EQUITY_MAX_AGE_SECS + 1)).to_rfc3339();
    assert_eq!(wts_first_sell(old, "complete"), None);
    assert_eq!(wts_first_sell("not-a-time".into(), "complete"), None);
    assert_eq!(wts_first_sell(now.to_rfc3339(), "partial"), None);
}

fn direct_stop_doc(percent: Option<f64>, basis: Option<&str>) -> crate::parser::KisStrategy {
    let doc = json!({
        "metadata": {"name": "t127x130"},
        "strategy": {"id": "t127x130", "indicators": [],
            "entry": {"logic": "AND", "conditions": [{"indicator": "close", "operator": "greater_than", "value": 0}]}},
        "risk": {"stop_loss": {"enabled": true, "percent": 2.0, "basis": "equity_pct"}}
    });
    let mut strategy = crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap()).unwrap();
    let stop = strategy.risk.as_mut().unwrap().stop_loss.as_mut().unwrap();
    stop.percent = percent;
    stop.basis = basis.map(str::to_string);
    strategy
}

/// #127×#130: 파서를 거치지 않은 구조체의 percent 누락·basis 오타가 조용히 게이트를 풀지 않는다.
#[test]
fn direct_struct_risk_gaps_fail_closed_instead_of_disabling_equity_gate() {
    let err = |s: &crate::parser::KisStrategy| build_plan_from_strategy(s, &BTreeMap::new()).err();
    assert_eq!(err(&direct_stop_doc(None, Some("equity_pct"))).as_deref(), Some("RISK_FIELD_INVALID: risk.stop_loss.percent"));
    assert_eq!(err(&direct_stop_doc(Some(2.0), Some("equity_percent"))).as_deref(), Some("RISK_FIELD_INVALID: risk.stop_loss.basis"));
    for alias in ["equity_pct", "capital_pct", "account_pct"] {
        let plan = build_plan_from_strategy(&direct_stop_doc(Some(2.0), Some(alias)), &BTreeMap::new()).unwrap().unwrap();
        assert!(plan.requires_account_equity(), "{alias}");
    }
}
