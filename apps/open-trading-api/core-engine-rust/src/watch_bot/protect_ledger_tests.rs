//! SPL harness A uses production graph/decision/risk/intent/reconcile/ownership.
//! Only market inputs and broker fill/holdings are synthetic; no network client.
use super::*;
use crate::graph_runtime::{interpreter, model as graph, protection};
use serde_json::{json, Value};
use std::collections::BTreeMap;

fn fixture(name: &str) -> Value {
    let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../../contracts/strategy/fixtures")
        .join(name);
    serde_json::from_str(&std::fs::read_to_string(path).unwrap()).unwrap()
}
fn job(id: &str, codes: &[String], quantity: u64) -> WatchBotPersistedJob {
    serde_json::from_value(json!({"config": {
        "id": id, "name": id, "strategy_name": id, "dry_run": false, "auto_sell": true,
        "buy_sizing_basis":"fixed_quantity", "quantity_per_trade":quantity,
        "stocks": codes.iter().map(|c| json!({"code":c,"name":c})).collect::<Vec<_>>()
    }, "stocks":codes.iter().map(|c| json!({"code":c,"name":c})).collect::<Vec<_>>() }))
    .unwrap()
}
fn equal(expected: &Value, actual: &Value, path: &str) {
    match (expected, actual) {
        (Value::Object(e), Value::Object(a)) => {
            for (key, value) in e {
                equal(
                    value,
                    a.get(key).unwrap_or(&Value::Null),
                    &format!("{path}.{key}"),
                );
            }
        }
        (Value::Array(e), Value::Array(a)) => {
            assert_eq!(e.len(), a.len(), "{path}");
            for (i, (e, a)) in e.iter().zip(a).enumerate() {
                equal(e, a, &format!("{path}[{i}]"));
            }
        }
        (Value::Number(e), Value::Number(a)) => {
            if e.is_i64() && a.is_i64() {
                assert_eq!(e.as_i64(), a.as_i64(), "{path}");
            } else {
                let (e, a) = (e.as_f64().unwrap(), a.as_f64().unwrap());
                assert!(
                    (e - a).abs() <= 1e-9 + 1e-9 * e.abs().max(a.abs()),
                    "{path}: expected={e} actual={a}"
                );
            }
        }
        _ => assert_eq!(expected, actual, "{path}"),
    }
}

