//! WTS #139 W2: US limit-timeout cancel wire + fault injection. Local mock gateway
//! only (axum on 127.0.0.1); no broker request is ever sent.
use super::execution_policy::{
    complete_timeout_cancellation, finalize_cancelled_replace_plans, timed_out_limit_orders,
    CancelDisposition,
};
use super::{ownership, reconcile, WatchBotExecutionPolicy, WatchBotFill, WatchBotMoney};
use crate::order_response;
use axum::{http::StatusCode, Json, Router};
use serde_json::{json, Value};
use std::sync::{Arc, Mutex};

type Calls = Arc<Mutex<Vec<(String, Value)>>>;

async fn mock(status: u16, reply: Value) -> (String, Calls, tokio::task::JoinHandle<()>) {
    let calls: Calls = Arc::default();
    let captured = calls.clone();
    let app = Router::new().fallback(axum::routing::any(
        move |uri: axum::extract::OriginalUri, body: axum::body::Bytes| {
            let (captured, reply) = (captured.clone(), reply.clone());
            async move {
                let body = serde_json::from_slice(&body).unwrap_or(Value::Null);
                captured.lock().unwrap().push((uri.0.to_string(), body));
                (StatusCode::from_u16(status).unwrap(), Json(reply))
            }
        },
    ));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    (base, calls, tokio::spawn(async move { axum::serve(listener, app).await.unwrap() }))
}

fn accepted_reply() -> Value {
    let d = order_response::classify(
        "kis",
        "/uapi/overseas-stock/v1/trading/order-rvsecncl",
        "TTTT1004U",
        200,
        br#"{"rt_cd":"0","output":{"ODNO":"0000000002"}}"#,
        true,
    );
    assert_eq!(d.outcome, order_response::ACCEPTED);
    json!({"_order_response": d})
}

fn rejected_reply() -> Value {
    let d = order_response::classify(
        "kis",
        "/uapi/overseas-stock/v1/trading/order-rvsecncl",
        "TTTT1004U",
        200,
        br#"{"rt_cd":"1","msg_cd":"APBK0013","msg1":"rejected"}"#,
        true,
    );
    assert_eq!(d.outcome, order_response::REJECTED);
    json!({"_order_response": d})
}

fn at(rfc: &str) -> chrono::DateTime<chrono::Utc> {
    chrono::DateTime::parse_from_rfc3339(rfc).unwrap().with_timezone(&chrono::Utc)
}
// 2026-12-08 11:00 ET (regular) and 20:15 ET (Kiwoom settlement gap).
const REGULAR: &str = "2026-12-08T16:00:00Z";
const GAP: &str = "2026-12-09T01:15:00Z";

async fn cancel(
    base: &str,
    provider: &str,
    session: Option<&str>,
    venue: Option<&str>,
    now: &str,
) -> Result<Value, String> {
    let evidence = crate::test_temp::TestTempDir::new("w2-cancel");
    super::history::TEST_CANDLE_NOW
        .scope(
            at(now),
            super::gateway::cancel_gateway_overseas_order(
                evidence.path().to_str().unwrap(),
                &reqwest::Client::builder().no_proxy().build().unwrap(),
                base,
                "fixture",
                "prod",
                provider,
                "0000000001",
                "aapl",
                "BUY",
                6,
                session,
                venue,
            ),
        )
        .await
}

