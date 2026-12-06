use super::*;
use super::super::display_acquisition::acquire_test_slots;
use axum::{extract::Query, routing::{get, post}, Router};
use serde_json::{json, Value};
use std::{collections::HashMap, sync::Mutex};

fn control(id: &str) -> control::Control {
    let now = Utc::now().timestamp_millis();
    control::Control { request_id: format!("{id}-{}", NEXT.fetch_add(1, Ordering::Relaxed)),
        owner_id: "first-minute-fixture".into(), started_at_ms: now, deadline_ms: now + 20_000 }
}
fn input(r: &Request, server: &control::Control, consumer: &control::Control) -> control::HttpRequest {
    let mut server=server.clone();
    if server.deadline_ms > consumer.deadline_ms { server.started_at_ms=consumer.started_at_ms;server.deadline_ms=consumer.deadline_ms; }
    serde_json::from_value(json!({"key":r.key,"from":r.from,"to":r.to,"as_of":r.as_of,"min_bars":r.min_bars,
        "control":consumer,"display_acquisition":{"request_generation":42,"continuation":null,"acquisition_control":server},
        "desk":if r.key.all_sessions() { json!({"days":1,"to":"20261002","limit":3000,"include_today":false}) } else { Value::Null }
    })).unwrap()
}
fn continuation(input: &mut control::HttpRequest, response: &Response) {
    input.display_acquisition.as_mut().unwrap().continuation = response.chart_acquisition.as_ref().unwrap().continuation.clone();
}
async fn call(state: Arc<crate::state::EngineState>, input: control::HttpRequest) -> Response {
    api(State(state), Json(input)).await.unwrap().0
}
fn rows_equal(old: &Response, new: &Response, replay: bool) {
    assert_eq!(old.provider_calls, new.provider_calls);
    assert_eq!(old.verified, new.verified);
    let values = |response: &Response| response.bars.iter().map(|bar| (
        bar.candle, bar.state, bar.settlement_at, bar.current_bar, bar.provider_received,
    )).collect::<Vec<_>>();
    assert_eq!(values(old), values(new));
    if replay {
        let clocks = |response: &Response| response.bars.iter().map(|bar| bar.bar_observed_at).collect::<Vec<_>>();
        assert_eq!(clocks(old), clocks(new));
    }
    assert_eq!(serde_json::to_value(&old.minute_display).unwrap(), serde_json::to_value(&new.minute_display).unwrap());
}