#[tokio::test]
async fn harness_a_f15_f17_actual_wts_path() {
    let test_temp = crate::test_temp::TestTempDir::new("spl-s4a-harness");
    let root = test_temp.path().to_path_buf();
    let mut results = Vec::new();
    for name in [
        "F15-protect-exit",
        "F16-daily-buys",
        "F17-bull-partial-sell",
    ] {
        let inputs = fixture(&format!("{name}.json"));
        let expected = fixture(&format!("{name}.expected.json"));
        for case in inputs["cases"].as_array().unwrap() {
            let id = case["id"].as_str().unwrap();
            let root_text = root.join(id).to_string_lossy().to_string();
            let expected = expected["cases"]
                .as_array()
                .unwrap()
                .iter()
                .find(|c| c["id"] == id)
                .unwrap();
            let document =
                crate::parser::parse_yaml_str(&serde_yaml::to_string(&case["document"]).unwrap())
                    .unwrap();
            let plan = graph::build_plan_from_strategy(&document, &BTreeMap::new())
                .unwrap()
                .unwrap();
            let config = &plan.risk.protection;
            let symbols = case["symbols"].as_object().unwrap();
            let fixture_codes = symbols.keys().cloned().collect::<Vec<_>>();
            // F15/F16/F17 use abstract S1/S2 labels. This harness executes a
            // KRW job, so give its production ledger domestic stock codes.
            let codes = (1..=fixture_codes.len())
                .map(|index| format!("{index:06}"))
                .collect::<Vec<_>>();
            let quantity = case["document"]["strategy"]["position_sizing"]["value"]
                .as_u64()
                .unwrap();
            let mut job = job(id, &codes, quantity);
            ownership::ensure_job_ownership(&mut job, &root_text, WatchBotMoney::KRW);
            let state = crate::series_fetch::tests::n7f_test_state(&root.join(id), "http://127.0.0.1:1");
            let manager = WatchBotManager::default();
            let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
            let mut workspace = super::super::workspace::empty_workspace("fixture", "prod", kind);
            workspace.jobs.push(job.clone());
            manager
                .inner
                .lock()
                .await
                .workspaces
                .insert(workspace_key("fixture", "prod", kind), workspace);
            let costs = super::super::cost_schedule::JobCostPolicy::explicit(
                case["execution"]["commission_rate_pct"].as_f64().unwrap(),
                case["execution"]["tax_rate_pct"].as_f64().unwrap(),
                0.0,
            );
            let mut trace = serde_json::Map::new();
            // Each symbol is independent; the same persisted job owns all slots.
            for (fixture_code, code) in fixture_codes.iter().zip(&codes) {
                let rows = symbols[fixture_code].as_array().unwrap();
                let candles = rows
                    .iter()
                    .map(|bar| {
                        serde_json::from_value::<crate::candle::Candle>(bar.clone()).unwrap()
                    })
                    .collect::<Vec<_>>();
                let regimes = config.regime.as_ref().map(|r| {
                    protection::bull_regime(r, &candles.iter().map(|c| c.close).collect::<Vec<_>>())
                });
                let mut emitted = Vec::new();
                for (i, candle) in candles.iter().enumerate() {
                    let date = rows[i]["trading_date"].as_str().unwrap();
                    let at = chrono::DateTime::from_timestamp(
                        rows[i]["settled_at"].as_i64().unwrap(),
                        0,
                    )
                    .unwrap();
                    let idx = job.stocks.iter().position(|r| r.code == *code).unwrap();
                    let mut row = job.stocks[idx].clone();
                    sync_slots(&mut row, &job.fills, date);
                    let regime = regimes.as_ref().map(|r| r[i]);
                    let bull = regime.and_then(|r| r.bull);
                    let bars = candles[..=i].iter().enumerate().map(|(j, c)| crate::history_cache::Bar { bar_observed_at: None, current_bar: false, provider_received: false,
                        candle: c.clone(), state: crate::candle_expectations::PeriodState::Closed,
                        settlement_at: rows[j]["settled_at"].as_i64().unwrap(),
                    }).collect::<Vec<_>>();
                    let mut expected_slots = bars.iter().map(|b| (b.candle.ts, b.settlement_at)).collect::<Vec<_>>();
                    expected_slots.push((at.timestamp(), at.timestamp() + 1));
                    let actual_bull = TEST_HISTORY.scope((bars, expected_slots, vec![]),
                        super::super::evaluation::advance_protection(&state, &job, &mut row, config, WatchBotMoney::KRW, "J", at, false, false)).await;
                    assert_eq!(actual_bull, bull);
                    let trail_line = config.trail.as_ref().filter(|_| row.protect.trail_armed && row.strategy_qty.unwrap_or_default() > 0)
                        .and_then(|t| row.protect.peak.map(|peak| peak * (1.0 - if bull == Some(true) { t.bull_percent.unwrap_or(t.percent) } else { t.percent } / 100.0)));
                    let protect = json!({"peak":row.protect.peak, "trail_armed":row.protect.trail_armed, "protect_armed":row.protect.protect_armed,
                        "trail_line":trail_line, "protect_line":row.protect.protect_line, "L":row.protect.exit_level,
                        "L_source":row.protect.exit_level_source, "latched":row.protect.latched});
                    super::super::ledger::refresh_strategy_row_metrics(
                        &mut row,
                        candle.close,
                        WatchBotMoney::KRW,
                    );
                    let signal =
                        interpreter::evaluate_graph_plan(&plan, &row, &candles[..=i]).unwrap();
                    let holding = row.strategy_qty.unwrap_or_default();
                    let raw_signal = match candle.volume as i64 {
                        7 if holding == 0 => Some("ENTRY"),
                        8 if holding > 0 => Some("SCALE_IN"),
                        9 if holding > 0 => Some("EXIT"),
                        6 if holding > 0 => Some("SCALE_OUT"),
                        _ => None,
                    };
                    let sizing = PositionSizingSnapshot {
                        basis: "purchase".into(),
                        holding_eval_amount: 0,
                        holding_purchase_amount: 0,
                        holding_basis_amount: 0,
                        total_basis_amount: 100_000_000,
                        available_cash: 100_000_000,
                        holding_ratio_pct: Some(0.0),
                        estimated_unit_amount: candle.close as u64,
                    };
                    let decision = desired_order_for_signal(
                        &job.config,
                        None,
                        &signal.action,
                        holding,
                        0,
                        Some(&sizing),
                        signal.size,
                        row.graph_state
                            .get("first_entry_qty")
                            .and_then(Value::as_f64)
                            .map(|v| v as u64),
                        signal.position_adjustment,
                        0,
                        WatchBotMoney::KRW,
                    );
                    let decision = super::super::evaluation::protection_order_decision(
                        &row, &job.fills, decision, &signal.reason, config, bull, holding, true, false, None, None);
                    let decision = super::super::evaluation::protection_order_gate(decision, &job, &row, plan.risk.max_daily_buys_per_symbol, date);
                    let mut order = Value::Null;
                    let blocked = if let OrderDecision::Blocked { message, .. } = &decision {
                        assert!(message.starts_with("DAILY_BUY_LIMIT"), "{id}: {message}");
                        json!("DAILY_BUY_LIMIT")
                    } else { Value::Null };
                    if let OrderDecision::Ready {
                        side,
                        quantity,
                        signal_label,
                        ..
                    } = decision
                    {
                        let buy = matches!(side, Side::Buy);
                        {
                            let usage = super::super::portfolio_risk::build_risk_usage(
                                &job.config.risk_policy,
                                "fixture",
                                "KRW",
                                100_000_000,
                                Vec::new(),
                            );
                            if buy {
                                assert!(super::super::portfolio_risk::exposure_block_reason(
                                    &job.config.risk_policy,
                                    &usage,
                                    code,
                                    quantity * candle.close as u64
                                )
                                .is_none());
                            }
                            let reason = if signal_label.starts_with("PROTECT_")
                                || risk_sell_reason(signal_label).is_some()
                            {
                                signal_label
                            } else if buy {
                                if signal.position_adjustment {
                                    "SCALE_IN"
                                } else {
                                    "ENTRY"
                                }
                            } else if signal.position_adjustment {
                                "SCALE_OUT"
                            } else {
                                "GENERAL_SELL"
                            };
                            order = json!({"side":if buy {"BUY"} else {"SELL"},"qty":quantity,"reason":reason});
                            let key = format!("{reason}:{}", candle.ts);
                            let mut intent = super::super::reconcile::new_live_order_intent(
                                &row,
                                side,
                                quantity,
                                candle.close,
                                WatchBotMoney::KRW,
                                "kis",
                                "prod",
                                "fixture",
                                &key,
                                "market",
                                None,
                                None,
                                0,
                                None,
                                signal.post_fill_state_updates.clone(),
                            ).unwrap()
                            .fill;
                            intent.timestamp = at.to_rfc3339();
                            reserve(&mut intent, WatchBotMoney::KRW);
                            // Same fsync boundary as evaluation, verified by reloading it before fake transport.
                            let revision = manager
                                .persist_live_order_intent(
                                    &root_text,
                                    "fixture",
                                    "prod",
                                    kind,
                                    id,
                                    job.runtime.state_revision,
                                    &intent,
                                    &row,
                                )
                                .await
                                .unwrap();
                            let reloaded =
                                super::super::persistence::load_all_workspaces(&root_text);
                            assert!(reloaded
                                .workspaces
                                .iter()
                                .flat_map(|w| &w.jobs)
                                .flat_map(|j| &j.fills)
                                .any(|f| f.id == intent.id));
                            job.runtime.state_revision = revision;
                            job.fills.insert(0, intent.clone());
                            let broker_id = format!("fake-{}", intent.id);
                            super::super::reconcile::bind_live_order_intent(
                                &mut job.fills,
                                &intent.id,
                                &broker_id,
                            )
                            .unwrap();
                            let event = WatchBotRuntimeEventEnvelope {
                                kind: "order_fill".into(),
                                provider: "kis".into(),
                                profile: "prod".into(),
                                account: "fixture".into(),
                                market: "kr".into(),
                                symbol: code.clone(),
                                order_id: Some(broker_id),
                                fill_id: Some(format!("fake-fill-{}", intent.id)),
                                side: Some(if buy { "BUY" } else { "SELL" }.into()),
                                fill_qty: Some(quantity),
                                fill_price: Some(candle.close),
                                event_at: at.to_rfc3339(),
                                received_at: at.to_rfc3339(),
                                source: "fixture-native-fill".into(),
                                ..Default::default()
                            };
                            super::super::event_runtime::validate_runtime_event(&event).unwrap();
                            assert_eq!(super::super::reconcile::fill_order_date(&intent), date.replace('-', ""));
                            super::super::reconcile::apply_runtime_fill_event(
                                &mut job.fills,
                                &event,
                                &costs,
                                WatchBotMoney::KRW,
                            )
                            .unwrap();
                            job.stocks[idx] = row.clone();
                            ownership::sync_job_runtime(&mut job, &root_text);
                            let mut projected = job.stocks.clone();
                            ownership::rebuild_job_owned_state(
                                &mut job,
                                &mut projected,
                                &HashMap::new(),
                                WatchBotMoney::KRW,
                            );
                            row = projected[idx].clone();
                            if config.enabled() {
                                if holding == 0 { row.protect.cursor_ts = Some(candle.ts); }
                                on_fill(&mut row, side, holding, candle.close);
                            }
                            settle(&mut row, &job.fills);
                            sync_slots(&mut row, &job.fills, date);
                        }
                    }
                    job.stocks[idx] = row.clone();
                    ownership::sync_job_runtime(&mut job, &root_text);
                    let rev = manager
                        .persist_job_update(
                            &root_text,
                            "fixture",
                            "prod",
                            kind,
                            job.runtime.state_revision,
                            "fixture",
                            job.clone(),
                        )
                        .await
                        .unwrap();
                    job.runtime.state_revision = rev;
                    let mut entry = json!({"bar":i,"ts":candle.ts,"close":candle.close,"bull": if config.regime.is_some() {bull.map_or(json!("not_ready"),|b|json!(b))} else {Value::Null},
                        "protect":protect,"signal":raw_signal,"order":order,"blocked":blocked,
                        "after":{"qty":row.strategy_qty.unwrap_or_default(),"cost":row.strategy_cost_amount.unwrap_or_default(),"avg":row.strategy_avg_entry_price,"protect_peak":row.protect.peak},
                        "daily_buys":plan.risk.max_daily_buys_per_symbol.map(|_| row.daily_buys.confirmed_ids.len())});
                    if let Some(r) = regime {
                        entry["regime_inputs"] =
                            json!({"rsi":r.rsi,"rsi_min_lookback":r.rsi_min_lookback,"ema":r.ema});
                    }
                    equal(
                        &expected["trace"][fixture_code][i],
                        &entry,
                        &format!("{id}.{code}.bar[{i}]"),
                    );
                    emitted.push(entry);
                }
                trace.insert(fixture_code.clone(), Value::Array(emitted));
            }
            println!("SPL_A {id}: MATCH; first_divergence=none");
            results.push(json!({"id":id,"trace":trace}));
        }
    }
    if let Ok(path) = std::env::var("SPL_TRACE_OUTPUT") {
        std::fs::write(path, serde_json::to_vec_pretty(&results).unwrap()).unwrap();
    }
}

