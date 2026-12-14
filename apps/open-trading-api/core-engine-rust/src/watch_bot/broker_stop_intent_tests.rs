use super::*;
use serde_json::json;
use std::sync::{
    atomic::{AtomicUsize, Ordering},
    Arc,
};

struct TestRoot(std::path::PathBuf);
impl Drop for TestRoot {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}

async fn install(state: &EngineState, workspace: WatchBotWorkspaceFile) {
    state.watch_bot.inner.lock().await.workspaces.insert(
        workspace_key("stop-fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER),
        workspace,
    );
}
fn fixture_job() -> WatchBotPersistedJob {
    serde_json::from_value(json!({"config":{
        "id":"child","name":"child","strategy_name":"fixture","strategy_kind":"graph",
        "enabled":true,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
        "market_session":"J","signal_timeframe":"1d","allow_overnight":true,"stocks":[{"code":"005930"}],
        "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
            {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
            {"id":"buy","kind":"action","data":{"action":"buy"}}],"edges":[{"source":"trigger","target":"buy"}]}}}
    }})).unwrap()
}
fn read_job(root: &str) -> WatchBotPersistedJob {
    // Inspect an active writer without running startup migrations/checkpoints.
    let identity = empty_workspace("stop-fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    super::super::persistence::replay_workspace_after_publication_failure(root, &identity)
        .unwrap()
        .jobs
        .remove(0)
}

#[tokio::test]
async fn child_is_durable_before_send_unknown_survives_restart_and_never_reposts() {
    use axum::{
        http::{Method, StatusCode},
        response::IntoResponse,
        Json, Router,
    };
    let _consent = super::super::tests::MockLiveConsent::enable();
    let root = std::env::temp_dir().join(format!(
        "n30-child-{}-{}",
        std::process::id(),
        Utc::now().timestamp_nanos_opt().unwrap()
    ));
    std::fs::create_dir_all(&root).unwrap();
    let _cleanup = TestRoot(root.clone());
    let _gateway_input = super::super::gateway::GatewayInputFixture::for_root(&root);
    let at = super::super::gateway::GatewayInputFixture::at();
    let root_text = root.to_str().unwrap().to_string();
    let posts = Arc::new(AtomicUsize::new(0));
    let count = posts.clone();
    let persisted_root = root_text.clone();
    let app = Router::new().fallback(move |request: axum::extract::Request| {
        let count = count.clone();let persisted_root = persisted_root.clone();
        async move {
            if request.method() == Method::POST {
                assert_eq!(request.uri().path(), "/internal/watch-bot/order");
                // This assertion observes the real fsynced file before the fake
                // gateway may acknowledge (or lose) a broker submission.
                let job = read_job(&persisted_root);
                let parent = &job.fills[0];
                assert_eq!(parent.order_id.as_deref(), Some("7654321"));
                let child = parent.broker_stop_intent.as_ref().expect("durable child before send");
                assert_eq!(child.state, State::Pending);
                assert_eq!((child.quantity, child.trigger_price, child.limit_price), (5, 95, 95));
                let raw = axum::body::to_bytes(request.into_body(), 65536).await.unwrap();
                let envelope: serde_json::Value = serde_json::from_slice(&raw).unwrap();
                let wire = &envelope["order"];
                assert_eq!(wire["stock_code"], "005930");
                assert_eq!(wire["action"], "SELL");
                assert_eq!(wire["quantity"], child.quantity);
                assert_eq!(wire["price"], child.limit_price);
                assert_eq!(wire["stop_price"], child.trigger_price);
                assert!(super::super::reconcile::has_unresolved_live_order_intent(&job.fills));
                count.fetch_add(1, Ordering::SeqCst);
                return (StatusCode::UNPROCESSABLE_ENTITY, Json(json!({"sent":null}))).into_response();
            }
            assert_eq!(request.method(), Method::GET);
            let body = match request.uri().path() {
                "/api/markets/realtime/prices" => json!({"quotes":[{"code":"005930","price":100.0,"recv_ts":Utc::now().timestamp_millis()}]}),
                "/api/domestic-stock/account/holdings" => json!({"data":[]}),
                "/api/domestic-stock/account/balance" => json!({"data":{"deposit":10000,"settlement_deposit":10000,"total_eval":10000,"purchase_amount":0,"eval_amount":0}}),
                "/api/domestic-stock/order/pending" | "/api/domestic-stock/order/history" => json!({"data":{"orders":[]}}),
                _ => json!({}),
            };
            Json(body).into_response()
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = crate::series_fetch::tests::n7f_test_state(&root, &base);
    let mut workspace =
        empty_workspace("stop-fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.kill_switch = false;
    workspace.jobs.push(fixture_job());
    install(&state, workspace).await;
    let mut row = WatchBotStockRuntime {
        code: "005930".into(),
        ..Default::default()
    };
    let mut parent = new_live_order_intent(
        &row,
        Side::Buy,
        5,
        100.0,
        WatchBotMoney::KRW,
        "kiwoom",
        "prod",
        "",
        "BUY:child",
        "limit",
        Some("KRX"),
        None,
        0,
        None,
        Default::default(),
    ).unwrap()
    .fill;
    super::super::protect_ledger::reserve(&mut parent, WatchBotMoney::KRW);
    let parent_id = parent.client_intent_id.clone().unwrap();
    let revision = state
        .watch_bot
        .persist_live_order_intent(
            &root_text,
            "stop-fixture",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            "child",
            0,
            &parent,
            &row,
        )
        .await
        .unwrap();
    let revision = state
        .watch_bot
        .bind_persisted_live_order_intent(
            &root_text,
            "stop-fixture",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            "child",
            revision,
            &parent_id,
            "7654321",
            None,
            None,
            None,
            None,
        )
        .await
        .unwrap();
    let scope = Scope {
        data_root: &root_text,
        user_id: "stop-fixture",
        mode: "prod",
        workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        job_id: "child",
        parent_intent_id: &parent_id,
    };
    let send = async {
        let request_id = super::super::reconcile::new_attempt_id()?;
        let payload = super::super::history::TEST_CANDLE_NOW.scope(at, super::super::gateway::submit_gateway_live_order(
            &root_text,
            &state.http,
            &base,
            "stop-fixture",
            "prod",
            "005930",
            "fixture",
            "SELL",
            5,
            "kiwoom",
            "limit",
            95,
            Some("KRX"),
            95,
            None,
            None,
            super::super::gateway::GatewayOrderInput { request_id: &request_id, input_until: at.timestamp() + 1 },
        )).await?;
        Ok((
            super::super::order_outcome::accepted_order_id(&payload).unwrap(),
            String::new(),
        ))
    };
    let (revision, child, result) = state
        .watch_bot
        .submit_broker_stop_child(&scope, revision, &mut row, 5, (95, 95), "", send)
        .await
        .unwrap();
    assert!(result.is_err());
    assert_eq!(child.state, State::SubmissionUnknown);
    assert!(child.order_id.is_none());
    assert_eq!(posts.load(Ordering::SeqCst), 1);
    assert_eq!(
        row.last_order_status.as_deref(),
        Some("broker_stop_submission_unknown")
    );
    assert!(!row
        .last_order_message
        .as_deref()
        .unwrap()
        .contains("소프트스톱"));
    let persisted = read_job(&root_text);
    assert_eq!(persisted.fills[0].order_id.as_deref(), Some("7654321"));
    assert_eq!(
        persisted.fills[0].reconciliation_status.as_deref(),
        Some("submitted")
    );
    assert_eq!(
        persisted.fills[0]
            .broker_stop_intent
            .as_ref()
            .unwrap()
            .state,
        State::SubmissionUnknown
    );
    assert!(persisted.fills[0]
        .broker_stop_intent
        .as_ref()
        .unwrap()
        .response
        .as_ref()
        .unwrap()["order_response"]["evidence_ref"]
        .as_str()
        .is_some());
    assert!(super::super::reconcile::has_unresolved_live_order_intent(
        &persisted.fills
    ));
    // A repeated attempt, even from a caller holding an old revision, cannot
    // poll another sender future for this BUY's stop.
    let resent = Arc::new(AtomicUsize::new(0));
    let counter = resent.clone();
    assert!(state
        .watch_bot
        .submit_broker_stop_child(&scope, revision, &mut row, 5, (95, 95), "", async move {
            counter.fetch_add(1, Ordering::SeqCst);
            Ok(("1234567".into(), String::new()))
        })
        .await
        .is_err());
    assert_eq!(resent.load(Ordering::SeqCst), 0);
    let restarted = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let reloaded = super::super::persistence::load_all_workspaces(&root_text)
        .workspaces
        .remove(0);
    install(&restarted, reloaded).await;
    for _ in 0..2 {
        let error = restarted
            .watch_bot
            .evaluate_job_once(
                restarted.clone(),
                "stop-fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                "child",
            )
            .await
            .unwrap_err();
        assert_eq!(error, "미결 주문 확인 실패 · 중복 주문 방지로 실행 차단");
        assert_eq!(
            posts.load(Ordering::SeqCst),
            1,
            "no new SELL or stop after restart"
        );
        assert!(read_job(&root_text).fills[0]
            .broker_stop_intent
            .as_ref()
            .unwrap()
            .unresolved());
    }
    // Retention must not confuse a fully filled BUY with its unresolved SELL child.
    let mut filled = persisted.fills[0].clone();
    let mut job: WatchBotPersistedJob = serde_json::from_value(json!({"config":{
        "id":"retention", "name":"retention", "strategy_name":"fixture", "dry_run":false
    }}))
    .unwrap();
    filled.reconciliation_status = Some("filled".into());
    filled.remaining_quantity = Some(0);
    filled.quantity = 5;
    filled.buy_slot = None;
    job.fills = vec![
        WatchBotFill {
            reconciliation_status: Some("filled".into()),
            ..Default::default()
        };
        MAX_FILLS_PER_JOB + 1
    ];
    job.fills.push(filled);
    job.ownership.status = super::super::ownership::OWNERSHIP_READY.into();
    super::super::ownership::compact_fill_history(&mut job);
    assert_eq!(
        job.fills
            .iter()
            .filter(|f| f.broker_stop_intent.is_some())
            .count(),
        1
    );
    assert!(super::super::ownership::job_has_durable_ownership(&job));
    assert_eq!(
        super::super::ownership::protected_stock_codes(&job),
        vec!["005930"]
    );
    server.abort();
    std::fs::remove_dir_all(root).unwrap();
}

#[tokio::test]
async fn accepted_rejected_and_no_send_children_finish_without_changing_buy_identity() {
    let rejected = crate::order_response::classify(
        "kiwoom",
        "",
        "kt10001",
        200,
        br#"{"return_code":1}"#,
        true,
    )
    .error_json()
    .to_string();
    let denied =
        crate::n18_order_guard::error_json(&crate::n18_order_guard::input_denial(true)).to_string();
    for (response, expected) in [
        (Ok(("1234567".into(), "org".into())), State::Submitted),
        (Err(rejected), State::Rejected),
        (Err(denied), State::NotSent),
    ] {
        let root = std::env::temp_dir().join(format!(
            "n30-child-control-{}-{}",
            std::process::id(),
            Utc::now().timestamp_nanos_opt().unwrap()
        ));
        std::fs::create_dir_all(&root).unwrap();
        let _cleanup = TestRoot(root.clone());
        let text = root.to_str().unwrap();
        let state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
        let mut workspace =
            empty_workspace("stop-fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        workspace.jobs.push(fixture_job());
        install(&state, workspace).await;
        let mut row = WatchBotStockRuntime {
            code: "005930".into(),
            ..Default::default()
        };
        let parent = new_live_order_intent(
            &row,
            Side::Buy,
            5,
            100.0,
            WatchBotMoney::KRW,
            "kiwoom",
            "prod",
            "",
            "BUY:control",
            "limit",
            Some("KRX"),
            None,
            0,
            None,
            Default::default(),
        ).unwrap()
        .fill;
        let parent_id = parent.client_intent_id.clone().unwrap();
        let revision = state
            .watch_bot
            .persist_live_order_intent(
                text,
                "stop-fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                "child",
                0,
                &parent,
                &row,
            )
            .await
            .unwrap();
        let revision = state
            .watch_bot
            .bind_persisted_live_order_intent(
                text,
                "stop-fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                "child",
                revision,
                &parent_id,
                "7654321",
                None,
                None,
                None,
                None,
            )
            .await
            .unwrap();
        let scope = Scope {
            data_root: text,
            user_id: "stop-fixture",
            mode: "prod",
            workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            job_id: "child",
            parent_intent_id: &parent_id,
        };
        let (_, child, result) = state
            .watch_bot
            .submit_broker_stop_child(&scope, revision, &mut row, 5, (95, 95), "", async {
                assert_eq!(
                    read_job(text).fills[0]
                        .broker_stop_intent
                        .as_ref()
                        .unwrap()
                        .state,
                    State::Pending
                );
                response
            })
            .await
            .unwrap();
        assert_eq!(child.state, expected);
        assert_eq!(result.is_ok(), expected == State::Submitted);
        let persisted = read_job(text);
        let parent = persisted.fills.iter().find(|fill| fill.id == parent_id).unwrap();
        assert_eq!(parent.order_id.as_deref(), Some("7654321"));
        assert_eq!(parent.quantity, 0);
        let ledger = persisted.fills.iter().find(|fill| fill.is_broker_stop_ledger);
        if expected == State::Submitted {
            let ledger = ledger.unwrap();
            assert_eq!(ledger.side, "SELL");
            assert_eq!(ledger.quantity, 0);
            assert_eq!(ledger.submitted_quantity, Some(5));
            assert_eq!(ledger.parent_stop_order_id.as_deref(), Some("1234567"));
        } else {
            assert!(ledger.is_none());
        }
        // Failure/unconfirmed child outcomes enter the job-owned block history;
        // pending and accepted ones never do.
        let blocks = persisted
            .runtime
            .recent_blocks_by_symbol
            .get("005930")
            .cloned()
            .unwrap_or_default();
        match expected {
            State::Submitted => assert!(blocks.is_empty(), "{blocks:?}"),
            State::Rejected | State::NotSent | State::SubmissionUnknown => {
                assert_eq!(blocks.len(), 1, "{blocks:?}");
                assert_eq!(blocks[0].status, row.last_order_status.clone().unwrap());
                assert!(blocks[0].status.starts_with("broker_stop_"));
                assert_ne!(blocks[0].status, "broker_stop_submission_pending");
            }
            State::Pending => unreachable!(),
        }
        assert_eq!(parent.broker_stop_intent.as_ref().unwrap().state, expected);
        assert!(!super::super::reconcile::has_unresolved_live_order_intent(
            &persisted.fills
        ));
        assert_eq!(
            row.broker_stop_order_no.as_deref(),
            if expected == State::Submitted {
                Some("1234567")
            } else {
                None
            }
        );
        std::fs::remove_dir_all(root).unwrap();
    }
}

#[tokio::test]
async fn child_persistence_failure_never_polls_the_sender() {
    let root = std::env::temp_dir().join(format!(
        "n30-child-save-{}-{}",
        std::process::id(),
        Utc::now().timestamp_nanos_opt().unwrap()
    ));
    std::fs::create_dir_all(&root).unwrap();
    let _cleanup = TestRoot(root.clone());
    let text = root.to_str().unwrap();
    let state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
    let mut job = fixture_job();
    let mut row = WatchBotStockRuntime {
        code: "005930".into(),
        ..Default::default()
    };
    let mut parent = new_live_order_intent(
        &row,
        Side::Buy,
        5,
        100.0,
        WatchBotMoney::KRW,
        "kiwoom",
        "prod",
        "",
        "BUY:save",
        "limit",
        Some("KRX"),
        None,
        0,
        None,
        Default::default(),
    ).unwrap()
    .fill;
    parent.order_id = Some("7654321".into());
    parent.reconciliation_status = Some("submitted".into());
    let parent_id = parent.client_intent_id.clone().unwrap();
    job.fills.push(parent);
    let mut workspace =
        empty_workspace("stop-fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.jobs.push(job);
    install(&state, workspace).await;
    // A named isolated data root that is a file makes the real save fail.
    let blocked = root.join("not-a-directory");
    std::fs::write(&blocked, b"fixture").unwrap();
    let scope = Scope {
        data_root: blocked.to_str().unwrap(),
        user_id: "stop-fixture",
        mode: "prod",
        workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        job_id: "child",
        parent_intent_id: &parent_id,
    };
    let sends = Arc::new(AtomicUsize::new(0));
    let count = sends.clone();
    assert!(state
        .watch_bot
        .submit_broker_stop_child(&scope, 0, &mut row, 5, (95, 95), "", async move {
            count.fetch_add(1, Ordering::SeqCst);
            Ok(("1234567".into(), String::new()))
        })
        .await
        .is_err());
    assert_eq!(sends.load(Ordering::SeqCst), 0);
    std::fs::remove_dir_all(root).unwrap();
}

// T8: an unresolved initial stop submission is resolved from the gateway
// reconcile observation, never by a second stop send. A normal-limit
// acceptance is exposed as a type mismatch; a verified stop binds the number
// and adds one job-owned SELL ledger without a new send.
#[test]
fn t8_unresolved_stop_submission_mismatch_and_verified_binding() {
    use core_engine_rust::order_reconcile::{decide, Contract, Input};
    let contract: Contract = serde_json::from_str(include_str!(
        "../../../contracts/order-reconcile-v1.json"
    ))
    .unwrap();
    let parent_id = "parent-1";
    let operation = "parent-1:broker-stop";
    let scope = "fixture-scope";
    let make_job = || {
        let mut job = fixture_job();
        job.fills.push(WatchBotFill {
            id: parent_id.into(),
            timestamp: "2026-08-25T09:00:00+09:00".into(),
            stock_code: "005930".into(),
            side: "BUY".into(),
            provider: "kiwoom".into(),
            profile: "prod".into(),
            account: String::new(),
            client_intent_id: Some(parent_id.into()),
            order_id: Some("7654321".into()),
            submitted_quantity: Some(5),
            remaining_quantity: Some(0),
            reconciliation_status: Some("filled".into()),
            broker_stop_intent: Some(WatchBotBrokerStopIntent {
                id: operation.into(),
                created_at: "2026-08-25T09:00:01+09:00".into(),
                quantity: 5,
                trigger_price: 95,
                limit_price: 95,
                venue: "KRX".into(),
                state: State::SubmissionUnknown,
                order_id: None,
                broker_org_no: None,
                response: None,
            }),
            ..WatchBotFill::default()
        });
        job
    };
    let observation = |stop_verified: bool| {
        let mut input = Input {
            operation_id: operation.into(),
            version: 1,
            operation: "stop_new".into(),
            expected_scope: scope.into(),
            observed_scope: scope.into(),
            expected_order_no: "9001".into(),
            order_no: "9001".into(),
            original_order_no: "9001".into(),
            read_ok: true,
            complete: true,
            candidates: 1,
            identity: "order_number".into(),
            state: "live".into(),
            ordered: "5".into(),
            filled: "0".into(),
            remaining: "5".into(),
            stop_verified,
            ..Input::default()
        };
        let decision = decide(&contract, &input);
        input.stop_verified = stop_verified;
        super::super::model::broker_stop::Observation {
            input,
            decision,
            evidence_ref: "fixture-evidence".into(),
            revision: 1,
            trading_date: "20260825".into(),
            symbol: "005930".into(),
            order_no: "9001".into(),
            original_order_no: "9001".into(),
            organization_no: "org-1".into(),
            venue: "KRX".into(),
            kis_exchange: None,
            children_complete: true,
            child_order_no: None,
            child_remaining: None,
            filled_qty: Some(0),
            cancelled_qty: None,
            cumulative_amount: None,
            session_open: true,
            session_changed: false,
            resolved_attempt_id: None,
            resolved_reason: None,
            receipt_operation_id: Some(operation.into()),
            attempted: Some(true),
            receipt: None,
        }
    };
    let costs = super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0);
    let mut row = WatchBotStockRuntime {
        code: "005930".into(),
        ..Default::default()
    };

    // A broker-side normal limit order is not protection.
    let mut job = make_job();
    let mismatch = observation(false);
    assert_eq!(mismatch.decision.reason, "stop_type_unverified");
    assert!(WatchBotManager::apply_submission_observation(
        &mut job,
        &mut row,
        parent_id,
        operation,
        scope,
        &mismatch,
        WatchBotMoney::KRW,
        &costs,
    )
    .unwrap());
    assert_eq!(row.last_order_status.as_deref(), Some("broker_stop_type_mismatch"));
    assert_eq!(row.last_order_message.as_deref(), Some("보호 주문 유형 불일치 · 확인 필요"));
    assert!(job.fills[0].broker_stop_intent.as_ref().unwrap().unresolved());
    assert_eq!(job.fills.iter().filter(|fill| fill.is_broker_stop_ledger).count(), 0);
    assert!(!WatchBotManager::apply_submission_observation(
        &mut job, &mut row, parent_id, operation, scope, &mismatch, WatchBotMoney::KRW, &costs,
    )
    .unwrap());

    // A verified stop binds the number and registers one job-owned SELL
    // ledger row; no send happens here.
    let mut job = make_job();
    let mut row = WatchBotStockRuntime {
        code: "005930".into(),
        ..Default::default()
    };
    let verified = observation(true);
    assert_eq!(verified.decision.status, "confirmed");
    assert!(WatchBotManager::apply_submission_observation(
        &mut job,
        &mut row,
        parent_id,
        operation,
        scope,
        &verified,
        WatchBotMoney::KRW,
        &costs,
    )
    .unwrap());
    let child = job
        .fills
        .iter()
        .find(|fill| fill.client_intent_id.as_deref() == Some(parent_id))
        .unwrap()
        .broker_stop_intent
        .as_ref()
        .unwrap();
    assert_eq!(child.state, State::Submitted);
    assert_eq!(child.order_id.as_deref(), Some("9001"));
    let ledger = job
        .fills
        .iter()
        .find(|fill| fill.is_broker_stop_ledger)
        .expect("job-owned SELL ledger");
    assert_eq!(ledger.order_id.as_deref(), Some("9001"));
    assert_eq!(ledger.side, "SELL");
    assert_eq!(row.broker_stop_order_no.as_deref(), Some("9001"));
    assert!(!WatchBotManager::apply_submission_observation(
        &mut job, &mut row, parent_id, operation, scope, &verified, WatchBotMoney::KRW, &costs,
    )
    .unwrap());
    assert_eq!(job.fills.iter().filter(|fill| fill.is_broker_stop_ledger).count(), 1);
}
