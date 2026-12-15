use super::*;
use std::sync::{
    atomic::{AtomicUsize, Ordering},
    Arc,
};

pub(super) fn instant(value: &str) -> DateTime<Utc> {
    value.parse().unwrap()
}
pub(super) async fn install_fixture_workspace(
    manager: &super::super::WatchBotManager,
    mut workspace: super::super::WatchBotWorkspaceFile,
) {
    for job in &mut workspace.jobs {
        super::super::observation_inputs::fixture_activated(job);
    }
    let key = super::super::workspace_key(&workspace.user_id, &workspace.mode, &workspace.workspace_kind);
    manager.inner.lock().await.workspaces.insert(key, workspace);
}
fn bar(value: &str) -> Candle {
    Candle::new(instant(value).timestamp(), 100.0, 101.0, 99.0, 100.0, 10.0)
}
pub(super) fn root() -> crate::test_temp::TestTempDir {
    let test_temp = crate::test_temp::TestTempDir::new("w8-a");
    let path = test_temp.path();
    let date = chrono::NaiveDate::from_ymd_opt(2026, 11, 12).unwrap();
    let mut entries = Vec::new();
    for date in [date.pred_opt().unwrap(), date] {
        for (market, venue) in [("kr", "krx"), ("us", "regular")] {
            entries.push(crate::candle_expectations::tests::ordinary(
                market, venue, date,
            ));
        }
        entries.push(crate::candle_expectations::tests::entry(
            "kr", "nxt", date, crate::candle_expectations::CalendarState::ConfirmedClosed,
        ));
    }
    crate::wts_calendar::write_fixture(path, entries);
    let master = crate::us_master::catalog_path(path.to_str().unwrap());
    std::fs::create_dir_all(master.parent().unwrap()).unwrap();
    std::fs::write(master, serde_json::to_vec(&serde_json::json!({
        "synced_at":"2026-11-12T00:00:00Z", "sources":[], "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
        "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
            "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
            "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
            "exchcd":"82","eligible":true}]
    })).unwrap()).unwrap();
    test_temp
}

#[tokio::test]
async fn final_submission_rechecks_the_independent_clock_and_never_polls_stale_send() {
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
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
}

#[test]
fn missing_damaged_and_auxiliary_stale_inputs_cannot_be_authorized_by_a_current_primary() {
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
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
        observed_at_millis: RowClocks::new(),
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
    forming.set_primary_clocks([(instant("2026-11-12T01:05:00Z").timestamp(), at.timestamp_millis())].into());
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
}

#[tokio::test]
async fn wb_base_either_minute_source_failure_blocks_buys_and_sells() {
    let test_temp = root();
    let data = test_temp.path().to_str().unwrap();
    let at = instant("2026-11-12T15:05:30Z"); // 10:05 EST
    let state = EngineState { data_root: data.into(), ..Default::default() };
    let scope = super::super::cycle::ObservationScope {
        data_root: data, user_id: "fixture", mode: "prod",
        workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, job_id: "wb-base",
    };
    let coord = crate::series_fetch::minute_coordinate("AAPL", "us-nasdaq", "regular").unwrap();
    let missing = state.watch_bot.minute_readiness(&state, &scope, &coord, None,
        super::super::history::MinuteEvaluation {
            at, deadline: tokio::time::Instant::now() + std::time::Duration::from_secs(1),
            wake_on_repair: false,
        }).await;
    assert_eq!(missing.as_ref().unwrap_err(), "continuity_candle_batch_unavailable");

    let attempted = [AtomicUsize::new(0), AtomicUsize::new(0)];
    for (timeframe, recent) in [("5m", "2026-11-12T15:00:00Z"), ("120m", "2026-11-12T13:00:00Z")] {
        let mut healthy = Inputs::primary(timeframe, &[bar(recent)], Ok(()));
        healthy.check(data, "AAPL", "regular", at).unwrap();
        let repaired = Some(super::super::history::MinuteReadiness { no_trade: None });
        healthy.set_minute_readiness(repaired);
        healthy.check(data, "AAPL", "regular", at).unwrap();
        let mut stale = Inputs::primary(timeframe, &[bar("2026-11-11T13:00:00Z")], Ok(()));
        stale.set_minute_readiness(repaired);

        super::super::history::TEST_CANDLE_NOW.scope(at, async {
            // The same held-position safety path receives the actual gap error.
            let unavailable = protection_inputs(&state, "AAPL", timeframe, "regular", None,
                missing.clone(), Default::default()).await;
            for (input, reason) in [
                (&unavailable, "continuity_candle_batch_unavailable"),
                (&stale, "필요한 최근 완성봉"),
            ] {
                for (side, count) in ["BUY", "SELL"].into_iter().zip(&attempted) {
                    let refusal = send(data, "AAPL", "regular", input, async {
                        count.fetch_add(1, Ordering::SeqCst);
                        Ok(side)
                    }).await.unwrap_err();
                    assert!(refusal.contains(reason), "{timeframe}/{side}: {refusal}");
                }
            }
            assert!(attempted.iter().all(|calls| calls.load(Ordering::SeqCst) == 0));
        }).await;
    }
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
    AcceptedReattachUnknown,
    ExpiredAtDispatch,
    PreflightUnavailable,
    CrashOrdinary,
    CrashProtected,
}

