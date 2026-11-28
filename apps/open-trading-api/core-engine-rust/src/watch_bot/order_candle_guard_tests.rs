use super::*;
use std::sync::{
    atomic::{AtomicUsize, Ordering},
    Arc,
};

fn instant(value: &str) -> DateTime<Utc> {
    value.parse().unwrap()
}
fn bar(value: &str) -> Candle {
    Candle::new(instant(value).timestamp(), 100.0, 101.0, 99.0, 100.0, 10.0)
}
fn root() -> std::path::PathBuf {
    let path = std::env::temp_dir().join(format!(
        "w8-a-{}-{}",
        std::process::id(),
        Utc::now().timestamp_nanos_opt().unwrap()
    ));
    let date = chrono::NaiveDate::from_ymd_opt(2026, 11, 12).unwrap();
    let mut entries = Vec::new();
    for date in [date.pred_opt().unwrap(), date] {
        for (market, venue) in [("kr", "krx"), ("us", "regular")] {
            entries.push(crate::candle_expectations::tests::ordinary(
                market, venue, date,
            ));
        }
    }
    crate::wts_calendar::write_fixture(&path, entries);
    let master = crate::us_master::catalog_path(path.to_str().unwrap());
    std::fs::create_dir_all(master.parent().unwrap()).unwrap();
    std::fs::write(master, serde_json::to_vec(&serde_json::json!({
        "synced_at":"2026-11-12T00:00:00Z", "sources":[], "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
        "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
            "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
            "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
            "exchcd":"82","eligible":true}]
    })).unwrap()).unwrap();
    path
}

#[tokio::test]
async fn final_submission_rechecks_the_independent_clock_and_never_polls_stale_send() {
    let root = root();
    let posts = Arc::new(AtomicUsize::new(0));
    let app = axum::Router::new().fallback({
        let posts = posts.clone();
        move || {
            let posts = posts.clone();
            async move {
                posts.fetch_add(1, Ordering::SeqCst);
                axum::Json(serde_json::json!({"fixture":true}))
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move {
        axum::serve(listener, app).await.unwrap();
    });
    let client = reqwest::Client::builder().no_proxy().build().unwrap();
    for (session, symbol, at, last) in [
        (
            "J",
            "005930",
            "2026-11-12T01:05:30Z",
            "2026-11-12T01:04:00Z",
        ),
        (
            "regular",
            "AAPL",
            "2026-11-12T15:05:30Z",
            "2026-11-12T15:04:00Z",
        ),
    ] {
        let inputs = Inputs::primary("1m", &[bar(last)], Ok(()));
        let before = posts.load(Ordering::SeqCst);
        super::super::history::TEST_CANDLE_NOW
            .scope(instant(at), async {
                inputs
                    .check(root.to_str().unwrap(), symbol, session, now())
                    .unwrap();
                send(root.to_str().unwrap(), symbol, session, &inputs, async {
                    client
                        .post(&url)
                        .send()
                        .await
                        .map_err(|e| e.to_string())
                        .map(|_| ())
                })
                .await
                .unwrap();
            })
            .await;
        assert_eq!(posts.load(Ordering::SeqCst), before + 1);
        // Same actual decision input, one minute later after persistence / another
        // broker response. No new timestamp or fresh quote may renew this input.
        let expired = instant(at) + chrono::Duration::minutes(1);
        super::super::history::TEST_CANDLE_NOW
            .scope(expired, async {
                let error = send(root.to_str().unwrap(), symbol, session, &inputs, async {
                    client
                        .post(&url)
                        .send()
                        .await
                        .map_err(|e| e.to_string())
                        .map(|_| ())
                })
                .await
                .unwrap_err();
                assert!(matches!(
                    super::super::order_outcome::error_outcome(&error),
                    super::super::order_outcome::Outcome::NotSent
                ));
                let wire: serde_json::Value = serde_json::from_str(&error).unwrap();
                assert_eq!(wire["code"], "order_input_expired");
                assert_eq!(wire["sent"], false);
            })
            .await;
        assert_eq!(
            posts.load(Ordering::SeqCst),
            before + 1,
            "expired BUY/SELL/exit/initial-stop share the same non-polled boundary"
        );
    }
    server.abort();
    std::fs::remove_dir_all(root).unwrap();
}

#[test]
fn missing_damaged_and_auxiliary_stale_inputs_cannot_be_authorized_by_a_current_primary() {
    let root = root();
    let at = instant("2026-11-12T01:05:30Z");
    let good = bar("2026-11-12T01:04:00Z");
    for input in [
        Inputs::default(),
        Inputs::primary("1m", &[], Ok(())),
        Inputs::primary(
            "1m",
            &[Candle {
                close: f64::NAN,
                ..good
            }],
            Ok(()),
        ),
        Inputs::primary("1m", &[good], Err("source unavailable".into())),
    ] {
        assert!(input
            .check(root.to_str().unwrap(), "005930", "J", at)
            .is_err());
    }
    let mut input = Inputs::primary("1m", &[bar("2026-11-12T01:05:00Z")], Ok(()));
    input.series.push(Input {
        target: "self".into(),
        timeframe: "3m".into(),
        observed_at_millis: None,
        candles: vec![bar("2026-11-12T01:00:00Z")],
    });
    assert!(input
        .check(
            root.to_str().unwrap(),
            "005930",
            "J",
            instant("2026-11-12T01:06:30Z")
        )
        .is_err());
    // The latest expected close, rather than the last supplied old D row, is
    // mandatory even for a fresh quote / time exit using a daily strategy.
    let old = Candle::new(
        instant("2026-11-10T00:00:00Z").timestamp(),
        100.0,
        101.0,
        99.0,
        100.0,
        10.0,
    );
    assert!(Inputs::primary("1d", &[old], Ok(()))
        .check(root.to_str().unwrap(), "005930", "J", at)
        .is_err());
    let mut forming = Inputs::primary("1m", &[good, bar("2026-11-12T01:05:00Z")], Ok(()));
    assert!(forming
        .check(root.to_str().unwrap(), "005930", "J", at)
        .is_err());
    forming.observe_primary(at.timestamp_millis());
    assert!(forming
        .check(root.to_str().unwrap(), "005930", "J", at)
        .is_ok());
    assert!(forming
        .check(
            root.to_str().unwrap(),
            "005930",
            "J",
            at + chrono::Duration::seconds(11)
        )
        .is_err());
    forming.series[0].candles.last_mut().unwrap().volume = 0.0;
    assert!(forming
        .check(root.to_str().unwrap(), "005930", "J", at)
        .unwrap_err()
        .contains("형성 중 봉에 오늘 체결 없음"));
    std::fs::remove_dir_all(root).unwrap();
}
