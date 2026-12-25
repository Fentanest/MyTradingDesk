//! WTS #140 R5a: shared BT↔WTS parity fixture (`contracts/strategy/fixtures/portfolio-risk-parity-v1.json`)
//! against the real watch-bot functions, plus D540 merge / API / fail-closed safety cases.
//! Mock and fixture inputs only — no broker or order calls.
use super::portfolio_risk::*;
use super::*;
use crate::candle::Candle;
use crate::graph_runtime::risk_policy::{EffectiveRiskPolicy, JobRiskPolicy};
use serde_json::{json, Value};

fn fixture() -> Value {
    let path = concat!(
        env!("CARGO_MANIFEST_DIR"),
        "/../../../contracts/strategy/fixtures/portfolio-risk-parity-v1.json"
    );
    serde_json::from_str(&std::fs::read_to_string(path).unwrap()).unwrap()
}

fn close_to(actual: f64, expected: &Value, what: &str) {
    let tol = fixture()["abs_tol"].as_f64().unwrap();
    let expected = expected.as_f64().unwrap();
    assert!((actual - expected).abs() <= tol, "{what}: {actual} vs {expected}");
}

fn hlc_candles(bars: &Value) -> Vec<Candle> {
    bars.as_array()
        .unwrap()
        .iter()
        .enumerate()
        .map(|(i, b)| {
            let [h, l, c] = [0, 1, 2].map(|k| b[k].as_f64().unwrap());
            Candle::new(i as i64 * 60, c, h, l, c, 1.0)
        })
        .collect()
}

fn close_candles(closes: &Value) -> Vec<Candle> {
    closes
        .as_array()
        .unwrap()
        .iter()
        .enumerate()
        .map(|(i, c)| {
            let c = c.as_f64().unwrap();
            Candle::new(i as i64 * 86_400, c, c, c, c, 1.0)
        })
        .collect()
}

fn yaml_policy(yaml: &str) -> (crate::parser::KisStrategy, EffectiveRiskPolicy) {
    let doc = crate::parser::parse_yaml_str(yaml).unwrap();
    let policy = EffectiveRiskPolicy::resolve(&doc, &JobRiskPolicy::default());
    (doc, policy)
}

fn job(extra: Value) -> WatchBotJobConfig {
    let mut value = json!({"id": "r5a", "name": "r5a", "strategy_name": "r5a"});
    value.as_object_mut().unwrap().extend(extra.as_object().unwrap().clone());
    serde_json::from_value(value).unwrap()
}

#[test]
fn parity_yaml_resolves_and_merges_with_an_empty_job() {
    let f = fixture();
    let (doc, policy) = yaml_policy(f["yaml"].as_str().unwrap());
    policy.validate(true).unwrap();
    assert_eq!(
        crate::graph_runtime::model::validate_position_sizing(&doc),
        Ok(Some(crate::graph_runtime::model::PositionSizingRule::AtrRisk {
            value_pct: 1.0,
            atr_period: 3,
            atr_multiplier: 2.0
        }))
    );
    let merged = merge_portfolio_risk(&policy, &job(json!({})));
    assert_eq!(merged.max_open_positions, Some(2));
    assert_eq!(merged.daily_loss_limit_pct, Some(2.0));
    assert_eq!(merged.max_drawdown_limit_pct, Some(10.0));
    assert_eq!(merged.min_cash_reserve_pct, Some(10.0));
    assert_eq!(merged.volatility_target_annual_pct, Some(15.0));
    assert_eq!(merged.volatility_lookback_bars, Some(3));
    assert_eq!(merged.sources["min_cash_reserve_pct"], "risk");
}

#[test]
fn parity_annualization_bars_per_year() {
    for case in fixture()["annualization_bars_per_year"]["cases"].as_array().unwrap() {
        let span = match (case["market"].as_str().unwrap(), case["session"].as_str()) {
            ("KR", Some("NX_UN")) => MinuteSessionSpan::KrExtended,
            ("US", Some("pre_reg_after")) => MinuteSessionSpan::Chronological,
            ("US", Some("with_daytime")) => MinuteSessionSpan::ChronologicalWithDaytime,
            _ => MinuteSessionSpan::Regular,
        };
        let actual = bars_per_year_for(case["interval"].as_str().unwrap(), span);
        match case["bars_per_year"].as_f64() {
            Some(expected) => assert_eq!(actual, Some(expected), "{case}"),
            None => assert!(actual.is_none() && case["fail_closed"] == true, "{case}"),
        }
    }
    // KR NX/UN history coordinates select the 720-minute span; J stays 390.
    let key = |session: &str| crate::history_cache::Key {
        market: "kr".into(),
        axis: session.into(),
        symbol: "005930".into(),
        timeframe: "1m".into(),
        adjusted: false,
        session: session.into(),
    };
    assert_eq!(MinuteSessionSpan::of(&key("NX")), MinuteSessionSpan::KrExtended);
    assert_eq!(MinuteSessionSpan::of(&key("UN")), MinuteSessionSpan::KrExtended);
    assert_eq!(MinuteSessionSpan::of(&key("J")), MinuteSessionSpan::Regular);
}

