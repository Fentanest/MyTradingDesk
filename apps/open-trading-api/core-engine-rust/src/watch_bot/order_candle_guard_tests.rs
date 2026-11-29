use super::*;
use std::sync::{
    atomic::{AtomicUsize, Ordering},
    Arc,
};

fn instant(value: &str) -> DateTime<Utc> {
    value.parse().unwrap()
}
fn bar(value: &str) -> Candle {
    Candle::new(instant(value).timestamp(), 100.0, 101.0, 99.0, 100.0, 10.0)
}
fn root() -> std::path::PathBuf {
    let path = std::env::temp_dir().join(format!(
        "w8-a-{}-{}",
        std::process::id(),
        Utc::now().timestamp_nanos_opt().unwrap()
    ));
    let date = chrono::NaiveDate::from_ymd_opt(2026, 11, 12).unwrap();
    let mut entries = Vec::new();
    for date in [date.pred_opt().unwrap(), date] {
        for (market, venue) in [("kr", "krx"), ("us", "regular")] {
            entries.push(crate::candle_expectations::tests::ordinary(
                market, venue, date,
            ));
        }
    }
    crate::wts_calendar::write_fixture(&path, entries);
    let master = crate::us_master::catalog_path(path.to_str().unwrap());
    std::fs::create_dir_all(master.parent().unwrap()).unwrap();
    std::fs::write(master, serde_json::to_vec(&serde_json::json!({
        "synced_at":"2026-11-12T00:00:00Z", "sources":[], "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
        "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
            "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
            "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
            "exchcd":"82","eligible":true}]
    })).unwrap()).unwrap();
    path
}

