use super::*;
use crate::{kis_auth::AuthManager, kis_config::KisConfig, wts_calendar::types::CalendarState};
use std::sync::atomic::{AtomicUsize, Ordering};

#[tokio::test]
async fn degate_execute_calendar_and_evening_mock_sends() {
    let _fixture_guard = crate::history_cache::lock_owner_tests();
    use crate::calendar_contract::{
        boundary_proof_id, BoundaryOverrides, BoundaryWindow, Contract,
    };
    for (case, hour, venue, kind, expected, reason) in [
        ("holiday", 10, "KRX", "limit", 0, "휴장일 — 주문 불가"),
        ("early-close", 14, "KRX", "limit", 0, "장 마감 — 주문 불가"),
        ("unknown", 10, "KRX", "limit", 0, "calendar_unverified"),
        ("open", 10, "KRX", "limit", 1, ""),
        ("evening-open", 17, "NXT", "limit", 1, ""),
        (
            "evening-closed",
            21,
            "NXT",
            "limit",
            0,
            "장 마감 — 주문 불가",
        ),
        (
            "evening-unsupported",
            17,
            "KRX",
            "market",
            0,
            "KRX 애프터마켓에서 지원하지 않는 가격조건",
        ),
    ] {
        let test_temp = crate::test_temp::TestTempDir::new("w5-execute");
        let root = test_temp.path().to_path_buf();
        let day = chrono::NaiveDate::from_ymd_opt(2026, 10, 9).unwrap();
        if case != "unknown" {
            let mut entries = Vec::new();
            for axis in ["krx", "nxt"] {
                let mut e = crate::candle_expectations::tests::entry(
                    "kr",
                    axis,
                    day,
                    if case == "holiday" {
                        CalendarState::ConfirmedClosed
                    } else {
                        CalendarState::RuleProjectedOpen
                    },
                );
                if case == "early-close" {
                    let mut b = BoundaryOverrides {
                        suppressed_windows: vec![],
                        timezone: "Asia/Seoul".into(),
                        windows: vec![BoundaryWindow {
                            window_code: if axis == "krx" { "regular" } else { "main" }.into(),
                            start: "09:00:30".into(),
                            end: "13:00:00".into(),
                        }],
                        candle_slot_contract_sha256: Contract::load().unwrap().sha256,
                        boundary_proof_id: String::new(),
                    };
                    let sources = e
                        .proof
                        .source_refs
                        .iter()
                        .cloned()
                        .zip(e.proof.source_row_hashes.iter().cloned())
                        .collect::<Vec<_>>();
                    b.boundary_proof_id = boundary_proof_id("kr", axis, &e.date, &b, &sources);
                    e.boundary_overrides = Some(b);
                }
                entries.push(e);
            }
            crate::wts_calendar::write_fixture(&root, entries);
        }
        let mut state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
        state.auth = Some(AuthManager::new_with_cache_dir(
            KisConfig {
                my_app: "fixture".into(),
                my_sec: "fixture".into(),
                ..Default::default()
            },
            state.http.clone(),
            root.join("tokens"),
        ));
        let req = json!({"mode":"prod", "access_token":"fixture", "code":"A0005D0", "side":"buy", "qty":1,"price":70000,"venue":venue,"order_type":kind});
        let sends = Arc::new(AtomicUsize::new(0));
        let old = std::env::var("WTS_LIVE_ORDERS_ENABLED").ok();
        unsafe {
            std::env::set_var("WTS_LIVE_ORDERS_ENABLED", "true");
        }
        let state = Arc::new(state);
        let counter = sends.clone();
        let fixed =
            chrono::DateTime::parse_from_rfc3339(&format!("2026-10-09T{hour:02}:00:00+09:00"))
                .unwrap()
                .timestamp();
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let app = axum::Router::new().route(
            "/api/orders/execute",
            axum::routing::post(move |Json(req): Json<UiOrderRequest>| {
                let state = state.clone();
                let sends = counter.clone();
                async move {
                    execute_with(
                        state,
                        req,
                        || fixed,
                        move |_, _, order, _| {
                            sends.fetch_add(1, Ordering::SeqCst);
                            assert_eq!(order.code, "0005D0");
                            assert_eq!(order.excg_id, venue);
                            assert_eq!(order.qty, 1);
                            assert_eq!(order.price, 70000);
                            async { Ok(json!({"output":{"ODNO":"mock"}})) }
                        },
                    )
                    .await
                }
            }),
        );
        let server = tokio::spawn(async move {
            axum::serve(listener, app).await.unwrap();
        });
        let response: Value = reqwest::Client::new()
            .post(format!("http://{addr}/api/orders/execute"))
            .json(&req)
            .send()
            .await
            .unwrap()
            .json()
            .await
            .unwrap();
        server.abort();
        unsafe {
            if let Some(v) = old {
                std::env::set_var("WTS_LIVE_ORDERS_ENABLED", v);
            } else {
                std::env::remove_var("WTS_LIVE_ORDERS_ENABLED");
            }
        }
        assert_eq!(sends.load(Ordering::SeqCst), expected, "{case}: {response}");
        if expected == 0 {
            assert_eq!(response["sent"], false);
            assert!(
                response["message"].as_str().unwrap().contains(reason),
                "{case}: {response}"
            );
        } else {
            assert_eq!(response["data"]["order_id"], "mock");
        }
        println!(
            "{case}: mock_sends={expected}, message={}",
            response["message"]
        );
    }
}

