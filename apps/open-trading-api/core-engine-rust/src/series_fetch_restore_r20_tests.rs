//! 요구 20(복원): 실제 gateway serializer 가 만든 본문을 실제 core decoder 가 읽어 봉 3개·원본 시각·소유권·축을 보존한다.
//! 본문은 gateway 시험(restore_r20_gateway_serializer_test.go)이 실제 handler 출력과 대조해 고정한
//! contracts/fixtures/r20-gateway-core/candle-batch-response.json 이다. 원문: 152548c6^ w_a1_gateway_core_actual_http_roundtrip.
use super::*;

const GATEWAY_BODY: &str =
    include_str!("../../contracts/fixtures/r20-gateway-core/candle-batch-response.json");

#[tokio::test]
async fn restore_r20_gateway_serializer_body_survives_core_decoder() {
    let app = axum::Router::new().fallback(|| async {
        (
            [("content-type", "application/json")],
            GATEWAY_BODY.to_string(),
        )
    });
    let root = std::env::temp_dir().join(format!("r20-{}", std::process::id()));
    std::fs::create_dir_all(&root).unwrap();
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = super::tests::n7f_test_state(&root, &url);
    let now = chrono::DateTime::parse_from_rfc3339("2026-09-18T20:00:00Z")
        .unwrap()
        .with_timezone(&chrono::Utc);
    let result = fetch_feed_minute_candles_batch_with_policy(
        &state,
        &["AAPL".into()],
        "regular",
        now,
        Ok(CandleBatchPolicy {
            revision: "fixture-e0".into(),
            max_codes: 200,
            max_bars: 10,
            max_body_bytes: 8192,
            max_response_bytes: 8192,
            timeout_ms: 30_000,
            concurrency: 1,
        }),
    )
    .await;
    server.abort();
    let _ = std::fs::remove_dir_all(root);
    let series = result["AAPL"].as_ref().unwrap();
    assert_eq!(series.bars.len(), 3);
    assert_eq!(series.writer_receipts.len(), 3);
    assert_eq!(series.bars[0].ts, 1789758000);
    assert_eq!(series.bars[2].close, 4.0);
    assert_eq!(series.observed_at.as_deref(), Some("2026-09-18T19:03:00Z"));
    let r = &series.writer_receipts;
    assert_eq!(r[0].owner_id.as_deref(), Some("owner-old"));
    assert_eq!(r[0].flush_seq, Some(16));
    assert_eq!(r[0].origin.as_deref(), Some("observed"));
    assert_eq!(r[0].observed_at.as_deref(), Some("2026-09-18T19:01:00Z"));
    assert_eq!(r[0].finality.as_deref(), Some("final"));
    assert_eq!(r[0].source.as_deref(), Some("ls_realtime_capture"));
    assert_eq!(r[1].owner_id.as_deref(), Some("owner-new"));
    assert_eq!(r[1].flush_seq, Some(17));
    assert_eq!(r[2].owner_id, None);
    assert_eq!(r[2].flush_seq, None);
    assert_eq!(r[2].finality.as_deref(), Some("forming"));
    assert_eq!(r[2].observed_at.as_deref(), Some("2026-09-18T19:03:00Z"));
}