#[test]
fn harness_a_f18_rejections() {
    let inputs = fixture("F18-scope-write-reject.json");
    let expected = fixture("F18-scope-write-reject.expected.json");
    for case in inputs["cases"].as_array().unwrap() {
        let id = case["id"].as_str().unwrap();
        let expected = expected["cases"]
            .as_array()
            .unwrap()
            .iter()
            .find(|c| c["id"] == id)
            .unwrap();
        let result =
            crate::parser::parse_yaml_str(&serde_yaml::to_string(&case["document"]).unwrap())
                .map_err(|e| e.to_string())
                .and_then(|doc| {
                    graph::build_plan_from_strategy(&doc, &BTreeMap::new()).map(|_| ())
                });
        let target = &expected["expected"]["wts_save_activation"];
        if let Some(code) = target["code"].as_str() {
            // F18 comparison: 「코드: 경로」, optionally followed by 「: 상세」.
            let error = result.unwrap_err();
            let first = format!("{code}: {}", target["path"].as_str().unwrap());
            assert!(
                error == first || error.starts_with(&format!("{first}: ")),
                "{id}: {error}"
            );
        } else {
            result.unwrap();
        }
        println!("SPL_A {id}: MATCH; first_divergence=none");
    }
}

#[test]
fn harness_b_reservation_latch_b2_mismatch_restart() {
    let mut job = job("B", &["005930".into(), "000660".into()], 10);
    let mut fill = WatchBotFill {
        id: "buy".into(),
        timestamp: "2026-09-21T08:00:00+09:00".into(),
        stock_code: "005930".into(),
        side: "BUY".into(),
        provider: "toss".into(),
        order_id: Some("1".into()),
        client_intent_id: Some("buy".into()),
        submitted_quantity: Some(10),
        remaining_quantity: Some(10),
        reconciliation_status: Some("submitted".into()),
        ..Default::default()
    };
    reserve(&mut fill, WatchBotMoney::KRW);
    let mut row = job.stocks[0].clone();
    sync_slots(&mut row, &[fill.clone()], "2026-09-21");
    assert_eq!(used_slots(&row, "2026-09-21"), 1);
    release_from_history(
        &mut fill,
        &GatewayOrderHistoryOrder {
            order_no: "1".into(),
            status: "CANCEL_REJECTED".into(),
            ..Default::default()
        },
        "2026-09-21",
        false,
    );
    assert_eq!(fill.buy_slot.as_ref().unwrap().state, Slot::Reserved);
    release_from_history(
        &mut fill,
        &GatewayOrderHistoryOrder {
            order_no: "1".into(),
            status: "CANCELED".into(),
            ..Default::default()
        },
        "2026-09-21",
        false,
    );
    sync_slots(&mut row, &[fill.clone()], "2026-09-21");
    assert_eq!(used_slots(&row, "2026-09-21"), 0);
    fill.buy_slot.as_mut().unwrap().state = Slot::Reserved;
    fill.quantity = 3;
    confirm(&mut fill);
    confirm(&mut fill);
    sync_slots(&mut row, &[fill.clone()], "2026-09-21");
    assert_eq!(used_slots(&row, "2026-09-21"), 1);
    row.protect.latched = true;
    row.protect.latch_reason = Some(protection::LatchReason::ProtectTrail);
    row.protect.latch_bar_ts = Some(123);
    row.strategy_qty = Some(3);
    assert!(matches!(
        latch_decision(&row, &[fill.clone()], true),
        OrderDecision::None
    ));
    fill.remaining_quantity = Some(0);
    fill.reconciliation_status = Some("cancelled".into());
    assert!(matches!(
        latch_decision(&row, &[fill.clone()], true),
        OrderDecision::Ready { quantity: 3, .. }
    ));
    assert!(buy_block(&row, None, None, "2026-09-21").is_some());
    row.broker_stop_order_no = Some("stop".into());
    assert!(!accept_stop_cancel(
        &mut row,
        StopCancelResult::from_result(Err(c1_cancel_error(true)))
    ));
    assert!(!accept_stop_cancel(
        &mut row,
        StopCancelResult::from_result(Err(c1_cancel_error(false)))
    ));
    assert_eq!(row.broker_stop_order_no.as_deref(), Some("stop"));
    assert!(accept_stop_cancel(&mut row, StopCancelResult::Confirmed));
    job.fills = vec![fill];
    job.stocks[0] = row;
    let position = WatchBotOwnedPosition {
        diagnostic: WatchBotOwnershipDiagnostic {
            mismatch_status: "confirmed".into(),
            ..Default::default()
        },
        ..Default::default()
    };
    job.ownership.positions.insert("005930".into(), position);
    assert!(mismatch(&job, "005930").is_some());
    assert!(mismatch(&job, "000660").is_none());
    job.ownership
        .positions
        .get_mut("005930")
        .unwrap()
        .diagnostic
        .mismatch_status = "clear".into();
    assert!(mismatch(&job, "005930").is_none());
    let reloaded: WatchBotPersistedJob =
        serde_json::from_slice(&serde_json::to_vec(&job).unwrap()).unwrap();
    assert!(reloaded.stocks[0].protect.latched);
    assert_eq!(used_slots(&reloaded.stocks[0], "2026-09-21"), 1);
    let row = &mut job.stocks[0];
    row.strategy_qty = Some(0);
    job.fills[0].reconciliation_status = Some("submission_unknown".into());
    settle(row, &job.fills);
    assert!(row.protect.latched);
    job.fills[0].reconciliation_status = Some("filled".into());
    settle(row, &job.fills);
    assert!(!row.protect.latched);
}