#[test]
fn order_input_rpc_proof_is_typed_metadata_not_a_broker_field() {
    let req: GenericOrderProxyRequest = serde_json::from_value(serde_json::json!({"api_url":"/uapi/overseas-stock/v1/trading/order","tr_id_real":"TTTT1002U","PDNO":"AAPL","_watch_bot_order_input":{"raw_base64":"e30=","signature":"fixture"}})).unwrap();
    assert!(req.order_input.is_some());
    assert!(!req.extra.contains_key("_watch_bot_order_input"));
    assert_eq!(req.extra["PDNO"], "AAPL");
}

#[tokio::test]
async fn order_input_kis_us_actual_proxy_and_loopback_broker() {
    use base64::Engine;
    use std::sync::atomic::AtomicI64;
    let _guard = crate::history_cache::lock_owner_tests();
    let test_temp = crate::test_temp::TestTempDir::new("kis-us-rpc");
    let root = test_temp.path().to_path_buf();
    std::fs::create_dir_all(root.join("shared")).unwrap();
    std::fs::write(
        root.join("shared/wts-calendar.json"),
        include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
    )
    .unwrap();
    let key = root.join("key");
    std::fs::write(&key, vec![b'k'; 64]).unwrap();
    struct Restore(Vec<(&'static str, Option<std::ffi::OsString>)>);
    impl Drop for Restore {
        fn drop(&mut self) {
            for (key, value) in self.0.drain(..) {
                if let Some(v) = value {
                    std::env::set_var(key, v)
                } else {
                    std::env::remove_var(key)
                }
            }
        }
    }
    let _restore = Restore(vec![
        (
            "FILL_STREAM_SECRET_FILE",
            std::env::var_os("FILL_STREAM_SECRET_FILE"),
        ),
        (
            "WTS_LIVE_ORDERS_ENABLED",
            std::env::var_os("WTS_LIVE_ORDERS_ENABLED"),
        ),
    ]);
    std::env::set_var("FILL_STREAM_SECRET_FILE", &key);
    std::env::set_var("WTS_LIVE_ORDERS_ENABLED", "true");
    let mut state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
    state.auth = Some(AuthManager::new_with_cache_dir(
        KisConfig {
            my_app: "fixture".into(),
            my_sec: "fixture".into(),
            my_acct_stock: "12345678".into(),
            my_prod: "01".into(),
            ..Default::default()
        },
        state.http.clone(),
        root.join("tokens"),
    ));
    let state = Arc::new(state);
    let at = chrono::DateTime::parse_from_rfc3339("2026-10-06T09:44:59-04:00")
        .unwrap()
        .with_timezone(&chrono::Utc);
    for (name, delta, want) in [
        ("expired", 1, 0),
        ("inside", 0, 1),
        ("manual", 1, 1),
        ("bad-signature", 0, 0),
        ("body-mismatch", 0, 0),
        ("rpc-failure", 0, 0),
        ("throttle-known", 0, 1),
        ("prose-only", 0, 1),
        ("failure-flag-only", 0, 1),
        ("missing-rt-valid-id",0,1),
        ("numeric-rt-valid-id",0,1),
        ("success-without-id",0,1),
        ("failure-with-id",0,1),
        ("server-business-error", 0, 1),
        ("server-quota-error", 0, 1),
        ("missing-rt", 0, 1),
        ("numeric-rt", 0, 1),
        ("session-cap", 1, 0),
        ("extra-field", 0, 0),
        ("manual-rpc-failure", 0, 0),
    ] {
        let clock = Arc::new(AtomicI64::new(at.timestamp()));
        let posts = Arc::new(AtomicUsize::new(0));
        let dispatched = Arc::new(AtomicUsize::new(0));
        let original = json!({"PDNO":"AAPL","ORD_QTY":"1","OVRS_ORD_UNPR":"100.0000","OVRS_EXCG_CD":"NASD","ORD_DVSN":"00","ORD_SVR_DVSN_CD":"0","CTAC_TLNO":"","MGCO_APTM_ODNO":"","SLL_TYPE":"","session":"regular","ord_dv":"buy","order_dv":"buy"});
        let raw=serde_json::to_vec_pretty(&json!({"schema_version":1,"request_id":format!("rpc-{name}"),"issued_at_utc":at.timestamp(),"end_utc":at.timestamp()+if name=="session-cap"{1}else{3600},"input_valid_until_utc":at.timestamp()+if name=="session-cap"{3600}else{1},"input_validity_reason":"decision_input","market":"us","provider":"kis","profile":"prod","user_id":"fixture","order":original})).unwrap();
        let signature = crate::order_execution_window::sign_gateway_order_input(&raw).unwrap();
        let mut rpc = original;
        let map = rpc.as_object_mut().unwrap();
        map.remove("ord_dv");
        map.remove("order_dv");
        map.insert("mode".into(), "prod".into());
        map.insert("access_token".into(), "fixture".into());
        map.insert(
            "api_url".into(),
            "/uapi/overseas-stock/v1/trading/order".into(),
        );
        map.insert("tr_id_real".into(), "TTTT1002U".into());
        if name != "manual" && name != "manual-rpc-failure" {
            map.insert("_watch_bot_order_input".into(),json!({"raw_base64":base64::engine::general_purpose::STANDARD.encode(raw),"signature":if name=="bad-signature"{"00".repeat(32)}else{signature.clone()}}));
        }
        if name == "body-mismatch" {
            rpc["ORD_QTY"] = "2".into();
        }
        if name == "extra-field" {
            rpc["UNSIGNED_OPTION"] = "injected".into();
        }
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        assert!(addr.ip().is_loopback());
        let base = format!("http://{addr}");
        let (s, c) = (posts.clone(), clock.clone());
        let broker = axum::Router::new().fallback(move |req: axum::extract::Request| {
            let (s, c) = (s.clone(), c.clone());
            async move {
                use axum::response::IntoResponse;
                s.fetch_add(1, Ordering::SeqCst);
                assert_ne!(req.uri().path(), "/uapi/hashkey");
                assert!(!req.headers().contains_key("hashkey"));
                let raw = axum::body::to_bytes(req.into_body(), 65536).await.unwrap();
                let body: Value = serde_json::from_slice(&raw).unwrap();
                assert!(body.get("_watch_bot_order_input").is_none());
                assert_eq!(body["CANO"], "12345678");
                if name == "throttle-known" {
                    c.fetch_add(1, Ordering::SeqCst);
                    return Json(
                        json!({"rt_cd":"1","msg_cd":"EGW00201","msg1":"fixture throttle"}),
                    ).into_response();
                }
                if name=="server-business-error"||name=="server-quota-error" {
                    use axum::response::IntoResponse;
                    return (axum::http::StatusCode::INTERNAL_SERVER_ERROR,Json(json!({"rt_cd":"1","msg_cd":if name=="server-quota-error"{"EGW00201"}else{"OTHER_CODE"},"msg1":"fixture server failure"}))).into_response();
                }
                if name=="missing-rt-valid-id" {return Json(json!({"output":{"ODNO":"0000000017"}})).into_response();}
                if name=="numeric-rt-valid-id" {return Json(json!({"rt_cd":0,"output":{"ODNO":"0000000017"}})).into_response();}
                if name=="success-without-id" {return Json(json!({"rt_cd":"0"})).into_response();}
                if name=="failure-with-id" {return Json(json!({"rt_cd":"1","msg_cd":"OTHER_CODE","output":{"ODNO":"0000000017"}})).into_response();}
                if name=="missing-rt" {return Json(json!({"msg_cd":"MCA00000","output":{"ODNO":"fixture"}})).into_response();}
                if name=="numeric-rt" {return Json(json!({"rt_cd":0,"msg_cd":"MCA00000","output":{"ODNO":"fixture"}})).into_response();}
                if name=="failure-flag-only" {return Json(json!({"rt_cd":"1","msg1":"fixture rejection without detail code"})).into_response();}
                if name=="prose-only" {return Json(json!({"rt_cd":"1","msg_cd":"OTHER_CODE","msg1":"EGW00201 초당 거래건수를 초과 appears only as text"})).into_response();}
                Json(json!({"rt_cd":"0","output":{"ODNO":"0000000017"}})).into_response()
            }
        });
        let broker_task = tokio::spawn(async move { axum::serve(listener, broker).await.unwrap() });
        let now_clock = clock.clone();
        let send_clock = clock.clone();
        let sends = dispatched.clone();
        let Json(result) = order_proxy_with(
            state.clone(),
            serde_json::to_vec(&rpc).unwrap().into(),
            move || chrono::DateTime::from_timestamp(now_clock.load(Ordering::SeqCst), 0).unwrap(),
            move |mode, creds, path, tr, body, window| async move {
                sends.fetch_add(1, Ordering::SeqCst);
                assert_eq!(mode, kis_rest::Mode::Prod);
                assert_eq!(creds.app_key, "fixture");
                if name == "rpc-failure" || name == "manual-rpc-failure" {
                    anyhow::bail!("fixture uncertain RPC failure");
                }
                if name == "manual" {
                    assert!(window.unwrap().input_valid_until_utc.is_none());
                } else {
                    assert_eq!(
                        window.unwrap().input_valid_until_utc,
                        Some(at.timestamp() + if name == "session-cap" { 3600 } else { 1 })
                    );
                }
                let c = send_clock.clone();
                kis_rest::submit_raw_post_in_window_at_loopback(
                    &base,
                    Arc::new(move || {
                        chrono::DateTime::from_timestamp(c.fetch_max(at.timestamp() + delta, Ordering::SeqCst), 0).unwrap()
                    }),
                    &path,
                    &tr,
                    &body,
                    window,
                )
                .await
            },
        )
        .await;
        broker_task.abort();
        assert_eq!(posts.load(Ordering::SeqCst), want, "{name}: {result}");
        assert!(!result.to_string().contains(&signature));
        assert!(!result.to_string().contains("raw_base64"));
        match name {
            "expired" => {
                assert_eq!(result["code"], "order_input_expired");
                assert_eq!(result["sent"], false);
            }
            "bad-signature" | "body-mismatch" | "extra-field" => {
                assert_eq!(dispatched.load(Ordering::SeqCst), 0);
                assert!(result["sent"].is_null());
                assert_eq!(result["outcome"], "outcome_unknown");
            }
            "session-cap" => {
                assert_eq!(result["sent"], false);
                assert_eq!(result["code"], "order_session_ended");
            }
            "throttle-known" | "prose-only" | "server-quota-error" | "failure-flag-only" => {
                assert_eq!(dispatched.load(Ordering::SeqCst), 1);
                assert_eq!(result["sent"], true);
                assert_eq!(result["outcome"], "rejected");
                assert_eq!(result["error_code"], "upstream_rejected");
                assert_eq!(
                    result["broker_code"],
                    if name == "throttle-known" || name == "server-quota-error" {
                        "EGW00201"
                    } else if name == "failure-flag-only" {
                        ""
                    } else {
                        "OTHER_CODE"
                    }
                );
            }
            "rpc-failure"
            | "manual-rpc-failure"
            | "success-without-id"
            | "failure-with-id"
            | "server-business-error"
            | "missing-rt"
            | "numeric-rt" => {
                assert_eq!(dispatched.load(Ordering::SeqCst), 1);
                assert!(result["sent"].is_null());
                assert_eq!(result["outcome"], "outcome_unknown");
            }
            _ => assert_eq!(result["status"], "success"),
        }
        if name=="failure-with-id" {assert_eq!(result["received_order_id"],"0000000017");}
        if name=="missing-rt-valid-id"||name=="numeric-rt-valid-id" {assert_eq!(result["data"]["output"]["ODNO"],"0000000017");}
    }
    std::fs::remove_file(key).unwrap();
    std::fs::remove_file(root.join("shared/wts-calendar.json")).unwrap();
    std::fs::remove_dir(root.join("shared")).unwrap();
    // Unknown originals now have a protected archive; verify and clean only this
    // fixture's generated files rather than assuming the old empty root.
    let originals=root.join("order-response-private");
    let entries=std::fs::read_dir(&originals).unwrap();let mut count=0;
    for entry in entries {let path=entry.unwrap().path();assert_eq!(path.extension().unwrap(),"bin");assert!(path.is_file());std::fs::remove_file(path).unwrap();count+=1;}
    assert!(count>=4);
    std::fs::remove_dir(originals).unwrap();
    std::fs::remove_dir(root).unwrap();
}

// B4/D2: preview resolution must consume the wts calendar, not an empty holiday
// set plus static clock. These fixtures stay inside the test temp directory.
fn hotfix_b_request(venue: Option<&str>) -> UiOrderRequest {
    let mut value = serde_json::json!({
        "mode": "prod",
        "access_token": "fixture",
        "code": "005930",
        "side": "buy",
        "qty": 1,
        "price": 70000,
        "order_type": "limit"
    });
    if let Some(venue) = venue {
        value["venue"] = venue.into();
    }
    serde_json::from_value(value).unwrap()
}

#[test]
fn order_resolution_blocks_kr_weekday_holiday_from_parity_fixture() {
    let temp = crate::test_temp::TestTempDir::new("hotfix-b-holiday");
    let root = temp.path().to_path_buf();
    std::fs::create_dir_all(root.join("shared")).unwrap();
    std::fs::write(
        root.join("shared/wts-calendar.json"),
        include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
    )
    .unwrap();
    let at = chrono::DateTime::parse_from_rfc3339("2026-10-09T10:00:00+09:00")
        .unwrap()
        .timestamp();
    let Json(body) = order_resolution_with_clock(root.to_str().unwrap(), &hotfix_b_request(None), at);
    assert_eq!(body["blocked"], true, "{body}");
    assert_eq!(body["block_reason"], "calendar_unverified", "{body}");
}

#[test]
fn order_resolution_blocks_when_calendar_file_is_absent() {
    let temp = crate::test_temp::TestTempDir::new("hotfix-b-absent");
    let root = temp.path().to_path_buf();
    let at = chrono::DateTime::parse_from_rfc3339("2026-11-19T15:50:00+09:00")
        .unwrap()
        .timestamp();
    let Json(body) = order_resolution_with_clock(root.to_str().unwrap(), &hotfix_b_request(Some("KRX")), at);
    assert_eq!(body["blocked"], true, "{body}");
    assert_eq!(body["block_reason"], "calendar_unverified", "{body}");
}

#[test]
fn order_resolution_uses_suneung_boundary_windows() {
    use crate::calendar_contract::{boundary_proof_id, BoundaryOverrides, BoundaryWindow, Contract};
    let temp = crate::test_temp::TestTempDir::new("hotfix-b-suneung");
    let root = temp.path().to_path_buf();
    let day = chrono::NaiveDate::from_ymd_opt(2026, 11, 19).unwrap();
    let mut entry =
        crate::candle_expectations::tests::entry("kr", "krx", day, CalendarState::ConfirmedOpen);
    let mut boundaries = BoundaryOverrides {
        suppressed_windows: vec![],
        timezone: "Asia/Seoul".into(),
        windows: vec![BoundaryWindow {
            window_code: "regular".into(),
            start: "10:00:00".into(),
            end: "16:30:00".into(),
        }],
        candle_slot_contract_sha256: Contract::load().unwrap().sha256,
        boundary_proof_id: String::new(),
    };
    let sources = entry
        .proof
        .source_refs
        .iter()
        .cloned()
        .zip(entry.proof.source_row_hashes.iter().cloned())
        .collect::<Vec<_>>();
    boundaries.boundary_proof_id = boundary_proof_id("kr", "krx", &entry.date, &boundaries, &sources);
    entry.boundary_overrides = Some(boundaries);
    crate::wts_calendar::write_fixture(&root, vec![entry]);
    let at = chrono::DateTime::parse_from_rfc3339("2026-11-19T15:50:00+09:00")
        .unwrap()
        .timestamp();
    let Json(body) =
        order_resolution_with_clock(root.to_str().unwrap(), &hotfix_b_request(Some("KRX")), at);
    assert_eq!(body["blocked"], false, "{body}");
    assert_eq!(body["resolved_venue"], "KRX", "{body}");
    assert_eq!(body["resolved_order_type_code"], "00", "{body}");
    assert!(
        body["resolved_order_type_label"]
            .as_str()
            .is_some_and(|label| label.contains("본장")),
        "{body}"
    );
    assert_eq!(body["normalized_price"], 70000, "{body}");
}

#[test]
fn suppressed_boundary_window_does_not_open_live_order_session() {
    use crate::calendar_contract::{BoundaryOverrides, BoundaryWindow};
    let boundaries = BoundaryOverrides {
        suppressed_windows: vec!["after_execution".into()],
        timezone: "Asia/Seoul".into(),
        windows: vec![BoundaryWindow {
            window_code: "after_execution".into(),
            start: "15:40:00".into(),
            end: "20:00:00".into(),
        }],
        candle_slot_contract_sha256: String::new(),
        boundary_proof_id: String::new(),
    };
    let mut nxt_phase = "closed".to_string();
    let mut pre_active = false;
    apply_boundary_windows(&mut nxt_phase, &mut pre_active, "nxt", &boundaries, 17 * 3600).unwrap();
    assert_eq!(nxt_phase, "closed", "suppressed window opened NXT");
    let mut unsuppressed = boundaries.clone();
    unsuppressed.suppressed_windows.clear();
    nxt_phase = "closed".to_string();
    apply_boundary_windows(&mut nxt_phase, &mut pre_active, "nxt", &unsuppressed, 17 * 3600).unwrap();
    assert_eq!(nxt_phase, "after", "control window must open NXT");
}

#[test]
fn boundary_windows_preserve_overlap_after_order_entry_and_restricted() {
    use crate::calendar_contract::{BoundaryOverrides, BoundaryWindow};
    // D3: pre_offhours_close + opening_auction overlap keeps primary opening_auction AND sets pre_active.
    for reversed in [false, true] {
        let mut windows = vec![
            BoundaryWindow {
                window_code: "opening_auction".into(),
                start: "08:30:00".into(),
                end: "09:00:00".into(),
            },
            BoundaryWindow {
                window_code: "pre_offhours_close".into(),
                start: "08:30:00".into(),
                end: "08:40:00".into(),
            },
        ];
        if reversed {
            windows.reverse();
        }
        let boundaries = BoundaryOverrides {
            suppressed_windows: vec![],
            timezone: "Asia/Seoul".into(),
            windows,
            candle_slot_contract_sha256: String::new(),
            boundary_proof_id: String::new(),
        };
        let mut krx_phase = "closed".to_string();
        let mut pre_active = false;
        apply_boundary_windows(
            &mut krx_phase,
            &mut pre_active,
            "krx",
            &boundaries,
            8 * 3600 + 35 * 60,
        )
        .unwrap();
        assert_eq!(krx_phase, "opening_auction", "reversed={reversed}");
        assert!(pre_active, "reversed={reversed}");
    }

    // D3: NXT after_order_entry -> "after" and closing_price never overwrites "after".
    let nxt_after_boundaries = BoundaryOverrides {
        suppressed_windows: vec![],
        timezone: "Asia/Seoul".into(),
        windows: vec![
            BoundaryWindow {
                window_code: "after_order_entry".into(),
                start: "15:30:00".into(),
                end: "20:00:00".into(),
            },
            BoundaryWindow {
                window_code: "closing_price".into(),
                start: "15:30:00".into(),
                end: "16:00:00".into(),
            },
        ],
        candle_slot_contract_sha256: String::new(),
        boundary_proof_id: String::new(),
    };
    let mut nxt_phase = "closed".to_string();
    let mut pre_active = false;
    apply_boundary_windows(
        &mut nxt_phase,
        &mut pre_active,
        "nxt",
        &nxt_after_boundaries,
        15 * 3600 + 35 * 60,
    )
    .unwrap();
    assert_eq!(nxt_phase, "after");

    // D3: NXT restricted_order_entry stays restricted_order_entry (not open).
    let restricted = BoundaryOverrides {
        suppressed_windows: vec![],
        timezone: "Asia/Seoul".into(),
        windows: vec![BoundaryWindow {
            window_code: "restricted_order_entry".into(),
            start: "15:20:00".into(),
            end: "15:30:00".into(),
        }],
        candle_slot_contract_sha256: String::new(),
        boundary_proof_id: String::new(),
    };
    nxt_phase = "closed".to_string();
    apply_boundary_windows(
        &mut nxt_phase,
        &mut pre_active,
        "nxt",
        &restricted,
        15 * 3600 + 25 * 60,
    )
    .unwrap();
    assert_eq!(nxt_phase, "restricted_order_entry");
}

#[test]
fn live_order_plan_and_resolution_enforce_d515_to_d518_n2_n6() {
    let temp = crate::test_temp::TestTempDir::new("cm02-phase1-resolution");
    let root = temp.path().to_path_buf();
    let day = chrono::NaiveDate::from_ymd_opt(2026, 10, 6).unwrap();
    let entries = vec![
        crate::candle_expectations::tests::entry("kr", "krx", day, CalendarState::RuleProjectedOpen),
        crate::candle_expectations::tests::entry("kr", "nxt", day, CalendarState::RuleProjectedOpen),
    ];
    crate::wts_calendar::write_fixture(&root, entries);
    let root_str = root.to_str().unwrap();

    // D515: 08:35 auto limit -> KRX/00 (price preserved); explicit pre_offhours_close -> KRX/05 (0원); explicit NXT + GTP -> 27.
    let at_0835 = chrono::DateTime::parse_from_rfc3339("2026-10-06T08:35:00+09:00")
        .unwrap()
        .timestamp();
    let Json(auto_0835) = order_resolution_with_clock(root_str, &hotfix_b_request(None), at_0835);
    assert_eq!(auto_0835["blocked"], false, "{auto_0835}");
    assert_eq!(auto_0835["resolved_venue"], "KRX", "{auto_0835}");
    assert_eq!(auto_0835["resolved_order_type_code"], "00", "{auto_0835}");
    assert_eq!(auto_0835["normalized_price"], 70000, "{auto_0835}");

    let pre_close_req: UiOrderRequest = serde_json::from_value(serde_json::json!({
        "mode": "prod", "code": "005930", "side": "buy", "qty": 1, "price": 70000,
        "order_type": "limit", "intent": "pre_offhours_close", "venue": "KRX"
    }))
    .unwrap();
    let Json(pre_close) = order_resolution_with_clock(root_str, &pre_close_req, at_0835);
    assert_eq!(pre_close["blocked"], false, "{pre_close}");
    assert_eq!(pre_close["resolved_venue"], "KRX", "{pre_close}");
    assert_eq!(pre_close["resolved_order_type_code"], "05", "{pre_close}");
    assert_eq!(pre_close["normalized_price"], 0, "{pre_close}");

    let gtp_req: UiOrderRequest = serde_json::from_value(serde_json::json!({
        "mode": "prod", "code": "005930", "side": "buy", "qty": 1, "price": 70000,
        "order_type": "limit", "intent": "limit_gtp", "venue": "NXT"
    }))
    .unwrap();
    let Json(gtp) = order_resolution_with_clock(root_str, &gtp_req, at_0835);
    assert_eq!(gtp["blocked"], false, "{gtp}");
    assert_eq!(gtp["resolved_venue"], "NXT", "{gtp}");
    assert_eq!(gtp["resolved_order_type_code"], "27", "{gtp}");

    // D517 P3-PostClose-A: 15:45 explicit KRX limit -> 06(0원), market -> blocked.
    let at_1545 = chrono::DateTime::parse_from_rfc3339("2026-10-06T15:45:00+09:00")
        .unwrap()
        .timestamp();
    let Json(pc_limit) =
        order_resolution_with_clock(root_str, &hotfix_b_request(Some("KRX")), at_1545);
    assert_eq!(pc_limit["blocked"], false, "{pc_limit}");
    assert_eq!(pc_limit["resolved_venue"], "KRX", "{pc_limit}");
    assert_eq!(pc_limit["resolved_order_type_code"], "06", "{pc_limit}");
    assert_eq!(pc_limit["normalized_price"], 0, "{pc_limit}");

    let pc_market_req: UiOrderRequest = serde_json::from_value(serde_json::json!({
        "mode": "prod", "code": "005930", "side": "buy", "qty": 1, "price": 0,
        "order_type": "market", "venue": "KRX"
    }))
    .unwrap();
    let Json(pc_market) = order_resolution_with_clock(root_str, &pc_market_req, at_1545);
    assert_eq!(pc_market["blocked"], true, "{pc_market}");

    // Unknown order_type fails closed.
    let bad_type_req: UiOrderRequest = serde_json::from_value(serde_json::json!({
        "mode": "prod", "code": "005930", "side": "buy", "qty": 1, "price": 70000,
        "order_type": "lmit"
    }))
    .unwrap();
    let at_1000 = chrono::DateTime::parse_from_rfc3339("2026-10-06T10:00:00+09:00")
        .unwrap()
        .timestamp();
    let Json(bad_type) = order_resolution_with_clock(root_str, &bad_type_req, at_1000);
    assert_eq!(bad_type["blocked"], true, "{bad_type}");
    assert_eq!(bad_type["block_reason"], "invalid_order_type", "{bad_type}");

    // Public calendar helper for watch-bot callers (D516 Kiwoom auto blocked vs explicit NXT allowed).
    let at_1700 = chrono::DateTime::parse_from_rfc3339("2026-10-06T17:00:00+09:00")
        .unwrap()
        .timestamp();
    let kiwoom_auto = resolve_domestic_live_routing(root_str, "kiwoom", at_1700, "limit", "").unwrap();
    assert!(!kiwoom_auto.allowed);
    assert_eq!(
        kiwoom_auto.block_reason_code,
        "kiwoom_aftermarket_order_code_unconfirmed"
    );
    let kiwoom_nxt =
        resolve_domestic_live_routing(root_str, "kiwoom", at_1700, "market", "NXT").unwrap();
    assert!(kiwoom_nxt.allowed);
    assert_eq!(kiwoom_nxt.resolved_venue, "NXT");
    assert_eq!(kiwoom_nxt.order_type_code, "3");

    // N2 & N6: per-axis partial Unknown (krx missing, nxt open at 08:10).
    let partial_temp = crate::test_temp::TestTempDir::new("cm02-phase1-partial-unknown");
    let partial_root = partial_temp.path().to_path_buf();
    let nxt_only = vec![crate::candle_expectations::tests::entry(
        "kr",
        "nxt",
        day,
        CalendarState::RuleProjectedOpen,
    )];
    crate::wts_calendar::write_fixture(&partial_root, nxt_only);
    let at_0810 = chrono::DateTime::parse_from_rfc3339("2026-10-06T08:10:00+09:00")
        .unwrap()
        .timestamp();
    let Json(n2_auto) =
        order_resolution_with_clock(partial_root.to_str().unwrap(), &hotfix_b_request(None), at_0810);
    assert_eq!(n2_auto["blocked"], true, "{n2_auto}");
    let Json(n6_nxt) = order_resolution_with_clock(
        partial_root.to_str().unwrap(),
        &hotfix_b_request(Some("NXT")),
        at_0810,
    );
    assert_eq!(n6_nxt["blocked"], false, "{n6_nxt}");
    assert_eq!(n6_nxt["resolved_venue"], "NXT", "{n6_nxt}");
}

#[test]
fn market_order_with_limit_only_price_intent_is_blocked() {
    let temp = crate::test_temp::TestTempDir::new("cm02-market-price-intent-conflict");
    let root = temp.path().to_path_buf();
    let day = chrono::NaiveDate::from_ymd_opt(2026, 10, 6).unwrap();
    let entries = vec![
        crate::candle_expectations::tests::entry("kr", "krx", day, CalendarState::RuleProjectedOpen),
        crate::candle_expectations::tests::entry("kr", "nxt", day, CalendarState::RuleProjectedOpen),
    ];
    crate::wts_calendar::write_fixture(&root, entries);
    let root_str = root.to_str().unwrap();

    // 08:35 KST: market order_type or ord_dvsn="01" + pre_offhours_close must fail closed.
    let at_0835 = chrono::DateTime::parse_from_rfc3339("2026-10-06T08:35:00+09:00")
        .unwrap()
        .timestamp();
    for payload in [
        serde_json::json!({
            "mode": "prod", "code": "005930", "side": "buy", "qty": 1, "price": 0,
            "order_type": "market", "intent": "pre_offhours_close", "venue": "KRX"
        }),
        serde_json::json!({
            "mode": "prod", "code": "005930", "side": "buy", "qty": 1, "price": 0,
            "ord_dvsn": "01", "intent": "pre_offhours_close", "venue": "KRX"
        }),
    ] {
        let req: UiOrderRequest = serde_json::from_value(payload).unwrap();
        let Json(body) = order_resolution_with_clock(root_str, &req, at_0835);
        assert_eq!(body["blocked"], true, "{body}");
        assert_eq!(body["block_reason"], "invalid_order_intent", "{body}");
    }

    // 08:10 KST: market order_type or ord_dvsn="01" + limit_gtp must fail closed.
    let at_0810 = chrono::DateTime::parse_from_rfc3339("2026-10-06T08:10:00+09:00")
        .unwrap()
        .timestamp();
    for payload in [
        serde_json::json!({
            "mode": "prod", "code": "005930", "side": "buy", "qty": 1, "price": 0,
            "order_type": "market", "intent": "limit_gtp", "venue": "NXT"
        }),
        serde_json::json!({
            "mode": "prod", "code": "005930", "side": "buy", "qty": 1, "price": 0,
            "ord_dvsn": "01", "intent": "limit_gtp", "venue": "NXT"
        }),
    ] {
        let req: UiOrderRequest = serde_json::from_value(payload).unwrap();
        let Json(body) = order_resolution_with_clock(root_str, &req, at_0810);
        assert_eq!(body["blocked"], true, "{body}");
        assert_eq!(body["block_reason"], "invalid_order_intent", "{body}");
    }

    // 10:00 KST: position intents (e.g. scale-out) with market order remain allowed.
    let at_1000 = chrono::DateTime::parse_from_rfc3339("2026-10-06T10:00:00+09:00")
        .unwrap()
        .timestamp();
    let pos_market_req: UiOrderRequest = serde_json::from_value(serde_json::json!({
        "mode": "prod", "code": "005930", "side": "sell", "qty": 1, "price": 0,
        "order_type": "market", "intent": "scale-out", "venue": "KRX"
    }))
    .unwrap();
    let Json(pos_market) = order_resolution_with_clock(root_str, &pos_market_req, at_1000);
    assert_eq!(pos_market["blocked"], false, "{pos_market}");
    assert_eq!(pos_market["resolved_order_type_code"], "01", "{pos_market}");
}

fn cancel_for(venue: &str, ord_dvsn: &str) -> kis_rest::CancelRequest {
    kis_rest::CancelRequest {
        _mode: "prod".into(),
        account: "12345678".into(),
        product_code: "01".into(),
        krx_fwdg_ord_orgno: "00950".into(),
        orgn_odno: "0000000017".into(),
        excg_id: venue.into(),
        ord_dvsn: ord_dvsn.into(),
        rvse_cncl_dvsn_cd: "02".into(),
        qty_all_ord_yn: "Y".into(),
        qty: 0,
        price: 0,
    }
}

/// P0: 지정가 시간 초과 취소는 원주문의 거래소·주문구분을 그대로 보낸다.
#[test]
fn timeout_cancel_sends_original_venue_and_division_never_stop_defaults() {
    for venue in ["NXT", "KRX"] {
        // 워치봇 자동 취소는 ord_dvsn 을 빈 값으로 보내고 원주문 확인값(00)을 쓴다.
        let dvsn = resolve_cancel_ord_dvsn(Some(""), Some("00".into())).unwrap();
        let body = kis_rest::cancel_body(&cancel_for(venue, &dvsn)).unwrap();
        assert_eq!(body["EXCG_ID_DVSN_CD"], venue);
        assert_eq!(body["ORD_DVSN"], "00");
    }
}

#[test]
fn timeout_cancel_fails_closed_when_original_division_unknown_or_conflicting() {
    assert_eq!(
        resolve_cancel_ord_dvsn(Some(""), None).unwrap_err(),
        "원주문 주문구분 확인 실패"
    );
    assert_eq!(
        resolve_cancel_ord_dvsn(Some("22"), Some("00".into())).unwrap_err(),
        "원주문 주문구분 불일치"
    );
    // 수동 UI 하위 호환: 명시값 + 구 pending(구분 없음), 생략 + 구분 없음.
    assert_eq!(resolve_cancel_ord_dvsn(Some("00"), None).unwrap(), "00");
    assert_eq!(resolve_cancel_ord_dvsn(None, None).unwrap(), "00");
    assert_eq!(resolve_cancel_ord_dvsn(None, Some("05".into())).unwrap(), "05");
    // 거래소 미확인이면 취소 본문 자체가 만들어지지 않는다.
    assert!(kis_rest::cancel_body(&cancel_for("", "00")).is_err());
}

/// P0 end to end through the real `order_cancel` handler: JSON parsing, original
/// lookup (loopback gateway), division resolution, cancel body and session window
/// are real; only the physical KIS send and the clock are injected.
#[tokio::test]
async fn order_cancel_handler_sends_original_venue_and_division_or_nothing() {
    use base64::Engine;
    let _guard = crate::history_cache::lock_owner_tests();
    let test_temp = crate::test_temp::TestTempDir::new("kis-cancel-handler");
    let root = test_temp.path().to_path_buf();
    std::fs::create_dir_all(root.join("shared")).unwrap();
    std::fs::write(
        root.join("shared/wts-calendar.json"),
        include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
    )
    .unwrap();
    let key = root.join("key");
    std::fs::write(&key, vec![b'k'; 64]).unwrap();
    struct Restore(Vec<(&'static str, Option<std::ffi::OsString>)>);
    impl Drop for Restore {
        fn drop(&mut self) {
            for (key, value) in self.0.drain(..) {
                match value {
                    Some(v) => std::env::set_var(key, v),
                    None => std::env::remove_var(key),
                }
            }
        }
    }
    let _restore = Restore(vec![
        ("FILL_STREAM_SECRET_FILE", std::env::var_os("FILL_STREAM_SECRET_FILE")),
        ("WTS_LIVE_ORDERS_ENABLED", std::env::var_os("WTS_LIVE_ORDERS_ENABLED")),
    ]);
    std::env::set_var("FILL_STREAM_SECRET_FILE", &key);
    std::env::set_var("WTS_LIVE_ORDERS_ENABLED", "true");
    let at = chrono::DateTime::parse_from_rfc3339("2026-10-06T10:00:00+09:00")
        .unwrap()
        .with_timezone(&chrono::Utc);

    for (case, pending, requested_venue, requested, want_send) in [
        ("nxt-timeout-cancel", json!({"venue":"NXT","ord_dvsn_cd":"00"}), "", "", Some(("NXT", "00"))),
        ("nxt-forged-krx-rejected", json!({"venue":"NXT","ord_dvsn_cd":"00"}), "KRX", "", None),
        ("krx-timeout-cancel", json!({"venue":"KRX","ord_dvsn_cd":"00"}), "", "", Some(("KRX", "00"))),
        ("unknown-venue", json!({"venue":"","ord_dvsn_cd":"00"}), "", "", None),
        ("unknown-division", json!({"venue":"NXT","ord_dvsn_cd":""}), "", "", None),
        ("conflicting-division", json!({"venue":"NXT","ord_dvsn_cd":"00"}), "", "22", None),
    ] {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let mut row = json!({"order_no":"0000000017","org_no":"00950","stock_code":"005930","unfilled_qty":1});
        row.as_object_mut().unwrap().extend(pending.as_object().unwrap().clone());
        let gateway = axum::Router::new().fallback(move || {
            let row = row.clone();
            async move { Json(json!({"data":{"orders":[row]}})) }
        });
        let gateway_task = tokio::spawn(async move { axum::serve(listener, gateway).await.unwrap() });
        let mut state = crate::series_fetch::tests::n7f_test_state(&root, &base);
        state.auth = Some(AuthManager::new_with_cache_dir(
            KisConfig {
                my_app: "fixture".into(),
                my_sec: "fixture".into(),
                my_acct_stock: "12345678".into(),
                my_prod: "01".into(),
                ..Default::default()
            },
            state.http.clone(),
            root.join("tokens"),
        ));
        let state = Arc::new(state);
        let sent: Arc<std::sync::Mutex<Vec<Value>>> = Default::default();
        let sink = sent.clone();
        let body = json!({"mode":"prod","access_token":"fixture","order_no":"0000000017",
            "org_no":"00950","stock_code":"005930","ord_dvsn":requested,"venue":requested_venue});
        let Json(response) = order_cancel_with(
            state,
            Default::default(),
            serde_json::to_vec(&body).unwrap().into(),
            move || at,
            move |_mode, _creds, body, _window| async move {
                sink.lock().unwrap().push(body);
                Ok(json!({"rt_cd":"0"}))
            },
        )
        .await;
        gateway_task.abort();
        let sent = sent.lock().unwrap();
        match want_send {
            Some((venue, dvsn)) => {
                assert_eq!(sent.len(), 1, "{case}: {response}");
                assert_eq!(sent[0]["EXCG_ID_DVSN_CD"], venue, "{case}");
                assert_eq!(sent[0]["ORD_DVSN"], dvsn, "{case}");
            }
            None => {
                assert!(sent.is_empty(), "{case}: sent despite unconfirmed original");
                assert_eq!(response["sent"], json!(false), "{case}: {response}");
            }
        }
    }

    // A signed dependent stop cancel with an unknown send failure stays unknown.
    let state = {
        let mut state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
        state.auth = Some(AuthManager::new_with_cache_dir(
            KisConfig {
                my_app: "fixture".into(),
                my_sec: "fixture".into(),
                my_acct_stock: "12345678".into(),
                my_prod: "01".into(),
                ..Default::default()
            },
            state.http.clone(),
            root.join("tokens"),
        ));
        Arc::new(state)
    };
    let raw = serde_json::to_vec(&json!({
        "schema_version":1,"request_id":"cancel-1","operation_id":"op-1",
        "issued_at_utc":at.timestamp(),"end_utc":0,"input_valid_until_utc":at.timestamp()+600,
        "input_validity_reason":"dependent_stop_cancel","market":"kr","provider":"kis",
        "profile":"prod","user_id":"fixture",
        "order":{"order_no":"0000000017","org_no":"00950","venue":"KRX","ord_dvsn":"22",
            "rvse_cncl_dvsn_cd":"02"}
    }))
    .unwrap();
    let signature = crate::order_execution_window::sign_gateway_order_input(&raw).unwrap();
    let body = json!({"mode":"prod","access_token":"fixture","order_no":"0000000017",
        "org_no":"00950","stock_code":"005930","ord_dvsn":"22",
        "_watch_bot_order_input":{"raw_base64":base64::engine::general_purpose::STANDARD.encode(raw),"signature":signature}});
    let Json(response) = order_cancel_with(
        state,
        Default::default(),
        serde_json::to_vec(&body).unwrap().into(),
        move || at,
        |_mode, _creds, _body, _window| async move { anyhow::bail!("fixture uncertain failure") },
    )
    .await;
    assert_eq!(response["sent"], Value::Null, "{response}");
    assert_eq!(response["outcome"], "outcome_unknown");
    assert_eq!(response["error_code"], "result_indeterminate");
}
