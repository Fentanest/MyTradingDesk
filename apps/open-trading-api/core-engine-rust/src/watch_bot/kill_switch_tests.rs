//! WTS #140 R1 / D538: 킬스위치는 신규 매수뿐 아니라 보유 종목의 보호 청산(손절 매도)까지
//! 모든 주문 실행을 전면 중지한다. 모의 주문(dry_run)·고정 시세 서버만 쓰며 실주문은 없다.
use std::sync::Arc;

use chrono::Utc;

use super::workspace::{empty_workspace, workspace_key};
use super::*;

const STOP_MESSAGE: &str = "전체 주문 중지 · 신호만 확인";

/// 모의(dry_run) 보유 2주(평단 100) · 현재가 90 · 보호 손절가 95 → 보호 손절 매도가 나오는 고정 픽스처.
/// 전역 환경변수·실주문 경로를 쓰지 않는다.
async fn protective_stop_cycle(kill_switch: bool) -> WatchBotPersistedJob {
    use axum::{Json, Router};
    use serde_json::json;
    let test_temp = crate::test_temp::TestTempDir::new("wts140-kill-switch");
    let root = test_temp.path().to_path_buf();
    let app = Router::new().fallback(move |request: axum::extract::Request| async move {
        // 모의 작업은 증권사 주문 경로를 쓰지 않는다. 주문 요청이 오면 시험을 실패시킨다.
        assert_eq!(request.method(), axum::http::Method::GET, "no order calls");
        let value = match request.uri().path() {
            "/api/markets/realtime/prices" => json!({"quotes":[{"code":"005930","price":90.0,"recv_ts":Utc::now().timestamp_millis()}]}),
            "/api/domestic-stock/account/holdings" => json!({"data":[{"stock_code":"005930","quantity":2,"avg_price":100,"current_price":90,"eval_amount":180}]}),
            "/api/domestic-stock/account/balance" => json!({"data":{"deposit":1000,"settlement_deposit":1000,"total_eval":1180,"purchase_amount":200,"eval_amount":180}}),
            "/api/domestic-stock/order/pending" => json!({"data":{"orders":[]}}),
            "/api/domestic-stock/order/history" => json!({"data":{"orders":[]}}),
            _ => json!({}),
        };
        Json(value)
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let manager = &state.watch_bot;
    let now = now_rfc3339();
    let job: WatchBotPersistedJob = serde_json::from_value(json!({
        "config":{"id":"ks","name":"fixture","strategy_name":"fixture","strategy_kind":"graph",
            "enabled":true,"dry_run":true,"execution_provider":"kiwoom","execution_profile":"prod",
            "market_session":"J","signal_timeframe":"1d","allow_overnight":true,
            "protective_stop_price":95.0,"auto_sell":true,"stocks":[{"code":"005930"}],
            "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}}],
                "edges":[{"source":"trigger","target":"buy"}]}}}},
        "stocks":[{"code":"005930","holding_qty":2,"strategy_qty":2,"strategy_avg_entry_price":100.0,"strategy_cost_amount":200}],
        "fills":[{"id":"owned","dry_run":true,"timestamp":now,"stock_code":"005930","side":"BUY","provider":"kiwoom",
            "profile":"prod","client_intent_id":"owned","order_id":"1001","submitted_quantity":2,
            "quantity":2,"price":100,"gross_amount":200,"net_amount":200,
            "remaining_quantity":0,"reconciliation_status":"filled"}]
    })).unwrap();
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
    workspace.kill_switch = kill_switch;
    workspace.jobs.push(job);
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
        workspace,
    );
    tokio::time::timeout(std::time::Duration::from_secs(5), manager.evaluate_job_once(
        state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, "ks",
    )).await.expect("cycle must finish").unwrap();
    let job = manager
        .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
        .await
        .jobs
        .remove(0);
    server.abort();
    job
}

#[tokio::test]
async fn kill_switch_blocks_protective_stop_sell_not_only_buys() {
    let job = protective_stop_cycle(true).await;
    assert!(job.events.iter().any(|e| e.message == STOP_MESSAGE), "{:?}", job.events);
    assert_eq!(job.stocks[0].holding_qty, Some(2), "보유 2주가 그대로 남아야 한다");
    assert_eq!(job.stocks[0].strategy_qty, Some(2));
    assert_eq!(job.runtime.total_orders + job.runtime.total_dry_runs, 0, "보호 청산 주문(모의 포함)이 없어야 한다");
    assert!(!job.events.iter().any(|e| e.kind == "order"), "{:?}", job.events);
}

#[tokio::test]
async fn kill_switch_off_control_lets_protective_stop_sell_through() {
    let job = protective_stop_cycle(false).await;
    assert!(!job.events.iter().any(|e| e.message == STOP_MESSAGE), "{:?}", job.events);
    assert!(
        job.events.iter().any(|e| e.message.starts_with("가상 체결 PROTECTIVE_SELL 2주")),
        "킬스위치가 꺼지면 보호 손절 매도가 체결까지 진행되어야 한다: {:?}",
        job.events
    );
    assert_eq!(job.stocks[0].holding_qty, Some(0));
}
