use super::*;
use base64::Engine;
use std::sync::{
    atomic::{AtomicI64, AtomicUsize, Ordering},
    Arc,
};

#[tokio::test]
async fn order_input_kis_us_signed_roundtrip_physical_boundaries() {
    let _guard = crate::history_cache::lock_owner_tests();
    let root = std::env::temp_dir().join(format!(
        "kis-us-input-{}-{}",
        std::process::id(),
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos()
    ));
    std::fs::create_dir_all(root.join("shared")).unwrap();
    std::fs::write(
        root.join("shared/wts-calendar.json"),
        include_bytes!("../../contracts/fixtures/wts-calendar/parity.json"),
    )
    .unwrap();
    let key = root.join("key");
    std::fs::write(&key, vec![b'k'; 64]).unwrap();
    struct Restore(Option<std::ffi::OsString>);
    impl Drop for Restore {
        fn drop(&mut self) {
            if let Some(v) = self.0.take() {
                std::env::set_var("FILL_STREAM_SECRET_FILE", v)
            } else {
                std::env::remove_var("FILL_STREAM_SECRET_FILE")
            }
        }
    }
    let _restore = Restore(std::env::var_os("FILL_STREAM_SECRET_FILE"));
    std::env::set_var("FILL_STREAM_SECRET_FILE", &key);
    for (route, at) in [
        ("order", "2026-10-06T09:44:59-04:00"),
        ("daytime-order", "2026-10-06T02:44:59-04:00"),
    ] {
        for side in ["buy", "sell"] {
            for (name, delta, want) in [
                ("signed-expired", 2, 0),
                ("signed-inside", 0, 1),
                ("manual-session-only", 2, 1),
            ] {
                let now = chrono::DateTime::parse_from_rfc3339(at)
                    .unwrap()
                    .with_timezone(&chrono::Utc);
                let clock = Arc::new(AtomicI64::new(now.timestamp()));
                let posts = Arc::new(AtomicUsize::new(0));
                let path = format!("/uapi/overseas-stock/v1/trading/{route}");
                let matrix: serde_json::Value =
                    serde_json::from_slice(include_bytes!("generated_kis_us_order_tr.json"))
                        .unwrap();
                let tr = matrix[&path][side]["real"].as_str().unwrap();
                let order = serde_json::json!({"PDNO":"AAPL","ORD_QTY":"1","OVRS_ORD_UNPR":"100.0000","OVRS_EXCG_CD":"NASD","ORD_DVSN":"00","ORD_SVR_DVSN_CD":"0","CTAC_TLNO":"","MGCO_APTM_ODNO":"","SLL_TYPE":if side=="sell"{"00"}else{""},"session":if route=="daytime-order"{"daytime"}else{"regular"},"ord_dv":side,"order_dv":side});
                let frame = serde_json::json!({"schema_version":1,"request_id":format!("{route}-{side}-{name}"),"issued_at_utc":now.timestamp(),"end_utc":now.timestamp()+3600,"input_valid_until_utc":now.timestamp()+1,"input_validity_reason":"decision_input","market":"us","provider":"kis","profile":"prod","user_id":"fixture","order":order});
                let raw = serde_json::to_vec_pretty(&frame).unwrap();
                let signature =
                    crate::order_execution_window::sign_gateway_order_input(&raw).unwrap();
                let proof = crate::order_execution_window::roundtrip::Proof {
                    raw_base64: base64::engine::general_purpose::STANDARD.encode(&raw),
                    signature,
                };
                let mut body = order.clone();
                let map = body.as_object_mut().unwrap();
                map.remove("ord_dv");
                map.remove("order_dv");
                map.insert("CANO".into(), "fixture-account".into());
                map.insert("ACNT_PRDT_CD".into(), "01".into());
                let window = crate::order_execution_window::resolve(
                    root.to_str().unwrap(),
                    &path,
                    tr,
                    &body,
                    now,
                )
                .unwrap();
                let window = if name == "manual-session-only" {
                    assert!(window.unwrap().input_valid_until_utc.is_none());
                    window
                } else {
                    let authenticated =
                        crate::order_execution_window::roundtrip::authenticate(&proof, now)
                            .unwrap();
                    for key in ["PDNO", "ORD_QTY", "OVRS_ORD_UNPR", "OVRS_EXCG_CD", "CANO"] {
                        let mut changed = body.clone();
                        changed[key] = "changed".into();
                        assert!(
                            authenticated
                                .bind(&path, tr, &changed, "fixture-account", "01")
                                .is_err(),
                            "unbound {key}"
                        );
                    }
                    assert!(authenticated
                        .bind(&path, "NOT_THE_SIGNED_SIDE", &body, "fixture-account", "01")
                        .is_err());
                    let bounds = authenticated
                        .bind(&path, tr, &body, "fixture-account", "01")
                        .unwrap();
                    let window = bounds.apply(window, now).unwrap();
                    assert_eq!(
                        window.unwrap().input_valid_until_utc,
                        Some(now.timestamp() + 1)
                    );
                    window
                };
                let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
                let addr = listener.local_addr().unwrap();
                assert!(addr.ip().is_loopback());
                let (s, c) = (posts.clone(), clock.clone());
                let router = axum::Router::new().fallback(move |req: axum::extract::Request| {
                    let (s, c) = (s.clone(), c.clone());
                    async move {
                        if req.uri().path() == "/uapi/hashkey" {
                            c.fetch_add(delta, Ordering::SeqCst);
                            return axum::Json(serde_json::json!({"HASH":"fixture"}));
                        }
                        s.fetch_add(1, Ordering::SeqCst);
                        let bytes = axum::body::to_bytes(req.into_body(), 65536).await.unwrap();
                        let value: serde_json::Value = serde_json::from_slice(&bytes).unwrap();
                        assert!(value.get("_watch_bot_order_input").is_none());
                        assert!(value.get("signature").is_none());
                        axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"fixture"}}))
                    }
                });
                let task =
                    tokio::spawn(async move { axum::serve(listener, router).await.unwrap() });
                let c = clock.clone();
                let transport = OrderTransport {
                    client: reqwest::Client::builder()
                        .redirect(reqwest::redirect::Policy::none())
                        .build()
                        .unwrap(),
                    base: format!("http://{addr}"),
                    now: Arc::new(move || {
                        chrono::DateTime::from_timestamp(c.load(Ordering::SeqCst), 0).unwrap()
                    }),
                    policy: crate::n18_order_guard::Policy::parse(include_bytes!(
                        "../../contracts/temporary-order-policy.json"
                    )),
                };
                let creds = Credentials {
                    app_key: "fixture".into(),
                    app_sec: "fixture".into(),
                    access_token: "fixture".into(),
                };
                let res = transport
                    .submit(&reqwest::Client::new(), &creds, &path, tr, &body, 1, window)
                    .await;
                task.abort();
                assert_eq!(
                    posts.load(Ordering::SeqCst),
                    want,
                    "{route}/{side}/{name}: {res:?}"
                );
                assert_eq!(res.is_ok(), want == 1);
                if want == 0 {
                    let e = res.unwrap_err();
                    let d = e.downcast_ref::<crate::n18_order_guard::Denial>().unwrap();
                    assert_eq!(d.code, "order_input_expired");
                    assert!(!d.sent);
                }
                let invalid = crate::order_execution_window::roundtrip::Proof {
                    raw_base64: proof.raw_base64,
                    signature: "00".repeat(32),
                };
                assert!(
                    crate::order_execution_window::roundtrip::authenticate(&invalid, now).is_err()
                );
            }
        }
    }
    std::fs::remove_file(key).unwrap();
    std::fs::remove_file(root.join("shared/wts-calendar.json")).unwrap();
    std::fs::remove_dir(root.join("shared")).unwrap();
    std::fs::remove_dir(root).unwrap();
}

#[tokio::test]
async fn order_input_loopback_fixture_rejects_non_loopback_before_request() {
    let order = OrderRequest {
        _mode: "prod".into(),
        account: "fixture".into(),
        product_code: "01".into(),
        code: "005930".into(),
        side: Side::Buy,
        qty: 1,
        price: 100,
        ord_dvsn: "00".into(),
        cndt_pric: None,
        excg_id: "KRX".into(),
    };
    let result = submit_order_in_window_at_loopback(
        "https://broker-fixture.invalid/",
        Arc::new(chrono::Utc::now),
        &order,
        crate::n18_order_guard::ExecutionWindow::new(1, i64::MAX),
    )
    .await;
    assert!(result.is_err());
}
