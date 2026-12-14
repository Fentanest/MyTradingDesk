//! WTS #139 W3: derived broker stops, slippage buffer and the trailing ratchet's
//! five pre-cancel invariants. Mock gateway only: no broker, no amend TR.
use super::*;
use crate::graph_runtime::model::{AtrRule, RuntimeRiskSettings, StopLossBasis};
use crate::watch_bot::model::broker_stop_w3::{self, broker_stop_ledger_prices, check_ratchet_preconditions, derive_broker_stop_trigger, RatchetInputs};
use serde_json::json;

fn good<'a>(provider: &'a str, market: &'a str) -> RatchetInputs<'a> {
    RatchetInputs {
        provider, market, kill_switch: false, halted: false, scope_blocked: false,
        session_open: true, venue_confirmed: true, protection_phase: None,
        unresolved_live_intent: false, latched: false, resting_order_present: true,
        current_trigger: Some(93), desired: Some((95, 94)), live_price: Some(100),
    }
}

#[test]
fn five_supported_combinations_open_and_three_stay_fail_closed() {
    for (p, m) in [("kis", "kr"), ("kiwoom", "kr"), ("kiwoom", "us"), ("toss", "kr"), ("toss", "us")] {
        assert_eq!(check_ratchet_preconditions(&good(p, m)), Ok((95, 94)), "{p}/{m}");
    }
    for (p, m) in [("kis", "us"), ("ls", "kr"), ("ls", "us"), ("unknown", "kr")] {
        assert_eq!(check_ratchet_preconditions(&good(p, m)), Err("unsupported_combination"), "{p}/{m}");
    }
}

#[test]
fn each_precondition_failure_blocks_the_cancel() {
    type Edit = fn(&mut RatchetInputs);
    let cases: [(&str, Edit, &str); 17] = [
        ("kill", |i| i.kill_switch = true, "session_or_halt"),
        ("halted", |i| i.halted = true, "session_or_halt"),
        ("scope", |i| i.scope_blocked = true, "session_or_halt"),
        ("session closed", |i| i.session_open = false, "session_or_halt"),
        ("us venue unknown", |i| i.venue_confirmed = false, "session_or_halt"),
        ("cancel pending", |i| i.protection_phase = Some(Phase::CancelPending), "residual_stop_not_quiescent"),
        ("cancel unknown", |i| i.protection_phase = Some(Phase::CancelUnknown), "residual_stop_not_quiescent"),
        ("gap", |i| i.protection_phase = Some(Phase::Gap), "residual_stop_not_quiescent"),
        ("restore due", |i| i.protection_phase = Some(Phase::RestoreDue), "residual_stop_not_quiescent"),
        ("unresolved intent", |i| i.unresolved_live_intent = true, "residual_stop_not_quiescent"),
        ("latched", |i| i.latched = true, "residual_stop_not_quiescent"),
        ("no resting stop", |i| i.resting_order_present = false, "residual_stop_not_quiescent"),
        ("equal trigger", |i| i.desired = Some((93, 92)), "not_strictly_upward"),
        ("lower trigger", |i| i.desired = Some((90, 89)), "not_strictly_upward"),
        ("limit above trigger", |i| i.desired = Some((95, 96)), "not_strictly_upward"),
        ("trigger at live", |i| i.live_price = Some(95), "trigger_not_below_live_price"),
        ("no live price", |i| i.live_price = None, "trigger_not_below_live_price"),
    ];
    for (name, edit, code) in cases {
        let mut i = good("kiwoom", "kr");
        edit(&mut i);
        assert_eq!(check_ratchet_preconditions(&i), Err(code), "{name}");
    }
    let mut i = good("kiwoom", "kr");
    i.current_trigger = None;
    assert_eq!(check_ratchet_preconditions(&i), Err("current_trigger_unknown"));
    i.current_trigger = Some(93);
    i.desired = None;
    assert_eq!(check_ratchet_preconditions(&i), Err("no_desired_target"));
    // minimum step: +0.5% of the resting trigger (at least one unit)
    let mut i = good("kiwoom", "kr");
    i.current_trigger = Some(10_000);
    i.live_price = Some(20_000);
    for (desired, ok) in [((10_001, 9_990), false), ((10_049, 10_000), false), ((10_050, 10_000), true), ((10_100, 10_000), true)] {
        i.desired = Some(desired);
        assert_eq!(check_ratchet_preconditions(&i).is_ok(), ok, "{desired:?}");
        if !ok {
            assert_eq!(check_ratchet_preconditions(&i), Err("ratchet_step_too_small"));
        }
    }
    for ok in [Phase::Active, Phase::Terminal] {
        let mut i = good("kiwoom", "kr");
        i.protection_phase = Some(ok);
        assert!(check_ratchet_preconditions(&i).is_ok());
    }
}

