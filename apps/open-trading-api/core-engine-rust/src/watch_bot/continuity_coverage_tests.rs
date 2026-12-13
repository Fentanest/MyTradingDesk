use super::*;
use crate::series_fetch::freshness::{FeedContinuity, MinuteAdvanceError, MinuteContinuity, MinuteCoordinate};
use axum::{
    http::{Method, StatusCode},
    Json, Router,
};
use chrono::{DateTime, TimeZone};
use serde_json::{json, Value};
use std::sync::atomic::{AtomicI64, AtomicUsize, Ordering};

fn instant(value: &str) -> DateTime<Utc> {
    value.parse().unwrap()
}

fn coordinate() -> MinuteCoordinate {
    crate::series_fetch::minute_coordinate("005930", "kospi", "J").unwrap()
}

fn wire_status(start: i64, end: i64) -> Value {
    let time = |at| Utc.timestamp_opt(at, 0).single().unwrap().to_rfc3339();
    let sink = json!({"market":"kr","listing_exchange":"kospi","symbol":"005930","feed_axis":"krx",
        "provider":"kis","tr":"H0STCNT0","channel":"trade"});
    json!({"facts":{"schema_version":1,"observed_at_unix_ms":(end+1)*1000,"complete":true,
        "registrations_complete":true,"internal_discard_tracking_complete":true,
        "registrations":[{"sink":sink,"owner_id":"owner","generation_id":"epoch","registration_revision":1,
          "apply_state":"confirmed","confirmed_at":time(start-60),"discard_count":7,"ended_at":null}],
        "generations":[{"generation_id":"epoch","ended_at":null,"last_read_at":time(end),"discard_count":4}]},
        "boundaries":[{"minute_end_utc":end,"emitted_at":time(end),"owner_id":"owner","sink":sink,
          "state":"emitted","observed_trade":false}],"overflow":[],"unserved":[],"demand":"ok"})
}

fn wire_fields(wire: &Value) -> HashMap<String, String> {
    [
        ("subscription_facts", wire["facts"].to_string()),
        ("minute_boundaries", wire["boundaries"].to_string()),
        ("demand_overflow_tuples", wire["overflow"].to_string()),
        ("demand_unserved_tuples", wire["unserved"].to_string()),
        ("demand_overflow_list_complete", "true".into()),
        ("bot_demand_state", wire["demand"].as_str().unwrap().into()),
    ]
    .into_iter()
    .map(|(key, value)| (key.into(), value))
    .collect()
}

#[test]
fn minute_proofs_reject_the_ten_missing_or_conflicting_facts() {
    let at = instant("2026-11-12T00:01:02Z");
    let end = at.timestamp() - 2;
    let start = end - 60;
    let coord = coordinate();
    let confirmed = wire_status(start, end);
    let facts = FeedContinuity::from_status(&wire_fields(&confirmed)).unwrap();
    let baseline = facts.baseline(&coord, at).unwrap();
    let seeded = MinuteContinuity::after_repair(start, baseline.clone(), baseline.clone()).unwrap();
    let observed = |_: i64, _: &str, _: &str| Some(false);
    for (pointer, value) in [
        (
            "/facts/registrations/0/confirmed_at",
            json!(Utc.timestamp_opt(start + 30, 0).single().unwrap()),
        ),
        ("/boundaries/0/state", json!("flush_failed")),
        ("/boundaries/0/observed_trade", json!(true)),
        ("/facts/registrations/0/discard_count", json!(8)),
        ("/facts/internal_discard_tracking_complete", json!(false)),
        ("/boundaries/0/minute_end_utc", json!(end + 60)),
        (
            "/facts/generations/0/last_read_at",
            json!(Utc.timestamp_opt(end - 1, 0).single().unwrap()),
        ),
        ("/facts/observed_at_unix_ms", json!((end - 1) * 1000)),
    ] {
        let mut bad = confirmed.clone();
        *bad.pointer_mut(pointer).unwrap() = value;
        let mut cursor = seeded.clone();
        let approved = FeedContinuity::from_status(&wire_fields(&bad))
            .and_then(|facts| cursor.advance(&coord, &facts, end, at, observed).ok());
        assert!(approved.is_none(), "{pointer}");
        assert_eq!(cursor.verified_no_trade_through, start);
    }
    let mut bad = confirmed.clone();
    bad["facts"]["registrations"][0]["discard_count"] = json!(8);
    let changed = FeedContinuity::from_status(&wire_fields(&bad))
        .unwrap()
        .baseline(&coord, at)
        .unwrap();
    assert!(
        MinuteContinuity::after_repair(start, baseline.clone(), changed).is_none(),
        "discard during repair"
    );
    assert!(
        MinuteContinuity::after_repair(0, baseline.clone(), baseline).is_none(),
        "repair did not complete"
    );

    let mut pending = confirmed.clone();
    pending["boundaries"] = wire_status(start, start)["boundaries"].clone();
    let check = |wire: &Value| seeded.clone().advance(&coord,
        &FeedContinuity::from_status(&wire_fields(wire)).unwrap(), end, at, observed);
    assert_eq!(check(&pending), Err(MinuteAdvanceError::BoundaryPending));
    let mut other = confirmed["boundaries"][0].clone();
    other["sink"]["symbol"] = json!("000660");
    pending["boundaries"].as_array_mut().unwrap().push(other);
    assert_eq!(check(&pending), Err(MinuteAdvanceError::Unverified), "the clock already published the minute");
}