fn row_clocks_match_store(
    root: &FixtureRoot, request: &Request, response: &Response,
    received: std::ops::RangeInclusive<DateTime<Utc>>, previous: Option<&Saved>,
) {
    assert!(!response.bars.is_empty());
    let saved = load(&root.path(&request.key), &request.key).unwrap().unwrap();
    for bar in &response.bars {
        let at = bar.bar_observed_at.expect("received fixture row has a clock");
        assert_eq!(saved.received_at.get(&bar.candle.ts), Some(&at));
        if let Some(previous) = previous.filter(|_| !bar.provider_received) {
            assert_eq!(previous.received_at.get(&bar.candle.ts), Some(&at));
        } else {
            assert!(received.contains(&at), "{} clock {at} outside {received:?}", bar.candle.ts);
        }
    }
}
async fn mock() -> (String, Arc<Mutex<Vec<(String, String)>>>, Arc<AtomicUsize>, Arc<tokio::sync::Notify>, tokio::task::JoinHandle<()>) {
    let seen = Arc::new(Mutex::new(vec![])); let mode = Arc::new(AtomicUsize::new(0));
    let sent=Arc::new(tokio::sync::Notify::new());let kis_sent=sent.clone();
    let kis_seen = seen.clone(); let kis_mode = mode.clone(); let ls_seen = seen.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        move |Query(q): Query<HashMap<String,String>>| {
            kis_seen.lock().unwrap().push((q["to"].clone(), q["time"].clone()));
            kis_sent.notify_one();
            let mode = kis_mode.load(Ordering::SeqCst);
            async move {
                if mode == 2 && q["time"] != "235959" { std::future::pending::<()>().await; }
                let times = if mode == 1 { vec!["153000";501] }
                    else if q["time"] == "235959" {vec!["153000","151900"]} else {vec!["151900"]};
                Json(json!({"rt_cd":"0","output2":times.into_iter().map(|t|json!({
                    "stck_bsop_date":q["to"],"stck_cntg_hour":t,"stck_oprc":100,"stck_hgpr":101,
                    "stck_lwpr":99,"stck_prpr":100,"cntg_vol":10
                })).collect::<Vec<_>>()}))
            }
        })).route("/v2/execute", post(move |Json(v): Json<Value>| {
            let t = v["body"]["g3203InBlock"]["cts_time"].as_str().unwrap().to_string();
            let key = v["continuation_key"].as_str().unwrap_or("").to_string();
            ls_seen.lock().unwrap().push((t.clone(),key));
            async move {
                let last = !t.is_empty();
                Json(json!({"status":200,"headers":{"tr_cont":if last {"N"} else {"Y"},"tr_cont_key":"exact-key"},
                    "payload":{"rsp_cd":"00000","g3203OutBlock":{"cts_date":if last {""} else {"20261002"},"cts_time":"151900"},
                    "g3203OutBlock1":(if last {vec!["151900","093100"]} else {vec!["160000","151900"]}).into_iter().map(|t|json!({
                        "date":"20261002","loctime":t,"open":100,"high":101,"low":99,"close":100,"exevol":10
                    })).collect::<Vec<_>>()},"attempts":1,"result":"success","outcome_unknown":false,"error":null}))
            }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}",listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener,app).await.unwrap() });
    (base,seen,mode,sent,server)
}
#[tokio::test]
async fn first_minute_exact_kis_ls_and_saved_same_execution() {
    let _slots = acquire_test_slots(1).await;
    let root = FixtureRoot::new();
    let (base, seen, _, _, mock) = mock().await;
    let state = Arc::new(crate::state::EngineState {data_root:root.root().into(),gateway_internal_url:base.clone(),..Default::default()});
    for market in ["kr","us"] {
        let mut r = request("1m"); r.from=r.to; r.min_bars=1;
        if market == "us" {r.key.market="us".into();r.key.axis="NAS".into();r.key.symbol="AAPL".into();r.key.session="all".into();}
        let client = crate::ls_coordinator::Client::test_fixture(base.clone());
        let mut p = BrokerProvider {http:provider::PAGE_HTTP.clone(),gateway:base.clone(),coordinator:Some(client.clone()),deadline:None};
        let start = Utc::now();
        let old = read(root.root(), &r, &mut p).await.unwrap();
        row_clocks_match_store(&root, &r, &old, start..=Utc::now(), None);
        let old_observation = old.observation.clone();
        discard(&root.path(&r.key)).unwrap(); // Reset both legacy and received segments for the cold comparison.
        seen.lock().unwrap().clear();
        let consumer=control("consumer");let server=control("server"); let mut wire=input(&r,&server,&consumer);
        let start = Utc::now();
        let partial=provider::TEST_COORDINATOR.scope(client.clone(),call(state.clone(),wire.clone())).await;
        row_clocks_match_store(&root, &r, &partial, start..=Utc::now(), None);
        assert_eq!(seen.lock().unwrap().len(),1,"no second-page send before continue");
        let envelope=partial.chart_acquisition.as_ref().unwrap();
        assert_eq!(envelope.state,"partial");assert_eq!(envelope.revision,1);
        assert!(!envelope.complete && !envelope.pagination_complete);
        assert!(!envelope.display_rows.is_empty());assert!(!partial.verified && partial.minute_display.is_none());
        assert_eq!(partial.bars.len(), 2);
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars.len(), 2);
        // Calendar updates do not revoke a request-bound continuation.
        let calendar = std::path::Path::new(root.root()).join("shared/wts-calendar.json");
        let mut bytes = std::fs::read(&calendar).unwrap(); bytes.push(b' ' ); std::fs::write(calendar, bytes).unwrap();
        continuation(&mut wire,&partial);
        let (a,b)=tokio::join!(call(state.clone(),wire.clone()),call(state.clone(),wire.clone()));
        assert_eq!(a.chart_acquisition.as_ref().unwrap().state,"finished");
        assert_eq!(a.chart_acquisition.as_ref().unwrap().acquisition_id,envelope.acquisition_id);
        row_clocks_match_store(&root, &r, &a, start..=Utc::now(), None);
        rows_equal(&old,&a,false);rows_equal(&a,&b,true);
        assert_eq!(seen.lock().unwrap().len(),2);
        let replay=call(state.clone(),wire.clone()).await;
        rows_equal(&a,&replay,true);
        let retained = super::super::display_acquisition::received_after_expiry(root.root(), &r).unwrap();
        row_clocks_match_store(&root, &r, &retained, start..=Utc::now(), None);
        assert_eq!(a.bars.iter().map(|bar| (bar.candle.ts, bar.bar_observed_at)).collect::<Vec<_>>(),
            retained.bars.iter().map(|bar| (bar.candle.ts, bar.bar_observed_at)).collect::<Vec<_>>());
        assert_eq!(seen.lock().unwrap().len(),2,"finished never re-fetches");
        if market=="kr" { assert_eq!(*seen.lock().unwrap(),[("20261002".into(),"235959".into()),("20261002".into(),"151859".into())]); }
        else {
            assert_eq!(*seen.lock().unwrap(),[("".into(),"".into()),("151900".into(),"exact-key".into())]);
            let old_render=crate::ls_overseas_chart::desk::render_history_observation(&state,&r,
                wire.desk.clone().unwrap(),old_observation.clone().unwrap(),old.observation_check.clone()).await;
            let new_render=a.desk_chart_response.as_ref().unwrap();
            assert_eq!(old_render["candles"],new_render["candles"]);
            let flags=|v:&Value| v["chart_observation"]["sessions"].as_array().map(|s|s.iter().map(|s|
                (s["complete"].clone(),s["pagination_complete"].clone())).collect::<Vec<_>>());
            assert!(flags(&old_render).is_some_and(|s|!s.is_empty()));
            assert_eq!(flags(&old_render),flags(new_render));
            let candles=&a.desk_chart_response.as_ref().unwrap()["candles"];
            assert_eq!(candles.as_array().unwrap().len(),old_observation.as_ref().unwrap().candles.len());
            assert_eq!(old_observation.unwrap().end_signal,Some(crate::ls_rest::EndSignal::TrContN));
        }
        control::cancel(Json(consumer)).await.unwrap();
    }
    // Saved has all older rows; both reads must skip the previous trading day.
    let mut r=request("1m");r.from=r.to.pred_opt().unwrap();r.min_bars=1;
    discard(&root.path(&r.key)).unwrap();
    let mut seed=Fixture::new(vec![Ok(full(root.root(),&r))]);
    read(root.root(),&r,&mut seed).await.unwrap();
    let previous=load(&root.path(&r.key),&r.key).unwrap().unwrap();
    let saved=serde_json::to_vec(&previous).unwrap();
    discard(&root.path(&r.key)).unwrap();
    std::fs::write(root.path(&r.key),&saved).unwrap();
    seen.lock().unwrap().clear();
    let mut p=BrokerProvider {http:provider::PAGE_HTTP.clone(),gateway:base,coordinator:None,deadline:None};
    let start = Utc::now();
    let old=read(root.root(),&r,&mut p).await.unwrap();let old_query=seen.lock().unwrap().clone();
    row_clocks_match_store(&root, &r, &old, start..=Utc::now(), Some(&previous));
    discard(&root.path(&r.key)).unwrap();
    std::fs::write(root.path(&r.key),&saved).unwrap();seen.lock().unwrap().clear();
    let c=control("saved");let mut wire=input(&r,&control("server-saved"),&c);
    let start = Utc::now();
    let partial=call(state.clone(),wire.clone()).await;
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars.len(),
        serde_json::from_slice::<Saved>(&saved).unwrap().bars.len());
    continuation(&mut wire,&partial);let new=call(state,wire).await;
    row_clocks_match_store(&root, &r, &new, start..=Utc::now(), Some(&previous));
    rows_equal(&old,&new,false);assert_eq!(*seen.lock().unwrap(),old_query);
    assert_eq!(old_query.len(),2);assert!(old_query.iter().all(|q|q.0=="20261002"));
    control::cancel(Json(c)).await.unwrap();mock.abort();
}
#[tokio::test]
async fn first_minute_shared_cancel_expiry_and_capacity() {
    let _slots = acquire_test_slots(1).await;
    let root=FixtureRoot::new();let (base,seen,mode,sent,mock)=mock().await;
    let state=Arc::new(crate::state::EngineState {data_root:root.root().into(),gateway_internal_url:base,..Default::default()});
    let mut r=request("1m");r.from=r.to;r.min_bars=1;
    let server=control("shared-server");let a=control("a");let b=control("b");
    let mut wa=input(&r,&server,&a);let mut wb=input(&r,&server,&b);
    let pa=call(state.clone(),wa.clone()).await;let pb=call(state.clone(),wb.clone()).await;
    assert_eq!(pa.chart_acquisition.as_ref().unwrap().acquisition_id,pb.chart_acquisition.as_ref().unwrap().acquisition_id);
    assert_eq!(seen.lock().unwrap().len(),1);
    continuation(&mut wa,&pa);continuation(&mut wb,&pb);
    control::cancel(Json(a)).await.unwrap();
    assert!(api(State(state.clone()),Json(wa)).await.is_err());
    assert_eq!(seen.lock().unwrap().len(),1,"cancelled consumer sends nothing");
    let finished=call(state.clone(),wb).await;
    assert_eq!(finished.provider_calls,2);assert_eq!(seen.lock().unwrap().len(),2);
    control::cancel(Json(b)).await.unwrap();
    // Last idle consumer cancellation destroys the retained owned future.
    let server=control("last-server");let c=control("last");let mut wire=input(&r,&server,&c);
    let p=call(state.clone(),wire.clone()).await;continuation(&mut wire,&p);
    control::cancel(Json(server)).await.unwrap();let count=seen.lock().unwrap().len();
    assert!(api(State(state.clone()),Json(wire)).await.is_err());assert_eq!(seen.lock().unwrap().len(),count);
    // Cancellation ACK waits for the executing read and its owner permit.
    mode.store(2,Ordering::SeqCst);
    let c=control("executing");let mut wire=input(&r,&control("executing-server"),&c);
    let p=call(state.clone(),wire.clone()).await;continuation(&mut wire,&p);
    let before=seen.lock().unwrap().len();let started=state.clone();
    let running=tokio::spawn(async move {api(State(started),Json(wire)).await});
    while seen.lock().unwrap().len()==before { sent.notified().await; }
    control::cancel(Json(c)).await.unwrap();
    assert!(running.await.unwrap().is_err());
    assert_eq!(seen.lock().unwrap().len(),before+1);
    assert!(ownership::owner(root.root(),&r.key).unwrap().try_lock().is_ok(),"permit released before ACK");
    mode.store(0,Ordering::SeqCst);
    let c=control("expired");let mut wire=input(&r,&control("expiry-server"),&c);
    let p=call(state.clone(),wire.clone()).await;continuation(&mut wire,&p);
    tokio::time::pause();tokio::time::advance(std::time::Duration::from_secs(21)).await;
    let expired = call(state.clone(),wire).await;
    assert_eq!(expired.reason.as_deref(), Some("history_consumer_expired"));
    assert!(!expired.verified);
    assert_eq!(expired.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
        load(&root.path(&r.key), &r.key).unwrap().unwrap().bars);
    assert!(!expired.bars.is_empty());
    tokio::time::resume();
    // An oversized provider page is an explicit failure, never a truncated success.
    mode.store(1,Ordering::SeqCst);r.key.symbol="000660".into();
    let c=control("capacity");let wire=input(&r,&control("capacity-server"),&c);
    let failed=call(state,wire).await;
    assert_eq!(failed.chart_acquisition.as_ref().unwrap().state,"failed");
    assert_eq!(failed.reason.as_deref(),Some("display_acquisition_capacity"));
    assert!(!failed.verified && failed.bars.is_empty() && !root.path(&r.key).exists());
    control::cancel(Json(c)).await.unwrap();mock.abort();
}