#[test]
fn ended_ratchets_show_the_soft_stop_notice_but_a_filled_stop_does_not() {
    use crate::watch_bot::model::broker_stop::reattach_protection_text;
    for reason in ["ratchet_target_breached", "ratchet_session_rollover", "ratchet_restore_rejected",
        "ratchet_live_price_unavailable", "ratchet_position_changed"] {
        assert_eq!(reattach_protection_text(&Phase::Terminal, Some(reason)), Some("증권사 손절 없음 · 감시형 손절 유지"), "{reason}");
        let mut state = pending();
        state.phase = Phase::Terminal;
        state.reason = Some(reason.into());
        assert_eq!(serde_json::to_value(&state).unwrap()["protection_text"], "증권사 손절 없음 · 감시형 손절 유지");
    }
    assert_eq!(reattach_protection_text(&Phase::Terminal, Some("ratchet_stop_filled")), None);
    assert_eq!(reattach_protection_text(&Phase::Gap, Some("ratchet_target_breached")), None);
}

#[test]
fn slippage_default_is_zero_and_buffer_floors_onto_the_tick_grid() {
    let kr = WatchBotMoney::KRW;
    assert_eq!(broker_stop_ledger_prices(10_000.0, true, None, kr), Some((10_000, 10_000)));
    assert_eq!(broker_stop_ledger_prices(10_000.0, true, Some(0.0), kr), Some((10_000, 10_000)));
    // 0.5% of 10_000 = 9_950 (tick 10)
    assert_eq!(broker_stop_ledger_prices(10_000.0, true, Some(0.5), kr), Some((10_000, 9_950)));
    // 0.3% of 10_000 = 9_970; 0.37% = 9_963 -> floor to tick 10 = 9_960
    assert_eq!(broker_stop_ledger_prices(10_000.0, true, Some(0.37), kr), Some((10_000, 9_960)));
    // derived trigger is floored onto the tick grid (9_876.5 -> 9_870)
    assert_eq!(broker_stop_ledger_prices(9_876.5, false, None, kr), Some((9_870, 9_870)));
    // explicit trigger keeps the pre-W3 rounding
    assert_eq!(broker_stop_ledger_prices(9_876.5, true, None, kr), Some((9_877, 9_877)));
    let us = WatchBotMoney::USD;
    assert_eq!(broker_stop_ledger_prices(100.0, true, None, us), Some((1_000_000, 1_000_000)));
    assert_eq!(broker_stop_ledger_prices(100.0, true, Some(1.0), us), Some((1_000_000, 990_000)));
    assert_eq!(broker_stop_ledger_prices(100.123456, false, None, us), Some((1_001_200, 1_001_200)));
    // fail-closed: bad slippage, non-positive or non-finite trigger, limit that floors to zero
    for s in [-0.1, 10.1, f64::NAN, f64::INFINITY] {
        assert_eq!(broker_stop_ledger_prices(10_000.0, true, Some(s), kr), None, "{s}");
    }
    for t in [0.0, -1.0, f64::NAN] {
        assert_eq!(broker_stop_ledger_prices(t, true, None, kr), None);
    }
    assert_eq!(broker_stop_ledger_prices(1.0, true, Some(10.0), kr), None);
    for (s, ok) in [(0.0, true), (10.0, true), (10.5, false), (-1.0, false), (f64::NAN, false)] {
        assert_eq!(crate::watch_bot::api::validate_broker_stop_options(Some(s), false, true).is_ok(), ok, "{s}");
    }
    assert!(crate::watch_bot::api::validate_broker_stop_options(None, false, false).is_ok());
    assert!(crate::watch_bot::api::validate_broker_stop_options(None, true, false).is_err());
    assert!(crate::watch_bot::api::validate_broker_stop_options(None, true, true).is_ok());
}

fn row(qty: u64, avg: f64) -> WatchBotStockRuntime {
    WatchBotStockRuntime {
        code: "005930".into(), strategy_qty: Some(qty), strategy_avg_entry_price: Some(avg), ..Default::default()
    }
}

