//! WTS #127: 실제 `evaluate_job_once` 사이클 — equity_pct 손절의 분모(계좌 총자산)가
//! 미확인·지연일 때 신규 매수 차단, 낡은 값 삭제, 보유 종목 보류 경고, 정상 청산 유지.
//! 게이트웨이는 로컬 mock(실브로커 0건). 주문 POST 는 경로별로 센다.
use super::super::*;
use super::tests::{instant, root};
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

#[derive(Debug)]
struct Outcome {
    job: WatchBotPersistedJob,
    order_posts: usize,
    other_posts: usize,
}

const STALE_AT: &str = "2026-11-12T00:50:00Z";
const SEEDED_EQUITY: f64 = 1_234_567.0;

async fn cycle(equity: Equity, held_first: bool, protective_sell: bool) -> Outcome {
    cycle_with(equity, held_first, protective_sell, |_| ()).await
}

async fn cycle_with_result(equity: Equity, held_first: bool, protective_sell: bool, mutate: impl FnOnce(&mut Value)) -> Result<Outcome, (String, usize)> {
    let _consent = super::super::tests::MockLiveConsent::enable();
    let _account = crate::test_support::EnvGuard::set("KIWOOM_PROD_ACCOUNT", "10000000");
    let at = instant("2026-11-12T01:05:30Z");
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
    let key = root.join("fixture-key");
    std::fs::write(&key, [b'k'; 64]).unwrap();
    let _key = crate::test_support::EnvGuard::set("FILL_STREAM_SECRET_FILE", key);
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
    mutate(&mut value);
    let mut job: WatchBotPersistedJob = serde_json::from_value(value).unwrap();
    ownership::ensure_job_ownership(&mut job, root.to_str().unwrap(), WatchBotMoney::KRW);
    // 이전 사이클이 남긴 총자산 — 이번 사이클에서 지워져야 한다.
    for row in &mut job.stocks {
        row.graph_state.insert("account_equity".into(), json!(SEEDED_EQUITY));
    }
    if protective_sell {
        assert!(matches!(
            approval::gate_candidate(&mut job.approval_candidates, &protect_ledger::protective_signal_key("PROTECTIVE_SELL", false, 0, 2, &job.fills, "005930"), "005930", "SELL", 2),
            approval::ApprovalGate::Awaiting
        ));
        let id = job.approval_candidates[0].id.clone();
        approval::decide_candidate(&mut job.approval_candidates, &id, "approve", Some(2), None).unwrap();
    }
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.kill_switch = false;
    workspace.jobs.push(job);
    super::tests::install_fixture_workspace(&manager, workspace).await;
    let eval_res = super::super::history::TEST_CANDLE_NOW
        .scope(at, manager.evaluate_job_once(state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "eq127"))
        .await;
    let job = manager.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await.jobs[0].clone();
    server.abort();
    let posts = order_posts.load(Ordering::SeqCst);
    match eval_res {
        Ok(()) => Ok(Outcome { job, order_posts: posts, other_posts: other_posts.load(Ordering::SeqCst) }),
        Err(err) => Err((err, posts)),
    }
}

