use super::*;
use chrono::DateTime;
use serde_json::json;

fn pending() -> State {
    State {
        phase: Phase::CancelPending,
        cancel_operation_id: "cancel-1".into(),
        stop: Stop {
            order_no: "1234567".into(),
            organization_no: "00123".into(),
            venue: "KRX".into(),
            exchange_division: "02".into(),
            ordered: 10,
            trigger_price: 93,
            limit_price: 92,
        },
        trading_date: "20261112".into(),
        evidence_ref: "private:pre".into(),
        signal_key: "exit".into(),
        input_valid_until_utc: 1_794_444_444,
        owner_ack: None,
        exit_attempt_id: None,
        exit_nosend_revision: None,
        restore_attempt_id: None,
        consumed_permit: None,
        reason: None,
        waiting_for_session: false,
        reattach: None,
        ratchet: None,
        trigger_source: None,
    }
}

fn observation(state: &State, filled: Option<u64>, cancelled: Option<u64>, amount: Option<u64>) -> Value {
    let input = json!({
        "operation_id": state.cancel_operation_id, "operation": "stop_cancel", "version": 1,
        "expected_scope": "scope", "observed_scope": "scope", "read_ok": true, "complete": true,
        "candidates": 1, "identity": "order_number",
        "expected_order_no": state.stop.order_no, "order_no": state.stop.order_no,
        "state": if filled == Some(10) { "filled" } else { "cancelled" },
        "ordered": "10", "remaining": "0",
        "filled": filled.map(|v| v.to_string()).unwrap_or_default(),
        "cancelled": cancelled.map(|v| v.to_string()).unwrap_or_default(),
        "cancel_confirmed": true,
    });
    let contract: Contract = serde_json::from_str(include_str!("../../../contracts/order-reconcile-v1.json")).unwrap();
    let decision = order_reconcile::decide(&contract, &serde_json::from_value(input.clone()).unwrap());
    json!({
        "input": input, "decision": decision, "evidence_ref": "private:after", "revision": 30,
        "trading_date": state.trading_date, "symbol": "005930", "order_no": state.stop.order_no,
        "original_order_no": state.stop.order_no, "organization_no": state.stop.organization_no,
        "venue": "KRX", "kis_exchange": {"excg_id_dvsn_Cd":"KRX","excg_dvsn_cd":"02"},
        "filled_qty": filled, "cancelled_qty": cancelled, "cumulative_amount": amount,
        "session_open": true, "children_complete":true,
    })
}

fn acknowledged(state: &State, sample: Value) -> Option<OwnerAck> {
    serde_json::from_value::<Observation>(sample).unwrap().cancellation(state, "scope", "005930", "kis")
}

#[test]
fn zero_fill_cancel_vs_null_qty_and_legacy_stop_exchange_proof() {
    let state = pending();
    let raw = observation(&state, Some(0), Some(10), None);
    let ack = acknowledged(&state, raw.clone()).unwrap();
    assert_eq!((ack.cumulative_cursor, ack.cumulative_amount, ack.cancelled_quantity), (0, 0, Some(10)));
    let mut unknown = raw.clone();
    unknown["cancelled_qty"] = Value::Null;
    assert_eq!(acknowledged(&state, unknown), None);
    assert_eq!(acknowledged(&state, observation(&state, None, Some(10), None)), None);
    assert_eq!(acknowledged(&state, observation(&state, Some(3), Some(7), None)), None);
    let mut divergent = raw;
    divergent["decision"]["ledger_effect"] = "none".into();
    assert_eq!(acknowledged(&state, divergent), None);
    assert_eq!(
        acknowledged(&state, observation(&state, Some(10), Some(0), Some(999))).unwrap().cancelled_quantity,
        Some(0)
    );

    let fill = WatchBotFill {
        is_broker_stop_ledger: true,
        order_type: Some("limit".into()),
        order_id: Some("1234567".into()),
        signal_key: Some("stop".into()),
        timestamp: "2026-11-12T01:00:00Z".into(),
        remaining_quantity: Some(10),
        reconciliation_status: Some("submitted".into()),
        ..Default::default()
    };
    let policy = WatchBotExecutionPolicy { limit_timeout_seconds: Some(1), ..Default::default() };
    assert!(super::super::super::execution_policy::timed_out_limit_orders(&[fill], &policy, 1_794_444_444,).is_empty());

    let row = WatchBotStockRuntime {
        code: "005930".into(),
        broker_stop_order_no: Some(state.stop.order_no.clone()),
        ..Default::default()
    };
    let mut pre = json!({
        "scope":"scope", "trading_date":state.trading_date, "symbol":"005930", "side":"SELL",
        "order_type":"22", "evidence_ref":"private:pre", "complete":true, "possible_qty":10, "stop":state.stop,
        "kis_exchange":{"excg_id_dvsn_cd":"KRX","excg_dvsn_cd":"02","excg_id_dvsn_name":"한국거래소"},
    });
    let proves = |candidate| serde_json::from_value::<Preflight>(candidate).unwrap().proves("scope", &row, "kis", "kr");
    assert!(proves(pre.clone()));
    pre["kis_exchange"]["excg_id_dvsn_cd"] = "NXT".into();
    assert!(!proves(pre));
}

#[test]
fn partial_fill_and_activated_child_require_matching_terminal_evidence() {
    let state = pending();
    let mut evidence = observation(&state, Some(3), Some(7), Some(300));
    evidence["child_order_no"] = "7654321".into();
    evidence["child_remaining"] = 2.into();
    assert_eq!(acknowledged(&state, evidence.clone()), None);
    evidence["child_remaining"] = 0.into();
    let first = acknowledged(&state, evidence).unwrap();
    assert_eq!((first.order_no.as_str(), first.cumulative_cursor, first.cumulative_amount), ("7654321", 3, 300));
    let next = acknowledged(&state, observation(&state, Some(5), Some(5), Some(504))).unwrap();
    assert_eq!((next.cumulative_cursor, next.cumulative_amount, next.cancelled_quantity), (5, 504, Some(5)));
}

#[test]
fn restore_permit_requires_a_matching_new_resolution() {
    let mut state = pending();
    state.phase = Phase::RestoreDue;
    state.exit_nosend_revision = Some(19);
    let mut input = observation(&state, Some(0), Some(10), None);
    let permit = state.permit(&serde_json::from_value(input.clone()).unwrap()).unwrap();
    assert_eq!((permit.prev_terminal_attempt_id.as_deref(), permit.resolved_observation_revision), (None, 19));
    state.consumed_permit = Some(permit);
    assert_eq!(state.permit(&serde_json::from_value(input.clone()).unwrap()), None);
    state.restore_attempt_id = Some("restore-1".into());
    state.reason = Some("halt".into());
    input["session_changed"] = true.into();
    input["resolved_attempt_id"] = "restore-1".into();
    input["resolved_reason"] = "halt".into();
    assert_eq!(state.permit(&serde_json::from_value(input.clone()).unwrap()), None);
    input["session_changed"] = false.into();
    let observation = serde_json::from_value(input).unwrap();
    let permit = state.permit(&observation).unwrap();
    assert_eq!(permit.resolved_observation_revision, 30);
    state.consumed_permit = Some(permit);
    assert_eq!(state.permit(&observation), None);
    state.phase = Phase::RestorePending;
    assert_eq!(state.permit(&observation), None);
}

#[test]
fn only_a_verified_expired_sell_creates_a_restoration_basis() {
    let mut state = pending();
    state.phase = Phase::ExitPending;
    exit_disposition(&mut state, Some("timeout"), 11);
    assert_eq!(state.phase, Phase::ExitPending);
    assert_eq!(state.exit_nosend_revision, None);
    exit_disposition(
        &mut state,
        Some(
            &json!({"sent":false,"blocked":true,
        "code":"order_session_ended","message":"denied","phase":"admission_rejected"})
            .to_string(),
        ),
        12,
    );
    assert_eq!(state.phase, Phase::Gap);
    assert_eq!(state.exit_nosend_revision, None);

    state.phase = Phase::ExitPending;
    exit_disposition(&mut state, Some(&super::super::super::order_candle_guard::expired_denial()), 13);
    assert_eq!(state.phase, Phase::ExitPending);
    assert_eq!(state.exit_nosend_revision, Some(13));
    let reloaded: State = serde_json::from_value(serde_json::to_value(&state).unwrap()).unwrap();
    assert_eq!(reloaded, state);
}

struct StopTestWorkspace {
    root: std::path::PathBuf,
    previous_secret: Option<std::ffi::OsString>,
    // Declared last so the secret is restored before the directory is removed.
    _dir: crate::test_temp::TestTempDir,
}

impl StopTestWorkspace {
    fn new() -> Self {
        let dir = crate::test_temp::TestTempDir::new("w8b-stop");
        let root = dir.path().to_path_buf();
        let key = root.join("fixture-key");
        std::fs::write(&key, [b'k'; 64]).unwrap();
        let previous_secret = std::env::var_os("FILL_STREAM_SECRET_FILE");
        std::env::set_var("FILL_STREAM_SECRET_FILE", key);
        Self { root, previous_secret, _dir: dir }
    }
}

impl Drop for StopTestWorkspace {
    fn drop(&mut self) {
        if let Some(previous) = &self.previous_secret {
            std::env::set_var("FILL_STREAM_SECRET_FILE", previous);
        } else {
            std::env::remove_var("FILL_STREAM_SECRET_FILE");
        }
    }
}

