use super::*;
use axum::{http::StatusCode, routing::post, Json, Router};
use std::sync::{
    atomic::{AtomicBool, Ordering},
    Arc,
};

#[tokio::test]
async fn coordinator_restart_keeps_repair_unknown_until_a_new_walk_completes() {
    let unavailable = Arc::new(AtomicBool::new(true));
    let app = Router::new().route("/v2/execute", post({
        let unavailable = unavailable.clone();
        move |Json(input): Json<Value>| {
            let unavailable = unavailable.clone();
            async move {
                assert_eq!(input["tr"], "g3203");
                assert_eq!(input["body"]["g3203InBlock"]["keysymbol"], "82AAPL");
                if unavailable.load(Ordering::SeqCst) {
                    return (StatusCode::SERVICE_UNAVAILABLE, Json(json!({"fixture":"coordinator restarting"})));
                }
                (StatusCode::OK, Json(json!({"status":200,"headers":{"tr_cont":"N"},"payload":{
                    "rsp_cd":"00000","g3203OutBlock":{"cts_date":""},"g3203OutBlock1":[
                        {"date":"20261112","loctime":"100200","open":104,"high":105,"low":103,"close":104,"exevol":11},
                        {"date":"20261112","loctime":"100100","open":100,"high":101,"low":99,"close":100,"exevol":10}
                    ]},"sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null})))
            }
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let provider = BrokerProvider {
        http: PAGE_HTTP.clone(),
        gateway: base.clone(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(base)),
        deadline: None,
    };
    let at: DateTime<Utc> = "2026-11-12T15:01:01Z".parse().unwrap();
    let date = at.date_naive();
    let request = Request {
        key: Key {
            market: "us".into(),
            axis: "NAS".into(),
            symbol: "AAPL".into(),
            timeframe: "1m".into(),
            session: "regular".into(),
            adjusted: false,
        },
        from: date,
        to: date,
        as_of: at,
        min_bars: 1,
    };
    let end = at.timestamp() - 1;
    let failed = provider
        .repair_minutes(&request, end - 60, end)
        .await
        .err()
        .unwrap();
    assert_eq!(failed.reason, "minute_repair_coordinator_unavailable");
    unavailable.store(false, Ordering::SeqCst);
    let completed = provider
        .repair_minutes(&request, end - 60, end)
        .await
        .unwrap();
    assert_eq!(
        completed.bars.keys().copied().collect::<Vec<_>>(),
        [end - 60]
    );
    assert_eq!(completed.bars[&(end - 60)].close, 100.);
    assert!(completed.row_received.contains_key(&(end - 60)));
    server.abort();
}
