use super::{
    page_delta::{request, Scratch},
    *,
};
use axum::{routing::post, Router};
use serde_json::{json, Value};
use std::time::{Duration, Instant};

type StateRef = Arc<crate::state::EngineState>;

async fn serve(app: Router) -> (String, tokio::task::JoinHandle<()>) {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    (
        url,
        tokio::spawn(async move { axum::serve(listener, app).await.unwrap() }),
    )
}

fn state(root: &Scratch, gateway_internal_url: String) -> StateRef {
    Arc::new(crate::state::EngineState {
        data_root: root.root().into(),
        gateway_internal_url,
        ..Default::default()
    })
}

fn wire(r: &Request, name: &str, n: u8, token: Option<String>, remaining: i64) -> Value {
    let now = Utc::now().timestamp_millis();
    let control = |id: String| {
        json!({
            "owner_id":format!("owner-join-{}",r.key.symbol), "request_id":id,
            "started_at_ms":now+remaining-20_000, "deadline_ms":now+remaining
        })
    };
    json!({"key":r.key,"from":r.from,"to":r.to,"as_of":r.as_of,"min_bars":r.min_bars,
        "control":control(format!("{name}-{n}")),
        "display_acquisition":{
            "request_generation":if name == "a" { 10 } else { 20 },
            "logical_consumer_id":name, "continuation":token,
            "acquisition_control":control(format!("server-{name}-{n}"))
        }
    })
}

async fn call(state: &StateRef, r: &Request, body: &Value) -> Response {
    provider::TEST_COORDINATOR
        .scope(
            crate::ls_coordinator::Client::test_fixture(state.gateway_internal_url.clone()),
            execute(
                state.clone(),
                r.clone(),
                serde_json::from_value(body.clone()).unwrap(),
            ),
        )
        .await
        .unwrap()
}

async fn cancel(body: &Value) {
    control::cancel(Json(
        serde_json::from_value(body["control"].clone()).unwrap(),
    ))
    .await
    .unwrap();
}

fn row(day: &str, minute: usize, close: u64) -> Value {
    json!({"date":day,"loctime":format!("{:02}{:02}00",minute/60,minute%60),
        "open":100,"high":106,"low":97,"close":close,"exevol":10})
}

fn reply(day: &str, terminal: bool, rows: Vec<Value>) -> Json<Value> {
    Json(
        json!({"status":200,"headers":{"tr_cont":if terminal {"N"} else {"Y"},"tr_cont_key":"next"},
            "payload":{"rsp_cd":"00000","g3203OutBlock":{"cts_date":day,"cts_time":"150000"},
                "g3203OutBlock1":rows},
            "attempts":1,"result":"success","outcome_unknown":false,"error":null
        }),
    )
}

fn acquisition(id: &str) -> Arc<Acquisition> {
    ACQUISITIONS
        .lock()
        .unwrap()
        .iter()
        .find(|a| a.id == id)
        .unwrap()
        .clone()
}