#[tokio::test]
async fn cancellation_ack_preserves_stop_and_restart_only_restores_after_proof() {
    use super::super::super::{history::TEST_CANDLE_NOW, persistence, tests::MockLiveConsent};
    use axum::{
        extract::{Path, State as AxumState},
        routing::post,
        Json, Router,
    };
    use std::sync::{
        atomic::{AtomicBool, Ordering},
        Arc, Mutex,
    };

    let _consent = MockLiveConsent::enable();
    let fixture = StopTestWorkspace::new();
    let root = fixture.root.clone();
    let root_path = root.to_str().unwrap();
    let calls = Arc::new(Mutex::new(Vec::<(String, Value)>::new()));
    let facts = Arc::new(Mutex::new(None::<Value>));
    let register_available = Arc::new(AtomicBool::new(true));
    let app = Router::new()
        .route("/internal/watch-bot/stop/:action", post(
            |Path(action): Path<String>, AxumState((calls, facts, root, register_available)): AxumState<(
                Arc<Mutex<Vec<(String, Value)>>>, Arc<Mutex<Option<Value>>>, String, Arc<AtomicBool>,
            )>, Json(body): Json<Value>| async move {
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
                    "register" | "registration" => json!({"scope":body["scope"],"operation_id":body["operation_id"],
                        "registered":register_available.load(Ordering::SeqCst)}),
                    "dependent_stop_cancel" | "orphan_cancel" => order_outcome::fixture_accepted(
                        "kiwoom", "kt10000", br#"{"return_code":0,"ord_no":"2345678"}"#),
                    "reconcile" => facts.lock().unwrap().clone().expect("reconciliation fixture"),
                    "decision_input" => json!({"sent":null}),
                    "stop_restore" => {
                        let identity = empty_workspace("stop-fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
                        let saved = persistence::replay_workspace_after_publication_failure(&root, &identity).unwrap();
                        let protection = saved.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap();
                        assert_eq!(protection.phase, Phase::RestorePending);
                        assert_eq!(serde_json::to_value(&protection.consumed_permit).unwrap(), body["permit"]);
                        json!({"sent": null})
                    }
                    _ => panic!("unexpected action {action}"),
                })
            }
        )).with_state((calls.clone(), facts.clone(), root_path.to_string(), register_available.clone()));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
    let reload = |state: Arc<EngineState>| async move {
        state.watch_bot.bootstrap(state.clone()).await;
        state.watch_bot.workspace_snapshot("stop-fixture", "prod", kind).await.jobs.into_iter().next().unwrap()
    };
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
    }))
    .unwrap();
    workspace.jobs.push(job);
    persistence::save_workspace_file(root_path, &workspace).unwrap();
    let mut job = reload(state.clone()).await;
    let costs = super::super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
    fn context<'a>(engine: &'a EngineState, costs: &'a super::super::super::cost_schedule::JobCostPolicy) -> Cycle<'a> {
        Cycle {
            gateway: StopGateway {
                state: engine,
                user_id: "stop-fixture",
                mode: "prod",
                provider: "kiwoom",
                profile: "prod",
                account: "1234567890",
                job_id: "job",
                market: "kr",
            },
            workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            money: WatchBotMoney::KRW,
            costs,
        }
    }
    let cycle = context(&state, &costs);
    let mut row = job.stocks[0].clone();
    let mut revision = job.runtime.state_revision;
    // The same C execution is seen through cumulative reports 3 → 5.
    // A later delivery of cursor 3 must leave ownership and actual money at 5/504.
    let mut accounting = job.clone();
    ownership::ensure_job_ownership(&mut accounting, root_path, WatchBotMoney::KRW);
    let mut owned_row = row.clone();
    let chain = pending();
    let first = OwnerAck {
        order_no: "7654321".into(),
        cumulative_cursor: 3,
        cumulative_amount: 300,
        cancelled_quantity: None,
        owner_accounting_revision: 10,
    };
    cycle.apply_accounting(&mut accounting, &mut owned_row, &chain, &first, 7).unwrap();
    assert_eq!(ownership::owned_quantity_for_symbol(&accounting, "005930", WatchBotMoney::KRW), 7);
    let second =
        OwnerAck { cumulative_cursor: 5, cumulative_amount: 504, owner_accounting_revision: 11, ..first.clone() };
    cycle.apply_accounting(&mut accounting, &mut owned_row, &chain, &second, 5).unwrap();
    assert_eq!(ownership::owned_quantity_for_symbol(&accounting, "005930", WatchBotMoney::KRW), 5);
    assert!(cycle.apply_accounting(&mut accounting, &mut owned_row, &chain, &first, 7).is_err());
    assert_eq!(ownership::owned_quantity_for_symbol(&accounting, "005930", WatchBotMoney::KRW), 5);
    let fills = accounting.fills.iter().filter(|fill| fill.is_broker_stop_ledger).collect::<Vec<_>>();
    assert_eq!(fills.len(), 1);
    assert_eq!((fills[0].quantity, fills[0].gross_amount), (5, Some(504)));
    let mut partial_restore = chain.clone();
    partial_restore.restore_attempt_id = Some("restored-partial".into());
    partial_restore.owner_ack = Some(OwnerAck { cancelled_quantity: Some(5), ..second });
    cycle.activate(&mut accounting, &mut owned_row, &mut partial_restore, "set-5", "00222").unwrap();
    assert_eq!((partial_restore.stop.order_no.as_str(), partial_restore.stop.ordered), ("set-5", 5));
    assert_eq!(accounting.fills[0].submitted_quantity, Some(5));

    let start: DateTime<Utc> = "2026-11-12T01:00:00Z".parse().unwrap();
    let manager = &state.watch_bot;
    TEST_CANDLE_NOW
        .scope(start, async {
            cycle.cancel(manager, &mut job, &mut revision, &mut row, ("exit", start.timestamp()), false).await.unwrap();
            assert_eq!(row.broker_stop_order_no.as_deref(), Some("1234567"));
            assert_eq!(row.broker_stop_protection.as_ref().unwrap().phase, Phase::Active);
            assert!(!calls.lock().unwrap().iter().any(|(action, _)| action == "dependent_stop_cancel"));
            cycle
                .cancel(manager, &mut job, &mut revision, &mut row, ("exit", start.timestamp() + 1), false)
                .await
                .unwrap();
        })
        .await;
    assert_eq!(row.broker_stop_protection.as_ref().unwrap().phase, Phase::CancelAccepted);
    assert_eq!(row.broker_stop_order_no.as_deref(), Some("1234567"));
    let post_count = |purpose: &str| calls.lock().unwrap().iter().filter(|(action, _)| action == purpose).count();
    assert_eq!(post_count("dependent_stop_cancel"), 1);
    assert_eq!(post_count("decision_input"), 0);
    assert_eq!(post_count("stop_restore"), 0);

    let persisted = row.broker_stop_protection.clone().unwrap();
    let mut sample = observation(&persisted, Some(0), Some(10), None);
    let scope = cycle.gateway.scope(&row.code, &persisted.trading_date);
    sample["input"]["expected_scope"] = scope.clone().into();
    sample["input"]["observed_scope"] = scope.into();
    *facts.lock().unwrap() = Some(sample.clone());
    let restart = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let mut recovered = reload(restart.clone()).await;
    let mut recovered_row = recovered.stocks[0].clone();
    let mut recovered_revision = recovered.runtime.state_revision;
    let cycle = context(&restart, &costs);
    TEST_CANDLE_NOW
        .scope(start + chrono::Duration::seconds(2), async {
            cycle
                .recover(&restart.watch_bot, &mut recovered, &mut recovered_revision, &mut recovered_row, true)
                .await
                .unwrap();
            assert_eq!(
                recovered_row.broker_stop_protection.as_ref().unwrap().owner_ack.as_ref().unwrap().cumulative_cursor,
                0
            );
            assert_eq!(recovered_row.broker_stop_protection.as_ref().unwrap().phase, Phase::ExitPending);
            cycle
                .recover(&restart.watch_bot, &mut recovered, &mut recovered_revision, &mut recovered_row, true)
                .await
                .unwrap();
            assert_eq!(recovered_row.broker_stop_protection.as_ref().unwrap().phase, Phase::RestorePending);
        })
        .await;
    assert_eq!(post_count("stop_restore"), 1);
    let pending_attempt = recovered_row.broker_stop_protection.as_ref().unwrap();
    assert_eq!(pending_attempt.phase, Phase::RestorePending);
    let attempt_id = pending_attempt.restore_attempt_id.clone().unwrap();
    let decision = crate::order_response::classify("kiwoom", "", "kt10000", 200, br#"{"return_code":1}"#, true);
    assert_eq!(decision.outcome, crate::order_response::REJECTED);
    let mut receipt = sample.clone();
    receipt["input"]["operation_id"] = attempt_id.clone().into();
    receipt["receipt_operation_id"] = "different-attempt".into();
    receipt["receipt"] = json!({"kiwoom":{"_order_response": decision}});
    *facts.lock().unwrap() = Some(receipt.clone());
    TEST_CANDLE_NOW
        .scope(
            start,
            cycle.recover(&restart.watch_bot, &mut recovered, &mut recovered_revision, &mut recovered_row, true),
        )
        .await
        .unwrap();
    assert_eq!(recovered_row.broker_stop_protection.as_ref().unwrap().phase, Phase::RestorePending);
    receipt["receipt_operation_id"] = attempt_id.into();
    *facts.lock().unwrap() = Some(receipt);
    TEST_CANDLE_NOW
        .scope(
            start,
            cycle.recover(&restart.watch_bot, &mut recovered, &mut recovered_revision, &mut recovered_row, true),
        )
        .await
        .unwrap();
    assert_eq!(recovered_row.broker_stop_protection.as_ref().unwrap().phase, Phase::RestoreDue);
    assert_eq!(recovered_row.broker_stop_protection.as_ref().unwrap().reason.as_deref(), Some("1"));
    assert_eq!(post_count("stop_restore"), 1);
    let rejected = recovered_row.broker_stop_protection.as_ref().unwrap();
    sample["session_open"] = false.into();
    *facts.lock().unwrap() = Some(sample.clone());
    let reads = post_count("reconcile");
    TEST_CANDLE_NOW
        .scope(start + chrono::Duration::hours(10), async {
            let mut snapshot = reload(Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base))).await;
            assert_eq!(
                snapshot.stocks[0].broker_stop_protection.as_ref().unwrap().restore_attempt_id,
                rejected.restore_attempt_id
            );
            let mut row = snapshot.stocks[0].clone();
            let mut revision = snapshot.runtime.state_revision;
            cycle.recover(&restart.watch_bot, &mut snapshot, &mut revision, &mut row, true).await.unwrap();
            assert!(row.broker_stop_protection.as_ref().unwrap().waiting_for_session);
            recovered = snapshot;
            recovered_revision = revision;
        })
        .await;
    assert_eq!(post_count("reconcile"), reads + 1);

    sample["session_open"] = true.into();
    sample["session_changed"] = true.into();
    sample["resolved_attempt_id"] = json!(rejected.restore_attempt_id);
    sample["resolved_reason"] = json!(rejected.reason);
    sample["revision"] = 31.into();
    *facts.lock().unwrap() = Some(sample.clone());
    recovered_row = recovered.stocks[0].clone();
    TEST_CANDLE_NOW
        .scope(start + chrono::Duration::days(1), async {
            cycle
                .recover(&restart.watch_bot, &mut recovered, &mut recovered_revision, &mut recovered_row, true)
                .await
                .unwrap();
        })
        .await;
    assert_eq!(post_count("stop_restore"), 1);

    // Same-day cause resolution, with two independently read job snapshots.
    sample["session_changed"] = false.into();
    *facts.lock().unwrap() = Some(sample);
    let mut competing = recovered.clone();
    let mut competing_row = recovered_row.clone();
    let mut competing_revision = recovered_revision;
    TEST_CANDLE_NOW
        .scope(start + chrono::Duration::seconds(3), async {
            let (a, b) = tokio::join!(
                cycle.recover(&restart.watch_bot, &mut recovered, &mut recovered_revision, &mut recovered_row, true),
                cycle.recover(&restart.watch_bot, &mut competing, &mut competing_revision, &mut competing_row, true),
            );
            assert_ne!(a.is_ok(), b.is_ok());
        })
        .await;
    assert_eq!(post_count("stop_restore"), 2);
    recovered =
        restart.watch_bot.workspace_snapshot("stop-fixture", "prod", kind).await.jobs.into_iter().next().unwrap();
    recovered_row = recovered.stocks[0].clone();
    recovered_revision = recovered.runtime.state_revision;
    let unknown = recovered_row.broker_stop_protection.as_ref().unwrap();
    assert_eq!(unknown.phase, Phase::RestorePending);
    let restore_id = unknown.restore_attempt_id.clone().unwrap();
    let scope = cycle.gateway.scope(&recovered_row.code, &unknown.trading_date);
    let late_input = json!({
        "operation_id":restore_id, "operation":"stop_new", "version":1,
        "expected_scope":scope, "observed_scope":scope, "read_ok":true, "complete":true,
        "candidates":1, "identity":"order_number", "expected_order_no":"3456789", "order_no":"3456789",
        "state":"live", "ordered":"10", "filled":"0", "remaining":"10", "stop_verified":true,
    });
    *facts.lock().unwrap() = Some(json!({
        "input":late_input, "decision":{"status":"confirmed","reason":"broker_live",
            "order_state":"live","ledger_effect":"bind_and_apply_cumulative_fill"},
        "evidence_ref":"private:late-restore", "revision":32, "trading_date":unknown.trading_date,
        "symbol":"005930", "order_no":"3456789", "original_order_no":"3456789", "organization_no":"00123",
        "venue":"KRX", "kis_exchange":{"excg_id_dvsn_cd":"KRX","excg_dvsn_cd":"02"},
        "children_complete":true, "session_open":true,
    }));
    TEST_CANDLE_NOW
        .scope(start + chrono::Duration::seconds(4), async {
            cycle
                .recover(&restart.watch_bot, &mut recovered, &mut recovered_revision, &mut recovered_row, true)
                .await
                .unwrap();
            assert_eq!(recovered_row.broker_stop_protection.as_ref().unwrap().phase, Phase::Active);
            cycle
                .recover(&restart.watch_bot, &mut recovered, &mut recovered_revision, &mut recovered_row, true)
                .await
                .unwrap();
        })
        .await;
    assert_eq!(post_count("stop_restore"), 2);
    let restore = calls.lock().unwrap().iter().rev().find(|(action, _)| action == "stop_restore").unwrap().1.clone();
    assert_eq!(
        (restore["quantity"].as_u64(), restore["trigger_price"].as_u64(), restore["limit_price"].as_u64()),
        (Some(10), Some(93), Some(92))
    );
    assert_eq!(recovered_row.broker_stop_order_no.as_deref(), Some("3456789"));
    let active = recovered_row.broker_stop_protection.as_ref().unwrap();
    assert_eq!(
        (active.stop.order_no.as_str(), active.stop.organization_no.as_str(), active.stop.ordered),
        ("3456789", "00123", 10)
    );
    register_available.store(false, Ordering::SeqCst);
    TEST_CANDLE_NOW
        .scope(start, async {
            assert!(cycle
                .cancel(
                    &restart.watch_bot,
                    &mut recovered,
                    &mut recovered_revision,
                    &mut recovered_row,
                    ("exit", start.timestamp() + 30),
                    false
                )
                .await
                .is_err());
        })
        .await;
    assert_eq!(post_count("dependent_stop_cancel"), 1);
    assert_eq!(recovered_row.broker_stop_order_no.as_deref(), Some("3456789"));
    TEST_CANDLE_NOW
        .scope(start + chrono::Duration::seconds(2), async {
            cycle
                .cancel(
                    &restart.watch_bot,
                    &mut recovered,
                    &mut recovered_revision,
                    &mut recovered_row,
                    ("", start.timestamp()),
                    true,
                )
                .await
                .unwrap();
        })
        .await;
    assert_eq!(post_count("orphan_cancel"), 1);
    assert_eq!(
        recovered_row.broker_stop_protection.as_ref().unwrap().reason.as_deref(),
        Some("orphan_cancel_registration_failed")
    );
    register_available.store(true, Ordering::SeqCst);
    let orphan = calls.lock().unwrap().iter().find(|(action, _)| action == "orphan_cancel").unwrap().1.clone();
    assert!(orphan["input_valid_until_utc"].is_null());
    // Separate replay root for the physical SELL crash window. The workspace
    // contains the claimed exit, while its transport result is deliberately absent.
    let sell_root = root.join("sell-restart");
    let sell_engine = Arc::new(crate::series_fetch::tests::n7f_test_state(&sell_root, &base));
    let sell_cycle = context(&sell_engine, &costs);
    let mut seed = empty_workspace("stop-fixture", "prod", kind);
    let mut sell_row = row;
    let mut chain = sell_row.broker_stop_protection.take().unwrap();
    chain.phase = Phase::Ready;
    chain.owner_ack = Some(OwnerAck {
        order_no: chain.stop.order_no.clone(),
        cumulative_cursor: 0,
        cumulative_amount: 0,
        cancelled_quantity: Some(10),
        owner_accounting_revision: 30,
    });
    sell_row.broker_stop_order_no = None;
    sell_row.broker_stop_org_no = None;
    sell_row.broker_stop_protection = Some(chain.clone());
    super::super::super::protect_ledger::copy_runtime_projection(&mut job, &sell_row);
    seed.jobs.push(job);
    persistence::save_workspace_file(&sell_engine.data_root, &seed).unwrap();
    let sell_snapshot = reload(sell_engine.clone()).await;
    let mut intent = super::super::super::reconcile::new_live_order_intent(
        &sell_row,
        Side::Sell,
        10,
        100.0,
        WatchBotMoney::KRW,
        "kiwoom",
        "prod",
        "1234567890",
        "exit",
        "limit",
        Some("KRX"),
        None,
        0,
        None,
        Default::default(),
    )
    .unwrap()
    .fill;
    let exit_id = intent.client_intent_id.clone().unwrap();
    intent.cancel_operation_id = Some(chain.cancel_operation_id.clone());
    chain.phase = Phase::ExitPending;
    chain.exit_attempt_id = Some(exit_id.clone());
    sell_row.broker_stop_protection = Some(chain.clone());
    let scope = sell_cycle.gateway.scope(&sell_row.code, &chain.trading_date);
    let command = json!({"operation_id":exit_id,"scope":scope,"symbol":"005930",
        "purpose":"decision_input","quantity":10,"cancel_operation_id":chain.cancel_operation_id});
    sell_cycle.register(&command, &exit_id, &scope).await.unwrap();
    sell_engine
        .watch_bot
        .persist_live_order_intent(
            &sell_engine.data_root,
            "stop-fixture",
            "prod",
            kind,
            "job",
            sell_snapshot.runtime.state_revision,
            &intent,
            &sell_row,
        )
        .await
        .unwrap();
    assert!(sell_cycle.gateway.dispatch("decision_input", command).await.is_err());
    assert_eq!(post_count("decision_input"), 1);
    let mut unresolved = observation(&chain, None, None, None);
    unresolved["input"]["operation_id"] = exit_id.clone().into();
    unresolved["input"]["operation"] = "new".into();
    unresolved["input"]["expected_scope"] = scope.clone().into();
    unresolved["input"]["observed_scope"] = scope.into();
    *facts.lock().unwrap() = Some(unresolved);
    let restarted_sell_engine = Arc::new(crate::series_fetch::tests::n7f_test_state(&sell_root, &base));
    let mut recovered_sell = reload(restarted_sell_engine.clone()).await;
    let mut sell_revision = recovered_sell.runtime.state_revision;
    let mut sell_row = recovered_sell.stocks[0].clone();
    TEST_CANDLE_NOW
        .scope(start + chrono::Duration::seconds(6), async {
            context(&restarted_sell_engine, &costs)
                .recover(&restarted_sell_engine.watch_bot, &mut recovered_sell, &mut sell_revision, &mut sell_row, true)
                .await
                .unwrap();
        })
        .await;
    assert_eq!(sell_row.broker_stop_protection.as_ref().unwrap().phase, Phase::ExitPending);
    assert_eq!(post_count("decision_input"), 1);
    assert_eq!(post_count("stop_restore"), 2);

    server.abort();
}

