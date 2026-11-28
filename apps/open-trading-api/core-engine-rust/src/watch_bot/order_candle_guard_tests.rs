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
    use super::super::*;
    use axum::{http::Method, Json, Router};
    use serde_json::json;
    use std::sync::atomic::Ordering;
    let _consent = tests::MockLiveConsent::enable();
    struct RestoreAccount(Option<std::ffi::OsString>);
    impl Drop for RestoreAccount {
        fn drop(&mut self) {
            unsafe {
                match &self.0 {
                    Some(value) => std::env::set_var("KIWOOM_PROD_ACCOUNT", value),
                    None => std::env::remove_var("KIWOOM_PROD_ACCOUNT"),
                }
            }
        }
    }
    let _account = RestoreAccount(std::env::var_os("KIWOOM_PROD_ACCOUNT"));
    // MockLiveConsent already holds the process-wide environment fixture lock.
    unsafe {
        std::env::set_var("KIWOOM_PROD_ACCOUNT", "10000000");
    }

    let cancel_ack = crate::order_response::classify(
        "kiwoom",
        "",
        "kt10003",
        200,
        br#"{"return_code":0,"ord_no":"1234567"}"#,
        true,
    );
    assert_eq!(cancel_ack.outcome, crate::order_response::ACCEPTED);
    let order_ack = crate::order_response::classify(
        "kiwoom",
        "",
        "kt10001",
        200,
        br#"{"return_code":0,"ord_no":"7654321"}"#,
        true,
    );
    assert_eq!(order_ack.outcome, crate::order_response::ACCEPTED);
    for fresh in [false, true] {
        let root = root();
        let cancels = Arc::new(AtomicUsize::new(0));
        let orders = Arc::new(AtomicUsize::new(0));
        let history_reads = Arc::new(AtomicUsize::new(0));
        let app = Router::new().fallback({
            let cancels = cancels.clone(); let orders = orders.clone(); let history_reads = history_reads.clone();
            let cancel_ack = cancel_ack.clone(); let order_ack = order_ack.clone();
            move |request: axum::extract::Request| {
                let cancels = cancels.clone(); let orders = orders.clone(); let history_reads = history_reads.clone();
                let cancel_ack = cancel_ack.clone(); let order_ack = order_ack.clone();
                async move {
                    let value = if request.method() == Method::POST {
                        match request.uri().path() {
                            "/api/domestic-stock/order/cancel" => {
                                cancels.fetch_add(1, Ordering::SeqCst);
                                json!({"kiwoom":{"_order_response":cancel_ack}})
                            }
                            "/api/domestic-stock/order/execute-prepared" => {
                                orders.fetch_add(1, Ordering::SeqCst);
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
                            "/internal/candle-ingestion/history-cache/005930" => {
                                history_reads.fetch_add(1, Ordering::SeqCst);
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
                "enabled":true,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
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
        ownership::ensure_job_ownership(&mut job, root.to_str().unwrap(), WatchBotMoney::KRW);
        job.ownership
            .positions
            .get_mut("005930")
            .unwrap()
            .runtime
            .broker_stop_order_no = Some("1234567".into());
        job.stocks[0].broker_stop_order_no = Some("1234567".into());
        assert!(
            ownership::execution_scope_block_reason(&job, "KRW", "kiwoom", "prod", "10000000")
                .is_none()
        );
        // Quote-only protection emits HOLD:0 before its SELL override. Use the
        // ordinary saved approval; a blocked cycle must not consume or replace it.
        assert!(matches!(
            approval::gate_candidate(&mut job.approval_candidates, "HOLD:0", "005930", "SELL", 2),
            approval::ApprovalGate::Awaiting
        ));
        let approval_id = job.approval_candidates[0].id.clone();
        approval::decide_candidate(
            &mut job.approval_candidates,
            &approval_id,
            "approve",
            Some(2),
            None,
        )
        .unwrap();
        let approved = job.approval_candidates.clone();
        let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        workspace.kill_switch = false;
        workspace.jobs.push(job);
        manager.inner.lock().await.workspaces.insert(
            workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER),
            workspace,
        );
        super::super::history::TEST_CANDLE_NOW
            .scope(instant("2026-11-12T01:05:30Z"), async {
                manager
                    .evaluate_job_once(
                        state.clone(),
                        "fixture",
                        "prod",
                        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                        "precheck",
                    )
                    .await
                    .unwrap();
            })
            .await;
        let snapshot = manager
            .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER)
            .await;
        let job = &snapshot.jobs[0];
        let durable = super::super::persistence::replay_workspace_after_publication_failure(
            root.to_str().unwrap(),
            &empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER),
        )
        .unwrap();
        assert_eq!(
            serde_json::to_value(&durable.jobs[0].fills).unwrap(),
            serde_json::to_value(&job.fills).unwrap()
        );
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

        assert!(
            history_reads.load(Ordering::SeqCst) > 0,
            "must reach actual candle acquisition: {:?}",
            job.events
        );
        if fresh {
            assert_eq!(
                cancels.load(Ordering::SeqCst),
                1,
                "fresh control must reach cancellation: {:?}",
                job.events
            );
            assert_eq!(orders.load(Ordering::SeqCst), 1);
            assert_eq!(job.fills.iter().filter(|f| f.side == "SELL").count(), 1);
            assert_eq!(job.approval_candidates[0].status, "consumed");
        } else {
            assert_eq!(
                cancels.load(Ordering::SeqCst),
                0,
                "stale candles must preserve broker stop before any cancellation"
            );
            assert_eq!(orders.load(Ordering::SeqCst), 0);
            assert_eq!(
                job.fills.len(),
                1,
                "only the pre-existing filled BUY; new intents=0"
            );
            assert_eq!(job.fills[0].client_intent_id.as_deref(), Some("owned"));
            assert_eq!(
                job.stocks[0].broker_stop_order_no.as_deref(),
                Some("1234567")
            );
            assert_eq!(
                job.stocks[0].last_order_status.as_deref(),
                Some("stale_candles")
            );
            assert_eq!(
                serde_json::to_value(&job.approval_candidates).unwrap(),
                serde_json::to_value(&approved).unwrap()
            );
        }
        server.abort();
        std::fs::remove_dir_all(root).unwrap();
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