#[test]
fn trigger_derivation_prefers_explicit_then_highest_valid_strategy_line() {
    let pct = RuntimeRiskSettings { stop_loss_pct: Some(5.0), ..Default::default() };
    // explicit wins and is flagged explicit
    assert_eq!(derive_broker_stop_trigger(Some(90.0), Some(&pct), &row(10, 100.0), None, None), Some((90.0, true)));
    // percent stop from entry
    assert_eq!(derive_broker_stop_trigger(None, Some(&pct), &row(10, 100.0), None, None), Some((95.0, false)));
    // protection line above the percent stop is the higher (chosen) line
    let mut r = row(10, 100.0);
    r.protect.exit_level = Some(104.5);
    assert_eq!(derive_broker_stop_trigger(None, Some(&pct), &r, None, None), Some((104.5, false)));
    // ... and a lower one is ignored
    r.protect.exit_level = Some(90.0);
    assert_eq!(derive_broker_stop_trigger(None, Some(&pct), &r, None, None), Some((95.0, false)));
    // ATR stop uses the stamped entry ATR and overrides the percent rule
    let atr = RuntimeRiskSettings {
        stop_loss_pct: Some(5.0), stop_loss_atr: Some(AtrRule { period: 14, multiplier: 2.0 }), ..Default::default()
    };
    let mut r = row(10, 100.0);
    assert_eq!(derive_broker_stop_trigger(None, Some(&atr), &r, None, None), None, "no entry ATR yet");
    r.graph_state.insert("entry_atr".into(), json!(3.0));
    assert_eq!(derive_broker_stop_trigger(None, Some(&atr), &r, None, None), Some((94.0, false)));
    // equity_pct: 1% of 10_000 equity over 10 shares = 10 below entry
    let eq = RuntimeRiskSettings { stop_loss_pct: Some(1.0), stop_loss_basis: StopLossBasis::EquityPct, ..Default::default() };
    let mut r = row(10, 100.0);
    assert_eq!(derive_broker_stop_trigger(None, Some(&eq), &r, None, None), None, "equity unknown");
    r.graph_state.insert("account_equity".into(), json!(10_000.0));
    assert_eq!(derive_broker_stop_trigger(None, Some(&eq), &r, None, None), Some((90.0, false)));
    // flat or invalid: nothing (broker stop not registered, soft stop stays)
    assert_eq!(derive_broker_stop_trigger(None, Some(&pct), &row(0, 100.0), None, None), None);
    assert_eq!(derive_broker_stop_trigger(None, Some(&pct), &row(10, f64::NAN), None, None), None);
    let huge = RuntimeRiskSettings { stop_loss_pct: Some(100.0), ..Default::default() };
    assert_eq!(derive_broker_stop_trigger(None, Some(&huge), &row(10, 100.0), None, None), None);
    // a fresh entry derives from its own fill basis and ignores a stale protection line
    let mut flat = row(0, 0.0);
    flat.strategy_qty = None;
    assert_eq!(derive_broker_stop_trigger(None, Some(&pct), &flat, Some((5, 200.0)), None), Some((190.0, false)));
}

#[test]
fn us_stop_prices_use_the_cent_tick_from_one_dollar() {
    let us = WatchBotMoney::USD;
    // derived trigger 123.456789 -> $123.4567 -> $123.45
    assert_eq!(broker_stop_ledger_prices(123.456789, false, None, us), Some((1_234_500, 1_234_500)));
    // 1% slippage on $200.00 = $198.00; on $100.55 -> 99.5445 -> $99.54
    assert_eq!(broker_stop_ledger_prices(200.0, true, Some(1.0), us), Some((2_000_000, 1_980_000)));
    assert_eq!(broker_stop_ledger_prices(100.55, true, Some(1.0), us), Some((1_005_500, 995_400)));
    // below $1 the $0.0001 grid is kept
    assert_eq!(broker_stop_ledger_prices(0.5432, false, None, us), Some((5_432, 5_432)));
    assert_eq!(broker_stop_ledger_prices(0.5432, true, Some(1.0), us), Some((5_432, 5_377)));
    // explicit trigger stays exactly as entered (pre-W3 behaviour)
    assert_eq!(broker_stop_ledger_prices(100.0001, true, None, us), Some((1_000_001, 1_000_001)));
}

#[test]
fn entry_atr_override_arms_the_atr_stop_at_a_fresh_entry() {
    let atr = RuntimeRiskSettings {
        stop_loss_atr: Some(AtrRule { period: 14, multiplier: 2.0 }), ..Default::default()
    };
    let mut flat = row(0, 0.0);
    flat.strategy_qty = None;
    assert_eq!(derive_broker_stop_trigger(None, Some(&atr), &flat, Some((5, 200.0)), None), None);
    assert_eq!(derive_broker_stop_trigger(None, Some(&atr), &flat, Some((5, 200.0)), Some(3.0)), Some((194.0, false)));
    assert_eq!(derive_broker_stop_trigger(None, Some(&atr), &flat, Some((5, 200.0)), Some(f64::NAN)), None);
}

mod chain {
    use super::*;
    use crate::watch_bot::{history::TEST_CANDLE_NOW, persistence, tests::MockLiveConsent};
    use axum::{extract::{Path, State as AxumState}, routing::post, Json, Router};
    use std::sync::{atomic::{AtomicBool, AtomicI64, Ordering}, Arc, Mutex};

    type Calls = Arc<Mutex<Vec<(String, Value)>>>;

    struct Rig {
        fixture: StopTestWorkspace,
        calls: Calls,
        facts: Arc<Mutex<Option<Value>>>,
        session_end: Arc<AtomicI64>,
        restore_reject: Arc<AtomicBool>,
        base: String,
        _server: tokio::task::JoinHandle<()>,
        // Declared last: the env restore in `fixture` happens while the lock is still held.
        _consent: MockLiveConsent,
    }