#[tokio::test]
async fn w8b_n26_n42_stop_fill_restart_reconcile_exact_once_and_no_duplicate_order() {
    use super::super::super::{persistence, tests::MockLiveConsent};
    use axum::{
        extract::{Path, State as AxumState},
        routing::post,
        Json, Router,
    };
    use core_engine_rust::order_reconcile::{self, Contract};
    use std::sync::{Arc, Mutex};

    let _consent = MockLiveConsent::enable();
    let fixture = StopTestWorkspace::new();
    let root = fixture.root.clone();
    let root_path = root.to_str().unwrap().to_string();
    let identity = empty_workspace("stop-fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    let calls = Arc::new(Mutex::new(Vec::<(String, Value)>::new()));
    let facts = Arc::new(Mutex::new(Value::Null));
    let app = Router::new()
        .route(
            "/internal/watch-bot/stop/:action",
            post(
                |Path(action): Path<String>,
                 AxumState((calls, facts)): AxumState<(
                    Arc<Mutex<Vec<(String, Value)>>>,
                    Arc<Mutex<Value>>,
                )>,
                 Json(body): Json<Value>| async move {
                    calls.lock().unwrap().push((action.clone(), body));
                    Json(match action.as_str() {
                        "reconcile" => facts.lock().unwrap().clone(),
                        other => panic!("unexpected action {other}"),
                    })
                },
            ),
        )
        .with_state((calls.clone(), facts.clone()));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });

    let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
    let costs = super::super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
    fn context<'a>(
        engine: &'a EngineState,
        costs: &'a super::super::super::cost_schedule::JobCostPolicy,
    ) -> Cycle<'a> {
        Cycle {
            gateway: StopGateway {
                state: engine,
                user_id: "stop-fixture",
                mode: "prod",
                provider: "kiwoom",
                profile: "prod",
                account: "1234567890",
                job_id: "job",
                market: "kr",
            },
            workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            money: WatchBotMoney::KRW,
            costs,
        }
    }
    let reload = |state: Arc<EngineState>| async move {
        state.watch_bot.bootstrap(state.clone()).await;
        state
            .watch_bot
            .workspace_snapshot("stop-fixture", "prod", kind)
            .await
            .jobs
            .into_iter()
            .next()
            .unwrap()
    };
    let ledger = |job: &WatchBotPersistedJob| {
        job.fills
            .iter()
            .filter(|fill| fill.is_broker_stop_ledger)
            .cloned()
            .collect::<Vec<_>>()
    };
    let owned = |job: &WatchBotPersistedJob| {
        ownership::owned_quantity_for_symbol(job, "005930", WatchBotMoney::KRW)
    };
    let post_count = |purpose: &str| {
        calls
            .lock()
            .unwrap()
            .iter()
            .filter(|(action, _)| action == purpose)
            .count()
    };

    let mut workspace = empty_workspace("stop-fixture", "prod", kind);
    workspace.kill_switch = false;
    let job: WatchBotPersistedJob = serde_json::from_value(json!({
        "config":{"id":"job","name":"job","strategy_name":"fixture","enabled":false,"dry_run":false,
            "execution_provider":"kiwoom","execution_profile":"prod","market_session":"J","signal_timeframe":"1m",
            "stocks":[{"code":"005930"}]},
        "stocks":[{"code":"005930","broker_stop_order_no":"1234567","strategy_qty":10,
            "strategy_cost_amount":1000}],
        "fills":[{"id":"owned","timestamp":"2026-11-12T00:01:00Z","stock_code":"005930","side":"BUY",
            "provider":"kiwoom","profile":"prod","account":"1234567890","order_id":"4567890",
            "submitted_quantity":10,"quantity":10,"price":100,"gross_amount":1000,"amount":1000,
            "remaining_quantity":0,"reconciliation_status":"filled"}]
    }))
    .unwrap();
    workspace.jobs.push(job);
    persistence::save_workspace_file(&root_path, &workspace).unwrap();

    // Live process: the cumulative stop fill is seen as cursor 3 → 5 and each
    // application is committed through the ordinary broker-stop save path.
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let mut job = reload(state.clone()).await;
    let mut row = job.stocks[0].clone();
    let mut revision = job.runtime.state_revision;
    ownership::ensure_job_ownership(&mut job, &root_path, WatchBotMoney::KRW);
    let mut chain = pending();
    chain.phase = Phase::Active;
    let cycle = context(&state, &costs);
    let first = OwnerAck {
        order_no: "7654321".into(),
        cumulative_cursor: 3,
        cumulative_amount: 300,
        cancelled_quantity: None,
        owner_accounting_revision: 10,
    };
    cycle
        .apply_accounting(&mut job, &mut row, &chain, &first, 7)
        .unwrap();
    assert_eq!(owned(&job), 7);
    cycle
        .save(&state.watch_bot, &mut job, &mut revision, &row)
        .await
        .unwrap();
    let durable_first =
        persistence::replay_workspace_after_publication_failure(&root_path, &identity).unwrap();
    assert_eq!(owned(&durable_first.jobs[0]), 7);

    let second = OwnerAck {
        order_no: "7654321".into(),
        cumulative_cursor: 5,
        cumulative_amount: 504,
        cancelled_quantity: None,
        owner_accounting_revision: 11,
    };
    cycle
        .apply_accounting(&mut job, &mut row, &chain, &second, 5)
        .unwrap();
    assert_eq!(owned(&job), 5);
    cycle
        .save(&state.watch_bot, &mut job, &mut revision, &row)
        .await
        .unwrap();
    drop(state);

    let durable =
        persistence::replay_workspace_after_publication_failure(&root_path, &identity).unwrap();
    assert_eq!(owned(&durable.jobs[0]), 5);
    let fills = ledger(&durable.jobs[0]);
    assert_eq!(fills.len(), 1);
    assert_eq!((fills[0].quantity, fills[0].gross_amount), (5, Some(504)));

    // Restart on the same root and replay the same fill facts through the
    // accounting path: it must be an exact-once no-op that is still durable.
    let restarted = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let mut recovered = reload(restarted.clone()).await;
    let mut recovered_row = recovered.stocks[0].clone();
    let mut recovered_revision = recovered.runtime.state_revision;
    let cycle = context(&restarted, &costs);
    assert_eq!(owned(&recovered), 5);
    cycle
        .apply_accounting(&mut recovered, &mut recovered_row, &chain, &second, 5)
        .unwrap();
    assert_eq!(owned(&recovered), 5);
    let replayed = ledger(&recovered);
    assert_eq!(replayed.len(), 1);
    assert_eq!((replayed[0].quantity, replayed[0].gross_amount), (5, Some(504)));
    cycle
        .save(
            &restarted.watch_bot,
            &mut recovered,
            &mut recovered_revision,
            &recovered_row,
        )
        .await
        .unwrap();

    // A regressed cursor is rejected on the restarted process and cannot move
    // ownership or the stop ledger.
    let stale = OwnerAck {
        cumulative_cursor: 3,
        cumulative_amount: 300,
        ..second.clone()
    };
    assert!(cycle
        .apply_accounting(&mut recovered, &mut recovered_row, &chain, &stale, 7)
        .is_err());
    assert_eq!(owned(&recovered), 5);
    let after_stale = ledger(&recovered);
    assert_eq!((after_stale.len(), after_stale[0].quantity), (1, 5));
    assert_eq!(after_stale[0].gross_amount, Some(504));

    let after_restart =
        persistence::replay_workspace_after_publication_failure(&root_path, &identity).unwrap();
    assert_eq!(owned(&after_restart.jobs[0]), 5);
    let durable_fills = ledger(&after_restart.jobs[0]);
    assert_eq!(durable_fills.len(), 1);
    assert_eq!(
        (durable_fills[0].quantity, durable_fills[0].gross_amount),
        (5, Some(504))
    );

    // Broker contract order numbers: the resting stop is 1234567 while the
    // executed child order is 7654321, exactly as the persisted ledger fill.
    let scope = cycle.gateway.scope("005930", &chain.trading_date);
    let input = json!({
        "operation_id": chain.cancel_operation_id, "operation": "stop_new", "version": 1,
        "expected_scope": scope, "observed_scope": scope, "read_ok": true, "complete": true,
        "candidates": 1, "identity": "order_number",
        "expected_order_no": "7654321", "order_no": "7654321",
        "state": "live", "ordered": "10", "filled": "7", "remaining": "3", "stop_verified": true,
    });
    let contract: Contract =
        serde_json::from_str(include_str!("../../../contracts/order-reconcile-v1.json")).unwrap();
    let decision = order_reconcile::decide(&contract, &serde_json::from_value(input.clone()).unwrap());
    assert_eq!(
        decision.status, "confirmed",
        "the reconcile fixture must be a confirmed broker observation"
    );
    *facts.lock().unwrap() = json!({
        "input": input, "decision": decision, "evidence_ref": "private:w8b", "revision": 40,
        "trading_date": chain.trading_date, "symbol": "005930", "order_no": "7654321",
        "original_order_no": "1234567", "child_order_no": "7654321",
        "organization_no": "00123", "venue": "KRX",
        "children_complete": true, "session_open": true, "filled_qty": 7,
        "cumulative_amount": 704,
    });

    // Step 1: on the restarted manager the resting-stop reconciliation must
    // walk the real reconcile → accounting → durable save path and apply the
    // new cumulative fill (5 → 7 shares) exactly once.
    let mut final_job = reload(restarted.clone()).await;
    let mut final_row = final_job.stocks[0].clone();
    let mut final_revision = final_job.runtime.state_revision;
    let reads = post_count("reconcile");
    cycle
        .reconcile_resting(
            &restarted.watch_bot,
            &mut final_job,
            &mut final_revision,
            &mut final_row,
        )
        .await
        .unwrap();
    assert_eq!(post_count("reconcile"), reads + 1);
    assert_eq!(owned(&final_job), 3);
    let filled = ledger(&final_job);
    assert_eq!(filled.len(), 1);
    assert_eq!((filled[0].quantity, filled[0].gross_amount), (7, Some(704)));
    for purpose in [
        "dependent_stop_cancel",
        "orphan_cancel",
        "stop_restore",
        "decision_input",
        "preflight",
    ] {
        assert_eq!(post_count(purpose), 0, "duplicate order path fired: {purpose}");
    }
    let durable_step1 =
        persistence::replay_workspace_after_publication_failure(&root_path, &identity).unwrap();
    assert_eq!(owned(&durable_step1.jobs[0]), 3);
    let durable_step1_fills = ledger(&durable_step1.jobs[0]);
    assert_eq!(durable_step1_fills.len(), 1);
    assert_eq!(
        (durable_step1_fills[0].quantity, durable_step1_fills[0].gross_amount),
        (7, Some(704))
    );
    drop(cycle);
    drop(restarted);

    // Step 2: after another restart the same confirmed cumulative fact must be
    // a byte-identical no-op and must not issue a duplicate order.
    let second_restart = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let mut replay_job = reload(second_restart.clone()).await;
    let mut replay_row = replay_job.stocks[0].clone();
    let mut replay_revision = replay_job.runtime.state_revision;
    let replay_cycle = context(&second_restart, &costs);
    assert_eq!(owned(&replay_job), 3);
    let before_noop =
        persistence::replay_workspace_after_publication_failure(&root_path, &identity).unwrap();
    let reads = post_count("reconcile");
    for _ in 0..2 {
        replay_cycle
            .reconcile_resting(
                &second_restart.watch_bot,
                &mut replay_job,
                &mut replay_revision,
                &mut replay_row,
            )
            .await
            .unwrap();
    }
    assert_eq!(post_count("reconcile"), reads + 2);
    for purpose in [
        "dependent_stop_cancel",
        "orphan_cancel",
        "stop_restore",
        "decision_input",
        "preflight",
    ] {
        assert_eq!(post_count(purpose), 0, "duplicate order path fired: {purpose}");
    }
    assert_eq!(owned(&replay_job), 3);
    let replay_fills = ledger(&replay_job);
    assert_eq!(replay_fills.len(), 1);
    assert_eq!(
        (replay_fills[0].quantity, replay_fills[0].gross_amount),
        (7, Some(704))
    );
    let after_noop =
        persistence::replay_workspace_after_publication_failure(&root_path, &identity).unwrap();
    assert_eq!(
        serde_json::to_value(&after_noop).unwrap(),
        serde_json::to_value(&before_noop).unwrap(),
        "a replayed cumulative fill must not rewrite durable workspace bytes"
    );

    // A regressed cumulative cursor is still rejected after restart and cannot
    // move ownership or the stop ledger.
    let backwards = OwnerAck {
        order_no: "7654321".into(),
        cumulative_cursor: 5,
        cumulative_amount: 504,
        cancelled_quantity: None,
        owner_accounting_revision: 50,
    };
    assert!(replay_cycle
        .apply_accounting(
            &mut replay_job,
            &mut replay_row,
            &chain,
            &backwards,
            3
        )
        .is_err());
    assert_eq!(owned(&replay_job), 3);
    let backwards_fills = ledger(&replay_job);
    assert_eq!((backwards_fills.len(), backwards_fills[0].quantity), (1, 7));
    assert_eq!(backwards_fills[0].gross_amount, Some(704));
    let durable_backwards =
        persistence::replay_workspace_after_publication_failure(&root_path, &identity).unwrap();
    assert_eq!(owned(&durable_backwards.jobs[0]), 3);
    let durable_backwards_fills = ledger(&durable_backwards.jobs[0]);
    assert_eq!(durable_backwards_fills.len(), 1);
    assert_eq!(
        (durable_backwards_fills[0].quantity, durable_backwards_fills[0].gross_amount),
        (7, Some(704))
    );

    server.abort();
}