#[test]
fn first_minute_floor_keeps_real_rows_and_indicator_eligibility() {
    use crate::{ls_rest::{OverseasCandle, OverseasChartFetch}, us_session_authority::DeskSessionWindow};
    // C2's same-session confirmed/final rows. Finished is transport completion;
    // no end signal means UC-5 remains disabled, independently of real rows.
    let rows: Vec<_>=(0..5).map(|i|OverseasCandle {ts:6000+i*60,open:100.0+i as f64,
        high:100.0+i as f64,low:100.0+i as f64,close:100.0+i as f64,volume:10.0,amount:0.0,
        local_date:"19700101".into(),local_time:format!("014{:1}00",i),trading_date:"1970-01-01".into(),session:Some("regular")}).collect();
    let fetch=OverseasChartFetch {candles:rows,first_page_requested_at:Some(6300),
        reached_floor:true,completed_at:Some(6301),..Default::default()};
    let w=DeskSessionWindow {trading_date:"1970-01-01".into(),session:"regular".into(),
        session_start_ts:6000,end_ts:6300,calendar_generation:"fixture".into(),slot_generation:"fixture".into()};
    let completion=crate::us_chart_observation::completion("AAPL",&w,&fetch);
    assert!(!completion.window.complete && !completion.window.pagination_complete);
    assert_eq!(completion.observed_one_minute_count,5);
    assert_eq!(fetch.candles.iter().map(|c|c.close).sum::<f64>()/5.0,102.0);
    // Official/MA array selection is W3's existing frontend function; core
    // neither nulls these five source rows nor grants UC-5 authority here.
    assert_eq!(fetch.candles.len(),5);
    // Both rows belong to the October 2 trading date before session filtering.
    let root = FixtureRoot::new();
    let mut r = request("1m"); r.from=r.to;
    r.key.market="us".into();r.key.axis="NAS".into();r.key.symbol="FRESH".into();r.key.session="all".into();
    let zero = |iso: &str| Candle::new(
        iso.parse::<DateTime<Utc>>().unwrap().timestamp(), 10.0, 10.0, 10.0, 10.0, 0.0,
    );
    let premarket = zero("2026-10-02T08:00:00Z"); // 04:00 EDT
    let daytime = zero("2026-10-02T00:00:00Z"); // 20:00 EDT on the previous local date
    assert_eq!(provider::bar_date(&r.key, daytime.ts).unwrap(), r.to);
    let input = Batch {bars:[(premarket.ts,premarket), (daytime.ts,daytime)].into(),..Default::default()};
    let mut batch = input.clone();
    provider::normalize(root.root(), &r, &mut batch).unwrap();
    assert_eq!(batch.bars.into_values().collect::<Vec<_>>(), [premarket]);

    r.key.session = "daytime".into();
    r.from = r.from.pred_opt().unwrap(); // This explicit scope uses ET local dates.
    r.to = r.from;
    let mut batch = input;
    provider::normalize(root.root(), &r, &mut batch).unwrap();
    assert_eq!(batch.bars.into_values().collect::<Vec<_>>(), [daytime]);
}