async fn cycle_with(equity: Equity, held_first: bool, protective_sell: bool, mutate: impl FnOnce(&mut Value)) -> Outcome {
    cycle_with_result(equity, held_first, protective_sell, mutate).await.unwrap()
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

/// #138 Slice B: 오타 파라미터(`peroid`)가 있는 기존 작업도 보유 포지션의 보호 청산은 계속한다.
#[tokio::test]
async fn param_typo_job_with_holding_still_sends_protective_sell_and_surfaces_error() {
    let out = cycle_with(Equity::Unknown, true, true, |value| {
        value["config"]["builder_state"]["algorithm"]["graph"]["nodes"].as_array_mut().unwrap().push(
            json!({"id":"ind","kind":"indicator","data":{"indicator_id":"sma","alias":"a","output":"value","params":{"peroid":20}}}));
    }).await;
    assert_eq!(out.order_posts, 1, "보호 매도 1건: {:?} {:?}", out.job.runtime.last_error, out.job.events);
    assert_eq!(out.job.fills.iter().filter(|f| f.side == "SELL" && !f.is_broker_stop_ledger).count(), 1);
    assert!(out.job.fills.iter().all(|f| f.side != "BUY" || f.id == "owned"), "신규 매수 없음");
    assert!(out.job.runtime.last_error.as_deref().is_some_and(|e| e.contains("UNKNOWN_EXECUTION_KEY")), "{:?}", out.job.runtime.last_error);
    assert_eq!(out.job.runtime.buy_halt.as_ref().map(|h| h.reason.as_str()), Some("STRATEGY_PARAM_INVALID_PROTECTION_ONLY"));
}

#[tokio::test]
async fn revalidate_restart_param_typo_keeps_held_job_in_protection_only_and_stops_flat_job() {
    let test_temp = root();
    let state = EngineState { data_root: test_temp.path().to_string_lossy().into_owned(), ..Default::default() };
    let job = |id: &str, qty: u64| -> WatchBotPersistedJob {
        serde_json::from_value(json!({
            "config":{"id":id,"name":id,"strategy_name":id,"strategy_kind":"graph","enabled":true,"dry_run":false,
                "execution_provider":"kiwoom","execution_profile":"prod","market_session":"J","signal_timeframe":"1d",
                "allow_overnight":true,"auto_sell":true,"created_at":id,"stocks":[{"code":"005930"}],
                "builder_state":{"risk":{"stopLoss":{"enabled":true,"percent":5}},
                    "algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                        {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                        {"id":"ind","kind":"indicator","data":{"indicator_id":"sma","alias":"a","output":"value","params":{"peroid":20}}},
                        {"id":"buy","kind":"action","data":{"action":"buy"}}],
                    "edges":[{"source":"trigger","target":"buy"}]}}}},
            "stocks":[{"code":"005930","strategy_qty":qty}]
        })).unwrap()
    };
    let mut jobs = vec![job("held", 10), job("flat", 0)];
    assert!(super::super::fingerprint::revalidate_restart(&state, &mut jobs));
    let held = &jobs[0];
    assert!(held.config.enabled);
    assert_eq!(held.runtime.buy_halt.as_ref().unwrap().reason, "STRATEGY_PARAM_INVALID_PROTECTION_ONLY");
    assert!(held.runtime.last_error.as_deref().unwrap().contains("UNKNOWN_EXECUTION_KEY"));
    let flat = &jobs[1];
    assert!(!flat.config.enabled);
    assert_eq!(flat.runtime.status, "error");
    assert!(flat.runtime.last_error.as_deref().unwrap().contains("UNKNOWN_EXECUTION_KEY"));
}

