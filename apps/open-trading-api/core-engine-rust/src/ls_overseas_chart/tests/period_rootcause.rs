use super::*;

fn engine(root: &std::path::Path, url: &str) -> Arc<EngineState> {
    Arc::new(EngineState {
        candles:crate::candle::CandleStore::new(),fundamentals:crate::fundamentals::FundamentalsStore::new(),
        http:reqwest::Client::new(),auth:None,ls_auth:Some(crate::ls_rest::LsAuth::test_fixture_at(url)),
        data_root:root.to_string_lossy().into(),gateway_internal_url:"http://127.0.0.1:1".into(),
        context_service_url:"http://127.0.0.1:1".into(),realtime_hub:crate::ws::RealtimeHub::new(),
        watch_bot:crate::watch_bot::WatchBotManager::default(),
    })
}

#[tokio::test]
async fn period_rootcause_trading_date_is_the_sent_provider_bound() {
    let received=Arc::new(std::sync::Mutex::new(Vec::<String>::new()));let seen=received.clone();
    let app=axum::Router::new().route("/v2/execute",axum::routing::post(move |Json(v):Json<Value>| {
        let edate=v["body"]["g3204InBlock"]["edate"].as_str().unwrap().to_owned();
        seen.lock().unwrap().push(edate.clone());
        async move {Json(json!({"status":200,"headers":{"tr_cont":"N"},"attempts":1,"result":"success","outcome_unknown":false,
            "payload":{"rsp_cd":"00000","g3204OutBlock":{"cts_date":""},"g3204OutBlock1":[
                {"date":edate,"open":100,"high":102,"low":99,"close":101,"volume":0}]}}))}
    }));
    let listener=tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();let url=format!("http://{}",listener.local_addr().unwrap());
    let server=tokio::spawn(async move{axum::serve(listener,app).await.unwrap()});
    let root=std::env::temp_dir().join(format!("period-rootcause-bound-{}",std::process::id()));let state=engine(&root,&url);
    for (date,time,expected) in [
        ("20261111","195900","20261111"),("20261111","200000","20261112"),
        ("20261111","235900","20261112"),("20261112","000000","20261112"),
        ("20261113","200000","20261114"),("20261115","200000","20261116"),
        ("20261125","200000","20261126"),
    ] {
        let at=us_session::local_yyyymmdd_hhmmss_to_epoch(date,time);
        let end=us_session::trading_date_yyyymmdd(at);assert_eq!(end,expected);
        let to=chrono::NaiveDate::parse_from_str(&end,"%Y%m%d").unwrap();
        let request=crate::history_cache::Request{key:crate::history_cache::Key{market:"us".into(),axis:"NAS".into(),symbol:"BOUND".into(),timeframe:"W".into(),adjusted:true,session:"regular".into()},
            from:to-chrono::Duration::days(10),to,as_of:chrono::DateTime::from_timestamp(at,0).unwrap(),min_bars:1};
        let fetched=crate::history_cache::fetch_period_observation(&state,&request,2,std::time::Duration::from_secs(2)).await.unwrap();
        assert_eq!(fetched.candles.len(),1);assert_eq!(received.lock().unwrap().last().unwrap(),expected);
        // Same function feeds the desk's as_of path; exclude the current trading day.
        let past=minute_range_plan(&end,1,false,at).unwrap();
        assert!(past.to<to);
    }
    server.abort();
}

#[tokio::test]
async fn period_rootcause_default_501_weeks_and_capped_500_prefix_survive() {
    let _serial=lock_chart_cache();reset_cache_for_test();
    let end=chrono::NaiveDate::parse_from_str(&us_session::trading_date_yyyymmdd(chrono::Utc::now().timestamp()),"%Y%m%d").unwrap();
    let calls=Arc::new(std::sync::Mutex::new(Vec::<Value>::new()));let seen=calls.clone();
    let app=axum::Router::new().route("/v2/execute",axum::routing::post(move |Json(v):Json<Value>| {
        seen.lock().unwrap().push(v.clone());
        async move {
            let input=&v["body"]["g3204InBlock"];
            let asked=input["edate"].as_str().unwrap();
            let rejected=asked!=end.format("%Y%m%d").to_string();
            let tail=input["cts_date"]!="";
            let rows:Vec<_>=(if tail{500..501}else{0..500}).map(|i|json!({"date":(end-chrono::Duration::days(i*7)).format("%Y%m%d").to_string(),
                "open":100,"high":102,"low":99,"close":101,"volume":0})).collect();
            Json(json!({"status":if rejected{500}else{200},"headers":{"tr_cont":if tail{"N"}else{"Y"}},"attempts":1,"result":"success","outcome_unknown":false,
                "payload":if rejected{json!({"rsp_cd":"IGW50008","rsp_msg":"GW라우팅 중 오류가 발생했습니다"})}
                else{json!({"rsp_cd":"00000","g3204OutBlock":{"cts_date":(end-chrono::Duration::days(499*7)).format("%Y%m%d").to_string(),"cts_info":"next"},"g3204OutBlock1":rows})}}))
        }
    }));
    let listener=tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();let url=format!("http://{}",listener.local_addr().unwrap());
    let server=tokio::spawn(async move{axum::serve(listener,app).await.unwrap()});
    let root=std::env::temp_dir().join(format!("period-rootcause-pages-{}",std::process::id()));let state=engine(&root,&url);
    let mut query=forming_query("W",None,Some("NAS"));query.days=None;query.include_today=Some("true".into());query.validation=None;
    let Json(body)=ls_overseas_candles(State(state.clone()),Path("WEEKROOT".into()),Query(query)).await.unwrap();
    assert_eq!(body["count"],501,"{body}");assert_eq!(body["truncated"],false);
    assert_eq!(body["candles"].as_array().unwrap().last().unwrap()["local_date"],end.format("%Y%m%d").to_string());
    assert_eq!(calls.lock().unwrap().len(),2);
    let request=crate::history_cache::Request{key:crate::history_cache::Key{market:"us".into(),axis:"NAS".into(),symbol:"WEEKROOT".into(),timeframe:"W".into(),adjusted:true,session:"regular".into()},
        from:end-chrono::Duration::days(3500),to:end,as_of:chrono::Utc::now(),min_bars:1};
    let capped=crate::history_cache::fetch_period_observation(&state,&request,1,std::time::Duration::from_secs(2)).await.unwrap();
    assert_eq!(capped.candles.len(),500);assert!(capped.truncated);assert!(capped.end_signal.is_none());
    assert_eq!(calls.lock().unwrap().len(),3);
    // Deliberately wrong prior date reproduces the provider's 500; real errors remain errors.
    let mut wrong=request;wrong.to=end.pred_opt().unwrap();
    assert!(crate::history_cache::fetch_period_observation(&state,&wrong,2,std::time::Duration::from_secs(2)).await.is_err());
    server.abort();reset_cache_for_test();
}
