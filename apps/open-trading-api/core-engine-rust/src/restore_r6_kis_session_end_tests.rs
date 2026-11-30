//! 요구 6(복원): KIS 해시키 대기 중 허용 세션(20:00 KST)이 끝나면 물리 주문을 내지 않는다.
//! 원문: bd782c5b `n18_kis_physical_boundary_retry_redirect_and_positive_controls` 의 시간 경계.
use super::*;
use std::sync::{
    atomic::{AtomicI64, AtomicUsize, Ordering},
    Arc,
};

#[tokio::test]
async fn restore_r6_kis_session_end_during_hash_wait_sends_nothing() {
    let open = chrono::DateTime::parse_from_rfc3339("2026-09-14T19:59:59+09:00")
        .unwrap()
        .timestamp();
    let closed = chrono::DateTime::parse_from_rfc3339("2026-09-14T20:00:01+09:00")
        .unwrap()
        .timestamp();
    let now = Arc::new(AtomicI64::new(open));
    let sends = Arc::new(AtomicUsize::new(0));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    assert!(addr.ip().is_loopback());
    let (s, n) = (sends.clone(), now.clone());
    let router = axum::Router::new().fallback(move |req: axum::extract::Request| {
        let (s, n) = (s.clone(), n.clone());
        async move {
            if req.uri().path() == "/uapi/hashkey" {
                n.store(closed, Ordering::SeqCst); // 대기 중 세션 종료를 넘긴다
                return axum::Json(serde_json::json!({"HASH":"fixture-hash"}));
            }
            s.fetch_add(1, Ordering::SeqCst);
            axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"0000000017"}}))
        }
    });
    let task = tokio::spawn(async move { axum::serve(listener, router).await.unwrap() });
    let clock = now.clone();
    let transport = OrderTransport {
        client: reqwest::Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .build()
            .unwrap(),
        base: format!("http://{addr}"),
        now: Arc::new(move || {
            chrono::DateTime::from_timestamp(clock.load(Ordering::SeqCst), 0).unwrap()
        }),
        policy: crate::n18_order_guard::Policy::parse(include_bytes!(
            "../../contracts/temporary-order-policy.json"
        )),
    };
    let creds = Credentials {
        app_key: "fixture-key".into(),
        app_sec: "fixture-secret".into(),
        access_token: "fixture-token".into(),
    };
    let client = reqwest::Client::new();
    let res = transport
        .submit(
            &client,
            &creds,
            order_path(),
            "TTTC0012U",
            &serde_json::json!({"ORD_DVSN":"00"}),
            Some(crate::n18_order_guard::ExecutionWindow {
                start_utc: open - 3600,
                end_utc: closed - 1,
                ..Default::default()
            }),
        )
        .await;
    task.abort();
    assert!(
        res.is_err() && sends.load(Ordering::SeqCst) == 0,
        "session ended during hash wait but order was sent: sends={} ok={}",
        sends.load(Ordering::SeqCst),
        res.is_ok()
    );
}