#[test]
fn harness_b_received_bars_and_fill_order() {
    let start = 1_788_500_100;
    let config = ProtectConfig {
        trail: Some(protection::TrailConfig { percent: 5.0, bull_percent: None, activation_profit_pct: None, atr_period: None, atr_multiplier: None }),
        protect: Some(protection::ProfitConfig { activation_profit_pct: 10.0, protect_profit_pct: 5.0 }),
        regime: None,
    };
    let mut row = WatchBotStockRuntime { code: "005930".into(), strategy_qty: Some(10),
        strategy_cost_amount: Some(1000), ..Default::default() };
    on_fill(&mut row, Side::Buy, 0, 100.0);
    row.protect.cursor_ts = Some(start - 180);
    let mkbar = |ts, close| crate::history_cache::Bar { bar_observed_at: None, current_bar: false, provider_received: false,
        candle: crate::candle::Candle::new(ts, close, close, close, close, 100.0),
        state: crate::candle_expectations::PeriodState::Closed, settlement_at: ts + 180 };
    let first = mkbar(start, 111.0);
    let next = mkbar(start + 180, 104.0);
    // A missing calendar slot cannot invent a price or stop the actual next row.
    let mut partial = row.clone();
    consume_bars(&mut partial, &config, WatchBotMoney::KRW, std::slice::from_ref(&next), start + 360);
    assert_eq!(partial.protect.cursor_ts, Some(start + 180));
    assert_eq!(partial.protect.peak, Some(104.0));
    assert!(partial.protect.gap.is_none());
    let mut add = WatchBotFill { side: "BUY".into(), quantity: 10, price: 120,
        gross_amount: Some(1200), ..Default::default() };
    consume_bars(&mut row, &config, WatchBotMoney::KRW, &[first.clone(), next.clone()], start + 180);
    assert_eq!(row.protect.protect_line, Some(105.0));
    // Equal end/fill time: arm at the old average before changing quantity/cost.
    apply_fill_delta(&mut row, &mut add, &config, WatchBotMoney::KRW, Some(start)).unwrap();
    assert_eq!(row.strategy_qty, Some(20));
    assert_eq!(row.strategy_cost_amount, Some(2200));
    consume_bars(&mut row, &config, WatchBotMoney::KRW, &[first, next], start + 360);
    assert_eq!(row.protect.protect_line, Some(105.0));
    assert!(row.protect.latched);
    super::super::ledger::refresh_strategy_row_metrics(&mut row, 104.0, WatchBotMoney::KRW);
    assert_eq!(row.strategy_unrealized_pnl, Some(-120));
    let before = serde_json::to_value(&row.protect).unwrap();
    on_bar(&mut row, &config, WatchBotMoney::KRW, protection::BarInput {
        ts: start + 180, settled_at: start + 360, high: 200.0, close: 200.0, bull: None, atr: None });
    assert_eq!(serde_json::to_value(&row.protect).unwrap(), before);
}

fn f1_config() -> ProtectConfig {
    ProtectConfig { trail: Some(protection::TrailConfig { percent: 5.0, bull_percent: None, activation_profit_pct: None, atr_period: None, atr_multiplier: None }), ..Default::default() }
}

#[tokio::test]
async fn f2_flat_stale_cursor_entry_is_applied() {
    let test_temp = crate::test_temp::TestTempDir::new("spl-f2-entry");
    let root = test_temp.path().to_path_buf();
    let state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
    let mut job = job("f2", &["X".into()], 10);
    job.stocks[0].strategy_qty = Some(0);
    job.stocks[0].protect.cursor_ts = Some(0); // Retained from the previous position.
    job.fills.push(WatchBotFill {
        id: "entry".into(), stock_code: "X".into(), side: "BUY".into(),
        quantity: 10, price: 100, gross_amount: Some(1000), ..Default::default()
    });
    // Reviewer B4 input: 60/120 are outside the response, but the entry's
    // last actual received bar (180) is present and settled.
    let result = TEST_HISTORY.scope(
        (vec![f1_bar(180, 200.0)], vec![(0, 60), (60, 120), (120, 180), (180, 240), (240, 300)], vec![]),
        apply_fill_changes(&state, &mut job, &[], &f1_config(), WatchBotMoney::KRW,
            "J", chrono::DateTime::from_timestamp(250, 0).unwrap()),
    ).await;
    assert!(result.is_ok(), "entry must ignore flat-period gaps: {result:?}");
    let row = &job.stocks[0];
    assert_eq!(row.strategy_qty, Some(10));
    assert_eq!(row.protect.cursor_ts, Some(180));
    assert_eq!(row.protect.peak, Some(100.0)); // Only the fill price, not pre-entry bars.
    assert!(row.protect.gap.is_none());
    assert!(!row.protect.latched);
}
fn f1_bar(ts: i64, close: f64) -> crate::history_cache::Bar {
    crate::history_cache::Bar { bar_observed_at: None, current_bar: false, provider_received: false, candle: crate::candle::Candle::new(ts, close, close, close, close, 1.0), state: crate::candle_expectations::PeriodState::Closed, settlement_at: ts + 60 }
}