#[tokio::test]
async fn w2_cancel_wire_matrix_routes_and_payloads_match_the_gateway_contract() {
    let _consent = super::tests::MockLiveConsent::enable();
    let required = ["OVRS_EXCG_CD", "PDNO", "ORGN_ODNO", "RVSE_CNCL_DVSN_CD", "ORD_QTY", "OVRS_ORD_UNPR"];
    // (provider, session, path, present extras, absent keys)
    let cases: [(&str, &str, &str, &[&str], &[&str]); 4] = [
        ("kis", "regular", "/api/overseas-stock/order/order-rvsecncl", &["ORD_SVR_DVSN_CD", "MGCO_APTM_ODNO"], &["session", "ord_dv", "order_dv", "CTAC_TLNO"]),
        ("kis", "daytime", "/api/overseas-stock/order/daytime-order-rvsecncl", &["CTAC_TLNO", "ORD_SVR_DVSN_CD"], &["session", "ord_dv", "order_dv"]),
        ("kiwoom", "regular", "/api/overseas-stock/order/order-rvsecncl", &["session", "ord_dv"], &["CTAC_TLNO"]),
        ("toss", "pre", "/api/overseas-stock/order/order-rvsecncl", &["session", "ord_dv"], &["CTAC_TLNO"]),
    ];
    for (provider, session, path, present, absent) in cases {
        let (base, calls, server) = mock(200, accepted_reply()).await;
        cancel(&base, provider, Some(session), Some("NASD"), REGULAR).await.unwrap();
        let calls = calls.lock().unwrap();
        assert_eq!(calls.len(), 1, "{provider}/{session}");
        let (uri, body) = &calls[0];
        assert!(uri.starts_with(&format!("{path}?execution_provider={provider}&")), "{uri}");
        for key in required.iter().chain(present) {
            assert!(body.get(*key).is_some(), "{provider}/{session} missing {key}");
        }
        for key in absent {
            assert!(body.get(*key).is_none(), "{provider}/{session} must not send {key}");
        }
        assert_eq!(body["RVSE_CNCL_DVSN_CD"], "02");
        assert_eq!(body["ORGN_ODNO"], "0000000001");
        assert_eq!(body["PDNO"], "AAPL");
        assert_eq!(body["OVRS_EXCG_CD"], "NASD");
        assert_eq!(body["ORD_QTY"], "6");
        server.abort();
    }
}

#[tokio::test]
async fn w2_cancel_fail_closed_cases_never_reach_the_gateway() {
    let _consent = super::tests::MockLiveConsent::enable();
    let (base, calls, server) = mock(200, accepted_reply()).await;
    let blocked = [
        ("ls", Some("regular"), Some("NASD"), REGULAR),
        ("kis", None, Some("NASD"), REGULAR),
        ("kis", Some("regular"), None, REGULAR),
        ("toss", Some("  "), Some("NASD"), REGULAR),
        ("kis", Some("weekend"), Some("NASD"), REGULAR),
        ("kiwoom", Some("after"), Some("NASD"), GAP),
    ];
    for (provider, session, venue, now) in blocked {
        let error = cancel(&base, provider, session, venue, now).await.unwrap_err();
        let mut fills = vec![fill("submitted")];
        let c = cancellation(&fills[0]);
        let got = complete_timeout_cancellation(&mut fills, &c, Err(error)).unwrap();
        assert_eq!(got, CancelDisposition::Rejected, "{provider} {session:?} {venue:?}");
        assert_eq!(fills[0].reconciliation_status.as_deref(), Some("submitted"));
    }
    assert!(calls.lock().unwrap().is_empty(), "no HTTP call for any fail-closed case");
    server.abort();
}

fn fill(status: &str) -> WatchBotFill {
    WatchBotFill {
        id: "f".into(),
        timestamp: "2026-12-08T11:00:00-05:00".into(),
        stock_code: "AAPL".into(),
        side: "BUY".into(),
        order_id: Some("0000000001".into()),
        signal_key: Some("s".into()),
        order_type: Some("limit".into()),
        submitted_quantity: Some(10),
        remaining_quantity: Some(10),
        reconciliation_status: Some(status.into()),
        order_session: Some("regular".into()),
        venue: Some("NASD".into()),
        ..Default::default()
    }
}

fn cancellation(fill: &WatchBotFill) -> super::execution_policy::TimeoutCancellation {
    let policy = WatchBotExecutionPolicy {
        limit_timeout_seconds: Some(30),
        max_cancel_replace: Some(1),
        partial_fill_policy: Some("replace_remaining".into()),
        ..WatchBotExecutionPolicy::default()
    };
    let now = at("2026-12-08T17:00:00Z").timestamp();
    timed_out_limit_orders(std::slice::from_ref(fill), &policy, now).remove(0)
}

fn history(fill: &WatchBotFill, filled: u64, cancelled: bool) -> super::GatewayOrderHistoryOrder {
    super::GatewayOrderHistoryOrder {
        order_no: "0000000001".into(),
        stock_code: "AAPL".into(),
        order_date: reconcile::fill_order_date(fill),
        order_qty: 10,
        filled_qty: filled,
        unfilled_qty: 10 - filled,
        avg_price: 100,
        total_filled_amount: 100 * filled,
        cancelled,
        ..Default::default()
    }
}