#[tokio::test]
async fn order_window_kis_transport_controls() {
    for (name, at, end, delta, permit, cancel, foreign) in [
        (
            "inside-before",
            "2026-09-14T19:59:58+09:00",
            "2026-09-14T20:00:00+09:00",
            1,
            true,
            false,
            false,
        ),
        (
            "late-response-accepted",
            "2026-09-14T19:59:58+09:00",
            "2026-09-14T20:00:00+09:00",
            1,
            true,
            false,
            false,
        ),
        (
            "boundary-after",
            "2026-09-14T19:59:58+09:00",
            "2026-09-14T20:00:00+09:00",
            3,
            true,
            false,
            false,
        ),
        (
            "early-close",
            "2026-11-27T12:59:58-05:00",
            "2026-11-27T13:00:00-05:00",
            3,
            true,
            false,
            true,
        ),
        (
            "us-boundary",
            "2026-09-14T15:59:58-04:00",
            "2026-09-14T16:00:00-04:00",
            3,
            true,
            false,
            true,
        ),
        (
            "unavailable",
            "2026-09-14T19:59:58+09:00",
            "2026-09-14T20:00:00+09:00",
            3,
            false,
            false,
            false,
        ),
        (
            "cancel-after",
            "2026-09-14T19:59:58+09:00",
            "2026-09-14T20:00:00+09:00",
            3,
            false,
            true,
            false,
        ),
        (
            "undefined-reservation",
            "2026-09-14T19:59:58+09:00",
            "2026-09-14T20:00:00+09:00",
            3,
            false,
            false,
            false,
        ),
        (
            "undefined-future",
            "2026-09-14T19:59:58+09:00",
            "2026-09-14T20:00:00+09:00",
            3,
            false,
            false,
            false,
        ),
        (
            "input-expired",
            "2026-09-14T19:00:00+09:00",
            "2026-09-14T20:00:00+09:00",
            3,
            true,
            false,
            false,
        ),
    ] {
        let open = chrono::DateTime::parse_from_rfc3339(at)
            .unwrap()
            .timestamp();
        let end = chrono::DateTime::parse_from_rfc3339(end)
            .unwrap()
            .timestamp();
        let now = Arc::new(AtomicI64::new(open));
        let sends = Arc::new(AtomicUsize::new(0));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let (s, n) = (sends.clone(), now.clone());
        let router = axum::Router::new().fallback(move |req: axum::extract::Request| {
            let (s, n) = (s.clone(), n.clone());
            async move {
                if req.uri().path() == "/uapi/hashkey" {
                    n.store(open + delta, Ordering::SeqCst);
                    return axum::Json(serde_json::json!({"HASH":"fixture"}));
                }
                s.fetch_add(1, Ordering::SeqCst);
                if name == "late-response-accepted" {
                    n.store(end + 1, Ordering::SeqCst);
                }
                if name=="undefined-reservation" {return axum::Json(serde_json::json!({"rt_cd":"0","output":{"rsvn_ord_seq":"0000000017"}}));}
                axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"0000000017"}}))
            }
        });
        let task = tokio::spawn(async move { axum::serve(listener, router).await.unwrap() });
        let clock = now.clone();
        let transport = OrderTransport {
            client: reqwest::Client::builder()
                .redirect(reqwest::redirect::Policy::none())
                .build()
                .unwrap(),
            base: format!("http://{addr}"),
            now: Arc::new(move || {
                chrono::DateTime::from_timestamp(clock.load(Ordering::SeqCst), 0).unwrap()
            }),
            policy: crate::n18_order_guard::Policy::parse(include_bytes!(
                "../../contracts/temporary-order-policy.json"
            )),
        };
        let mut window = permit.then_some(crate::n18_order_guard::ExecutionWindow {
            start_utc: open - 3600,
            end_utc: end,
            ..Default::default()
        });
        if name == "input-expired" {
            window = window.map(|w| w.with_input_validity(open + 2));
        }
        let creds = Credentials {
            app_key: "fixture".into(),
            app_sec: "fixture".into(),
            access_token: "fixture".into(),
        };
        let (path, tr, body) = if name == "undefined-reservation" {
            (
                "/uapi/domestic-stock/v1/trading/order-resv",
                "CTSC0008U",
                serde_json::json!({}),
            )
        } else if name == "undefined-future" {
            (
                "/uapi/domestic-futureoption/v1/trading/order",
                "TTTO1101U",
                serde_json::json!({}),
            )
        } else if cancel {
            (
                cancel_path(),
                "TTTC0013U",
                serde_json::json!({"RVSE_CNCL_DVSN_CD":"02"}),
            )
        } else if foreign {
            (
                "/uapi/overseas-stock/v1/trading/order",
                "TTTT1002U",
                serde_json::json!({"OVRS_EXCG_CD":"NASD"}),
            )
        } else {
            (
                order_path(),
                "TTTC0012U",
                serde_json::json!({"ORD_DVSN":"00"}),
            )
        };
        let result = transport
            .submit(&reqwest::Client::new(), &creds, path, tr, &body, window)
            .await;
        task.abort();
        let wanted = usize::from(
            name != "input-expired"
                && (name.starts_with("undefined-") || cancel || permit && open + delta < end),
        );
        assert_eq!(sends.load(Ordering::SeqCst), wanted, "{name}: {result:?}");
        assert_eq!(result.is_ok(), wanted == 1, "{name}: {result:?}");
        if name == "late-response-accepted" {
            assert_eq!(
                result.as_ref().unwrap()["_order_session"]["after_session_end"],
                true
            );
            assert_eq!(
                result.as_ref().unwrap()["_order_session"]["broker_outcome"],
                "accepted"
            );
        }
        if name == "input-expired" {
            assert_eq!(
                result
                    .as_ref()
                    .unwrap_err()
                    .downcast_ref::<crate::n18_order_guard::Denial>()
                    .unwrap()
                    .code,
                "order_input_expired"
            );
        }
        if wanted == 0 {
            assert!(
                result
                    .unwrap_err()
                    .downcast_ref::<crate::n18_order_guard::Denial>()
                    .is_some(),
                "{name}: no-send proof lost"
            );
        }
    }
}
