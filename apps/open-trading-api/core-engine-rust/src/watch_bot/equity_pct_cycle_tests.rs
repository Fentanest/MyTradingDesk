//! WTS #127: 실제 `evaluate_job_once` 사이클 — equity_pct 손절의 분모(계좌 총자산)가
//! 미확인·지연일 때 신규 매수 차단, 낡은 값 삭제, 보유 종목 보류 경고, 정상 청산 유지.
//! 게이트웨이는 로컬 mock(실브로커 0건). 주문 POST 는 경로별로 센다.
use super::super::*;
use super::tests::{instant, root, RestoreEnvironment};
use axum::{http::Method, Json, Router};
use serde_json::{json, Value};
use std::sync::{
    atomic::{AtomicUsize, Ordering},
    Arc,
};

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Equity {
    /// 잔고 응답에 total_eval 이 없다(미확인).
    Unknown,
    /// 잔고는 있으나 게이트웨이 관측 시각이 120초보다 오래됐다.
    Stale,
}

struct Outcome {
    job: WatchBotPersistedJob,
    order_posts: usize,
    other_posts: usize,
}

const STALE_AT: &str = "2026-11-12T00:50:00Z";
const SEEDED_EQUITY: f64 = 1_234_567.0;

async fn cycle(equity: Equity, held_first: bool, protective_sell: bool) -> Outcome {
    let _consent = super::super::tests::MockLiveConsent::enable();
    let _account = RestoreEnvironment::set("KIWOOM_PROD_ACCOUNT", "10000000");
    let at = instant("2026-11-12T01:05:30Z");
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
    let key = root.join("fixture-key");
    std::fs::write(&key, [b'k'; 64]).unwrap();
    let _key = RestoreEnvironment::set("FILL_STREAM_SECRET_FILE", key);
    let order_ack = crate::order_response::classify(
        "kiwoom", "", "kt10001", 200, br#"{"return_code":0,"ord_no":"7654321"}"#, true,
    );
    let order_posts = Arc::new(AtomicUsize::new(0));
    let other_posts = Arc::new(AtomicUsize::new(0));
    let app = Router::new().fallback({
        let (order_posts, other_posts) = (order_posts.clone(), other_posts.clone());
        move |request: axum::extract::Request| {
            let (order_posts, other_posts) = (order_posts.clone(), other_posts.clone());
            let order_ack = order_ack.clone();
            async move {
                let value = if request.method() == Method::POST {
                    match request.uri().path() {
                        "/internal/watch-bot/order" => {
                            order_posts.fetch_add(1, Ordering::SeqCst);
                            json!({"kiwoom":{"_order_response":order_ack}})
                        }
                        _ => {
                            other_posts.fetch_add(1, Ordering::SeqCst);
                            json!({})
                        }
                    }
                } else {
                    match request.uri().path() {
                        "/api/markets/realtime/prices" => json!({"quotes":[
                            {"code":"005930","price":90.0,"recv_ts":Utc::now().timestamp_millis()},
                            {"code":"000660","price":90.0,"recv_ts":Utc::now().timestamp_millis()}]}),
                        "/api/domestic-stock/account/holdings" => json!({"data":[
                            {"stock_code":"005930","quantity":2,"avg_price":100,"current_price":90,"eval_amount":180}]}),
                        "/api/domestic-stock/account/balance" => match equity {
                            Equity::Unknown => json!({"data":{"deposit":1000,"settlement_deposit":1000,"purchase_amount":200,"eval_amount":180}}),
                            Equity::Stale => json!({"data":{"deposit":1000,"settlement_deposit":1000,"total_eval":1180,
                                "purchase_amount":200,"eval_amount":180,"updated_at":STALE_AT}}),
                        },
                        "/api/domestic-stock/order/pending" | "/api/domestic-stock/order/history" => json!({"data":{"orders":[]}}),
                        "/internal/candle-ingestion/history-cache/005930" | "/internal/candle-ingestion/history-cache/000660" => {
                            let query = reqwest::Url::parse(&format!("http://fixture{}", request.uri())).unwrap();
                            let from = query.query_pairs().find(|(k, _)| k == "from").unwrap().1.into_owned();
                            let to = query.query_pairs().find(|(k, _)| k == "to").unwrap().1.into_owned();
                            let latest = to.as_str().min("20261111").to_string();
                            let row = |date: &str| json!({
                                "stck_bsop_date":date, "stck_oprc":"100", "stck_hgpr":"101",
                                "stck_lwpr":"99", "stck_clpr":"100", "acml_vol":"10"
                            });
                            json!({"rt_cd":"0","output2": if latest.as_str() >= from.as_str() {
                                vec![row(&latest), row(&from)]
                            } else { vec![] }})
                        }
                        _ => json!({}),
                    }
                };
                Json(value)
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
    let manager = &state.watch_bot;
    let mut value = json!({
        "config":{"id":"eq127","name":"fixture","strategy_name":"fixture","strategy_kind":"graph",
            "enabled":true,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
            "market_session":"J","signal_timeframe":"1d","allow_overnight":true,"approval_policy_version":1,
            "auto_sell":true,"stocks":[{"code":"005930"},{"code":"000660"}],
            "builder_state":{
                "risk":{"stopLoss":{"enabled":true,"percent":2,"basis":"equity_pct"}},
                "algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                    {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                    {"id":"buy","kind":"action","data":{"action":"buy"}},
                    {"id":"risk","kind":"risk","data":{"rule":"stop_loss"}},
                    {"id":"sell","kind":"action","data":{"action":"sell"}}],
                "edges":[{"source":"trigger","target":"buy"},{"source":"trigger","target":"risk"},
                    {"source":"risk","target":"sell","branch":"true"}]}}}},
        "stocks":[{"code":"005930"},{"code":"000660"}],
        "fills":[{"id":"owned","timestamp":now_rfc3339(),"stock_code":"005930","side":"BUY","provider":"kiwoom",
            "profile":"prod","account":"10000000","client_intent_id":"owned","order_id":"1111111","submitted_quantity":2,
            "quantity":2,"price":100,"gross_amount":200,"net_amount":200,"remaining_quantity":0,"reconciliation_status":"filled"}]
    });
    if protective_sell {
        value["config"]["protective_stop_price"] = json!(95.0);
    }
    if held_first {
        // 보유 종목(005930)이 먼저, 미보유(000660)가 나중.
    } else {
        value["config"]["stocks"].as_array_mut().unwrap().reverse();
        value["stocks"].as_array_mut().unwrap().reverse();
    }
    let mut job: WatchBotPersistedJob = serde_json::from_value(value).unwrap();
    ownership::ensure_job_ownership(&mut job, root.to_str().unwrap(), WatchBotMoney::KRW);
    // 이전 사이클이 남긴 총자산 — 이번 사이클에서 지워져야 한다.
    for row in &mut job.stocks {
        row.graph_state.insert("account_equity".into(), json!(SEEDED_EQUITY));
    }
    if protective_sell {
        assert!(matches!(
            approval::gate_candidate(&mut job.approval_candidates, "HOLD:0", "005930", "SELL", 2),
            approval::ApprovalGate::Awaiting
        ));
        let id = job.approval_candidates[0].id.clone();
        approval::decide_candidate(&mut job.approval_candidates, &id, "approve", Some(2), None).unwrap();
    }
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.kill_switch = false;
    workspace.jobs.push(job);
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER), workspace,
    );
    super::super::history::TEST_CANDLE_NOW
        .scope(at, manager.evaluate_job_once(state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "eq127"))
        .await
        .unwrap();
    let job = manager.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await.jobs.remove(0);
    server.abort();
    Outcome { job, order_posts: order_posts.load(Ordering::SeqCst), other_posts: other_posts.load(Ordering::SeqCst) }
}

