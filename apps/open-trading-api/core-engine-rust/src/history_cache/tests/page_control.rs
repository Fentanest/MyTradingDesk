use super::{
    page_delta::{request, Scratch},
    *,
};
use axum::{
    extract::Query,
    routing::{get, post},
    Router,
};
use serde_json::{json, Value};

type Sends = Arc<Mutex<Vec<(String, i64, String)>>>;
type StateRef = Arc<crate::state::EngineState>;

async fn fixture(
    root: &Scratch,
    last: Option<usize>,
    block_second: bool,
) -> (StateRef, Sends, Arc<Notify>, tokio::task::JoinHandle<()>) {
    let sends: Sends = Arc::default();
    let seen = sends.clone();
    let notify = Arc::new(Notify::new());
    let signal = notify.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol",
        get(move |Query(q): Query<BTreeMap<String, String>>| {
            let count = {
                let mut seen = seen.lock().unwrap();
                seen.push((q["request_id"].clone(), q["deadline_ms"].parse().unwrap(), q["time"].clone()));
                seen.len()
            };
            signal.notify_one();
            async move {
                if block_second && count == 2 { std::future::pending::<()>().await; }
                let minute = if last == Some(count) { 0 } else { 960_usize.saturating_sub(count) };
                Json(json!({"rt_cd":"0","output2":[{
                    "stck_bsop_date":"20261002","stck_cntg_hour":format!("{:02}{:02}00",minute/60,minute%60),
                    "stck_oprc":100,"stck_hgpr":105,"stck_lwpr":99,"stck_prpr":101,"cntg_vol":10
                }]}))
            }
        }));
    let seen = sends.clone();
    let app = app.route("/v2/execute", post(move |Json(v): Json<Value>| {
        let cursor = v["body"]["g3203InBlock"]["cts_time"].as_str().unwrap();
        let count = {
            let mut seen = seen.lock().unwrap();
            seen.push((String::new(), 0, cursor.to_owned()));
            seen.len()
        };
        async move {
            let time = format!("15{:02}00", 60 - count);
            let terminal = last == Some(count);
            Json(json!({
                "status":200, "headers":{"tr_cont":if terminal {"N"} else {"Y"},"tr_cont_key":"page-key"},
                "payload":{"rsp_cd":"00000","g3203OutBlock":{"cts_date":"20261002","cts_time":time},
                    "g3203OutBlock1":[{"date":"20261002","loctime":time,"open":100,"high":105,"low":99,"close":101,"exevol":10}]},
                "attempts":1,"result":"success","outcome_unknown":false,"error":null
            }))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let state = Arc::new(crate::state::EngineState {
        data_root: root.root().into(),
        gateway_internal_url: format!("http://{}", listener.local_addr().unwrap()),
        ..Default::default()
    });
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    (state, sends, notify, server)
}

fn input(
    r: &Request,
    logical: &str,
    n: usize,
    token: Option<String>,
    started: i64,
) -> control::HttpRequest {
    let wire = |id: String| control::Control {
        owner_id: format!("page-control-{}", r.key.symbol),
        request_id: id,
        started_at_ms: started,
        deadline_ms: started + 20_000,
    };
    serde_json::from_value(json!({
        "key":r.key,"from":r.from,"to":r.to,"as_of":r.as_of,"min_bars":1,
        "control":wire(format!("{logical}-{n}")),
        "display_acquisition":{"request_generation":if logical=="a" { 17 } else { 23 },
            "logical_consumer_id":logical,"continuation":token,"acquisition_control":wire(format!("server-{n}"))}
    })).unwrap()
}

async fn call(state: &StateRef, input: control::HttpRequest) -> Response {
    let call = execute(state.clone(), input.request(), input);
    provider::TEST_COORDINATOR
        .scope(
            crate::ls_coordinator::Client::test_fixture(state.gateway_internal_url.clone()),
            call,
        )
        .await
        .unwrap()
}

async fn cancel(input: &control::HttpRequest) {
    control::cancel(Json(input.control.clone().unwrap()))
        .await
        .unwrap();
}

fn stock(symbol: &str) -> Request {
    let mut r = request("kr", "J", symbol, "J");
    r.from = r.to;
    r
}

#[tokio::test]
async fn next_wire_advances_four_pages_with_fixed_scope_and_replay() {
    let _slots = acquire_test_slots(1).await;
    verify_four_pages(stock("000660")).await;
    verify_four_pages(request("us", "NAS", "AAPL", "all")).await;
}
async fn verify_four_pages(r: Request) {
    let root = Scratch::new();
    let (state, sends, _, server) = fixture(&root, Some(4), false).await;
    let started = Utc::now().timestamp_millis() - 10_000;
    let a = input(&r, "a", 1, None, started);
    let mut b = input(&r, "b", 1, None, started);
    let initial = call(&state, a.clone()).await.chart_acquisition.unwrap();
    let mut prior = call(&state, b.clone()).await.chart_acquisition.unwrap();
    assert_eq!(initial.acquisition_id, prior.acquisition_id);
    assert_ne!(initial.continuation, prior.continuation);
    assert_eq!(sends.lock().unwrap().len(), 1);
    cancel(&a).await;
    let detached = input(
        &r,
        "a",
        2,
        initial.continuation.clone(),
        Utc::now().timestamp_millis(),
    );
    assert!(execute(state.clone(), r.clone(), detached).await.is_err());
    // The original wire is over when page 2 uses its own fresh wire.
    tokio::time::pause();
    tokio::time::advance(std::time::Duration::from_secs(11)).await;
    tokio::time::resume();
    let first = b.clone();
    for n in 2..=4 {
        let token = prior.continuation.clone().unwrap();
        b = input(&r, "b", n, Some(token), Utc::now().timestamp_millis());
        let out = call(&state, b.clone()).await;
        let current = out.chart_acquisition.unwrap();
        assert_eq!(current.revision as usize, n);
        assert_eq!(current.provider_calls_total, n);
        assert_eq!(current.acquisition_id, initial.acquisition_id);
        assert_eq!(current.api_authority_before, initial.api_authority_before);
        assert_eq!(current.request_generation, 23);
        assert_eq!(
            current.deadline_ms,
            b.display_acquisition
                .as_ref()
                .unwrap()
                .acquisition_control
                .deadline_ms
        );
        assert_eq!(out.as_of, r.as_of);
        assert_eq!(out.bars.len(), n);
        assert_eq!(current.state, if n == 4 { "finished" } else { "partial" });
        assert_ne!(current.continuation, prior.continuation);
        let replay = call(&state, b.clone()).await.chart_acquisition.unwrap();
        assert_eq!(replay.continuation, current.continuation);
        assert_eq!(replay.deadline_ms, current.deadline_ms);
        let mut invalid = b.clone();
        invalid.control.as_mut().unwrap().request_id.push('x');
        assert!(execute(state.clone(), r.clone(), invalid).await.is_err());
        let mut invalid = b.clone();
        invalid
            .display_acquisition
            .as_mut()
            .unwrap()
            .request_generation += 1;
        assert!(execute(state.clone(), r.clone(), invalid).await.is_err());
        let mut invalid = b.clone();
        invalid.as_of += chrono::Duration::seconds(1);
        assert!(execute(state.clone(), invalid.request(), invalid)
            .await
            .is_err());
        assert!(execute(state.clone(), r.clone(), first.clone())
            .await
            .is_err());
        let sent = sends.lock().unwrap();
        assert_eq!(sent.len(), n);
        if r.key.market == "kr" {
            assert_eq!(sent[n - 1].0, format!("server-{n}"));
            assert_eq!(sent[n - 1].1, current.deadline_ms);
        }
        assert_ne!(sent[n - 1].2, sent[n - 2].2);
        prior = current;
    }
    cancel(&b).await;
    server.abort();
}

#[tokio::test]
async fn last_active_wire_ack_stops_the_page_and_rejects_replay() {
    let _slots = acquire_test_slots(1).await;
    let root = Scratch::new();
    let (state, sends, signal, server) = fixture(&root, None, true).await;
    let r = stock("005930");
    let first = input(&r, "b", 1, None, Utc::now().timestamp_millis());
    let token = call(&state, first)
        .await
        .chart_acquisition
        .unwrap()
        .continuation;
    let next = input(&r, "b", 2, token, Utc::now().timestamp_millis());
    let pending = tokio::spawn(execute(state.clone(), r.clone(), next.clone()));
    tokio::time::timeout(std::time::Duration::from_secs(3), async {
        while sends.lock().unwrap().len() != 2 {
            signal.notified().await;
        }
    })
    .await
    .unwrap();
    cancel(&next).await;
    assert!(pending.await.unwrap().is_err());
    assert!(ownership::owner(root.root(), &r.key)
        .unwrap()
        .try_lock()
        .is_ok());
    assert!(execute(state, r, next).await.is_err());
    assert_eq!(sends.lock().unwrap().len(), 2);
    server.abort();
}

#[tokio::test]
async fn repeated_advances_share_the_provider_call_cap() {
    let _slots = acquire_test_slots(1).await;
    let root = Scratch::new();
    let (state, sends, _, server) = fixture(&root, None, false).await;
    let r = stock("035420");
    let mut token = None;
    for n in 1..=provider::MAX_CALLS {
        let current = input(&r, "b", n, token, Utc::now().timestamp_millis());
        let out = call(&state, current.clone()).await;
        let envelope = out.chart_acquisition.unwrap();
        assert_eq!(envelope.provider_calls_total, n);
        assert_eq!(envelope.revision as usize, n);
        token = envelope.continuation;
        if n == provider::MAX_CALLS {
            assert_eq!(envelope.state, "failed");
            assert_eq!(out.reason.as_deref(), Some("history_call_budget_exhausted"));
            assert_eq!(out.bars.len(), n);
            assert!(token.is_none());
            cancel(&current).await;
        }
    }
    assert_eq!(sends.lock().unwrap().len(), provider::MAX_CALLS);
    server.abort();
}