#[tokio::test]
async fn real_evaluation_preserves_accepted_and_expired_sell_dispositions() {
    use super::super::super::order_candle_guard::{run_stop_evaluation_fixture, StopEvaluation};
    for case in [StopEvaluation::Accepted, StopEvaluation::AcceptedReattachUnknown, StopEvaluation::ExpiredAtDispatch] {
        run_stop_evaluation_fixture(case).await;
    }
}

#[test]
fn verified_restore_nosend_closes_the_attempt_and_keeps_protection_due() {
    let mut state = pending();
    state.phase = Phase::RestorePending;
    state.restore_attempt_id = Some("restore-1".into());
    let receipt = json!({"sent":false,"blocked":true,"code":"order_session_ended",
        "message":"fixture close","phase":"admission_rejected"});
    Cycle::record_restore_failure(&mut state, &receipt);
    assert_eq!(state.phase, Phase::RestoreDue);
    assert_eq!(state.restore_attempt_id.as_deref(), Some("restore-1"));
    assert_eq!(state.reason.as_deref(), Some("order_session_ended"));
}

#[test]
fn kiwoom_preflight_uses_the_query_stop_label() {
    let state = pending();
    let row = WatchBotStockRuntime {
        code: "005930".into(),
        broker_stop_order_no: Some(state.stop.order_no.clone()),
        ..Default::default()
    };
    for (label, expected) in [("스톱지정가", true), ("stop_limit", true), ("28", false), ("보통", false), ("00", false)]
    {
        let candidate: Preflight = serde_json::from_value(json!({"scope":"scope","trading_date":state.trading_date,
            "symbol":"005930","side":"SELL","order_type":label,"stop":state.stop,"evidence_ref":"fixture:ka10075",
            "possible_qty":10,"complete":true}))
        .unwrap();
        assert_eq!(candidate.proves("scope", &row, "kiwoom", "kr"), expected, "{label}");
    }
}

