use super::*;
use axum::{extract::Query, routing::{get, post}, Router};
use serde_json::{json, Value};
use std::{collections::HashMap, sync::Mutex, time::Duration};

// Two received pages are preserved when the third request hits the consumer
// deadline. A new BrokerProvider models the next HTTP request, not a retry on
// an accidentally surviving provider instance.
#[tokio::test]
async fn minute_resume_kis_budget_resumes_received_prices_then_refreshes() {
    let root = FixtureRoot::new();
    let requests = Arc::new(Mutex::new(Vec::new()));
    let seen = requests.clone();
    let changed = Arc::new(AtomicUsize::new(0));
    let prices = changed.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        move |Query(q): Query<HashMap<String, String>>| {
            let at = q["time"].clone();
            seen.lock().unwrap().push(at.clone());
            let changed = prices.load(Ordering::SeqCst) != 0;
            async move {
                // First cycle receives two pages and times out on the third.
                if at == "092959" { tokio::time::sleep(Duration::from_millis(500)).await; }
                let times = match at.as_str() {
                    "235959" => vec!["153000", "143000"],
                    "142959" => vec!["143000", "093000"],
                    "092959" => vec!["093000", "090000"],
                    "085959" => vec!["090000"],
                    _ => panic!("unexpected cursor {at}"),
                };
                let rows: Vec<_> = times.into_iter().map(|t| json!({
                    "stck_bsop_date":"20261002", "stck_cntg_hour":t,
                    "stck_oprc":100, "stck_hgpr":102, "stck_lwpr":99,
                    "stck_prpr":if changed {101} else {100}, "cntg_vol":10
                })).collect();
                Json(json!({"rt_cd":"0", "output2":rows}))
            }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let make = || BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: base.clone(), coordinator:None, deadline:None };
    let mut r = request("3m"); r.from = r.to; r.min_bars = 1;
    let mut p = make();
    p.deadline = Some(tokio::time::Instant::now() + Duration::from_millis(300));
    let partial = p.fetch(&r, &mut 0).await.unwrap();
    assert_eq!(partial.pending_before, Some(r.to));
    assert_eq!(partial.bars.len(), 3, "received rows survive the unfinished day");
    let response = read(root.root(), &r, &mut Fixture::new(vec![Ok(partial)])).await.unwrap();
    assert!(!response.verified && response.block_new_buy);
    assert_eq!(response.bars.len(), 3);
    let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    assert_eq!(saved.bars, response.bars.iter().map(|b| b.candle).collect::<Vec<_>>());
    assert_eq!(saved.pending_before, Some(r.to));
    let mut next = make();
    let complete = next.fetch(&r, &mut 0).await.unwrap();
    assert_eq!(complete.pending_before, None);
    assert_eq!(complete.bars.len(), 4);
    assert_eq!(*requests.lock().unwrap(), ["235959", "142959", "092959", "235959", "092959", "085959"]);

    // Recreate an interrupted prefix, then change an overlapping price.
    let mut p = make();
    p.deadline = Some(tokio::time::Instant::now() + Duration::from_millis(300));
    assert!(p.fetch(&r, &mut 0).await.unwrap().pending_before.is_some());
    changed.store(1, Ordering::SeqCst);
    let mixed=make().fetch(&r, &mut 0).await.unwrap();
    assert_eq!(mixed.bars.len(),4);
    assert_eq!(mixed.bars.values().filter(|c| c.close==100.0).count(),3);
    requests.lock().unwrap().clear();
    let fresh = make().fetch(&r, &mut 0).await.unwrap();
    assert_eq!(fresh.bars.len(), 4);
    assert!(fresh.bars.values().all(|c| c.close == 101.0));
    assert_eq!(*requests.lock().unwrap(), ["235959", "142959", "092959", "085959"], "completed resume starts the next fetch with a fresh cursor");
    server.abort();
}