    impl Rig {
        async fn new() -> Self {
            let consent = MockLiveConsent::enable();
            let fixture = StopTestWorkspace::new();
            let root = fixture.root.to_str().unwrap().to_string();
            let calls: Calls = Arc::new(Mutex::new(Vec::new()));
            let facts = Arc::new(Mutex::new(None::<Value>));
            let session_end = Arc::new(AtomicI64::new(4_000_000_000));
            let restore_reject = Arc::new(AtomicBool::new(false));
            let app = Router::new()
                .route("/internal/watch-bot/stop/:action", post(
                    |Path(action): Path<String>, AxumState((calls, facts, root, session_end, restore_reject)): AxumState<(Calls, Arc<Mutex<Option<Value>>>, String, Arc<AtomicI64>, Arc<AtomicBool>)>,
                     Json(body): Json<Value>| async move {
                        calls.lock().unwrap().push((action.clone(), body.clone()));
                        Json(match action.as_str() {
                            "preflight" => {
                                let mut stop = pending().stop;
                                stop.order_no = body["order_no"].as_str().unwrap().to_string();
                                json!({
                                    "scope":body["scope"], "trading_date":body["trading_date"], "symbol":body["symbol"],
                                    "side":"SELL", "order_type":"스톱지정가", "evidence_ref":"private:pre", "complete":true,
                                    "possible_qty":10, "stop":stop,
                                    "kis_exchange":{"excg_id_dvsn_cd":"KRX","excg_dvsn_cd":"02","excg_id_dvsn_name":"한국거래소"},
                                })
                            }
                            "register" | "registration" => json!({"scope":body["scope"],"operation_id":body["operation_id"],"registered":true}),
                            "dependent_stop_cancel" => {
                                // Invariant 5: the target is already durable when the cancel leaves.
                                let identity = empty_workspace("stop-fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
                                let saved = persistence::replay_workspace_after_publication_failure(
                                    &root, &identity).unwrap();
                                let state = saved.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap();
                                assert_eq!(state.phase, Phase::CancelPending);
                                assert_eq!(
                                    state.ratchet.as_ref().map(|r| (r.trigger_price, r.limit_price, r.quantity)),
                                    Some((95, 94, 10))
                                );
                                order_outcome::fixture_accepted("kiwoom", "kt10000", br#"{"return_code":0,"ord_no":"2345678"}"#)
                            }
                            "reconcile" => facts.lock().unwrap().clone().expect("reconciliation fixture"),
                            "decision_input" => json!({"sent":null}),
                            "stop_session" => json!({"session_end_utc": session_end.load(Ordering::SeqCst)}),
                            "stop_restore" if restore_reject.load(Ordering::SeqCst) => {
                                let d = crate::order_response::classify("kiwoom", "", "kt10000", 200, br#"{"return_code":1}"#, true);
                                json!({"kiwoom":{"_order_response": d}})
                            }
                            "stop_restore" => order_outcome::fixture_accepted("kiwoom", "kt10000", br#"{"return_code":0,"ord_no":"2345679"}"#),
                            _ => panic!("unexpected action {action}"),
                        })
                    }))
                .with_state((calls.clone(), facts.clone(), root, session_end.clone(), restore_reject.clone()));
            let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
            let base = format!("http://{}", listener.local_addr().unwrap());
            let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
            Self { fixture, calls, facts, session_end, restore_reject, base, _server: server, _consent: consent }
        }

        fn count(&self, action: &str) -> usize {
            self.calls.lock().unwrap().iter().filter(|(a, _)| a == action).count()
        }
    }

    async fn job_fixture(rig: &Rig) -> (Arc<EngineState>, WatchBotPersistedJob) {
        let root = rig.fixture.root.to_str().unwrap();
        let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&rig.fixture.root, &rig.base));
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let mut workspace = empty_workspace("stop-fixture", "prod", kind);
        workspace.kill_switch = false;
        let job: WatchBotPersistedJob = serde_json::from_value(json!({
            "config":{"id":"job","name":"job","strategy_name":"fixture","enabled":false,"dry_run":false,
                "execution_provider":"kiwoom","execution_profile":"prod","market_session":"J","signal_timeframe":"1m",
                "stocks":[{"code":"005930"}]},
            "stocks":[{"code":"005930","broker_stop_order_no":"1234567"}],
            "fills":[{"id":"owned","timestamp":"2026-11-12T00:01:00Z","stock_code":"005930","side":"BUY",
                "provider":"kiwoom","profile":"prod","account":"1234567890","order_id":"4567890",
                "submitted_quantity":10,"quantity":10,"price":100,"gross_amount":1000,"amount":1000,
                "remaining_quantity":0,"reconciliation_status":"filled"}]
        })).unwrap();
        workspace.jobs.push(job);
        persistence::save_workspace_file(root, &workspace).unwrap();
        state.watch_bot.bootstrap(state.clone()).await;
        let job = state.watch_bot.workspace_snapshot("stop-fixture", "prod", kind).await.jobs.into_iter().next().unwrap();
        (state, job)
    }

    fn cycle<'a>(engine: &'a EngineState, costs: &'a crate::watch_bot::cost_schedule::JobCostPolicy) -> Cycle<'a> {
        Cycle {
            gateway: StopGateway {
                state: engine, user_id: "stop-fixture", mode: "prod", provider: "kiwoom",
                profile: "prod", account: "1234567890", job_id: "job", market: "kr",
            },
            workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, money: WatchBotMoney::KRW, costs,
        }
    }

    fn inputs(desired: Option<(u64, u64)>, live: Option<u64>) -> RatchetInputs<'static> {
        RatchetInputs { desired, live_price: live, ..good("kiwoom", "kr") }
    }

    fn facts_for(rig: &Rig, state: &State, cycle: &Cycle, filled: Option<u64>, cancelled: Option<u64>, amount: Option<u64>) {
        let mut sample = observation(state, filled, cancelled, amount);
        let scope = cycle.gateway.scope("005930", &state.trading_date);
        sample["input"]["expected_scope"] = scope.clone().into();
        sample["input"]["observed_scope"] = scope.into();
        *rig.facts.lock().unwrap() = Some(sample);
    }