pub(super) struct RestoreEnvironment(&'static str, Option<std::ffi::OsString>);
impl RestoreEnvironment {
    pub(super) fn set(name: &'static str, value: impl AsRef<std::ffi::OsStr>) -> Self {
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

pub(in crate::watch_bot) async fn run_stop_evaluation_fixture(case: StopEvaluation) {
    use super::super::model::broker_stop::Phase;
    use super::super::*;
    use axum::{http::Method, Json, Router};
    use serde_json::{json, Value};
    use std::sync::atomic::Ordering;

    let _consent = tests::MockLiveConsent::enable();
    // MockLiveConsent owns the environment fixture lock.
    let _account = RestoreEnvironment::set("KIWOOM_PROD_ACCOUNT", "10000000");
    let partial_exit = matches!(case, StopEvaluation::Accepted | StopEvaluation::AcceptedReattachUnknown);
    let reattach_unknown = case == StopEvaluation::AcceptedReattachUnknown;
    let fresh = case != StopEvaluation::Stale;
    let isolated = case == StopEvaluation::PreflightUnavailable;
    let crash = matches!(case, StopEvaluation::CrashOrdinary | StopEvaluation::CrashProtected);
    let with_stop = case != StopEvaluation::CrashOrdinary;
    let at = instant("2026-11-12T01:05:30Z");
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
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
        let reattachments = Arc::new(AtomicUsize::new(0));
        let history_reads = Arc::new(AtomicUsize::new(0));
        let other_history_reads = Arc::new(AtomicUsize::new(0));
        let exit_attempt = Arc::new(std::sync::Mutex::new(None::<Value>));
        let expose_order = Arc::new(std::sync::atomic::AtomicBool::new(false));
        let order_cancelled = Arc::new(std::sync::atomic::AtomicBool::new(false));
        let session_open = Arc::new(std::sync::atomic::AtomicBool::new(false));
        let app = Router::new().fallback({
            let (reattachments, session_open) = (reattachments.clone(), session_open.clone());
            let (exit_attempt, expose_order) = (exit_attempt.clone(), expose_order.clone());
            let order_cancelled = order_cancelled.clone();
            let cancels = cancels.clone(); let orders = orders.clone(); let restores = restores.clone(); let history_reads = history_reads.clone();
            let other_history_reads = other_history_reads.clone();
            let cancel_ack = cancel_ack.clone(); let order_ack = order_ack.clone();
            move |request: axum::extract::Request| {
                let (reattachments, session_open) = (reattachments.clone(), session_open.clone());
                let (exit_attempt, expose_order) = (exit_attempt.clone(), expose_order.clone());
                let order_cancelled = order_cancelled.clone();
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
                                if request["operation_id"].as_str().is_some_and(|id| id.ends_with(":reattach")) {
                                    return Json(json!({
                                        "input":{"version":1,"operation_id":request["operation_id"],"operation":"stop_new",
                                            "expected_scope":request["scope"],"observed_scope":request["scope"],
                                            "expected_order_no":"8765432","order_no":"8765432","read_ok":true,
                                            "complete":true,"candidates":1,"identity":"order_number","state":"live",
                                            "ordered":"1","filled":"0","remaining":"1","stop_verified":true},
                                        "decision":{"status":"confirmed","reason":"broker_live","order_state":"live",
                                            "ledger_effect":"bind_and_apply_cumulative_fill"},
                                        "evidence_ref":"fixture:new-stop-history","revision":30,"trading_date":request["trading_date"],
                                        "symbol":request["symbol"],"order_no":"8765432","original_order_no":"8765432",
                                        "organization_no":"","venue":"KRX","children_complete":true,"session_open":true,
                                        "filled_qty":0,"cancelled_qty":null
                                    }));
                                }
                                if exit_attempt.lock().unwrap().as_ref()
                                    .is_some_and(|id| id == &request["operation_id"])
                                {
                                    let visible = expose_order.load(Ordering::SeqCst);
                                    return Json(json!({
                                        "input":{"version":1,"operation_id":request["operation_id"],"operation":"new",
                                            "expected_scope":request["scope"],"observed_scope":request["scope"],
                                            "expected_order_no":"7654321","order_no":"7654321","read_ok":visible,
                                            "complete":visible,"candidates":1,"identity":"order_number","state":"live",
                                            "ordered":"2","filled":"0","remaining":"2"},
                                        "decision": if visible { json!({"status":"confirmed","reason":"broker_live",
                                            "order_state":"live","ledger_effect":"bind_and_apply_cumulative_fill"}) }
                                            else { json!({"status":"unresolved","reason":"read_unverified",
                                                "order_state":"unknown","ledger_effect":"none"}) },
                                        "evidence_ref":"fixture:exit-history","revision":18,"trading_date":request["trading_date"],
                                        "symbol":request["symbol"],"order_no":"7654321","original_order_no":"",
                                        "organization_no":"","venue":"KRX","children_complete":true,"session_open":true,
                                        "filled_qty":0,"cancelled_qty":null
                                    }));
                                }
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
                            "/internal/watch-bot/stop/stop_session" => json!({
                                "session_end_utc": session_open.load(Ordering::SeqCst).then_some(at.timestamp() + 60)
                            }),
                            "/internal/watch-bot/stop/decision_input" if request["reattach_of"].is_string() => {
                                reattachments.fetch_add(1, Ordering::SeqCst);
                                assert_eq!(request["venue"], "KRX");
                                assert_eq!((request["quantity"].as_u64(), request["trigger_price"].as_u64(),
                                    request["limit_price"].as_u64()), (Some(1), Some(95), Some(94)));
                                if reattach_unknown {
                                    return Json(json!({}));
                                }
                                let ack = crate::order_response::classify("kiwoom", "", "kt10001", 200,
                                    br#"{"return_code":0,"ord_no":"8765432"}"#, true);
                                json!({"kiwoom":{"_order_response":ack}})
                            }
                            "/internal/watch-bot/stop/decision_input" if case == StopEvaluation::ExpiredAtDispatch => {
                                json!({"sent":false,"blocked":true,"code":"order_input_expired","message":"fixture admission expiry",
                                    "status":"error","phase":"admission_rejected"})
                            }
                            "/internal/watch-bot/stop/decision_input" | "/internal/watch-bot/order" => {
                                let protected = parts.uri.path().ends_with("/decision_input");
                                if crash {
                                    if protected {
                                        assert_eq!(request["side"], "SELL");
                                        assert_eq!(request["quantity"], 2);
                                    } else {
                                        assert_eq!(request["order"]["action"], "SELL");
                                        assert_eq!(request["order"]["quantity"], 2);
                                    }
                                }
                                if crash && orders.load(Ordering::SeqCst) == 0 {
                                    assert_eq!(protected, with_stop);
                                    if protected {
                                        *exit_attempt.lock().unwrap() = Some(request["operation_id"].clone());
                                    }
                                    orders.fetch_add(1, Ordering::SeqCst);
                                    // The peer has the order; withhold the response until
                                    // the test terminates the actual evaluation process.
                                    std::future::pending::<()>().await;
                                }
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
                            "/api/domestic-stock/account/holdings" => json!({"data":[{"stock_code":"005930","quantity":if partial_exit && expose_order.load(Ordering::SeqCst) {1} else {2},"avg_price":100,"current_price":90,"eval_amount":180}]}),
                            "/api/domestic-stock/account/balance" => json!({"data":{"deposit":1000,"settlement_deposit":1000,"total_eval":1180,"purchase_amount":200,"eval_amount":180}}),
                            "/api/domestic-stock/order/history" if expose_order.load(Ordering::SeqCst) => {
                                let cancelled = order_cancelled.load(Ordering::SeqCst);
                                json!({"data":{"orders":[{
                                    "order_no":"7654321","stock_code":"005930","order_type":"SELL",
                                    "order_date":crate::util::today_kst_date().format("%Y%m%d").to_string(),
                                    "order_qty":if partial_exit {1} else {2}, "order_price":90,
                                    "filled_qty":u64::from(partial_exit),
                                    "unfilled_qty":if cancelled || partial_exit { 0 } else { 2 },
                                    "cancelled":cancelled,"status":if partial_exit { "filled" } else if cancelled { "cancelled" } else { "submitted" }
                                }]}})
                            }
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
                "enabled":!crash && case != StopEvaluation::ExpiredAtDispatch,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
                "market_session":"J","signal_timeframe":"1d","allow_overnight":true,"approval_policy_version":1,
                "protective_stop_price":95.0,"auto_sell":true,"use_broker_stop":partial_exit,"stocks":[{"code":"005930"}],
                "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                    {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                    {"id":"buy","kind":"action","data":{"action":"buy"}}],
                    "edges":[{"source":"trigger","target":"buy"}]}}}},
            "stocks":[{"code":"005930","broker_stop_order_no":"1234567"}],
            "fills":[{"id":"owned","timestamp":now_rfc3339(),"stock_code":"005930","side":"BUY","provider":"kiwoom",
                "profile":"prod","account":"10000000","client_intent_id":"owned","order_id":"1111111","submitted_quantity":2,
                "quantity":2,"price":100,"gross_amount":200,"net_amount":200,"remaining_quantity":0,"reconciliation_status":"filled"}]
        })).unwrap();
        if crash {
            job.config.cooldown_seconds = 0;
        }
        if isolated {
            job.config.stocks.push(WatchBotStock { code: "000660".into(), ..Default::default() });
            job.stocks.push(WatchBotStockRuntime { code: "000660".into(), ..Default::default() });
        }
        ownership::ensure_job_ownership(&mut job, root.to_str().unwrap(), WatchBotMoney::KRW);
        let stop_order = with_stop.then(|| "1234567".into());
        job.ownership.positions.get_mut("005930").unwrap().runtime.broker_stop_order_no = stop_order.clone();
        job.stocks[0].broker_stop_order_no = stop_order;
        assert!(ownership::execution_scope_block_reason(&job, "KRW", "kiwoom", "prod", "10000000").is_none());
        // Quote-only protection keys its SELL by position state (W1/B2), not by
        // the constant HOLD:0. Use the ordinary saved approval; a blocked cycle
        // must not consume or replace it.
        let protective_key = protect_ledger::protective_signal_key(
            "PROTECTIVE_SELL", false, 0, 2, &job.fills, "005930");
        assert!(matches!(
            approval::gate_candidate(&mut job.approval_candidates, &protective_key, "005930", "SELL", 2),
            approval::ApprovalGate::Awaiting
        ));
        let approval_id = job.approval_candidates[0].id.clone();
        let approved_qty = if partial_exit { 1 } else { 2 };
        approval::decide_candidate(&mut job.approval_candidates, &approval_id, "approve", Some(approved_qty), None).unwrap();
        if crash {
            assert!(matches!(approval::gate_candidate(&mut job.approval_candidates, "other", "005930", "SELL", 2),
                approval::ApprovalGate::Awaiting));
            let other = job.approval_candidates[1].id.clone();
            approval::decide_candidate(
                &mut job.approval_candidates, &other, "approve", Some(2), Some("separate approval".into()),
            ).unwrap();
        }
        let approved = job.approval_candidates.clone();
        let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        workspace.kill_switch = false;
        workspace.jobs.push(job);
        if crash {
            let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
            let data_root = root.to_str().unwrap();
            persistence::save_workspace_file_with_head(data_root, &mut workspace).unwrap();
            let child = tokio::process::Command::new(std::env::current_exe().unwrap())
                .args(["--exact", "watch_bot::order_candle_guard::tests::approval_is_not_reused_after_restart_reconciliation",
                    "--nocapture",
                    "--test-threads=1"])
                .env("WTS_APPROVAL_CRASH_ROOT", &root)
                .env("WTS_APPROVAL_CRASH_GATEWAY", &base)
                .env("WTS_APPROVAL_CRASH_AT", at.to_rfc3339())
                .stdin(std::process::Stdio::null())
                .kill_on_drop(true)
                .spawn().unwrap();
            let mut child = child;
            tokio::time::timeout(std::time::Duration::from_secs(15), async {
                while orders.load(Ordering::SeqCst) == 0 {
                    assert!(child.try_wait().unwrap().is_none(), "evaluation exited before POST");
                    tokio::time::sleep(std::time::Duration::from_millis(10)).await;
                }
            }).await.unwrap();
            child.kill().await.unwrap();
            let durable = || persistence::replay_workspace_after_publication_failure(
                data_root, &empty_workspace("fixture", "prod", kind),
            ).unwrap();
            let before = durable();
            let fill = before.jobs[0].fills.iter().find(|f| f.side == "SELL" && !f.is_broker_stop_ledger).unwrap();
            let intent_id = fill.client_intent_id.as_deref().unwrap();
            assert_eq!(fill.signal_key.as_deref(), Some(protective_key.as_str()));
            assert_eq!(fill.reconciliation_status.as_deref(), Some("intent_persisted"));
            assert!(fill.order_id.is_none());
            assert_eq!(fill.cancel_operation_id.is_some(), with_stop);
            let assert_approval = |job: &WatchBotPersistedJob, status: &str| {
                assert_eq!(job.approval_candidates[0].signal_key, protective_key);
                assert_eq!(job.approval_candidates[0].status, status);
                assert_eq!(serde_json::to_value(&job.approval_candidates[1]).unwrap(),
                    serde_json::to_value(&approved[1]).unwrap());
            };
            assert_approval(&before.jobs[0], "approved");

            let restarted = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
            restarted.watch_bot.bootstrap(restarted.clone()).await;
            let pending = super::super::history::TEST_CANDLE_NOW.scope(at, restarted.watch_bot.evaluate_job_once(
                restarted.clone(), "fixture", "prod", kind, "precheck",
            )).await;
            if !with_stop {
                assert!(pending.unwrap_err().contains("미결 주문 확인 실패"));
            } else {
                pending.unwrap();
            }
            let saved = durable();
            assert_approval(&saved.jobs[0], "approved");
            let pending_fill = saved.jobs[0].fills.iter()
                .find(|f| f.client_intent_id.as_deref() == Some(intent_id)).unwrap();
            assert!(pending_fill.order_id.is_none());
            assert_eq!(pending_fill.reconciliation_status.as_deref(), Some("intent_persisted"));
            if with_stop {
                let protection = saved.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap();
                assert_eq!(protection.phase, Phase::Gap);
                assert_eq!(protection.reason.as_deref(), Some("remaining_quantity_unverified"));
            }
            assert_eq!(orders.load(Ordering::SeqCst), 1, "unproven history permitted a second POST");

            expose_order.store(true, Ordering::SeqCst);
            let confirmed = super::super::history::TEST_CANDLE_NOW.scope(at, restarted.watch_bot.evaluate_job_once(
                restarted.clone(), "fixture", "prod", kind, "precheck",
            )).await;
            assert_eq!(orders.load(Ordering::SeqCst), 1, "{case:?}: replay POST 2 for HOLD:0");
            confirmed.unwrap();
            drop(restarted);
            let recovered = durable();
            let linked = recovered.jobs[0].fills.iter()
                .find(|f| f.client_intent_id.as_deref() == Some(intent_id)).unwrap();
            assert_eq!(linked.order_id.as_deref(), Some("7654321"));
            if with_stop {
                assert_eq!(recovered.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap().phase, Phase::ExitPending);
            }

            // A later zero-fill cancellation ends the working order but leaves
            // the position eligible for the same protection signal.
            order_cancelled.store(true, Ordering::SeqCst);
            let again = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
            again.watch_bot.bootstrap(again.clone()).await;
            let evaluated = super::super::history::TEST_CANDLE_NOW.scope(at, again.watch_bot.evaluate_job_once(
                again.clone(), "fixture", "prod", kind, "precheck",
            )).await;
            assert_eq!(orders.load(Ordering::SeqCst), 1, "{case:?}: later replay POST 2 for HOLD:0");
            evaluated.unwrap();
            assert_approval(&recovered.jobs[0], "consumed");
            assert_approval(&durable().jobs[0], "consumed");
            server.abort();
            return;
        }
        install_fixture_workspace(manager, workspace).await;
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
                    StopEvaluation::Accepted | StopEvaluation::AcceptedReattachUnknown => assert_eq!(protection.phase, Phase::ExitPending),
                    StopEvaluation::ExpiredAtDispatch => {
                        assert_eq!(protection.phase, Phase::ExitPending);
                        assert!(
                            protection.exit_nosend_revision.is_some(),
                            "NoSend disappeared from the egress snapshot"
                        );
                    }
                    StopEvaluation::Stale | StopEvaluation::PreflightUnavailable
                    | StopEvaluation::CrashOrdinary | StopEvaluation::CrashProtected => {
                        panic!("blocked input reached the order snapshot");
                    }
                }
                observed.fetch_add(1, Ordering::SeqCst);
            }
        };
        let evaluate = || {
            manager.evaluate_job_once(state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "precheck")
        };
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
            assert_eq!(orders.load(Ordering::SeqCst), usize::from(partial_exit));
            assert_eq!(job.fills.iter().filter(|f| f.side == "SELL" && !f.is_broker_stop_ledger).count(), 1);
            assert_eq!(job.approval_candidates[0].status,
                if partial_exit { "consumed" } else { "approved" });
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
                assert_eq!(protection.phase, Phase::ExitPending);
                assert_eq!(reattachments.load(Ordering::SeqCst), 0, "receipt alone cannot reattach");
                let restarted = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
                // Replay the durable workspace without starting a competing scheduler.
                install_fixture_workspace(&restarted.watch_bot, durable.clone()).await;
                let evaluate_restarted = || super::super::history::TEST_CANDLE_NOW.scope(at,
                    restarted.watch_bot.evaluate_job_once(restarted.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "precheck"));
                evaluate_restarted().await.unwrap();
                let unverified = restarted.watch_bot.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await;
                let stop = unverified.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap();
                assert_eq!(stop.phase, Phase::Gap);
                assert_eq!(stop.reason.as_deref(), Some("remaining_quantity_unverified"));
                assert_eq!(reattachments.load(Ordering::SeqCst), 0);

                expose_order.store(true, Ordering::SeqCst);
                evaluate_restarted().await.unwrap();
                let waiting = restarted.watch_bot.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await;
                let stop = waiting.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap();
                assert_eq!(stop.phase, Phase::Gap);
                assert!(stop.waiting_for_session, "{stop:?}");
                assert_eq!(reattachments.load(Ordering::SeqCst), 0);

                session_open.store(true, Ordering::SeqCst);
                evaluate_restarted().await.unwrap();
                if reattach_unknown {
                    let pending = persistence::replay_workspace_after_publication_failure(root.to_str().unwrap(), &identity).unwrap();
                    let stop = pending.jobs[0].stocks[0].broker_stop_protection.as_ref().unwrap();
                    assert_eq!(stop.phase, Phase::Gap);
                    assert_eq!(stop.reason.as_deref(), Some("reattach_unconfirmed"));
                    let recovered = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
                    install_fixture_workspace(&recovered.watch_bot, pending).await;
                    super::super::history::TEST_CANDLE_NOW.scope(at, recovered.watch_bot.evaluate_job_once(
                        recovered.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "precheck",
                    )).await.unwrap();
                }
                let reattached = persistence::replay_workspace_after_publication_failure(root.to_str().unwrap(), &identity).unwrap();
                let job = &reattached.jobs[0];
                let stop = job.stocks[0].broker_stop_protection.as_ref().unwrap();
                assert_eq!(stop.phase, Phase::Active);
                assert_eq!(job.stocks[0].broker_stop_order_no.as_deref(), Some("8765432"));
                assert_eq!((stop.stop.ordered, stop.stop.trigger_price, stop.stop.limit_price), (1, 95, 94));
                assert!(job.fills.iter().any(|fill| fill.is_broker_stop_ledger &&
                    fill.parent_stop_order_id.as_deref() == Some("8765432") && fill.submitted_quantity == Some(1)));
                assert_eq!(reattachments.load(Ordering::SeqCst), 1);
                assert_eq!(orders.load(Ordering::SeqCst), 1);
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