#[tokio::test]
async fn idle_releases_owner_and_a_later_consumer_keeps_its_newest_receipt() {
    let _slots = acquire_test_slots(1).await;
    let root = Scratch::new();
    let calls = Arc::new(AtomicUsize::new(0));
    let seen = calls.clone();
    let (url, server) = serve(Router::new().route(
        "/v2/execute",
        post(move |Json(v): Json<Value>| {
            let count = seen.fetch_add(1, Ordering::SeqCst);
            async move {
                let cursor = v["body"]["g3203InBlock"]["cts_time"].as_str().unwrap();
                match (count, cursor) {
                    (0, "") => reply("20261002", false, vec![row("20261002", 960, 101)]),
                    (1, "") => reply("20261002", true, vec![row("20261002", 960, 102)]),
                    (2, "150000") => reply(
                        "20261001",
                        true,
                        vec![row("20261001", 900, 99), row("20261002", 960, 101)],
                    ),
                    _ => panic!("unexpected page {count}/{cursor}"),
                }
            }
        }),
    ))
    .await;
    let state = state(&root, url);
    let r = request("us", "NAS", "AAPL", "all");
    let first = call(&state, &r, &wire(&r, "a", 1, None, 20_000)).await;
    let t1 = first.bars[0].bar_observed_at.unwrap();
    let prefix = first.chart_acquisition.unwrap();
    let active = acquisition(&prefix.acquisition_id);
    let owner = ownership::owner(root.root(), &r.key).unwrap();
    assert!(
        owner.try_lock().is_ok(),
        "idle page must return its coordinate owner"
    );
    let provider_time = active.timing.durations()[ownership::Phase::Provider as usize];
    tokio::time::sleep(Duration::from_millis(70)).await;
    let b = provider::TEST_COORDINATOR
        .scope(
            crate::ls_coordinator::Client::test_fixture(state.gateway_internal_url.clone()),
            fetch_chart(&state, &r, false),
        )
        .await
        .unwrap();
    assert!(b.verified);
    let latest = b.bars.last().unwrap();
    let t2 = latest.bar_observed_at.unwrap();
    assert!(t2 > t1);
    assert_eq!(latest.candle.close, 102.0);
    let timing = active.timing.durations();
    assert!(timing[ownership::Phase::Idle as usize] >= Duration::from_millis(70));
    assert_eq!(timing[ownership::Phase::Provider as usize], provider_time);

    let next = wire(&r, "a", 2, prefix.continuation, 20_000);
    let holder = owner.lock().await;
    let resume = tokio::spawn({
        let state = state.clone();
        let r = r.clone();
        let next = next.clone();
        async move { call(&state, &r, &next).await }
    });
    tokio::time::timeout(Duration::from_secs(3), async {
        while active.timing.phase() != ownership::Phase::OwnerWait {
            tokio::time::sleep(Duration::from_millis(1)).await;
        }
    })
    .await
    .unwrap();
    tokio::time::sleep(Duration::from_millis(45)).await;
    assert_eq!(
        active.timing.durations()[ownership::Phase::Provider as usize],
        provider_time
    );
    drop(holder);

    let out = resume.await.unwrap();
    assert!(out.verified);
    assert_eq!(out.provider_calls, 2);
    let stored = segments::load_window(root.root(), &r.key, r.from, r.to, false)
        .unwrap()
        .unwrap();
    assert_eq!(stored.saved.bars.len(), 2);
    assert_eq!(stored.saved.bars.last().unwrap().close, 102.0);
    assert_eq!(stored.saved.received_at[&latest.candle.ts], t2);
    assert_eq!(stored.observed_at, Some(t2));
    assert!(
        active.timing.durations()[ownership::Phase::OwnerWait as usize]
            >= Duration::from_millis(45)
    );
    cancel(&next).await;
    assert_eq!(calls.load(Ordering::SeqCst), 3);
    server.abort();
}

#[tokio::test]
async fn reacquire_uses_the_remaining_page_time_and_returns_the_checkpoint() {
    let _slots = acquire_test_slots(1).await;
    let root = Scratch::new();
    let (url, server) = serve(Router::new().route(
        "/v2/execute",
        post(|| async { reply("20261002", false, vec![row("20261002", 960, 101)]) }),
    ))
    .await;
    let state = state(&root, url);
    let r = request("us", "NAS", "TSLA", "all");
    let first = call(&state, &r, &wire(&r, "a", 1, None, 20_000)).await;
    let owner = ownership::owner(root.root(), &r.key).unwrap();
    let holder = owner.try_lock().unwrap();
    let next = wire(
        &r,
        "a",
        2,
        first.chart_acquisition.unwrap().continuation,
        150,
    );
    let out = tokio::time::timeout(Duration::from_secs(2), call(&state, &r, &next))
        .await
        .unwrap();
    assert_eq!(out.reason.as_deref(), Some(ownership::WAIT_EXPIRED));
    assert!(!out.verified);
    assert_eq!(out.provider_calls, 1);
    assert_eq!(out.bars[0].candle, first.bars[0].candle);
    drop(holder);
    cancel(&next).await;
    server.abort();
}