    const T0: &str = "2026-11-12T01:00:00Z";

    #[tokio::test]
    async fn failed_invariants_send_no_cancel_and_keep_the_resting_stop() {
        let rig = Rig::new().await;
        let (state, mut job) = job_fixture(&rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cycle = cycle(&state, &costs);
        let mut row = job.stocks[0].clone();
        let mut revision = job.runtime.state_revision;
        let start: DateTime<Utc> = T0.parse().unwrap();
        let bad: Vec<(&str, RatchetInputs)> = vec![
            ("unsupported", RatchetInputs { provider: "kis", market: "us", ..inputs(Some((95, 94)), Some(100)) }),
            ("halted", RatchetInputs { halted: true, ..inputs(Some((95, 94)), Some(100)) }),
            ("kill switch", RatchetInputs { kill_switch: true, ..inputs(Some((95, 94)), Some(100)) }),
            ("session", RatchetInputs { session_open: false, ..inputs(Some((95, 94)), Some(100)) }),
            ("trigger >= live", inputs(Some((95, 94)), Some(95))),
            ("no live price", inputs(Some((95, 94)), None)),
            // equal to the broker-reported resting trigger (93): caught after preflight, still before cancel
            ("equal to resting", inputs(Some((93, 92)), Some(100))),
            ("downward", inputs(Some((90, 89)), Some(100))),
        ];
        for (name, input) in bad {
            TEST_CANDLE_NOW.scope(start, cycle.ratchet(&state.watch_bot, &mut job, &mut revision, &mut row, input)).await.unwrap();
            assert_eq!(row.broker_stop_order_no.as_deref(), Some("1234567"), "{name}");
            assert!(row.broker_stop_protection.is_none(), "{name}");
        }
        // Row-derived facts: a latched protective exit yields to the exit chain.
        let mut latched = row.clone();
        latched.protect.latched = true;
        TEST_CANDLE_NOW.scope(start, cycle.ratchet(&state.watch_bot, &mut job, &mut revision, &mut latched, inputs(Some((95, 94)), Some(100)))).await.unwrap();
        assert!(latched.broker_stop_protection.is_none());
        // An in-flight cancel/gap blocks it as well.
        let mut busy = row.clone();
        busy.broker_stop_protection = Some(State { phase: Phase::CancelPending, ..pending() });
        TEST_CANDLE_NOW.scope(start, cycle.ratchet(&state.watch_bot, &mut job, &mut revision, &mut busy, inputs(Some((95, 94)), Some(100)))).await.unwrap();
        assert_eq!(busy.broker_stop_protection.as_ref().unwrap().phase, Phase::CancelPending);
        assert_eq!(rig.count("dependent_stop_cancel"), 0);
        assert_eq!(rig.count("stop_restore"), 0);
        assert_eq!(rig.count("register"), 0);
    }

    #[tokio::test]
    async fn upward_ratchet_runs_preflight_cancel_reconcile_restore_without_any_amend() {
        let rig = Rig::new().await;
        let (state, mut job) = job_fixture(&rig).await;
        // An old saved job (no W3 keys) loads with the safe defaults.
        assert_eq!(job.config.broker_stop_slippage_pct, None);
        assert!(!job.config.broker_stop_trailing_ratchet);
        let mut legacy = serde_json::to_value(pending()).unwrap();
        legacy.as_object_mut().unwrap().remove("ratchet");
        assert_eq!(serde_json::from_value::<State>(legacy).unwrap().ratchet, None);
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cycle = cycle(&state, &costs);
        let mut row = job.stocks[0].clone();
        let mut revision = job.runtime.state_revision;
        let start: DateTime<Utc> = T0.parse().unwrap();
        TEST_CANDLE_NOW
            .scope(start, cycle.ratchet(&state.watch_bot, &mut job, &mut revision, &mut row, inputs(Some((95, 94)), Some(100))))
            .await
            .unwrap();
        assert_eq!(row.broker_stop_protection.as_ref().unwrap().phase, Phase::CancelAccepted);
        assert_eq!(rig.count("dependent_stop_cancel"), 1);
        let cancel_register = rig.calls.lock().unwrap().iter()
            .find(|(a, b)| a == "register" && b["purpose"] == "dependent_stop_cancel").unwrap().1.clone();
        assert_eq!((cancel_register["ratchet_trigger_price"].as_u64(), cancel_register["ratchet_limit_price"].as_u64()), (Some(95), Some(94)));

        let persisted = row.broker_stop_protection.clone().unwrap();
        facts_for(&rig, &persisted, &cycle, Some(0), Some(10), None);
        // One recover pass one second later restores: no decision_input wait, no unprotected gap.
        TEST_CANDLE_NOW
            .scope(start + chrono::Duration::seconds(1), cycle.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, true, Some(100)))
            .await
            .unwrap();
        assert_eq!(rig.count("decision_input"), 0);
        assert_eq!(rig.count("stop_restore"), 1);
        let restore = rig.calls.lock().unwrap().iter().find(|(a, _)| a == "stop_restore").unwrap().1.clone();
        assert_eq!((restore["trigger_price"].as_u64(), restore["limit_price"].as_u64()), (Some(95), Some(94)));
        let done = row.broker_stop_protection.as_ref().unwrap();
        assert_eq!(done.phase, Phase::Active);
        assert_eq!((done.stop.trigger_price, done.stop.limit_price), (95, 94));
        assert!(done.ratchet.is_none());
        assert_eq!(row.broker_stop_order_no.as_deref(), Some("2345679"));
        let actions = rig.calls.lock().unwrap().iter().map(|(a, _)| a.clone()).collect::<std::collections::BTreeSet<_>>();
        assert!(actions.iter().all(|a| ["preflight", "register", "registration", "dependent_stop_cancel", "reconcile", "stop_session", "stop_restore"].contains(&a.as_str())),
            "unexpected transport action: {actions:?}");
    }