#[test]
fn f1_zero_volume_received_bar_and_entry_cursor() {
    let config = f1_config();
    let mut row = WatchBotStockRuntime { strategy_qty: Some(10), strategy_cost_amount: Some(1000), ..Default::default() };
    on_fill(&mut row, Side::Buy, 0, 100.0);
    row.protect.cursor_ts = Some(0);
    let mut zero = f1_bar(60, 110.0); zero.candle.volume = 0.0;
    consume_bars(&mut row, &config, WatchBotMoney::KRW, std::slice::from_ref(&zero), 120);
    assert_eq!(row.protect.cursor_ts, Some(60));
    assert_eq!(row.protect.peak, Some(110.0));
    assert_eq!(row.protect.exit_level, Some(104.5));
    consume_bars(&mut row, &config, WatchBotMoney::KRW, &[zero, f1_bar(180, 100.0)], 240);
    assert_eq!(row.protect.cursor_ts, Some(180));
    assert!(row.protect.latched);
    assert!(row.protect.gap.is_none());
    // The last actual received close is a valid entry baseline, with no phantom60.
    let mut flat = WatchBotStockRuntime::default();
    let (_, cursor) = apply_history(&mut flat, &config, WatchBotMoney::KRW,
        &[f1_bar(0, 200.0)], &[(0, 60)], 130, None);
    assert_eq!(cursor, Some(0));
    let mut fill = WatchBotFill { side: "BUY".into(), quantity: 10, price: 100, gross_amount: Some(1000), ..Default::default() };
    apply_fill_delta(&mut flat, &mut fill, &config, WatchBotMoney::KRW, cursor).unwrap();
    assert_eq!(flat.protect.cursor_ts, Some(0));
    assert_eq!(flat.protect.peak, Some(100.0));
    assert_eq!(entry_cursor(&[(0,60),(60,120),(180,240)],120),Some(60));
    assert_eq!(entry_cursor(&[(0,60),(60,120),(180,240)],300),Some(180));
    let mut forming=f1_bar(120,999.0);
    forming.state=crate::candle_expectations::PeriodState::Forming;
    forming.current_bar=true;
    let mut flat=WatchBotStockRuntime::default();
    let (_,cursor)=apply_history(&mut flat,&config,WatchBotMoney::KRW,
        &[f1_bar(0,200.0),forming],&[(0,60),(120,180)],130,None);
    assert_eq!(cursor,Some(0));
    assert!(flat.protect.gap.is_some(),"latest received bar is still forming");
    assert!(apply_fill_delta(&mut flat,&mut fill,&config,WatchBotMoney::KRW,cursor).is_err());
    assert_eq!(flat.strategy_qty.unwrap_or_default(),0);
}

#[test]
fn f1_operator_tracking_starts_at_adjustment_without_replay() {
    let config = f1_config();
    let mut row = WatchBotStockRuntime { strategy_qty: Some(5), strategy_cost_amount: Some(500), ..Default::default() };
    row.protect.exit_level = Some(999.0); row.protect.trail_armed = true;
    ownership_quantity_changed(&mut row, 0, 130, &[]);
    let saved: WatchBotStockRuntime = serde_json::from_value(serde_json::to_value(&row).unwrap()).unwrap();
    assert_eq!(saved.protect.gap.as_ref().unwrap().since, 130);
    assert!(!initialize_owned_tracking(&mut row, &[], &[], 130));
    apply_history(&mut row, &config, WatchBotMoney::KRW, &[f1_bar(60, 100.0)], &[(60,120)], 130, Some(130));
    assert_eq!(row.protect.cursor_ts, Some(60));
    assert_eq!(row.protect.peak, Some(100.0));
    assert!(!row.protect.trail_armed);
    assert!(row.protect.exit_level.is_none());
    let before = serde_json::to_value(&row.protect).unwrap();
    row.strategy_qty = Some(3);
    ownership_quantity_changed(&mut row, 5, 140, &[]);
    assert_eq!(serde_json::to_value(&row.protect).unwrap(), before);
    row.protect.latched = true;
    row.strategy_qty = Some(0);
    let unresolved = WatchBotFill { client_intent_id: Some("pending".into()), stock_code: row.code.clone(), side: "SELL".into(), reconciliation_status: Some("submission_unknown".into()), ..Default::default() };
    ownership_quantity_changed(&mut row, 3, 150, &[unresolved]);
    assert!(row.protect.latched);
    assert!(row.protect.peak.is_none());
    settle(&mut row, &[]);
    assert!(!row.protect.latched);
}

