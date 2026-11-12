//! US reservation uses the same canonical admission policy as the frontend.
use super::*;
use std::sync::{
    atomic::{AtomicI64, AtomicUsize, Ordering},
    Arc,
};

#[tokio::test]
async fn order_reservation_admission_and_final_send_boundary() {
    let root = std::env::temp_dir().join(format!(
        "wts-reservation-{}-{}",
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
    for (name, at, delta, want, end) in [
        (
            "inside-edt",
            "2026-10-06T12:00:00+09:00",
            0,
            1,
            "2026-10-06T16:30:00+09:00",
        ),
        (
            "inside-est",
            "2026-11-19T22:45:00+09:00",
            0,
            1,
            "2026-11-19T23:20:00+09:00",
        ),
        ("after-edt-cutoff", "2026-10-06T22:20:01+09:00", 0, 0, ""),
        ("after-est-cutoff", "2026-11-19T23:20:01+09:00", 0, 0, ""),
        ("blackout", "2026-10-06T16:35:00+09:00", 0, 0, ""),
        (
            "blackout-wait",
            "2026-10-06T16:29:59+09:00",
            2,
            0,
            "2026-10-06T16:30:00+09:00",
        ),
        (
            "edt-final-wait",
            "2026-10-06T22:19:59+09:00",
            2,
            0,
            "2026-10-06T22:20:00+09:00",
        ),
        (
            "est-final-wait",
            "2026-11-19T23:19:59+09:00",
            2,
            0,
            "2026-11-19T23:20:00+09:00",
        ),
        ("dst-change-weekend", "2026-11-01T12:00:00+09:00", 0, 0, ""),
        ("unknown-calendar", "2026-10-07T12:00:00+09:00", 0, 0, ""),
        ("missing-window", "2026-10-06T12:00:00+09:00", 0, 0, ""),
    ] {
        let at = chrono::DateTime::parse_from_rfc3339(at)
            .unwrap()
            .with_timezone(&chrono::Utc);
        let now = Arc::new(AtomicI64::new(at.timestamp()));
        let posts = Arc::new(AtomicUsize::new(0));
        let path = "/uapi/overseas-stock/v1/trading/order-resv";
        let body = serde_json::json!({"OVRS_EXCG_CD":"NASD","PDNO":"AAPL","ORD_QTY":"1","OVRS_ORD_UNPR":"100"});
        for tr in ["TTTT3014U", "TTTT3016U"] {
            let window =
                crate::order_execution_window::resolve(root.to_str().unwrap(), path, tr, &body, at);
            if end.is_empty() && name != "missing-window" {
                assert!(window.is_err(), "{name}: unexpected admission");
                continue;
            }
            let mut window = window.unwrap();
            if !end.is_empty() {
                assert_eq!(
                    window.unwrap().end_utc,
                    chrono::DateTime::parse_from_rfc3339(end)
                        .unwrap()
                        .timestamp(),
                    "{name}"
                );
            }
            if name == "missing-window" {
                window = None;
            }
            let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
            let addr = listener.local_addr().unwrap();
            assert!(addr.ip().is_loopback());
            let (s, n) = (posts.clone(), now.clone());
            let router = axum::Router::new().fallback(move |req: axum::extract::Request| {
                let (s, n) = (s.clone(), n.clone());
                async move {
                    if req.uri().path() == "/uapi/hashkey" {
                        n.fetch_add(delta, Ordering::SeqCst);
                        return axum::Json(serde_json::json!({"HASH":"fixture"}));
                    }
                    s.fetch_add(1, Ordering::SeqCst);
                    axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"fixture"}}))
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
                app_key: "fixture".into(),
                app_sec: "fixture".into(),
                access_token: "fixture".into(),
            };
            now.store(at.timestamp(), Ordering::SeqCst);
            let before = posts.load(Ordering::SeqCst);
            let res = transport
                .submit(&reqwest::Client::new(), &creds, path, tr, &body, 1, window)
                .await;
            task.abort();
            assert_eq!(
                posts.load(Ordering::SeqCst) - before,
                want,
                "{name}/{tr}: {res:?}"
            );
            assert_eq!(res.is_ok(), want == 1, "{name}/{tr}: {res:?}");
            if want == 0 {
                let error = res.unwrap_err();
                error
                    .downcast_ref::<crate::n18_order_guard::Denial>()
                    .expect("typed no-send");
                assert_eq!(crate::n18_order_guard::error_json(&error)["sent"], false);
            }
        }
    }
    std::fs::remove_file(root.join("shared/wts-calendar.json")).unwrap();
    std::fs::remove_dir(root.join("shared")).unwrap();
    std::fs::remove_dir(root).unwrap();
}