#[tokio::test]
async fn late_join_keeps_one_producer_and_another_range_gets_its_own_read() {
    let _slots = acquire_test_slots(2).await;
    let root = Scratch::new();
    let count = Arc::new(AtomicUsize::new(0));
    let seen = count.clone();
    let (url, server) = serve(Router::new().route(
        "/v2/execute",
        post(move |Json(v): Json<Value>| {
            let n = seen.fetch_add(1, Ordering::SeqCst);
            async move {
                let block = &v["body"]["g3203InBlock"];
                let (day, terminal, close) = match (n, block["sdate"].as_str().unwrap()) {
                    (0, "20260929") => ("20261002", false, 101),
                    (1, "20260929") => ("20261001", false, 100),
                    (2, "20261001") => ("20261002", true, 102),
                    (3, "20260929") => ("20260930", true, 99),
                    _ => panic!("unexpected provider range at call {n}"),
                };
                reply(day, terminal, vec![row(day, 960, close)])
            }
        }),
    ))
    .await;
    let state = state(&root, url);
    let mut r = request("us", "NAS", "MSFT", "all");
    r.from = "2026-09-30".parse().unwrap();
    let first = call(&state, &r, &wire(&r, "a", 1, None, 20_000)).await;
    let a = wire(
        &r,
        "a",
        2,
        first.chart_acquisition.unwrap().continuation,
        20_000,
    );
    let original = call(&state, &r, &a).await.chart_acquisition.unwrap();
    let b = wire(&r, "b", 1, None, 20_000);
    let joined = call(&state, &r, &b).await.chart_acquisition.unwrap();
    assert_eq!(joined.acquisition_id, original.acquisition_id);
    assert_eq!(joined.revision, 2);
    assert_eq!(joined.deadline_ms, original.deadline_ms);
    assert_ne!(joined.request_generation, original.request_generation);
    assert_ne!(joined.continuation, original.continuation);
    assert_eq!(count.load(Ordering::SeqCst), 2);

    let other = Request {
        from: r.to,
        ..r.clone()
    };
    let other_wire = wire(&other, "other", 1, None, 20_000);
    let independent = call(&state, &other, &other_wire).await;
    assert!(independent.verified);
    assert_ne!(
        independent.chart_acquisition.unwrap().acquisition_id,
        joined.acquisition_id
    );
    assert_eq!(independent.provider_calls, 1);
    cancel(&other_wire).await;
    cancel(&a).await;
    let step = wire(&r, "b", 2, joined.continuation, 20_000);
    let finished = call(&state, &r, &step).await;
    assert!(finished.verified);
    assert_eq!(finished.provider_calls, 3);
    assert_eq!(
        finished.chart_acquisition.unwrap().acquisition_id,
        original.acquisition_id
    );
    assert_eq!(count.load(Ordering::SeqCst), 4);
    cancel(&step).await;
    server.abort();
}

#[tokio::test]
async fn eight_real_pages_finish_after_the_first_wire_deadline() {
    let _slots = acquire_test_slots(1).await;
    let root = Scratch::new();
    let scopes = Arc::new(Mutex::new(Vec::new()));
    let seen = scopes.clone();
    let (gateway, provider) = serve(Router::new().route(
        "/v2/execute",
        post(move |Json(v): Json<Value>| {
            let block = &v["body"]["g3203InBlock"];
            let n = {
                let mut seen = seen.lock().unwrap();
                seen.push((block["sdate"].clone(), block["edate"].clone()));
                seen.len()
            };
            async move {
                tokio::time::sleep(Duration::from_millis(3_200)).await;
                let day = [
                    "20261002", "20261001", "20260930", "20260929", "20260928", "20260925",
                    "20260924", "20260923",
                ][n - 1];
                reply(
                    day,
                    n == 8,
                    (0..500).map(|i| row(day, 960 - i, 101)).collect(),
                )
            }
        }),
    ))
    .await;
    let state = state(&root, gateway);
    let app = Router::new().route(
        "/history",
        post(move |Json(input): Json<control::HttpRequest>| {
            let state = state.clone();
            async move {
                let fixture =
                    crate::ls_coordinator::Client::test_fixture(state.gateway_internal_url.clone());
                provider::TEST_COORDINATOR
                    .scope(fixture, api(state, input.request(), input))
                    .await
            }
        }),
    );
    let (endpoint, core) = serve(app).await;
    let mut r = request("us", "NAS", "NVDA", "all");
    r.from = "2026-09-23".parse().unwrap();
    let client = reqwest::Client::builder()
        .timeout(Duration::from_secs(20))
        .build()
        .unwrap();
    let total = Instant::now();
    let mut token = None;
    let mut boundary = Value::Null;
    for n in 1..=8 {
        let body = wire(&r, "a", n, token, 20_000);
        let started = Instant::now();
        let out: Value = client
            .post(format!("{endpoint}/history"))
            .json(&body)
            .send()
            .await
            .unwrap()
            .error_for_status()
            .unwrap()
            .json()
            .await
            .unwrap();
        assert!(started.elapsed() < Duration::from_secs(20));
        let a = &out["chart_acquisition"];
        if n == 1 {
            boundary = a["api_authority_before"].clone();
        }
        assert_eq!(a["api_authority_before"], boundary);
        assert_eq!(out["as_of"], json!(r.as_of));
        assert_eq!(a["revision"], n);
        assert_eq!(a["provider_calls_total"], n);
        assert_eq!(out["bars"].as_array().unwrap().len(), usize::from(n) * 500);
        token = a["continuation"].as_str().map(str::to_owned);
        if n == 8 {
            assert_eq!(a["state"], "finished");
            assert_eq!(out["verified"], true);
            assert!(token.is_none());
            cancel(&body).await;
        }
    }
    assert!(total.elapsed() >= Duration::from_millis(25_600));
    let scopes = scopes.lock().unwrap();
    assert_eq!(scopes.len(), 8);
    assert!(scopes
        .iter()
        .all(|scope| *scope == (json!("20260922"), json!("20261002"))));
    core.abort();
    provider.abort();
}

