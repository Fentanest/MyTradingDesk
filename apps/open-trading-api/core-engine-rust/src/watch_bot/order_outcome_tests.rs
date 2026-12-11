use super::super::{model::WatchBotBuySlotState, reconcile, WatchBotFill};
use super::*;
use serde_json::json;

fn root() -> crate::test_temp::TestTempDir {
    crate::test_temp::TestTempDir::new("wts-c1-caller")
}
fn intent() -> WatchBotFill {
    let row = super::super::WatchBotStockRuntime {
        code: "005930".into(),
        ..Default::default()
    };
    let mut fill = reconcile::new_live_order_intent(
        &row,
        crate::kis_rest::Side::Buy,
        5,
        100.0,
        super::super::WatchBotMoney::KRW,
        "kiwoom",
        "prod",
        "fixture",
        "BUY:fixture",
        "limit",
        Some("KRX"),
        None,
        0,
        None,
        Default::default(),
    ).unwrap()
    .fill;
    super::super::protect_ledger::reserve(&mut fill, super::super::WatchBotMoney::KRW);
    fill
}
fn assert_unknown_preserves_reservation(error: &str) {
    let mut fills = vec![intent()];
    let id = fills[0].client_intent_id.clone().unwrap();
    reconcile::mark_live_order_intent_unknown(&mut fills, &id, error).unwrap();
    assert_eq!(
        fills[0].reconciliation_status.as_deref(),
        Some("submission_unknown")
    );
    assert_eq!(fills[0].remaining_quantity, Some(5));
    assert_eq!(
        fills[0].buy_slot.as_ref().unwrap().state,
        WatchBotBuySlotState::Reserved
    );
    assert!(reconcile::has_unresolved_live_order_intent(&fills));
}
fn projected(provider: &str, tr: &str, raw: &str) -> Value {
    let d = order_response::classify(provider, "", tr, 200, raw.as_bytes(), true);
    json!({provider:{"_order_response":d}})
}