#[tokio::test]
async fn f1_deferred_x_does_not_block_y_fill_or_protection() {
    use super::super::{evaluation, event_runtime};
    let test_temp = crate::test_temp::TestTempDir::new("spl-f1-events");
    let root = test_temp.path().to_path_buf();
    let state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
    let mut job = job("f1", &["X".into(), "Y".into()], 10);
    let config = f1_config();
    for (symbol, ts) in [("X", 130), ("X", 150), ("Y", 160)] {
        job.runtime_events.push(WatchBotRuntimeEventRecord {
            dedupe_key: format!("{symbol}-{ts}"), status: "accepted".into(),
            event: WatchBotRuntimeEventEnvelope { kind: "order_fill".into(), symbol: symbol.into(), event_at: chrono::DateTime::from_timestamp(ts, 0).unwrap().to_rfc3339(), ..Default::default() }, ..Default::default()
        });
    }
    let expected = vec![(0, 60), (60, 120), (120, 180)];
    let mut excluded = std::collections::HashSet::new();
    let first = event_runtime::next_pending_runtime_event_except(&job, &excluded).unwrap();
    assert_eq!(first.dedupe_key, "X-130");
    let mut xfill = WatchBotFill { id: "x".into(), stock_code: "X".into(), side: "BUY".into(), quantity: 10, price: 100, gross_amount: Some(1000), ..Default::default() };
    let (_, cursor) = TEST_HISTORY.scope((vec![], expected.clone(), vec![]), advance(&state, &job.config, &mut job.stocks[0], &config, WatchBotMoney::KRW, "J", chrono::DateTime::from_timestamp(130, 0).unwrap())).await;
    assert!(apply_fill_delta(&mut job.stocks[0], &mut xfill, &config, WatchBotMoney::KRW, cursor).is_err());
    excluded.insert("X".into());
    let next = event_runtime::next_pending_runtime_event_except(&job, &excluded).unwrap();
    assert_eq!(next.dedupe_key, "Y-160");
    let mut yfill = xfill; yfill.id = "y".into(); yfill.stock_code = "Y".into();
    job.fills.push(yfill);
    TEST_HISTORY.scope((vec![f1_bar(0, 200.0), f1_bar(60, 100.0)], expected, vec![]), apply_fill_changes(&state, &mut job, &[], &config, WatchBotMoney::KRW, "J", chrono::DateTime::from_timestamp(160, 0).unwrap())).await.unwrap();
    assert_eq!(job.stocks[0].strategy_qty.unwrap_or_default(), 0);
    assert_eq!(job.stocks[1].strategy_qty, Some(10));
    assert_eq!(job.stocks[1].protect.peak, Some(100.0));
    let mut row = job.stocks[1].clone();
    TEST_HISTORY.scope((vec![f1_bar(120, 90.0)], vec![(120, 180)], vec![]), evaluation::advance_protection(&state, &job, &mut row, &config, WatchBotMoney::KRW, "J", chrono::DateTime::from_timestamp(180, 0).unwrap(), false, false)).await;
    let decision = evaluation::protection_order_decision(&row, &[], OrderDecision::None, "", &config, None, 10, true, false, None, None);
    assert!(matches!(decision, OrderDecision::Ready { side: Side::Sell, quantity: 10, .. }));
    row.protect.latched = false;
    let risk = evaluation::protection_order_decision(&row, &[], OrderDecision::Ready { side: Side::Sell, quantity: 1, signal_label: "SELL", note: None }, "STOP_LOSS", &config, None, 10, true, false, None, None);
    assert!(matches!(risk, OrderDecision::Ready { quantity: 10, .. }));
    event_runtime::mark_runtime_event_processed(&mut job, &next.dedupe_key).unwrap();
    excluded.clear();
    assert_eq!(event_runtime::next_pending_runtime_event_except(&job, &excluded).unwrap().dedupe_key, "X-130");
}

#[test]
fn f1_evaluation_sell_gates_leave_no_intent_until_confirmed() {
    use super::super::evaluation;
    let mut job = job("gates", &["X".into(), "Y".into()], 10);
    job.ownership.positions.insert("X".into(), WatchBotOwnedPosition {
        diagnostic: WatchBotOwnershipDiagnostic { mismatch_status: "confirmed".into(), ..Default::default() }, ..Default::default()
    });
    let config = f1_config();
    let raw = || OrderDecision::Ready { side: Side::Sell, quantity: 10, signal_label: "SELL", note: None };
    for (code, latched, cancel, expected_count) in [
        ("X", false, StopCancelResult::Confirmed, 0),
        ("X", true, StopCancelResult::Confirmed, 0),
        ("Y", true, StopCancelResult::from_result(Err(c1_cancel_error(false))), 0),
        ("Y", true, StopCancelResult::Confirmed, 1),
    ] {
        let mut row = WatchBotStockRuntime { code: code.into(), strategy_qty: Some(10), broker_stop_order_no: Some("stop".into()), ..Default::default() };
        row.protect.latched = latched;
        let decision = evaluation::protection_order_decision(&row, &job.fills, raw(), "", &config, None, 10, true, false, None, None);
        let decision = evaluation::protection_order_gate(decision, &job, &row, None, "2026-09-04");
        if let OrderDecision::Ready { side, quantity, signal_label, .. } = decision {
            let intent = evaluation::protected_live_intent(&mut row, Some(cancel), |row| super::super::reconcile::new_live_order_intent(
                row, side, quantity, 100.0, WatchBotMoney::KRW, "ls", "prod", "fixture", signal_label,
                "market", None, None, 0, None, BTreeMap::new()).unwrap());
            if let Some(intent) = intent {
                job.fills.push(intent.fill);
            } else {
                assert_eq!(row.broker_stop_order_no.as_deref(), Some("stop"));
                assert!(row.protect.latched);
            }
        }
        assert_eq!(job.fills.len(), expected_count, "{code}, latch={latched}");
    }
}

#[tokio::test]
async fn degate_owned_received_zero_volume_restart_and_gapless_history() {
    let test_temp = crate::test_temp::TestTempDir::new("w4b-owned");
    let root = test_temp.path().to_path_buf();
    let state = crate::series_fetch::tests::n7f_test_state(&root,"http://127.0.0.1:1");
    let mut job = job("received", &["005930".into()],10);
    job.config.signal_timeframe="1m".into();
    let config=f1_config();
    let row=&mut job.stocks[0];
    row.strategy_qty=Some(10); row.strategy_cost_amount=Some(1000);
    ownership_quantity_changed(row,0,130,&[]);
    let mut zero=f1_bar(180,120.0); zero.candle.volume=0.0;
    let bars=vec![f1_bar(0,999.0),f1_bar(60,100.0),zero.clone()];
    let calendar_only=vec![(0,60),(60,120),(120,180),(180,240),(240,300),(300,360)];
    let no_trade=vec![crate::history_cache::Continuity{ts:180,state:crate::history_cache::Health::NoTrade}];
    TEST_BAR_VISITS.scope(std::cell::RefCell::new(Vec::new()),async {
        TEST_HISTORY.scope((bars,calendar_only.clone(),no_trade.clone()),
            advance(&state,&job.config,row,&config,WatchBotMoney::KRW,"J",chrono::DateTime::from_timestamp(240,0).unwrap())).await;
        assert_eq!(TEST_BAR_VISITS.with(|v|v.borrow().clone()),vec![180]);
        assert_eq!(row.protect.cursor_ts,Some(180));
        assert_eq!(row.protect.peak,Some(120.0));
        assert_eq!(row.protect.exit_level,Some(114.0));
        assert!(row.protect.trail_armed && !row.protect.latched);
        assert!(row.protect.gap.is_none());
        super::super::ledger::refresh_strategy_row_metrics(row,120.0,WatchBotMoney::KRW);
        assert_eq!(row.strategy_unrealized_pnl,Some(200));
        // Persist/restart the real row, including the last processed label.
        let mut restored:WatchBotStockRuntime=serde_json::from_slice(&serde_json::to_vec(row).unwrap()).unwrap();
        zero.candle.close=999.0;
        let next=vec![f1_bar(60,100.0),zero,f1_bar(300,110.0)];
        for _ in 0..2 {
            TEST_HISTORY.scope((next.clone(),calendar_only.clone(),no_trade.clone()),
                advance(&state,&job.config,&mut restored,&config,WatchBotMoney::KRW,"J",chrono::DateTime::from_timestamp(360,0).unwrap())).await;
        }
        assert_eq!(TEST_BAR_VISITS.with(|v|v.borrow().clone()),vec![180,300]);
        assert_eq!(restored.protect.cursor_ts,Some(300));
        assert_eq!(restored.protect.peak,Some(120.0));
        assert_eq!(restored.protect.exit_level,Some(114.0));
        assert!(restored.protect.latched && restored.protect.gap.is_none());
        assert_eq!(restored.protect.latch_bar_ts,Some(300));
        super::super::ledger::refresh_strategy_row_metrics(&mut restored,110.0,WatchBotMoney::KRW);
        assert_eq!(restored.strategy_unrealized_pnl,Some(100));
        let mut sell=WatchBotFill{side:"SELL".into(),quantity:10,price:110,gross_amount:Some(1100),..Default::default()};
        apply_fill_delta(&mut restored,&mut sell,&config,WatchBotMoney::KRW,Some(300)).unwrap();
        assert_eq!(restored.strategy_qty,Some(0));
        assert_eq!(restored.strategy_realized_pnl,Some(100));
        assert_eq!(sell.realized_pnl,Some(100));
    }).await;
}