#[tokio::test]
async fn degate_partial_five_rows_survive_followup_failure() {
    let _slots = acquire_test_slots(1).await;
    let root = FixtureRoot::new();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        |Query(q): Query<HashMap<String, String>>| async move {
            if q["time"] != "235959" { return (StatusCode::BAD_GATEWAY, Json(json!({}))); }
            (StatusCode::OK, Json(json!({"rt_cd":"0", "output2":(0..5).rev().map(|i| {
                let price = (i+1)*10;
                json!({"stck_bsop_date":"20261002", "stck_cntg_hour":format!("090{i}00"),
                    "stck_oprc":price, "stck_hgpr":price, "stck_lwpr":price,
                    "stck_prpr":price, "cntg_vol":i+1})
            }).collect::<Vec<_>>()})))
        })).route("/v2/execute", post(|Json(v): Json<Value>| async move {
            if v["body"]["g3203InBlock"]["cts_time"] != "" {
                return (StatusCode::BAD_GATEWAY, Json(json!({})));
            }
            (StatusCode::OK, Json(json!({"status":200,"attempts":1,"result":"success","outcome_unknown":false,"error":null,
                "headers":{"tr_cont":"Y","tr_cont_key":"next"},"payload":{"rsp_cd":"00000",
                "g3203OutBlock":{"cts_date":"20261002","cts_time":"093100"},
                "g3203OutBlock1":(0..5).rev().map(|i| { let price=(i+1)*10;
                    json!({"date":"20261002","loctime":format!("093{}00",i+1),"open":price,
                        "high":price,"low":price,"close":price,"exevol":i+1}) }).collect::<Vec<_>>()}})))
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let state = Arc::new(crate::state::EngineState {data_root:root.root().into(),
        gateway_internal_url:format!("http://{}",listener.local_addr().unwrap()), ..Default::default()});
    let server = tokio::spawn(async move {axum::serve(listener, app).await.unwrap()});
    let coordinator = crate::ls_coordinator::Client::test_fixture(state.gateway_internal_url.clone());
    std::fs::remove_file(std::path::Path::new(root.root()).join("shared/wts-calendar.json")).unwrap();
    for market in ["kr", "us"] {
    let mut r = request("1m"); r.from=r.to; r.min_bars=1;
    if market == "us" { r.key.market="us".into(); r.key.axis="NAS".into(); r.key.symbol="FRESH".into(); r.key.session="all".into(); }
    r.as_of="2026-10-02T00:05:30Z".parse().unwrap();
    let c = control("five-rows");
    if market == "us" { r.as_of="2026-10-02T13:35:30Z".parse().unwrap(); }
    let mut wire=input(&r, &control("five-rows-server"), &c);
    if let Some(desk) = wire.desk.as_mut() { desk.include_today = true; }
    let partial = provider::TEST_COORDINATOR.scope(coordinator.clone(), call(state.clone(), wire.clone())).await;
    assert_eq!(partial.chart_acquisition.as_ref().unwrap().state, "partial");
    let wanted = (0..5).map(|i| Candle::new((if market == "kr" {1790899200} else {1790947800})+i*60,
        ((i+1)*10) as f64, ((i+1)*10) as f64, ((i+1)*10) as f64, ((i+1)*10) as f64, (i+1) as f64)).collect::<Vec<_>>();
    assert_eq!(partial.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), wanted);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, wanted);
    // Check the failure transition itself before a later disk read can restore rows.
    let rejected = partial.clone().fail(Health::QueryFailed, "provider_query_failed");
    assert!(!rejected.verified);
    assert_eq!(rejected.bars.len(), 5);
    assert_eq!(rejected.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), wanted);
    continuation(&mut wire, &partial);
    let failed = provider::TEST_COORDINATOR.scope(coordinator.clone(), call(state.clone(), wire)).await;
    assert_eq!(failed.chart_acquisition.as_ref().unwrap().state, "failed");
    assert_eq!(failed.reason.as_deref(), Some("provider_query_failed"));
    assert!(!failed.verified);
    assert_eq!(failed.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), wanted);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, wanted);
    let prices = failed.bars.iter().map(|b| b.candle.close).collect::<Vec<_>>();
    assert_eq!(crate::indicators::sma(&prices, 5)[4], 30.0);
    if market == "kr" {
    let mut batch = Batch {bars:wanted.iter().map(|c| (c.ts,*c)).collect(), ..Default::default()};
    r.key.timeframe="3m".into(); provider::normalize(root.root(), &r, &mut batch).unwrap();
    assert_eq!(batch.bars.values().copied().collect::<Vec<_>>(), vec![
        Candle::new(wanted[0].ts,10.0,30.0,10.0,30.0,6.0),
        Candle::new(wanted[3].ts,40.0,50.0,40.0,50.0,9.0)]);
    assert_eq!(observed_bar(&r, batch.bars[&wanted[3].ts]).unwrap().state, PeriodState::Forming);
    }
    control::cancel(Json(c)).await.unwrap();
    }
    server.abort();
}