struct EnvGuard(&'static str, Option<std::ffi::OsString>);
impl EnvGuard {
    fn set(key: &'static str, value: impl AsRef<std::ffi::OsStr>) -> Self {
        let previous = std::env::var_os(key);
        std::env::set_var(key, value);
        Self(key, previous)
    }
}

#[derive(Clone, Copy, Debug)]
enum FailurePath {
    Reconnect,
    TokenRejected,
    CoordinatorRestart,
    Discard,
    MissingSubscription,
    Overflow,
    FlushFailed,
    EmptyRepair,
    RateLimited,
    SessionTransition,
    Delayed,
    QuietShard,
}

impl FailurePath {
    fn alter_wire(self, wire: &mut Value, end: i64) {
        match self {
            Self::Reconnect => {
                wire["facts"]["registrations"][0]["generation_id"] = json!("next");
                wire["facts"]["generations"][0]["generation_id"] = json!("next");
            }
            Self::TokenRejected => {
                wire["facts"]["registrations"][0]["apply_state"] = json!("failed")
            }
            Self::MissingSubscription => wire["facts"]["registrations"] = json!([]),
            Self::Discard => wire["facts"]["generations"][0]["discard_count"] = json!(5),
            Self::Overflow => {
                wire["overflow"] = json!([{"market":"kr","confirmed_listing":"kospi",
                "market_session":"j","symbol":"005930","tier":"live_required"}])
            }
            Self::FlushFailed => wire["boundaries"][0]["state"] = json!("flush_failed"),
            Self::EmptyRepair => wire["boundaries"][0]["observed_trade"] = json!(true),
            Self::SessionTransition => {
                wire["facts"]["registrations"][0]["sink"]["feed_axis"] = json!("nxt")
            }
            Self::QuietShard => {
                wire["facts"]["generations"][0]["last_read_at"] =
                    json!(Utc.timestamp_opt(end - 1, 0).single().unwrap())
            }
            Self::Delayed | Self::CoordinatorRestart | Self::RateLimited => {
                wire["facts"]["observed_at_unix_ms"] = json!((end - 1) * 1000)
            }
        }
    }
}
impl Drop for EnvGuard {
    fn drop(&mut self) {
        if let Some(value) = &self.1 {
            std::env::set_var(self.0, value);
        } else {
            std::env::remove_var(self.0);
        }
    }
}

#[tokio::test(start_paused = true)]
async fn consecutive_two_no_trade_minutes_advance_without_rest_and_block_on_gaps_or_skewed_snapshots(
) {
    live_minute_scenario(None).await;
}

#[tokio::test(start_paused = true)]
async fn twelve_failure_paths_block_then_recover_on_real_evidence() {
    use FailurePath::*;
    for fault in [
        Reconnect,
        TokenRejected,
        CoordinatorRestart,
        Discard,
        MissingSubscription,
        Overflow,
        FlushFailed,
        EmptyRepair,
        RateLimited,
        SessionTransition,
        Delayed,
        QuietShard,
    ] {
        live_minute_scenario(Some(fault)).await;
    }
}

/// WTS #109: with the clock paused, only an explicit virtual advance may pass
/// the product's real 3 s deadline. The fixture announces the status request
/// and then holds the answer, so the wall clock cannot end the wait and the
/// `Err("continuity_status_deadline")` below proves the deadline is still the
/// exact contract `minute_readiness` hands to `feed_continuity`.
#[tokio::test(start_paused = true)]
async fn readiness_status_deadline_still_expires_exactly_at_the_product_deadline() {
    use crate::candle_expectations::tests::ordinary;

    let _consent = tests::MockLiveConsent::enable();
    let _account = EnvGuard::set("KIWOOM_PROD_ACCOUNT", "10000000");
    let _batch = EnvGuard::set(
        "MARKET_CANDLE_BATCH_POLICY_JSON",
        r#"{"revision":"fixture","max_codes":10,"max_bars":30,"max_body_bytes":4096,"max_response_bytes":65536,"timeout_ms":1000,"concurrency":1}"#,
    );
    let start = instant("2026-11-12T00:00:00Z");
    let test_temp = crate::test_temp::TestTempDir::new("wts109-deadline");
    let root = test_temp.path().to_path_buf();
    crate::wts_calendar::write_fixture(&root, vec![ordinary("kr", "krx", start.date_naive())]);
    let seen = Arc::new(AtomicUsize::new(0));
    let app = Router::new().fallback({
        let seen = seen.clone();
        move |request: axum::extract::Request| {
            let seen = seen.clone();
            async move {
                let response = match request.uri().path() {
                    "/api/markets/realtime/status" => {
                        // The real clock must not end this wait; only the paused
                        // virtual clock may expire the product deadline.
                        seen.fetch_add(1, Ordering::SeqCst);
                        std::future::pending::<()>().await;
                        unreachable!()
                    }
                    "/api/markets/realtime/candles/batch" => {
                        assert_eq!(request.method(), Method::POST);
                        let raw =
                            axum::body::to_bytes(request.into_body(), 65536).await.unwrap();
                        let frame: Value = serde_json::from_slice(&raw).unwrap();
                        json!({"schema_version":1,"capability_revision":"fixture","venue":frame["venue"],
                            "market_session":frame["market_session"],"as_of":frame["as_of"],
                            "trading_date":frame["trading_date"],
                            "results":[{"code":"005930","status":"empty","bars":[]}]})
                    }
                    _ => json!({}),
                };
                (StatusCode::OK, Json(response))
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let root_text = root.to_str().unwrap();
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let scope = cycle::ObservationScope {
        data_root: root_text,
        user_id: "fixture",
        mode: "prod",
        workspace_kind: WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        job_id: "coverage",
    };
    let at = start + chrono::Duration::seconds(1);
    let listing = [("005930".into(), "kospi")].into();
    let codes = vec!["005930".into()];
    let feed = drive_while_paused(crate::series_fetch::fetch_scoped_feed_minute_batch(
        &state, &codes, "J", at, &listing,
    ))
    .await;
    let deadline = tokio::time::Instant::now() + std::time::Duration::from_secs(3);
    let coord = coordinate();
    let readiness = state.watch_bot.minute_readiness(
        &state,
        &scope,
        &coord,
        feed.get("005930"),
        history::MinuteEvaluation {
            at,
            deadline,
            wake_on_repair: false,
        },
    );
    tokio::pin!(readiness);
    let watchdog = std::time::Instant::now() + std::time::Duration::from_secs(30);
    let mut advanced = false;
    let result = loop {
        tokio::select! {
            biased;
            result = &mut readiness => break result,
            _ = tokio::task::yield_now() => {
                assert!(
                    std::time::Instant::now() < watchdog,
                    "readiness never consumed the held status response"
                );
                if !advanced && seen.load(Ordering::SeqCst) > 0 {
                    advanced = true;
                    tokio::time::advance(
                        std::time::Duration::from_secs(3) + std::time::Duration::from_millis(1),
                    )
                    .await;
                }
            }
        }
    };
    assert!(advanced, "fixture never received the status request");
    assert_eq!(
        result.err(),
        Some("continuity_status_deadline".to_string()),
        "the product deadline must still expire on virtual time alone"
    );
    server.abort();
}

async fn evaluate_wakeup(
    state: &Arc<crate::state::EngineState>,
    scope: &cycle::ObservationScope<'_>,
    event: WatchBotRuntimeEventEnvelope,
    at: DateTime<Utc>,
) -> WatchBotWorkspaceFile {
    let manager = &state.watch_bot;
    let mut queue = event_runtime::RuntimeEventQueue::default();
    queue.push(event).unwrap();
    manager
        .accept_job_runtime_event(
            scope.data_root,
            scope.user_id,
            scope.mode,
            scope.workspace_kind,
            scope.job_id,
            queue.pop().unwrap(),
        )
        .await
        .unwrap();
    let snapshot = manager
        .workspace_snapshot(scope.user_id, scope.mode, scope.workspace_kind)
        .await;
    let event = event_runtime::next_pending_runtime_event(&snapshot.jobs[0]).unwrap();
    history::TEST_CANDLE_NOW
        .scope(
            at,
            manager.evaluate_job_event_once(
                state.clone(),
                scope.user_id,
                scope.mode,
                scope.workspace_kind,
                scope.job_id,
                &event,
            ),
        )
        .await
        .unwrap();
    let saved = manager
        .workspace_snapshot(scope.user_id, scope.mode, scope.workspace_kind)
        .await;
    assert!(saved.jobs[0]
        .runtime_events
        .iter()
        .any(|record| record.dedupe_key == event.dedupe_key && record.status == "processed"));
    saved
}

/// Drives a future on the paused current-thread clock (WTS #109).
///
/// With `start_paused = true`, an idle park while loopback I/O is in flight
/// auto-advances virtual time to the next pending timer, so the product's real
/// 3 s / 1 s deadlines could expire although the fixture answers immediately.
/// Keeping the future runnable through `yield_now` means the scheduler only
/// parks with a zero timeout: loopback I/O keeps progressing but virtual time
/// never moves. The std-clock bound is a hang watchdog only; no assertion
/// depends on it.
async fn drive_while_paused<F: std::future::Future>(future: F) -> F::Output {
    tokio::pin!(future);
    let watchdog = std::time::Instant::now() + std::time::Duration::from_secs(30);
    loop {
        tokio::select! {
            biased;
            result = &mut future => return result,
            _ = tokio::task::yield_now() => {
                std::thread::yield_now();
                assert!(
                    std::time::Instant::now() < watchdog,
                    "real-time watchdog expired while driving paused loopback I/O"
                );
            }
        }
    }
}

async fn live_minute_scenario(fault: Option<FailurePath>) {
    use crate::candle_expectations::{
        tests::{entry, ordinary},
        CalendarState, SlotOutcome,
    };

    let _consent = tests::MockLiveConsent::enable();
    let _account = EnvGuard::set("KIWOOM_PROD_ACCOUNT", "10000000");
    let _batch = EnvGuard::set(
        "MARKET_CANDLE_BATCH_POLICY_JSON",
        r#"{"revision":"fixture","max_codes":10,"max_bars":30,"max_body_bytes":4096,"max_response_bytes":65536,"timeout_ms":1000,"concurrency":1}"#,
    );
    let start = instant("2026-11-12T00:00:00Z");
    let date = start.date_naive();
    let previous = date.pred_opt().unwrap();
    let test_temp = crate::test_temp::TestTempDir::new("w8b-continuity");
    let root = test_temp.path().to_path_buf();
    crate::wts_calendar::write_fixture(
        &root,
        vec![
            ordinary("kr", "krx", previous),
            ordinary("kr", "krx", date),
            entry("kr", "nxt", previous, CalendarState::ConfirmedClosed),
            entry("kr", "nxt", date, CalendarState::ConfirmedClosed),
        ],
    );
    let keyfile = root.join("fixture-key");
    std::fs::write(&keyfile, [b'k'; 64]).unwrap();
    let _key = EnvGuard::set("FILL_STREAM_SECRET_FILE", keyfile);
    let root_text = root.to_str().unwrap();
    let engine = crate::history_cache::expectation_engine(root_text).unwrap();
    let SlotOutcome::Available { slots, .. } = engine.expected_slots("J", previous, "1m").unwrap()
    else {
        panic!("fixture closed")
    };
    let prior = slots.last().unwrap().ts;
    let prior_label = Utc
        .timestamp_opt(prior, 0)
        .single()
        .unwrap()
        .with_timezone(&chrono_tz::Asia::Seoul)
        .format("%H%M%S")
        .to_string();
    let now = Arc::new(AtomicI64::new(start.timestamp() + 1));
    let rest = Arc::new(AtomicUsize::new(0));
    let orders = Arc::new(AtomicUsize::new(0));
    let skew = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let boundary_pending = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let discard_during_repair = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let app = Router::new().fallback({
        let (now, rest, orders, skew) = (now.clone(), rest.clone(), orders.clone(), skew.clone());
        let boundary_pending = boundary_pending.clone();
        let discard_during_repair = discard_during_repair.clone();
        move |request: axum::extract::Request| {
            let (now, rest, orders, skew, prior_label) = (now.clone(), rest.clone(), orders.clone(), skew.clone(), prior_label.clone());
            let boundary_pending = boundary_pending.clone();
            let discard_during_repair = discard_during_repair.clone();
            async move {
                let at = now.load(Ordering::SeqCst);
                let end = at.div_euclid(60)*60;
                let response = match request.uri().path() {
                    "/api/markets/realtime/status" => {
                        let mut wire = wire_status(start.timestamp(), end);
                        if boundary_pending.load(Ordering::SeqCst) {
                            wire["boundaries"] = wire_status(start.timestamp(), end - 60)["boundaries"].clone();
                        }
                        if at > start.timestamp()+1 && matches!(fault, Some(FailurePath::Reconnect)) {
                            FailurePath::Reconnect.alter_wire(&mut wire, end);
                        }
                        if skew.load(Ordering::SeqCst) {
                            fault.unwrap_or(FailurePath::Delayed).alter_wire(&mut wire, end);
                        }
                        if discard_during_repair.load(Ordering::SeqCst) {
                            wire["facts"]["generations"][0]["discard_count"] = json!(6);
                        }
                        json!({"configured":true,"reachable":true,"status":wire_fields(&wire)})
                    }
                    "/api/markets/realtime/candles/batch" => {
                        assert_eq!(request.method(), Method::POST);
                        let raw = axum::body::to_bytes(request.into_body(), 65536).await.unwrap();
                        let frame: Value = serde_json::from_slice(&raw).unwrap();
                        assert_eq!(frame["listings"]["005930"], "kospi");
                        assert_eq!(frame["venue"], "krx");
                        json!({"schema_version":1,"capability_revision":"fixture","venue":frame["venue"],"market_session":frame["market_session"],
                            "as_of":frame["as_of"],"trading_date":frame["trading_date"],"results":[{"code":"005930","status":"empty","bars":[]}]})
                    }
                    "/internal/candle-ingestion/history-cache/005930" => {
                        rest.fetch_add(1, Ordering::SeqCst);
                        if skew.load(Ordering::SeqCst) {
                            match fault {
                                Some(FailurePath::Discard) => discard_during_repair.store(true, Ordering::SeqCst),
                                Some(FailurePath::EmptyRepair) => return (StatusCode::OK, Json(json!({"rt_cd":"0","output2":[]}))),
                                Some(FailurePath::RateLimited) => return (StatusCode::TOO_MANY_REQUESTS, Json(json!({}))),
                                _ => return (StatusCode::BAD_GATEWAY, Json(json!({}))),
                            }
                        }
                        let url = reqwest::Url::parse(&format!("http://fixture{}", request.uri())).unwrap();
                        let query: HashMap<_, _> = url.query_pairs().into_owned().collect();
                        assert_eq!(query["axis"], "J");
                        let row_date = if query["to"] == "20261111" { "20261111" } else { "20261112" };
                        let time = if row_date == "20261111" { prior_label.as_str() } else { "085900" };
                        json!({"rt_cd":"0","output2":[{"stck_bsop_date":row_date,"stck_cntg_hour":time,
                            "stck_oprc":100,"stck_hgpr":101,"stck_lwpr":99,"stck_prpr":100,"cntg_vol":10}]})
                    }
                    "/api/markets/realtime/prices" => json!({"quotes":[{"code":"005930","price":90,"recv_ts":Utc::now().timestamp_millis()}]}),
                    "/api/domestic-stock/account/holdings" => json!({"data":[{"stock_code":"005930","quantity":2,
                        "avg_price":100,"current_price":90,"eval_amount":180}]}),
                    "/api/domestic-stock/account/balance" => json!({"data":{"deposit":1000,"settlement_deposit":1000,
                        "total_eval":1180,"purchase_amount":200,"eval_amount":180}}),
                    "/api/domestic-stock/order/pending" | "/api/domestic-stock/order/history" => json!({"data":{"orders":[]}}),
                    "/internal/watch-bot/order" => {
                        orders.fetch_add(1, Ordering::SeqCst);
                        let (parts, body) = request.into_parts();
                        let raw = axum::body::to_bytes(body, 65536).await.unwrap();
                        let signature = parts.headers["X-Order-Input-Signature"].to_str().unwrap();
                        assert!(crate::order_execution_window::verify_gateway_order_input(&raw, signature).unwrap());
                        let body: Value = serde_json::from_slice(&raw).unwrap();
                        assert_eq!(body["order"]["action"], "SELL");
                        assert_eq!(body["input_valid_until_utc"], end+60);
                        json!({"sent":false,"blocked":true,"code":"order_input_expired","message":"fixture: never egress",
                            "status":"error","phase":"admission_rejected"})
                    }
                    _ => json!({}),
                };
                (StatusCode::OK, Json(response))
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
    let scope = cycle::ObservationScope {
        data_root: root_text,
        user_id: "fixture",
        mode: "prod",
        workspace_kind: kind,
        job_id: "coverage",
    };
    let mut workspace = empty_workspace(scope.user_id, scope.mode, scope.workspace_kind);
    workspace.kill_switch = false;
    let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
        "config":{"id":"coverage","name":"fixture","strategy_name":"fixture","strategy_kind":"graph",
            "enabled":false,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod","approval_policy_version":1,
            "approval_mode":"automatic","market_session":"J","signal_timeframe":"1m","allow_overnight":true,
            "cooldown_seconds":0,"auto_sell":true,"stocks":[{"code":"005930","exchange_name":"KOSPI"}],
            "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
              {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
              {"id":"sell","kind":"action","data":{"action":"sell"}}],"edges":[{"source":"trigger","target":"sell"}]}}}},
        "stocks":[{"code":"005930"}],"fills":[{"id":"owned","timestamp":now_rfc3339(),"stock_code":"005930","side":"BUY",
            "provider":"kiwoom","profile":"prod","account":"10000000","client_intent_id":"owned","order_id":"1111111",
            "submitted_quantity":2,"quantity":2,"price":100,"gross_amount":200,"net_amount":200,
            "remaining_quantity":0,"reconciliation_status":"filled"}]
    })).unwrap();
    observation_inputs::fixture_activated(&mut job);
    workspace.jobs.push(job);
    persistence::save_workspace_file_with_head(root_text, &mut workspace).unwrap();
    state.watch_bot.bootstrap(state.clone()).await;
    let (sender, mut repair_wakeups) = tokio::sync::mpsc::channel(4);
    state.watch_bot.event_senders.lock().await.insert(
        runtime_key(scope.user_id, scope.mode, kind, scope.job_id),
        RuntimeEventIngress {
            sender,
            saturations: Arc::new(std::sync::atomic::AtomicU64::new(0)),
        },
    );
    let key = history::coordinate(root_text, "005930", "self", "1m", "J").unwrap();
    let warm = crate::history_cache::Request {
        key,
        from: previous,
        to: previous,
        as_of: start,
        min_bars: 1,
    };
    let warmed = drive_while_paused(crate::history_cache::fetch_for_watch_bot(&state, &warm, None))
        .await
        .unwrap();
    assert!(warmed.verified && warmed.bars.iter().any(|row| row.candle.ts == prior));
    let listing = [("005930".into(), "kospi")].into();
    let codes = vec!["005930".into()];
    let at = start + chrono::Duration::seconds(1);
    let feed = drive_while_paused(crate::series_fetch::fetch_scoped_feed_minute_batch(
        &state, &codes, "J", at, &listing,
    ))
    .await;
    drive_while_paused(history::TEST_CANDLE_NOW.scope(
        at,
        state.watch_bot.minute_readiness(
            &state,
            &scope,
            &coordinate(),
            feed.get("005930"),
            history::MinuteEvaluation {
                at,
                deadline: tokio::time::Instant::now() + std::time::Duration::from_secs(3),
                wake_on_repair: true,
            },
        ),
    ))
    .await
    .unwrap()
    .unwrap();
    let initial_wakeup = repair_wakeups.try_recv().unwrap();
    assert_eq!(initial_wakeup.source, event_runtime::REPAIR_WAKEUP);
    assert_eq!(initial_wakeup.event_at, start.to_rfc3339());
    let seed_calls = rest.load(Ordering::SeqCst);
    if let Some(fault) = fault {
        for (minute, fault_active, expected_posts) in [(1, true, 0), (2, false, 0), (3, false, 1)] {
            let at = start + chrono::Duration::seconds(minute * 60 + 1);
            now.store(at.timestamp(), Ordering::SeqCst);
            skew.store(fault_active, Ordering::SeqCst);
            let wakeup = event_runtime::continuity_wakeup(
                event_runtime::MINUTE_WAKEUP,
                "kr",
                "J",
                "005930",
                at.timestamp() - 1,
                at,
            )
            .unwrap();
            let saved = drive_while_paused(evaluate_wakeup(&state, &scope, wakeup, at)).await;
            let row = &saved.jobs[0].stocks[0];
            assert_eq!(
                orders.load(Ordering::SeqCst),
                expected_posts,
                "{fault:?} minute {minute}: {:?} / {:?}",
                row.last_signal_reason,
                row.last_order_message
            );
            if minute != 3 {
                assert_eq!(
                    row.last_signal_action.as_deref(),
                    Some("HOLD"),
                    "{fault:?} minute {minute}"
                );
            }
            if minute == 1 && matches!(fault, FailurePath::RateLimited) {
                assert!(row
                    .last_signal_reason
                    .as_deref()
                    .unwrap()
                    .contains("minute_repair_rate_limited"));
            }
            if minute == 1 && matches!(fault, FailurePath::Discard) {
                assert!(row
                    .last_signal_reason
                    .as_deref()
                    .unwrap()
                    .contains("continuity_repair_generation_or_discards_changed"));
                assert!(discard_during_repair.load(Ordering::SeqCst));
            }
            if minute == 2 {
                let repaired = repair_wakeups.try_recv().unwrap();
                assert_eq!(repaired.source, event_runtime::REPAIR_WAKEUP);
                assert_eq!(
                    repaired.event_at,
                    (at - chrono::Duration::seconds(1)).to_rfc3339()
                );
                drive_while_paused(evaluate_wakeup(&state, &scope, repaired, at)).await;
                assert_eq!(
                    orders.load(Ordering::SeqCst),
                    0,
                    "{fault:?}: repair wake-up granted freshness"
                );
            }
        }
        assert!(
            rest.load(Ordering::SeqCst) > seed_calls,
            "{fault:?}: no repair attempted"
        );
        let retained = crate::history_cache::warmed_watch_minute_history(root_text, &warm).unwrap();
        assert_eq!(
            retained.bars.iter().map(|r| r.candle).collect::<Vec<_>>(),
            warmed.bars.iter().map(|r| r.candle).collect::<Vec<_>>()
        );
        server.abort();
        return;
    }
    let mut frontiers = Vec::new();
    for (minute, expected_posts) in [(1, 1), (2, 2)] {
        let at = start + chrono::Duration::seconds(minute * 60 + 1);
        now.store(at.timestamp(), Ordering::SeqCst);
        if minute == 2 {
            boundary_pending.store(true, Ordering::SeqCst);
            drive_while_paused(history::TEST_CANDLE_NOW.scope(
                at,
                state.watch_bot.evaluate_job_once(
                    state.clone(), scope.user_id, scope.mode, kind, scope.job_id,
                ),
            ))
            .await
            .unwrap();
            let saved = state.watch_bot.workspace_snapshot(scope.user_id, scope.mode, kind).await;
            let row = &saved.jobs[0].stocks[0];
            assert_eq!(row.last_signal_action.as_deref(), Some("HOLD"));
            assert_eq!(row.last_signal_reason.as_deref(), Some("분봉 마감 확인 대기"));
            assert_eq!(rest.load(Ordering::SeqCst), seed_calls, "pending boundary caused REST");
            assert_eq!(orders.load(Ordering::SeqCst), 1, "pending boundary allowed POST");
            let key = runtime_key(scope.user_id, scope.mode, kind, scope.job_id);
            let cell = state.watch_bot.minute_history.lock().await[&(key, coordinate())].clone();
            let retained = cell.lock().await;
            let ready = retained.ready.as_ref().unwrap();
            assert_eq!(ready.repaired_through, start.timestamp());
            assert_eq!(ready.verified_no_trade_through, start.timestamp() + 60);
            drop(retained);
            boundary_pending.store(false, Ordering::SeqCst);
            let published_at = at + chrono::Duration::seconds(1);
            now.store(published_at.timestamp(), Ordering::SeqCst);
            let wakeup = event_runtime::continuity_wakeup(event_runtime::MINUTE_WAKEUP, "kr", "J",
                "005930", at.timestamp() - 1, published_at).unwrap();
            drive_while_paused(evaluate_wakeup(&state, &scope, wakeup, published_at)).await;
        } else {
            drive_while_paused(history::TEST_CANDLE_NOW.scope(
                at,
                state.watch_bot.evaluate_job_once(
                    state.clone(),
                    scope.user_id,
                    scope.mode,
                    kind,
                    scope.job_id,
                ),
            ))
            .await
            .unwrap();
        }
        let saved = state
            .watch_bot
            .workspace_snapshot(scope.user_id, scope.mode, kind)
            .await;
        assert_eq!(
            orders.load(Ordering::SeqCst),
            expected_posts,
            "minute {minute}: {:?}",
            saved.jobs[0].stocks[0].last_order_message
        );
        assert_eq!(
            rest.load(Ordering::SeqCst),
            seed_calls,
            "certified empty minute re-read REST"
        );
        let key = runtime_key(scope.user_id, scope.mode, kind, scope.job_id);
        let cell = state.watch_bot.minute_history.lock().await[&(key, coordinate())].clone();
        let snapshot = cell.lock().await;
        let ready = snapshot.ready.as_ref().unwrap();
        frontiers.push((ready.repaired_through, ready.verified_no_trade_through));
    }
    assert_eq!(
        frontiers,
        [
            (start.timestamp(), start.timestamp() + 60),
            (start.timestamp(), start.timestamp() + 120)
        ]
    );
    skew.store(true, Ordering::SeqCst);
    let at = start + chrono::Duration::seconds(181);
    now.store(at.timestamp(), Ordering::SeqCst);
    drive_while_paused(history::TEST_CANDLE_NOW.scope(
        at,
        state.watch_bot.evaluate_job_once(
            state.clone(),
            scope.user_id,
            scope.mode,
            kind,
            scope.job_id,
        ),
    ))
    .await
    .unwrap();
    assert_eq!(
        orders.load(Ordering::SeqCst),
        2,
        "poll without a wake-up granted unverified order permission"
    );
    let late = event_runtime::continuity_wakeup(
        event_runtime::MINUTE_WAKEUP,
        "kr",
        "J",
        "005930",
        at.timestamp() - 121,
        at,
    )
    .unwrap();
    drive_while_paused(evaluate_wakeup(&state, &scope, late, at)).await;
    assert_eq!(
        orders.load(Ordering::SeqCst),
        2,
        "late wake-up granted order permission"
    );
    assert!(
        rest.load(Ordering::SeqCst) > seed_calls,
        "unverified gap never entered repair"
    );
    let retained = crate::history_cache::warmed_watch_minute_history(root_text, &warm).unwrap();
    assert_eq!(
        retained.bars.iter().map(|r| r.candle).collect::<Vec<_>>(),
        warmed.bars.iter().map(|r| r.candle).collect::<Vec<_>>()
    );
    server.abort();
}