fn costs() -> super::cost_schedule::JobCostPolicy {
    super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0)
}

#[tokio::test]
async fn w2_cancel_end_to_end_ack_then_broker_reconciliation() {
    let _consent = super::tests::MockLiveConsent::enable();
    // 정상 ACK → cancel_pending(계획 0) → partial_cancelled 대사 → 미체결 6주만.
    // 정상 ACK → 취소 중 전량 체결 → 계획 0.
    for (filled, cancelled, expect_plan) in [(4u64, true, Some(6u64)), (10, false, None)] {
        let (base, _calls, server) = mock(200, accepted_reply()).await;
        let mut fills = vec![fill("submitted")];
        let c = cancellation(&fills[0]);
        let confirmed = cancel(&base, "kis", Some("regular"), Some("NASD"), REGULAR).await.map(|_| ());
        let got = complete_timeout_cancellation(&mut fills, &c, confirmed).unwrap();
        assert_eq!(got, CancelDisposition::Accepted);
        assert_eq!(fills[0].reconciliation_status.as_deref(), Some("cancel_pending"));
        assert!(!ownership::fill_is_terminal(&fills[0]));
        let mut plans = Vec::new();
        finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert!(plans.is_empty(), "ACK alone opens no plan");
        let order = history(&fills[0], filled, cancelled);
        reconcile::reconcile_live_fill_records(&mut fills, std::slice::from_ref(&order), &costs());
        finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert_eq!(plans.first().map(|plan| plan.remaining_quantity), expect_plan);
        server.abort();
    }
}

#[tokio::test]
async fn w2_cancel_end_to_end_rejected_and_unknown_responses() {
    let _consent = super::tests::MockLiveConsent::enable();
    // 게이트웨이 확정 거절(HTTP 4xx + rejected) → 원주문 유지.
    let (base, _calls, server) = mock(400, rejected_reply()).await;
    let mut fills = vec![fill("submitted")];
    let c = cancellation(&fills[0]);
    let confirmed = cancel(&base, "kis", Some("regular"), Some("NASD"), REGULAR).await.map(|_| ());
    assert!(confirmed.is_err());
    let got = complete_timeout_cancellation(&mut fills, &c, confirmed).unwrap();
    assert_eq!(got, CancelDisposition::Rejected);
    assert_eq!(fills[0].reconciliation_status.as_deref(), Some("submitted"));
    assert_eq!(fills[0].remaining_quantity, Some(10));
    let mut plans = Vec::new();
    finalize_cancelled_replace_plans(&mut fills, &mut plans);
    assert!(plans.is_empty());
    server.abort();

    // HTTP 500 / 비정상 본문 → cancel_unknown, 미해결 유지, 계획 0.
    for (status, reply) in [(500, json!({"error":"boom"})), (200, json!({"ok":true}))] {
        let (base, _calls, server) = mock(status, reply).await;
        let mut fills = vec![fill("submitted")];
        let c = cancellation(&fills[0]);
        let confirmed = cancel(&base, "toss", Some("regular"), Some("NASD"), REGULAR).await.map(|_| ());
        let got = complete_timeout_cancellation(&mut fills, &c, confirmed).unwrap();
        assert_eq!(got, CancelDisposition::Unknown);
        assert_eq!(fills[0].reconciliation_status.as_deref(), Some("cancel_unknown"));
        assert!(!ownership::fill_is_terminal(&fills[0]));
        assert!(ownership::fill_is_active_owned_intent(&fills[0]));
        assert_eq!(fills[0].remaining_quantity, Some(10));
        let mut plans = Vec::new();
        finalize_cancelled_replace_plans(&mut fills, &mut plans);
        assert!(plans.is_empty());
        server.abort();
    }
    let _ = WatchBotMoney::USD;
}

#[test]
fn w2_cancel_states_are_never_terminal_even_with_zero_remaining() {
    for status in ["cancel_pending", "cancel_unknown"] {
        let mut row = fill(status);
        row.remaining_quantity = Some(0);
        assert!(!ownership::fill_is_terminal(&row), "{status}");
    }
}