    async fn after_cancel(rig: &Rig, filled: Option<u64>, cancelled: Option<u64>, amount: Option<u64>, live: Option<u64>)
        -> (Arc<EngineState>, WatchBotStockRuntime)
    {
        let (state, mut job) = job_fixture(rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cyc = cycle(&state, &costs);
        let mut row = job.stocks[0].clone();
        let mut revision = job.runtime.state_revision;
        let start: DateTime<Utc> = T0.parse().unwrap();
        TEST_CANDLE_NOW
            .scope(start, cyc.ratchet(&state.watch_bot, &mut job, &mut revision, &mut row, inputs(Some((95, 94)), Some(100))))
            .await
            .unwrap();
        let persisted = row.broker_stop_protection.clone().unwrap();
        facts_for(rig, &persisted, &cyc, filled, cancelled, amount);
        TEST_CANDLE_NOW
            .scope(start + chrono::Duration::seconds(1), cyc.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, true, live))
            .await
            .unwrap();
        (state, row)
    }

    /// Ratchet + confirmed zero-fill cancel, returning everything needed to drive `recover`.
    async fn cancelled_ratchet(rig: &Rig) -> (Arc<EngineState>, WatchBotPersistedJob, WatchBotStockRuntime, u64) {
        let (state, mut job) = job_fixture(rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cyc = cycle(&state, &costs);
        let mut row = job.stocks[0].clone();
        let mut revision = job.runtime.state_revision;
        let start: DateTime<Utc> = T0.parse().unwrap();
        TEST_CANDLE_NOW
            .scope(start, cyc.ratchet(&state.watch_bot, &mut job, &mut revision, &mut row, inputs(Some((95, 94)), Some(100))))
            .await
            .unwrap();
        let persisted = row.broker_stop_protection.clone().unwrap();
        facts_for(rig, &persisted, &cyc, Some(0), Some(10), None);
        (state, job, row, revision)
    }

    #[tokio::test]
    async fn closed_or_ending_order_session_blocks_the_ratchet_cancel() {
        let start: DateTime<Utc> = T0.parse().unwrap();
        for end in [0, start.timestamp() + 30, start.timestamp() + 59] {
            let rig = Rig::new().await;
            rig.session_end.store(end, Ordering::SeqCst);
            let (state, mut job) = job_fixture(&rig).await;
            let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
            let cyc = cycle(&state, &costs);
            let mut row = job.stocks[0].clone();
            let mut revision = job.runtime.state_revision;
            TEST_CANDLE_NOW
                .scope(start, cyc.ratchet(&state.watch_bot, &mut job, &mut revision, &mut row, inputs(Some((95, 94)), Some(100))))
                .await
                .unwrap();
            assert_eq!(rig.count("stop_session"), 1, "session end {end}");
            assert_eq!(rig.count("dependent_stop_cancel"), 0, "session end {end}");
            assert_eq!(rig.count("register"), 0);
            assert!(row.broker_stop_protection.is_none());
            assert_eq!(row.broker_stop_order_no.as_deref(), Some("1234567"));
        }
    }

    #[tokio::test]
    async fn trading_day_rollover_before_restore_frees_the_soft_stop() {
        let rig = Rig::new().await;
        let (state, mut job, mut row, mut revision) = cancelled_ratchet(&rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cyc = cycle(&state, &costs);
        let start: DateTime<Utc> = T0.parse().unwrap();
        // Restore not allowed yet (e.g. engine halted): the chain waits in RestoreDue.
        TEST_CANDLE_NOW
            .scope(start + chrono::Duration::seconds(1), cyc.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, false, Some(100)))
            .await
            .unwrap();
        assert_eq!(row.broker_stop_protection.as_ref().unwrap().phase, Phase::RestoreDue);
        assert!(row.broker_stop_protection.as_ref().unwrap().blocks_new_intents());
        TEST_CANDLE_NOW
            .scope(start + chrono::Duration::days(1), cyc.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, true, Some(100)))
            .await
            .unwrap();
        let s = row.broker_stop_protection.as_ref().unwrap();
        assert_eq!((s.phase.clone(), s.ratchet.clone()), (Phase::Terminal, None));
        assert_eq!(s.reason.as_deref(), Some("ratchet_session_rollover"));
        assert!(!s.blocks_new_intents());
        assert_eq!(rig.count("stop_restore"), 0);
    }

