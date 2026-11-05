use super::*;
use axum::{extract::Query, routing::{get, post}, Router};
use serde_json::{json, Value};
use std::{collections::HashMap, sync::Mutex, time::Duration};

// Three real pages within one day, with a fourth request hitting the consumer
// deadline. A new BrokerProvider models the next HTTP request, not a retry on
// an accidentally surviving provider instance.
#[tokio::test]
async fn minute_resume_kis_budget_conflict_and_unverified_prefix() {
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
    assert!(partial.bars.is_empty() && partial.absences.is_empty(), "unfinished day must not leave provider");
    let response = read(root.root(), &r, &mut Fixture::new(vec![Ok(partial)])).await.unwrap();
    assert!(!response.verified && response.block_new_buy && response.bars.is_empty());
    let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    assert!(saved.bars.is_empty(), "no unfinished rows on disk");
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
    assert_eq!(make().fetch(&r, &mut 0).await.err().unwrap().reason, "provider_response_invalid");
    requests.lock().unwrap().clear();
    let fresh = make().fetch(&r, &mut 0).await.unwrap();
    assert_eq!(fresh.bars.len(), 4);
    assert!(fresh.bars.values().all(|c| c.close == 101.0));
    assert_eq!(*requests.lock().unwrap(), ["235959", "142959", "092959", "085959"], "conflict must discard the old cursor and rows");
    server.abort();
}

#[tokio::test]
async fn minute_resume_ls_keeps_transport_cursor_and_rejects_conflict() {
    let requests = Arc::new(Mutex::new(Vec::new()));
    let seen = requests.clone();
    let changed = Arc::new(AtomicUsize::new(0));
    let prices = changed.clone();
    let app = Router::new().route("/v2/execute", post(move |Json(v): Json<Value>| {
        let cursor = v["body"]["g3203InBlock"]["cts_time"].as_str().unwrap().to_string();
        seen.lock().unwrap().push((cursor.clone(), v["continuation_key"].as_str().unwrap_or("").to_string()));
        let changed = prices.load(Ordering::SeqCst) != 0;
        async move {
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
    let mut r = request("1m"); r.from = r.to;
    r.key.market="us".into(); r.key.axis="NAS".into(); r.key.symbol="AAPL".into(); r.key.session="regular".into();
    let mut p = make(); p.deadline=Some(tokio::time::Instant::now()+Duration::from_millis(300));
    let partial = p.fetch(&r,&mut 0).await.unwrap();
    assert!(partial.bars.is_empty() && partial.pending_before == Some(r.to));
    let complete = make().fetch(&r,&mut 0).await.unwrap();
    assert_eq!(complete.bars.len(),3);
    assert!(complete.pending_before.is_none());
    assert_eq!(*requests.lock().unwrap(), [("".into(), "".into()), ("100000".into(), "source-key".into()),
        ("".into(), "".into()), ("100000".into(), "source-key".into())]);
    let mut p=make(); p.deadline=Some(tokio::time::Instant::now()+Duration::from_millis(300));
    assert!(p.fetch(&r,&mut 0).await.unwrap().pending_before.is_some());
    changed.store(1,Ordering::SeqCst);
    assert_eq!(make().fetch(&r,&mut 0).await.err().unwrap().reason,"provider_response_invalid");
    let fresh=make().fetch(&r,&mut 0).await.unwrap();
    assert!(fresh.bars.values().all(|c| c.close==101.0));
    server.abort();
}
