//! R57 행 1 복원: 모의 실행(미리보기)은 실시간 전용 평가 시점이 든 전략을 어떤 시세·봉 조회보다
//! 먼저 거절한다. 원문(717808c0^ backtester_contracts.py)은 소스 순서·문자열을 확인했고,
//! 여기서는 실제 execute_strategy_at 응답과 외부 연결 0건으로 단언한다.
use super::*;
use std::sync::atomic::{AtomicUsize, Ordering};

fn request(entrypoints: serde_json::Value, nodes: serde_json::Value) -> ExecuteRequest {
    serde_json::from_value(json!({
        "stocks": ["005930"], "market_session": "J", "signal_timeframe": "1d",
        "builder_state": {"algorithm": {"graph": {
            "entryTrigger": "bar_close", "entrypoints": entrypoints, "nodes": nodes, "edges": []
        }}}
    }))
    .unwrap()
}

#[tokio::test]
async fn restore_r57_live_only_preview_is_rejected_before_any_outbound_read() {
    let hits = Arc::new(AtomicUsize::new(0));
    let app = axum::Router::new().fallback({
        let hits = hits.clone();
        move || async move {
            hits.fetch_add(1, Ordering::SeqCst);
            axum::http::StatusCode::SERVICE_UNAVAILABLE
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let root = std::env::temp_dir().join(format!("r57-w1-preview-{}", std::process::id()));
    std::fs::create_dir_all(&root).unwrap();
    let state = series_fetch::tests::n7f_test_state(&root, &url);
    let now = "2026-10-03T00:00:00Z"
        .parse::<chrono::DateTime<chrono::Utc>>()
        .unwrap();

    let live_only = request(
        json!([{"id": "on_bar", "trigger": "bar_close"}, {"id": "on_fill", "trigger": "order_fill"}]),
        json!([
            {"id": "on_bar", "kind": "trigger", "data": {"trigger": "bar_close"}},
            {"id": "on_fill", "kind": "trigger", "data": {"trigger": "order_fill"}}
        ]),
    );
    let response = execute_strategy_at(Arc::new(state), live_only, now).await.0;
    server.abort();
    let _ = server.await;
    std::fs::remove_dir_all(root).unwrap();
    assert_eq!(response["status"], "error", "{response}");
    assert_eq!(
        response["error_code"], "live_only_preview_unsupported",
        "{response}"
    );
    assert_eq!(
        response["live_only_triggers"],
        json!(["order_fill"]),
        "{response}"
    );
    assert_eq!(
        response["message"],
        graph_runtime::model::LIVE_ONLY_SIMULATION_BLOCK_REASON
    );
    assert_eq!(
        hits.load(Ordering::SeqCst),
        0,
        "rejected preview must not read anything outbound"
    );
}