fn row<'a>(job: &'a WatchBotPersistedJob, code: &str) -> &'a WatchBotStockRuntime {
    job.stocks.iter().find(|r| r.code == code).unwrap()
}

async fn assert_gate(equity: Equity, held_first: bool) {
    let label = format!("{equity:?} held_first={held_first}");
    let out = cycle(equity, held_first, false).await;
    let (job, unheld, held) = (&out.job, row(&out.job, "000660"), row(&out.job, "005930"));
    let (buy_reason, _) = match equity {
        Equity::Unknown => ("계좌 총자산 미확인", ()),
        Equity::Stale => ("계좌 총자산 갱신 지연", ()),
    };
    // 1) 미보유 종목 매수는 명시 사유로 차단되고 주문은 한 건도 나가지 않는다.
    assert_eq!(unheld.last_order_status.as_deref(), Some("limit_blocked"), "{label}: {:?}", job.events);
    assert!(unheld.last_order_message.as_deref().unwrap_or_default().contains(buy_reason), "{label}: {:?}", unheld.last_order_message);
    assert_eq!((out.order_posts, out.other_posts), (0, 0), "{label}");
    // 2) 이전 사이클의 총자산이 지워진다(두 종목 모두).
    for r in [unheld, held] {
        assert_eq!(r.graph_state["account_equity"], Value::Null, "{label}: {}", r.code);
    }
    // 3) 보유 종목: 조용한 "신호 없음" 이 아니라 손절 보류가 드러난다.
    assert!(held.last_signal_reason.as_deref().unwrap_or_default().contains("equity_pct 손절 보류"), "{label}: {:?}", held.last_signal_reason);
    let criticals = job.events.iter().filter(|e| e.kind == "risk" && e.level == "critical").collect::<Vec<_>>();
    assert_eq!(criticals.len(), 1, "{label}: {criticals:?}");
    assert_eq!(criticals[0].stock_code.as_deref(), Some("005930"), "{label}");
    // 계좌 현황 note 는 보유 경고가 우선이다(매수 차단 사유로 덮이지 않는다).
    assert!(job.account.note.as_deref().unwrap_or_default().contains("손절 판정이 보류"), "{label}: {:?}", job.account.note);
    // 4) 계좌 갱신 시각은 실제 관측 시각을 따른다("방금" 으로 덮지 않는다).
    if equity == Equity::Stale {
        let shown: chrono::DateTime<Utc> = job.account.updated_at.as_deref().unwrap().parse().unwrap();
        assert_eq!(shown, instant(STALE_AT), "{label}");
    }
}

#[tokio::test]
async fn unknown_account_equity_blocks_buy_clears_stale_value_and_warns_on_held_stop_either_order() {
    assert_gate(Equity::Unknown, true).await;
    assert_gate(Equity::Unknown, false).await;
}

#[tokio::test]
async fn stale_account_equity_blocks_buy_clears_stale_value_and_warns_on_held_stop_either_order() {
    assert_gate(Equity::Stale, true).await;
    assert_gate(Equity::Stale, false).await;
}

#[tokio::test]
async fn protective_sell_still_goes_out_when_account_equity_is_unconfirmed() {
    for equity in [Equity::Unknown, Equity::Stale] {
        let out = cycle(equity, true, true).await;
        assert_eq!(out.order_posts, 1, "{equity:?}: 보호 손절가 매도는 막히지 않는다: {:?}", out.job.events);
        assert_eq!(
            out.job.fills.iter().filter(|f| f.side == "SELL" && !f.is_broker_stop_ledger).count(), 1, "{equity:?}"
        );
        let unheld = row(&out.job, "000660");
        assert_eq!(unheld.last_order_status.as_deref(), Some("limit_blocked"), "{equity:?}");
    }
}
