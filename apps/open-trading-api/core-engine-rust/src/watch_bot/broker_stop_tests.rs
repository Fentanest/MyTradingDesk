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
    let proves = |candidate| serde_json::from_value::<Preflight>(candidate).unwrap().proves("scope", &row, "kis");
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
    let root = std::env::temp_dir().join(format!(
        "w8b-stop-{}-{}",
        std::process::id(),
        Utc::now().timestamp_nanos_opt().unwrap()
    ));
    struct Root(std::path::PathBuf);
    impl Drop for Root {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.0);
        }
    }
    let _cleanup = Root(root.clone());
    std::fs::create_dir_all(&root).unwrap();
    let key = root.join("fixture-key");
    std::fs::write(&key, [b'k'; 64]).unwrap();
    struct SecretEnv(Option<std::ffi::OsString>);
    impl Drop for SecretEnv {
        fn drop(&mut self) {
            if let Some(previous) = &self.0 {
                std::env::set_var("FILL_STREAM_SECRET_FILE", previous);
            } else {
                std::env::remove_var("FILL_STREAM_SECRET_FILE");
            }
        }
    }
    let _secret = SecretEnv(std::env::var_os("FILL_STREAM_SECRET_FILE"));
    std::env::set_var("FILL_STREAM_SECRET_FILE", key);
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
        assert_eq!(candidate.proves("scope", &row, "kiwoom"), expected, "{label}");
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
    for (reason, expected) in [
        ("reattach_unconfirmed", None),
        ("remaining_quantity_unverified", None),
        ("reattach_rejected", Some(7)),
    ] {
        let mut gap = state.clone();
        gap.phase = Phase::Gap;
        gap.reason = Some(reason.into());
        assert!(gap.blocks_new_intents());
        let mut projected = row.clone();
        projected.broker_stop_protection = Some(gap);
        assert_eq!(confirmed_soft_stop_quantity(&job, &projected, history, &holdings(7), WatchBotMoney::KRW), expected);
    }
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