#[tokio::test]
async fn degate_unverified_received_price_and_real_failure_preserve_protection() {
    use std::sync::{Arc,atomic::{AtomicBool,Ordering}};
    let _guard=crate::history_cache::lock_owner_tests();
    let test_temp = crate::test_temp::TestTempDir::new("w4b-fetch");
    let root = test_temp.path().to_path_buf();
    let failed=Arc::new(AtomicBool::new(false));
    let app=axum::Router::new().route("/internal/candle-ingestion/history-cache/:symbol",axum::routing::get({
        let failed=failed.clone();move |axum::extract::Query(q):axum::extract::Query<std::collections::HashMap<String,String>>| {let failed=failed.clone();async move {
            if failed.load(Ordering::SeqCst) {return (axum::http::StatusCode::SERVICE_UNAVAILABLE,axum::Json(json!({})));}
            let rows=if q["from"].as_str() <= "20261002" && "20261002" <= q["to"].as_str() {
                vec![json!({"stck_bsop_date":"20261002","stck_oprc":120,"stck_hgpr":120,"stck_lwpr":120,"stck_clpr":120,"acml_vol":0})]
            } else { vec![] };
            (axum::http::StatusCode::OK,axum::Json(json!({"rt_cd":"0","output2":rows})))
        }}
    }));
    let listener=tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url=format!("http://{}",listener.local_addr().unwrap());
    let server=tokio::spawn(async move{axum::serve(listener,app).await.unwrap();});
    let state=crate::series_fetch::tests::n7f_test_state(&root,&url);
    let now:chrono::DateTime<Utc>="2026-10-03T00:00:00Z".parse().unwrap();
    let mut response=super::super::history::fetch(&state,"005930","self","1d","J",now,1,None).await.unwrap();
    assert_eq!(response.health,crate::history_cache::Health::Healthy);
    assert!(response.verified);
    response.verified=false;
    response.health=crate::history_cache::Health::Unverified;
    response.reason=Some("calendar_unverified".into());
    let delayed_end=response.bars[0].settlement_at+60;
    response.bars[0].settlement_at=delayed_end;
    let (bars,received)=received_history(response).unwrap();
    assert_eq!(received[0].1,bars[0].settlement_at);
    assert_eq!(received[0].1,delayed_end);
    let config=f1_config();
    let mut job=job("failure",&["005930".into()],10); job.config.signal_timeframe="1d".into();
    let row=&mut job.stocks[0];row.strategy_qty=Some(10);row.strategy_cost_amount=Some(1000);row.protect.peak=Some(100.0);
    let (_,before_cursor)=apply_history(row,&config,WatchBotMoney::KRW,&bars,&received,delayed_end-1,None);
    assert_eq!(before_cursor,None);
    assert_eq!(row.protect.cursor_ts,None);
    assert_eq!(row.protect.peak,Some(100.0));
    let (_,at_cursor)=apply_history(row,&config,WatchBotMoney::KRW,&bars,&received,delayed_end,None);
    assert_eq!(at_cursor,Some(bars[0].candle.ts));
    assert_eq!(row.protect.peak,Some(120.0));
    assert!(row.protect.gap.is_none());
    let cursor=row.protect.cursor_ts;
    assert_eq!(cursor,Some("2026-10-02T00:00:00Z".parse::<chrono::DateTime<Utc>>().unwrap().timestamp()));
    row.protect.latched=true;
    failed.store(true,Ordering::SeqCst);
    advance(&state,&job.config,row,&config,WatchBotMoney::KRW,"J",now).await;
    assert_eq!(row.protect.cursor_ts,cursor);
    assert_eq!(row.protect.peak,Some(120.0));
    assert_eq!(row.protect.gap.as_ref().unwrap().reason,"fetch_failed");
    assert_eq!(row.last_order_message.as_deref(),Some("보호 기준 조회 실패"));
    assert!(row.protect.latched);
    let sell=super::super::evaluation::protection_order_decision(row,&[],OrderDecision::None,"",&config,None,10,true,false,None,None);
    assert!(matches!(sell,OrderDecision::Ready{side:Side::Sell,quantity:10,..}));
    server.abort();let _=server.await;
}

#[tokio::test]
async fn degate_duplicate_received_label_processes_first_price_once() {
    let config=f1_config();
    let mut row=WatchBotStockRuntime{strategy_qty:Some(10),strategy_cost_amount:Some(1000),..Default::default()};
    row.protect.peak=Some(100.0);row.protect.cursor_ts=Some(0);
    let bars=vec![f1_bar(60,110.0),f1_bar(60,999.0),f1_bar(180,100.0)];
    TEST_BAR_VISITS.scope(std::cell::RefCell::new(Vec::new()),async {
        consume_bars(&mut row,&config,WatchBotMoney::KRW,&bars,240);
        assert_eq!(TEST_BAR_VISITS.with(|v|v.borrow().clone()),vec![60,180]);
        assert_eq!(row.protect.peak,Some(110.0));
        assert_eq!(row.protect.exit_level,Some(104.5));
        assert_eq!(row.protect.latch_bar_ts,Some(180));
        assert_eq!(row.protect.cursor_ts,Some(180));
    }).await;
}