#[test]
fn parity_atr_risk_and_volatility_target_with_fail_closed_cases() {
    let f = fixture();
    let section = &f["atr_risk_and_volatility_target"];
    let money = WatchBotMoney::KRW;
    let candles = hlc_candles(&section["bars_hlc"]);
    let atr = |c: &[Candle], period| {
        let (h, l, cl): (Vec<_>, Vec<_>, Vec<_>) = (
            c.iter().map(|x| x.high).collect(),
            c.iter().map(|x| x.low).collect(),
            c.iter().map(|x| x.close).collect(),
        );
        *crate::indicators::atr(&h, &l, &cl, period).last().unwrap()
    };
    close_to(atr(&candles, 3), &section["expected"]["atr"], "atr");
    let base = atr_risk_quantity(&candles, 10_000_000, 1.0, 3, 2.0, money).unwrap();
    assert_eq!(base, section["expected"]["base_qty"].as_u64().unwrap());

    let vol = &section["volatility_target"];
    let closes = close_candles(&vol["closes"]);
    let decision = volatility_target_quantity(&closes, base, "1d", 15.0, 3, 1.0, MinuteSessionSpan::Regular).unwrap();
    close_to(decision.realised_annual_pct, &vol["expected"]["realised_annual_pct"], "realised");
    close_to(decision.scale, &vol["expected"]["scale"], "scale");
    assert_eq!(decision.quantity, vol["expected"]["final_qty"].as_u64().unwrap());

    // Every fail-closed case is an explicit error — never a fallback to the base quantity.
    for case in section["fail_closed"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        let regular = MinuteSessionSpan::Regular;
        let blocked = match name {
            "atr_zero" | "atr_not_ready" | "qty_zero_after_floor" => atr_risk_quantity(
                &hlc_candles(&case["bars_hlc"]),
                case["equity"].as_u64().unwrap_or(10_000_000),
                1.0,
                case["atr_period"].as_u64().unwrap() as usize,
                2.0,
                money,
            )
            .is_err(),
            "unknown_bars_per_year" => {
                volatility_target_quantity(&closes, base, case["interval"].as_str().unwrap(), 15.0, 3, 1.0, regular).is_err()
            }
            _ => volatility_target_quantity(&close_candles(&case["closes"]), base, "1d", 15.0, 3, 1.0, regular).is_err(),
        };
        assert!(blocked, "{name} must block entry");
    }
    // Equity unknown (0) also fails closed.
    assert!(atr_risk_quantity(&candles, 0, 1.0, 3, 2.0, money).is_err());
}