    #[tokio::test]
    async fn one_tick_wiggle_never_starts_a_cancel_but_half_a_percent_does() {
        let rig = Rig::new().await;
        let (state, mut job) = job_fixture(&rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cyc = cycle(&state, &costs);
        let mut row = job.stocks[0].clone();
        let mut revision = job.runtime.state_revision;
        let start: DateTime<Utc> = T0.parse().unwrap();
        // resting trigger is 93: 93 + max(93/200, 1) = 94 is the first allowed target
        TEST_CANDLE_NOW
            .scope(start, cyc.ratchet(&state.watch_bot, &mut job, &mut revision, &mut row, inputs(Some((93, 92)), Some(100))))
            .await
            .unwrap();
        assert_eq!(rig.count("dependent_stop_cancel"), 0);
        TEST_CANDLE_NOW
            .scope(start, cyc.ratchet(&state.watch_bot, &mut job, &mut revision, &mut row, inputs(Some((94, 93)), Some(100))))
            .await
            .unwrap();
        assert_eq!(rig.count("dependent_stop_cancel"), 1);
    }

    #[tokio::test]
    async fn holding_change_under_a_pending_ratchet_frees_the_soft_stop_today() {
        let rig = Rig::new().await;
        let (state, mut job, mut row, mut revision) = cancelled_ratchet(&rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cyc = cycle(&state, &costs);
        let start: DateTime<Utc> = T0.parse().unwrap();
        TEST_CANDLE_NOW
            .scope(start + chrono::Duration::seconds(1), cyc.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, false, Some(100)))
            .await
            .unwrap();
        assert_eq!(row.broker_stop_protection.as_ref().unwrap().phase, Phase::RestoreDue);
        // the confirmed holding can no longer be proven while the restore was waiting
        job.ownership.status = "unavailable".into();
        TEST_CANDLE_NOW
            .scope(start + chrono::Duration::seconds(2), cyc.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, true, Some(100)))
            .await
            .unwrap();
        assert_eq!(rig.count("stop_restore"), 0);
        let s = row.broker_stop_protection.as_ref().unwrap();
        assert_eq!((s.phase.clone(), s.ratchet.clone()), (Phase::Terminal, None));
        assert_eq!(s.reason.as_deref(), Some("ratchet_position_changed"));
        assert!(!s.blocks_new_intents());
    }

    #[tokio::test]
    async fn broker_refusal_of_the_new_price_does_not_strand_the_position() {
        let rig = Rig::new().await;
        rig.restore_reject.store(true, Ordering::SeqCst);
        let (state, mut job, mut row, mut revision) = cancelled_ratchet(&rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cyc = cycle(&state, &costs);
        let start: DateTime<Utc> = T0.parse().unwrap();
        TEST_CANDLE_NOW
            .scope(start + chrono::Duration::seconds(1), cyc.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, true, Some(100)))
            .await
            .unwrap();
        assert_eq!(rig.count("stop_restore"), 1);
        let s = row.broker_stop_protection.as_ref().unwrap();
        assert_eq!((s.phase.clone(), s.ratchet.clone()), (Phase::Terminal, None));
        assert_eq!(s.reason.as_deref(), Some("ratchet_restore_rejected"));
        assert!(!s.blocks_new_intents());
    }

    #[tokio::test]
    async fn unknown_live_price_at_restore_time_sends_nothing() {
        let rig = Rig::new().await;
        let (state, mut job, mut row, mut revision) = cancelled_ratchet(&rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cyc = cycle(&state, &costs);
        let start: DateTime<Utc> = T0.parse().unwrap();
        TEST_CANDLE_NOW
            .scope(start + chrono::Duration::seconds(1), cyc.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, true, None))
            .await
            .unwrap();
        assert_eq!(rig.count("stop_restore"), 0);
        let s = row.broker_stop_protection.as_ref().unwrap();
        assert_eq!((s.phase.clone(), s.ratchet.clone()), (Phase::Terminal, None));
        assert_eq!(s.reason.as_deref(), Some("ratchet_live_price_unavailable"));
        assert!(!s.blocks_new_intents());
    }

    #[tokio::test]
    async fn unknown_cancel_outcome_never_reattaches() {
        let rig = Rig::new().await;
        let (_state, row) = after_cancel(&rig, None, None, None, Some(100)).await;
        assert_eq!(rig.count("dependent_stop_cancel"), 1);
        assert_eq!(rig.count("stop_restore"), 0);
        assert_eq!(rig.count("decision_input"), 0);
        let s = row.broker_stop_protection.as_ref().unwrap();
        assert_eq!(s.phase, Phase::CancelUnknown);
        assert_eq!(row.broker_stop_order_no.as_deref(), Some("1234567"));
    }