// WTS #101: a canceled `/api/history-cache` request must leave the coordinate
// owner wait instead of issuing its own provider walk when the owner is later
// released. The local Axum route and a blocking provider are real; no product
// fallback is involved.
#[tokio::test]
async fn canceled_index_http_request_leaves_the_owner_wait() {
    use axum::routing::{get, post};
    use std::sync::atomic::AtomicBool;
    let root = Scratch::new();
    let calls = Arc::new(AtomicUsize::new(0));
    let open = Arc::new(AtomicBool::new(false));
    let seen = calls.clone();
    let gate = open.clone();
    let (gateway, provider) = serve(Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        get(move || {
            let seen = seen.clone();
            let gate = gate.clone();
            async move {
                seen.fetch_add(1, Ordering::SeqCst);
                while !gate.load(Ordering::SeqCst) {
                    tokio::time::sleep(Duration::from_millis(2)).await;
                }
                Json(json!({"rt_cd":"0", "output2":[{
                    "stck_bsop_date":"20261002",
                    "bstp_nmix_oprc":"100", "bstp_nmix_hgpr":"101",
                    "bstp_nmix_lwpr":"99", "bstp_nmix_prpr":"100", "acml_vol":"10"
                }]}))
            }
        }),
    ))
    .await;
    let state = state(&root, gateway);
    let app = Router::new()
        .route("/api/history-cache", post(crate::history_cache::api))
        .with_state(state);
    let (endpoint, core) = serve(app).await;
    let mut r = request("kr", "J", "0001", "J");
    r.key.timeframe = "D".into();
    r.key.adjusted = true;
    r.from = "2026-10-02".parse().unwrap();
    r.to = r.from;
    r.as_of = "2026-10-03T12:00:00Z".parse().unwrap();
    let body = json!({"key":r.key, "from":r.from, "to":r.to, "as_of":r.as_of, "min_bars":r.min_bars});
    let url = format!("{endpoint}/api/history-cache");
    let a = tokio::spawn({
        let url = url.clone();
        let body = body.clone();
        async move {
            reqwest::Client::builder().pool_max_idle_per_host(0).build().unwrap()
                .post(url).json(&body).send().await.unwrap()
                .error_for_status().unwrap().text().await.unwrap()
        }
    });
    let started = Instant::now();
    while calls.load(Ordering::SeqCst) == 0 {
        assert!(started.elapsed() < Duration::from_secs(3), "request A never reached the provider");
        tokio::time::sleep(Duration::from_millis(2)).await;
    }
    // B enters the same coordinate owner wait while A holds the provider.
    let b = tokio::spawn({
        let url = url.clone();
        let body = body.clone();
        async move {
            reqwest::Client::builder().pool_max_idle_per_host(0).build().unwrap()
                .post(url).json(&body).send().await.map(|_| ())
        }
    });
    tokio::time::sleep(Duration::from_millis(200)).await;
    assert_eq!(calls.load(Ordering::SeqCst), 1, "B must wait on the owner, not call the provider");
    assert!(!a.is_finished(), "A is still blocked in the provider");
    b.abort();
    let _ = b.await;
    tokio::time::sleep(Duration::from_millis(100)).await;
    open.store(true, Ordering::SeqCst);
    let first = tokio::time::timeout(Duration::from_secs(3), a).await.unwrap().unwrap();
    assert!(first.contains("\"bars\""));
    tokio::time::sleep(Duration::from_millis(250)).await;
    assert_eq!(calls.load(Ordering::SeqCst), 1, "a canceled owner wait must not start its own provider call");
    let third = reqwest::Client::builder().pool_max_idle_per_host(0).build().unwrap()
        .post(&url).json(&body).send().await.unwrap()
        .error_for_status().unwrap().text().await.unwrap();
    assert!(third.contains("\"bars\""));
    assert_eq!(calls.load(Ordering::SeqCst), 2, "the next request completes with its own single tail read");
    core.abort();
    provider.abort();
}