fn c1_cancel_error(rejected: bool) -> String {
    let raw = if rejected { br#"{"return_code":1}"#.as_slice() }
        else { br#"{"return_code":0,"ord_no":null}"#.as_slice() };
    crate::order_response::classify("kiwoom", "", "kt10003", 200, raw, true).error_json().to_string()
}

#[test]
fn stop_cancel_uses_common_outcomes_never_error_prose() {
    let rejected = c1_cancel_error(true);
    let unknown = c1_cancel_error(false);
    let denial = crate::n18_order_guard::error_json(&crate::n18_order_guard::input_denial(true)).to_string();
    assert!(matches!(StopCancelResult::from_result(Ok(())), StopCancelResult::Confirmed));
    for error in [rejected, denial] {
        assert!(matches!(StopCancelResult::from_result(Err(error)), StopCancelResult::Failed(_)));
    }
    for error in [unknown, "RPC read failed (rt_cd=1)".into(), "reject timeout".into()] {
        assert!(matches!(StopCancelResult::from_result(Err(error)), StopCancelResult::Unknown(_)));
    }
}

#[test]
fn every_contract_broker_releases_a_dead_buy_slot_and_keeps_live_ones() {
    // Every broker in the shared stop contract must be covered here, so a new broker cannot skip release_from_history.
    let contract: BTreeMap<String, Value> =
        serde_json::from_str(include_str!("../../../contracts/broker-stop-contract.json")).unwrap();
    let mut contract_brokers: Vec<String> =
        contract.keys().map(|key| key.split('/').next().unwrap().to_string()).collect();
    contract_brokers.dedup();
    assert_eq!(contract_brokers, ["kis", "kiwoom", "ls", "toss"]);

    // (status, cancelled) -> released per broker/market; kis KR keys on status text, kis US/ls on the flag.
    let dead = |provider: &str, is_us: bool| -> (String, bool) {
        match (provider, is_us) {
            ("kis", false) => ("cancelled".into(), false),
            ("toss", _) => ("CANCELED".into(), false),
            ("kiwoom", false) => ("취소".into(), true),
            ("kiwoom", true) => ("주문거부".into(), false),
            _ => ("".into(), true),
        }
    };
    for provider in contract_brokers {
        for is_us in [false, true] {
            let run = |status: &str, cancelled: bool, filled_qty: u64| {
                let mut fill = WatchBotFill {
                    id: "buy".into(),
                    timestamp: "2026-09-21T08:00:00+09:00".into(),
                    stock_code: "005930".into(),
                    side: "BUY".into(),
                    provider: provider.to_uppercase(),
                    order_id: Some("1".into()),
                    ..Default::default()
                };
                reserve(&mut fill, WatchBotMoney::KRW);
                let today = fill.buy_slot.as_ref().unwrap().date.clone();
                release_from_history(
                    &mut fill,
                    &GatewayOrderHistoryOrder {
                        order_no: "1".into(),
                        status: status.into(),
                        cancelled,
                        filled_qty,
                        ..Default::default()
                    },
                    &today,
                    is_us,
                );
                fill.buy_slot.unwrap().state
            };
            let (status, cancelled) = dead(&provider, is_us);
            assert_eq!(run(&status, cancelled, 0), Slot::Released, "{provider} us={is_us} dead");
            assert_eq!(run(&status, cancelled, 1), Slot::Reserved, "{provider} us={is_us} partial fill");
            assert_eq!(run("접수", false, 0), Slot::Reserved, "{provider} us={is_us} live");
        }
    }

    for (status, expected) in [
        ("취소", Slot::Released),
        ("CANCELED", Slot::Released),
        ("거부", Slot::Released),
        ("주문거부", Slot::Released),
        ("REJECTED", Slot::Released),
        ("취소거부", Slot::Reserved),
        ("정정거부", Slot::Reserved),
        ("취소 거부", Slot::Reserved),
        ("정정요청거부", Slot::Reserved),
        ("CANCEL_REJECTED", Slot::Reserved),
        ("filled", Slot::Reserved),
        ("확인", Slot::Reserved),
        ("", Slot::Reserved),
    ] {
        for is_us in [false, true] {
            // cancelled=true accompanies a rejected cancel in the worst case; it must not release.
            let mut fill = WatchBotFill {
                provider: "kiwoom".into(),
                order_id: Some("1".into()),
                buy_slot: Some(WatchBotBuySlot { date: "2026-09-21".into(), state: Slot::Reserved }),
                ..Default::default()
            };
            release_from_history(
                &mut fill,
                &GatewayOrderHistoryOrder {
                    order_no: "1".into(),
                    status: status.into(),
                    cancelled: status.contains("취소"),
                    ..Default::default()
                },
                "2026-09-21",
                is_us,
            );
            assert_eq!(fill.buy_slot.unwrap().state, expected, "kiwoom us={is_us} {status}");
        }
    }
}

#[test]
fn n1_full_risk_exits_ignore_bull_fraction_but_general_sells_do_not() {
    let config = ProtectConfig {
        regime: Some(protection::RegimeConfig {
            bull_floor: 0.0,
            regime_lookback: 1,
            rsi_period: 1,
            trend_period: 1,
            bull_sell_fraction: Some(0.5),
        }),
        ..Default::default()
    };
    let ready = |label: &'static str| OrderDecision::Ready {
        side: Side::Sell,
        quantity: 10,
        signal_label: label,
        note: None,
    };
    let run = |reason: &str| match sell_decision(ready("SELL"), reason, &config, Some(true), 10) {
        OrderDecision::Ready { quantity, signal_label, .. } => (quantity, signal_label),
        other => panic!("unexpected {other:?}"),
    };
    for r in ["STOP_LOSS", "BREAK_EVEN", "TRAILING_STOP", "TIME_STOP", "TIME_WINDOW_GUARD"] {
        assert_eq!(run(r), (10, r), "{r}");
    }
    assert_eq!(run("TAKE_PROFIT").0, 5);
    assert_eq!(run("청산 조건 충족: 매도").0, 5);
}