#[tokio::test]
async fn http_failures_without_proof_preserve_the_pending_intent() {
    use axum::{http::StatusCode, routing::post, Json, Router};
    let _consent = super::super::tests::MockLiveConsent::enable();
    let test_temp = root();
    let evidence = test_temp.path().join("evidence");
    let _gateway_input = super::super::gateway::GatewayInputFixture::for_root(&evidence);
    let at = super::super::gateway::GatewayInputFixture::at();
    for (status, payload) in [
        (422, json!({"sent":null})),
        (401, json!({"message":"denied"})),
        (200, json!({"status":"blocked"})),
    ] {
        let app = Router::new().route(
            "/internal/watch-bot/order",
            post(move || {
                let payload = payload.clone();
                async move { (StatusCode::from_u16(status).unwrap(), Json(payload)) }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let id = reconcile::new_attempt_id().unwrap();
        let error = super::super::history::TEST_CANDLE_NOW.scope(at, super::super::gateway::submit_gateway_live_order(
            evidence.to_str().unwrap(),
            &reqwest::Client::builder().no_proxy().build().unwrap(),
            &base,
            "fixture",
            "prod",
            "005930",
            "fixture",
            "BUY",
            5,
            "kiwoom",
            "limit",
            100,
            Some("KRX"),
            0,
            None,
            None,
            super::super::gateway::GatewayOrderInput { request_id: &id, input_until: at.timestamp() + 1 },
        )).await
        .unwrap_err();
        assert_unknown_preserves_reservation(&error);
        server.abort();
    }
}
#[test]
fn words_never_determine_sent_or_rejection() {
    for raw in [
        r#"{"message":"outcome_unknown"}"#,
        "RPC read failed (rt_cd=1)",
        "submission_rejected: {}",
        "submission_not_sent: timeout",
    ] {
        assert!(matches!(error_outcome(raw), Outcome::Unknown));
        assert_unknown_preserves_reservation(raw);
    }
}
#[test]
fn invalid_and_conflicting_ids_never_bind_and_original_is_private() {
    use std::os::unix::fs::PermissionsExt;
    let test_temp = root();
    let evidence = test_temp.path().join("evidence");
    for (provider, tr, raw) in [
        (
            "kiwoom",
            "kt10000",
            r#"{"return_code":0,"ord_no":"garbage"}"#,
        ),
        ("kis", "TTTC0802U", r#"{"rt_cd":"0","output":{"ODNO":"1"}}"#),
        (
            "ls",
            "CSPAT00601",
            r#"{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":0}}"#,
        ),
        (
            "ls",
            "CSPAT00601",
            r#"{"rsp_cd":"00000","CSPAT00601OutBlock2":{"OrdNo":-7}}"#,
        ),
        (
            "kiwoom",
            "kt10000",
            r#"{"return_code":1,"ord_no":"1234567"}"#,
        ),
        (
            "kis",
            "TTTC0802U",
            r#"{"rt_cd":"0","output":{"ODNO":"0000000001","odno":"0000000002"}}"#,
        ),
    ] {
        let d = order_response::classify(provider, "", tr, 200, raw.as_bytes(), true);
        assert_eq!(d.outcome, order_response::UNKNOWN, "{raw}");
        let error = native(
            &evidence,
            Err(ResponseError::new(d, raw.as_bytes().to_vec()).into()),
        )
        .unwrap_err();
        let public: Value = serde_json::from_str(&error).unwrap();
        assert!(accepted_order_id(&public).is_none());
        let reference = public["order_response"]["evidence_ref"].as_str().unwrap();
        let path = evidence
            .join("order-response-private")
            .join(reference.strip_prefix("core:").unwrap());
        assert_eq!(std::fs::read(&path).unwrap(), raw.as_bytes());
        assert_eq!(
            std::fs::metadata(path).unwrap().permissions().mode() & 0o777,
            0o600
        );
        assert_unknown_preserves_reservation(&error);
    }
}
#[test]
fn accepted_id_and_missing_metadata_controls() {
    let payload = projected(
        "kiwoom",
        "kt10000",
        r#"{"return_code":0,"ord_no":"1234567"}"#,
    );
    assert_eq!(accepted_order_id(&payload).as_deref(), Some("1234567"));
    let sequence = json!({"order_response":[false,false,true,false,"","",1,"accepted","broker_identifier_received","1234567","1234567","",""]});
    assert!(accepted_order_id(&sequence).is_none());
    let mut conflicting_control = payload.clone();
    conflicting_control["kiwoom"]["_order_response"]["OUTCOME"] = "outcome_unknown".into();
    assert!(accepted_order_id(&conflicting_control).is_none());
    for payload in [
        json!({}),
        json!({"data":{"order_id":0}}),
        json!({"data":{"order_id":"garbage"}}),
    ] {
        assert!(accepted_order_id(&payload).is_none());
        assert!(matches!(outcome(&payload), Outcome::Unknown));
    }
}
/// 토스 영숫자 주문번호는 숫자 전용 필터 없이 접수 주문번호로 추출된다.
/// (조건주문 `conditionalOrderId` 는 Go 응답 분류가 `order_id` 로 투영한다.)
#[test]
fn accepted_id_keeps_alphanumeric_toss_identifier() {
    let toss = |raw: &str| {
        let d = order_response::classify("toss", "/api/v1/orders", "", 200, raw.as_bytes(), true);
        json!({"toss":{"_order_response":d}})
    };
    let id = "gaZIG-dYMWil8AAXyPmlRg";
    let payload = toss(&json!({"result":{"orderId":id}}).to_string());
    assert_eq!(accepted_order_id(&payload).as_deref(), Some(id));
    let underscore = toss(r#"{"result":{"orderId":"a_B-9"}}"#);
    assert_eq!(accepted_order_id(&underscore).as_deref(), Some("a_B-9"));
    // 앞뒤 공백이 낀 식별자는 접수 증거가 아니다.
    let padded = toss(r#"{"result":{"orderId":" abc "}}"#);
    assert!(accepted_order_id(&padded).is_none());
}
/// toss/us 조건주문 생성(POST /api/v1/conditional-orders) 응답도 병합된
/// order-response-contract 로 분류되어 conditionalOrderId 가 접수 번호로 추출된다.
#[test]
fn toss_conditional_order_create_is_accepted_with_its_id() {
    let id = "gaZIG-dYMWil8AAXyPmlRg";
    let raw = json!({"result":{"conditionalOrderId":id}}).to_string();
    let d = order_response::classify("toss", "/api/v1/conditional-orders", "", 200, raw.as_bytes(), true);
    let payload = json!({"toss":{"_order_response":d}});
    assert_eq!(accepted_order_id(&payload).as_deref(), Some(id));
    let bad = order_response::classify("toss", "/api/v1/conditional-orders", "", 200, br#"{"result":{}}"#, true);
    assert!(accepted_order_id(&json!({"toss":{"_order_response":bad}})).is_none());
}
#[test]
fn rt_cd_text_cannot_release_a_buy_slot() {
    assert_unknown_preserves_reservation("RPC read failed (rt_cd=1)");
}
#[test]
fn conflicting_false_and_order_number_are_not_a_denial() {
    let raw = json!({"sent":false,"blocked":true,"code":"order_input_expired","message":"fixture","data":{"order_id":"1234567"}});
    assert!(matches!(outcome(&raw), Outcome::Unknown));
    let sequence = json!([false, true, "code", "message"]);
    assert!(matches!(outcome(&sequence), Outcome::Unknown));
    assert!(matches!(
        error_outcome(&sequence.to_string()),
        Outcome::Unknown
    ));
    assert_unknown_preserves_reservation(&raw.to_string());
    let denial = crate::n18_order_guard::error_json(&crate::n18_order_guard::input_denial(true));
    assert!(matches!(outcome(&denial), Outcome::NotSent));
    assert_eq!(attempt_status(&outcome(&denial)), None);
    let mut contradiction = denial.clone();
    contradiction["status"] = "success".into();
    assert!(matches!(outcome(&contradiction), Outcome::Unknown));
}
#[test]
fn rejected_plus_identifier_remains_unknown_while_real_refusal_is_terminal() {
    let conflicting = projected(
        "kiwoom",
        "kt10000",
        r#"{"return_code":1,"ord_no":"1234567"}"#,
    );
    assert!(matches!(outcome(&conflicting), Outcome::Unknown));
    assert!(accepted_order_id(&conflicting).is_none());
    let d = order_response::classify("kiwoom", "", "kt10000", 200, br#"{"return_code":1}"#, true);
    assert_eq!(d.outcome, order_response::REJECTED);
    assert_eq!(attempt_status(&outcome(&d.error_json())), Some("rejected"));
    let mut fills = vec![intent()];
    let id = fills[0].client_intent_id.clone().unwrap();
    reconcile::mark_live_order_intent_unknown(&mut fills, &id, &d.error_json().to_string())
        .unwrap();
    assert_eq!(fills[0].reconciliation_status.as_deref(), Some("rejected"));
    assert!(!reconcile::has_unresolved_live_order_intent(&fills));
}
#[tokio::test]
async fn every_actual_dto_location_consumes_the_same_decision_and_cancel_ack() {
    let _consent = super::super::tests::MockLiveConsent::enable();
    let d = order_response::classify(
        "kis",
        "/uapi/domestic-stock/v1/trading/order-rvsecncl",
        "TTTC0803U",
        200,
        br#"{"rt_cd":"0","output":{"ODNO":"0000000001"}}"#,
        true,
    );
    assert_eq!(d.outcome, order_response::ACCEPTED);
    for payload in [
        json!({"_order_response":d}),
        json!({"kis":{"_order_response":d}}),
        json!({"data":{"_order_response":d},"kis_raw":{"_order_response":d}}),
        json!({"ls":{"_order_response":d}}),
    ] {
        assert_eq!(accepted_order_id(&payload).as_deref(), Some("0000000001"));
    }
    // A success flag alone is no longer a cancellation acceptance proof.
    assert!(matches!(
        outcome(&json!({"success":true,"rt_cd":"0"})),
        Outcome::Unknown
    ));
    let test_temp = root();
    let evidence = test_temp.path().join("evidence");
    let mut native_reply =
        json!({"output":{"ODNO":"0000000001","odno":"0000000001"},"_order_response":d});
    let accepted = receive(&evidence, &serde_json::to_vec(&native_reply).unwrap()).unwrap();
    assert_eq!(accepted_order_id(&accepted).as_deref(), Some("0000000001"));
    // The real cancel caller consumes the shared ACK, without a success flag.
    use axum::{routing::post, Json, Router};
    for (payload, accepted) in [
        (native_reply.take(), true),
        (json!({"success":true,"rt_cd":"0"}), false),
    ] {
        let app = Router::new().route(
            "/api/domestic-stock/order/cancel",
            post(move || {
                let payload = payload.clone();
                async move { Json(payload) }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let result = super::super::gateway::cancel_gateway_broker_stop(
            evidence.to_str().unwrap(),
            &reqwest::Client::builder().no_proxy().build().unwrap(),
            &base,
            "fixture",
            "prod",
            "kiwoom",
            "1234567",
            "005930",
            5,
            "",
            None,
        )
        .await;
        assert_eq!(result.is_ok(), accepted);
        server.abort();
    }
}

#[tokio::test]
async fn actual_live_evaluation_never_resubmits_after_an_unknown_response() {
    use super::super::*;
    use axum::{
        http::{Method, StatusCode},
        response::IntoResponse,
        Json, Router,
    };
    use std::sync::{
        atomic::{AtomicUsize, Ordering},
        Arc,
    };
    let _consent = tests::MockLiveConsent::enable();
    let test_temp = root();
    let evidence = test_temp.path().join("evidence");
    let _gateway_input = gateway::GatewayInputFixture::for_root(&evidence);
    let at = gateway::GatewayInputFixture::at();
    std::fs::create_dir_all(&evidence).unwrap();
    let posts = Arc::new(AtomicUsize::new(0));
    let count = posts.clone();
    let app=Router::new().fallback(move|request:axum::extract::Request|{
        let count=count.clone();async move{
            if request.method()==Method::POST {
                assert_eq!(request.uri().path(),"/internal/watch-bot/order");
                count.fetch_add(1,Ordering::SeqCst);
                return (StatusCode::UNPROCESSABLE_ENTITY,Json(json!({"sent":null}))).into_response();
            }
            assert_eq!(request.method(),Method::GET);
            let body=match request.uri().path(){
                "/api/markets/realtime/prices"=>json!({"quotes":[{"code":"005930","price":100.0,"recv_ts":chrono::Utc::now().timestamp_millis()}]}),
                "/api/domestic-stock/account/holdings"=>json!({"data":[]}),
                "/api/domestic-stock/account/balance"=>json!({"data":{"deposit":10000,"settlement_deposit":10000,"total_eval":10000,"purchase_amount":0,"eval_amount":0}}),
                "/api/domestic-stock/order/pending"|"/api/domestic-stock/order/history"=>json!({"data":{"orders":[]}}),
                _=>json!({}),
            };Json(body).into_response()
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&evidence, &base));
    let manager = &state.watch_bot;
    let job:WatchBotPersistedJob=serde_json::from_value(json!({"config":{
        "id":"common","name":"fixture","strategy_name":"fixture","strategy_kind":"graph","enabled":true,"dry_run":false,
        "execution_provider":"kiwoom","execution_profile":"prod","market_session":"J","signal_timeframe":"1d","allow_overnight":true,
        "stocks":[{"code":"005930"}],"builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
            {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
            {"id":"buy","kind":"action","data":{"action":"buy"}}],"edges":[{"source":"trigger","target":"buy"}]}}}
    }})).unwrap();
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.kill_switch = false;
    workspace.jobs.push(job);
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER),
        workspace,
    );
    let fill = intent();
    let id = fill.client_intent_id.clone().unwrap();
    let row = WatchBotStockRuntime {
        code: "005930".into(),
        ..Default::default()
    };
    let revision = manager
        .persist_live_order_intent(
            evidence.to_str().unwrap(),
            "fixture",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            "common",
            0,
            &fill,
            &row,
        )
        .await
        .unwrap();
    let error = history::TEST_CANDLE_NOW.scope(at, gateway::submit_gateway_live_order(
        evidence.to_str().unwrap(),
        &state.http,
        &base,
        "fixture",
        "prod",
        "005930",
        "fixture",
        "BUY",
        5,
        "kiwoom",
        "limit",
        100,
        Some("KRX"),
        0,
        None,
        None,
        gateway::GatewayOrderInput { request_id: &id, input_until: at.timestamp() + 1 },
    )).await
    .unwrap_err();
    manager
        .mark_persisted_live_order_intent_unknown(
            evidence.to_str().unwrap(),
            "fixture",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            "common",
            revision,
            &id,
            &error,
        )
        .await
        .unwrap();
    for _ in 0..2 {
        let error = manager
            .evaluate_job_once(
                state.clone(),
                "fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                "common",
            )
            .await
            .unwrap_err();
        assert_eq!(error, "미결 주문 확인 실패 · 중복 주문 방지로 실행 차단");
        let saved = manager
            .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER)
            .await;
        let job = &saved.jobs[0];
        assert_eq!(
            job.runtime.last_checkpoint_phase.as_deref(),
            Some("order_intent_reconciliation_blocked")
        );
        assert_eq!(job.fills.len(), 1);
        assert_eq!(job.fills[0].remaining_quantity, Some(5));
        assert_eq!(
            job.fills[0].buy_slot.as_ref().unwrap().state,
            WatchBotBuySlotState::Reserved
        );
        assert_eq!(
            job.fills[0].reconciliation_status.as_deref(),
            Some("submission_unknown")
        );
        assert!(job.fills[0].order_id.is_none());
        assert_eq!(
            posts.load(Ordering::SeqCst),
            1,
            "initial fake submission only; subsequent evaluation POSTs=0"
        );
    }
    server.abort();
}
#[test]
fn admission_rejection_requires_an_explicit_pre_dispatch_denial() {
    let payload = serde_json::json!({
        "status": "error",
        "blocked": true,
        "sent": false,
        "phase": "admission_rejected",
        "code": "order_input_expired",
        "message": "expired before dispatch",
    });
    assert!(matches!(super::outcome(&payload), super::Outcome::NotSent));
    assert_eq!(super::denial_code(&payload).as_deref(), Some("order_input_expired"));
    for (field, value) in [("phase", serde_json::json!("dispatched")), ("sent", serde_json::json!(true))] {
        let mut invalid = payload.clone();
        invalid[field] = value;
        assert!(matches!(super::outcome(&invalid), super::Outcome::Unknown));
        assert_eq!(super::denial_code(&invalid), None);
    }
}