/// 토스 `conditionalOrderId`(영숫자·`-`·`_`)는 숫자 전용 필터에 탈락하지 않고,
/// 계약 밖 거래소(NXT)·잘못된 주문유형은 거부된다.
#[test]
fn toss_kr_preflight_keeps_alphanumeric_conditional_order_id() {
    let id = "gaZIG-dYMWil8AAXyPmlRg";
    let mut state = pending();
    state.stop.order_no = id.into();
    state.stop.organization_no = String::new();
    let row = WatchBotStockRuntime {
        code: "005930".into(),
        broker_stop_order_no: Some(id.into()),
        ..Default::default()
    };
    let build = |venue: &str, label: &str, order_no: &str| {
        let mut stop = state.stop.clone();
        stop.venue = venue.into();
        stop.order_no = order_no.into();
        serde_json::from_value::<Preflight>(json!({"scope":"scope","trading_date":state.trading_date,
            "symbol":"005930","side":"SELL","order_type":label,"stop":stop,"evidence_ref":"fixture:toss-conditional",
            "possible_qty":10,"complete":true})).unwrap()
    };
    for (venue, label, order_no, expected) in [
        ("KRX", "STOP", id, true),
        ("KRX", "SINGLE", id, true),
        ("KRX", "LIMIT", id, true),
        ("NXT", "STOP", id, false),
        ("SOR", "STOP", id, false),
        ("KRX", "OCO", id, false),
        ("KRX", "00", id, false),
        ("KRX", "STOP", "other-id", false),
    ] {
        assert_eq!(build(venue, label, order_no).proves("scope", &row, "toss", "kr"), expected, "{venue} {label} {order_no}");
    }
    // toss/kr 의 KRX 증명은 미국 계약(NAS/NYS/AMS)과 섞이지 않는다.
    assert!(!build("KRX", "STOP", id).proves("scope", &row, "toss", "us"));
}

/// toss/us(③-3): 확인 거래소(NAS/NYS/AMS)에 묶인 영숫자 conditionalOrderId 만 증명된다.
#[test]
fn toss_us_preflight_binds_confirmed_exchange_and_alphanumeric_id() {
    let id = "gaZIG-dYMWil8AAXyPmlRg";
    let mut state = pending();
    state.stop.organization_no = String::new();
    let row = WatchBotStockRuntime {
        code: "AAPL".into(),
        broker_stop_order_no: Some(id.into()),
        ..Default::default()
    };
    let build = |venue: &str, label: &str, order_no: &str| {
        let mut stop = state.stop.clone();
        stop.venue = venue.into();
        stop.order_no = order_no.into();
        serde_json::from_value::<Preflight>(json!({"scope":"scope","trading_date":state.trading_date,
            "symbol":"AAPL","side":"SELL","order_type":label,"stop":stop,"evidence_ref":"fixture:toss-conditional",
            "possible_qty":10,"complete":true})).unwrap()
    };
    for (venue, label, order_no, expected) in [
        ("NAS", "STOP", id, true),
        ("NYS", "SINGLE", id, true),
        ("AMS", "LIMIT", id, true),
        ("KRX", "STOP", id, false),
        ("", "STOP", id, false),
        ("NAS", "OCO", id, false),
        ("NAS", "STOP", "other-id", false),
    ] {
        assert_eq!(build(venue, label, order_no).proves("scope", &row, "toss", "us"), expected, "{venue} {label} {order_no}");
    }
}

#[tokio::test]
async fn one_symbol_preflight_failure_does_not_stop_other_symbols() {
    use super::super::super::order_candle_guard::{run_stop_evaluation_fixture, StopEvaluation};
    run_stop_evaluation_fixture(StopEvaluation::PreflightUnavailable).await;
}