#[tokio::test]
async fn valid_until_uses_the_earliest_settlement_or_forming_receipt() {
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
    let at = instant("2026-11-12T01:04:30Z");
    let mut inputs = Inputs::primary("3m", &[bar("2026-11-12T01:00:00Z")], Ok(()));
    let expires = |inputs: &Inputs| inputs.valid_until(root.to_str().unwrap(), "005930", "J", at).unwrap();
    let primary = expires(&inputs);
    inputs.series.push(Input {
        target: "self".into(),
        timeframe: "1m".into(),
        candles: vec![bar("2026-11-12T01:03:00Z")],
        observed_at_millis: RowClocks::new(),
    });
    let auxiliary = expires(&inputs);
    assert_eq!(primary, instant("2026-11-12T01:06:00Z").timestamp());
    assert_eq!(auxiliary, instant("2026-11-12T01:05:00Z").timestamp());
    inputs.series[1].candles.push(bar("2026-11-12T01:04:00Z"));
    inputs.series[1].observed_at_millis.insert(instant("2026-11-12T01:04:00Z").timestamp(), at.timestamp_millis() - 1_000);
    assert_eq!(expires(&inputs), at.timestamp() + 9);
    let calls = AtomicUsize::new(0);
    let expired = super::super::history::TEST_CANDLE_NOW.scope(at + chrono::Duration::seconds(10), send(
        root.to_str().unwrap(), "005930", "J", &inputs, async {
            calls.fetch_add(1, Ordering::SeqCst); Ok(())
        },
    )).await.unwrap_err();
    assert!(expired.contains("order_input_expired"));
    assert_eq!(calls.load(Ordering::SeqCst), 0);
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
        let test_temp = root();
        let root = test_temp.path().to_path_buf();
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
                    data_root, "fixture", "prod", kind, "approval", revision, &id, "0000017", None, None, None, None,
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
#[tokio::test]
async fn approval_is_not_reused_after_restart_reconciliation() {
    use super::super::*;
    if let Some(root) = std::env::var_os("WTS_APPROVAL_CRASH_ROOT") {
        let root = std::path::PathBuf::from(root);
        let base = std::env::var("WTS_APPROVAL_CRASH_GATEWAY").unwrap();
        let endpoint = reqwest::Url::parse(&base).unwrap();
        assert_eq!(endpoint.scheme(), "http");
        assert_eq!(endpoint.host_str(), Some("127.0.0.1"));
        let at = instant(&std::env::var("WTS_APPROVAL_CRASH_AT").unwrap());
        let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
        state.watch_bot.bootstrap(state.clone()).await;
        let result = super::super::history::TEST_CANDLE_NOW.scope(at, state.watch_bot.evaluate_job_once(
            state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "precheck",
        )).await;
        let snapshot = state.watch_bot.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await;
        let row = &snapshot.jobs[0].stocks[0];
        panic!("evaluation returned {result:?} before the held POST: {:?} {:?}", row.last_order_status, row.last_order_message);
    }
    run_stop_evaluation_fixture(StopEvaluation::CrashOrdinary).await;
}

#[tokio::test]
async fn approval_is_not_reused_after_restart_reconciliation_of_protected_sell() {
    run_stop_evaluation_fixture(StopEvaluation::CrashProtected).await;
}

#[tokio::test]
async fn cursor_alignment_100_80_60_and_closed_only_80_and_missing_forming_zero_orders() {
    use crate::graph_runtime::{interpreter::condition_cursor_index, model::*};
    let nodes = ["forming", "last_closed", "closed_offset"].into_iter().map(|reference| {
        let data = serde_json::json!({"candle_reference":reference,"candle_offset_bars":1});
        (reference.into(), RuntimeGraphNode { id: reference.into(), title: reference.into(),
            kind: "condition".into(), data: data.as_object().unwrap().clone() })
    }).collect();
    let mut plan = RuntimeGraphPlan { nodes, entrypoints: vec![], params: Default::default(),
        state_defaults: Default::default(), risk: Default::default(), position_sizing: None,
        incoming: Default::default(), outgoing: Default::default() };
    let rows = [60, 80, 100].map(|close| Candle::new(close, close as f64, close as f64, close as f64, close as f64, 1.));
    let read = |plan: &RuntimeGraphPlan, node: &str, candles: &[Candle]| {
        candles[condition_cursor_index(&plan.nodes[node].data, candles).unwrap()].close
    };
    assert_eq!(read(&plan, "last_closed", &rows[..2]), 80.);
    assert!(super::super::history::primary_forming_requested(&plan, "1m"));
    let absent = super::super::history::require_primary_forming(true, &rows[..2], 2);
    assert!(absent.is_err());
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
    let calls = AtomicUsize::new(0);
    let blocked = Inputs::primary("1m", &rows[..2], absent);
    assert!(send(root.to_str().unwrap(), "005930", "J", &blocked, async {
        calls.fetch_add(1, Ordering::SeqCst); Ok(())
    }).await.is_err());
    assert_eq!(calls.load(Ordering::SeqCst), 0);
    super::super::history::align_primary_condition_cursors(&mut plan, "1m", &rows, 2);
    assert_eq!([read(&plan,"forming",&rows), read(&plan,"last_closed",&rows),
        read(&plan,"closed_offset",&rows)], [100., 80., 60.]);
}

#[tokio::test]
async fn watch_bot_evaluation_uses_closed_and_forming_rows_and_the_quote_receipt() {
    use super::super::*;
    use axum::{http::Method, Json, Router};
    use crate::c1_preparation::observation::{source_key, Anchor, Anchors, SourceIdentity};
    use serde_json::json;
    use std::sync::atomic::Ordering;

    let _consent = tests::MockLiveConsent::enable();
    let _account = RestoreEnvironment::set("KIWOOM_PROD_ACCOUNT", "10000000");
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
    let at = instant("2026-11-12T01:05:30Z");
    let cases = [
        ("mixed", "005930", true, false, "SELL"),
        ("closed", "000660", false, false, "SELL"),
        ("missing", "035420", true, false, "HOLD"),
        ("quote", "051910", true, true, "SELL"),
    ];
    let posts = Arc::new(AtomicUsize::new(0));
    let app = Router::new().fallback({
        let posts = posts.clone();
        move |request: axum::extract::Request| {
            let posts = posts.clone();
            async move {
                if request.method() == Method::POST {
                    posts.fetch_add(1, Ordering::SeqCst);
                    return Json(json!({}));
                }
                Json(match request.uri().path() {
                    "/api/markets/realtime/prices" => json!({"quotes":cases.map(|(_, code, ..)|
                        json!({"code":code,"price":100,"recv_ts":Utc::now().timestamp_millis()}))}),
                    "/api/domestic-stock/account/holdings" => json!({"data":cases.map(|(_, code, ..)|
                        json!({"stock_code":code,"quantity":2,"avg_price":80,"current_price":100,"eval_amount":200}))}),
                    "/api/domestic-stock/account/balance" => json!({"data":{"deposit":1000,"settlement_deposit":1000,
                        "total_eval":1800,"purchase_amount":640,"eval_amount":800}}),
                    "/api/domestic-stock/order/pending" | "/api/domestic-stock/order/history" => json!({"data":{"orders":[]}}),
                    path if path.starts_with("/internal/candle-ingestion/history-cache/") => {
                        let code = path.rsplit('/').next().unwrap();
                        let url = reqwest::Url::parse(&format!("http://fixture{}", request.uri())).unwrap();
                        let query: std::collections::HashMap<_, _> = url.query_pairs().into_owned().collect();
                        let mut rows = vec![("20261111", 80), (query["from"].as_str(), 60)];
                        if matches!(code, "005930" | "000660") { rows.insert(0, ("20261112", 100)); }
                        let rows = rows.into_iter().filter(|(date, _)| (query["from"].as_str()..=query["to"].as_str()).contains(date))
                            .map(|(date, close)| json!({"stck_bsop_date":date,"stck_oprc":close,"stck_hgpr":close,
                                "stck_lwpr":close,"stck_clpr":close,"acml_vol":10})).collect::<Vec<_>>();
                        json!({"rt_cd":"0","output2":rows})
                    }
                    _ => json!({}),
                })
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
    let mut workspace = empty_workspace("fixture", "prod", kind);
    workspace.kill_switch = false;
    let mut quote = None;
    for (id, code, include_forming, by_quote, _) in cases {
        let trigger = if by_quote { "quote_tick" } else { "bar_close" };
        let condition = |id, reference, operator, right| json!({"id":id,"kind":"condition","data":{
            "left_type":"price","left_price_field":"close","operator":operator,"right_type":"value",
            "right_value":right,"candle_reference":reference}});
        let mut nodes = vec![json!({"id":"trigger","kind":"trigger","data":{"trigger":trigger}}),
            condition("closed", "last_closed", "less_than", 90), json!({"id":"sell","kind":"action","data":{"action":"sell"}})];
        let mut edges = vec![json!({"source":"trigger","target":"closed"})];
        if include_forming {
            nodes.push(condition("forming", "forming", "greater_than", 95));
            edges.push(json!({"source":"closed","target":"forming","branch":"true"}));
            edges.push(json!({"source":"forming","target":"sell","branch":"true"}));
        } else {
            edges.push(json!({"source":"closed","target":"sell","branch":"true"}));
        }
        let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
            "config":{"id":id,"name":id,"strategy_name":id,"strategy_kind":"graph","enabled":false,
                "dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod","approval_policy_version":1,
                "approval_mode":"manual","market_session":"J","signal_timeframe":"1d","allow_overnight":true,
                "auto_sell":true,"stocks":[{"code":code}],"builder_state":{"algorithm":{"graph":{
                    "entryTrigger":trigger,"nodes":nodes,"edges":edges}}}},
            "stocks":[{"code":code}],
            "fills":[{"id":id,"timestamp":now_rfc3339(),"stock_code":code,"side":"BUY","provider":"kiwoom",
                "profile":"prod","account":"10000000","client_intent_id":id,"order_id":id,"submitted_quantity":2,"quantity":2,
                "price":80,"gross_amount":160,"net_amount":160,"remaining_quantity":0,"reconciliation_status":"filled"}]
        })).unwrap();
        // The graph's price operands require a retained C1 source anchor.
        let identity = SourceIdentity { market: "kospi".into(), listing_exchange: "KOSPI".into(), symbol: code.into(),
            venue: "J".into(), tr: "S3_".into(), source_period: "1m".into(), label: "interval_start.v1".into(), price: "trade".into() };
        let source = source_key(&identity);
        let start = instant("2026-11-11T00:00:00Z").timestamp_millis();
        super::super::observation_inputs::fixture_activated(&mut job);
        job.runtime.observation_sources = Some([(source.clone(), identity)].into());
        job.runtime.observation_anchors = Some(Anchors([(source, Anchor {
            first_valid_received_at_ms: start, effective_start_ms: start, source_generation: "fixture".into(),
        })].into()));
        if by_quote {
            let event_at = at - chrono::Duration::seconds(12);
            let received = at - chrono::Duration::seconds(11);
            let event = serde_json::from_value(json!({"kind":"quote_tick","market":"kr","symbol":code,
                "session":"J","source":"fixture","event_at":event_at.to_rfc3339(),"received_at":received.to_rfc3339(),
                "data":{"price":100,"trade_volume":1,"event_epoch":event_at.timestamp(),
                    "recv_ts":received.timestamp_millis(),"local_date":"20261112","timezone":"Asia/Seoul"}})).unwrap();
            event_runtime::accept_runtime_event(&mut job, event).unwrap();
            quote = job.runtime_events.first().cloned();
        }
        workspace.jobs.push(job);
    }
    persistence::save_workspace_file_with_head(root.to_str().unwrap(), &mut workspace).unwrap();
    state.watch_bot.bootstrap(state.clone()).await;
    super::super::history::TEST_CANDLE_NOW.scope(at, async {
        for (id, _, _, by_quote, want) in cases {
            if by_quote {
                state.watch_bot.evaluate_job_event_once(state.clone(), "fixture", "prod", kind, id, quote.as_ref().unwrap()).await.unwrap();
            } else {
                state.watch_bot.evaluate_job_once(state.clone(), "fixture", "prod", kind, id).await.unwrap();
            }
            let snapshot = state.watch_bot.workspace_snapshot("fixture", "prod", kind).await;
            let job = snapshot.jobs.iter().find(|job| job.config.id == id).unwrap();
            let row = &job.stocks[0];
            assert_eq!(row.last_signal_action.as_deref(), Some(want), "{id}: {:?}", row.last_signal_reason);
            if id == "missing" {
                assert_eq!(row.last_signal_reason.as_deref(), Some("필요한 기본 형성 봉이 없습니다"));
            }
            if by_quote {
                assert_eq!(row.last_order_status.as_deref(), Some("stale_candles"));
                assert_eq!(row.last_order_message.as_deref(), Some("형성 중 봉의 원천 수신 시각 만료"));
            }
        }
    }).await;
    assert_eq!(posts.load(Ordering::SeqCst), 0);
    server.abort();
}

#[tokio::test]
async fn stock_forming_v0_to_first_trade_same_ts_and_index_closed_v0() {
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
    let at = instant("2026-11-12T01:05:05Z");
    let mut closed = bar("2026-11-12T01:04:00Z");
    let mut forming = bar("2026-11-12T01:05:00Z");
    closed.volume = 0.;
    forming.volume = 0.;
    let unchanged = [closed, forming];
    let make = |target, forming: Candle| {
        let mut inputs = Inputs::default();
        inputs.add_series(target,"1m", &[closed, forming], [(forming.ts, at.timestamp_millis())].into());
        inputs
    };
    let calls = AtomicUsize::new(0);
    let submit = || async { calls.fetch_add(1, Ordering::SeqCst); Ok(()) };
    super::super::history::TEST_CANDLE_NOW.scope(at, async {
        assert!(send(root.to_str().unwrap(), "005930", "J", &make("self", forming), submit()).await.is_err());
        assert_eq!(calls.load(Ordering::SeqCst), 0);
        let traded = Candle { volume: 1., ..forming };
        send(root.to_str().unwrap(), "005930", "J", &make("self", traded), submit()).await.unwrap();
        send(root.to_str().unwrap(), "005930", "J", &make("kospi", forming), submit()).await.unwrap();
        assert_eq!(calls.load(Ordering::SeqCst), 2);
    }).await;
    assert_eq!([closed, forming], unchanged);
}

/// #161 (R5a R2-N2): in the real `evaluate_job_once` mixed-candle cycle (`primary_forming = true`,
/// so `signal_candles` carries today's forming bar), both `atr_risk` and `volatility_target`
/// sizing MUST read only confirmed bars (`closed_signal_candles`). An extreme forming bar must
/// leave the filled BUY quantity identical to the confirmed-bar formula.
#[tokio::test]
async fn issue_161_mixed_cycle_atr_risk_and_volatility_target_exclude_forming_bar() {
    use super::super::portfolio_risk::{atr_risk_quantity, volatility_target_quantity, MinuteSessionSpan};
    use super::super::*;
    use axum::{Json, Router};
    use crate::c1_preparation::observation::{source_key, Anchor, Anchors, SourceIdentity};
    use serde_json::json;

    let test_temp = root();
    let root = test_temp.path().to_path_buf();
    let at = instant("2026-11-12T01:05:30Z"); // 10:05:30 KST — 20261112 is today's forming bar.

    // 8 confirmed daily bars (all strictly prior to 20261112) with deterministic range and returns.
    let closed_bars: [(&str, f64, f64, f64, f64); 8] = [
        ("20261102", 1000.0, 1020.0, 980.0, 1000.0),
        ("20261103", 1000.0, 1040.0, 990.0, 1020.0),
        ("20261104", 1020.0, 1050.0, 980.0, 995.0),
        ("20261105", 995.0, 1060.0, 990.0, 1040.0),
        ("20261106", 1040.0, 1065.0, 985.0, 1005.0),
        ("20261109", 1005.0, 1055.0, 975.0, 1035.0),
        ("20261110", 1035.0, 1070.0, 985.0, 1010.0),
        ("20261111", 1010.0, 1060.0, 980.0, 1045.0),
    ];
    let closed_candles: Vec<Candle> = closed_bars.iter().enumerate()
        .map(|(i, (_, o, h, l, c))| Candle::new(i as i64 * 86_400, *o, *h, *l, *c, 100.0))
        .collect();
    let expected_atr = atr_risk_quantity(&closed_candles, 10_000_000, 1.0, 3, 2.0, WatchBotMoney::KRW).unwrap();
    let expected_vol = volatility_target_quantity(&closed_candles, expected_atr, "1d", 15.0, 3, 1.0, MinuteSessionSpan::Regular).unwrap().quantity;
    assert!(expected_vol > 0 && expected_vol < expected_atr, "volatility scaling must be active: {expected_atr} -> {expected_vol}");

    // Verify that leaking the extreme forming bar WOULD change both formulas.
    let extreme_forming = ("20261112", 1045.0, 5000.0, 100.0, 3000.0);
    let normal_forming = ("20261112", 1045.0, 1060.0, 1030.0, 1050.0);
    let mut polluted = closed_candles.clone();
    polluted.push(Candle::new(8 * 86_400, extreme_forming.1, extreme_forming.2, extreme_forming.3, extreme_forming.4, 100.0));
    let leaked_atr = atr_risk_quantity(&polluted, 10_000_000, 1.0, 3, 2.0, WatchBotMoney::KRW).unwrap();
    let leaked_vol = volatility_target_quantity(&polluted, expected_atr, "1d", 15.0, 3, 1.0, MinuteSessionSpan::Regular).unwrap().quantity;
    assert_ne!(leaked_atr, expected_atr, "extreme forming bar must perturb ATR if leaked");
    assert_ne!(leaked_vol, expected_vol, "extreme forming bar must perturb volatility_target if leaked");

    // 005930 gets normal forming bar; 000660 gets extreme forming bar (live quote stays 1000 for both).
    let app = Router::new().fallback(move |request: axum::extract::Request| {
        let closed_bars = closed_bars;
        async move {
            Json(match request.uri().path() {
                "/api/markets/realtime/prices" => json!({"quotes": (["005930", "000660"].map(|code|
                    json!({"code": code, "price": 1000, "recv_ts": Utc::now().timestamp_millis()})))}),
                path if path.starts_with("/internal/candle-ingestion/history-cache/") => {
                    let code = path.rsplit('/').next().unwrap();
                    let url = reqwest::Url::parse(&format!("http://fixture{}", request.uri())).unwrap();
                    let query: std::collections::HashMap<_, _> = url.query_pairs().into_owned().collect();
                    let forming = if code == "000660" { extreme_forming } else { normal_forming };
                    let mut rows = vec![forming];
                    rows.extend(closed_bars.iter().rev().copied());
                    let rows = rows.into_iter()
                        .filter(|(date, ..)| (query["from"].as_str()..=query["to"].as_str()).contains(date))
                        .map(|(date, o, h, l, c)| json!({"stck_bsop_date": date, "stck_oprc": o, "stck_hgpr": h,
                            "stck_lwpr": l, "stck_clpr": c, "acml_vol": 100}))
                        .collect::<Vec<_>>();
                    json!({"rt_cd": "0", "output2": rows})
                }
                _ => json!({}),
            })
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
    let mut workspace = empty_workspace("fixture", "prod", kind);
    workspace.kill_switch = false;

    let cases = [
        ("atr-normal", "005930", false, expected_atr),
        ("atr-extreme", "000660", false, expected_atr),
        ("vol-normal", "005930", true, expected_vol),
        ("vol-extreme", "000660", true, expected_vol),
    ];
    for (id, code, with_vol, _) in cases {
        let mut risk = json!({});
        if with_vol {
            risk["volatilityTarget"] = json!({"enabled": true, "targetAnnualPct": 15, "lookbackBars": 3, "maxScale": 1});
        }
        // Mixed graph: references BOTH `last_closed` AND `forming` so `primary_forming == true`
        // and `signal_candles` keeps today's forming bar (20261112) alongside closed bars.
        let builder_state = json!({
            "positionSizing": {"enabled": true, "basis": "atr_risk", "value": 1, "atrPeriod": 3, "atrMultiplier": 2},
            "risk": risk,
            "algorithm": {"graph": {"entryTrigger": "bar_close", "nodes": [
                {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                {"id": "closed", "kind": "condition", "data": {"left_type": "price", "left_price_field": "close",
                    "operator": "greater_than", "right_type": "value", "right_value": 900, "candle_reference": "last_closed"}},
                {"id": "forming", "kind": "condition", "data": {"left_type": "price", "left_price_field": "close",
                    "operator": "greater_than", "right_type": "value", "right_value": 900, "candle_reference": "forming"}},
                {"id": "buy", "kind": "action", "data": {"action": "buy"}}
            ], "edges": [
                {"source": "trigger", "target": "closed"},
                {"source": "closed", "target": "forming", "branch": "true"},
                {"source": "forming", "target": "buy", "branch": "true"}
            ]}}
        });
        let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
            "config": {"id": id, "name": id, "strategy_name": id, "strategy_kind": "graph", "enabled": true,
                "dry_run": true, "execution_provider": "kiwoom", "execution_profile": "prod", "approval_policy_version": 1,
                "approval_mode": "auto", "market_session": "J", "signal_timeframe": "1d", "allow_overnight": true,
                "auto_sell": true, "cooldown_seconds": 0, "commission_rate_pct": 0.0, "tax_rate_pct": 0.0,
                "quantity_per_trade": null, "stocks": [{"code": code}], "builder_state": builder_state},
            "stocks": [{"code": code}],
            "performance": {"cash_balance": 10_000_000u64, "initial_capital": 10_000_000u64, "current_equity": 10_000_000u64}
        })).unwrap();
        let identity = SourceIdentity { market: "kospi".into(), listing_exchange: "KOSPI".into(), symbol: code.into(),
            venue: "J".into(), tr: "S3_".into(), source_period: "1m".into(), label: "interval_start.v1".into(), price: "trade".into() };
        let source = source_key(&identity);
        let start = instant("2026-11-11T00:00:00Z").timestamp_millis();
        super::super::observation_inputs::fixture_activated(&mut job);
        job.runtime.observation_sources = Some([(source.clone(), identity)].into());
        job.runtime.observation_anchors = Some(Anchors([(source, Anchor {
            first_valid_received_at_ms: start, effective_start_ms: start, source_generation: "fixture".into(),
        })].into()));
        workspace.jobs.push(job);
    }
    install_fixture_workspace(&state.watch_bot, workspace).await;
    super::super::history::TEST_CANDLE_NOW.scope(at, async {
        for (id, code, _, want_qty) in cases {
            state.watch_bot.evaluate_job_once(state.clone(), "fixture", "prod", kind, id).await.unwrap();
            let snapshot = state.watch_bot.workspace_snapshot("fixture", "prod", kind).await;
            let job = snapshot.jobs.iter().find(|j| j.config.id == id).unwrap();
            let row = &job.stocks[0];
            assert_eq!(row.last_signal_action.as_deref(), Some("BUY"), "{id}: {:?}", row.last_signal_reason);
            let filled: u64 = job.fills.iter().filter(|f| f.stock_code == code && f.side == "BUY").map(|f| f.quantity).sum();
            assert_eq!(
                filled, want_qty,
                "{id} must size from confirmed bars only (got {filled}, want {want_qty}; status={:?}, msg={:?}, err={:?})",
                row.last_order_status, row.last_order_message, job.runtime.last_error
            );
        }
    }).await;
    server.abort();
}