#[test]
fn parity_daily_loss_mdd_breakers_and_trading_dates() {
    let f = fixture();
    let section = &f["daily_loss_and_mdd_circuit_breaker"];
    for case in section["session_trading_date"].as_array().unwrap() {
        let expected = case["trading_date"].as_str().unwrap();
        if case["granularity"] == "daily" {
            // Daily bars keep their stored date; no timezone re-conversion exists on that path.
            assert_eq!(case["stored_date"].as_str().unwrap(), expected);
            continue;
        }
        let ts = chrono::DateTime::parse_from_rfc3339(case["local_ts"].as_str().unwrap()).unwrap().timestamp();
        let money = if case["market"] == "US" { WatchBotMoney::USD } else { WatchBotMoney::KRW };
        assert_eq!(market_date_key(ts, money), expected, "{case}");
    }

    let daily = &section["daily_loss"];
    let limits = PortfolioRiskLimits {
        daily_loss_limit_pct: daily["limit_pct"].as_f64(),
        max_drawdown_limit_pct: None,
        consecutive_loss_limit: None,
    };
    let day_start = daily["day_start_equity"].as_u64().unwrap();
    for step in daily["steps"].as_array().unwrap() {
        let equity = step["equity"].as_u64().unwrap();
        close_to(daily_loss_pct(equity, day_start), &step["loss_pct"], "loss_pct");
        let state = PortfolioRiskState { equity, day_start_equity: day_start, peak_equity: day_start, consecutive_losses: 0 };
        let gate = evaluate_circuit_breakers(&limits, &state);
        assert_eq!(gate.is_blocked(), step["new_buy"] == "block", "{step}");
    }
    // A new trading date reseeds day_start from the first equity and releases the breaker.
    let next = &daily["next_trading_day"];
    let first = next["first_equity"].as_u64().unwrap();
    let t = update_circuit_tracking(day_start, Some("2026-12-14"), day_start, 0, first, "2026-12-15", 0, 0);
    assert_eq!(t.day_start_equity, next["reseeded_day_start_equity"].as_u64().unwrap());
    let state = PortfolioRiskState { equity: first, day_start_equity: t.day_start_equity, peak_equity: t.peak_equity, consecutive_losses: 0 };
    assert!(!evaluate_circuit_breakers(&limits, &state).is_blocked());

    let mdd = &section["mdd"];
    let limits = PortfolioRiskLimits { daily_loss_limit_pct: None, max_drawdown_limit_pct: mdd["limit_pct"].as_f64(), consecutive_loss_limit: None };
    let mut peak = mdd["initial_peak_equity"].as_u64().unwrap();
    for step in mdd["steps"].as_array().unwrap() {
        let equity = step["equity"].as_u64().unwrap();
        peak = update_circuit_tracking(equity, Some("2026-12-14"), peak, 0, equity, "2026-12-14", 0, 0).peak_equity;
        assert_eq!(peak, step["peak_equity"].as_u64().unwrap());
        close_to(drawdown_pct(equity, peak), &step["drawdown_pct"], "drawdown");
        let state = PortfolioRiskState { equity, day_start_equity: equity, peak_equity: peak, consecutive_losses: 0 };
        assert_eq!(evaluate_circuit_breakers(&limits, &state).is_blocked(), step["new_buy"] == "block", "{step}");
    }
}

#[test]
fn parity_min_cash_reserve() {
    let f = fixture();
    let section = &f["min_cash_reserve_pct"];
    let pct = section["pct"].as_f64().unwrap();
    for case in section["reserve_rounding"].as_array().unwrap() {
        assert_eq!(cash_reserve_amount(case["equity"].as_u64().unwrap(), pct), case["reserve"].as_u64().unwrap(), "{case}");
    }
    let costs = JobExecutionCostSettings::flat(Some(0.02), None, 0.0);
    let single = &section["single_symbol"];
    let spendable = spendable_cash_with_reserve(
        single["available_cash"].as_u64().unwrap(),
        single["equity"].as_u64().unwrap(),
        Some(pct),
    );
    assert_eq!(spendable, single["spendable_cash"].as_u64().unwrap());
    assert_eq!(sizing::effective_buy_unit_amount(50_000, &costs), single["unit_cost_incl_fee"].as_u64().unwrap());
    assert_eq!(sizing::affordable_quantity_for_cash(spendable, 50_000, &costs), single["max_qty"].as_u64().unwrap());

    // Multi-symbol cycle: WTS pre-reserves once (real `spendable_cash_with_reserve`) and splits the
    // remainder evenly across same-rank BUYs, while the fixture allocates sequentially (N2). Both keep
    // the reserve; the real WTS allocation is asserted end-to-end in `r5a_cycle_tests` (cycle (a)).
    let multi = &section["multi_symbol_same_cycle"];
    let (equity, available) = (multi["equity"].as_u64().unwrap(), multi["available_cash"].as_u64().unwrap());
    let planned = spendable_cash_with_reserve(available, equity, Some(pct));
    assert_eq!(planned, multi["spendable_start"].as_u64().unwrap());
    assert_eq!(planned + cash_reserve_amount(equity, pct), available, "pre-deduction + reserve = available cash");
    let fixture_final = multi["final_cash"].as_u64().unwrap();
    assert!(fixture_final >= cash_reserve_amount(equity, pct) && multi["final_cash_not_below_reserve"] == true);
    assert_eq!(cash_reserve_amount(1_000, f64::NAN), 1_000, "non-finite reserve fails closed");
}

