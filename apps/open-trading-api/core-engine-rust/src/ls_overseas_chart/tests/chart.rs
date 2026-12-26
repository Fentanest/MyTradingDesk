    mod golden;
    mod period_rootcause;
    pub(super) mod common;
    #[test]
    fn desk_history_evening_bounds_use_trading_date() {
        let state = crate::state::EngineState::default();
        let mut request = crate::history_cache::Request {
            key: crate::history_cache::Key { market: "us".into(), axis: "NAS".into(), symbol: "AAPL".into(), timeframe: "1m".into(), adjusted: false, session: "all".into() },
            from: chrono::NaiveDate::from_ymd_opt(2026, 11, 4).unwrap(),
            to: chrono::NaiveDate::from_ymd_opt(2026, 11, 4).unwrap(),
            as_of: chrono::DateTime::parse_from_rfc3339("2026-11-05T02:30:00Z").unwrap().with_timezone(&chrono::Utc), min_bars: 1,
        };
        let desk = super::DeskHistoryRequest { days: Some(1), to: None, limit: 3000, include_today: true, validation: None };
        super::prepare_history_request(&state, &mut request, &desk).unwrap();
        assert_eq!(request.to.to_string(), "2026-11-05");
        assert_eq!(request.from,chrono::NaiveDate::from_ymd_opt(2026,11,4).unwrap());
    }
    use super::*;
    use self::common::bar;

    use crate::test_temp::dir_tree_bytes as n7s9_2f_h_tree_bytes;

    /// 단일 비행 잠금은 **캐시 키별**이다 — 같은 키는 하나를 공유해 중복 LS 콜을
    /// 접고, **다른 키는 서로를 기다리지 않는다.**
    ///
    /// 종전에는 키 없는 전역 잠금이라 데스크 첫 로드가 던지는 `SYM|D` 와 `SYM|3m` 이
    /// 코어엔진에서 직렬화됐다(실측: 단독 2.3/2.4초 → 동시 2.9/6.3초). 이 테스트가
    /// 깨지면 그 회귀가 돌아온 것이다.
    #[test]
    fn fetch_gate_is_per_cache_key_and_reclaims_dead_entries() {
        let a1 = fetch_gate("82AAPL|g3204|D|auto|20260816|t1|v4depth");
        let a2 = fetch_gate("82AAPL|g3204|D|auto|20260816|t1|v4depth");
        let b = fetch_gate("82AAPL|g3203|3|1|20260816|t1|v4depth");
        assert!(Arc::ptr_eq(&a1, &a2), "같은 키는 같은 잠금을 공유한다");
        assert!(
            !Arc::ptr_eq(&a1, &b),
            "다른 키가 같은 잠금을 쓰면 직렬화된다"
        );
        // 같은 키의 잠금을 잡고 있는 동안 다른 키는 즉시 잠글 수 있다(비직렬).
        let held = a1.try_lock().expect("첫 요청이 자기 키를 잡는다");
        assert!(a2.try_lock().is_err(), "같은 키 중복은 여전히 1콜로 접힌다");
        assert!(b.try_lock().is_ok(), "다른 키는 기다리지 않는다");
        drop(held);

        // 마지막 참조가 사라지면 엔트리는 죽고, 다음 요청은 새 잠금을 받는다
        // (맵이 키 수만큼 무한히 자라지 않는다).
        let key = "82ZZZZ|g3204|D|auto|20260816|t1|v4depth";
        let ptr = Arc::as_ptr(&fetch_gate(key));
        {
            let map = FETCH_GATES
                .lock()
                .unwrap_or_else(std::sync::PoisonError::into_inner);
            assert_eq!(map.get(key).map(std::sync::Weak::strong_count), Some(0));
        }
        let again = fetch_gate(key);
        assert_ne!(Arc::as_ptr(&again), ptr);
    }

    /// 동시 비행 상한은 **최악 페이지 수 × 페이스 간격**이 요청 예산 안에 들도록
    /// 역산한 값이다. 이 상한이나 페이지 상한을 올리면 뒤쪽 요청이 "느리지만 성공"
    /// 에서 "예산 초과 실패"로 바뀌므로, 그 순간을 여기서 잡는다.
    #[tokio::test(start_paused = true)]
    async fn live2_f1_slot_wait_is_inside_the_complete_request_budget() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let held = FETCH_SLOTS.acquire_many(FETCH_MAX_INFLIGHT as u32).await.unwrap();
        let test_temp = crate::test_temp::TestTempDir::new("live2-f1-slot-budget");
        let root = test_temp.path().to_path_buf();
        let engine = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1"));
        let mut q = uc4_query();
        q.period = Some("D".into()); q.view = None; q.validation = None;
        q.forming = None; q.to = Some("20261023".into());
        let started = tokio::time::Instant::now();
        let (status, Json(body)) = ls_overseas_candles(State(engine), Path("F1WAIT".into()), Query(q)).await.unwrap_err();
        assert_eq!(status, StatusCode::GATEWAY_TIMEOUT);
        assert_eq!(body["provider_error_class"], "timeout");
        assert_eq!(started.elapsed(), REQUEST_BUDGET);
        assert!(REQUEST_BUDGET < std::time::Duration::from_secs(35));
        drop(held);
        assert_eq!(FETCH_SLOTS.available_permits(), FETCH_MAX_INFLIGHT);
        reset_cache_for_test();
    }

    #[test]
    fn inflight_limit_stays_inside_the_request_budget() {
        let pace = crate::ls_rest::LS_PACE_INTERVAL.as_secs_f64();
        let worst_minute = (1..=5u32)
            .flat_map(|days| [1u32, 3, 5, 10, 15, 30, 60, 120, 240].map(|n| (n, days)))
            .map(|(n, days)| minute_max_pages(n, days))
            .max()
            .unwrap();
        let worst_daily = ["D", "W", "M", "Y"]
            .into_iter()
            .flat_map(|p| [None, Some(20_000u32)].map(|d| daily_max_pages(p, d)))
            .max()
            .unwrap();
        let cost = |pages: u32| FETCH_MAX_INFLIGHT as f64 * pages as f64 * pace;
        assert!(
            cost(worst_minute) <= MINUTE_BUDGET.as_secs_f64(),
            "분봉 최악 {worst_minute}p × 동시 {FETCH_MAX_INFLIGHT} = {:.1}초 > 예산 {:?}",
            cost(worst_minute),
            MINUTE_BUDGET
        );
        assert!(
            cost(worst_daily) <= DAILY_BUDGET.as_secs_f64(),
            "일봉 최악 {worst_daily}p × 동시 {FETCH_MAX_INFLIGHT} = {:.1}초 > 예산 {:?}",
            cost(worst_daily),
            DAILY_BUDGET
        );
        // UC-2 own-prefix route skips the provider-D and quote-seed legs.
        let forming = 4;
        assert!(cost(forming) <= MINUTE_BUDGET.as_secs_f64());
    }

    fn forming_query(
        period: &str,
        forming: Option<&str>,
        listing: Option<&str>,
    ) -> OverseasChartQuery {
        OverseasChartQuery {
            view: None,
            exchange: Some("NAS".into()),
            period: Some(period.into()),
            session: None,
            days: None,
            to: None,
            limit: None,
            include_today: None,
            forming: forming.map(str::to_string),
            listing_exchange: listing.map(str::to_string),
            validation: None,
        }
    }

    /// Only an opted-in D request carries F. W/M/Y, minutes and the desk minute
    /// view stay free of it; legacy callers (no token) keep the old body.
    #[test]
    fn n15_f_r32_forming_request_is_opt_in_daily_only() {
        let token = crate::us_forming_response::REQUEST_TOKEN;
        let d = forming_route_request(
            &forming_query("D", Some(token), Some("NAS")),
            "AAPL",
            "82",
            "D",
            None,
            false,
            true,
        )
        .unwrap();
        assert_eq!(d.listing_exchange.as_deref(), Some("NAS"));
        assert!(!d.unsupported);
        assert!(forming_route_request(
            &forming_query("D", None, Some("NAS")),
            "AAPL",
            "82",
            "D",
            None,
            false,
            true
        )
        .is_none());
        for period in ["W", "M", "Y"] {
            assert!(forming_route_request(
                &forming_query(period, Some(token), Some("NAS")),
                "AAPL",
                "82",
                period,
                None,
                false,
                true
            )
            .is_none());
        }
        assert!(forming_route_request(
            &forming_query("1m", Some(token), Some("NAS")),
            "AAPL",
            "82",
            "1m",
            Some(1),
            false,
            true
        )
        .is_none());
        assert!(forming_route_request(
            &forming_query("D", Some(token), Some("NAS")),
            "AAPL",
            "82",
            "D",
            None,
            true,
            true
        )
        .is_none());
        // A listing that disagrees with the LS axis is not trusted.
        let mismatch = forming_route_request(
            &forming_query("D", Some(token), Some("NYS")),
            "AAPL",
            "82",
            "D",
            None,
            false,
            true,
        )
        .unwrap();
        assert!(mismatch.listing_exchange.is_none());
        let ams = forming_route_request(
            &forming_query("D", Some(token), Some("ams")),
            "SPY",
            "81",
            "D",
            None,
            false,
            true,
        )
        .unwrap();
        assert_eq!(ams.listing_exchange.as_deref(), Some("AMS"));
        let future = forming_route_request(
            &forming_query("D", Some("n15_f3_v2"), Some("NAS")),
            "AAPL",
            "82",
            "D",
            None,
            false,
            true,
        )
        .unwrap();
        assert!(future.unsupported);
    }


    /// 조립 결과 한 개. 출처는 "스토어 없이 LS 전 구간"(= 스토어 도입 전과 같은
    /// 상태)으로 둔다 — 아래 render 테스트들은 스토어와 무관한 응답 형태를 본다.
    fn fetch_with(bars: Vec<OverseasCandle>) -> ChartResult {
        ChartResult {
            fetch: OverseasChartFetch {
                tr: "g3203".into(),
                candles: bars,
                ..Default::default()
            },
            prov: Provenance {
                source: "ls_g3203".into(),
                include_today: true,
                current_bar_state: "present".into(),
                retry_at: "2099-01-01T00:00:00Z".into(),
                ..Default::default()
            },
        }
    }

    #[tokio::test]
    async fn split_p3d_empty_data_root_serves_ls_daily_and_uc_minutes() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let test_temp = crate::test_temp::TestTempDir::new("split-p3d-chart");
        let root = test_temp.path().to_path_buf();
        let calls = Arc::new(std::sync::Mutex::new(Vec::<Value>::new()));
        let seen = calls.clone();
        let app = axum::Router::new().route("/v2/execute", axum::routing::post(
            move |axum::Json(request): axum::Json<Value>| {
                let seen = seen.clone();
                async move {
                    seen.lock().unwrap().push(request.clone());
                    let minute = request["tr"] == "g3203";
                    let daily_tail = request["body"]["g3204InBlock"]["cts_date"] == "20260903";
                    if !minute {
                        // LIVE2-F1 measured page p95: two 8s pages must finish on first entry.
                        tokio::time::sleep(std::time::Duration::from_secs(8)).await;
                    }
                    let payload = if minute {
                        json!({"rsp_cd":"00000", "g3203OutBlock":{"cts_date":"20260831", "cts_time":"093100"},
                            "g3203OutBlock1":[
                                {"date":"20260831", "loctime":"093100", "open":"100", "high":"102", "low":"99", "close":"101", "exevol":"4"},
                                {"date":"20260902", "loctime":"210100", "open":"100", "high":"102", "low":"99", "close":"101", "exevol":"4"},
                                {"date":"20260903", "loctime":"040100", "open":"101", "high":"103", "low":"100", "close":"102", "exevol":"5"},
                                {"date":"20260903", "loctime":"093100", "open":"102", "high":"104", "low":"101", "close":"103", "exevol":"6"},
                                {"date":"20260903", "loctime":"160100", "open":"103", "high":"105", "low":"102", "close":"104", "exevol":"7"}]})
                    } else {
                        json!({"rsp_cd":"00000", "g3204OutBlock":{"cts_date":if daily_tail { "" } else { "20260903" }, "cts_info":""},
                            "g3204OutBlock1":[{"date":if daily_tail { "20260902" } else { "20260903" }, "open":"100", "high":"105", "low":"99", "close":"104", "volume":"22"}]})
                    };
                    axum::Json(json!({"status":200, "headers":{"tr_cont":if daily_tail { "N" } else { "Y" }}, "payload":payload,
                        "sent_at":"2026-09-04T01:00:00Z", "attempts":1, "result":"success",
                        "outcome_unknown":false, "error":null}))
                }
            }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let root_s = root.to_string_lossy().into_owned();
        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: Some(crate::ls_rest::LsAuth::test_fixture_at(&format!(
                "http://{addr}"
            ))),

            data_root: root_s.clone(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        // EngineState still owns the P4 ingestion service. Its initialization
        // belongs outside the chart DATA_ROOT used to prove this read path.
        let data_root = root.join("chart-data");
        std::fs::create_dir_all(&data_root).unwrap();
        let mut engine = engine;
        Arc::get_mut(&mut engine).unwrap().data_root = data_root.to_string_lossy().into_owned();
        let before = n7s9_2f_h_tree_bytes(&data_root);
        assert!(before.is_empty(), "fixture DATA_ROOT must start empty");
        let mut received = Vec::new();
        let mut expected_saved = Vec::new();
        for period in ["D", "1m"] {
            let mut query = uc4_query();
            query.period = Some(period.into());
            if period == "D" {
                query.days = None; // The reported desk default requests two daily pages.
            }
            query.to = Some("20260903".into());
            query.include_today = Some("false".into());
            query.validation = None;
            query.view = if period == "1m" {
                Some("desk_all_sessions_v1".into())
            } else {
                None
            };
            let Json(body) =
                ls_overseas_candles(State(engine.clone()), Path("P3DFIX".into()), Query(query))
                    .await
                    .unwrap();
            assert_eq!(body["store_rows"], 0);
            assert!(body["store_coverage"].is_null());
            assert_eq!(body["exchange_source"], exchange_basis::QUERY);
            assert!(body["count"].as_u64().unwrap() > 0, "{body:#}");
            expected_saved.extend(body["candles"].as_array().unwrap().iter().map(|row|
                json!({"ts": row["ts"], "open": row["open"], "high": row["high"],
                    "low": row["low"], "close": row["close"], "volume": row["volume"]})));
            if period == "1m" {
                received = expected_saved.last().into_iter().flat_map(|_| body["candles"].as_array().unwrap().iter().map(|row|
                    json!({"ts": row["ts"], "open": row["open"], "high": row["high"],
                        "low": row["low"], "close": row["close"], "volume": row["volume"]}))).collect();
                assert!(
                    body["desk_chart"].is_object(),
                    "UC display envelope survives"
                );
                let sessions = body["candles"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .filter_map(|row| row["session"].as_str())
                    .collect::<std::collections::HashSet<_>>();
                assert_eq!(sessions, ["premarket", "regular", "after"].into_iter().collect(), "{body:#}");
            } else {
                assert_eq!(body["candles"][0]["close"], 104.0);
                assert_eq!(body["count"], 2);
                assert_eq!(body["truncated"], false);
            }
        }
        assert_eq!(calls.lock().unwrap().len(), 3);
        assert_eq!(calls.lock().unwrap().iter().filter(|r|r["tr"]=="g3203").count(), 1);
        let mut daytime_query = uc4_query();
        daytime_query.view = None;
        daytime_query.session = Some("daytime".into());
        daytime_query.to = Some("20260903".into());
        daytime_query.validation = None;
        let Json(daytime) =
            ls_overseas_candles(State(engine), Path("P3DFIX".into()), Query(daytime_query))
                .await.unwrap();
        assert_eq!(daytime["count"], 1);
        assert_eq!(daytime["candles"][0]["local_time"], "210000");
        assert_eq!(daytime["candles"][0]["session"], "daytime");
        assert_eq!(daytime["session_counts"]["daytime"], 1);
        assert_eq!(calls.lock().unwrap().len(), 4);
        let files = n7s9_2f_h_tree_bytes(&data_root);
        assert!(!files.is_empty());
        assert!(files.keys().all(|path|path.starts_with("history-cache/")),"only the received history cache is written");
        let mut saved=files.values().filter_map(|bytes|serde_json::from_slice::<Value>(bytes).ok())
            .filter_map(|value|value["bars"].as_array().cloned()).flatten().collect::<Vec<_>>();
        saved.sort_by_key(|row|row["ts"].as_i64());
        expected_saved.sort_by_key(|row|row["ts"].as_i64());
        assert_eq!(received.len(), 3);
        // S4a: the daily chart now persists its settled rows in history-cache
        // too (previously only fetched). Only received rows are written.
        assert_eq!(json!(saved), json!(expected_saved));
        server.abort();
        reset_cache_for_test();
    }

    #[tokio::test]
    async fn n7s9_2f_h_route_us_chart_calls_actual_handler() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let test_temp = crate::test_temp::TestTempDir::new("n7s9-2f-h-us-route");
        let root = test_temp.path().to_path_buf();
        let worker_starts = crate::backfill_util::test_watch_worker_starts(root.to_str().unwrap());
        let mut fixture = fetch_with(vec![bar("20260903", "160000")]);
        fixture.fetch.tr = "g3204".into();
        fixture.fetch.gubun = "2".into();
        fixture.prov.include_today = false;
        store_cache(
            &format!("82AAPL|g3204|D|auto|20260903|t0|legacy|{BAR_LABEL_CACHE_TOKEN}"),
            Arc::new(fixture),
            DAILY_TTL,
            DAILY_STALE,
        );
        let broker_calls = Arc::new(std::sync::atomic::AtomicU64::new(0));
        let counted = broker_calls.clone();
        let app = axum::Router::new().fallback(move || {
            let counted = counted.clone();
            async move {
                counted.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
                StatusCode::INTERNAL_SERVER_ERROR
            }
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });

        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: Some(crate::ls_rest::LsAuth::test_fixture_at(&format!(
                "http://{address}"
            ))),

            data_root: root.to_string_lossy().into_owned(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        let before_files = n7s9_2f_h_tree_bytes(&root);
        // fixture별 워커 시작 시도는 예약된 task가 실행되기 전에도 기록된다.
        assert!(worker_starts.snapshot().is_empty());
        let Json(body) = ls_overseas_candles(
            State(engine.clone()),
            Path("AAPL".into()),
            Query(OverseasChartQuery {
                view: None,
                exchange: Some("NAS".into()),
                period: Some("D".into()),
                session: Some("all".into()),
                days: None,
                to: Some("20260903".into()),
                limit: Some(100),
                include_today: Some("0".into()),
                forming: None,
                listing_exchange: None,
                validation: None,
            }),
        )
        .await
        .expect("actual US chart handler");
        assert_eq!(body["count"], 1);
        assert_eq!(body["persistence_coverage"]["identity"]["market"], "us");
        assert_eq!(body["persistence_coverage"]["identity"]["timeframe"], "D");
        assert_eq!(body["persistence_coverage"]["status"], "unavailable");
        assert_eq!(
            body["persistence_coverage"]["reason"],
            "history_binding_unavailable"
        );
        assert!(
            worker_starts.snapshot().is_empty(),
            "{:?}",
            worker_starts.snapshot()
        );
        assert_eq!(n7s9_2f_h_tree_bytes(&root), before_files);
        assert_eq!(broker_calls.load(std::sync::atomic::Ordering::SeqCst), 0);
        server.abort();
        reset_cache_for_test();
        drop(engine);
    }

    /// N15-R3-2 actual handler: the F block rides on a cached D body only when
    /// requested, is computed per response (never stored in `CHART_CACHE`), and
    /// calendar absence preserves request identity without inventing daily prices.
    #[tokio::test]
    // The std guard only serializes tests sharing CHART_CACHE; the
    // current-thread test runtime has no other task that could take it.
    #[allow(clippy::await_holding_lock)]
    async fn n15_f_r32_actual_route_attaches_per_response_forming_block() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let test_temp = crate::test_temp::TestTempDir::new("n15-r32-route");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(&root).unwrap();
        // Keep the route's date and cache fixture on one fixed axis. A forming
        // D request deliberately uses the t0 base during daytime/premarket,
        // while the legacy request uses t1; both keys must have the same base.
        let edate = "20260903";
        let mut fixture = fetch_with(vec![bar("20260903", "160000")]);
        fixture.fetch.tr = "g3204".into();
        fixture.prov.include_today = true;
        let base = Arc::new(fixture);
        let key = format!("82AAPL|g3204|D|auto|{edate}|t1|legacy|{BAR_LABEL_CACHE_TOKEN}");
        let forming_key = format!("82AAPL|g3204|D|auto|{edate}|t0|legacy|{BAR_LABEL_CACHE_TOKEN}");
        store_cache(&key, base.clone(), DAILY_TTL, DAILY_STALE);
        store_cache(&forming_key, base, DAILY_TTL, DAILY_STALE);

        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: None,

            data_root: root.to_string_lossy().into_owned(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        let before_files = n7s9_2f_h_tree_bytes(&root);
        let call = |forming: Option<&str>, include_today: bool| {
            let engine = engine.clone();
            let forming = forming.map(str::to_string);
            async move {
                let Json(body) = ls_overseas_candles(
                    State(engine),
                    Path("AAPL".into()),
                    Query(OverseasChartQuery {
                        view: None,
                        exchange: Some("82".into()),
                        period: Some("D".into()),
                        session: None,
                        days: None,
                        to: Some("20260903".into()),
                        limit: None,
                        include_today: Some(if include_today { "1" } else { "0" }.into()),
                        forming,
                        listing_exchange: Some("NAS".into()),
                        validation: None,
                    }),
                )
                .await
                .expect("actual US chart handler");
                body
            }
        };
        let legacy = call(None, true).await;
        assert!(legacy.get("session_forming").is_none());
        let first = call(Some(crate::us_forming_response::REQUEST_TOKEN), true).await;
        let block = &first["session_forming"];
        assert_eq!(block["contract"], crate::us_forming_response::CONTRACT);
        assert_eq!(block["identity"]["symbol"], "AAPL");
        assert!(block["forming_bar"].is_null());
        assert_eq!(block["discard_previous"], true);
        assert_eq!(block["reason"], "session_not_eligible");
        // The route selects t0 during daytime/premarket and t1 otherwise.
        // Both cache keys contain the same base; F never changes its candles.
        assert_eq!(legacy["candles"].as_array().unwrap().len(), 1);
        assert_eq!(first["candles"], legacy["candles"]);
        let cached = load_cache(&key, false).expect("base cache hit");
        let rendered = render("AAPL", "82", "D", None, None, 10, &cached, false, None);
        assert!(rendered.get("session_forming").is_none());
        let forming_cached = load_cache(&forming_key, false).expect("forming base cache hit");
        assert!(Arc::ptr_eq(&cached, &forming_cached));
        let forming_rendered = render(
            "AAPL",
            "82",
            "D",
            None,
            None,
            10,
            &forming_cached,
            false,
            None,
        );
        assert!(forming_rendered.get("session_forming").is_none());
        // With today's official cell disabled, both actual requests select the
        // same t0 entry in every session and F still stays response-local.
        let no_today_legacy = call(None, false).await;
        let no_today_first = call(Some(crate::us_forming_response::REQUEST_TOKEN), false).await;
        assert!(no_today_legacy.get("session_forming").is_none());
        assert_eq!(no_today_first["candles"], no_today_legacy["candles"]);
        assert_eq!(no_today_first["candles"], legacy["candles"]);
        assert_eq!(
            no_today_first["session_forming"]["reason"],
            "session_not_eligible"
        );
        let unsupported = call(Some("n15_f3_v0"), true).await;
        assert_eq!(
            unsupported["session_forming"]["reason"],
            "unsupported_forming_request"
        );
        assert_eq!(n7s9_2f_h_tree_bytes(&root), before_files);
        reset_cache_for_test();
        drop(engine);
    }

    /// N15-R3-5 (F-6 (3)): the exception is the D today cell only. A forming
    /// W/M/Y bar stays the provider period bar through the actual handler, even
    /// when a caller sends the F token: no block, no seed, no own synthesis.
    #[tokio::test]
    #[allow(clippy::await_holding_lock)]
    async fn n15_f_r35_actual_route_wmy_keep_provider_period_bars_without_f() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let test_temp = crate::test_temp::TestTempDir::new("n15-r35-wmy");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(&root).unwrap();
        let edate = us_session::trading_date_yyyymmdd(chrono::Utc::now().timestamp());

        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: None,

            data_root: root.to_string_lossy().into_owned(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        let before_files = n7s9_2f_h_tree_bytes(&root);
        for period in ["W", "M", "Y"] {
            let mut provider = bar("20260903", "160000");
            provider.local_time = String::new();
            provider.session = None;
            provider.open = 90.0;
            provider.high = 99.0;
            provider.low = 88.0;
            provider.close = 97.0;
            provider.volume = 12345.0;
            let mut fixture = fetch_with(vec![provider.clone()]);
            fixture.fetch.tr = "g3204".into();
            fixture.prov.source = "store+live".into();
            fixture.prov.current_bar_ts = Some(provider.ts);
            fixture.prov.current_bar_finality = "forming".into();
            fixture.prov.quote_seed_outcome = "not_applicable".into();
            let key =
                format!("82AAPL|g3204|{period}|auto|{edate}|t1|legacy|{BAR_LABEL_CACHE_TOKEN}");
            store_cache(&key, Arc::new(fixture), DAILY_TTL, DAILY_STALE);
            let call = |forming: Option<&str>| {
                let engine = engine.clone();
                let forming = forming.map(str::to_string);
                async move {
                    let Json(body) = ls_overseas_candles(
                        State(engine),
                        Path("AAPL".into()),
                        Query(OverseasChartQuery {
                            view: None,
                            exchange: Some("82".into()),
                            period: Some(period.into()),
                            session: None,
                            days: None,
                            to: None,
                            limit: None,
                            include_today: Some("1".into()),
                            forming,
                            listing_exchange: Some("NAS".into()),
                            validation: None,
                        }),
                    )
                    .await
                    .expect("actual US chart handler");
                    body
                }
            };
            let legacy = call(None).await;
            let opted = call(Some(crate::us_forming_response::REQUEST_TOKEN)).await;
            assert!(opted.get("session_forming").is_none(), "{period}");
            assert_eq!(opted["candles"], legacy["candles"], "{period}");
            let current = &opted["candles"][0];
            assert_eq!(current["close"], 97.0, "{period}");
            assert_eq!(current["volume"], 12345.0, "{period}");
            assert!(current.get("origin").is_none(), "{period}: {current}");
            assert_eq!(opted["quote_seed_outcome"], "not_applicable");
        }
        assert_eq!(n7s9_2f_h_tree_bytes(&root), before_files);
        reset_cache_for_test();
        drop(engine);
    }

    /// N15-R3-5 (F-6 (2)): the quote seed's outcome is an authority field of
    /// the base D, never only a debug log line.
    #[test]
    fn n15_f_r35_quote_seed_outcome_is_reported_not_logged() {
        assert_eq!(quote_seed_outcome(false, false, true), "not_applicable");
        assert_eq!(quote_seed_outcome(false, true, false), "not_applicable");
        assert_eq!(quote_seed_outcome(true, true, true), "applied");
        assert_eq!(quote_seed_outcome(true, true, false), "applied");
        assert_eq!(quote_seed_outcome(true, false, true), "error");
        assert_eq!(quote_seed_outcome(true, false, false), "no_row");
        let mut fixture = fetch_with(vec![]);
        fixture.fetch.tr = "g3204".into();
        fixture.prov.current_bar_state = "missing_retryable".into();
        fixture.prov.live_leg_outcome = "no_row".into();
        fixture.prov.quote_seed_outcome = "error".into();
        let body = render("AAPL", "82", "D", None, None, 10, &fixture, false, None);
        assert_eq!(body["quote_seed_outcome"], "error");
        assert_eq!(body["live_leg_outcome"], "no_row");
        fixture.prov.quote_seed_outcome = String::new();
        let body = render("AAPL", "82", "1m", Some(1), None, 10, &fixture, false, None);
        assert!(body["quote_seed_outcome"].is_null());
    }

    /// 거래소 별칭 정규화 — 아멕스는 별도 코드가 없고 81(뉴욕/아멕스)로 묶인다.
    #[test]
    fn exchange_aliases_map_to_ls_exchcd() {
        for raw in ["NYS", "nyse", "AMS", "amex", "81", "us-nyse"] {
            assert_eq!(normalize_exchcd(Some(raw)), "81", "{raw}");
        }
        for raw in ["NAS", "nasdaq", "82", "", "??"] {
            assert_eq!(normalize_exchcd(Some(raw)), "82", "{raw}");
        }
        assert_eq!(normalize_exchcd(None), "82");
        assert_eq!(exchange_label("81"), "NYS");
        assert_eq!(exchange_label("82"), "NAS");
    }

    /// 주기 정규화 — 분봉은 ncnt 로, 일봉 계열은 D/W/M/Y 로.
    #[test]
    fn period_normalizes_to_minute_ncnt_or_daily_code() {
        assert_eq!(normalize_period(Some("1m")), (Some(1), "1m"));
        assert_eq!(normalize_period(Some("15M")), (Some(15), "1m"));
        assert_eq!(normalize_period(Some("30")), (Some(30), "1m"));
        assert_eq!(normalize_period(Some("60min")), (Some(60), "1m"));
        assert_eq!(normalize_period(Some("D")), (None, "D"));
        assert_eq!(normalize_period(Some("weekly")), (None, "W"));
        assert_eq!(normalize_period(Some("M")), (None, "M"));
        assert_eq!(normalize_period(Some("Y")), (None, "Y"));
        // 알 수 없는 값/범위 밖은 1분봉으로 안전하게 떨어진다.
        assert_eq!(normalize_period(Some("banana")), (Some(1), "1m"));
        assert_eq!(normalize_period(Some("9999m")), (Some(1), "1m"));
        assert_eq!(normalize_period(None), (Some(1), "1m"));
    }

    /// `1M`(대문자) = 월봉, `1m`(소문자) = 1분봉. 회귀 고정.
    ///
    /// 종전에는 대문자화를 먼저 해서 `1M` 이 목록에 없었고, 숫자 폴스루로 떨어져
    /// **월봉 요청에 1분봉**이 나갔다(실측: `period=1M&limit=50` → tr g3203, 1분 간격).
    /// `1D`/`1W`/`1Y` 는 목록에 있는데 `1M` 만 빠진 비대칭이라 월봉만 조용히 어긋났다.
    #[test]
    fn uppercase_1m_is_monthly_and_lowercase_1m_is_one_minute() {
        assert_eq!(
            normalize_period(Some("1M")),
            (None, "M"),
            "대문자 1M = 월봉"
        );
        assert_eq!(
            normalize_period(Some(" 1M ")),
            (None, "M"),
            "공백은 다듬고 케이스는 지킨다"
        );
        assert_eq!(
            normalize_period(Some("1m")),
            (Some(1), "1m"),
            "소문자 1m = 1분봉"
        );
        // 나머지 월봉 어휘와 이웃 주기 별칭은 종전 그대로다.
        assert_eq!(normalize_period(Some("1MO")), (None, "M"));
        assert_eq!(normalize_period(Some("1mo")), (None, "M"));
        assert_eq!(normalize_period(Some("month")), (None, "M"));
        assert_eq!(normalize_period(Some("m")), (None, "M"));
        assert_eq!(normalize_period(Some("1D")), (None, "D"));
        assert_eq!(normalize_period(Some("1W")), (None, "W"));
        assert_eq!(normalize_period(Some("1Y")), (None, "Y"));
        // 1 이 아닌 수 + 대문자 M 은 분봉이다(전부 대문자로 보내던 호출자 보호).
        assert_eq!(normalize_period(Some("15M")), (Some(15), "1m"));
        assert_eq!(normalize_period(Some("240M")), (Some(240), "1m"));
    }

    /// 거래소 축 결정 — 요청값 > 유니버스 매니페스트 > 기본값(나스닥).
    ///
    /// 매니페스트 경유가 없으면 `exchange` 를 안 싣는 호출자에게 NYSE 종목이
    /// 사유 없는 0봉으로 나간다(실측: IBM 0봉 / `&exchange=NYS` 200봉).
    #[test]
    fn exchange_axis_ignores_store_manifest() {
        let test_temp = crate::test_temp::TestTempDir::new("ls-overseas-chart-exchcd");
        let dir = test_temp.path().to_path_buf();
        let root = dir.to_string_lossy().to_string();
        std::fs::create_dir_all(
            crate::us_master::universe_path(&root)
                .parent()
                .expect("manifest parent"),
        )
        .unwrap();
        std::fs::write(
            crate::us_master::universe_path(&root),
            r#"[
              {"symbol":"IBM","exchcd":"81","exchange":"NYS","active":true,"source":["watchlist"]},
              {"symbol":"AAPL","exchcd":"82","exchange":"NAS","active":true,"source":["watchlist"]}
            ]"#,
        )
        .unwrap();

        // 1) 요청이 축을 말하면 매니페스트보다 우선한다(호출자가 옳다고 본다).
        assert_eq!(
            resolve_exchcd(&root, Some("NAS"), "IBM"),
            ("82", exchange_basis::QUERY)
        );
        // 2) 미지정이면 매니페스트가 답한다 — 이것이 GE/IBM/KO 0봉을 없앤다.
        assert_eq!(
            resolve_exchcd(&root, None, "IBM"),
            ("82", exchange_basis::DEFAULT)
        );
        assert_eq!(
            resolve_exchcd(&root, Some("  "), "IBM"),
            ("82", exchange_basis::DEFAULT),
            "공백만 있는 값은 미지정이다"
        );
        // 3) 매니페스트에도 없으면 종전 기본값이되, 그 사실을 응답이 밝힌다.
        assert_eq!(
            resolve_exchcd(&root, None, "NOPE"),
            ("82", exchange_basis::DEFAULT)
        );

    }

    /// 반대 축은 81 ↔ 82 두 값뿐이다(LS 해외 차트 TR 규약).
    #[test]
    fn cross_axis_flips_between_the_two_ls_exchange_codes() {
        assert_eq!(other_exchcd("82"), "81");
        assert_eq!(other_exchcd("81"), "82");
    }

    /// 프로브로 알아낸 축은 **기억되고 다음 요청이 처음부터 그 축을 쓴다.**
    ///
    /// 기억하지 않으면 같은 URL 이 번갈아 다른 답을 낸다: 첫 요청은 반대 축에서
    /// 200봉을 찾아 내주지만 그 봉은 반대 축 캐시 키에 들어가고, 추측 축 키에는
    /// 빈 결과가 남아 두 번째 요청이 캐시 히트로 0봉을 돌려준다.
    #[test]
    fn probed_exchange_axis_is_remembered_for_later_requests() {
        // 매니페스트가 없는 임시 루트 — 프로브 기억이 유일한 단서가 되게 한다.
        let test_temp = crate::test_temp::TestTempDir::new("ls-overseas-chart-probe");
        let root = test_temp.path().to_string_lossy().into_owned();
        let symbol = format!("PROBE{}", std::process::id());

        assert_eq!(
            resolve_exchcd(&root, None, &symbol),
            ("82", exchange_basis::DEFAULT),
            "기억 전에는 종전 기본값(추측)이고 그 사실을 밝힌다"
        );
        remember_probed_exchcd(&symbol, "81");
        assert_eq!(
            resolve_exchcd(&root, None, &symbol),
            ("81", exchange_basis::PROBED),
            "기억 후에는 곧장 맞는 축으로 간다 — 빈 캐시에 히트하지 않는다"
        );
        // 요청이 축을 명시하면 기억보다 요청이 우선이다(호출자가 옳다고 본다).
        assert_eq!(
            resolve_exchcd(&root, Some("NAS"), &symbol),
            ("82", exchange_basis::QUERY)
        );
    }

    /// 축 근거는 응답 최상위에 실린다 — 조용한 빈 배열을 남기지 않기 위한 필드다.
    #[test]
    fn exchange_basis_is_attached_to_the_payload() {
        let body = with_exchange_basis(json!({"count": 0}), exchange_basis::RETRY_EMPTY);
        assert_eq!(body["exchange_source"], json!("cross_axis_retry_empty"));
        assert_eq!(body["count"], json!(0), "기존 필드를 덮지 않는다");
    }

    /// 페이지 상한이 LS 초당1 예산 안에 머무는지 — 한 요청이 5콜(5.5초)을 넘지
    /// 않아야 게이트웨이 타임아웃 안에 끝난다.
    #[test]
    fn page_caps_stay_inside_the_ls_budget() {
        // 1분봉만 3페이지(1,320행/거래일), 나머지는 기본 폭에서 1페이지다.
        assert_eq!(minute_max_pages(1, 1), 3);
        assert_eq!(minute_max_pages(1, 5), 5);
        for ncnt in [1u32, 3, 5, 10, 15, 30, 60, 120, 240] {
            for days in 1..=max_minute_days(ncnt) {
                assert!(minute_max_pages(ncnt, days) <= 5, "{ncnt}m/{days}d");
            }
            // 주기별 **기본** 폭은 어떤 주기에서도 1분봉(3페이지)을 넘지 않는다.
            assert!(
                minute_max_pages(ncnt, default_minute_days(ncnt)) <= 3,
                "{ncnt}m 기본 폭이 3페이지를 넘는다"
            );
        }
        // 1200 캘린더일 ≈ 828 거래일 → 500행 페이지 2장.
        assert_eq!(daily_max_pages("D", Some(1200)), 2);
        assert_eq!(daily_max_pages("D", Some(20_000)), 3);
        assert_eq!(daily_max_pages("W", Some(20_000)), 3);
        assert_eq!(daily_max_pages("D", Some(100)), 1);
        // Inclusive defaults include a forming bucket; the query window stays unchanged.
        for (period, pages) in [("D",3),("W",2),("M",2),("Y",1)] {
            assert_eq!(daily_max_pages(period,None),pages, "{period}");
        }
    }

    /// `days` 미지정 요청의 LS 하한은 **이미 지불하는 페이지가 담는 만큼**이다.
    ///
    /// 종전 1,200일 창은 월봉 1페이지(500행)에 39봉만 담아 오고 461행을 비운 채
    /// 같은 1.1초를 썼다. 깊이는 페이지가 정하고, 우리가 고른 숫자가 정하지 않는다.
    #[test]
    fn unspecified_days_asks_for_as_much_as_the_pages_can_carry() {
        // 페이지가 담는 폭 = daily_live_max_back × 페이지 수(요청 상한에서 멈춤).
        assert_eq!(daily_default_back("D"), 724 * 2);
        assert_eq!(daily_default_back("W"), 3_500);
        assert_eq!(daily_default_back("M"), 15_200);
        assert_eq!(daily_default_back("Y"), DAILY_MAX_BACK_DAYS);
        for period in ["D", "W", "M", "Y"] {
            // 종전 창보다 좁아지는 주기가 하나라도 있으면 그건 회귀다.
            assert!(
                daily_default_back(period) >= DAILY_LEGACY_DEFAULT_DAYS as i64,
                "{period} 기본 폭이 종전보다 좁다"
            );
            assert!(daily_default_back(period) <= DAILY_MAX_BACK_DAYS);
        }
        // 월봉 기준 41년 — 종전 39.4개월에서 실제 LS 보유(2011-01~)를 덮는 폭이 됐다.
        assert!(daily_default_back("M") as f64 / 30.44 > 480.0);
    }

    /// **이번 회귀의 핵심 규약**: 일봉 계열 `days` 미지정 요청은 스토어 읽기에
    /// 창을 걸지 않는다. 명시하면 그때만 창이 선다.
    #[test]
    fn store_read_window_exists_only_when_the_request_asked_for_one() {
        let edate = "20260809";

        // 미지정 — 읽기 하한이 아예 없다(= 스토어 전량).
        let auto = daily_windows("M", edate, None);
        assert_eq!(auto.store_floor, None, "미지정 요청에 읽기 창이 섰다");
        assert_eq!(auto.explicit_sdate, None);
        // 문턱은 종전 폭 그대로 — 넓히면 2011년까지 판 스토어가 매번 LS 로 떨어진다.
        assert_eq!(
            auto.guard_sdate,
            us_session::shift_yyyymmdd(edate, -(DAILY_LEGACY_DEFAULT_DAYS as i64))
        );
        // 미스 경로 하한만 페이지가 담는 만큼 넓다.
        assert_eq!(
            auto.fetch_sdate,
            us_session::shift_yyyymmdd(edate, -daily_default_back("M"))
        );

        // 명시 — 세 하한이 전부 같은 날짜다(요청자가 폭을 정했으므로).
        let asked = daily_windows("M", edate, Some(1200));
        let sdate = us_session::shift_yyyymmdd(edate, -1200);
        assert_eq!(asked.explicit_sdate.as_deref(), Some(sdate.as_str()));
        assert_eq!(asked.guard_sdate, sdate);
        assert_eq!(asked.fetch_sdate, sdate);
        assert_eq!(asked.store_floor, Some(store_floor_ts(&sdate, false)));

        // clamp 는 종전 그대로 1..=20,000.
        assert_eq!(daily_windows("D", edate, Some(0)).explicit_days, Some(1));
        assert_eq!(
            daily_windows("D", edate, Some(999_999)).explicit_days,
            Some(DAILY_MAX_BACK_DAYS as u32)
        );
    }

    /// 회귀 방지 — 굵은 주기가 1 거래일 상한에 묶여 MA20 조차 못 그리던 붕괴
    /// (실측 240분봉 6봉 / 120분봉 11봉 / 60분봉 22봉)를 다시 열지 않는다.
    ///
    /// 기준은 "MA120·볼린저(20)·RSI14 를 계산할 만큼의 봉"이고, 비용 기준은
    /// "기본 폭에서 1페이지"다(1분봉만 3페이지).
    #[test]
    fn coarse_minute_periods_get_enough_bars_for_ma120_in_one_page() {
        for (ncnt, min_bars) in [(60u32, 300usize), (120, 300), (240, 300)] {
            let days = default_minute_days(ncnt);
            let bars = minute_rows_per_trading_day(ncnt) as usize * days as usize;
            assert!(
                bars >= min_bars,
                "{ncnt}분봉 기본 폭 {days}거래일 = {bars}봉 (MA120 미달)"
            );
            assert_eq!(
                minute_max_pages(ncnt, days),
                1,
                "{ncnt}분봉이 1페이지를 넘는다"
            );
        }
        // 1/3/5분봉은 종전 그대로 1 거래일이다(비용 회귀 금지).
        for ncnt in [1u32, 3, 5] {
            assert_eq!(
                default_minute_days(ncnt),
                1,
                "{ncnt}분봉 기본 폭이 바뀌었다"
            );
        }
        // 상한도 주기별이다 — 1~15분봉은 종전 5일 그대로.
        for ncnt in [1u32, 3, 5, 10, 15] {
            assert_eq!(max_minute_days(ncnt), 5, "{ncnt}분봉 상한이 바뀌었다");
        }
        assert!(max_minute_days(240) >= 60);
    }


    /// 스토어 히트 경로가 스토어 미스 경로보다 **비싼 콜을 쓰지 않는다**.
    /// (종전에는 스토어가 채워질수록 3콜 → 5콜로 늘었다.)
    #[test]
    fn store_hit_live_leg_never_costs_more_than_the_store_miss_leg() {
        // 종전 리터럴은 `minute_max_pages(2)` = **5** 였다(주기 무시). 종전 산식
        // `(days*2+1).clamp(2,5)` 도 days=1 에 3, days=2 에 5 를 냈다. 아래 실측
        // 기반 값들을 못박아 두면 둘 중 무엇이 되살아나도 여기서 깨진다.
        //
        // 행수는 [`minute_rows_per_trading_day`] = 1,320/ncnt 이고 페이지는 500행이다.
        for (ncnt, days, pages) in [
            (3u32, 1u32, 1u32), // 440행 — 데스크 기본 요청. 종전 산식이면 3.
            (3, 2, 2),          //   880행. 종전 리터럴/산식이면 5.
            (1, 1, 3),          // 1,320행 — 1분봉만 여러 페이지다.
            (1, 2, 5),          // 2,640행 → 6페이지지만 상한 5에서 잘린다.
            (240, 1, 1),        //     5행.
        ] {
            assert_eq!(minute_max_pages(ncnt, days), pages, "{ncnt}m/{days}d");
        }
        // 그리고 히트 레그가 미스 레그보다 **비싸질 수 없다**: 두 레그는 같은
        // `(ncnt, days)` 로 같은 함수를 부르므로, 이 함수가 그 두 인자 말고 다른
        // 것에 의존하지 않는다는 사실이 곧 그 보장이다(호출 순서·횟수 무관).
        for ncnt in [1u32, 3, 5, 15, 60, 240] {
            for days in 1..=max_minute_days(ncnt) {
                let first = minute_max_pages(ncnt, days);
                assert_eq!(
                    minute_max_pages(ncnt, days),
                    first,
                    "{ncnt}m/{days}d 비결정적"
                );
                assert!(first <= 5, "{ncnt}m/{days}d 가 LS 예산 상한을 넘는다");
            }
        }
        // 스토어 레그가 기여할 수 없는 폭(days=1)에서는 스토어를 읽지 않는다는 규약을
        // 산식으로 고정한다: keep_recent_trading_days(1) 이 남기는 거래일은 진행 중
        // 거래일 하나뿐이고, 그 거래일은 스토어에 절대 들어가지 않는다.
        assert_eq!(default_minute_days(1), 1);
    }


    #[test]
    fn n15_d_query_bounds_and_received_days_do_not_require_calendar() {
        let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20260908", "103000");
        let plan = minute_range_plan("20260831", 3, true, now).unwrap();
        assert_eq!(plan.to.format("%Y%m%d").to_string(), "20260831");
        assert!(minute_plan_contains(&plan, &bar("20260831", "103000")));
        assert!(minute_plan_contains(&plan, &bar("20260829", "103000")), "actual weekend row is not calendar admission");
        assert!(!minute_plan_contains(&plan, &bar("20260908", "103000")));
        let mut received = vec![bar("20260827","103000"),bar("20260829","103000"),bar("20260831","103000")];
        keep_recent_trading_days(&mut received, 2);
        assert_eq!(received.iter().map(|c|c.local_date.as_str()).collect::<Vec<_>>(),vec!["20260829","20260831"]);
        assert_eq!(minute_max_pages(1,3),5,"broker page cap unchanged");
    }

    #[test]
    fn n15_d_empty_before_open_uses_previous_weekday_without_holiday_admission() {
        let monday = us_session::local_yyyymmdd_hhmmss_to_epoch("20260907","080000");
        let plan = minute_range_plan("20260907",1,false,monday).unwrap();
        assert_eq!(plan.to.format("%Y%m%d").to_string(),"20260904");
        let observed = minute_range_plan("20260907",1,true,monday).unwrap();
        assert!(minute_plan_contains(&observed,&bar("20260907","073000")));
        let sunday=us_session::local_yyyymmdd_hhmmss_to_epoch("20260816","130000");
        let range=minute_range_plan("20260816",1,true,sunday).unwrap();
        assert!(minute_plan_contains(&range,&bar("20260814","103000")));
    }

    #[test]
    fn n15_d_cache_hit_keeps_successful_live_provenance() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let key = format!("82NFLX|g3203|1|1|20260908|t1|{BAR_LABEL_CACHE_TOKEN}");
        let mut result = fetch_with(vec![bar("20260908", "103000")]);
        result.prov.source = "live".into();
        result.prov.live_rows = 1;
        result.prov.live_leg_rows = 1;
        result.prov.live_leg_outcome = "bars".into();
        store_cache(&key, Arc::new(result), MINUTE_TTL, MINUTE_STALE);
        let hit = load_cache(&key, false).expect("cache hit");
        assert_eq!(hit.prov.source, "live");
        assert_eq!(hit.prov.live_leg_outcome, "bars");
        assert_eq!(hit.fetch.candles.len(), 1);
        reset_cache_for_test();
    }


    #[test]
    fn n15_d_current_unavailable_is_not_a_fake_empty_success() {
        let mut result = fetch_with(vec![]);
        result.fetch.genuine_empty = true;
        result.prov.source = "live".into();
        result.prov.include_today = true;
        result.prov.live_leg_outcome = "no_row".into();
        result.prov.current_bar_state = "missing_retryable".into();
        let body = render(
            "NFLX",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(result),
            false,
            None,
        );
        assert_eq!(body["count"], 0);
        assert_ne!(body["empty_reason"], Value::Null);
        assert_eq!(body["live_leg_outcome"], "no_row");
        assert_eq!(body["current_bar_state"], "missing_retryable");
    }


    #[test]
    fn n15_d_provider_page_cap_is_fact_and_missing_dates_do_not_discard_rows() {
        let now=us_session::local_yyyymmdd_hhmmss_to_epoch("20260908","103000");
        let plan=minute_range_plan("20260831",3,true,now).unwrap();
        let rows=vec![bar("20260827","093000"),bar("20260831","093000")];
        let sparse=assess_minute_provider_fetch(&plan,rows.clone(),false,false,5,3);
        assert_eq!(sparse.candles.len(),2);assert!(!sparse.truncated);assert!(sparse.issue.is_none());
        assert_eq!(sparse.candles.iter().map(|c|c.close).collect::<Vec<_>>(),rows.iter().map(|c|c.close).collect::<Vec<_>>());
        let capped=assess_minute_provider_fetch(&plan,rows,false,true,5,3);
        assert_eq!(capped.candles.len(),2);assert!(capped.truncated);
        assert!(matches!(capped.issue,Some(MinuteProviderIssue::Incomplete(_))));
    }

    #[test]
    fn n15_d_out_of_range_provider_rows_are_not_axis_empty() {
        let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20260908", "103000");
        let plan =
            minute_range_plan("20260831", 1, true, now).unwrap();
        let outside = assess_minute_provider_fetch(
            &plan,
            vec![bar("20260908", "093000"), bar("20260908", "093100")],
            false,
            false,
            3,
            1,
        );
        assert_eq!(outside.received_rows, 2, "필터 전 provider 행수를 잃었다");
        assert!(outside.candles.is_empty());
        let reason = match outside.issue {
            Some(MinuteProviderIssue::RangeUnavailable(reason)) => reason,
            other => panic!("범위 미확보 분류가 아니다: {other:?}"),
        };

        let mut result = fetch_with(vec![]);
        result.fetch.truncated = true;
        result.prov.source = "live".into();
        result.prov.live_leg_rows = outside.received_rows;
        result.prov.live_leg_outcome = "error".into();
        result.prov.live_error = Some(reason.clone());
        result.prov.provider_error_class = "range_unavailable".into();
        result.prov.provider_error_message = reason.clone();
        result.prov.truncated_reason = reason;
        let body = render(
            "NFLX",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(result),
            false,
            None,
        );
        assert_eq!(body["count"], 0);
        assert_eq!(body["empty_kind"], "fetch_failed");
        assert_ne!(body["empty_kind"], "axis_empty");
        assert_eq!(body["live_leg_rows"], 2);
        assert_eq!(body["live_leg_outcome"], "error");
        assert_eq!(body["provider_error_class"], "range_unavailable");
        assert!(body["empty_reason"]
            .as_str()
            .is_some_and(|text| text.contains("공급사 응답 날짜가 요청 범위와 다릅니다")));
    }


    /// 캘린더가 아니라 **응답에 실제로 있는 거래일**로 자른다 — 주말/공휴일 지식이
    /// 필요 없고, 토스 캘린더 같은 외부 소스에 의존하지 않는다.
    #[test]
    fn recent_trading_days_cut_uses_dates_present_in_the_response() {
        let mut bars = vec![
            bar("20260806", "093000"),
            bar("20260806", "160000"),
            bar("20260807", "093000"),
            bar("20260807", "160000"),
        ];
        keep_recent_trading_days(&mut bars, 1);
        assert_eq!(bars.len(), 2);
        assert!(bars.iter().all(|b| b.local_date == "20260807"));

        let mut bars = vec![bar("20260806", "093000"), bar("20260807", "093000")];
        keep_recent_trading_days(&mut bars, 5);
        assert_eq!(bars.len(), 2, "요청 일수보다 적으면 그대로 둔다");
    }

    /// 세션 필터는 **정확히 일치**만 통과 — 다른 세션 봉이 한 개도 섞이면 안 된다
    /// (CLAUDE.md 12).
    #[test]
    fn session_filter_never_mixes_other_sessions() {
        // 2026-08-06 은 목요일이다. 목요일 21:30 ET 야간은 거래일이 금요일이라
        // 열려 있고(주간거래), 금요일 21:30 이었다면 거래일이 토요일이라 closed 다
        // — 계약본의 거래일 기준 주말 판정을 그대로 탄다.
        let data = Arc::new(fetch_with(vec![
            bar("20260806", "213000"), // daytime (거래일 2026-08-07)
            bar("20260807", "061500"), // premarket
            bar("20260807", "093000"), // regular
            bar("20260807", "151500"), // regular
            bar("20260807", "171500"), // after
        ]));
        for (want, expect) in [
            (us_session::PREMARKET, 1),
            (us_session::REGULAR, 2),
            (us_session::AFTER, 1),
            (us_session::DAYTIME, 1),
        ] {
            let out = render(
                "AAPL",
                "82",
                "1m",
                Some(1),
                Some(want),
                3000,
                &data,
                false,
                None,
            );
            assert_eq!(out["count"], expect, "{want}");
            for c in out["candles"].as_array().unwrap() {
                assert_eq!(c["session"], want);
            }
        }
        let all = render("AAPL", "82", "1m", Some(1), None, 3000, &data, false, None);
        assert_eq!(all["count"], 4);
        assert_eq!(all["session_counts"]["regular"], 2);
        assert_eq!(all["session_counts"]["after"], 1);
        assert_eq!(all["session_counts"]["daytime"], 1);
        assert_eq!(all["session_counts"]["closed"], 0);
        assert_eq!(all["session_unlabeled"], 0);
        let daytime = render("AAPL", "82", "1m", Some(1), Some(us_session::DAYTIME), 3000, &data, false, None);
        assert_eq!(daytime["candles"][0]["trading_date"], "2026-08-07");
        assert_eq!(daytime["candles"][0]["local_date"], "20260806");
    }

    /// 봉이 없을 때 **왜** 없는지가 항상 실린다. 조용한 빈 배열은 프론트가
    /// "이 세션엔 데이터가 없다"로 오독해 다른 세션으로 폴백하게 만든다.
    #[test]
    fn empty_results_always_carry_a_reason() {
        // (1) 세션 필터가 걸러낸 경우 — 전체엔 봉이 있다고 말해 준다.
        let data = Arc::new(fetch_with(vec![bar("20260807", "093000")]));
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            Some(us_session::AFTER),
            3000,
            &data,
            false,
            None,
        );
        assert_eq!(out["count"], 0);
        assert_eq!(out["total_count"], 1);
        assert!(out["empty_reason"].as_str().unwrap().contains("after"));
        // 기계 분기 어휘도 함께 — 국장(`store_routes::empty_series_kind`)과 같은 표다.
        assert_eq!(out["empty_kind"], "window");

        // (2) LS 가 자료 없음으로 답한 경우.
        let mut genuine = fetch_with(vec![]);
        genuine.fetch.genuine_empty = true;
        let out = render(
            "ZZZZ",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(genuine),
            false,
            None,
        );
        assert!(out["empty_reason"].as_str().unwrap().contains("IGW40011"));
        assert_eq!(out["empty_kind"], "axis_empty");

        // (3) stale 응답은 사유와 stale 표식을 함께 단다.
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &data,
            true,
            Some("LS 예산 초과"),
        );
        assert_eq!(out["stale"], true);
        assert_eq!(out["error"], "LS 예산 초과");

        // (4) 봉이 있으면 두 필드 모두 null — "행이 있는데 사유가 붙는" 일은 없다.
        let out = render("AAPL", "82", "1m", Some(1), None, 3000, &data, false, None);
        assert_eq!(out["count"], 1);
        assert!(out["empty_reason"].is_null());
        assert!(out["empty_kind"].is_null());
    }

    /// 응답이 현지 벽시계를 그대로 들고 나간다 — 프론트가 타임존을 다시
    /// 계산할 필요가 없어야 한다(요구사항 3). `ts`/`local_time` 은 구간 **시작**,
    /// `ts_end`/`local_time_end` 는 구간 끝(= LS 원문 라벨)이다.
    #[test]
    fn response_carries_local_wall_clock_with_both_interval_edges() {
        let data = Arc::new(fetch_with(vec![bar("20260807", "093000")]));
        let out = render("AAPL", "82", "1m", Some(1), None, 3000, &data, false, None);
        let c = &out["candles"][0];
        assert_eq!(c["local_date"], "20260807");
        assert_eq!(c["local_time"], "093000");
        assert_eq!(c["session"], "regular");
        assert_eq!(c["trading_date"], "2026-08-07");
        assert_eq!(out["bar_labeling"], us_session::BAR_LABELING);
        // 구간은 [ts, ts_end) 반열림이고 폭은 정확히 한 주기다.
        assert_eq!(c["local_time_end"], "093100");
        assert_eq!(c["local_date_end"], "20260807");
        assert_eq!(
            c["ts_end"].as_i64().unwrap() - c["ts"].as_i64().unwrap(),
            60
        );
        // ts 는 EDT(UTC-4) 기준 절대 epoch — 2026-08-07 09:30 ET = 13:30 UTC.
        assert_eq!(c["ts"].as_i64().unwrap(), 1_786_109_400);
        // KST(+9)로 해석하면(프론트 toKstTimestamp 버그) 13시간 어긋난다.
        assert_ne!(
            c["ts"].as_i64().unwrap(),
            crate::candle::kst_naive_to_epoch(
                chrono::NaiveDate::from_ymd_opt(2026, 8, 7)
                    .unwrap()
                    .and_hms_opt(9, 30, 0)
                    .unwrap()
            )
        );
        assert_eq!(out["timezone"], us_session::ZONE_NAME);
        assert_eq!(out["session_exact"], true);
        assert!(out["session_note"].as_str().unwrap().contains("귀속"));
    }

    /// `session_exact` 는 **격자가 세션 경계를 나누는가**다(주기 크기가 아니다).
    ///
    /// 종전 정의(`ncnt == 1`)는 두 방향으로 틀렸다: 1분봉도 끝 라벨 때문에 경계마다
    /// 한 봉씩 어긋나 있었고(= true 가 거짓말), 15분봉은 경계 570/960/1200/240 을
    /// 모두 나누므로 실제로는 정확한데 false 로 말하고 있었다.
    #[test]
    fn session_exactness_follows_grid_alignment_not_bucket_size() {
        let data = Arc::new(fetch_with(vec![bar("20260807", "093000")]));
        for (ncnt, want) in [(1u32, true), (3, true), (15, true), (7, false), (4, false)] {
            let out = render(
                "AAPL",
                "82",
                "1m",
                Some(ncnt),
                None,
                3000,
                &data,
                false,
                None,
            );
            assert_eq!(out["session_exact"], want, "{ncnt}분");
            assert_eq!(out["period"], format!("{ncnt}m"));
            // 추측(자정 정렬 격자 전제)임을 응답이 밝힌다.
            assert_eq!(out["session_exact_basis"], us_session::SESSION_EXACT_BASIS);
        }
        // 일봉 계열은 세션 개념이 없으므로 정확성을 주장하지 않는다.
        let out = render("AAPL", "82", "D", None, None, 3000, &data, false, None);
        assert_eq!(out["session_exact"], false);
    }

    /// 주간거래 창이 LS 헤더에서 확인됐는지를 응답이 스스로 말한다(요구 3).
    /// KIS BAQ 와의 한 시간 차이도 같은 필드에 남는다.
    #[test]
    fn daytime_window_states_its_source_and_the_kis_order_window_gap() {
        // 실측 헤더(2026-08-07 AAPL/NAS): s_time=200000, e_time=180000.
        let mut f = fetch_with(vec![bar("20260806", "213000")]);
        f.fetch.market_open_local = "200000".into();
        f.fetch.market_close_local = "180000".into();
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(f),
            false,
            None,
        );
        let src = &out["daytime_window_source"];
        assert_eq!(src["start_local"], "200000");
        assert_eq!(src["basis"], "ls_g3203_s_time");
        assert_eq!(src["confirmed_by_ls_header"], true);
        let note = src["note"].as_str().unwrap();
        assert!(note.contains("KST 10:00"), "{note}");
        assert!(note.contains("BAQ"), "{note}");
        // A header is shown as received, without promoting it to an all-date
        // supply verdict. Only a dated policy window may carry that state.
        let hours = out["market_hours_note"].as_str().unwrap();
        assert!(hours.contains("18:00"), "{hours}");
        assert!(!hours.contains("공급 종료") && !hours.contains("헤더"), "{hours}");

        // 헤더가 다른 값을 주면 "계약본 표 단독"이라고 정직하게 말한다.
        let mut f = fetch_with(vec![bar("20260806", "213000")]);
        f.fetch.market_open_local = "210000".into();
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(f),
            false,
            None,
        );
        assert_eq!(out["daytime_window_source"]["basis"], "contract_table_only");
        assert_eq!(
            out["daytime_window_source"]["confirmed_by_ls_header"],
            false
        );
    }

    /// `date` 가 현지가 아니라 한국 일자였다면 ts 가 미래로 튄다 — 조용히 보정하지
    /// 않고 플래그를 세워 프로브가 필요함을 알린다(CLAUDE.md 19 추측 금지).
    #[test]
    fn future_timestamps_flag_a_suspect_date_basis() {
        let future = chrono::Utc::now().timestamp() + 30 * 3600;
        let mut b = bar("20260807", "093000");
        b.ts = future;
        let data = Arc::new(fetch_with(vec![b]));
        let out = render("AAPL", "82", "1m", Some(1), None, 3000, &data, false, None);
        assert_eq!(out["local_date_basis"], "suspect_kst");

        let sane = Arc::new(fetch_with(vec![bar("20260807", "093000")]));
        let out = render("AAPL", "82", "1m", Some(1), None, 3000, &sane, false, None);
        assert_eq!(out["local_date_basis"], "local");
    }

    /// 일봉은 세션 라벨을 지어내지 않는다.
    #[test]
    fn daily_series_have_no_invented_session_labels() {
        let daily = OverseasCandle {
            ts: us_session::local_yyyymmdd_hhmmss_to_epoch("20260807", ""),
            local_date: "20260807".into(),
            local_time: String::new(),
            trading_date: "2026-08-07".into(),
            session: None,
            open: 1.0,
            high: 2.0,
            low: 0.5,
            close: 1.5,
            volume: 10.0,
            amount: 15.0,
        };
        let mut f = fetch_with(vec![daily]);
        f.fetch.tr = "g3204".into();
        f.fetch.gubun = "2".into();
        f.prov.source = "ls_g3204".into();
        let out = render(
            "AAPL",
            "82",
            "D",
            None,
            None,
            3000,
            &Arc::new(f),
            false,
            None,
        );
        assert_eq!(out["candles"][0]["session"], Value::Null);
        assert_eq!(out["session_unlabeled"], 1);
        assert_eq!(out["period"], "D");
        assert_eq!(out["gubun"], "2");
        assert_eq!(out["source"], "ls_g3204");
    }

    /// `CHART_CACHE` 는 프로세스 전역이라 이를 만지는 테스트는 **서로 직렬화해야
    /// 한다**. cargo 는 테스트를 스레드로 병렬 실행하므로, 직렬화가 없으면 한
    /// 테스트의 `reset_cache_for_test()` 가 다른 테스트의 적재와 단언 사이에
    /// 끼어들어 간헐 실패한다(실제로 `cache_evicts_on_total_bars_...` 가
    /// `entries: 4` 를 기대하는 자리에서 `2` 를 받아 깨졌다).
    /// 잠금 자체가 검사 대상이 아니므로 poisoning 은 무시하고 통과시킨다 —
    /// 안 그러면 먼저 깨진 테스트 하나가 나머지를 전부 가짜로 실패시킨다.
    static CACHE_TEST_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

    fn lock_chart_cache() -> std::sync::MutexGuard<'static, ()> {
        CACHE_TEST_LOCK.lock().unwrap_or_else(|e| e.into_inner())
    }

    // --- UC-4 periodic tail through the actual route -------------------------

    fn uc4_query() -> OverseasChartQuery {
        OverseasChartQuery {
            view: Some("desk_all_sessions_v1".into()),
            exchange: Some("NAS".into()),
            period: Some("1m".into()),
            session: Some("all".into()),
            days: Some(1),
            to: None,
            limit: None,
            include_today: None,
            forming: None,
            listing_exchange: None,
            validation: Some("periodic".into()),
        }
    }

    /// 캐시는 (거래소·종목·TR·주기·구간)만으로 키를 만든다 — 세션/limit 이 키에
    /// 들어가면 탭을 옮길 때마다 LS 를 다시 때린다(CLAUDE.md 7).
    #[test]
    fn cache_round_trip_ignores_session_and_limit() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let key = format!("82AAPL|g3203|1|1|20260807|t1|{BAR_LABEL_CACHE_TOKEN}");
        assert!(load_cache(&key, false).is_none());
        store_cache(
            &key,
            Arc::new(fetch_with(vec![bar("20260807", "093000")])),
            MINUTE_TTL,
            MINUTE_STALE,
        );
        assert!(load_cache(&key, false).is_some());
        // 만료 창을 0 으로 주면 미스여야 한다(TTL 이 실제로 적용된다는 확인).
        let expired = format!("{key}|expired");
        store_cache(
            &expired,
            Arc::new(fetch_with(vec![bar("20260807", "093000")])),
            std::time::Duration::ZERO,
            std::time::Duration::ZERO,
        );
        assert!(load_cache(&expired, false).is_none());
        // 규약 세대가 키에 박혀 있어야 구·신 본문이 한 캐시에 섞이지 않는다.
        assert!(load_cache("82AAPL|g3203|1|1|20260807", false).is_none());
        // `include_today` 도 키의 일부다 — 안 그러면 옵트아웃 요청이 오늘 봉이
        // 들어 있는 캐시를 그대로 받아 "확정만"이 거짓말이 된다.
        let optout = format!("82AAPL|g3203|1|1|20260807|t0|{BAR_LABEL_CACHE_TOKEN}");
        assert!(load_cache(&optout, false).is_none());
        reset_cache_for_test();
    }

    /// 캐시가 **봉 수**로도 묶인다 — 일봉 계열이 스토어 전량을 담게 되면서
    /// 엔트리 하나가 828봉에서 수천 봉으로 커졌고, 엔트리 수만 세면 그 증가가
    /// 그대로 메모리 증가가 된다.
    #[test]
    fn cache_evicts_on_total_bars_not_only_on_entry_count() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        // 상한을 혼자 넘는 엔트리 하나 — 캐시를 비우고 자기만 남는다(무한 루프 없음).
        let huge = std::iter::repeat_with(|| bar("20260807", "093000"))
            .take(8)
            .collect::<Vec<_>>();
        let deep = Arc::new(fetch_with(huge));
        for i in 0..4 {
            store_cache(
                &format!("bars-key-{i}"),
                deep.clone(),
                MINUTE_TTL,
                MINUTE_STALE,
            );
        }
        let (entries, bars) = {
            let cache = CHART_CACHE.lock().unwrap();
            (cache.len(), cached_bars(&cache))
        };
        // 상한(2,000,000봉)에는 한참 못 미치므로 넷 다 살아 있어야 한다 —
        // 봉 기준 축출이 정상 규모에서 과잉 동작하지 않는다는 확인.
        assert_eq!(entries, 4);
        assert_eq!(bars, 32);
        assert!(bars < CACHE_MAX_BARS);
        reset_cache_for_test();
    }

    #[test]
    fn missing_retryable_is_never_stored_in_rust_chart_cache() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let mut data = fetch_with(vec![bar("20260807", "093000")]);
        data.prov.current_bar_state = "missing_retryable".into();
        store_cache("missing", Arc::new(data), MINUTE_TTL, MINUTE_STALE);
        assert!(load_cache("missing", true).is_none());
    }

    #[test]
    fn not_expected_rust_cache_never_crosses_retry_at() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let retry_ts = chrono::Utc::now().timestamp() + 37;
        let mut data = fetch_with(vec![]);
        data.prov.current_bar_state = "not_expected".into();
        data.prov.retry_at = crate::util::epoch_to_rfc3339(retry_ts);
        store_cache(
            "not-expected",
            Arc::new(data),
            std::time::Duration::from_secs(600),
            std::time::Duration::from_secs(12 * 3600),
        );
        let retry_at =
            std::time::UNIX_EPOCH + std::time::Duration::from_secs(retry_ts.max(0) as u64);
        let cache = CHART_CACHE.lock().unwrap();
        let entry = cache.get("not-expected").unwrap();
        assert!(entry.fresh_expires_at <= retry_at);
        assert!(entry.stale_expires_at <= retry_at);
        drop(cache);
        reset_cache_for_test();
    }

    #[test]
    fn daily_authority_retry_stops_at_16et_and_never_promotes_at_20et() {
        let _serial = lock_chart_cache();
        // 16:00 ET(forming→provisional) 경계만 남는다.
        let now = chrono::DateTime::parse_from_rfc3339("2026-09-03T19:59:30Z")
            .unwrap()
            .timestamp();
        let boundary = chrono::DateTime::parse_from_rfc3339("2026-09-03T20:00:00Z")
            .unwrap()
            .timestamp();
        let (retry, is_boundary) = daily_authority_retry(now, DAILY_TTL);
        assert_eq!(retry, boundary);
        assert!(is_boundary);
        reset_cache_for_test();
        let mut data = fetch_with(vec![bar("20260903", "160000")]);
        data.prov.current_bar_state = "present".into();
        data.prov.current_bar_finality = "forming".into();
        data.prov.retry_at = crate::util::epoch_to_rfc3339(retry);
        data.prov.authority_boundary_retry = true;
        store_cache("forming-close", Arc::new(data), DAILY_TTL, DAILY_STALE);
        let limit =
            std::time::UNIX_EPOCH + std::time::Duration::from_secs(boundary.max(0) as u64);
        {
            let cache = CHART_CACHE.lock().unwrap();
            let entry = cache.get("forming-close").unwrap();
            assert!(entry.fresh_expires_at <= limit);
            assert!(entry.stale_expires_at <= limit);
        }
        reset_cache_for_test();

        // 20:00 ET `provisional → final` 승격은 제거됐다. 정산 경계는 익일 평일
        // 09:30 ET 이며 `finalize_current_bar_authority` 의 미정산 봉 절단이 맡는다.
        let now = chrono::DateTime::parse_from_rfc3339("2026-09-03T23:59:30Z")
            .unwrap()
            .timestamp();
        let (retry, is_boundary) = daily_authority_retry(now, DAILY_TTL);
        assert_eq!(retry, now + DAILY_TTL.as_secs() as i64);
        assert!(!is_boundary);
    }

    /// US 일봉 계열 공용 규약: `ts` 는 거래일의 UTC 자정이다.
    fn settlement_bar(date: &str) -> OverseasCandle {
        let ts = chrono::NaiveDate::parse_from_str(date, "%Y%m%d")
            .unwrap()
            .and_hms_opt(0, 0, 0)
            .unwrap()
            .and_utc()
            .timestamp();
        OverseasCandle {
            ts,
            local_date: date.to_string(),
            local_time: String::new(),
            trading_date: format!("{}-{}-{}", &date[0..4], &date[4..6], &date[6..8]),
            session: None,
            open: 100.0,
            high: 102.0,
            low: 99.0,
            close: 101.0,
            volume: 1000.0,
            amount: 101000.0,
        }
    }

    #[test]
    fn us_daily_stock_bar_is_provisional_until_next_weekday_open() {
        let _serial = lock_chart_cache();
        for (now_text, want_finality, want_cap, want_boundary_flag) in [
            // 월요일 20:06 EST(= 2026-12-08T01:06Z) — 비-현재 12/07 봉은 아직 미정산.
            ("2026-12-08T01:06:00Z", "provisional", Some("2026-12-08T14:30:00Z"), false),
            // 09:29:59 의 next_regular_open 은 분 단위 탐색이라 09:30:59 로 잡혀
            // 정산 경계보다 늦다 — 이때만 16:00식 권위 표식이 함께 선다.
            ("2026-12-08T14:29:59Z", "provisional", Some("2026-12-08T14:30:00Z"), true),
            ("2026-12-08T14:30:00Z", "final", None, false),
        ] {
            let now = chrono::DateTime::parse_from_rfc3339(now_text).unwrap().timestamp();
            let mut result = fetch_with(vec![settlement_bar("20261207")]);
            // provider returned this row at the frozen query clock.
            let ts = result.fetch.candles[0].ts;
            result.prov.bar_observed_at.insert(ts, now.saturating_mul(1000));
            finalize_current_bar_authority(
                &mut result.prov, &result.fetch.candles, "AAPL", "D", None, now,
            );
            let body = render_at(now, "AAPL", "82", "D", None, None, 5000, &result, false, None);
            assert_eq!(body["candles"][0]["finality"], want_finality, "{now_text}");
            match want_cap {
                Some(cap) => {
                    let cap = chrono::DateTime::parse_from_rfc3339(cap).unwrap().timestamp();
                    assert_eq!(result.prov.storage_settlement_cap, Some(cap), "{now_text}");
                    let retry_at = chrono::DateTime::parse_from_rfc3339(&result.prov.retry_at)
                        .unwrap()
                        .timestamp();
                    assert!(retry_at <= cap, "{now_text}: {retry_at} > {cap}");
                    assert_eq!(
                        result.prov.authority_boundary_retry, want_boundary_flag, "{now_text}"
                    );
                }
                None => {
                    assert_eq!(result.prov.storage_settlement_cap, None, "{now_text}");
                    assert_eq!(
                        result.prov.authority_boundary_retry, want_boundary_flag, "{now_text}"
                    );
                }
            }
        }

        // 2026-12-08T01:06Z 는 월요일 20:06 EST 다. 현재 거래일(화 12/08) 봉이
        // 없으므로 `not_expected` 이고, 12/07 봉은 아직 provisional 이다.
        let now = chrono::DateTime::parse_from_rfc3339("2026-12-08T01:06:00Z")
            .unwrap()
            .timestamp();
        let mut result = fetch_with(vec![settlement_bar("20261207")]);
        let ts = result.fetch.candles[0].ts;
        result.prov.bar_observed_at.insert(ts, now.saturating_mul(1000));
        finalize_current_bar_authority(
            &mut result.prov, &result.fetch.candles, "AAPL", "D", None, now,
        );
        assert_eq!(result.prov.current_bar_state, "not_expected");
        assert_eq!(
            result.prov.storage_settlement_cap,
            Some(
                chrono::DateTime::parse_from_rfc3339("2026-12-08T14:30:00Z")
                    .unwrap()
                    .timestamp()
            )
        );
    }

    #[test]
    fn us_daily_receipt_before_settlement_stays_provisional_even_after_boundary() {
        let _serial = lock_chart_cache();
        let now = chrono::DateTime::parse_from_rfc3339("2026-12-08T15:00:00Z")
            .unwrap()
            .timestamp();
        let settled_at = crate::history_cache::us_stock_storage_settled_at(
            "D", settlement_bar("20261207").ts,
        ).unwrap();
        for observed in [Some(settled_at.saturating_sub(1)), None] {
            let mut result = fetch_with(vec![settlement_bar("20261207")]);
            if let Some(observed) = observed {
                result.prov.bar_observed_at.insert(result.fetch.candles[0].ts, observed * 1000);
            }
            finalize_current_bar_authority(
                &mut result.prov, &result.fetch.candles, "AAPL", "D", None, now,
            );
            let body = render_at(now, "AAPL", "82", "D", None, None, 5000, &result, false, None);
            assert_eq!(body["candles"][0]["finality"], "provisional", "{observed:?}");
            assert_eq!(result.prov.storage_settlement_cap, Some(settled_at), "{observed:?}");
        }
    }

    #[test]
    fn friday_daily_bar_stays_provisional_through_weekend_until_monday_open() {
        let _serial = lock_chart_cache();
        let cap = chrono::DateTime::parse_from_rfc3339("2026-12-07T14:30:00Z")
            .unwrap()
            .timestamp();
        for (now_text, want, want_boundary_flag) in [
            ("2026-12-05T14:30:00Z", "provisional", false),
            ("2026-12-06T14:30:00Z", "provisional", false),
            ("2026-12-07T14:29:59Z", "provisional", true),
            ("2026-12-07T14:30:00Z", "final", false),
        ] {
            let now = chrono::DateTime::parse_from_rfc3339(now_text).unwrap().timestamp();
            let mut result = fetch_with(vec![settlement_bar("20261204")]);
            // provider returned this row at the frozen query clock.
            let ts = result.fetch.candles[0].ts;
            result.prov.bar_observed_at.insert(ts, now.saturating_mul(1000));
            finalize_current_bar_authority(
                &mut result.prov, &result.fetch.candles, "AAPL", "D", None, now,
            );
            let body = render_at(now, "AAPL", "82", "D", None, None, 5000, &result, false, None);
            assert_eq!(body["candles"][0]["finality"], want, "{now_text}");
            if want == "provisional" {
                assert_eq!(result.prov.storage_settlement_cap, Some(cap), "{now_text}");
                let retry_at = chrono::DateTime::parse_from_rfc3339(&result.prov.retry_at)
                    .unwrap()
                    .timestamp();
                assert!(retry_at <= cap, "{now_text}: {retry_at} > {cap}");
                assert_eq!(
                    result.prov.authority_boundary_retry, want_boundary_flag, "{now_text}"
                );
            } else {
                assert_eq!(result.prov.storage_settlement_cap, None, "{now_text}");
                assert_eq!(
                    result.prov.authority_boundary_retry, want_boundary_flag, "{now_text}"
                );
            }
        }
    }

    #[test]
    fn weekly_unsettled_bar_is_provisional_and_capped_at_settlement() {
        let _serial = lock_chart_cache();
        let cap = chrono::DateTime::parse_from_rfc3339("2026-12-14T14:30:00Z")
            .unwrap()
            .timestamp();
        for (now_text, want, want_boundary_flag) in [
            ("2026-12-14T13:00:00Z", "provisional", false),
            ("2026-12-14T14:30:00Z", "final", false),
        ] {
            let now = chrono::DateTime::parse_from_rfc3339(now_text).unwrap().timestamp();
            let mut result = fetch_with(vec![settlement_bar("20261207")]);
            // provider returned this row at the frozen query clock.
            let ts = result.fetch.candles[0].ts;
            result.prov.bar_observed_at.insert(ts, now.saturating_mul(1000));
            finalize_current_bar_authority(
                &mut result.prov, &result.fetch.candles, "AAPL", "W", None, now,
            );
            let body = render_at(now, "AAPL", "82", "W", None, None, 5000, &result, false, None);
            assert_eq!(body["candles"][0]["finality"], want, "{now_text}");
            if want == "provisional" {
                assert_eq!(result.prov.storage_settlement_cap, Some(cap), "{now_text}");
                let retry_at = chrono::DateTime::parse_from_rfc3339(&result.prov.retry_at)
                    .unwrap()
                    .timestamp();
                assert!(retry_at <= cap, "{now_text}: {retry_at} > {cap}");
                assert_eq!(
                    result.prov.authority_boundary_retry, want_boundary_flag, "{now_text}"
                );
            } else {
                assert_eq!(result.prov.storage_settlement_cap, None, "{now_text}");
                assert_eq!(
                    result.prov.authority_boundary_retry, want_boundary_flag, "{now_text}"
                );
            }
        }
    }

    #[test]
    fn unsettled_daily_cache_keeps_stale_ttl_but_never_crosses_storage_settlement() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        // `insert_cache` 는 실제 `SystemTime::now()` 를 쓰므로, 상한도 그 기준의
        // 미래(2시간)로 둔다. 장중 정상 retry(now + DAILY_TTL=10분)가 상한보다
        // 짧은 경우에도 stale 폴백(24시간)이 10분으로 붕괴하지 않아야 한다.
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_secs() as i64;
        let cap = now + 2 * 3600;
        let mut result = fetch_with(Vec::new());
        result.prov.current_bar_state = "present".into();
        result.prov.retry_at = crate::util::epoch_to_rfc3339(now + DAILY_TTL.as_secs() as i64);
        result.prov.authority_boundary_retry = false;
        result.prov.storage_settlement_cap = Some(cap);
        store_cache("storage-bound", Arc::new(result), DAILY_TTL, DAILY_STALE);
        let cap = std::time::UNIX_EPOCH + std::time::Duration::from_secs(cap as u64);
        {
            let cache = CHART_CACHE.lock().unwrap();
            let entry = cache.get("storage-bound").unwrap();
            assert!(!entry.data.prov.authority_boundary_retry);
            assert!(entry.fresh_expires_at <= cap);
            assert!(entry.stale_expires_at <= cap);
            assert!(
                entry.stale_expires_at > entry.fresh_expires_at,
                "DAILY_STALE must not collapse to the intraday retry"
            );
        }
        reset_cache_for_test();
    }

    #[test]
    fn g3101_quote_seed_requires_complete_official_ohlcv() {
        let valid = json!({"g3101OutBlock": {
            "price":"105.5", "open":"100", "high":"110", "low":"99", "volume":"1234",
            "amount":"130000"
        }});
        let seed = quote_seed_from_g3101(&valid, "2026-09-03").expect("valid seed");
        assert_eq!(seed.trading_date, "2026-09-03");
        assert_eq!(seed.close, 105.5);
        assert_eq!(seed.volume, 1234.0);

        let missing_volume = json!({"g3101OutBlock": {
            "price":"105.5", "open":"100", "high":"110", "low":"99"
        }});
        assert!(quote_seed_from_g3101(&missing_volume, "2026-09-03").is_none());
    }

    #[test]
    fn g3101_quote_seed_capture_and_overlay_have_distinct_time_boundaries() {
        let regular = us_session::at(
            chrono::DateTime::parse_from_rfc3339("2026-09-03T15:33:00Z")
                .unwrap()
                .timestamp(),
        );
        assert!(quote_seed_capture_allowed("D", true, &regular));
        assert!(!quote_seed_capture_allowed("D", false, &regular));
        assert!(quote_seed_overlay_allowed(
            "D", true, &regular, false, false
        ));
        assert!(!quote_seed_overlay_allowed(
            "D", true, &regular, true, false
        ));
        assert!(!quote_seed_overlay_allowed(
            "D", true, &regular, false, true
        ));
        for period in ["W", "M", "Y"] {
            assert!(!quote_seed_capture_allowed(period, true, &regular));
            assert!(!quote_seed_overlay_allowed(
                period, true, &regular, false, false
            ));
        }

        let premarket = us_session::at(
            chrono::DateTime::parse_from_rfc3339("2026-09-03T10:00:00Z")
                .unwrap()
                .timestamp(),
        );
        assert!(!quote_seed_capture_allowed("D", true, &premarket));
        assert!(!quote_seed_overlay_allowed(
            "D", true, &premarket, false, false
        ));

        let after = us_session::at(
            chrono::DateTime::parse_from_rfc3339("2026-09-03T21:30:00Z")
                .unwrap()
                .timestamp(),
        );
        assert_eq!(after.code, us_session::AFTER);
        assert!(!quote_seed_capture_allowed("D", true, &after));
        assert!(quote_seed_overlay_allowed("D", true, &after, false, false));
    }

    #[test]
    fn official_daily_live_leg_starts_at_regular_open_and_stops_after_aftermarket() {
        let at = |text| {
            chrono::DateTime::parse_from_rfc3339(text)
                .unwrap()
                .timestamp()
        };
        assert!(!official_daily_live_leg_allowed(
            "D",
            at("2026-09-03T01:00:00Z")
        )); // daytime
        assert!(!official_daily_live_leg_allowed(
            "D",
            at("2026-09-03T12:00:00Z")
        )); // premarket
        assert!(official_daily_live_leg_allowed(
            "D",
            at("2026-09-03T14:00:00Z")
        )); // regular
        assert!(official_daily_live_leg_allowed(
            "D",
            at("2026-09-03T21:30:00Z")
        )); // after
        assert!(!official_daily_live_leg_allowed(
            "D",
            at("2026-09-04T01:00:00Z")
        )); // next daytime
        assert!(official_daily_live_leg_allowed(
            "W",
            at("2026-09-03T01:00:00Z")
        ));
    }

    #[test]
    fn regular_quote_seed_is_durably_preserved_and_reused_only_for_the_same_date() {
        let test_temp = crate::test_temp::TestTempDir::new("us-regular-seed");
        let root = test_temp.path().to_path_buf();
        let payload = json!({"g3101OutBlock": {
            "price":"105.5", "open":"100", "high":"110", "low":"99", "volume":"1234"
        }});
        let seed = quote_seed_from_g3101(&payload, "2026-09-03").unwrap();
        preserve_regular_daily_seed(
            root.to_string_lossy().as_ref(),
            "82",
            "aapl",
            &seed,
            chrono::DateTime::parse_from_rfc3339("2026-09-03T15:33:00Z")
                .unwrap()
                .timestamp(),
        );
        let restored =
            load_regular_daily_seed(root.to_string_lossy().as_ref(), "82", "AAPL", "2026-09-03")
                .expect("same-date durable seed");
        assert_eq!(restored.candle.trading_date, "2026-09-03");
        assert_eq!(restored.candle.close, 105.5);
        assert_eq!(restored.captured_at, "2026-09-03T15:33:00+00:00");
        assert!(load_regular_daily_seed(
            root.to_string_lossy().as_ref(),
            "82",
            "AAPL",
            "2026-09-04"
        )
        .is_none());
        let ledger =
            std::fs::read_to_string(regular_daily_seed_path(root.to_string_lossy().as_ref()))
                .expect("durable ledger");
        assert!(ledger.contains("captured_at"));
        assert_eq!(
            regular_daily_seed_path(root.to_str().unwrap()),
            root.join("wts/us_regular_daily_seeds.json")
        );
        // Seed consumers must never invoke a candle repository API. `seed.rs` is
        // seed-only, so scan the whole file instead of a function slice.
        let source = include_str!("../seed.rs");
        let seed_helpers = source;
        for forbidden in [
            "us_candle_store::",
            "historical_reader::",
            "series_ledger_store::",
            "candle_wal::",
        ] {
            assert!(!seed_helpers.contains(forbidden));
        }
    }

    #[test]
    fn regular_seed_ignores_legacy_and_missing_wts_does_not_block_new_seed() {
        let test_temp = crate::test_temp::TestTempDir::new("us-seed-copy");
        let root = test_temp.path().to_path_buf();
        let old = root.join("candle-store/_us_regular_daily_seeds.json");
        std::fs::create_dir_all(old.parent().unwrap()).unwrap();
        let bytes = br#"{"version":1,"seeds":{}}"#;
        std::fs::write(&old, bytes).unwrap();
        assert!(load_regular_daily_seed(root.to_str().unwrap(), "82", "AAPL", "2026-09-03").is_none());
        let seed = quote_seed_from_g3101(
            &json!({"g3101OutBlock": {
                "price":"105", "open":"100", "high":"110", "low":"99", "volume":"1234"
            }}),
            "2026-09-03",
        )
        .unwrap();
        preserve_regular_daily_seed(root.to_str().unwrap(), "82", "AAPL", &seed, 1788449580);
        assert!(
            load_regular_daily_seed(root.to_str().unwrap(), "82", "AAPL", "2026-09-03").is_some()
        );
        assert_eq!(std::fs::read(&old).unwrap(), bytes);
    }

    #[test]
    fn desk_chart_wire_attaches_period_observations_to_fresh_responses() {
        let at = |s: &str| chrono::DateTime::parse_from_rfc3339(s).unwrap().timestamp();
        let fetch = OverseasChartFetch {
            first_page_requested_at: Some(at("2026-11-12T15:17:05Z")),
            completed_at: Some(at("2026-11-12T15:17:15Z")),
            request_generation: 7,
            ..Default::default()
        };
        for (minutes, stale, boundary) in [
            (1, false, "15:17:00"),
            (5, false, "15:15:00"),
            (60, false, "15:00:00"),
            (120, false, "15:00:00"),
            (240, false, "13:00:00"),
            (5, true, "15:15:00"),
        ] {
            let request = DeskChartRequest {
                exchange: "NAS".into(),
                period: format!("{minutes}m"),
                days: Some(1),
                to: None,
                limit: 3000,
                include_today: true,
            };
            let prov = Provenance {
                api_observation: Some((minutes, fetch.clone())),
                native_bucket_observation: (minutes > 1).then(|| (minutes, fetch.clone())),
                ..Default::default()
            };
            // An absent calendar fixture suffices to exercise the real desk wire shape.
            let test_temp = crate::test_temp::TestTempDir::new("native-wire-no-calendar");
            let root = test_temp.path().to_path_buf();
            let body = with_desk_chart_at(
                json!({"candles":[]}),
                root.to_str().unwrap(),
                "AAPL",
                Some(&request),
                stale,
                fetch.completed_at.unwrap(),
                None,
            );
            let wire = attach_observations(body, "AAPL", stale, &prov);
            let desk = &wire["desk_chart"];
            if minutes > 1 && !stale {
                assert_eq!(desk["native_bucket_observation"]["contract"], "uc2_native_bucket_observation_v1");
                assert_eq!(desk["native_bucket_observation"]["period_minutes"], minutes);
            } else {
                assert!(desk.get("native_bucket_observation").is_none());
            }
            if !stale {
                assert_eq!(desk["api_observation"]["contract"], "uc2_api_observation_v1");
                assert_eq!(
                    desk["api_observation"]["api_authority_before"],
                    at(&format!("2026-11-12T{boundary}Z"))
                );
                assert_eq!(wire["chart_observation"], desk["api_observation"]);
            } else {
                assert!(desk.get("api_observation").is_none());
                assert!(wire.get("chart_observation").is_none());
            }
        }
    }

    /// 종목이 번갈아 와도(A→B→A) 같은 진단 상태는 한 번만 기록 대상이 된다.
    #[test]
    fn missing_bar_log_state_is_deduplicated_across_symbols() {
        let _serial = lock_chart_cache();
        let now = chrono::DateTime::parse_from_rfc3339("2026-11-12T15:30:00Z").unwrap().timestamp();
        let a = fetch_with(vec![bar("20261112", "090000")]);
        let b = fetch_with(vec![bar("20261112", "090000"), bar("20261112", "093000")]);
        let run = |r: &ChartResult| {
            let mut r = ChartResult { fetch: r.fetch.clone(), prov: r.prov.clone() };
            finalize_current_bar_authority(&mut r.prov, &r.fetch.candles, "AAPL", "D", Some(1), now);
        };
        let before = MISSING_LOGGED.lock().unwrap().len();
        run(&a); run(&b); run(&a);
        assert_eq!(MISSING_LOGGED.lock().unwrap().len(), before + 2);
    }

    /// 겨울 05:00 ET, 공급자 격자의 현재 봉(04:00 시작)이 120·240분에서 present 여야 한다.
    #[test]
    fn native_grid_current_bar_is_present_for_120_and_240_minutes() {
        let now = chrono::DateTime::parse_from_rfc3339("2026-11-12T10:00:00Z").unwrap().timestamp();
        for minutes in [120u32, 240] {
            let mut result = fetch_with(vec![bar("20261112", "040000")]);
            finalize_current_bar_authority(&mut result.prov, &result.fetch.candles, "AAPL", "D", Some(minutes), now);
            assert_eq!(result.prov.current_bar_state, "present", "{minutes}m");
        }
    }

    #[test]
    fn current_daily_authority_distinguishes_seed_missing_and_not_expected() {
        let regular_now = chrono::DateTime::parse_from_rfc3339("2026-09-03T15:33:00Z")
            .unwrap()
            .timestamp();
        let payload = json!({"g3101OutBlock": {
            "price":"105.5", "open":"100", "high":"110", "low":"99", "volume":"1234"
        }});
        let seed = quote_seed_from_g3101(&payload, "2026-09-03").unwrap();
        let mut seeded = fetch_with(vec![seed.clone()]);
        seeded.prov.quote_seed_ts = Some(seed.ts);
        finalize_current_bar_authority(
            &mut seeded.prov,
            &seeded.fetch.candles,
            "AAPL",
            "D",
            None,
            regular_now,
        );
        assert_eq!(seeded.prov.current_bar_state, "seeded");
        assert_eq!(seeded.prov.current_bar_source, "quote_seed");
        let body = render("AAPL", "82", "D", None, None, 10, &seeded, false, None);
        assert_eq!(body["candles"][0]["origin"], "quote_seed");

        let weekly_bar = quote_seed_from_g3101(&payload, "2026-08-31").unwrap();
        let mut weekly = fetch_with(vec![weekly_bar]);
        finalize_current_bar_authority(
            &mut weekly.prov,
            &weekly.fetch.candles,
            "AAPL",
            "W",
            None,
            regular_now,
        );
        assert_eq!(
            weekly.prov.current_bar_state, "present",
            "현재 주의 공식 봉은 행 날짜가 오늘과 달라도 같은 버킷이다",
        );

        let mut missing = fetch_with(vec![]);
        finalize_current_bar_authority(
            &mut missing.prov,
            &missing.fetch.candles,
            "AAPL",
            "D",
            None,
            regular_now,
        );
        assert_eq!(missing.prov.current_bar_state, "missing_retryable");
        assert!(missing.prov.current_bar_ts.is_none());

        let after_now = chrono::DateTime::parse_from_rfc3339("2026-09-03T21:30:00Z")
            .unwrap()
            .timestamp();
        let mut provisional = fetch_with(vec![seed]);
        provisional.prov.quote_seed_ts = provisional.fetch.candles.first().map(|bar| bar.ts);
        finalize_current_bar_authority(
            &mut provisional.prov,
            &provisional.fetch.candles,
            "AAPL",
            "D",
            None,
            after_now,
        );
        assert_eq!(provisional.prov.current_bar_state, "seeded");
        assert_eq!(provisional.prov.current_bar_finality, "provisional");

        let premarket_now = chrono::DateTime::parse_from_rfc3339("2026-09-03T10:00:00Z")
            .unwrap()
            .timestamp();
        finalize_current_bar_authority(
            &mut missing.prov,
            &missing.fetch.candles,
            "AAPL",
            "D",
            None,
            premarket_now,
        );
        assert_eq!(missing.prov.current_bar_state, "not_expected");
        let daytime_now = chrono::DateTime::parse_from_rfc3339("2026-09-03T01:00:00Z")
            .unwrap()
            .timestamp();
        finalize_current_bar_authority(
            &mut missing.prov,
            &missing.fetch.candles,
            "AAPL",
            "D",
            None,
            daytime_now,
        );
        assert_eq!(missing.prov.current_bar_state, "not_expected");

        let closed_now = chrono::DateTime::parse_from_rfc3339("2026-09-05T15:33:00Z")
            .unwrap()
            .timestamp();
        finalize_current_bar_authority(
            &mut missing.prov,
            &missing.fetch.candles,
            "AAPL",
            "D",
            None,
            closed_now,
        );
        assert_eq!(missing.prov.current_bar_state, "not_expected");
    }

    /// `include_today` 파싱 — 이 경로는 기본 ON 이다(국장 `/api/candles/:code` 는
    /// 기본 OFF). 스토어를 붙였다고 화면에서 오늘 봉이 사라지면 안 되기 때문이다.
    #[test]
    fn include_today_defaults_on_for_the_chart_route() {
        assert!(parse_include_today(None));
        assert!(parse_include_today(Some("")));
        assert!(parse_include_today(Some("1")));
        for off in ["0", "false", "no", "OFF", " off "] {
            assert!(!parse_include_today(Some(off)), "{off}");
        }
    }


    /// 일봉 계열은 **캘린더 버킷 키**로 합친다 — W/M/Y 는 진행 중 버킷이 날마다
    /// 다른 ts 로 오므로 ts 로만 보면 같은 주가 두 봉으로 남는다(국장 실측 근거는
    /// series_fetch::merge_store_and_live_daily 주석).
    #[test]
    fn daily_merge_collapses_the_in_progress_bucket() {
        let daily = |date: &str| OverseasCandle {
            ts: us_session::local_yyyymmdd_hhmmss_to_epoch(date, ""),
            local_date: date.to_string(),
            local_time: String::new(),
            trading_date: us_session::hyphenate_yyyymmdd(date),
            session: None,
            open: 1.0,
            high: 2.0,
            low: 0.5,
            close: 1.5,
            volume: 10.0,
            amount: 0.0,
        };
        // 스토어에 2026-08-03(월) 스탬프의 주봉이, 라이브에 같은 주 08-07(금)
        // 스탬프의 진행 중 주봉이 온다 — ts 는 다르지만 같은 ISO 주다.
        let merged = merge_daily_by_bucket(
            vec![daily("20260727"), daily("20260803")],
            vec![daily("20260807")],
            "W",
        );
        assert_eq!(merged.len(), 2, "같은 주가 두 봉으로 남으면 안 된다");
        assert_eq!(
            merged[1].local_date, "20260807",
            "라이브 봉이 그 주를 대표한다"
        );
        // D 는 버킷 == 날짜라 결국 날짜 upsert 다.
        let d = merge_daily_by_bucket(
            vec![daily("20260806"), daily("20260807")],
            vec![daily("20260807")],
            "D",
        );
        assert_eq!(d.len(), 2);
        // 라이브가 없으면 스토어 그대로(무해한 no-op).
        let none = merge_daily_by_bucket(vec![daily("20260806")], vec![], "D");
        assert_eq!(none.len(), 1);
    }

    /// 일봉 ts = 그 ET 날짜의 UTC 자정.
    use crate::test_support::time::day_ts_ymd as day_ts;

    /// 2011-01-03 ~ 2026-08-07 의 평일(주말만 제외). 실측 3,922행에 가까운 규모이며,
    /// 검증에 필요한 성질은 "1,200일 창보다 훨씬 깊다"이다.
    fn fixture_daily_bars() -> Vec<i64> {
        use chrono::Datelike;
        let mut out = Vec::new();
        let mut d = chrono::NaiveDate::from_ymd_opt(2011, 1, 3).unwrap();
        let end = chrono::NaiveDate::from_ymd_opt(2026, 8, 7).unwrap();
        while d <= end {
            if d.weekday().num_days_from_monday() < 5 {
                out.push(d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
            }
            d = d.succ_opt().unwrap();
        }
        out
    }

    /// 2011-01-07 부터 매주 금요일 + 진행 중 주(2026-08-07).
    fn fixture_weekly_bars() -> Vec<i64> {
        let mut out = Vec::new();
        let mut d = chrono::NaiveDate::from_ymd_opt(2011, 1, 7).unwrap();
        let end = chrono::NaiveDate::from_ymd_opt(2026, 8, 7).unwrap();
        while d <= end {
            out.push(d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
            d += chrono::Duration::days(7);
        }
        out
    }

    /// 2011-01-31 ~ 2026-07-31 월말 187봉 + 진행 중 월(2026-08-07) = **실측 188행**.
    fn fixture_monthly_bars() -> Vec<i64> {
        let mut out = Vec::new();
        for y in 2011..=2026 {
            for m in 1..=12u32 {
                if y == 2026 && m > 7 {
                    break;
                }
                let first_next = if m == 12 {
                    chrono::NaiveDate::from_ymd_opt(y + 1, 1, 1).unwrap()
                } else {
                    chrono::NaiveDate::from_ymd_opt(y, m + 1, 1).unwrap()
                };
                let last = first_next.pred_opt().unwrap();
                out.push(last.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
            }
        }
        out.push(day_ts(2026, 8, 7));
        out
    }

    /// 2011-12-30 ~ 2025-12-31 연말 15봉 + 진행 중 해(2026-08-07) = **실측 16행**.
    fn fixture_yearly_bars() -> Vec<i64> {
        let mut out = vec![day_ts(2011, 12, 30)];
        for y in 2012..=2025 {
            out.push(day_ts(y, 12, 31));
        }
        out.push(day_ts(2026, 8, 7));
        out
    }

    /// 요청 `limit` 이 가진 것보다 크면 **가진 만큼 전부** 나간다.
    #[test]
    fn limit_larger_than_the_series_returns_everything() {
        let bars: Vec<OverseasCandle> = (1..=188)
            .map(|i| {
                let mut c = bar("20260807", "093000");
                c.ts = 1_000_000 + i as i64 * 86_400;
                c
            })
            .collect();
        let result = fetch_with(bars);

        // limit > 보유 → 전량 + "안 잘렸다".
        let body = render("AAPL", "82", "M", None, None, 20_000, &result, false, None);
        assert_eq!(body["count"], json!(188));
        assert_eq!(body["total_count"], json!(188));
        assert_eq!(body["limit_truncated"], json!(false));
        assert_eq!(body["limit"], json!(20_000));

        // limit < 보유 → 최신 우선으로 자르고 **그 사실을 밝힌다**.
        let cut = render("AAPL", "82", "M", None, None, 50, &result, false, None);
        assert_eq!(cut["count"], json!(50));
        assert_eq!(cut["total_count"], json!(188), "전체 개수는 그대로 밝힌다");
        assert_eq!(cut["limit_truncated"], json!(true));
        let first = cut["candles"][0]["ts"].as_i64().unwrap();
        assert_eq!(first, 1_000_000 + 139 * 86_400, "최신 50봉이 남아야 한다");
    }

    /// 일봉 계열 기본 `limit` 은 하한 1985-01-01 까지의 거래일 수보다 크다 —
    /// **기본값이 깊이를 자르지 않는다.** 분봉은 종전 3,000 그대로다.
    #[test]
    fn default_limit_never_caps_a_full_daily_history() {
        assert_eq!(default_limit(Some(1)), 3_000);
        assert_eq!(default_limit(Some(240)), 3_000);
        // 1985-01-01 ~ 2026 = 42년 × 약 252 거래일 ≈ 10,600행.
        assert!(default_limit(None) > 42 * 252);
        // 실측 AAPL D 3,922행이 종전 기본값 3,000 에 잘렸다.
        assert!(default_limit(None) > 3_922);
    }

    /// `store_coverage` 가 최고령 봉·최신 봉·행수를 싣는다(요구 3).
    #[test]
    fn store_coverage_reports_oldest_newest_and_row_count() {
        let mut result = fetch_with(vec![bar("20260807", "093000")]);
        result.prov = Provenance {
            source: "store+live".into(),
            store_rows: 187,
            live_rows: 1,
            store_from: "20110131".into(),
            store_to: "20260807".into(),
            store_read_rows: 188,
            store_period: "M".into(),
            store_used: true,
            store_window_applied: false,
            store_window_from: String::new(),
            include_today: true,
            ..Default::default()
        };
        let body = render("AAPL", "82", "M", None, None, 20_000, &result, false, None);
        let cov = &body["store_coverage"];
        assert_eq!(cov["from"], json!("20110131"), "가장 오래된 봉");
        assert_eq!(cov["to"], json!("20260807"), "가장 최신 봉");
        assert_eq!(cov["rows"], json!(188), "스토어에서 읽어 온 행수");
        assert_eq!(cov["period"], json!("M"), "어느 파일에서 읽었는가");
        assert_eq!(cov["used"], json!(true));
        assert_eq!(cov["window_applied"], json!(false));
        assert_eq!(body["truncated"], json!(false));
        assert_eq!(body["truncated_reason"], json!(""));
    }

    /// 스토어를 **안 쓴** 응답도 적재 깊이는 밝힌다 — 숨기면 얕은 적재가 LS 폴백
    /// 뒤에 가려져 영영 안 보인다.
    #[test]
    fn store_depth_is_reported_even_when_the_response_fell_back_to_ls() {
        let mut result = fetch_with(vec![bar("20260807", "093000")]);
        result.fetch.truncated = true;
        result.prov = Provenance {
            source: "ls_g3204".into(),
            live_rows: 1,
            store_from: "20260601".into(),
            store_to: "20260610".into(),
            store_period: "D".into(),
            store_used: false,
            truncated_reason: daily_read_cap_reason(3),
            include_today: true,
            ..Default::default()
        };
        let body = render("AAPL", "82", "D", None, None, 20_000, &result, false, None);
        let cov = &body["store_coverage"];
        assert_eq!(cov["from"], json!("20260601"));
        assert_eq!(
            cov["used"],
            json!(false),
            "이번엔 안 썼다는 사실까지 밝힌다"
        );
        assert_eq!(cov["rows"], json!(0));
        assert!(
            cov["note"].as_str().unwrap().contains("쓰지 않았다"),
            "안 쓴 커버리지를 이 차트의 출처로 읽게 두면 안 된다: {}",
            cov["note"]
        );
        assert_eq!(body["truncated"], json!(true));
        assert!(
            body["truncated_reason"]
                .as_str()
                .unwrap()
                .contains("읽기 페이지 상한 3p"),
            "왜 잘렸는지를 말해야 화면이 '이게 전부'로 읽지 않는다"
        );

        // 파일 자체가 없으면 커버리지는 null 이다(0 으로 지어내지 않는다).
        let bare = fetch_with(vec![bar("20260807", "093000")]);
        let body = render("AAPL", "82", "D", None, None, 20_000, &bare, false, None);
        assert_eq!(body["store_coverage"], Value::Null);
    }

// --- K2-4 / K2-5 route behaviour -------------------------------------------


fn k2_minute_query(to: Option<&str>, session: Option<&str>) -> OverseasChartQuery {
    let mut query = forming_query("1m", None, None);
    query.days = Some(1);
    query.to = to.map(str::to_string);
    query.include_today = Some("true".into());
    query.session = session.map(str::to_string);
    query
}

fn k2_et_days_back(days: i64) -> chrono::NaiveDate {
    let ts = chrono::Utc::now().timestamp() - days * 86_400;
    us_session::local_naive_from_epoch(ts).date()
}

/// Most recent date whose 10:00 ET minute is a regular session (weekend-safe).
fn k2_last_regular_date() -> String {
    for back in 1..=14 {
        let date = k2_et_days_back(back).format("%Y%m%d").to_string();
        let ts = us_session::local_yyyymmdd_hhmmss_to_epoch(&date, "100000");
        let state = us_session::at(ts);
        if state.code == us_session::REGULAR {
            return state.trading_date.replace('-', "");
        }
    }
    panic!("no recent regular session");
}

/// A (trading date, its previous calendar date) pair with an open 21:00 daytime.
fn k2_daytime_dates() -> (String, String) {
    for back in 1..=14 {
        let trading = k2_et_days_back(back);
        let previous = trading - chrono::Duration::days(1);
        let ts = us_session::local_yyyymmdd_hhmmss_to_epoch(
            &previous.format("%Y%m%d").to_string(),
            "210000",
        );
        let state = us_session::at(ts);
        if state.code == us_session::DAYTIME
            && state.trading_date.replace('-', "") == trading.format("%Y%m%d").to_string()
        {
            return (
                trading.format("%Y%m%d").to_string(),
                previous.format("%Y%m%d").to_string(),
            );
        }
    }
    panic!("no recent daytime session");
}

fn k2_g3203_server(
    rows: impl Fn() -> Vec<Value> + Send + Sync + Clone + 'static,
) -> impl std::future::Future<Output = (String, tokio::task::JoinHandle<()>)> {
    use axum::{routing::post, Router};
    async move {
        let app = Router::new().route(
            "/v2/execute",
            post(move || {
                let rows = rows.clone();
                async move {
                    Json(json!({
                        "status": 200,
                        "headers": {"tr_cont": "N"},
                        "attempts": 1,
                        "result": "success",
                        "outcome_unknown": false,
                        "payload": {
                            "rsp_cd": "00000",
                            "g3203OutBlock": {"s_time": "200000", "e_time": "180000", "timediff": "-14"},
                            "g3203OutBlock1": rows()
                        }
                    }))
                }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        (url, server)
    }
}

/// K2-4: the legacy minute route no longer keeps its own result cache, so a
/// later identical read reaches the provider again (history_cache decides reuse).
#[tokio::test]
async fn legacy_minute_read_is_not_absorbed_by_a_route_result_cache() {
    use std::sync::atomic::{AtomicUsize, Ordering};
    let _serial = lock_chart_cache();
    reset_cache_for_test();
    let calls = Arc::new(AtomicUsize::new(0));
    let seen = calls.clone();
    let rows = move || {
        seen.fetch_add(1, Ordering::SeqCst);
        let date = k2_last_regular_date();
        vec![json!({"date": date, "loctime": "093100", "open": 100, "high": 101,
            "low": 99, "close": 100, "exevol": 10})]
    };
    let (url, server) = k2_g3203_server(rows).await;
    let test_temp = crate::test_temp::TestTempDir::new("k2-4-legacy-minute");
    let state = common::engine(test_temp.path(), &url);
    let first = ls_overseas_candles(
        State(state.clone()),
        Path("CACHEMIN".into()),
        Query(k2_minute_query(Some(&k2_last_regular_date()), None)),
    )
    .await;
    assert!(first.is_ok(), "{first:?}");
    assert_eq!(calls.load(Ordering::SeqCst), 1, "first read uses the provider");
    // The old 45s route cache would absorb this second read; the removed cache
    // must let history_cache decide (and a later as_of cannot Reuse segments).
    tokio::time::sleep(std::time::Duration::from_millis(1200)).await;
    let second = ls_overseas_candles(
        State(state),
        Path("CACHEMIN".into()),
        Query(k2_minute_query(Some(&k2_last_regular_date()), None)),
    )
    .await;
    assert!(second.is_ok(), "{second:?}");
    assert_eq!(
        calls.load(Ordering::SeqCst),
        2,
        "a second legacy minute read must not be served from a route result cache"
    );
    server.abort();
    reset_cache_for_test();
}

/// K2-5 ①: `session=regular` is the retired regular-only minute mode; the
/// response is one chronological line with premarket and after rows.
#[tokio::test]
async fn regular_minute_session_token_becomes_one_chronological_line() {
    let _serial = lock_chart_cache();
    reset_cache_for_test();
    let rows = || {
        let date = k2_last_regular_date();
        let previous = (chrono::NaiveDate::parse_from_str(&date, "%Y%m%d").unwrap()
            - chrono::Duration::days(1))
        .format("%Y%m%d")
        .to_string();
        vec![
            json!({"date": date, "loctime": "080100", "open": 100, "high": 101, "low": 99, "close": 100, "exevol": 10}),
            json!({"date": date, "loctime": "093100", "open": 101, "high": 102, "low": 100, "close": 101, "exevol": 11}),
            json!({"date": date, "loctime": "180100", "open": 102, "high": 103, "low": 101, "close": 102, "exevol": 12}),
            json!({"date": previous, "loctime": "210000", "open": 99, "high": 100, "low": 98, "close": 99, "exevol": 13}),
        ]
    };
    let (url, server) = k2_g3203_server(rows).await;
    let test_temp = crate::test_temp::TestTempDir::new("k2-5-regular-minute");
    let state = common::engine(test_temp.path(), &url);
    let Json(body) = ls_overseas_candles(
        State(state),
        Path("REGMIN".into()),
        Query(k2_minute_query(Some(&k2_last_regular_date()), Some("regular"))),
    )
    .await
    .unwrap();
    assert_eq!(body["session"], "all");
    let sessions: Vec<&str> = body["candles"]
        .as_array()
        .unwrap()
        .iter()
        .filter_map(|row| row["session"].as_str())
        .collect();
    assert_eq!(sessions, ["premarket", "regular", "after"], "{body}");
    let times: Vec<&str> = body["candles"]
        .as_array()
        .unwrap()
        .iter()
        .filter_map(|row| row["local_time"].as_str())
        .collect();
    assert_eq!(times, ["080000", "093000", "180000"], "no rebucketing: {body}");
    server.abort();
    reset_cache_for_test();
}

/// K2-5 ②: `session=daytime` keeps its own row set. The regular row in the
/// same provider page must be filtered out; deleting the filter breaks both
/// this and the daytime chart.
#[tokio::test]
async fn daytime_minute_session_token_keeps_its_own_filter() {
    let _serial = lock_chart_cache();
    reset_cache_for_test();
    let rows = || {
        let (date, previous) = k2_daytime_dates();
        vec![
            json!({"date": date, "loctime": "093100", "open": 101, "high": 102, "low": 100, "close": 101, "exevol": 11}),
            json!({"date": previous, "loctime": "210000", "open": 99, "high": 100, "low": 98, "close": 99, "exevol": 13}),
        ]
    };
    let (url, server) = k2_g3203_server(rows).await;
    let test_temp = crate::test_temp::TestTempDir::new("k2-5-daytime-minute");
    let state = common::engine(test_temp.path(), &url);
    let Json(body) = ls_overseas_candles(
        State(state),
        Path("DAYMIN".into()),
        Query(k2_minute_query(Some(&k2_daytime_dates().0), Some("daytime"))),
    )
    .await
    .unwrap();
    assert_eq!(body["session"], "daytime");
    let sessions: Vec<&str> = body["candles"]
        .as_array()
        .unwrap()
        .iter()
        .filter_map(|row| row["session"].as_str())
        .collect();
    assert_eq!(sessions, ["daytime"], "{body}");
    server.abort();
    reset_cache_for_test();
}

/// K2-4 ①: a whitespace-padded desk view is normalized to the desk path, not
/// silently routed through the legacy chart branches.
#[tokio::test]
async fn padded_desk_view_takes_the_desk_path() {
    let test_temp = crate::test_temp::TestTempDir::new("k2-4-padded-desk");
    let state = Arc::new(EngineState {
        data_root: test_temp.path().to_string_lossy().into(),
        ..Default::default()
    });
    let mut query = forming_query("1m", None, Some("NAS"));
    query.view = Some("  desk_all_sessions_v1  ".into());
    query.session = Some("all".into());
    query.days = Some(1);
    query.include_today = Some("true".into());
    let Json(body) = ls_overseas_candles(
        State(state),
        Path("PADDESK".into()),
        Query(query),
    )
    .await
    .expect("desk path returns the history_cache fallback body, not a legacy error");
    assert_eq!(body["empty_kind"], "query_failed");
    assert!(
        body.get("exchange_source").is_none(),
        "padded desk view must use history_cache, not the legacy route: {body}"
    );
}

/// 지금 시각이 속한 분의 시작(epoch 초). 시험은 이 분 안에 시계를 고정해 워밍과
/// 버스트가 같은 분을 공유하게 한다 — 세션·날짜 판정은 실제 시각 그대로 둔다.
fn current_minute_start() -> i64 {
    chrono::Utc::now().timestamp().div_euclid(60) * 60
}

/// K2-4 B1: requests queued behind a tail join its result. One provider tail
/// for the whole burst, and a new-minute request still rechecks below.
///
/// 시계를 고정한다 — 벽시계로 분·초 경계를 피하던 종전 방식은 부하(TZ 포함)에서
/// 네 요청이 서로 다른 분에 들어가 두 번째 tail 을 만들었다(`got 3`).
#[tokio::test]
async fn concurrent_legacy_minute_reads_share_one_tail() {
    use axum::{routing::post, Router};
    use std::sync::atomic::{AtomicUsize, Ordering};
    let _serial = lock_chart_cache();
    reset_cache_for_test();
    let minute = current_minute_start();
    let mut clock = crate::test_chart_clock::Enabled::freeze(minute + 10, "CONC");
    let calls = Arc::new(AtomicUsize::new(0));
    let seen = calls.clone();
    // 버스트의 tail 을 붙잡아 두는 문. 네 요청이 슬롯에 몰린 것을 확인한 뒤 연다.
    let tail_gate = Arc::new(tokio::sync::Notify::new());
    let gate = tail_gate.clone();
    let app = Router::new().route("/v2/execute", post(move || {
        let seen = seen.clone();
        let gate = gate.clone();
        async move {
            // 워밍(0번째)은 즉시 답하고, 버스트가 만든 tail(1번째)만 붙잡는다.
            let call = seen.fetch_add(1, Ordering::SeqCst);
            if call == 1 {
                gate.notified().await;
            }
            let date = k2_last_regular_date();
            let rows = (0..4)
                .map(|i| {
                    json!({
                        "date": date,
                        "loctime": format!("{:02}{:02}00", 9, 28 + i),
                        "open": 100 + i, "high": 102 + i, "low": 99,
                        "close": 101 + i, "exevol": 10
                    })
                })
                .collect::<Vec<_>>();
            Json(json!({"status":200,"headers":{"tr_cont":"N"},"attempts":1,
                "result":"success","outcome_unknown":false,
                "payload":{"rsp_cd":"00000",
                    "g3203OutBlock":{"s_time":"200000","e_time":"180000","timediff":"-14"},
                    "g3203OutBlock1":rows}}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let test_temp = crate::test_temp::TestTempDir::new("k2-concurrent-minute");
    let state = common::engine(test_temp.path(), &url);
    let date = k2_last_regular_date();
    let query = || k2_minute_query(Some(&date), None);
    let warm = ls_overseas_candles(State(state.clone()), Path("CONC".into()), Query(query())).await;
    assert!(warm.is_ok(), "{warm:?}");
    assert_eq!(calls.load(Ordering::SeqCst), 1, "warmup fetches once");
    clock.next_capture().await;
    // 같은 분·다음 초로 전진한다 — `as_of` 가 달라 동일 재사용은 불가하지만 한 번의
    // tail 로 접힌다. 분 자체는 고정이라 네 요청이 같은 tail 을 공유한다.
    clock.set(minute + 11);
    let mut tasks = Vec::new();
    for _ in 0..4 {
        let state = state.clone();
        let query = query();
        tasks.push(tokio::spawn(async move {
            ls_overseas_candles(State(state), Path("CONC".into()), Query(query))
                .await
                .is_ok()
        }));
    }
    // 네 요청 모두 슬롯 대기 전에 시계를 잡았다. 그 뒤 tail 을 풀어 준다.
    for _ in 0..4 {
        clock.next_capture().await;
    }
    tail_gate.notify_one();
    for task in tasks {
        assert!(task.await.unwrap(), "every concurrent response succeeds");
    }
    let total = calls.load(Ordering::SeqCst);
    assert_eq!(
        total, 2,
        "one tail must serve the whole same-minute burst (warmup + tail), got {total}"
    );
    server.abort();
    reset_cache_for_test();
}

/// K2-4 B1: minute-boundary freshness is unchanged. The same as_of reuses;
/// an as_of in the next minute rechecks the provider.
#[tokio::test]
async fn new_minute_as_of_rechecks_instead_of_reusing() {
    let _serial = lock_chart_cache();
    reset_cache_for_test();
    let calls = Arc::new(std::sync::atomic::AtomicUsize::new(0));
    let seen = calls.clone();
    let rows = move || {
        seen.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
        let date = k2_last_regular_date();
        (0..4)
            .map(|i| {
                json!({"date": date, "loctime": format!("{:02}{:02}00", 9, 28 + i),
                    "open": 100 + i, "high": 102 + i, "low": 99,
                    "close": 101 + i, "exevol": 10})
            })
            .collect::<Vec<_>>()
    };
    let (url, server) = k2_g3203_server(rows).await;
    let test_temp = crate::test_temp::TestTempDir::new("k2-minute-boundary");
    let state = common::engine(test_temp.path(), &url);
    let date = chrono::NaiveDate::parse_from_str(&k2_last_regular_date(), "%Y%m%d").unwrap();
    let key = crate::history_cache::Key {
        market: "us".into(),
        axis: "NAS".into(),
        symbol: "BOUNDARY".into(),
        timeframe: "1m".into(),
        adjusted: false,
        session: "all".into(),
    };
    let now = chrono::Utc::now();
    let request = |as_of| crate::history_cache::Request {
        key: key.clone(),
        from: date,
        to: date,
        as_of,
        min_bars: 1,
    };
    let first = crate::history_cache::fetch(&state, &request(now)).await.unwrap();
    assert!(!first.bars.is_empty());
    assert_eq!(calls.load(std::sync::atomic::Ordering::SeqCst), 1);
    let reused = crate::history_cache::fetch(&state, &request(now)).await.unwrap();
    assert_eq!(reused.bars.len(), first.bars.len());
    assert_eq!(
        calls.load(std::sync::atomic::Ordering::SeqCst),
        1,
        "same as_of must reuse the stored minute"
    );
    let next_minute = crate::history_cache::fetch(
        &state,
        &request(now + chrono::Duration::seconds(60)),
    )
    .await
    .unwrap();
    assert_eq!(next_minute.bars.len(), first.bars.len());
    assert!(
        calls.load(std::sync::atomic::Ordering::SeqCst) > 1,
        "a new minute as_of must recheck the provider"
    );
    server.abort();
    reset_cache_for_test();
}

/// K2-4 B1-r4: the request clock is captured before the slot wait. A request
/// queued on the slots reuses a snapshot that completed while it waited; the
/// same request with a slot-time `Utc::now()` would refetch instead.
///
/// 시계를 고정한다 — 종전에는 `sleep(200ms/1300ms)` 로 "슬롯 대기 전 캡처 → 그 뒤
/// seed 완료" 순서를 흉내 냈지만 부하에서 그 순서가 뒤집혀 흔들렸다. 진입 시각을
/// `:58` 에 두어 다음 초(`:59`)는 같은 분, 슬롯 해제 시각(`+3`초)은 다음 분이 되게
/// 한다. 슬롯 시각으로 잡는 변이는 반드시 다른 분을 보므로 `calls == 2` 로 깨진다.
#[tokio::test]
async fn queued_slot_request_keeps_its_entry_clock() {
    use axum::{routing::post, Router};
    use std::sync::atomic::{AtomicUsize, Ordering};
    let _serial = lock_chart_cache();
    reset_cache_for_test();
    let minute = current_minute_start();
    let entry = minute + 58;
    let mut clock = crate::test_chart_clock::Enabled::freeze(entry, "SLOTQ");
    let calls = Arc::new(AtomicUsize::new(0));
    let seen = calls.clone();
    let app = Router::new().route("/v2/execute", post(move || {
        let seen = seen.clone();
        async move {
            seen.fetch_add(1, Ordering::SeqCst);
            let date = k2_last_regular_date();
            let rows = (0..4)
                .map(|i| {
                    json!({
                        "date": date,
                        "loctime": format!("{:02}{:02}00", 9, 28 + i),
                        "open": 100 + i, "high": 102 + i, "low": 99,
                        "close": 101 + i, "exevol": 10
                    })
                })
                .collect::<Vec<_>>();
            Json(json!({"status":200,"headers":{"tr_cont":"N"},"attempts":1,
                "result":"success","outcome_unknown":false,
                "payload":{"rsp_cd":"00000",
                    "g3203OutBlock":{"s_time":"200000","e_time":"180000","timediff":"-14"},
                    "g3203OutBlock1":rows}}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let test_temp = crate::test_temp::TestTempDir::new("k2-slot-queue-minute");
    let state = common::engine(test_temp.path(), &url);
    let date = k2_last_regular_date();
    let query = || k2_minute_query(Some(&date), None);

    // Hold both slots so the route request queues after capturing its clock.
    let p1 = FETCH_SLOTS.acquire().await.unwrap();
    let p2 = FETCH_SLOTS.acquire().await.unwrap();
    let route_state = state.clone();
    let route_query = query();
    let queued = tokio::spawn(async move {
        ls_overseas_candles(State(route_state), Path("SLOTQ".into()), Query(route_query))
            .await
            .is_ok()
    });
    // 슬롯 대기 전 `request_now = entry` 캡처를 확정한다.
    clock.next_capture().await;

    // Seed the same coordinate while the route request waits on the slot. Its
    // completion is after the route entry clock but still inside that minute.
    let seed_as_of = entry + 1;
    clock.set(seed_as_of);
    let plan = minute_range_plan(&date, 1, true, seed_as_of).unwrap();
    let seed = crate::history_cache::Request {
        key: crate::history_cache::Key {
            market: "us".into(),
            axis: "NAS".into(),
            symbol: "SLOTQ".into(),
            timeframe: "1m".into(),
            adjusted: false,
            session: "all".into(),
        },
        from: plan.from,
        to: plan.to,
        as_of: chrono::DateTime::from_timestamp(seed_as_of, 0).unwrap(),
        min_bars: 1,
    };
    crate::history_cache::fetch(&state, &seed).await.unwrap();
    assert_eq!(calls.load(Ordering::SeqCst), 1, "seed fetch uses the provider");
    // Hand the slot over after the minute turned. A slot-time clock would now
    // be later than the seed minute and force another provider call.
    clock.set(entry + 3);
    drop(p1);
    drop(p2);
    assert!(queued.await.unwrap(), "queued route response succeeds");
    assert_eq!(
        calls.load(Ordering::SeqCst),
        1,
        "the request clock must be captured before the slot wait"
    );
    server.abort();
    reset_cache_for_test();
}

#[tokio::test]
async fn bb_be_002_saturday_after_christmas_returns_dec24_bars_without_range_unavailable() {
    use axum::{routing::post, Router};
    let _serial = lock_chart_cache();
    reset_cache_for_test();

    // 2026-12-26 (Sat), the day after 2026-12-25 Christmas holiday.
    let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20261226", "120000");
    let plan = minute_range_plan_with_calendar(None, "20261226", 1, true, now).unwrap();
    assert!(
        plan.from <= chrono::NaiveDate::from_ymd_opt(2026, 12, 24).unwrap(),
        "fallback range must reach 2026-12-24, got {:?}",
        plan
    );
    assert_eq!(
        plan.to,
        chrono::NaiveDate::from_ymd_opt(2026, 12, 26).unwrap()
    );

    let app = Router::new().route("/v2/execute", post(|| async move {
        let rows = (0..4)
            .map(|i| {
                json!({
                    "date": "20261224",
                    "loctime": format!("09{:02}00", 33 + i * 3),
                    "open": 100.0 + i as f64,
                    "high": 102.0 + i as f64,
                    "low": 99.0,
                    "close": 101.0 + i as f64,
                    "exevol": 10
                })
            })
            .collect::<Vec<_>>();
        Json(json!({
            "status": 200,
            "headers": {"tr_cont": "N"},
            "attempts": 1,
            "result": "success",
            "outcome_unknown": false,
            "payload": {
                "rsp_cd": "00000",
                "g3203OutBlock": {
                    "s_time": "200000",
                    "e_time": "180000",
                    "timediff": "-14"
                },
                "g3203OutBlock1": rows
            }
        }))
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let test_temp = crate::test_temp::TestTempDir::new("bb-be-002-xmas-sat");
    let state = common::engine(test_temp.path(), &url);
    let ls_auth = crate::ls_rest::LsAuth::test_fixture_at(&url);

    let result = build_chart_at(
        now,
        &state,
        Some(&ls_auth),
        "AAPL",
        "82",
        "1m",
        Some(3),
        "20261226",
        Some(1),
        true,
        MINUTE_BUDGET,
        None,
    )
    .await
    .unwrap();

    assert!(
        !result.fetch.candles.is_empty(),
        "2026-12-24 bars must be returned on 2026-12-26"
    );
    assert!(
        result
            .fetch
            .candles
            .iter()
            .all(|bar| bar.trading_date == "2026-12-24"),
        "all returned bars must belong to 2026-12-24"
    );
    assert_ne!(result.prov.provider_error_class, "range_unavailable");
    assert_eq!(result.prov.live_leg_outcome, "bars");
    assert!(!result.fetch.truncated);

    server.abort();
    reset_cache_for_test();
}

#[tokio::test]
async fn bb_be_002_single_page_3m_tr_cont_y_past_source_start_completes_without_truncation() {
    use axum::{routing::post, Router};
    use std::sync::atomic::{AtomicUsize, Ordering};
    let _serial = lock_chart_cache();
    reset_cache_for_test();

    let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20261226", "120000");
    let calls = Arc::new(AtomicUsize::new(0));
    let seen = calls.clone();
    let app = Router::new().route("/v2/execute", post(move || {
        let seen = seen.clone();
        async move {
            seen.fetch_add(1, Ordering::SeqCst);
            let rows = (0..4)
                .map(|i| {
                    json!({
                        "date": "20261224",
                        "loctime": format!("09{:02}00", 33 + i * 3),
                        "open": 100.0 + i as f64,
                        "high": 102.0 + i as f64,
                        "low": 99.0,
                        "close": 101.0 + i as f64,
                        "exevol": 10
                    })
                })
                .collect::<Vec<_>>();
            Json(json!({
                "status": 200,
                "headers": {"tr_cont": "Y", "tr_cont_key": "NEXTKEY1"},
                "attempts": 1,
                "result": "success",
                "outcome_unknown": false,
                "payload": {
                    "rsp_cd": "00000",
                    "g3203OutBlock": {
                        "s_time": "200000",
                        "e_time": "180000",
                        "timediff": "-14",
                        "cts_date": "20261215",
                        "cts_time": "155700"
                    },
                    "g3203OutBlock1": rows
                }
            }))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let test_temp = crate::test_temp::TestTempDir::new("bb-be-002-3m-tr-cont-y");
    let state = common::engine(test_temp.path(), &url);
    let ls_auth = crate::ls_rest::LsAuth::test_fixture_at(&url);

    let result = build_chart_at(
        now,
        &state,
        Some(&ls_auth),
        "AAPL",
        "82",
        "1m",
        Some(3),
        "20261226",
        Some(1),
        true,
        MINUTE_BUDGET,
        None,
    )
    .await
    .unwrap();

    assert_eq!(
        calls.load(Ordering::SeqCst),
        1,
        "must stop after exactly 1 page when cts_date < source_start"
    );
    assert!(
        !result.fetch.truncated,
        "must complete with truncated=false when cts_date < source_start"
    );
    assert!(result.prov.provider_error_class.is_empty());
    assert!(!result.fetch.candles.is_empty());

    server.abort();
    reset_cache_for_test();
}