#[tokio::test]
async fn minute_resume_ls_keeps_transport_cursor_and_received_prices() {
    let requests = Arc::new(Mutex::new(Vec::new()));
    let seen = requests.clone();
    let changed = Arc::new(AtomicUsize::new(0));
    let prices = changed.clone();
    let app = Router::new().route("/v2/execute", post(move |Json(v): Json<Value>| {
        let cursor = v["body"]["g3203InBlock"]["cts_time"].as_str().unwrap().to_string();
        seen.lock().unwrap().push((cursor.clone(), v["continuation_key"].as_str().unwrap_or("").to_string()));
        let mode = prices.load(Ordering::SeqCst);
        let changed = mode == 1;
        async move {
            if mode == 3 { return Json(json!({"status":200,"headers":{},"payload":{"rsp_cd":"IGW40011"},"attempts":1,"result":"success","outcome_unknown":false,"error":null})); }
            if mode == 2 { return Json(json!({"status":502,"headers":{},"payload":{"error":"provider down"},"attempts":1,"result":"failed","outcome_unknown":false,"error":null})); }
            if cursor == "100000" { tokio::time::sleep(Duration::from_millis(500)).await; }
            let last = cursor == "100000";
            let rows = if last { vec!["100100", "093100"] } else { vec!["160000", "100100"] };
            Json(json!({"status":200, "headers":{"tr_cont":if last {"N"} else {"Y"}, "tr_cont_key":"source-key"},
                "payload":{"rsp_cd":"00000", "g3203OutBlock":{"cts_date":if last {""} else {"20261002"}, "cts_time":"100000"},
                "g3203OutBlock1":rows.into_iter().map(|t| json!({"date":"20261002", "loctime":t,
                    "open":100, "high":102, "low":99,"close":if changed {101} else {100}, "exevol":10})).collect::<Vec<_>>()},
                "attempts":1, "result":"success", "outcome_unknown":false, "error":null}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let make = || BrokerProvider {http:provider::PAGE_HTTP.clone(), gateway:base.clone(),
        coordinator:Some(crate::ls_coordinator::Client::test_fixture(base.clone())), deadline:None};
    let root = FixtureRoot::new();
    let mut r = request("1m"); r.from = r.to;
    r.key.market="us".into(); r.key.axis="NAS".into(); r.key.symbol="AAPL".into(); r.key.session="all".into();
    let mut p = make(); p.deadline=Some(tokio::time::Instant::now()+Duration::from_millis(300));
    let partial = p.fetch(&r,&mut 0).await.unwrap();
    assert_eq!(partial.bars.len(), 2);
    assert_eq!(partial.pending_before, Some(r.to));
    let pending = read(root.root(), &r, &mut Fixture::new(vec![Ok(partial)])).await.unwrap();
    assert_eq!(pending.reason.as_deref(), Some("history_consumer_expired"));
    assert!(!pending.verified && pending.block_new_buy && pending.bars.len() == 2 && pending.observation.is_some());
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars.len(), 2);
    let complete = make().fetch(&r,&mut 0).await.unwrap();
    assert_eq!(complete.bars.len(),3);
    let observation = complete.observation.as_ref().unwrap();
    assert_eq!(observation.candles.len(),3);
    assert_eq!(observation.pages,2, "overlap recheck is not a second observation");
    assert!(observation.first_page_requested_at <= observation.completed_at);
    assert!(observation.end_signal.is_some() && !observation.truncated);
    assert_eq!(observation.candles[0].local_time, "093000", "LS labels converted exactly once");
    assert!(complete.pending_before.is_none());
    assert_eq!(*requests.lock().unwrap(), [("".into(), "".into()), ("100000".into(), "source-key".into()),
        ("".into(), "".into()), ("100000".into(), "source-key".into())]);
    let mut p=make(); p.deadline=Some(tokio::time::Instant::now()+Duration::from_millis(300));
    assert!(p.fetch(&r,&mut 0).await.unwrap().pending_before.is_some());
    changed.store(1,Ordering::SeqCst);
    let mixed=make().fetch(&r,&mut 0).await.unwrap();
    assert_eq!(mixed.bars.len(),3);
    assert_eq!(mixed.bars.values().filter(|c| c.close==100.0).count(),2);
    let fresh=make().fetch(&r,&mut 0).await.unwrap();
    assert!(fresh.bars.values().all(|c| c.close==101.0));
    // Exercise the actual common HTTP decoder and the US-format projection.
    let state = Arc::new(crate::state::EngineState { data_root:root.root().into(), ..Default::default() });
    let now = Utc::now().timestamp_millis();
    let mut input: control::HttpRequest = serde_json::from_value(json!({
        "key":r.key,"from":r.from,"to":r.to,"as_of":r.as_of,"min_bars":1,
        "control":{"request_id":"us-desk-http","owner_id":"us-backfill", "started_at_ms":now,"deadline_ms":now+20_000},
        "desk":{"days":1,"to":"20261002","limit":3000,"include_today":false,"validation":"periodic"}
    })).unwrap();
    let Json(out) = provider::TEST_COORDINATOR.scope(make().coordinator.unwrap(), api(State(state.clone()), Json(input.clone()))).await.unwrap();
    assert_eq!(out.health, Health::Healthy);
    assert!(out.verified && out.block_new_buy && out.bars.len() == 3);
    let body = out.desk_chart_response.unwrap();
    assert_eq!(body["symbol"], "AAPL");
    assert_eq!(body["session"], "all");
    assert_eq!(body["candles"].as_array().unwrap().len(), 3);
    assert_eq!(body["desk_chart"]["request"]["period"], "1m");
    assert_eq!(body["desk_chart"]["periodic_check"]["state"], "full_recompletion");
    let before = requests.lock().unwrap().len();
    input.control.as_mut().unwrap().request_id = "us-desk-recheck".into();
    let Json(rechecked) = provider::TEST_COORDINATOR.scope(make().coordinator.unwrap(),
        api(State(state.clone()), Json(input.clone()))).await.unwrap();
    let check = rechecked.desk_chart_response.unwrap();
    assert_eq!(check["desk_chart"]["periodic_check"]["state"], "applied", "{check:#}");
    assert_eq!(requests.lock().unwrap().len() - before, 1, "connected tail uses the shared provider once");
    assert!(rechecked.bars.len() == 3 && rechecked.block_new_buy);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars.len(), 3);
    changed.store(2,Ordering::SeqCst);
    input.control.as_mut().unwrap().request_id = "us-desk-retain".into();
    let Json(retained) = provider::TEST_COORDINATOR.scope(make().coordinator.unwrap(),
        api(State(state), Json(input))).await.unwrap();
    let check = retained.desk_chart_response.unwrap();
    assert_eq!(check["desk_chart"]["periodic_check"]["state"], "error", "{check:#}");
    assert_eq!(check["candles"].as_array().unwrap().len(), 3, "failed tail keeps prior observations");
    assert!(retained.bars.len() == 3 && !retained.verified && retained.block_new_buy);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars.len(), 3);
    let failure = read(root.root(), &r, &mut make()).await.unwrap();
    assert_eq!(failure.health, Health::QueryFailed);
    assert_eq!(failure.reason.as_deref(), Some("provider_query_failed"));
    assert!(failure.observation.is_some() && !failure.verified && failure.bars.len() == 3);
    changed.store(3,Ordering::SeqCst);
    let empty = read(root.root(), &r, &mut make()).await.unwrap();
    assert_eq!(empty.health, Health::Healthy);
    assert!(empty.verified && empty.block_new_buy && empty.bars.len() == 3);
    assert!(empty.observation.unwrap().genuine_empty);
    server.abort();
}