#[test]
fn parity_max_open_positions() {
    // WTS counts the cycle-start holdings (+ pending BUYs) and does not credit a same-cycle SELL (N1).
    // The fixture frees the slot in a sell-first pass; that single case is a documented WTS divergence.
    const WTS_DIVERGES: [&str; 1] = ["two_pass_sell_frees_slot"];
    let f = fixture();
    let section = &f["max_open_positions"];
    let limit = section["limit"].as_u64();
    for case in section["cases"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        let holdings: std::collections::BTreeSet<String> = case["holdings"].as_object().unwrap().keys().cloned().collect();
        let cycle_start_open = holdings.len() as u64;
        let mut opened = 0u64;
        for s in case["signals"].as_array().unwrap().iter().filter(|s| s["side"] == "buy") {
            let symbol = s["symbol"].as_str().unwrap();
            let is_new = !holdings.contains(symbol);
            let allowed = position_count_allows_new_entry(cycle_start_open, opened, is_new, limit);
            if allowed && is_new {
                opened += 1;
            }
            let expected = case["expected"].as_array().unwrap().iter().find(|e| e["symbol"] == symbol && e["pass"] != 1).unwrap();
            let fixture_allows = expected["decision"] == "allow";
            if WTS_DIVERGES.contains(&name) {
                assert!(fixture_allows && !allowed, "{name}: WTS stays conservative, fixture allows");
            } else {
                assert_eq!(allowed, fixture_allows, "{name}");
                if let Some(after) = expected["open_positions_after"].as_u64() {
                    assert_eq!(cycle_start_open + opened, after, "{name}");
                }
            }
        }
    }
}

#[test]
fn d540_merge_takes_the_more_conservative_limit_and_records_sources() {
    let base = "version: \"1.2\"\nmetadata: {name: t}\nstrategy:\n  id: t\n  indicators: [{id: sma, alias: sma_1, params: {period: 5}}]\n  entry: {logic: AND, conditions: [{indicator: close, operator: greater_than, compare_to: sma_1}]}\n  exit: {logic: OR, conditions: [{indicator: close, operator: less_than, compare_to: sma_1}]}\nrisk:\n";
    let (_, policy) = yaml_policy(&format!("{base}  max_open_positions: 5\n  daily_loss_limit_pct: 3\n  max_drawdown_limit_pct: 10\n  min_cash_reserve_pct: 0\n  volatility_target: {{enabled: true, target_annual_pct: 20, lookback_bars: 10, max_scale: 2}}\n"));
    let merged = merge_portfolio_risk(&policy, &job(json!({
        "max_concurrent_positions": 3, "daily_loss_limit_pct": 5.0, "max_drawdown_limit_pct": 8.0,
        "min_cash_reserve_pct": 10.0,
        "risk_policy": {"volatility_target_annual_pct": 15.0, "volatility_lookback_bars": 30, "volatility_max_scale": 1.5}
    })));
    assert_eq!(merged.max_open_positions, Some(3));
    assert_eq!(merged.daily_loss_limit_pct, Some(3.0));
    assert_eq!(merged.max_drawdown_limit_pct, Some(8.0));
    assert_eq!(merged.min_cash_reserve_pct, Some(10.0), "higher reserve wins (0 vs 10)");
    assert_eq!(merged.volatility_target_annual_pct, Some(15.0));
    assert_eq!(merged.volatility_max_scale, Some(1.5));
    assert_eq!(merged.volatility_lookback_bars, Some(30), "explicit job lookback wins");
    assert_eq!(merged.strategy_volatility_lookback_bars, Some(10));
    assert_eq!(merged.job_volatility_lookback_bars, Some(30));
    for key in ["max_open_positions", "daily_loss_limit_pct", "max_drawdown_limit_pct", "min_cash_reserve_pct", "volatility_target"] {
        assert_eq!(merged.sources[key], "merged_conservative", "{key}");
    }
    // Single-sided values keep their origin.
    let yaml_only = merge_portfolio_risk(&policy, &job(json!({})));
    assert_eq!(yaml_only.volatility_target_annual_pct, Some(20.0));
    assert_eq!(yaml_only.sources["volatility_target"], "risk");
    let (_, empty) = yaml_policy(&format!("{base}  max_scale_in_count: 1\n"));
    let job_only = merge_portfolio_risk(&empty, &job(json!({"max_concurrent_positions": 2, "min_cash_reserve_pct": 5.0})));
    assert_eq!((job_only.max_open_positions, job_only.min_cash_reserve_pct), (Some(2), Some(5.0)));
    assert_eq!(job_only.sources["max_open_positions"], "request");
    assert!(merge_portfolio_risk(&empty, &job(json!({}))).sources.is_empty());
}

