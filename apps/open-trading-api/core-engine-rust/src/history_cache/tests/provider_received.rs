use super::*;

#[tokio::test]
async fn kis_index_year_preserves_provider_volume_across_saved_overlap() {
    use axum::{extract::Query, http::StatusCode, response::IntoResponse, routing::get, Router};
    use serde_json::json;
    let root = FixtureRoot::new();
    let calls = Arc::new(AtomicUsize::new(0));
    let received = calls.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/0001",
        get(move |Query(q): Query<BTreeMap<String, String>>| {
            let call = received.fetch_add(1, Ordering::SeqCst);
            async move {
                assert_eq!(q["period"], "Y");
                if call >= 2 { return StatusCode::SERVICE_UNAVAILABLE.into_response(); }
                Json(json!({"rt_cd":"0", "output2":[
                    {"stck_bsop_date":"20261127", "bstp_nmix_oprc":"4224.53", "bstp_nmix_hgpr":"9385.59",
                     "bstp_nmix_lwpr":"4216.68", "bstp_nmix_prpr":"4915.68", "acml_vol":"128179359"},
                    {"stck_bsop_date":"20251230", "bstp_nmix_oprc":"100", "bstp_nmix_hgpr":"110",
                     "bstp_nmix_lwpr":"90", "bstp_nmix_prpr":"105", "acml_vol":"1000"}
                ]})).into_response()
            }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(),
        gateway: format!("http://{}", listener.local_addr().unwrap()), coordinator: None, deadline: None };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut r = request("Y");
    r.key.symbol = "0001".into();
    r.from = "2025-01-01".parse().unwrap();
    r.to = "2026-11-29".parse().unwrap();
    r.as_of = "2026-11-29T10:00:00Z".parse().unwrap();
    r.min_bars = 1;
    let ts = "2026-11-27T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let expected = Candle::new(ts, 4224.53, 9385.59, 4216.68, 4915.68, 128179359.0);
    for fresh in [true, true, false] {
        let out = read(root.root(), &r, &mut p).await.unwrap();
        assert_eq!(out.verified, fresh, "{:?}", out.reason);
        for rows in [&out.bars, &out.display_bars] {
            assert_eq!(rows.len(), 2);
            assert_eq!(rows[0].state, PeriodState::Closed);
            assert_eq!(rows[1].state, PeriodState::Forming);
            assert_eq!(rows[1].candle, expected);
            assert_eq!(rows[1].provider_received, fresh);
        }
    }
    assert_eq!(calls.load(Ordering::SeqCst), 3);
    server.abort();
}

/// `provider_received` marks exactly the returned bars the provider delivered in
/// this call. A failed refresh that only brought an earlier bar (outside the
/// requested window) leaves the in-window stored bar unmarked, so a consumer never
/// reads a replay of saved data as a fresh observation of that bar.
#[tokio::test]
async fn provider_received_marks_only_bars_delivered_inside_the_returned_window() {
    let root = FixtureRoot::new();
    let r = request("D");
    let all = full(root.root(), &r);
    read(root.root(), &r, &mut Fixture::new(vec![Ok(all.clone())])).await.unwrap();
    let (&first_ts, &first) = all.bars.first_key_value().unwrap();
    let (&last_ts, &last) = all.bars.last_key_value().unwrap();
    let mut narrow = r.clone();
    narrow.from = provider::bar_date(&narrow.key, last_ts).unwrap();
    narrow.to = narrow.from;

    let failure = Failure { health: Health::QueryFailed, reason: "fixture_failure" };
    let outside = Batch { received_at: Some(r.as_of), bars: [(first_ts, first)].into_iter().collect(),
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let replayed = read(root.root(), &narrow, &mut Fixture::new(vec![Ok(outside.clone()), Ok(outside)])).await.unwrap();
    assert_eq!(replayed.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>(), vec![last_ts]);
    assert!(!replayed.bars[0].provider_received, "an out-of-window receipt is not an observation of the returned bar");
    assert!(replayed.latest_received.is_none(), "no confirmation of the newest returned bar");

    let inside = Batch { received_at: Some(r.as_of), bars: [(last_ts, last)].into_iter().collect(), ..Batch::default() };
    let fresh = read(root.root(), &narrow, &mut Fixture::new(vec![Ok(inside.clone()), Ok(inside)])).await.unwrap();
    assert!(fresh.bars.iter().any(|b| b.candle.ts == last_ts && b.provider_received));
}

/// The confirmation of the newest returned bar is stated only when that very bar was
/// delivered, with the time of the page that carried it: an earlier bar's correction
/// is returned as received but does not confirm the newest stored bar, and a later
/// failure does not move the receipt time.
#[tokio::test]
async fn latest_received_names_the_newest_bar_only_when_it_was_delivered() {
    let root = FixtureRoot::new();
    let r = request("D");
    let all = full(root.root(), &r);
    read(root.root(), &r, &mut Fixture::new(vec![Ok(all.clone())])).await.unwrap();
    let keys: Vec<i64> = all.bars.keys().copied().collect();
    let (earlier, newest) = (keys[keys.len() - 2], keys[keys.len() - 1]);
    let failure = Failure { health: Health::QueryFailed, reason: "fixture_failure" };

    // A corrected (earlier) bar arrives, the newest is the stored one.
    let corrected = Candle { close: 101.0, ..all.bars[&earlier] };
    let batch = Batch { received_at: Some(r.as_of), bars: [(earlier, corrected)].into_iter().collect(),
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let out = read(root.root(), &r, &mut Fixture::new(vec![Ok(batch.clone()), Ok(batch)])).await.unwrap();
    let flags: Vec<(i64, f64, bool)> = out.bars.iter().rev().take(2).rev()
        .map(|b| (b.candle.ts, b.candle.close, b.provider_received)).collect();
    assert_eq!(flags, vec![(earlier, 101.0, true), (newest, 100.0, false)]);
    assert!(out.latest_received.is_none(), "an earlier bar's receipt must not confirm the stored newest bar");

    // The newest bar itself is received at T1; the walk fails afterwards.
    let t1: DateTime<Utc> = "2026-10-05T11:12:13Z".parse().unwrap();
    let batch = Batch { received_at: Some(t1), bars: [(newest, all.bars[&newest])].into_iter().collect(),
        row_received: [(newest, t1)].into_iter().collect(),
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let out = read(root.root(), &r, &mut Fixture::new(vec![Ok(batch.clone()), Ok(batch)])).await.unwrap();
    let got = out.latest_received.expect("newest bar was delivered");
    assert_eq!((got.ts, got.at), (newest, t1));
}

/// Real BrokerProvider over a loopback coordinator: the walk reads two physical
/// pages (newest 2025-03-03 first, then 2024-12-02 after a 300 ms wait). The newest
/// bar's confirmation time must not include the second page's wait: it is at most the
/// moment the second request started. Same for D and for the year built from months.
async fn page_clock(tf: &str) {
    use serde_json::{json, Value};
    let root = FixtureRoot::new();
    let second_start = Arc::new(std::sync::Mutex::new(None));
    let marker = second_start.clone();
    let app = axum::Router::new().route("/v2/execute", axum::routing::post(move |Json(v): Json<Value>| {
        let second_start = second_start.clone();
        async move {
            let first = v["body"]["t3518InBlock"]["cts_date"].as_str() == Some("");
            let date = if first { "20250303" } else { "20241202" };
            if !first {
                *second_start.lock().unwrap() = Some(Utc::now());
                tokio::time::sleep(std::time::Duration::from_millis(300)).await;
            }
            Json(json!({"status":200,"headers":{"tr_cont":if first {"Y"} else {"N"},"tr_cont_key":"next"},"payload":{
                "rsp_cd":"00000","t3518OutBlock":{"cts_date":if first {"20241202"} else {""}},
                "t3518OutBlock1":[{"date":date,"open":1,"high":2,"low":1,"price":2,"volume":1}]},
                "sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
    let mut p = provider::BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: String::new(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(url)), deadline: None };
    let mut r = request(tf);
    r.key.market = "us".into(); r.key.symbol = "SPI@SPX".into(); r.key.axis = "SPI".into(); r.key.session = "regular".into();
    r.from = "2024-01-01".parse().unwrap(); r.to = "2025-12-31".parse().unwrap(); r.min_bars = 1;
    let out = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    assert_eq!(out.bars.len(), 2);
    assert_eq!(out.provider_calls, 2);
    let receipt = out.latest_received.expect("the newest bar was delivered by the first page");
    assert_eq!(receipt.ts, out.bars.last().unwrap().candle.ts);
    let boundary = marker.lock().unwrap().unwrap();
    assert!(receipt.at <= boundary, "{tf}: the newest bar's time ({}) includes the later page wait (second request started {boundary})", receipt.at);
}

#[tokio::test]
async fn latest_received_time_is_the_carrying_page_not_the_end_of_the_walk_daily() {
    page_clock("D").await;
}

#[tokio::test]
async fn latest_received_time_is_the_carrying_page_not_the_end_of_the_walk_year() {
    page_clock("Y").await;
}

/// Astra r6 B3: an explicit-range overseas index N-minute query aggregates 1m source rows
/// into N-minute buckets. A partial bucket whose first minute is absent (e.g. only 09:31 in
/// the 09:30 3m bucket) must still carry the receipt time of its contributing source row.
#[tokio::test]
async fn three_minute_partial_bucket_keeps_contributing_row_receipt_time() {
    use serde_json::{json, Value};
    let root = FixtureRoot::new();
    let app = axum::Router::new().route("/v2/execute", axum::routing::post(|Json(v): Json<Value>| async move {
        assert_eq!(v["tr"], "t3518");
        Json(json!({"status":200,"headers":{"tr_cont":"N"},"payload":{
            "rsp_cd":"00000","t3518OutBlock":{"cts_date":""},
            "t3518OutBlock1":[{"date":"20250303","time":"093100","open":1,"high":2,"low":1,"price":2,"volume":1}]},
            "sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut p = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: String::new(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(url)),
        deadline: None,
    };
    let mut r = request("3m");
    r.key.market = "us".into();
    r.key.symbol = "NAS@IXIC".into();
    r.key.axis = "NAS".into();
    r.key.session = "regular".into();
    r.key.adjusted = true;
    r.from = "2025-03-03".parse().unwrap();
    r.to = r.from;
    r.min_bars = 1;
    let start = Utc::now();
    let out = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    assert_eq!(out.provider_calls, 1);
    assert_eq!(out.bars.len(), 1);
    let b = &out.bars[0];
    assert_eq!(b.candle.ts, 1_741_012_200);
    assert_eq!(b.candle.close, 200.0);
    assert!(b.provider_received);
    let evidence = out.latest_received.expect("the only contributing row was actually received");
    assert_eq!(evidence.ts, b.candle.ts);
    assert!(evidence.at >= start && evidence.at <= Utc::now());
}

/// Astra r6 B3 multi-page control: when two pages contribute to the same 3m bucket (09:34 on
/// page 1, 09:33 on page 2 -> both in 09:33 bucket), the bucket's confirmation time is the
/// later contributing page. When page 2 carries only an earlier bucket (09:31 -> 09:30 bucket),
/// the newest bucket's confirmation time stays at page 1 (does not include page 2's wait).
#[tokio::test]
async fn three_minute_multi_page_receipt_follows_contributing_bucket_pages() {
    use serde_json::{json, Value};
    for (same_bucket, second_time) in [(true, "093300"), (false, "093100")] {
        let root = FixtureRoot::new();
        let second_start = Arc::new(std::sync::Mutex::new(None));
        let marker = second_start.clone();
        let app = axum::Router::new().route("/v2/execute", axum::routing::post(move |Json(v): Json<Value>| {
            let second_start = second_start.clone();
            async move {
                let first = v["body"]["t3518InBlock"]["cts_date"].as_str() == Some("");
                let time = if first { "093400" } else { second_time };
                if !first {
                    *second_start.lock().unwrap() = Some(Utc::now());
                    tokio::time::sleep(std::time::Duration::from_millis(120)).await;
                }
                Json(json!({"status":200,"headers":{"tr_cont":if first {"Y"} else {"N"},"tr_cont_key":"next"},"payload":{
                    "rsp_cd":"00000","t3518OutBlock":{"cts_date":if first {"20250303"} else {""},"cts_time":if first {second_time} else {""}},
                    "t3518OutBlock1":[{"date":"20250303","time":time,"open":1,"high":2,"low":1,"price":2,"volume":1}]},
                    "sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let mut p = provider::BrokerProvider {
            http: provider::PAGE_HTTP.clone(),
            gateway: String::new(),
            coordinator: Some(crate::ls_coordinator::Client::test_fixture(url)),
            deadline: None,
        };
        let mut r = request("3m");
        r.key.market = "us".into();
        r.key.symbol = "NAS@IXIC".into();
        r.key.axis = "NAS".into();
        r.key.session = "regular".into();
        r.key.adjusted = true;
        r.from = "2025-03-03".parse().unwrap();
        r.to = r.from;
        r.min_bars = 1;
        let out = read(root.root(), &r, &mut p).await.unwrap();
        server.abort();
        assert_eq!(out.provider_calls, 2);
        let newest = out.bars.last().expect("newest bucket");
        assert_eq!(newest.candle.ts, 1_741_012_380); // 2025-03-03 09:33 ET
        let receipt = out.latest_received.expect("newest 3m bucket has receipt evidence");
        assert_eq!(receipt.ts, newest.candle.ts);
        let boundary = marker.lock().unwrap().unwrap();
        if same_bucket {
            assert_eq!(out.bars.len(), 1);
            assert!(receipt.at >= boundary, "same-bucket page 2 determined the aggregated bar: got {} < {boundary}", receipt.at);
        } else {
            assert_eq!(out.bars.len(), 2);
            assert!(receipt.at <= boundary, "earlier-bucket page 2 polluted newest bucket time: got {} > {boundary}", receipt.at);
        }
    }
}

/// Astra v2 row 7: observation_revision is issued strictly inside the coordinate owner
/// permit after persistence succeeds, only when the returned window contains at least one
/// provider_received bar. Verifies:
/// - concurrent read_with_intent calls increment revision strictly in permit adoption order;
/// - lock-wait timeout/cancel, empty response, and pure stored replay issue None;
/// - dropping all Arc<Owner> and recreating keeps serial monotonic within the same boot;
/// - Y early return issues revision;
/// - core restart on the same root advances core_epoch and restarts serial at 1;
/// - corrupt .observation-epoch fails closed (None + diagnostic reason, never resets to 0).
#[tokio::test]
async fn observation_revision_owner_permit_and_restart_boundaries() {
    let root = FixtureRoot::new();
    let mut r = request("D");
    r.key.market = "us".into();
    r.key.symbol = "SPI@SPX".into();
    r.key.axis = "SPI".into();
    r.key.session = "regular".into();
    r.from = "2025-09-02".parse().unwrap();
    r.to = "2025-09-03".parse().unwrap();
    r.min_bars = 1;

    let ts_a = "2025-09-02T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let ts_b = "2025-09-03T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let c_a = Candle::new(ts_a, 100.0, 100.0, 100.0, 100.0, 5.0);
    let c_b = Candle::new(ts_b, 105.0, 105.0, 105.0, 105.0, 5.0);

    // 1. Seed initial observation -> rev (1, 1).
    let seed_batch = Batch {
        received_at: Some(r.as_of),
        bars: [(ts_a, c_a), (ts_b, c_b)].into_iter().collect(),
        row_received: [(ts_a, r.as_of), (ts_b, r.as_of)].into_iter().collect(),
        ..Batch::default()
    };
    let seeded = read_with_intent(root.root(), &r, &mut Fixture::new(vec![Ok(seed_batch)]), false, false)
        .await
        .unwrap();
    let rev1 = seeded.observation_revision.expect("seed must issue revision");
    assert_eq!(rev1, ObservationRevision { core_epoch: 1, serial: 1 });

    // 2. Pure replay (0 provider bars) and empty response issue None.
    let replay_fail = Batch {
        failure: Some(Failure { health: Health::QueryFailed, reason: "fixture_fail" }),
        ..Batch::default()
    };
    let replayed = read_with_intent(root.root(), &r, &mut Fixture::new(vec![Ok(replay_fail)]), false, false)
        .await
        .unwrap();
    assert_eq!(replayed.bars.len(), 2);
    assert!(replayed.bars.iter().all(|b| !b.provider_received));
    assert_eq!(replayed.observation_revision, None, "pure replay must not issue revision");

    // 3. Concurrent calls on same coordinate:
    //    Holder acquires permit, signals entered, waits; a timed-out waiter fails without issuing a serial;
    //    a normal waiter acquires permit right after holder releases and gets the next serial.
    struct GateProvider {
        entered: Arc<tokio::sync::Notify>,
        release: Arc<tokio::sync::Notify>,
        batch: Batch,
    }
    impl provider::Provider for GateProvider {
        async fn fetch(&mut self, _: &Request, calls: &mut usize) -> std::result::Result<Batch, Failure> {
            *calls += 1;
            self.entered.notify_one();
            self.release.notified().await;
            Ok(self.batch.clone())
        }
    }
    struct DeadlineProvider {
        deadline: tokio::time::Instant,
    }
    impl provider::Provider for DeadlineProvider {
        fn deadline(&self) -> Option<tokio::time::Instant> {
            Some(self.deadline)
        }
        async fn fetch(&mut self, _: &Request, _: &mut usize) -> std::result::Result<Batch, Failure> {
            unreachable!("must time out waiting for owner permit")
        }
    }

    let entered = Arc::new(tokio::sync::Notify::new());
    let release = Arc::new(tokio::sync::Notify::new());
    let holder_root = root.root().to_owned();
    let holder_req = r.clone();
    let mut holder_p = GateProvider {
        entered: entered.clone(),
        release: release.clone(),
        batch: Batch {
            bars: [(ts_a, Candle { close: 101.0, ..c_a })].into_iter().collect(),
            row_received: [(ts_a, r.as_of)].into_iter().collect(),
            failure: Some(Failure { health: Health::QueryFailed, reason: "partial" }),
            ..Batch::default()
        },
    };
    let holder = tokio::spawn(async move {
        read_with_intent(&holder_root, &holder_req, &mut holder_p, false, false).await
    });
    entered.notified().await;

    // Waiter with short deadline cancels while waiting on owner lock -> no serial consumed.
    let mut expired_p = DeadlineProvider {
        deadline: tokio::time::Instant::now() + std::time::Duration::from_millis(30),
    };
    let expired_err = read_with_intent(root.root(), &r, &mut expired_p, false, false).await;
    assert!(expired_err.is_err(), "lock wait timeout must fail");

    // Second real waiter queues behind holder on the same owner permit.
    let waiter_root = root.root().to_owned();
    let waiter_req = r.clone();
    let waiter_batch = Batch {
        bars: [(ts_a, Candle { close: 102.0, ..c_a })].into_iter().collect(),
        row_received: [(ts_a, r.as_of)].into_iter().collect(),
        failure: Some(Failure { health: Health::QueryFailed, reason: "partial" }),
        ..Batch::default()
    };
    let waiter = tokio::spawn(async move {
        let mut p = Fixture::new(vec![Ok(waiter_batch)]);
        read_with_intent(&waiter_root, &waiter_req, &mut p, false, false).await
    });
    tokio::time::sleep(std::time::Duration::from_millis(20)).await;
    release.notify_one();

    let out_holder = holder.await.unwrap().unwrap();
    let out_waiter = waiter.await.unwrap().unwrap();
    let rev2 = out_holder.observation_revision.expect("holder revision");
    let rev3 = out_waiter.observation_revision.expect("waiter revision");
    assert_eq!(rev2, ObservationRevision { core_epoch: 1, serial: 2 });
    assert_eq!(rev3, ObservationRevision { core_epoch: 1, serial: 3 });

    // 4. All Arc<Owner> dropped above; new read on same key recreates Owner yet serial stays monotonic (4).
    let after_drop = read_with_intent(
        root.root(),
        &r,
        &mut Fixture::new(vec![Ok(Batch {
            bars: [(ts_a, Candle { close: 103.0, ..c_a })].into_iter().collect(),
            row_received: [(ts_a, r.as_of)].into_iter().collect(),
            failure: Some(Failure { health: Health::QueryFailed, reason: "partial" }),
            ..Batch::default()
        })]),
        false,
        false,
    )
    .await
    .unwrap();
    assert_eq!(after_drop.observation_revision, Some(ObservationRevision { core_epoch: 1, serial: 4 }));

    // 5. Y early return issues revision (serial 5) when months received, and None when empty.
    let mut yr = r.clone();
    yr.key.timeframe = "Y".into();
    yr.from = "2025-01-01".parse().unwrap();
    yr.to = "2025-12-31".parse().unwrap();
    let m_ts = "2025-09-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let m_bar = Candle::new(m_ts, 100.0, 105.0, 99.0, 104.0, 10.0);
    let y_out = read_with_intent(
        root.root(),
        &yr,
        &mut Fixture::new(vec![Ok(Batch {
            bars: [(m_ts, m_bar)].into_iter().collect(),
            row_received: [(m_ts, r.as_of)].into_iter().collect(),
            confirmed_index_months: Some((Key { timeframe: "M".into(), ..yr.key.clone() }, vec![m_bar])),
            ..Batch::default()
        })]),
        false,
        false,
    )
    .await
    .unwrap();
    assert_eq!(y_out.observation_revision, Some(ObservationRevision { core_epoch: 1, serial: 5 }));
    let y_empty = read_with_intent(root.root(), &yr, &mut Fixture::new(vec![Ok(Batch::default())]), false, false)
        .await
        .unwrap();
    assert_eq!(y_empty.observation_revision, None);

    // 6. Simulated core restart on same data_root: core_epoch increments to 2, serial restarts at 1.
    ownership::reset_epoch_cache_for_test(root.root());
    let restarted = read_with_intent(
        root.root(),
        &r,
        &mut Fixture::new(vec![Ok(Batch {
            bars: [(ts_a, Candle { close: 104.0, ..c_a })].into_iter().collect(),
            row_received: [(ts_a, r.as_of)].into_iter().collect(),
            failure: Some(Failure { health: Health::QueryFailed, reason: "partial" }),
            ..Batch::default()
        })]),
        false,
        false,
    )
    .await
    .unwrap();
    let rev_reboot = restarted.observation_revision.expect("restarted core revision");
    assert_eq!(rev_reboot, ObservationRevision { core_epoch: 2, serial: 1 });
    assert!(rev_reboot > ObservationRevision { core_epoch: 1, serial: 5 });

    // 7. A corrupt epoch fails closed on every attempt and logs once across startup and reads.
    ownership::reset_epoch_cache_for_test(root.root());
    let epoch_file = Path::new(root.root()).join(".observation-epoch");
    std::fs::write(&epoch_file, "corrupt\n").unwrap();
    let startup_error = ownership::reserve_observation_epoch(root.root()).unwrap_err();
    assert!(ownership::log_epoch_reservation_failure_once(root.root(), "startup", &startup_error));
    for _ in 0..2 {
        let corrupt_out = read_with_intent(
            root.root(),
            &r,
            &mut Fixture::new(vec![Ok(Batch {
                bars: [(ts_a, c_a), (ts_b, c_b)].into_iter().collect(),
                row_received: [(ts_a, r.as_of), (ts_b, r.as_of)].into_iter().collect(),
                ..Batch::default()
            })]),
            false,
            false,
        )
        .await
        .unwrap();
        assert_eq!(corrupt_out.observation_revision, None);
        assert_eq!(corrupt_out.reason, None);
        assert_eq!(
            corrupt_out.observation_revision_error.as_deref(),
            Some("observation_revision_unavailable")
        );
        let err = ownership::next_observation_revision(root.root()).unwrap_err();
        assert!(!ownership::log_epoch_reservation_failure_once(root.root(), "history_read", &err));
    }
    assert_eq!(std::fs::read_to_string(&epoch_file).unwrap(), "corrupt\n");
}

/// Astra v2 row 9A (Opus non-blocking 1): repeating the same boundary row on page 2 must
/// retain the first page's adopted value AND receipt time (removing `!existed` fails this).
#[tokio::test]
async fn boundary_duplicate_across_pages_keeps_first_page_receipt_time() {
    use serde_json::{json, Value};
    let root = FixtureRoot::new();
    let second_start = Arc::new(std::sync::Mutex::new(None));
    let marker = second_start.clone();
    let app = axum::Router::new().route("/v2/execute", axum::routing::post(move |Json(v): Json<Value>| {
        let second_start = second_start.clone();
        async move {
            let first = v["body"]["t3518InBlock"]["cts_date"].as_str() == Some("");
            if !first {
                *second_start.lock().unwrap() = Some(Utc::now());
                tokio::time::sleep(std::time::Duration::from_millis(120)).await;
            }
            let rows = if first {
                json!([{"date":"20250303","open":1,"high":2,"low":1,"price":2,"volume":1}])
            } else {
                // Page 2 repeats exact boundary row 20250303 plus older 20250302.
                json!([
                    {"date":"20250303","open":1,"high":2,"low":1,"price":2,"volume":1},
                    {"date":"20250302","open":1,"high":1.5,"low":1,"price":1.5,"volume":1}
                ])
            };
            Json(json!({"status":200,"headers":{"tr_cont":if first {"Y"} else {"N"},"tr_cont_key":"next"},"payload":{
                "rsp_cd":"00000","t3518OutBlock":{"cts_date":if first {"20250303"} else {""},"cts_time":if first {"000000"} else {""}},
                "t3518OutBlock1":rows},
                "sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut p = provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: String::new(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(url)),
        deadline: None,
    };
    let mut r = request("D");
    r.key.market = "us".into();
    r.key.symbol = "SPI@SPX".into();
    r.key.axis = "SPI".into();
    r.key.session = "regular".into();
    r.from = "2025-03-02".parse().unwrap();
    r.to = "2025-03-03".parse().unwrap();
    r.min_bars = 1;
    let out = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    assert_eq!(out.provider_calls, 2);
    assert_eq!(out.bars.len(), 2);
    let receipt = out.latest_received.expect("newest bar receipt");
    assert_eq!(receipt.ts, out.bars.last().unwrap().candle.ts);
    let boundary = marker.lock().unwrap().unwrap();
    assert!(
        receipt.at <= boundary,
        "repeated boundary row on page 2 overwrote page 1 receipt time: got {} > {boundary}",
        receipt.at
    );
}

/// Astra v2 row 9B (Opus non-blocking 1) & row 8 zero-volume:
/// On an anchor mismatch for 3m bars, the pre-normalize 1m source rows and their receipt times
/// (`received_source_times`) must be merged with the refetch's 1m rows before N-minute aggregation.
/// Removing `received_source_times` drops the 09:31 receipt key after the first normalize and makes
/// `latest_received` become None. Also verifies zero-volume source row preserves OHLC/volume rules.
#[tokio::test]
async fn mismatch_refetch_three_minute_preserves_pre_normalize_receipt_times() {
    let root = FixtureRoot::new();
    let mut r = request("3m");
    r.key.market = "us".into();
    r.key.symbol = "NAS@IXIC".into();
    r.key.axis = "NAS".into();
    r.key.session = "regular".into();
    r.key.adjusted = true;
    r.from = "2025-03-03".parse().unwrap();
    r.to = r.from;
    r.min_bars = 1;

    let ts_0930 = 1_741_012_200i64; // 2025-03-03 09:30 ET
    let ts_0931 = ts_0930 + 60;     // 2025-03-03 09:31 ET
    let ts_0932 = ts_0930 + 120;    // 2025-03-03 09:32 ET
    let t0: DateTime<Utc> = "2026-09-03T15:00:00Z".parse().unwrap();
    let t1: DateTime<Utc> = "2026-09-04T01:00:00Z".parse().unwrap();
    let t2: DateTime<Utc> = "2026-09-04T01:00:05Z".parse().unwrap();

    // Seed saved 3m bar for 09:30 bucket with close=100.
    let seed = Batch {
        bars: [(ts_0930, Candle::new(ts_0930, 100.0, 100.0, 100.0, 100.0, 1.0))].into_iter().collect(),
        row_received: [(ts_0930, t0)].into_iter().collect(),
        ..Batch::default()
    };
    let seeded = read(root.root(), &r, &mut Fixture::new(vec![Ok(seed)])).await.unwrap();
    assert_eq!(seeded.bars.len(), 1);
    assert_eq!(seeded.bars[0].candle.close, 100.0);

    // Next read:
    // Fetch 1 returns 1m row 09:31 (close=200 -> 09:30 bucket close=200, mismatches saved 100) at T1,
    // plus zero-volume 09:32 at T1 (must not distort OHLC from positive-volume rows).
    // Anchor mismatch triggers Fetch 2 returning 1m row 09:30 (open=160, close=170, vol=2) at T2.
    let c_0931 = Candle::new(ts_0931, 180.0, 210.0, 175.0, 200.0, 3.0);
    let c_0932_zero = Candle::new(ts_0932, 999.0, 999.0, 1.0, 999.0, 0.0);
    let c_0930_fresh = Candle::new(ts_0930, 160.0, 172.0, 155.0, 170.0, 2.0);
    let fetch1 = Batch {
        bars: [(ts_0931, c_0931), (ts_0932, c_0932_zero)].into_iter().collect(),
        row_received: [(ts_0931, t1), (ts_0932, t1)].into_iter().collect(),
        ..Batch::default()
    };
    let fetch2 = Batch {
        bars: [(ts_0930, c_0930_fresh)].into_iter().collect(),
        row_received: [(ts_0930, t2)].into_iter().collect(),
        ..Batch::default()
    };
    let out = read(root.root(), &r, &mut Fixture::new(vec![Ok(fetch1), Ok(fetch2)])).await.unwrap();
    assert!(out.discarded, "mismatch must trigger discard and refetch");
    assert_eq!(out.bars.len(), 1);
    let b = &out.bars[0].candle;
    // Aggregated OHLCV: open=160(09:30), high=210(09:31), low=155(09:30), close=200(09:31), vol=5 (09:32 vol=0 ignored for OHLC).
    assert_eq!((b.ts, b.open, b.high, b.low, b.close, b.volume), (ts_0930, 160.0, 210.0, 155.0, 200.0, 5.0));
    let receipt = out.latest_received.expect("merged 1m source receipt times must survive mismatch refetch");
    assert_eq!((receipt.ts, receipt.at), (ts_0930, t2));
}
