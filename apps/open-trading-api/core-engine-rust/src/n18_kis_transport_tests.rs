//! This exercises the same final transport used by all three KIS submit APIs.
//! Only loopback hosts can enter the fixture; production never reads an override.
use super::*;
use std::sync::{
    atomic::{AtomicI64, AtomicUsize, Ordering},
    Arc,
};

#[tokio::test]
async fn n18_kis_physical_boundary_retry_redirect_and_positive_controls() {
    let blocked = chrono::DateTime::parse_from_rfc3339("2026-09-14T07:00:00Z")
        .unwrap()
        .timestamp();
    let now = Arc::new(AtomicI64::new(blocked));
    let hashes = Arc::new(AtomicUsize::new(0));
    let sends = Arc::new(AtomicUsize::new(0));
    let hops = Arc::new(AtomicUsize::new(0));
    let scenario = Arc::new(AtomicUsize::new(0));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    assert!(addr.ip().is_loopback());
    let (h, s, j, n, m) = (
        hashes.clone(),
        sends.clone(),
        hops.clone(),
        now.clone(),
        scenario.clone(),
    );
    let router = axum::Router::new().fallback(move |req: axum::extract::Request| {
        let (h, s, j, n, m) = (h.clone(), s.clone(), j.clone(), n.clone(), m.clone());
        async move {
            use axum::response::IntoResponse;
            if req.uri().path() == "/uapi/hashkey" {
                h.fetch_add(1, Ordering::SeqCst);
                if m.load(Ordering::SeqCst) == 1 {
                    n.store(blocked, Ordering::SeqCst)
                };
                return axum::Json(serde_json::json!({"HASH":"fixture-hash"})).into_response();
            }
            if req.uri().path() == "/hop" {
                j.fetch_add(1, Ordering::SeqCst)
            } else {
                s.fetch_add(1, Ordering::SeqCst)
            };
            match m.load(Ordering::SeqCst) {
                2 => {
                    n.store(blocked, Ordering::SeqCst);
                    axum::Json(serde_json::json!({"rt_cd":"1","msg_cd":"EGW00201"})).into_response()
                }
                3 => (
                    axum::http::StatusCode::TEMPORARY_REDIRECT,
                    [("location", "/hop")],
                    "fixture redirect",
                )
                    .into_response(),
                _ => axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"fixture"}}))
                    .into_response(),
            }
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
    let body = serde_json::json!({"ORD_DVSN":"00"});
    let window = Some(crate::n18_order_guard::ExecutionWindow {
        start_utc: blocked - 86400,
        end_utc: blocked + 86400,
        ..Default::default()
    });
    assert!(transport
        .submit(&client, &creds, order_path(), "TTTC0802U", &body, 3, window)
        .await
        .is_ok());
    assert_eq!(hashes.load(Ordering::SeqCst), 1);
    assert_eq!(sends.load(Ordering::SeqCst), 1);
    transport
        .submit(
            &client,
            &creds,
            cancel_path(),
            "TTTC0013U",
            &serde_json::json!({"RVSE_CNCL_DVSN_CD":"02"}),
            1,
            window,
        )
        .await
        .unwrap();
    transport
        .submit(
            &client,
            &creds,
            "/uapi/overseas-stock/v1/trading/order",
            "TTTT1002U",
            &serde_json::json!({}),
            1,
            window,
        )
        .await
        .unwrap();
    assert_eq!(sends.load(Ordering::SeqCst), 3);
    now.store(blocked - 1, Ordering::SeqCst);
    scenario.store(1, Ordering::SeqCst);
    assert!(transport
        .submit(&client, &creds, order_path(), "TTTC0802U", &body, 3, window)
        .await
        .is_ok());
    assert_eq!(sends.load(Ordering::SeqCst), 4);
    now.store(blocked - 1, Ordering::SeqCst);
    scenario.store(2, Ordering::SeqCst);
    assert!(transport
        .submit(&client, &creds, order_path(), "TTTC0802U", &body, 3, window)
        .await
        .is_err());
    assert_eq!(sends.load(Ordering::SeqCst), 7);
    now.store(blocked - 1, Ordering::SeqCst);
    scenario.store(3, Ordering::SeqCst);
    assert!(transport
        .submit(&client, &creds, order_path(), "TTTC0802U", &body, 1, window)
        .await
        .is_err());
    assert_eq!(sends.load(Ordering::SeqCst), 8);
    assert_eq!(hops.load(Ordering::SeqCst), 0);
    now.store(blocked + 4 * 3600, Ordering::SeqCst);
    let before = hashes.load(Ordering::SeqCst);
    assert!(transport
        .submit(
            &client,
            &creds,
            order_path(),
            "TTTC0802U",
            &serde_json::json!({"ORD_DVSN":"07"}),
            1,
            window
        )
        .await
        .is_err());
    assert_eq!(hashes.load(Ordering::SeqCst), before);
    assert_eq!(sends.load(Ordering::SeqCst), 8);
    task.abort();
}