#[test]
fn effective_policy_view_exposes_the_merged_values_and_sources() {
    let root = crate::test_temp::TestTempDir::new("r5a-view");
    let state = crate::series_fetch::tests::n7f_test_state(root.path(), "http://127.0.0.1:1");
    let config = job(json!({
        "strategy_kind": "graph", "market_session": "J", "signal_timeframe": "1d",
        "max_concurrent_positions": 3, "min_cash_reserve_pct": 10.0,
        "risk_policy": {"volatility_target_annual_pct": 15.0, "volatility_lookback_bars": 30},
        "builder_state": {
            "risk": {"maxOpenPositions": 5, "minCashReservePct": 0,
                "volatilityTarget": {"enabled": true, "targetAnnualPct": 20, "lookbackBars": 10, "maxScale": 1}},
            "algorithm": {"graph": {"entryTrigger": "bar_close", "nodes": [
            {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
            {"id": "buy", "kind": "action", "data": {"action": "buy"}}],
            "edges": [{"source": "trigger", "target": "buy"}]}}}
    }));
    let view = workspace::effective_policy_view(&state, &config);
    assert_eq!(view.error, None);
    assert_eq!((view.max_open_positions, view.min_cash_reserve_pct), (Some(3), Some(10.0)));
    assert_eq!((view.volatility_target_annual_pct, view.volatility_lookback_bars), (Some(15.0), Some(30)));
    assert_eq!((view.strategy_volatility_lookback_bars, view.job_volatility_lookback_bars), (Some(10), Some(30)));
    assert_eq!(view.sources["max_open_positions"], "merged_conservative");
    assert_eq!(view.sources["min_cash_reserve_pct"], "merged_conservative");
}

#[test]
fn live_unconfirmed_equity_blocks_entries_when_only_the_yaml_enables_a_limit() {
    let (_, policy) = yaml_policy("risk:\n  daily_loss_limit_pct: 2\nstrategy:\n  id: p\n");
    let config = job(json!({}));
    assert!(!PortfolioRiskLimits::from_config(&config).any_enabled(), "job alone has no limit");
    let limits = PortfolioRiskLimits::from_merged(&merge_portfolio_risk(&policy, &config), &config);
    let blocked = unconfirmed_equity_gate(&limits, false, None).expect("live + unknown equity blocks BUY");
    assert!(blocked.is_blocked());
    assert!(unconfirmed_equity_gate(&limits, false, Some(1)).is_none());
    assert!(unconfirmed_equity_gate(&limits, true, None).is_none(), "dry-run is judged on its ledger");
}

#[test]
fn min_cash_reserve_api_validation_and_legacy_json() {
    let request = |value: Value| -> UpsertWatchBotJobRequest {
        let mut body = json!({"name":"f","strategy_name":"f","strategy_id":"f","stocks":[{"code":"005930","exchange":"kospi"}],"market_session":"J","enabled":false,"execution_provider":"kis"});
        body["min_cash_reserve_pct"] = value;
        serde_json::from_value(body).unwrap()
    };
    for ok in [json!(null), json!(0), json!(10), json!(99.9)] {
        let mut req = request(ok.clone());
        api::normalize_upsert_request(&mut req, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).unwrap_or_else(|e| panic!("{ok}: {e}"));
        assert_eq!(req.min_cash_reserve_pct, ok.as_f64(), "kept as entered, never clamped");
    }
    for bad in [json!(-0.1), json!(100), json!(250)] {
        let mut req = request(bad.clone());
        let err = api::normalize_upsert_request(&mut req, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).unwrap_err();
        assert_eq!(api::upsert_error_http_status(&err), Some(axum::http::StatusCode::BAD_REQUEST), "{bad}");
    }
    let mut nan = request(json!(null));
    nan.min_cash_reserve_pct = Some(f64::NAN);
    assert!(api::normalize_upsert_request(&mut nan, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).is_err());
    // Unknown request keys are still rejected; persisted legacy JSON without the field loads.
    assert!(serde_json::from_value::<UpsertWatchBotJobRequest>(json!({"name":"f","strategy_name":"f","min_cash_reserve_pcts":1})).is_err());
    let legacy = job(json!({}));
    assert_eq!(legacy.min_cash_reserve_pct, None);
    assert!(serde_json::to_value(&legacy).unwrap().get("min_cash_reserve_pct").is_none());
}

#[test]
fn b1_job_risk_overlay_cannot_weaken_yaml_portfolio_limits() {
    let yaml = "risk:\n  daily_loss_limit_pct: 2\n  min_cash_reserve_pct: 10\n  volatility_target: {enabled: true, target_annual_pct: 15, lookback_bars: 20, max_scale: 1}\nstrategy:\n  id: p\n";
    let doc = crate::parser::parse_yaml_str(yaml).unwrap();
    let overlay = json!({"daily_loss_limit_pct": 100, "min_cash_reserve_pct": 0, "volatility_target": {"enabled": false}});
    let job_risk = JobRiskPolicy { risk: overlay.as_object().cloned(), ..Default::default() };
    let policy = EffectiveRiskPolicy::resolve(&doc, &job_risk);
    let err = policy.validate(true).unwrap_err();
    assert!(err.starts_with("RISK_POLICY_UNRESOLVED") && err.contains("포트폴리오 위험 한도"), "{err}");
    // Without the overlay the YAML limits stay exactly as written.
    let kept = EffectiveRiskPolicy::resolve(&doc, &JobRiskPolicy::default());
    assert_eq!((kept.daily_loss_limit_pct, kept.min_cash_reserve_pct), (Some(2.0), Some(10.0)));
    assert!(kept.volatility_target.is_some());
    // Other overlay keys (entry window …) keep working.
    let ok = JobRiskPolicy { risk: json!({"entry_window": {"enabled": true}}).as_object().cloned(), ..Default::default() };
    assert!(EffectiveRiskPolicy::resolve(&doc, &ok).unresolved.iter().all(|r| !r.contains("포트폴리오")));
    // The upsert API rejects it with 400 before it is ever persisted.
    let mut req: UpsertWatchBotJobRequest = serde_json::from_value(json!({"name":"f","strategy_name":"f","strategy_id":"f",
        "stocks":[{"code":"005930","exchange":"kospi"}],"market_session":"J","enabled":false,"execution_provider":"kis","risk": overlay})).unwrap();
    let err = api::normalize_upsert_request(&mut req, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).unwrap_err();
    assert_eq!(api::upsert_error_http_status(&err), Some(axum::http::StatusCode::BAD_REQUEST), "{err}");
}

#[test]
fn b2_builder_state_atr_risk_sizing_resolves_and_passes_upsert() {
    let state = json!({"positionSizing": {"enabled": true, "basis": "atr_risk", "value": 1, "atrPeriod": 14, "atrMultiplier": 2},
        "risk": {"minCashReservePct": 10}});
    let doc = crate::graph_runtime::model::builder_policy_document(&state).unwrap();
    assert_eq!(
        crate::graph_runtime::model::validate_position_sizing(&doc),
        Ok(Some(crate::graph_runtime::model::PositionSizingRule::AtrRisk { value_pct: 1.0, atr_period: 14, atr_multiplier: 2.0 }))
    );
    let root = crate::test_temp::TestTempDir::new("r5a-atr-upsert");
    let engine = crate::series_fetch::tests::n7f_test_state(root.path(), "http://127.0.0.1:1");
    let mut builder = state.clone();
    builder["algorithm"] = json!({"graph": {"entryTrigger": "bar_close", "nodes": [
        {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
        {"id": "buy", "kind": "action", "data": {"action": "buy"}}], "edges": [{"source": "trigger", "target": "buy"}]}});
    let config = job(json!({"strategy_kind": "graph", "market_session": "J", "signal_timeframe": "1d", "builder_state": builder}));
    assert_eq!(workspace::effective_policy_view(&engine, &config).error, None);
    assert!(decision::resolve_job_runtime(&engine, &config).is_ok());
    let mut req: UpsertWatchBotJobRequest = serde_json::from_value(json!({"name":"f","strategy_name":"f","builder_state": config.builder_state,
        "stocks":[{"code":"005930","exchange":"kospi"}],"market_session":"J","enabled":false,"execution_provider":"kis"})).unwrap();
    api::normalize_upsert_request(&mut req, "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).unwrap();

    // B2-r2 regression: `DEFAULT_POSITION_SIZING` carries `atrPeriod:14, atrMultiplier:2` on
    // non-`atr_risk` builder states (including imported `fixed_cash`); those defaults must NOT
    // break `builder_policy_document`, job save, or protective-exit runtime resolution.
    for non_atr in [
        json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": 500_000, "atrPeriod": 14, "atrMultiplier": 2}),
        json!({"enabled": true, "basis": "equity_pct", "value": 20, "fixedCash": null, "atrPeriod": 14, "atrMultiplier": 2}),
    ] {
        let mut s = builder.clone();
        s["positionSizing"] = non_atr.clone();
        let d = crate::graph_runtime::model::builder_policy_document(&s).unwrap_or_else(|e| panic!("{non_atr}: {e}"));
        let rule = crate::graph_runtime::model::validate_position_sizing(&d).unwrap();
        assert!(!matches!(rule, Some(crate::graph_runtime::model::PositionSizingRule::AtrRisk { .. })));
        let cfg = job(json!({"strategy_kind": "graph", "market_session": "J", "signal_timeframe": "1d", "builder_state": s}));
        assert_eq!(workspace::effective_policy_view(&engine, &cfg).error, None);
        assert!(decision::resolve_job_runtime(&engine, &cfg).is_ok());
    }
    // `atr_risk` with explicit `fixedCash: null` still forwards `atrPeriod`/`atrMultiplier`.
    let mut atr_null_fc = builder;
    atr_null_fc["positionSizing"] = json!({"enabled": true, "basis": "atr_risk", "value": 1, "fixedCash": null, "atrPeriod": 14, "atrMultiplier": 2});
    let d = crate::graph_runtime::model::builder_policy_document(&atr_null_fc).unwrap();
    assert_eq!(
        crate::graph_runtime::model::validate_position_sizing(&d),
        Ok(Some(crate::graph_runtime::model::PositionSizingRule::AtrRisk { value_pct: 1.0, atr_period: 14, atr_multiplier: 2.0 }))
    );
}

#[test]
#[allow(clippy::absurd_extreme_comparisons)] // documents that saturating reserve math never exceeds u64::MAX
fn n9_usd_atr_risk_uses_ledger_scale_and_reserve_never_panics() {
    // Dollar ATR 2.0 x 2 = $4 per share = 40_000 ledger units at scale 10_000; $100 budget -> 25 shares.
    let bars: Vec<Candle> = (0..6).map(|i| Candle::new(i * 86_400, 100.0, 101.0, 99.0, 100.0, 1.0)).collect();
    let usd = WatchBotMoney::USD;
    assert_eq!(atr_risk_quantity(&bars, 10_000 * usd.scale, 1.0, 3, 2.0, usd), Ok(25));
    assert_eq!(cash_reserve_amount(u64::MAX, 33.3) as u128, (u64::MAX as u128 * 333).div_ceil(1000));
    assert!(cash_reserve_amount(u64::MAX, 99.999999999999999) <= u64::MAX);
    assert_eq!(cash_reserve_amount(u64::MAX, 100.0), u64::MAX);
}

#[test]
fn issue_161_builder_policy_document_aligns_fixed_cash_zero_and_declared_basis() {
    use crate::graph_runtime::model::{builder_policy_document, validate_position_sizing, PositionSizingRule};

    let root = crate::test_temp::TestTempDir::new("issue161-sizing-align");
    let engine = crate::series_fetch::tests::n7f_test_state(root.path(), "http://127.0.0.1:1");
    let graph = json!({"graph": {"entryTrigger": "bar_close", "nodes": [
        {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
        {"id": "buy", "kind": "action", "data": {"action": "buy"}}],
        "edges": [{"source": "trigger", "target": "buy"}]}});
    let state_with = |sizing: Value| json!({"algorithm": graph, "positionSizing": sizing});

    // 1. `fixedCash: 0` means no fixed-cash override (matches frontend `serializePositionSizing`):
    //    `equity_pct` drops default ATR fields and resolves; `atr_risk` forwards ATR fields and resolves.
    let zero_eq = state_with(json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": 0, "atrPeriod": 14, "atrMultiplier": 2}));
    let doc_eq = builder_policy_document(&zero_eq).expect("fixedCash:0 + equity_pct must pass");
    assert_eq!(validate_position_sizing(&doc_eq), Ok(Some(PositionSizingRule::EquityPct(10.0))));
    let cfg_eq = job(json!({"strategy_kind": "graph", "market_session": "J", "signal_timeframe": "1d", "builder_state": zero_eq}));
    assert_eq!(workspace::effective_policy_view(&engine, &cfg_eq).error, None);
    assert!(decision::resolve_job_runtime(&engine, &cfg_eq).is_ok());

    let zero_atr = state_with(json!({"enabled": true, "basis": "atr_risk", "value": 1, "fixedCash": 0, "atrPeriod": 14, "atrMultiplier": 2}));
    let doc_atr = builder_policy_document(&zero_atr).expect("fixedCash:0 + atr_risk must pass");
    assert_eq!(
        validate_position_sizing(&doc_atr),
        Ok(Some(PositionSizingRule::AtrRisk { value_pct: 1.0, atr_period: 14, atr_multiplier: 2.0 }))
    );
    let cfg_atr = job(json!({"strategy_kind": "graph", "market_session": "J", "signal_timeframe": "1d", "builder_state": zero_atr}));
    assert!(decision::resolve_job_runtime(&engine, &cfg_atr).is_ok());

    // 2. `fixedCash > 0` with stale `basis: "atr_risk"` and no `declaredBasis`: matches frontend
    //    `{ basis: declaredBasis ?? "fixed_cash", value: declaredValue ?? fixedCash, fixed_cash }`.
    let switched = state_with(json!({"enabled": true, "basis": "atr_risk", "value": 1, "fixedCash": 2_000_000, "atrPeriod": 14, "atrMultiplier": 2}));
    let doc_sw = builder_policy_document(&switched).expect("fixedCash>0 without declaredBasis must not leak atr_risk");
    assert_eq!(validate_position_sizing(&doc_sw), Ok(Some(PositionSizingRule::FixedCash(2_000_000.0))));
    let ps_sw = doc_sw.strategy.position_sizing.as_ref().unwrap();
    assert_eq!(ps_sw.basis.as_deref(), Some("fixed_cash"));
    assert_eq!(ps_sw.value, Some(2_000_000.0));
    let cfg_sw = job(json!({"strategy_kind": "graph", "market_session": "J", "signal_timeframe": "1d", "builder_state": switched}));
    assert!(decision::resolve_job_runtime(&engine, &cfg_sw).is_ok());

    // 3. `fixedCash > 0` with explicit `declaredBasis`/`declaredValue`: preserved for both valid
    //    (`cash_pct`) and invalid (`atr_risk` + `fixed_cash`) shared-contract outcomes.
    let declared_ok = state_with(json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": 2_000_000, "declaredBasis": "cash_pct", "declaredValue": 30}));
    let doc_decl = builder_policy_document(&declared_ok).expect("declaredBasis=cash_pct + fixedCash must pass");
    assert_eq!(validate_position_sizing(&doc_decl), Ok(Some(PositionSizingRule::FixedCash(2_000_000.0))));
    let ps_decl = doc_decl.strategy.position_sizing.as_ref().unwrap();
    assert_eq!(ps_decl.basis.as_deref(), Some("cash_pct"));
    assert_eq!(ps_decl.value, Some(30.0));

    let declared_bad = state_with(json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": 2_000_000, "declaredBasis": "atr_risk", "declaredValue": 1}));
    let err_decl = builder_policy_document(&declared_bad).unwrap_err();
    assert!(err_decl.contains("POSITION_SIZING_INVALID: strategy.position_sizing.fixed_cash"), "{err_decl}");

    // 4. Negative `fixedCash` stays fail-closed.
    let neg_fc = state_with(json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": -100}));
    let err_neg = builder_policy_document(&neg_fc).unwrap_err();
    assert!(err_neg.contains("POSITION_SIZING_INVALID: strategy.position_sizing.fixed_cash"), "{err_neg}");

    // 5. Pre-save import validation (`validate_import_builder_state`, called by UI `checkStrategyImport`)
    //    surfaces the exact same accept/reject reasons before saving.
    assert!(crate::strategy_import_validate::validate_import_builder_state(&zero_eq).valid);
    assert!(crate::strategy_import_validate::validate_import_builder_state(&zero_atr).valid);
    assert!(crate::strategy_import_validate::validate_import_builder_state(&switched).valid);
    assert!(crate::strategy_import_validate::validate_import_builder_state(&declared_ok).valid);
    let rep_decl_bad = crate::strategy_import_validate::validate_import_builder_state(&declared_bad);
    assert!(!rep_decl_bad.valid && rep_decl_bad.errors.iter().any(|e| e.contains("POSITION_SIZING_INVALID: strategy.position_sizing.fixed_cash")), "{:?}", rep_decl_bad.errors);
    let rep_neg = crate::strategy_import_validate::validate_import_builder_state(&neg_fc);
    assert!(!rep_neg.valid && rep_neg.errors.iter().any(|e| e.contains("POSITION_SIZING_INVALID: strategy.position_sizing.fixed_cash")), "{:?}", rep_neg.errors);

    // 6. `fingerprint_builder::document` forwards ATR params and handles null `declaredBasis`.
    let fp_atr = super::fingerprint_builder::document(&zero_atr).unwrap();
    assert_eq!(fp_atr["strategy"]["position_sizing"], json!({"basis": "atr_risk", "value": 1, "atr_period": 14, "atr_multiplier": 2}));
    let null_decl = state_with(json!({"enabled": true, "basis": "atr_risk", "value": 1, "fixedCash": 2_000_000, "declaredBasis": null, "declaredValue": null}));
    let fp_null = super::fingerprint_builder::document(&null_decl).unwrap();
    assert_eq!(fp_null["strategy"]["position_sizing"], json!({"basis": "fixed_cash", "value": 2_000_000, "fixed_cash": 2_000_000}));
}
