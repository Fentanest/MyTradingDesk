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
        let root = std::env::temp_dir().join(format!("w5-execute-{}-{case}", std::process::id()));
        std::fs::create_dir_all(&root).unwrap();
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
                        move |_, _, _, order| {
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
        std::fs::remove_dir_all(&root).unwrap();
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