#[test]
fn reattachment_requires_terminal_exit_and_a_confirmed_broker_holding() {
    let mut state = pending();
    state.phase = Phase::ExitPending;
    state.exit_attempt_id = Some("exit".into());
    let row = WatchBotStockRuntime { code: "005930".into(), ..Default::default() };
    let job_with_remaining = |quantity, mismatch| -> WatchBotPersistedJob {
        serde_json::from_value(json!({
            "config": {"id":"job","name":"fixture","strategy_name":"fixture","dry_run":false},
            "ownership": {"status":"ready","positions":{"005930":{
                "stock":{"code":"005930"}, "runtime":{"code":"005930"},
                "accounting":{"code":"005930","strategy_qty":quantity},
                "diagnostic":{"mismatch_status":mismatch}
            }}},
            "fills":[{"id":"exit","client_intent_id":"exit","cancel_operation_id":"cancel-1",
                "stock_code":"005930","timestamp":"2026-11-12T01:00:00Z","order_id":"7654321",
                "side":"SELL","quantity":3,"submitted_quantity":3,"reconciliation_status":"filled"}]
        })).unwrap()
    };
    let mut job = job_with_remaining(7, "clear");
    let order: super::super::super::GatewayOrderHistoryOrder = serde_json::from_value(json!({
        "order_no":"7654321","stock_code":"005930","order_type":"현금매도","order_date":"20261112",
        "order_qty":3,"filled_qty":3,"unfilled_qty":0,"status":"filled"
    })).unwrap();
    let holdings = |qty| HashMap::from([(row.code.clone(), GatewayHolding {
        stock_code: row.code.clone(), stock_name: String::new(), quantity: qty,
        available_quantity: None, avg_price: None, current_price: None, eval_amount: None,
    })]);
    let remaining = |job: &WatchBotPersistedJob, history: &[super::super::super::GatewayOrderHistoryOrder],
                     holdings: &HashMap<String, GatewayHolding>| {
        remaining_quantity(job, &row, &state, history, holdings, WatchBotMoney::KRW)
    };
    let history = std::slice::from_ref(&order);
    assert_eq!(remaining(&job, &[], &holdings(7)), Remaining::Unverified);
    assert_eq!(remaining(&job, history, &HashMap::new()), Remaining::Unverified);
    assert_eq!(remaining(&job, history, &holdings(6)), Remaining::Unverified);
    assert_eq!(remaining(&job, history, &holdings(10)), Remaining::Confirmed(7));
    for (phase, reason, expected) in [
        (Phase::Gap, "reattach_rejected", Some(7)),
        (Phase::Gap, "reattach_failed", Some(7)),
        (Phase::Gap, "reattach_session_unavailable", Some(7)),
        (Phase::Gap, "remaining_quantity_unverified", None),
        (Phase::Gap, "reattach_waiting_for_session", None),
        (Phase::Gap, "reattach_deferred", None),
        (Phase::Gap, "reattach_unconfirmed", None),
        (Phase::ExitPending, "awaiting_exit_settlement", None),
    ] {
        let mut gap = state.clone();
        gap.phase = phase;
        gap.reason = Some(reason.into());
        assert!(gap.blocks_new_intents());
        let protection = if expected.is_some() { "감시형 손절 유지" } else { "보호 없음 · 확인 대기" };
        let mut wire = serde_json::to_value(&gap).unwrap();
        assert_eq!(wire["protection_text"], protection, "{reason}");
        let reloaded: State = serde_json::from_value(wire.clone()).unwrap();
        assert_eq!(reloaded, gap, "{reason}");
        wire["protection_text"] = json!("저장된 문구는 무시");
        assert_eq!(serde_json::from_value::<State>(wire).unwrap(), gap, "{reason}");
        let mut projected = row.clone();
        projected.broker_stop_protection = Some(gap);
        assert_eq!(confirmed_soft_stop_quantity(&job, &projected, history, &holdings(7), WatchBotMoney::KRW), expected);
        let mut event_job = job.clone();
        event_reattach_gap(&mut event_job, &mut projected, reason);
        let message = &event_job.events.last().unwrap().message;
        assert_eq!(projected.last_order_message.as_ref(), Some(message));
        assert_eq!(message, &reattach_gap_message(reason), "{reason}");
        assert!(message.ends_with(&format!(" · {protection}")), "{reason}: {message}");
    }
    let wire = serde_json::to_value(&state).unwrap();
    assert!(wire.get("protection_text").is_none());
    assert_eq!(serde_json::from_value::<State>(wire).unwrap(), state);
    job.fills.push(WatchBotFill {
        id: "another-sell".into(), client_intent_id: Some("another-sell".into()),
        stock_code: row.code.clone(), side: "SELL".into(), submitted_quantity: Some(1),
        reconciliation_status: Some("submitted".into()), ..Default::default()
    });
    assert_eq!(remaining(&job, history, &holdings(7)), Remaining::Unverified);
    let _ = job.fills.pop();
    assert_eq!(remaining(&job_with_remaining(7, "confirmed"), history, &holdings(7)), Remaining::Unverified);
    assert_eq!(remaining(&job_with_remaining(0, "clear"), history, &HashMap::new()), Remaining::Confirmed(0));
}