/// WTS #162: 보유 포지션이 있는 작업의 `position_sizing` 오류(빌더·YAML 모두)는 보호 전용
/// 런타임으로 전환해 신규 매수 0건·보호 청산 계속을 유지하고, 위험 규칙 자체 오류
/// (`RISK_FIELD_INVALID`·`RISK_POLICY_UNRESOLVED`)는 fail-closed 를 유지한다.
#[tokio::test]
async fn issue_162_invalid_position_sizing_keeps_protection_only_and_risk_errors_stay_fail_closed() {
    use sha2::{Digest, Sha256};

    // 1. Builder-state `POSITION_SIZING_INVALID` (negative fixedCash, declaredBasis=atr_risk+fixedCash):
    //    protective SELL fills on held 005930, 0 new BUYs on unheld 000660, error surfaced.
    for (label, bad_ps) in [
        ("builder-neg-fc", json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": -100})),
        ("builder-atr-fc", json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": 2_000_000, "declaredBasis": "atr_risk", "declaredValue": 1})),
    ] {
        let out = cycle_with(Equity::Unknown, true, true, |value| {
            value["config"]["builder_state"]["positionSizing"] = bad_ps;
        }).await;
        assert_eq!(out.order_posts, 1, "{label}: 보호 매도 1건: {:?} {:?}", out.job.runtime.last_error, out.job.events);
        assert_eq!(out.job.fills.iter().filter(|f| f.side == "SELL" && !f.is_broker_stop_ledger).count(), 1, "{label}");
        assert!(out.job.fills.iter().all(|f| f.side != "BUY" || f.id == "owned"), "{label}: 신규 매수 0건");
        assert!(out.job.runtime.last_error.as_deref().is_some_and(|e| e.contains("POSITION_SIZING_INVALID")), "{label}: {:?}", out.job.runtime.last_error);
        assert_eq!(out.job.runtime.buy_halt.as_ref().map(|h| h.reason.as_str()), Some("STRATEGY_PARAM_INVALID_PROTECTION_ONLY"), "{label}");
    }

    // 2. YAML strategy snapshot `POSITION_SIZING_INVALID`:
    //    protective SELL fills on held 005930, 0 new BUYs on unheld 000660, error surfaced.
    for (label, ps_yaml) in [
        ("yaml-neg-fc", "  position_sizing:\n    fixed_cash: -100\n"),
        ("yaml-atr-fc", "  position_sizing:\n    basis: atr_risk\n    value: 1\n    atr_period: 14\n    atr_multiplier: 2\n    fixed_cash: 1000\n"),
    ] {
        let raw = format!(
            "version: \"1.2\"\nmetadata:\n  name: bad-sizing\nstrategy:\n  id: bad-sizing\n{ps_yaml}  entry:\n    logic: AND\n    conditions:\n      - indicator: close\n        operator: greater_than\n        value: 0\nrisk:\n  stop_loss:\n    enabled: true\n    percent: 2\n    basis: equity_pct\n"
        );
        let hash = hex::encode(Sha256::digest(raw.as_bytes()));
        let out = cycle_with(Equity::Unknown, true, true, |value| {
            value["config"]["strategy_kind"] = json!("yaml");
            value["config"]["strategy_id"] = json!("bad-sizing");
            value["config"]["builder_state"] = json!(null);
            value["config"]["strategy_snapshot_yaml"] = json!(raw);
            value["config"]["strategy_snapshot_sha256"] = json!(hash);
        }).await;
        assert_eq!(out.order_posts, 1, "{label}: YAML 보호 매도 1건: {:?} {:?}", out.job.runtime.last_error, out.job.events);
        assert_eq!(out.job.fills.iter().filter(|f| f.side == "SELL" && !f.is_broker_stop_ledger).count(), 1, "{label}");
        assert!(out.job.fills.iter().all(|f| f.side != "BUY" || f.id == "owned"), "{label}: 신규 매수 0건");
        assert!(out.job.runtime.last_error.as_deref().is_some_and(|e| e.contains("POSITION_SIZING_INVALID")), "{label}: {:?}", out.job.runtime.last_error);
        assert_eq!(out.job.runtime.buy_halt.as_ref().map(|h| h.reason.as_str()), Some("STRATEGY_PARAM_INVALID_PROTECTION_ONLY"), "{label}");
    }

    // 3. Safety (b): Risk-rule errors (`RISK_FIELD_INVALID`, `RISK_POLICY_UNRESOLVED`) stay fail-closed
    //    even with an open holding — never enter protection-only, 0 orders posted.
    let (err_risk_field, posts_rf) = cycle_with_result(Equity::Unknown, true, true, |value| {
        value["config"]["builder_state"]["risk"]["stopLoss"] = json!({"enabled": true, "percent": -5});
    }).await.unwrap_err();
    assert!(err_risk_field.contains("RISK_FIELD_INVALID"), "{err_risk_field}");
    assert_eq!(posts_rf, 0, "RISK_FIELD_INVALID must not post any order");

    let (err_risk_policy, posts_rp) = cycle_with_result(Equity::Unknown, true, true, |value| {
        value["config"]["allow_overnight"] = json!(false);
        value["config"]["builder_state"]["risk"]["entryWindow"] = json!({"enabled": true, "allowOvernight": false});
    }).await.unwrap_err();
    assert!(err_risk_policy.contains("RISK_POLICY_UNRESOLVED"), "{err_risk_policy}");
    assert_eq!(posts_rp, 0, "RISK_POLICY_UNRESOLVED must not post any order");

    // 4. `revalidate_restart`: `POSITION_SIZING_INVALID` keeps held job in protection-only and
    //    disables flat job; `RISK_FIELD_INVALID` disables even a held job.
    let test_temp = root();
    let state = EngineState { data_root: test_temp.path().to_string_lossy().into_owned(), ..Default::default() };
    let make_job = |id: &str, qty: u64, bs: Value| -> WatchBotPersistedJob {
        serde_json::from_value(json!({
            "config":{"id":id,"name":id,"strategy_name":id,"strategy_kind":"graph","enabled":true,"dry_run":false,
                "execution_provider":"kiwoom","execution_profile":"prod","market_session":"J","signal_timeframe":"1d",
                "allow_overnight":true,"auto_sell":true,"created_at":id,"stocks":[{"code":"005930"}],"builder_state":bs},
            "stocks":[{"code":"005930","strategy_qty":qty}]
        })).unwrap()
    };
    let graph = json!({"graph":{"entryTrigger":"bar_close","nodes":[
        {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
        {"id":"buy","kind":"action","data":{"action":"buy"}}],
        "edges":[{"source":"trigger","target":"buy"}]}});
    let bad_sizing_bs = json!({"risk":{"stopLoss":{"enabled":true,"percent":5}},
        "positionSizing":{"enabled":true,"basis":"equity_pct","value":10,"fixedCash":-100},"algorithm":graph});
    let bad_risk_bs = json!({"risk":{"stopLoss":{"enabled":true,"percent":-5}},"algorithm":graph});
    let mut jobs = vec![
        make_job("held-sizing", 10, bad_sizing_bs.clone()),
        make_job("flat-sizing", 0, bad_sizing_bs),
        make_job("held-risk", 10, bad_risk_bs),
    ];
    assert!(super::super::fingerprint::revalidate_restart(&state, &mut jobs));
    assert!(jobs[0].config.enabled);
    assert_eq!(jobs[0].runtime.buy_halt.as_ref().unwrap().reason, "STRATEGY_PARAM_INVALID_PROTECTION_ONLY");
    assert!(jobs[0].runtime.last_error.as_deref().unwrap().contains("POSITION_SIZING_INVALID"));
    assert!(!jobs[1].config.enabled);
    assert_eq!(jobs[1].runtime.status, "error");
    assert!(jobs[1].runtime.last_error.as_deref().unwrap().contains("POSITION_SIZING_INVALID"));
    assert!(!jobs[2].config.enabled, "held job with RISK_FIELD_INVALID must fail-closed");
    assert_eq!(jobs[2].runtime.status, "error");
}

/// WTS #162 후속: `position_sizing`과 `risk` 오류가 동시에 있을 때(`position_sizing`이 파서에서 먼저
/// 검출되어 보호 전용 재시도로 진입하는 경우) 실제 위험 오류(`RISK_FIELD_INVALID`·`RISK_POLICY_UNRESOLVED`)가
/// 함께 노출되고, 재시작(`revalidate_restart`)에서도 보호 전용으로 남기지 않고 즉시 정지·노출한다.
#[tokio::test]
async fn issue_162_dual_sizing_or_param_plus_risk_error_surfaces_real_risk_error() {
    use sha2::{Digest, Sha256};

    // 1. YAML with BOTH `POSITION_SIZING_INVALID` (checked at parser_normalization:743) AND
    //    `RISK_FIELD_INVALID: risk.stop_loss.basis` (checked after sizing at :781):
    //    `resolve_job_runtime` returns `POSITION_SIZING_INVALID`, `protection_only_runtime` fails on
    //    `RISK_FIELD_INVALID`, and the cycle surfaces BOTH reasons with 0 orders.
    let raw = "version: \"1.2\"\nmetadata:\n  name: dual-err\nstrategy:\n  id: dual-err\n  position_sizing:\n    fixed_cash: -100\n  entry:\n    logic: AND\n    conditions:\n      - indicator: close\n        operator: greater_than\n        value: 0\nrisk:\n  stop_loss:\n    enabled: true\n    percent: 2\n    basis: moon_phase\n";
    let hash = hex::encode(Sha256::digest(raw.as_bytes()));
    let (err_yaml, posts_yaml) = cycle_with_result(Equity::Unknown, true, true, |value| {
        value["config"]["strategy_kind"] = json!("yaml");
        value["config"]["strategy_id"] = json!("dual-err");
        value["config"]["builder_state"] = json!(null);
        value["config"]["strategy_snapshot_yaml"] = json!(raw);
        value["config"]["strategy_snapshot_sha256"] = json!(hash);
    }).await.unwrap_err();
    assert_eq!(posts_yaml, 0, "dual sizing+risk error must post 0 orders");
    assert!(err_yaml.contains("RISK_FIELD_INVALID"), "must expose real risk error: {err_yaml}");
    assert!(err_yaml.contains("POSITION_SIZING_INVALID"), "must retain initial sizing error: {err_yaml}");

    // 2. Builder with BOTH `POSITION_SIZING_INVALID` AND `RISK_FIELD_INVALID` (`basis: moon_phase`):
    let (err_builder, posts_builder) = cycle_with_result(Equity::Unknown, true, true, |value| {
        value["config"]["builder_state"]["positionSizing"] = json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": -100});
        value["config"]["builder_state"]["risk"]["stopLoss"] = json!({"enabled": true, "percent": 2, "basis": "moon_phase"});
    }).await.unwrap_err();
    assert_eq!(posts_builder, 0);
    assert!(err_builder.contains("RISK_FIELD_INVALID"), "must expose real risk error: {err_builder}");
    assert!(err_builder.contains("POSITION_SIZING_INVALID"), "must retain initial sizing error: {err_builder}");

    // 3. Builder with BOTH `POSITION_SIZING_INVALID` AND `RISK_POLICY_UNRESOLVED` (`allow_overnight: false`
    //    without `force_exit_at_hhmm`, checked inside `effective_policy::resolve_risk` after parsing):
    let (err_policy, posts_policy) = cycle_with_result(Equity::Unknown, true, true, |value| {
        value["config"]["allow_overnight"] = json!(false);
        value["config"]["builder_state"]["positionSizing"] = json!({"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": -100});
        value["config"]["builder_state"]["risk"]["entryWindow"] = json!({"enabled": true, "allowOvernight": false});
    }).await.unwrap_err();
    assert_eq!(posts_policy, 0);
    assert!(err_policy.contains("RISK_POLICY_UNRESOLVED"), "must expose real risk policy error: {err_policy}");
    assert!(err_policy.contains("POSITION_SIZING_INVALID"), "must retain initial sizing error: {err_policy}");

    // 4. `revalidate_restart` on held job with BOTH `POSITION_SIZING_INVALID` + `RISK_FIELD_INVALID` (YAML):
    //    fails closed immediately (enabled=false, status=error) and surfaces `RISK_FIELD_INVALID`.
    let test_temp = root();
    let state = EngineState { data_root: test_temp.path().to_string_lossy().into_owned(), ..Default::default() };
    let mut jobs = vec![serde_json::from_value::<WatchBotPersistedJob>(json!({
        "config":{"id":"dual-held","name":"dual-held","strategy_id":"dual-err","strategy_name":"dual-err",
            "strategy_kind":"yaml","strategy_snapshot_yaml":raw,"strategy_snapshot_sha256":hash,
            "enabled":true,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
            "market_session":"J","signal_timeframe":"1d","allow_overnight":true,"auto_sell":true,
            "created_at":"dual-held","stocks":[{"code":"005930"}]},
        "stocks":[{"code":"005930","strategy_qty":10}]
    })).unwrap()];
    assert!(super::super::fingerprint::revalidate_restart(&state, &mut jobs));
    assert!(!jobs[0].config.enabled, "dual sizing+risk held job must not stay in protection-only");
    assert_eq!(jobs[0].runtime.status, "error");
    let restart_err = jobs[0].runtime.last_error.as_deref().unwrap_or("");
    assert!(restart_err.contains("RISK_FIELD_INVALID"), "restart must expose real risk error: {restart_err}");
    assert!(restart_err.contains("POSITION_SIZING_INVALID"), "restart must retain sizing error: {restart_err}");
}

// ---------------------------------------------------------------------------
// WTS #145: 미국 실계좌 — 게이트웨이 `inquire-balance` output2 의 총자산·관측 시각이
// 같은 `evaluate_job_once` 사이클을 지나 equity_pct 손절·신규 매수 차단에 반영된다.
// 게이트웨이·LS 시세는 로컬 mock(실브로커 0건).
// ---------------------------------------------------------------------------

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum UsEquity {
    /// output2 확정, cached_at 이 방금.
    Fresh,
    /// output2 확정이지만 cached_at 이 120초보다 오래됐다.
    Stale,
    /// output2 가 partial / total_eval 없음.
    Unknown,
}

const US_NOW: &str = "2026-11-11T19:00:00Z"; // 수 14:00 ET, 정규장(화요일 일봉은 수 09:30 ET 이후 확정)
const US_STALE_AT: &str = "2026-11-11T18:50:00Z";

async fn us_cycle(equity: UsEquity) -> Outcome {
    let _consent = super::super::tests::MockLiveConsent::enable();
    let _account = crate::test_support::EnvGuard::set("KIWOOM_PROD_ACCOUNT", "10000000");
    let at = instant(US_NOW);
    let test_temp = root();
    let root = test_temp.path().to_path_buf();
    let key = root.join("fixture-key");
    std::fs::write(&key, [b'k'; 64]).unwrap();
    let _key = crate::test_support::EnvGuard::set("FILL_STREAM_SECRET_FILE", key);
    // 일봉 캐시: 월·화 확정 봉(종가 100). 수요일 진행 봉은 after_settlement 기준으로 쓰이지 않는다.
    let (mon, tue) = (instant("2026-11-09T00:00:00Z").timestamp(), instant("2026-11-10T00:00:00Z").timestamp());
    // 일봉 신호용 미국 달력: 최근 한 달 평일 전부(주말은 장이 없는 날이라 제외).
    {
        use chrono::Datelike;
        let mut entries = Vec::new();
        let mut date = chrono::NaiveDate::from_ymd_opt(2026, 10, 12).unwrap();
        while date <= chrono::NaiveDate::from_ymd_opt(2026, 11, 12).unwrap() {
            if date.weekday().number_from_monday() <= 5 {
                entries.push(crate::candle_expectations::tests::ordinary("us", "regular", date));
            }
            date = date.succ_opt().unwrap();
        }
        crate::wts_calendar::write_fixture(&root, entries);
    }
    // 종목 마스터에 두 번째 미보유 종목(MSFT)을 추가한다(거래소 확인용).
    let master = crate::us_master::catalog_path(root.to_str().unwrap());
    let mut catalog: Value = serde_json::from_slice(&std::fs::read(&master).unwrap()).unwrap();
    let mut msft = catalog["symbols"][0].clone();
    msft["symbol"] = json!("MSFT");
    msft["raw_symbol"] = json!("MSFT");
    catalog["symbols"].as_array_mut().unwrap().push(msft);
    std::fs::write(&master, serde_json::to_vec(&catalog).unwrap()).unwrap();
    std::fs::create_dir_all(root.join("history-cache")).unwrap();
    for symbol in ["AAPL", "MSFT"] {
        let cache_key = super::super::history::coordinate(root.to_str().unwrap(), symbol, "self", "1d", "regular").unwrap();
        let id = crate::calendar_contract::hash(&serde_json::to_vec(&cache_key).unwrap());
        std::fs::write(root.join("history-cache").join(format!("{id}.json")), serde_json::to_vec(&json!({
            "key": cache_key,
            "bars": [
                {"ts": mon, "open": 100.0, "high": 101.0, "low": 99.0, "close": 100.0, "volume": 10.0},
                {"ts": tue, "open": 90.0, "high": 91.0, "low": 84.0, "close": 85.0, "volume": 10.0}],
            "covered_from": at.date_naive().checked_sub_days(chrono::Days::new(400)),
            "first_supplied_ts": mon, "krx_finality_version": 0,
            "received_at": {mon.to_string(): "2026-11-10T15:00:00Z", tue.to_string(): "2026-11-11T15:00:00Z"}
        })).unwrap()).unwrap();
    }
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
                let cached_at = match equity {
                    UsEquity::Stale => US_STALE_AT.to_string(),
                    // 신선도 판정은 실제 현재 시각 기준이다(`Utc::now()`).
                    _ => (Utc::now() - chrono::Duration::seconds(10)).to_rfc3339(),
                };
                let value = if request.method() == Method::POST {
                    match request.uri().path() {
                        "/internal/watch-bot/order" => {
                            order_posts.fetch_add(1, Ordering::SeqCst);
                            json!({"kiwoom":{"_order_response":order_ack}})
                        }
                        "/v2/execute" => json!({
                            "status": 200, "headers": {"tr_cont": "N"}, "attempts": 1,
                            "result": "success", "outcome_unknown": false,
                            "payload": {"rsp_cd": "00000",
                                "g3204OutBlock": {"cts_date": "", "s_time": "093000", "e_time": "160000", "timediff": "-14"},
                                "g3204OutBlock1": [
                                    {"date": "20261109", "open": 100, "high": 101, "low": 99, "close": 100, "volume": 10},
                                    {"date": "20261110", "open": 90, "high": 91, "low": 84, "close": 85, "volume": 10}]}
                        }),
                        _ => {
                            other_posts.fetch_add(1, Ordering::SeqCst);
                            json!({})
                        }
                    }
                } else {
                    match request.uri().path() {
                        "/api/markets/realtime/prices" => json!({"quotes":[
                            {"code":"AAPL","price":85.0,"recv_ts":Utc::now().timestamp_millis()},
                            {"code":"MSFT","price":85.0,"recv_ts":Utc::now().timestamp_millis()}]}),
                        // 보유 AAPL 2주(매입 100), 현금 800 → 총자산 1,000 달러(평가 170 시 970).
                        "/api/overseas-stock/account/inquire-balance" => {
                            let mut body = json!({"rt_cd":"0","output1":[
                                {"ovrs_pdno":"AAPL","ovrs_cblc_qty":"2","ord_psbl_qty":"2",
                                 "pchs_avg_pric":"100","now_pric2":"85","ovrs_stck_evlu_amt":"170"}]});
                            body["output2"] = match equity {
                                UsEquity::Unknown => json!({"tot_evlu_amt":null,"cash_amount":null,"total_eval":null,
                                    "valuation_status":"partial","cash_state":"unavailable","cached_at":cached_at}),
                                _ => json!({"tot_evlu_amt":170.0,"cash_amount":830.0,"total_eval":1000.0,
                                    "valuation_status":"complete","cash_state":"actual","cash_basis":"fixture","cached_at":cached_at}),
                            };
                            body
                        }
                        "/api/overseas-stock/account/inquire-nccs" | "/api/overseas-stock/account/inquire-ccnl" =>
                            json!({"rt_cd":"0","output":[]}),
                        "/api/overseas-stock/account/inquire-psamount" =>
                            json!({"rt_cd":"0","output":{"ovrs_ord_psbl_amt":"830"}}),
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
    let mut state = crate::series_fetch::tests::n7f_test_state(&root, &base);
    state.ls_auth = Some(crate::ls_rest::LsAuth::test_fixture_at(&base));
    let state = Arc::new(state);
    let manager = &state.watch_bot;
    let value = json!({
        "config":{"id":"equs145","name":"fixture","strategy_name":"fixture","strategy_kind":"graph",
            "enabled":true,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
            "market_session":"regular","signal_timeframe":"1d","allow_overnight":true,"approval_policy_version":1,
            "auto_sell":true,"stocks":[{"code":"AAPL","exchange":"NAS"},{"code":"MSFT","exchange":"NAS"}],
            "builder_state":{
                "risk":{"stopLoss":{"enabled":true,"percent":2,"basis":"equity_pct"}},
                "algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                    {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                    {"id":"flat","kind":"condition","data":{"mode":"expression","expression":"state.position_qty == 0"}},
                    {"id":"buy","kind":"action","data":{"action":"buy"}},
                    {"id":"risk","kind":"risk","data":{"rule":"stop_loss"}},
                    {"id":"sell","kind":"action","data":{"action":"sell"}}],
                "edges":[{"source":"trigger","target":"flat"},{"source":"flat","target":"buy","branch":"true"},{"source":"trigger","target":"risk"},
                    {"source":"risk","target":"sell","branch":"true"}]}}}},
        "stocks":[{"code":"AAPL"},{"code":"MSFT"}],
        "currency":"USD","money_scale":10000,
        "fills":[{"id":"owned","timestamp":now_rfc3339(),"stock_code":"AAPL","side":"BUY","provider":"kiwoom",
            "profile":"prod","account":"10000000","client_intent_id":"owned","order_id":"1111111","submitted_quantity":2,
            "quantity":2,"price":1000000,"gross_amount":2000000,"net_amount":2000000,"remaining_quantity":0,"reconciliation_status":"filled"}]
    });
    let mut job: WatchBotPersistedJob = serde_json::from_value(value).unwrap();
    ownership::ensure_job_ownership(&mut job, root.to_str().unwrap(), WatchBotMoney::USD);
    for row in &mut job.stocks {
        row.graph_state.insert("account_equity".into(), json!(SEEDED_EQUITY));
    }
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.kill_switch = false;
    workspace.jobs.push(job);
    super::tests::install_fixture_workspace(&manager, workspace).await;
    super::super::history::TEST_CANDLE_NOW
        .scope(at, manager.evaluate_job_once(state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "equs145"))
        .await
        .unwrap();
    let job = manager.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await.jobs[0].clone();
    server.abort();
    Outcome { job, order_posts: order_posts.load(Ordering::SeqCst), other_posts: other_posts.load(Ordering::SeqCst) }
}

#[tokio::test]
async fn us_fresh_confirmed_equity_lets_the_equity_pct_stop_fire_and_buys_proceed() {
    let out = us_cycle(UsEquity::Fresh).await;
    let (held, unheld) = (row(&out.job, "AAPL"), row(&out.job, "MSFT"));
    // 확정·신선: 총자산 1,000 달러가 주입되고(표시 단위), 손절 보류 경고는 없다.
    assert_eq!(held.graph_state["account_equity"], json!(1000.0), "{:?}", out.job.events);
    assert!(!held.last_signal_reason.as_deref().unwrap_or_default().contains("equity_pct 손절 보류"), "{:?}", held.last_signal_reason);
    assert!(out.job.events.iter().all(|e| !(e.kind == "risk" && e.level == "critical")), "{:?}", out.job.events);
    // 총자산 1,000 의 2% = 20 달러, 보유 손실(85 vs 100, 2주) = 30 달러 → 손절 매도가 나간다.
    assert_eq!(held.last_signal_action.as_deref(), Some("SELL"), "{:?} {:?}", held.last_signal_reason, out.job.events);
    // 계좌 현황: 게이트웨이가 확정한 총자산이 그대로 보인다.
    let usd_1000 = WatchBotMoney::USD.to_ledger(1000.0);
    assert_eq!(out.job.account.total_eval, Some(usd_1000), "{:?}", out.job.account);
    assert_eq!(out.job.account.total_equity, Some(usd_1000), "{:?}", out.job.account);
    assert_eq!(out.job.account.note.as_deref(), Some("실제 계좌 기준"), "{:?}", out.job.account);
    // (실제 주문 전송은 이 고정 자료의 일봉 수신 시각이 주문 봉 확인 보호에 걸려 나가지 않는다 —
    //  전송 경로는 위 KR 시험이 지킨다. 여기서는 총자산이 판정에 반영되는지만 본다.)
    // 미보유 종목 매수는 총자산 사유로 막히지 않는다.
    assert_ne!(unheld.last_order_status.as_deref(), Some("limit_blocked"), "{:?}", out.job.events);
    assert_ne!(unheld.last_order_status.as_deref(), Some("overseas_equity_unconfirmed"), "{:?}", out.job.events);
    assert!(!unheld.last_order_message.as_deref().unwrap_or_default().contains("계좌 총자산"), "{:?}", unheld.last_order_message);
}

#[tokio::test]
async fn us_stale_or_unconfirmed_equity_blocks_buy_warns_held_stop_and_keeps_observed_time() {
    for equity in [UsEquity::Stale, UsEquity::Unknown] {
        let out = us_cycle(equity).await;
        let (held, unheld) = (row(&out.job, "AAPL"), row(&out.job, "MSFT"));
        let reason = if equity == UsEquity::Stale { "계좌 총자산 갱신 지연" } else { "계좌 총자산 미확인" };
        // 미국 계좌 평가 기준이 미확인이면 전용 상태(overseas_equity_unconfirmed), 낡음이면 limit_blocked.
        let blocked = if equity == UsEquity::Unknown { "overseas_equity_unconfirmed" } else { "limit_blocked" };
        assert_eq!(unheld.last_order_status.as_deref(), Some(blocked), "{equity:?}: {:?}", out.job.events);
        assert!(unheld.last_order_message.as_deref().unwrap_or_default().contains(reason), "{equity:?}: {:?}", unheld.last_order_message);
        for r in [held, unheld] {
            assert_eq!(r.graph_state["account_equity"], Value::Null, "{equity:?}: {}", r.code);
        }
        assert!(held.last_signal_reason.as_deref().unwrap_or_default().contains("equity_pct 손절 보류"), "{equity:?}: {:?}", held.last_signal_reason);
        let criticals = out.job.events.iter().filter(|e| e.kind == "risk" && e.level == "critical").count();
        assert_eq!(criticals, 1, "{equity:?}: {:?}", out.job.events);
        assert_eq!(out.order_posts, 0, "{equity:?}: 손절이 보류되면 주문은 나가지 않는다");
        if equity == UsEquity::Stale {
            let shown: chrono::DateTime<Utc> = out.job.account.updated_at.as_deref().unwrap().parse().unwrap();
            assert_eq!(shown, instant(US_STALE_AT), "낡은 관측 시각을 지금으로 덮지 않는다");
        }
    }
}

/// R5a: YAML-only `daily_loss_limit_pct` / `min_cash_reserve_pct` on a live job whose account
/// equity is unconfirmed — new BUYs are blocked fail-closed, the protective SELL still goes out.
#[tokio::test]
async fn yaml_only_portfolio_limits_block_buy_but_not_sell_when_live_equity_is_unconfirmed() {
    // The daily-loss variant must trip the YAML-only portfolio gate (critical `risk_trip` event);
    // the reserve-only variant is blocked fail-closed as well (never a BUY on unknown equity).
    for (risk, trip_event) in [
        (json!({"dailyLossLimitPct": 2}), true),
        (json!({"minCashReservePct": 10}), false),
    ] {
        let out = cycle_with(Equity::Unknown, true, true, |value| {
            value["config"]["builder_state"]["risk"] = risk.clone();
            // Purchase basis keeps the sizing snapshot alive while the evaluation total is unknown.
            value["config"]["position_limit_basis"] = json!("purchase");
            let graph = &mut value["config"]["builder_state"]["algorithm"]["graph"];
            graph["nodes"] = json!([
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}}]);
            graph["edges"] = json!([{"source":"trigger","target":"buy"}]);
        }).await;
        let unheld = row(&out.job, "000660");
        assert_eq!(unheld.last_order_status.as_deref(), Some("limit_blocked"), "{risk}: {:?}", out.job.events);
        let tripped = out.job.events.iter().any(|e| e.kind == "risk" && e.level == "critical"
            && e.message.contains("포트폴리오 위험 한도를 판정할 수 없습니다"));
        assert_eq!(tripped, trip_event, "{risk}: {:?}", out.job.events);
        assert_eq!(out.order_posts, 1, "{risk}: only the protective SELL is sent: {:?}", out.job.events);
        assert_eq!(out.job.fills.iter().filter(|f| f.side == "SELL" && !f.is_broker_stop_ledger).count(), 1, "{risk}");
        assert!(out.job.fills.iter().all(|f| f.side != "BUY" || f.id == "owned"), "{risk}: no new BUY");
    }
}