    #[tokio::test]
    async fn price_at_or_below_new_trigger_at_restore_time_sends_no_dead_stop() {
        for live in [95, 90] {
            let rig = Rig::new().await;
            let (_state, row) = after_cancel(&rig, Some(0), Some(10), None, Some(live)).await;
            assert_eq!(rig.count("stop_restore"), 0, "live {live}");
            let s = row.broker_stop_protection.as_ref().unwrap();
            // Terminal, not Gap: a Gap would block the soft protective exit.
            assert_eq!((s.phase.clone(), s.ratchet.clone()), (Phase::Terminal, None));
            assert_eq!(s.reason.as_deref(), Some("ratchet_target_breached"));
            assert!(row.broker_stop_order_no.is_none());
            assert!(!s.blocks_new_intents());
        }
        // just above the trigger still restores
        let rig = Rig::new().await;
        let (_state, row) = after_cancel(&rig, Some(0), Some(10), None, Some(96)).await;
        assert_eq!(rig.count("stop_restore"), 1);
        assert_eq!(row.broker_stop_protection.as_ref().unwrap().phase, Phase::Active);
    }

    #[tokio::test]
    async fn partial_fill_during_cancel_never_reattaches_the_ratcheted_stop() {
        let rig = Rig::new().await;
        let (_state, row) = after_cancel(&rig, Some(4), Some(6), Some(400), Some(100)).await;
        assert_eq!(rig.count("stop_restore"), 0);
        assert_eq!(rig.count("decision_input"), 0);
        let s = row.broker_stop_protection.as_ref().unwrap();
        assert_eq!(s.phase, Phase::Terminal);
        assert!(s.ratchet.is_none());
        assert_eq!(s.reason.as_deref(), Some("ratchet_stop_filled"));
        assert!(row.broker_stop_order_no.is_none());
    }

    #[test]
    fn w3_ui_trigger_source_derivation_and_legacy_deserialization() {
        use crate::watch_bot::model::broker_stop_w3::derive_broker_stop_trigger_with_source;
        use crate::graph_runtime::model::{AtrRule, RuntimeRiskSettings, StopLossBasis};
        let mut r = WatchBotStockRuntime {
            code: "005930".into(),
            strategy_qty: Some(10),
            strategy_avg_entry_price: Some(100.0),
            ..Default::default()
        };
        let pct = RuntimeRiskSettings { stop_loss_pct: Some(5.0), stop_loss_basis: StopLossBasis::EntryPct, ..Default::default() };
        let atr = RuntimeRiskSettings { stop_loss_atr: Some(AtrRule { period: 14, multiplier: 2.0 }), ..Default::default() };

        assert_eq!(derive_broker_stop_trigger_with_source(Some(91.0), Some(&pct), &r, None, None), Some((91.0, true, "explicit")));
        assert_eq!(derive_broker_stop_trigger_with_source(None, Some(&pct), &r, None, None), Some((95.0, false, "stop_loss")));
        r.graph_state.insert("entry_atr".into(), json!(3.0));
        assert_eq!(derive_broker_stop_trigger_with_source(None, Some(&atr), &r, None, None), Some((94.0, false, "stop_loss_atr")));
        r.protect.exit_level = Some(104.5);
        assert_eq!(derive_broker_stop_trigger_with_source(None, Some(&pct), &r, None, None), Some((104.5, false, "trailing_stop")));

        // Legacy JSON without new trigger_source / broker_stop_trigger_* fields still loads cleanly.
        let legacy: WatchBotStockRuntime = serde_json::from_value(json!({"code": "005930", "name": "삼성전자"})).unwrap();
        assert_eq!((legacy.broker_stop_trigger_price, legacy.broker_stop_limit_price, legacy.broker_stop_trigger_source), (None, None, None));
    }

    #[tokio::test]
    async fn w3_ui_ratchet_with_source_persists_and_serializes_trigger_source() {
        let rig = Rig::new().await;
        let (state, mut job) = job_fixture(&rig).await;
        let costs = crate::watch_bot::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
        let cycle = cycle(&state, &costs);
        let mut row = job.stocks[0].clone();
        let mut revision = job.runtime.state_revision;
        let start: DateTime<Utc> = T0.parse().unwrap();
        TEST_CANDLE_NOW
            .scope(
                start,
                cycle.ratchet_with_source(
                    &state.watch_bot,
                    &mut job,
                    &mut revision,
                    &mut row,
                    inputs(Some((95, 94)), Some(100)),
                    Some("trailing_stop"),
                ),
            )
            .await
            .unwrap();
        let pending_state = row.broker_stop_protection.as_ref().unwrap().clone();
        facts_for(&rig, &pending_state, &cycle, Some(0), Some(10), None);
        TEST_CANDLE_NOW
            .scope(
                start + chrono::Duration::seconds(1),
                cycle.recover_priced(&state.watch_bot, &mut job, &mut revision, &mut row, true, Some(100)),
            )
            .await
            .unwrap();
        let s = row.broker_stop_protection.as_ref().unwrap();
        assert_eq!(s.phase, Phase::Active);
        assert_eq!(s.trigger_source.as_deref(), Some("trailing_stop"));
        assert_eq!(row.broker_stop_trigger_source.as_deref(), Some("trailing_stop"));
        assert_eq!((row.broker_stop_trigger_price, row.broker_stop_limit_price), (Some(95), Some(94)));
        let wire = serde_json::to_value(s).unwrap();
        assert_eq!(wire["trigger_source"], json!("trailing_stop"));
    }
}