#[tokio::test]
async fn reattachment_crash_recovery_requires_explicit_unclaimed_egress() {
    use super::super::super::{history::TEST_CANDLE_NOW, persistence, tests::MockLiveConsent};
    use axum::{extract::State as AxumState, routing::post, Json, Router};
    use std::sync::{Arc, Mutex};

    let _consent = MockLiveConsent::enable();
    let fixture = StopTestWorkspace::new();
    let observation = Arc::new(Mutex::new(Value::Null));
    let sends = Arc::new(Mutex::new(Vec::new()));
    let app = Router::new()
        .route("/internal/watch-bot/stop/reconcile", post({
            let observation = observation.clone();
            move || async move { Json(observation.lock().unwrap().clone()) }
        }))
        .route("/internal/watch-bot/stop/decision_input", post(
            |AxumState(sends): AxumState<Arc<Mutex<Vec<Value>>>>, Json(command): Json<Value>| async move {
                assert!(sends.lock().unwrap().is_empty(), "duplicate reattachment request");
                sends.lock().unwrap().push(command);
                Json(order_outcome::fixture_accepted("kiwoom", "kt10000", br#"{"return_code":0,"ord_no":"3456789"}"#))
            },
        ))
        .with_state(sends.clone());
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });

    let now: DateTime<Utc> = "2026-11-12T01:00:00Z".parse().unwrap();
    let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
    let costs = super::super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
    let contract: Contract = serde_json::from_str(include_str!("../../../contracts/order-reconcile-v1.json")).unwrap();
    let history = [serde_json::from_value(json!({
        "order_no":"7654321","stock_code":"005930","order_type":"현금매도","order_date":"20261112",
        "order_qty":3,"filled_qty":3,"unfilled_qty":0,"status":"filled"
    })).unwrap()];
    let holdings = HashMap::from([("005930".into(), GatewayHolding {
        stock_code: "005930".into(), stock_name: String::new(), quantity: 7,
        available_quantity: None, avg_price: None, current_price: None, eval_amount: None,
    })]);
    for (case, attempted, in_history, session_open, valid, allow_restore, expected_phase, expected_reason, send_count) in [
        ("before-send", Some(false), false, true, true, true, Phase::Active, None, 1),
        ("expired", Some(false), false, true, false, true, Phase::Gap, Some("reattach_failed"), 0),
        ("closed", Some(false), false, false, true, true, Phase::Gap, Some("reattach_session_unavailable"), 0),
        ("halted", Some(false), false, true, true, false, Phase::Gap, Some("reattach_failed"), 0),
        ("after-send-history", Some(true), true, true, true, true, Phase::Active, None, 0),
        ("after-send-unknown", Some(true), false, true, true, true, Phase::Gap, Some("reattach_unconfirmed"), 0),
        ("legacy-observation", None, false, true, true, true, Phase::Gap, Some("reattach_unconfirmed"), 0),
        ("legacy-deferred", None, false, true, true, false, Phase::Gap, Some("reattach_deferred"), 0),
    ] {
        let root = fixture.root.join(case);
        let mut saved = pending();
        saved.phase = Phase::Gap;
        saved.exit_attempt_id = Some("exit".into());
        saved.reason = Some("reattach_unconfirmed".into());
        let end = now.timestamp() + if valid { 60 } else { 0 };
        saved.reattach = Some(ReattachIntent {
            trading_date: saved.trading_date.clone(),
            created_at: now.to_rfc3339(),
            quantity: 7,
            input_valid_until_utc: end,
        });
        if expected_reason == Some("reattach_deferred") {
            saved.reason = Some("reattach_deferred".into());
            saved.reattach = None;
        }
        let root_str = root.to_str().unwrap();
        let mut workspace = empty_workspace("stop-fixture", "prod", kind);
        let saved_message = if case == "legacy-deferred" {
            "손절 미부착 · 재부착 실행 보류 · 보호 없음(확인 대기)"
        } else {
            "손절 미부착 · 재부착 접수 미확인 · 감시형 손절 유지"
        };
        let job: WatchBotPersistedJob = serde_json::from_value(json!({
            "config":{"id":"job","name":"job","strategy_name":"fixture","enabled":false,"dry_run":false,
                "execution_provider":"kiwoom","execution_profile":"prod","market_session":"J","signal_timeframe":"1m",
                "stocks":[{"code":"005930"}]},
            "stocks":[{"code":"005930","broker_stop_protection":saved,
                "last_order_message":saved_message}],
            "fills":[
                {"id":"owned","timestamp":"2026-11-12T00:01:00Z","stock_code":"005930","side":"BUY",
                    "provider":"kiwoom","profile":"prod","account":"1234567890","order_id":"4567890",
                    "submitted_quantity":10,"quantity":10,"price":100,"gross_amount":1000,"amount":1000,
                    "remaining_quantity":0,"reconciliation_status":"filled"},
                {"id":"exit","client_intent_id":"exit","cancel_operation_id":"cancel-1",
                    "timestamp":"2026-11-12T00:30:00Z","stock_code":"005930","side":"SELL",
                    "provider":"kiwoom","profile":"prod","account":"1234567890","order_id":"7654321",
                    "submitted_quantity":3,"quantity":3,"price":100,"gross_amount":300,"amount":300,
                    "remaining_quantity":0,"reconciliation_status":"filled"}
            ]
        })).unwrap();
        workspace.jobs.push(job);
        persistence::save_workspace_file(root_str, &workspace).unwrap();
        let checkpoint = persistence::workspace_file_path(root_str, "stop-fixture", "prod", kind);
        let stored: Value = serde_json::from_slice(&std::fs::read(checkpoint).unwrap()).unwrap();
        assert!(stored["jobs"][0]["stocks"][0]["broker_stop_protection"].get("protection_text").is_none(), "{case}");
        sends.lock().unwrap().clear();

        let scope = json!(["stop-fixture","job","kiwoom","prod","1234567890","005930","20261112"]).to_string();
        let order_no = if in_history { "3456789" } else { "" };
        let input = json!({
            "operation_id":"exit:reattach", "operation":"stop_new", "version":1,
            "expected_scope":scope, "observed_scope":scope, "read_ok":true, "complete":true,
            "candidates":u64::from(in_history), "identity":"order_number",
            "expected_order_no":order_no, "order_no":order_no,
            "state":"live", "ordered":"7", "filled":"0", "remaining":"7", "stop_verified":in_history,
        });
        let decision = order_reconcile::decide(&contract, &serde_json::from_value(input.clone()).unwrap());
        let mut facts = json!({
            "input":input, "decision":decision, "evidence_ref":"private:reattach", "revision":1,
            "trading_date":"20261112", "symbol":"005930", "order_no":order_no,
            "original_order_no":order_no, "organization_no":"", "venue":"KRX",
            "children_complete":true, "session_open":session_open, "receipt_operation_id":"exit:reattach", "receipt":null,
        });
        if let Some(attempted) = attempted {
            facts["attempted"] = attempted.into();
        }
        *observation.lock().unwrap() = facts;
        for _ in 0..2 {
            let engine = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
            engine.watch_bot.bootstrap(engine.clone()).await;
            let snapshot = engine.watch_bot.workspace_snapshot("stop-fixture", "prod", kind).await;
            let mut job = snapshot.jobs.into_iter().next().unwrap();
            let mut row = job.stocks[0].clone();
            let mut revision = job.runtime.state_revision;
            let cycle = Cycle {
                gateway: StopGateway {
                    state: &engine, user_id: "stop-fixture", mode: "prod", provider: "kiwoom",
                    profile: "prod", account: "1234567890", job_id: "job", market: "kr",
                },
                workspace_kind: kind,
                money: WatchBotMoney::KRW,
                costs: &costs,
            };
            assert_eq!(ownership::owned_quantity_for_symbol(&job, &row.code, WatchBotMoney::KRW), 7, "{case}");
            TEST_CANDLE_NOW
                .scope(now, cycle.recover(&engine.watch_bot, &mut job, &mut revision, &mut row, allow_restore))
                .await.unwrap();
            let state = row.broker_stop_protection.as_ref().unwrap();
            assert_eq!(state.phase, expected_phase, "{case}");
            assert_eq!(state.reason.as_deref(), expected_reason, "{case}");
            assert_eq!(sends.lock().unwrap().len(), send_count, "{case}");
            if state.phase == Phase::Active {
                assert_eq!(row.broker_stop_order_no.as_deref(), Some("3456789"), "{case}");
                assert!(state.reattach.is_none(), "{case}");
            } else {
                let soft = matches!(expected_reason, Some("reattach_failed" | "reattach_session_unavailable"));
                assert_eq!(
                    confirmed_soft_stop_quantity(&job, &row, &history, &holdings, WatchBotMoney::KRW),
                    soft.then_some(7), "{case}",
                );
                let suffix = if soft { " · 감시형 손절 유지" } else { " · 보호 없음 · 확인 대기" };
                assert!(row.last_order_message.as_deref().unwrap().ends_with(suffix), "{case}");
            }
        }
        if send_count == 1 {
            assert_eq!(sends.lock().unwrap()[0], json!({
                "endpoint":"decision_input", "operation_id":"exit:reattach", "scope":scope,
                "symbol":"005930", "trading_date":"20261112", "purpose":"decision_input", "side":"SELL",
                "order_type":"limit", "reattach_of":"exit", "input_valid_until_utc":end, "venue":"KRX",
                "quantity":7, "trigger_price":93, "limit_price":92,
            }));
        }
    }
    server.abort();
}

#[test]
fn kiwoom_us_stop_uses_the_us_contract_scope_and_usd_fixed_point() {
    let test_temp = crate::test_temp::TestTempDir::new("kiwoom-us-stop-scope");
    let engine = crate::series_fetch::tests::n7f_test_state(test_temp.path(), "http://127.0.0.1:1");
    let gateway = |market| StopGateway {
        state: &engine, user_id: "u", mode: "prod", provider: "kiwoom",
        profile: "prod", account: "1234567890", job_id: "job", market,
    };
    let kr: Value = serde_json::from_str(&gateway("kr").scope("005930", "20261006")).unwrap();
    assert_eq!(kr, json!(["u", "job", "kiwoom", "prod", "1234567890", "005930", "20261006"]));
    let us: Value = serde_json::from_str(&gateway("us").scope("AAPL", "20261006")).unwrap();
    assert_eq!(us, json!(["u", "job", "kiwoom", "prod", "1234567890", "AAPL", "20261006", "us"]));

    // USD 10_000 fixed point: $101.5 trigger/limit survive as exact integers.
    let ledger = WatchBotMoney::USD.to_ledger(101.5);
    assert_eq!(ledger, 1_015_000);
    let mut stop = pending().stop;
    stop.venue = "NAS".into();
    stop.trigger_price = ledger;
    stop.limit_price = ledger;
    let row = WatchBotStockRuntime {
        code: "AAPL".into(),
        broker_stop_order_no: Some(stop.order_no.clone()),
        ..Default::default()
    };
    for (label, venue, market, expected) in [
        ("STOP LIMIT", "NAS", "us", true),
        ("34", "NYS", "us", true),
        ("34", "KRX", "us", false),
        ("28", "NAS", "us", false),
        ("STOP LIMIT", "NAS", "kr", false),
    ] {
        let mut s = stop.clone();
        s.venue = venue.into();
        let candidate: Preflight = serde_json::from_value(json!({"scope":"scope","trading_date":"20261006",
            "symbol":"AAPL","side":"SELL","order_type":label,"stop":s,"evidence_ref":"fixture:ust21050",
            "possible_qty":10,"complete":true}))
        .unwrap();
        assert_eq!(candidate.proves("scope", &row, "kiwoom", market), expected, "{label} {venue} {market}");
    }
}