#[tokio::test]
async fn final_submission_rechecks_the_independent_clock_and_never_polls_stale_send() {
    let root = root();
    let posts = Arc::new(AtomicUsize::new(0));
    let app = axum::Router::new().fallback({
        let posts = posts.clone();
        move || {
            let posts = posts.clone();
            async move {
                posts.fetch_add(1, Ordering::SeqCst);
                axum::Json(serde_json::json!({"fixture":true}))
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move {
        axum::serve(listener, app).await.unwrap();
    });
    let client = reqwest::Client::builder().no_proxy().build().unwrap();
    for (session, symbol, at, last) in [
        (
            "J",
            "005930",
            "2026-11-12T01:05:30Z",
            "2026-11-12T01:04:00Z",
        ),
        (
            "regular",
            "AAPL",
            "2026-11-12T15:05:30Z",
            "2026-11-12T15:04:00Z",
        ),
    ] {
        let inputs = Inputs::primary("1m", &[bar(last)], Ok(()));
        let before = posts.load(Ordering::SeqCst);
        super::super::history::TEST_CANDLE_NOW
            .scope(instant(at), async {
                inputs
                    .check(root.to_str().unwrap(), symbol, session, now())
                    .unwrap();
                send(root.to_str().unwrap(), symbol, session, &inputs, async {
                    client
                        .post(&url)
                        .send()
                        .await
                        .map_err(|e| e.to_string())
                        .map(|_| ())
                })
                .await
                .unwrap();
            })
            .await;
        assert_eq!(posts.load(Ordering::SeqCst), before + 1);
        // Same actual decision input, one minute later after persistence / another
        // broker response. No new timestamp or fresh quote may renew this input.
        let expired = instant(at) + chrono::Duration::minutes(1);
        super::super::history::TEST_CANDLE_NOW
            .scope(expired, async {
                let error = send(root.to_str().unwrap(), symbol, session, &inputs, async {
                    client
                        .post(&url)
                        .send()
                        .await
                        .map_err(|e| e.to_string())
                        .map(|_| ())
                })
                .await
                .unwrap_err();
                assert!(matches!(
                    super::super::order_outcome::error_outcome(&error),
                    super::super::order_outcome::Outcome::NotSent
                ));
                let wire: serde_json::Value = serde_json::from_str(&error).unwrap();
                assert_eq!(wire["code"], "order_input_expired");
                assert_eq!(wire["sent"], false);
            })
            .await;
        assert_eq!(
            posts.load(Ordering::SeqCst),
            before + 1,
            "expired BUY/SELL/exit/initial-stop share the same non-polled boundary"
        );
    }
    server.abort();
    std::fs::remove_dir_all(root).unwrap();
}

#[test]
fn missing_damaged_and_auxiliary_stale_inputs_cannot_be_authorized_by_a_current_primary() {
    let root = root();
    let at = instant("2026-11-12T01:05:30Z");
    let good = bar("2026-11-12T01:04:00Z");
    for input in [
        Inputs::default(),
        Inputs::primary("1m", &[], Ok(())),
        Inputs::primary(
            "1m",
            &[Candle {
                close: f64::NAN,
                ..good
            }],
            Ok(()),
        ),
        Inputs::primary("1m", &[good], Err("source unavailable".into())),
    ] {
        assert!(input
            .check(root.to_str().unwrap(), "005930", "J", at)
            .is_err());
    }
    let mut input = Inputs::primary("1m", &[bar("2026-11-12T01:05:00Z")], Ok(()));
    input.series.push(Input {
        target: "self".into(),
        timeframe: "3m".into(),
        observed_at_millis: None,
        candles: vec![bar("2026-11-12T01:00:00Z")],
    });
    assert!(input
        .check(
            root.to_str().unwrap(),
            "005930",
            "J",
            instant("2026-11-12T01:06:30Z")
        )
        .is_err());
    // The latest expected close, rather than the last supplied old D row, is
    // mandatory even for a fresh quote / time exit using a daily strategy.
    let old = Candle::new(
        instant("2026-11-10T00:00:00Z").timestamp(),
        100.0,
        101.0,
        99.0,
        100.0,
        10.0,
    );
    assert!(Inputs::primary("1d", &[old], Ok(()))
        .check(root.to_str().unwrap(), "005930", "J", at)
        .is_err());
    let mut forming = Inputs::primary("1m", &[good, bar("2026-11-12T01:05:00Z")], Ok(()));
    assert!(forming
        .check(root.to_str().unwrap(), "005930", "J", at)
        .is_err());
    forming.observe_primary(at.timestamp_millis());
    assert!(forming
        .check(root.to_str().unwrap(), "005930", "J", at)
        .is_ok());
    assert!(forming
        .check(
            root.to_str().unwrap(),
            "005930",
            "J",
            at + chrono::Duration::seconds(11)
        )
        .is_err());
    forming.series[0].candles.last_mut().unwrap().volume = 0.0;
    assert!(forming
        .check(root.to_str().unwrap(), "005930", "J", at)
        .unwrap_err()
        .contains("형성 중 봉에 오늘 체결 없음"));
    std::fs::remove_dir_all(root).unwrap();
}

#[tokio::test]
async fn stale_candles_preserve_stop_approval_and_create_no_intent_in_actual_evaluation() {
    for case in [StopEvaluation::Stale, StopEvaluation::Accepted] {
        run_stop_evaluation_fixture(case).await;
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(in crate::watch_bot) enum StopEvaluation {
    Stale,
    Accepted,
    ExpiredAtDispatch,
    PreflightUnavailable,
}

pub(in crate::watch_bot) async fn run_stop_evaluation_fixture(case: StopEvaluation) {
    use super::super::model::broker_stop::Phase;
    use super::super::*;
    use axum::{http::Method, Json, Router};
    use serde_json::{json, Value};
    use std::sync::atomic::Ordering;
    let _consent = tests::MockLiveConsent::enable();
    struct RestoreEnvironment(&'static str, Option<std::ffi::OsString>);
    impl RestoreEnvironment {
        fn set(name: &'static str, value: impl AsRef<std::ffi::OsStr>) -> Self {
            let previous = std::env::var_os(name);
            std::env::set_var(name, value);
            Self(name, previous)
        }
    }
    impl Drop for RestoreEnvironment {
        fn drop(&mut self) {
            match &self.1 {
                Some(value) => std::env::set_var(self.0, value),
                None => std::env::remove_var(self.0),
            }
        }
    }
    // MockLiveConsent owns the environment fixture lock.
    let _account = RestoreEnvironment::set("KIWOOM_PROD_ACCOUNT", "10000000");
    let fresh = case != StopEvaluation::Stale;
    let isolated = case == StopEvaluation::PreflightUnavailable;
    let root = root();
    struct TestRoot(std::path::PathBuf);
    impl Drop for TestRoot {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.0);
        }
    }
    let _root = TestRoot(root.clone());
    let key = root.join("fixture-key");
    std::fs::write(&key, [b'k'; 64]).unwrap();
    let _key = RestoreEnvironment::set("FILL_STREAM_SECRET_FILE", key);

    let cancel_ack =
        crate::order_response::classify("kiwoom", "", "kt10003", 200, br#"{"return_code":0,"ord_no":"1234567"}"#, true);
    assert_eq!(cancel_ack.outcome, crate::order_response::ACCEPTED);
    let order_ack =
        crate::order_response::classify("kiwoom", "", "kt10001", 200, br#"{"return_code":0,"ord_no":"7654321"}"#, true);
    assert_eq!(order_ack.outcome, crate::order_response::ACCEPTED);
    {
        let cancels = Arc::new(AtomicUsize::new(0));
        let orders = Arc::new(AtomicUsize::new(0));
        let restores = Arc::new(AtomicUsize::new(0));
        let history_reads = Arc::new(AtomicUsize::new(0));
        let other_history_reads = Arc::new(AtomicUsize::new(0));
        let app = Router::new().fallback({
            let cancels = cancels.clone(); let orders = orders.clone(); let restores = restores.clone(); let history_reads = history_reads.clone();
            let other_history_reads = other_history_reads.clone();
            let cancel_ack = cancel_ack.clone(); let order_ack = order_ack.clone();
            move |request: axum::extract::Request| {
                let cancels = cancels.clone(); let orders = orders.clone(); let restores = restores.clone(); let history_reads = history_reads.clone();
            let other_history_reads = other_history_reads.clone();
                let cancel_ack = cancel_ack.clone(); let order_ack = order_ack.clone();
                async move {
                    let value = if request.method() == Method::POST {
                        let (parts, body) = request.into_parts();
                        let bytes = axum::body::to_bytes(body, 65536).await.unwrap();
                        let signature = parts.headers["X-Order-Input-Signature"].to_str().unwrap();
                        assert!(crate::order_execution_window::verify_gateway_order_input(&bytes, signature).unwrap());
                        let request: Value = serde_json::from_slice(&bytes).unwrap();
                        match parts.uri.path() {
                            "/internal/watch-bot/stop/preflight" if isolated => json!({"read_ok":false}),
                        "/internal/watch-bot/stop/preflight" => json!({
                                "scope":request["scope"], "trading_date":request["trading_date"],
                                "symbol":request["symbol"],"side":"SELL","order_type":"스톱지정가",
                                "evidence_ref":"fixture:ka10075", "complete":true, "possible_qty":2,
                                "stop":{"order_no":"1234567","organization_no":"","venue":"KRX",
                                    "ordered":2,"trigger_price":95,"limit_price":94}
                            }),
                            "/internal/watch-bot/stop/register" => json!({
                                "registered":true,"scope":request["scope"],"operation_id":request["operation_id"]
                            }),
                            "/internal/watch-bot/stop/receipt" => {
                                assert_eq!(request["receipt"]["code"], "order_input_expired");
                                assert_eq!(request["receipt"]["sent"], false);
                                json!({"scope": request["scope"], "operation_id": request["operation_id"]})
                            }
                            "/internal/watch-bot/stop/dependent_stop_cancel" => {
                                cancels.fetch_add(1, Ordering::SeqCst);
                                json!({"kiwoom":{"_order_response":cancel_ack}})
                            }
                            "/internal/watch-bot/stop/reconcile" => {
                                // These fields originate in kt00007 and the exact kt10003
                                // cancellation receipt. The history row has no cancel qty.
                                let history = json!({"ord_no":"1234567","ord_qty":"2","cntr_qty":"0",
                                    "ord_remnq":"0","trde_tp":"스톱지정가","mdfy_cncl":"취소확인"});
                                let ack = json!({"ord_no":"2345678","base_orig_ord_no":"1234567","cncl_qty":"000000000002"});
                                assert_eq!(ack["base_orig_ord_no"], history["ord_no"]);
                                json!({
                                    "input":{"version":1,"operation_id":request["operation_id"],"operation":"stop_cancel",
                                        "expected_scope":request["scope"],"observed_scope":request["scope"],
                                        "expected_order_no":history["ord_no"],"order_no":history["ord_no"],"read_ok":true,
                                        "complete":true,"candidates":1,"identity":"order_number","state":"cancelled",
                                        "ordered":history["ord_qty"],"filled":history["cntr_qty"],"remaining":history["ord_remnq"],
                                        "cancelled":ack["cncl_qty"],"cancel_confirmed":true},
                                    "decision":{"status":"confirmed","reason":"broker_terminal","order_state":"cancelled",
                                        "ledger_effect":"apply_cancel_with_fills"},
                                    "evidence_ref":"fixture:kt00007+kt10003","revision":17,"trading_date":request["trading_date"],
                                    "symbol":request["symbol"],"order_no":history["ord_no"],"original_order_no":ack["base_orig_ord_no"],
                                    "organization_no":"","venue":"KRX","children_complete":true,"session_open":true,
                                    "filled_qty":0,"cancelled_qty":ack["cncl_qty"].as_str().unwrap().parse::<u64>().unwrap()
                                })
                            }
                            "/internal/watch-bot/stop/decision_input" if case == StopEvaluation::ExpiredAtDispatch => {
                                json!({"sent":false,"blocked":true,"code":"order_input_expired","message":"fixture admission expiry",
                                    "status":"error","phase":"admission_rejected"})
                            }
                            "/internal/watch-bot/stop/decision_input" => {
                                orders.fetch_add(1, Ordering::SeqCst);
                                json!({"kiwoom":{"_order_response":order_ack}})
                            }
                            "/internal/watch-bot/stop/stop_restore" => {
                                restores.fetch_add(1, Ordering::SeqCst);
                                assert_eq!((request["quantity"].as_u64(), request["trigger_price"].as_u64(),
                                    request["limit_price"].as_u64()), (Some(2),Some(95),Some(94)));
                                json!({"kiwoom":{"_order_response":order_ack}})
                            }
                            path => panic!("unexpected fixture POST {path}"),
                        }
                    } else {
                        assert_eq!(request.method(), Method::GET);
                        match request.uri().path() {
                            "/api/markets/realtime/prices" => json!({"quotes":[{"code":"005930","price":90.0,"recv_ts":Utc::now().timestamp_millis()}]}),
                            "/api/domestic-stock/account/holdings" => json!({"data":[{"stock_code":"005930","quantity":2,"avg_price":100,"current_price":90,"eval_amount":180}]}),
                            "/api/domestic-stock/account/balance" => json!({"data":{"deposit":1000,"settlement_deposit":1000,"total_eval":1180,"purchase_amount":200,"eval_amount":180}}),
                            "/api/domestic-stock/order/pending" | "/api/domestic-stock/order/history" => json!({"data":{"orders":[]}}),
                            "/internal/candle-ingestion/history-cache/005930" | "/internal/candle-ingestion/history-cache/000660" => {
                                let reads = if request.uri().path().ends_with("000660") { &other_history_reads } else { &history_reads };
                                reads.fetch_add(1, Ordering::SeqCst);
                                let query = reqwest::Url::parse(&format!("http://fixture{}", request.uri())).unwrap();
                                let from = query.query_pairs().find(|(k, _)| k == "from").unwrap().1.into_owned();
                                let to = query.query_pairs().find(|(k, _)| k == "to").unwrap().1.into_owned();
                                let cutoff = if fresh { "20261111" } else { "20261110" };
                                let latest = to.as_str().min(cutoff);
                                let row = |date: &str| json!({
                                    "stck_bsop_date":date, "stck_oprc":"100", "stck_hgpr":"101",
                                    "stck_lwpr":"99", "stck_clpr":"100", "acml_vol":"10"
                                });
                                // Honor the existing backward page cursor. Only the
                                // newest day differs between stale and fresh controls.
                                json!({"rt_cd":"0","output2": if latest >= from.as_str() {
                                    vec![row(latest), row(&from)]
                                } else { vec![] }})
                            }
                            _ => json!({}),
                        }
                    };
                    Json(value)
                }
            }
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move {
            axum::serve(listener, app).await.unwrap();
        });
        let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
        let manager = &state.watch_bot;
        let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
            "config":{"id":"precheck","name":"fixture","strategy_name":"fixture","strategy_kind":"graph",
                "enabled":case != StopEvaluation::ExpiredAtDispatch,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
                "market_session":"J","signal_timeframe":"1d","allow_overnight":true,"approval_policy_version":1,
                "protective_stop_price":95.0,"auto_sell":true,"stocks":[{"code":"005930"}],
                "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                    {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                    {"id":"buy","kind":"action","data":{"action":"buy"}}],
                    "edges":[{"source":"trigger","target":"buy"}]}}}},
            "stocks":[{"code":"005930","broker_stop_order_no":"1234567"}],
            "fills":[{"id":"owned","timestamp":now_rfc3339(),"stock_code":"005930","side":"BUY","provider":"kiwoom",
                "profile":"prod","account":"10000000","client_intent_id":"owned","order_id":"1111111","submitted_quantity":2,
                "quantity":2,"price":100,"gross_amount":200,"net_amount":200,"remaining_quantity":0,"reconciliation_status":"filled"}]
        })).unwrap();
        if isolated {
            job.config.stocks.push(WatchBotStock { code: "000660".into(), ..Default::default() });
            job.stocks.push(WatchBotStockRuntime { code: "000660".into(), ..Default::default() });
        }
        ownership::ensure_job_ownership(&mut job, root.to_str().unwrap(), WatchBotMoney::KRW);
        job.ownership.positions.get_mut("005930").unwrap().runtime.broker_stop_order_no = Some("1234567".into());
        job.stocks[0].broker_stop_order_no = Some("1234567".into());
        assert!(ownership::execution_scope_block_reason(&job, "KRW", "kiwoom", "prod", "10000000").is_none());
        // Quote-only protection emits HOLD:0 before its SELL override. Use the
        // ordinary saved approval; a blocked cycle must not consume or replace it.
        assert!(matches!(
            approval::gate_candidate(&mut job.approval_candidates, "HOLD:0", "005930", "SELL", 2),
            approval::ApprovalGate::Awaiting
        ));
        let approval_id = job.approval_candidates[0].id.clone();
        approval::decide_candidate(&mut job.approval_candidates, &approval_id, "approve", Some(2), None).unwrap();
        let approved = job.approval_candidates.clone();
        let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        workspace.kill_switch = false;
        workspace.jobs.push(job);
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER), workspace);
        let identity = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let observed = Arc::new(AtomicUsize::new(0));
        let inspect = {
            let observed = observed.clone();
            let root = root.clone();
            let identity = identity.clone();
            move || {
                let recovered =
                    persistence::replay_workspace_after_publication_failure(root.to_str().unwrap(), &identity).unwrap();
                let protection = recovered.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap();
                match case {
                    StopEvaluation::Accepted => assert_eq!(protection.phase, Phase::Terminal),
                    StopEvaluation::ExpiredAtDispatch => {
                        assert_eq!(protection.phase, Phase::ExitPending);
                        assert!(
                            protection.exit_nosend_revision.is_some(),
                            "NoSend disappeared from the egress snapshot"
                        );
                    }
                    StopEvaluation::Stale | StopEvaluation::PreflightUnavailable => {
                        panic!("blocked input reached the order snapshot");
                    }
                }
                observed.fetch_add(1, Ordering::SeqCst);
            }
        };
        let evaluate = || {
            manager.evaluate_job_once(state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "precheck")
        };
        let at = instant("2026-11-12T01:05:30Z");
        super::super::history::TEST_CANDLE_NOW
            .scope(at, super::super::evaluation::TEST_STOP_EGRESS_SAVED.scope(Box::new(inspect), evaluate()))
            .await
            .unwrap();
        assert_eq!(observed.load(Ordering::SeqCst), usize::from(fresh && !isolated));
        let snapshot = manager.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await;
        let job = &snapshot.jobs[0];
        let durable = super::super::persistence::replay_workspace_after_publication_failure(
            root.to_str().unwrap(),
            &empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER),
        )
        .unwrap();
        assert_eq!(serde_json::to_value(&durable.jobs[0].fills).unwrap(), serde_json::to_value(&job.fills).unwrap());
        assert_eq!(
            serde_json::to_value(&durable.jobs[0].approval_candidates).unwrap(),
            serde_json::to_value(&job.approval_candidates).unwrap()
        );
        println!(
            "W8A_PRECHECK fresh={fresh} cancels={} submits={} new_intents={} approval={} stop={:?}",
            cancels.load(Ordering::SeqCst),
            orders.load(Ordering::SeqCst),
            job.fills.len() - 1,
            job.approval_candidates[0].status,
            job.stocks[0].broker_stop_order_no
        );

        assert!(history_reads.load(Ordering::SeqCst) > 0, "must reach actual candle acquisition: {:?}", job.events);
        if isolated {
            let blocked = job.stocks.iter().find(|row| row.code == "005930").unwrap();
            assert_eq!(blocked.last_order_status.as_deref(), Some("broker_stop_reconciliation_blocked"));
            assert_eq!(blocked.broker_stop_order_no.as_deref(), Some("1234567"));
            assert_eq!(cancels.load(Ordering::SeqCst), 0);
            assert_eq!(orders.load(Ordering::SeqCst), 0);
            assert!(other_history_reads.load(Ordering::SeqCst) > 0, "another symbol must reach evaluation");
        } else if fresh {
            assert_eq!(cancels.load(Ordering::SeqCst), 1, "fresh control must reach cancellation: {:?}", job.events);
            assert_eq!(orders.load(Ordering::SeqCst), usize::from(case == StopEvaluation::Accepted));
            assert_eq!(job.fills.iter().filter(|f| f.side == "SELL" && !f.is_broker_stop_ledger).count(), 1);
            assert_eq!(job.approval_candidates[0].status,
                if case == StopEvaluation::Accepted { "consumed" } else { "approved" });
            assert_eq!(job.stocks[0].broker_stop_order_no, None);
            let protection = durable.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap();
            if case == StopEvaluation::ExpiredAtDispatch {
                assert!(protection.exit_nosend_revision.is_some());
                assert_eq!(restores.load(Ordering::SeqCst), 0);
                let restarted = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
                restarted.watch_bot.bootstrap(restarted.clone()).await;
                super::super::history::TEST_CANDLE_NOW.scope(at, restarted.watch_bot.evaluate_job_once(
                    restarted.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "precheck",
                )).await.unwrap();
                assert_eq!(restores.load(Ordering::SeqCst), 1);
                assert_eq!(orders.load(Ordering::SeqCst), 0);
            } else {
                assert_eq!(protection.phase, Phase::Terminal);
            }
        } else {
            assert_eq!(
                cancels.load(Ordering::SeqCst),
                0,
                "stale candles must preserve broker stop before any cancellation"
            );
            assert_eq!(orders.load(Ordering::SeqCst), 0);
            assert_eq!(job.fills.len(), 1, "only the pre-existing filled BUY; new intents=0");
            assert_eq!(job.fills[0].client_intent_id.as_deref(), Some("owned"));
            assert_eq!(job.stocks[0].broker_stop_order_no.as_deref(), Some("1234567"));
            assert_eq!(job.stocks[0].last_order_status.as_deref(), Some("stale_candles"));
            assert_eq!(
                serde_json::to_value(&job.approval_candidates).unwrap(),
                serde_json::to_value(&approved).unwrap()
            );
        }
        server.abort();
    }
}

