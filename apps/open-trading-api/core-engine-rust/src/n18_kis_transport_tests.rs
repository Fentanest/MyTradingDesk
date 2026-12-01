//! This exercises the same final transport used by all three KIS submit APIs.
//! Only loopback hosts can enter the fixture; production never reads an override.
use super::*;
use std::sync::{
    atomic::{AtomicI64, AtomicUsize, Ordering},
    Arc,
};

#[tokio::test]
async fn n18_kis_physical_boundary_no_replay_redirect_and_positive_controls() {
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
                panic!("unexpected KIS hashkey request");
            }
            assert!(!req.headers().contains_key("hashkey"));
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
                _ => axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"0000000017"}}))
                    .into_response(),
            }
        }
    });
    let task = tokio::spawn(async move { axum::serve(listener, router).await.unwrap() });
    let clock = now.clone();
    let clock_scenario = scenario.clone();
    let transport = OrderTransport {
        client: reqwest::Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .build()
            .unwrap(),
        base: format!("http://{addr}"),
        now: Arc::new(move || {
            let instant = if clock_scenario.load(Ordering::SeqCst) == 1 {
                clock.swap(blocked, Ordering::SeqCst)
            } else {
                clock.load(Ordering::SeqCst)
            };
            chrono::DateTime::from_timestamp(instant, 0).unwrap()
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
    let body = serde_json::json!({"ORD_DVSN":"00"});
    let window = Some(crate::n18_order_guard::ExecutionWindow {
        start_utc: blocked - 86400,
        end_utc: blocked + 86400,
        ..Default::default()
    });
    assert!(transport
        .submit(&creds, order_path(), "TTTC0012U", &body, window)
        .await
        .is_ok());
    assert_eq!(hashes.load(Ordering::SeqCst), 0);
    assert_eq!(sends.load(Ordering::SeqCst), 1);
    transport
        .submit(
            &creds,
            cancel_path(),
            "TTTC0013U",
            &serde_json::json!({"RVSE_CNCL_DVSN_CD":"02"}),
            window,
        )
        .await
        .unwrap();
    transport
        .submit(
            &creds,
            "/uapi/overseas-stock/v1/trading/order",
            "TTTT1002U",
            &serde_json::json!({}),
            window,
        )
        .await
        .unwrap();
    assert_eq!(sends.load(Ordering::SeqCst), 3);
    now.store(blocked - 1, Ordering::SeqCst);
    scenario.store(1, Ordering::SeqCst);
    assert!(transport
        .submit(&creds, order_path(), "TTTC0012U", &body, window)
        .await
        .is_ok());
    assert_eq!(sends.load(Ordering::SeqCst), 4);
    now.store(blocked - 1, Ordering::SeqCst);
    scenario.store(2, Ordering::SeqCst);
    assert!(transport
        .submit(&creds, order_path(), "TTTC0012U", &body, window)
        .await
        .is_err());
    assert_eq!(sends.load(Ordering::SeqCst), 5);
    now.store(blocked - 1, Ordering::SeqCst);
    scenario.store(3, Ordering::SeqCst);
    assert!(transport
        .submit(&creds, order_path(), "TTTC0012U", &body, window)
        .await
        .is_err());
    assert_eq!(sends.load(Ordering::SeqCst), 6);
    assert_eq!(hops.load(Ordering::SeqCst), 0);
    now.store(blocked + 4 * 3600, Ordering::SeqCst);
    assert!(transport
        .submit(
            &creds,
            order_path(),
            "TTTC0012U",
            &serde_json::json!({"ORD_DVSN":"07"}),
            window
        )
        .await
        .is_err());
    assert_eq!(hashes.load(Ordering::SeqCst), 0);
    assert_eq!(sends.load(Ordering::SeqCst), 6);
    task.abort();
}

#[tokio::test]
async fn domestic_kis_order_tr_and_credit_stops_at_transport_boundary() {
    use crate::n18_order_guard::{Denial, ExecutionWindow};
    use serde_json::{json, Value};

    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let (requests, mut received) = tokio::sync::mpsc::unbounded_channel();
    let router = axum::Router::new().fallback(move |req: axum::extract::Request| {
        let requests = requests.clone();
        async move {
            let (parts, body) = req.into_parts();
            let raw = axum::body::to_bytes(body, 8192).await.unwrap();
            requests
                .send((
                    parts.uri.path().to_owned(),
                    parts.headers.get("tr_id").cloned(),
                    parts.headers.contains_key("hashkey"),
                    serde_json::from_slice::<Value>(&raw).unwrap(),
                ))
                .unwrap();
            axum::Json(json!({"rt_cd":"0","output":{"ODNO":"0000000017"}}))
        }
    });
    let task = tokio::spawn(async move { axum::serve(listener, router).await.unwrap() });
    let now = chrono::DateTime::parse_from_rfc3339("2026-09-14T01:00:00Z")
        .unwrap()
        .to_utc();
    let client = reqwest::Client::builder()
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .unwrap();
    let transport = OrderTransport {
        client,
        base: format!("http://{addr}"),
        now: Arc::new(move || now),
        policy: crate::n18_order_guard::Policy::parse(include_bytes!(
            "../../contracts/temporary-order-policy.json"
        )),
    };
    let creds = Credentials {
        app_key: "fixture-key".into(),
        app_sec: "fixture-secret".into(),
        access_token: "fixture-token".into(),
    };
    let window = Some(ExecutionWindow {
        start_utc: now.timestamp() - 60,
        end_utc: now.timestamp() + 60,
        ..Default::default()
    });
    let normal = json!({"ORD_DVSN":"00","ORD_UNPR":"60000","ORD_QTY":"1"});
    let cancel = json!({"RVSE_CNCL_DVSN_CD":"02","ORGN_ODNO":"0000000017"});
    let krx_stop = json!({
        "ORD_DVSN":"22","CNDT_PRIC":"59000","ORD_UNPR":"58000","EXCG_ID_DVSN_CD":"KRX"
    });
    let mut nxt_stop = krx_stop.clone();
    nxt_stop["EXCG_ID_DVSN_CD"] = json!("NXT");
    for (path, tr, expected_tr, body) in [
        (
            order_path(),
            order_tr_id(Mode::Prod, Side::Buy),
            "TTTC0012U",
            &normal,
        ),
        (
            order_path(),
            order_tr_id(Mode::Prod, Side::Sell),
            "TTTC0011U",
            &normal,
        ),
        (
            cancel_path(),
            cancel_tr_id(Mode::Prod),
            "TTTC0013U",
            &cancel,
        ),
        (credit_order_path(), "TTTC0051U", "TTTC0051U", &krx_stop),
        (credit_order_path(), "TTTC0052U", "TTTC0052U", &nxt_stop),
        (credit_order_path(), "TTTC0052U", "TTTC0052U", &normal),
    ] {
        transport
            .submit(&creds, path, tr, body, window)
            .await
            .unwrap();
        let (actual_path, header, has_hashkey, actual_body) = received.try_recv().unwrap();
        assert!(!has_hashkey);
        assert_eq!(actual_path, path);
        assert_eq!(header.unwrap().to_str().unwrap(), expected_tr);
        assert_eq!(&actual_body, body);
        assert!(received.try_recv().is_err(), "unexpected extra broker request");
    }

    for (path, tr, body) in [
        (order_path(), "TTTC0801U", &normal),
        (order_path(), "TTTC0802U", &normal),
        (cancel_path(), "TTTC0803U", &cancel),
        (
            "/uapi/domestic-futureoption/v1/trading/order-rvsecncl",
            "TTTN1103U",
            &cancel,
        ),
    ] {
        let err = transport
            .submit(&creds, path, tr, body, window)
            .await
            .expect_err(tr);
        let denial = err.downcast_ref::<Denial>().unwrap();
        assert_eq!(denial.code, "n18_invalid_order_command");
        assert!(!denial.sent);
        assert!(matches!(
            received.try_recv(),
            Err(tokio::sync::mpsc::error::TryRecvError::Empty)
        ));
    }

    for (field, value) in [
        ("ORD_DVSN", "00"),
        ("CNDT_PRIC", "0"),
        ("ORD_UNPR", "0"),
        ("EXCG_ID_DVSN_CD", "SOR"),
    ] {
        let mut body = krx_stop.clone();
        body[field] = json!(value);
        let err = transport
            .submit(
                &creds,
                credit_order_path(),
                "TTTC0051U",
                &body,
                window,
            )
            .await
            .expect_err(field);
        let denial = err.downcast_ref::<Denial>().unwrap();
        assert_eq!(denial.code, "order_stop_invalid");
        assert!(!denial.sent);
        assert!(matches!(
            received.try_recv(),
            Err(tokio::sync::mpsc::error::TryRecvError::Empty)
        ));
    }
    task.abort();
}