#[tokio::test]
async fn kiwoom_us_preflight_sends_confirmed_venue_and_blocks_unknown_exchange() {
    use axum::{routing::post, Json, Router};
    use std::sync::{Arc, Mutex};
    let _guard = crate::history_cache::lock_owner_tests();
    let test_temp = crate::test_temp::TestTempDir::new("kiwoom-us-preflight-venue");
    let key = test_temp.path().join("key");
    std::fs::write(&key, vec![b'k'; 64]).unwrap();
    struct RestoreKey(Option<std::ffi::OsString>);
    impl Drop for RestoreKey {
        fn drop(&mut self) {
            match self.0.take() {
                Some(v) => std::env::set_var("FILL_STREAM_SECRET_FILE", v),
                None => std::env::remove_var("FILL_STREAM_SECRET_FILE"),
            }
        }
    }
    let _restore = RestoreKey(std::env::var_os("FILL_STREAM_SECRET_FILE"));
    std::env::set_var("FILL_STREAM_SECRET_FILE", &key);

    let seen = Arc::new(Mutex::new(Vec::<Value>::new()));
    let sink = seen.clone();
    let app = Router::new().route("/internal/watch-bot/stop/preflight", post(move |Json(body): Json<Value>| {
        let sink = sink.clone();
        async move {
            sink.lock().unwrap().push(body);
            (axum::http::StatusCode::UNPROCESSABLE_ENTITY, Json(json!({"code":"stop_preflight_unverified"})))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });

    let engine = crate::series_fetch::tests::n7f_test_state(test_temp.path(), &base);
    let manager = WatchBotManager::default();
    let costs = super::super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
    let cycle = Cycle {
        gateway: StopGateway {
            state: &engine, user_id: "u", mode: "prod", provider: "kiwoom",
            profile: "prod", account: "1234567890", job_id: "job", market: "us",
        },
        workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        money: WatchBotMoney::USD,
        costs: &costs,
    };
    let at = chrono::DateTime::parse_from_rfc3339("2026-10-06T10:00:00-04:00")
        .unwrap()
        .with_timezone(&chrono::Utc);

    // Unconfirmed exchange fails closed with 0 HTTP requests.
    let mut bad_job: WatchBotPersistedJob = serde_json::from_value(json!({
        "config":{"id":"job","name":"job","strategy_name":"fixture","stocks":[{"code":"AAPL","exchange":""}]}
    })).unwrap();
    let mut row = WatchBotStockRuntime { code: "AAPL".into(), broker_stop_order_no: Some("000000283".into()), ..Default::default() };
    let mut rev = 1;
    let err = history::TEST_CANDLE_NOW
        .scope(at, cycle.cancel(&manager, &mut bad_job, &mut rev, &mut row, ("sig", at.timestamp() + 60), false))
        .await
        .unwrap_err();
    assert!(!err.is_empty());
    assert!(seen.lock().unwrap().is_empty(), "unknown US exchange must not send preflight");

    // Confirmed NASDAQ exchange sends venue="NAS" and 8-element US scope.
    let mut good_job: WatchBotPersistedJob = serde_json::from_value(json!({
        "config":{"id":"job","name":"job","strategy_name":"fixture","stocks":[{"code":"AAPL","exchange":"NASD"}]}
    })).unwrap();
    let _ = history::TEST_CANDLE_NOW
        .scope(at, cycle.cancel(&manager, &mut good_job, &mut rev, &mut row, ("sig", at.timestamp() + 60), false))
        .await;
    server.abort();
    let requests = seen.lock().unwrap();
    assert_eq!(requests.len(), 1);
    assert_eq!(requests[0]["venue"], "NAS");
    let scope: Value = serde_json::from_str(requests[0]["scope"].as_str().unwrap()).unwrap();
    assert_eq!(scope[7], "us");
}

// T18: only the explicitly linked execution child C is applied to the owned
// quantity, once. A repeated parent roll-up adds nothing and an order that
// belongs to someone else (U) is never touched or taken over by an ack.
#[tokio::test]
async fn t18_triggered_child_applies_once_and_foreign_order_is_untouched() {
    let fixture = StopTestWorkspace::new();
    let root_path = fixture.root.to_str().unwrap().to_string();
    let state = crate::series_fetch::tests::n7f_test_state(&fixture.root, "http://127.0.0.1:1");
    let costs = super::super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
    let cycle = Cycle {
        gateway: StopGateway {
            state: &state, user_id: "stop-fixture", mode: "prod", provider: "kiwoom",
            profile: "prod", account: "1234567890", job_id: "job", market: "kr",
        },
        workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        money: WatchBotMoney::KRW,
        costs: &costs,
    };
    let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
        "config":{"id":"job","name":"job","strategy_name":"fixture","enabled":false,"dry_run":false,
            "execution_provider":"kiwoom","execution_profile":"prod","market_session":"J","signal_timeframe":"1m",
            "stocks":[{"code":"005930"}]},
        "stocks":[{"code":"005930","broker_stop_order_no":"1234567"}],
        "fills":[
          {"id":"owned","timestamp":"2026-11-12T00:01:00Z","stock_code":"005930","side":"BUY",
           "provider":"kiwoom","profile":"prod","account":"1234567890","order_id":"4567890",
           "submitted_quantity":10,"quantity":10,"price":100,"gross_amount":1000,"amount":1000,
           "remaining_quantity":0,"reconciliation_status":"filled"},
          {"id":"foreign","timestamp":"2026-11-12T00:02:00Z","stock_code":"005930","side":"SELL",
           "provider":"kiwoom","profile":"prod","account":"1234567890","order_id":"5550001",
           "submitted_quantity":2,"quantity":0,"price":0,"remaining_quantity":2,
           "reconciliation_status":"submitted"}]
    })).unwrap();
    ownership::ensure_job_ownership(&mut job, &root_path, WatchBotMoney::KRW);
    let mut row = job.stocks[0].clone();
    let chain = pending();
    let owned = |job: &WatchBotPersistedJob| ownership::owned_quantity_for_symbol(job, "005930", WatchBotMoney::KRW);
    // position_qty_after is a derived projection; U's own order facts must not move.
    let facts = |job: &WatchBotPersistedJob| {
        let u = job.fills.iter().find(|f| f.id == "foreign").unwrap();
        (u.quantity, u.order_id.clone(), u.remaining_quantity, u.reconciliation_status.clone(), u.gross_amount)
    };
    let foreign_before = facts(&job);
    let child = OwnerAck {
        order_no: "7654321".into(), cumulative_cursor: 3, cumulative_amount: 300,
        cancelled_quantity: None, owner_accounting_revision: 10,
    };
    cycle.apply_accounting(&mut job, &mut row, &chain, &child, 7).unwrap();
    assert_eq!(owned(&job), 7);
    // The same parent roll-up reported again: no second deduction.
    cycle.apply_accounting(&mut job, &mut row, &chain, &child, 7).unwrap();
    assert_eq!(owned(&job), 7);
    assert_eq!(job.fills.iter().filter(|f| f.is_broker_stop_ledger).count(), 1);
    // An ack that names U's order number is refused; ownership and U stay.
    let hijack = OwnerAck { order_no: "5550001".into(), cumulative_cursor: 5, cumulative_amount: 500, ..child.clone() };
    assert!(cycle.apply_accounting(&mut job, &mut row, &chain, &hijack, 5).is_err());
    assert_eq!(owned(&job), 7);
    assert_eq!(foreign_before, facts(&job));
}

// B3: US broker-stop reconciliation (both reconcile_resting during Toss US
// daytime after 20:00 ET and resolve_unresolved_submission when ET is previous
// day relative to KST) MUST use stop_trading_date_yyyymmdd, never KST or et_date.
#[tokio::test]
async fn b3_us_stop_reconcile_uses_broker_stop_trading_date_across_daytime_and_kst_rollover() {
    use axum::{routing::post, Json, Router};
    use std::sync::{Arc, Mutex};
    let _guard = crate::history_cache::lock_owner_tests();
    let test_temp = crate::test_temp::TestTempDir::new("b3-us-stop-reconcile-date");
    let key = test_temp.path().join("key");
    std::fs::write(&key, vec![b'k'; 64]).unwrap();
    struct RestoreKey(Option<std::ffi::OsString>);
    impl Drop for RestoreKey {
        fn drop(&mut self) {
            match self.0.take() {
                Some(v) => std::env::set_var("FILL_STREAM_SECRET_FILE", v),
                None => std::env::remove_var("FILL_STREAM_SECRET_FILE"),
            }
        }
    }
    let _restore = RestoreKey(std::env::var_os("FILL_STREAM_SECRET_FILE"));
    std::env::set_var("FILL_STREAM_SECRET_FILE", &key);

    let seen = Arc::new(Mutex::new(Vec::<Value>::new()));
    let sink = seen.clone();
    let app = Router::new().route("/internal/watch-bot/stop/reconcile", post(move |Json(body): Json<Value>| {
        let sink = sink.clone();
        async move {
            sink.lock().unwrap().push(body);
            (axum::http::StatusCode::UNPROCESSABLE_ENTITY, Json(json!({"code":"stop_reconcile_unverified"})))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });

    let engine = crate::series_fetch::tests::n7f_test_state(test_temp.path(), &base);
    let manager = WatchBotManager::default();
    let costs = super::super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
    let cycle = Cycle {
        gateway: StopGateway {
            state: &engine, user_id: "u", mode: "prod", provider: "toss",
            profile: "prod", account: "TEST-ACCT", job_id: "job", market: "us",
        },
        workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        money: WatchBotMoney::USD,
        costs: &costs,
    };

    // (a) Toss US daytime at 2026-12-10 22:00 EST (ET date=20261210, trading_date=20261211).
    let mut job_resting: WatchBotPersistedJob = serde_json::from_value(json!({
        "config":{"id":"job","name":"job","strategy_name":"fixture","execution_provider":"toss","stocks":[{"code":"AAPL","exchange":"NAS"}]},
        "stocks":[{"code":"AAPL","broker_stop_order_no":"CO-1"}],
        "fills":[
          {"id":"stop-op-1","timestamp":"2026-12-10T22:00:00-05:00","stock_code":"AAPL","side":"SELL",
           "provider":"toss","profile":"prod","account":"TEST-ACCT","order_id":"CO-1",
           "parent_stop_order_id":"CO-1","is_broker_stop_ledger":true,
           "submitted_quantity":5,"quantity":0,"price":0,"remaining_quantity":5,
           "reconciliation_status":"submitted"}]
    })).unwrap();
    let mut row_resting = job_resting.stocks[0].clone();
    let mut rev = 1;
    let _ = cycle.reconcile_resting(&manager, &mut job_resting, &mut rev, &mut row_resting).await;

    // (b) US regular at 2026-12-10 11:00 EST = 2026-12-11 01:00 KST (trading_date=20261210, NOT KST 20261211).
    let mut job_unknown: WatchBotPersistedJob = serde_json::from_value(json!({
        "config":{"id":"job","name":"job","strategy_name":"fixture","execution_provider":"toss","stocks":[{"code":"AAPL","exchange":"NAS"}]},
        "stocks":[{"code":"AAPL"}],
        "fills":[
          {"id":"parent-buy","client_intent_id":"parent-buy","timestamp":"2026-12-10T11:00:00-05:00",
           "stock_code":"AAPL","side":"BUY","provider":"toss","profile":"prod","account":"TEST-ACCT",
           "order_id":"BUY-1","submitted_quantity":5,"quantity":5,"price":2100000,"gross_amount":10500000,"amount":10500000,
           "remaining_quantity":0,"reconciliation_status":"filled",
           "broker_stop_intent":{
             "id":"parent-buy:broker-stop","state":"submission_unknown","created_at":"2026-12-10T11:00:00-05:00",
             "venue":"NAS","quantity":5,"trigger_price":2000000,"limit_price":2000000
           }}]
    })).unwrap();
    let mut row_unknown = job_unknown.stocks[0].clone();
    let _ = cycle.resolve_unresolved_submission(&manager, &mut job_unknown, &mut rev, &mut row_unknown).await;

    server.abort();
    let reqs = seen.lock().unwrap();
    assert_eq!(reqs.len(), 2, "expected 2 reconcile requests: {reqs:?}");
    assert_eq!(reqs[0]["trading_date"], "20261211", "toss/us daytime 22:00 ET must query next US trading_date 20261211");
    assert_eq!(reqs[1]["trading_date"], "20261210", "US regular 11:00 ET (=KST next day 01:00) must query 20261210, not KST 20261211");
}

#[path = "w3_broker_stop_tests.rs"]
mod w3;