#[test]
fn valid_until_uses_the_earliest_settlement_or_forming_receipt() {
    let root = root();
    let at = instant("2026-11-12T01:04:30Z");
    let mut inputs = Inputs::primary("3m", &[bar("2026-11-12T01:00:00Z")], Ok(()));
    let expires = |inputs: &Inputs| inputs.valid_until(root.to_str().unwrap(), "005930", "J", at).unwrap();
    let primary = expires(&inputs);
    inputs.series.push(Input {
        target: "self".into(),
        timeframe: "1m".into(),
        candles: vec![bar("2026-11-12T01:03:00Z")],
        observed_at_millis: None,
    });
    let auxiliary = expires(&inputs);
    assert_eq!(primary, instant("2026-11-12T01:06:00Z").timestamp());
    assert_eq!(auxiliary, instant("2026-11-12T01:05:00Z").timestamp());
    inputs.series[1].candles.push(bar("2026-11-12T01:04:00Z"));
    inputs.series[1].observed_at_millis = Some(at.timestamp_millis() - 1_000);
    assert_eq!(expires(&inputs), at.timestamp() + 9);
    std::fs::remove_dir_all(root).unwrap();
}

#[tokio::test]
async fn approval_and_slot_persistence_on_nosend_vs_unknown() {
    use super::super::model::WatchBotBuySlotState;
    use super::super::*;
    use std::sync::atomic::Ordering;
    use axum::{http::Method, Json, Router};
    use serde_json::json;

    let _consent = super::super::tests::MockLiveConsent::enable();
    struct RestoreAccount(Option<std::ffi::OsString>);
    impl Drop for RestoreAccount {
        fn drop(&mut self) {
            if let Some(value) = self.0.take() {
                std::env::set_var("KIWOOM_PROD_ACCOUNT", value);
            } else {
                std::env::remove_var("KIWOOM_PROD_ACCOUNT");
            }
        }
    }
    let _account = RestoreAccount(std::env::var_os("KIWOOM_PROD_ACCOUNT"));
    const ACCOUNT: &str = "10000000";
    std::env::set_var("KIWOOM_PROD_ACCOUNT", ACCOUNT);

    // Reuse the actual evaluation's normal account read replies after reload.
    let posts = Arc::new(AtomicUsize::new(0));
    let app = Router::new().fallback({
        let posts = posts.clone();
        move |req: axum::extract::Request| {
            let posts = posts.clone();
            async move {
                if req.method() == Method::POST {
                    posts.fetch_add(1, Ordering::SeqCst);
                }
                Json(match req.uri().path() {
                    "/api/markets/realtime/prices" => json!({"quotes":[{"code":"005930",
                        "price":100,"recv_ts":Utc::now().timestamp_millis()}]}),
                    "/api/domestic-stock/account/holdings" => json!({"data":[]}),
                    "/api/domestic-stock/account/balance" => json!({"data":{"deposit":10000,
                        "settlement_deposit":10000,"total_eval":10000,"purchase_amount":0,"eval_amount":0}}),
                    "/api/domestic-stock/order/pending" | "/api/domestic-stock/order/history" =>
                        json!({"data":{"orders":[]}}),
                    _ => json!({}),
                })
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });

    let rejected = crate::order_response::classify(
        "kiwoom", "", "kt10000", 200, br#"{"return_code":1}"#, true,
    );
    assert_eq!(rejected.outcome, crate::order_response::REJECTED);
    let cases = [
        ("not-sent", Some(expired_denial()), "approved", WatchBotBuySlotState::Released),
        ("rejected", Some(rejected.error_json().to_string()), "approved", WatchBotBuySlotState::Released),
        ("unknown", Some(json!({"sent":null}).to_string()), "consumed", WatchBotBuySlotState::Reserved),
        ("accepted", None, "consumed", WatchBotBuySlotState::Reserved),
    ];
    for (case, wire_error, approval_status, slot_status) in cases {
        let root = root();
        struct Root(std::path::PathBuf);
        impl Drop for Root {
            fn drop(&mut self) { let _ = std::fs::remove_dir_all(&self.0); }
        }
        let _root = Root(root.clone());
        let data_root = root.to_str().unwrap();
        let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
        let manager = &state.watch_bot;
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let identity = empty_workspace("fixture", "prod", kind);
        let mut workspace = identity.clone();
        workspace.kill_switch = false;
        let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
            "config":{"id":"approval","name":"fixture","strategy_name":"fixture","strategy_kind":"graph",
                "enabled":false,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
                "market_session":"J","signal_timeframe":"1d","allow_overnight":true,"approval_policy_version":1,
                "stocks":[{"code":"005930"}],
                "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                    {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                    {"id":"buy","kind":"action","data":{"action":"buy"}}],
                    "edges":[{"source":"trigger","target":"buy"}]}}}},
            "stocks":[{"code":"005930"}]
        })).unwrap();
        for signal in ["submitted-signal", "unrelated-signal"] {
            assert!(matches!(approval::gate_candidate(
                &mut job.approval_candidates, signal, "005930", "BUY", 2,
            ), approval::ApprovalGate::Awaiting));
            let id = job.approval_candidates.last().unwrap().id.clone();
            approval::decide_candidate(&mut job.approval_candidates, &id, "approve", Some(2), None).unwrap();
        }
        let mut intent = new_live_order_intent(&job.stocks[0], Side::Buy, 2, 100.0, WatchBotMoney::KRW,
            "kiwoom", "prod", ACCOUNT, "submitted-signal", "limit", Some("KRX"), None, 0, None, Default::default(),
        ).unwrap().fill;
        protect_ledger::reserve(&mut intent, WatchBotMoney::KRW);
        let id = intent.client_intent_id.clone().unwrap();
        workspace.jobs.push(job);
        persistence::save_workspace_file_with_head(data_root, &mut workspace).unwrap();
        manager.bootstrap(state.clone()).await;
        let loaded = manager.workspace_snapshot("fixture", "prod", kind).await;
        let initial_revision = loaded.jobs[0].runtime.state_revision;
        let row = &loaded.jobs[0].stocks[0];
        let revision = manager.persist_live_order_intent(
            data_root, "fixture", "prod", kind, "approval", initial_revision, &intent, row,
        ).await.unwrap();
        let before = persistence::replay_workspace_after_publication_failure(data_root, &identity).unwrap();
        assert_eq!(before.jobs[0].approval_candidates[0].status, "approved", "{case}");
        assert!(before.jobs[0].stocks[0].daily_buys.reserved_ids.contains_key(&id), "{case}");

        if case == "unknown" {
            let mut competing = before.jobs[0].clone();
            competing.approval_candidates[1].decision_note = Some("competing change".into());
            let later = manager.persist_job_update(data_root, "fixture", "prod", kind,
                revision, ACCOUNT, competing).await.unwrap();
            assert!(later > revision);
        }
        match wire_error {
            Some(error) => {
                let result = manager.mark_persisted_live_order_intent_unknown(
                    data_root, "fixture", "prod", kind, "approval", revision, &id, &error,
                ).await;
                if case == "unknown" {
                    assert!(result.unwrap_err().starts_with(workspace::STALE_JOB_COMMIT_PREFIX));
                } else {
                    result.unwrap();
                }
            }
            None => {
                manager.bind_persisted_live_order_intent(
                    data_root, "fixture", "prod", kind, "approval", revision, &id, "0000017", None,
                ).await.unwrap();
            }
        };

        // Terminate this actor immediately after the actual outcome fsync.
        // Its subsequent whole-cycle memory publication never runs here.
        drop(state);
        let durable = persistence::replay_workspace_after_publication_failure(data_root, &identity).unwrap();
        assert!(durable.persistence_head.as_ref().unwrap().delta_records >= 2, "{case}");
        let job = &durable.jobs[0];
        assert_eq!(job.approval_candidates[0].status, approval_status, "{case}");
        assert_eq!(job.approval_candidates[1].status, "approved", "{case}");
        assert_eq!(job.fills[0].buy_slot.as_ref().unwrap().state, slot_status, "{case}");
        assert_eq!(job.stocks[0].daily_buys.reserved_ids.contains_key(&id),
            slot_status == WatchBotBuySlotState::Reserved, "{case}");
        if case == "unknown" {
            assert_eq!(job.approval_candidates[1].decision_note.as_deref(), Some("competing change"));
            assert!(evaluation::has_job_wide_unresolved_order(job));
            let restarted = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
            restarted.watch_bot.bootstrap(restarted.clone()).await;
            let err = restarted.watch_bot.evaluate_job_once(restarted.clone(), "fixture", "prod", kind, "approval")
                .await.unwrap_err();
            assert!(err.contains("미결 주문 확인 실패"), "{err}");
        }
        assert_eq!(posts.load(Ordering::SeqCst), 0, "{case}: reissued on replay");
    }
    server.abort();
}
