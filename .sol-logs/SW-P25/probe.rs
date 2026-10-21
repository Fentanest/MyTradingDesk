use super::*;
use chrono::{Datelike, NaiveDate, Utc};
use crate::graph_runtime::model::build_plan_from_strategy;

#[tokio::test]
async fn daily_finality_live_and_replay() {
    let _guard = crate::history_cache::lock_owner_tests();
    let root = std::env::temp_dir().join("sw-p25-synthetic");
    std::fs::create_dir_all(&root).unwrap();
    let today = NaiveDate::from_ymd_opt(2026, 10, 2).unwrap();
    let mut entries = Vec::new();
    let mut rows = Vec::new();
    let mut date = today - chrono::Duration::days(400);
    while date <= today {
        if date.weekday().num_days_from_monday() < 5 {
            entries.push(crate::candle_expectations::tests::ordinary("kr", "krx", date));
            let price = if date == today {200.0} else {100.0};
            rows.push(serde_json::json!({"stck_bsop_date":date.format("%Y%m%d").to_string(),
                "stck_oprc":price,"stck_hgpr":price,"stck_lwpr":price,"stck_clpr":price,"acml_vol":1000,
                "bstp_nmix_oprc":price,"bstp_nmix_hgpr":price,"bstp_nmix_lwpr":price,"bstp_nmix_prpr":price}));
        } else {
            entries.push(crate::candle_expectations::tests::entry("kr", "krx", date,
                crate::candle_expectations::CalendarState::ConfirmedClosed));
        }
        date = date.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root, entries);
    let app = axum::Router::new().route("/internal/candle-ingestion/history-cache/:symbol", axum::routing::get(
        move |axum::extract::Query(q): axum::extract::Query<HashMap<String,String>>| {
            let rows = rows.clone();
            async move {
                let selected: Vec<_> = rows.into_iter().filter(|r| {
                    let date=r["stck_bsop_date"].as_str().unwrap();
                    date >= q["from"].as_str() && date <= q["to"].as_str()
                }).collect();
                axum::Json(serde_json::json!({"rt_cd":"0","output2":selected}))
            }
        }));
    let listener=tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url=format!("http://{}",listener.local_addr().unwrap());
    let server=tokio::spawn(async move {axum::serve(listener,app).await.unwrap()});
    let state=crate::series_fetch::tests::n7f_test_state(&root,&url);
    let today_ts=today.and_hms_opt(0,0,0).unwrap().and_utc().timestamp();
    for target in ["self", "kospi"] {
        let yaml=format!("metadata:\n  name: SW-P25\nstrategy:\n  id: sw_p25\n  indicators:\n    - id: sma\n      alias: average\n      params: {{period: 1}}\n  entry:\n    conditions:\n      - indicator: average\n        operator: greater_than\n        value: 150\n        series_target: {target}\n        series_timeframe: 1d\n        candle_reference: last_closed\n");
        let plan=build_plan_from_strategy(&crate::parser::parse_yaml_str(&yaml).unwrap(),&BTreeMap::new()).unwrap().unwrap();
        let key=RuntimeSeriesRef::new(target,"1d");
        let row=WatchBotStockRuntime {graph_state:BTreeMap::from([("position_state".into(),serde_json::json!("flat"))]),..Default::default()};
        let mut prior_context=None;
        for clock in ["15:00:00", "16:09:59", "16:10:00"] {
            let now:chrono::DateTime<Utc>=format!("2026-10-02T{clock}+09:00").parse().unwrap();
            let closed=clock=="16:10:00";
            let base:Vec<_>=(0..3).map(|i|Candle::new(now.timestamp()-(2-i)*900,50.,50.,50.,50.,1000.)).collect();
            let response=crate::watch_bot::history::fetch(&state,"005930",target,"1d","J",now,2,None).await.unwrap();
            let bar=response.bars.iter().find(|b|b.candle.ts==today_ts).expect("provider tail reaches cache");
            println!("SW-P25 {target} {clock}: cache={:?}, settlement={}",bar.state,bar.settlement_at);
            assert_eq!(bar.state==crate::candle_expectations::PeriodState::Closed,closed);
            let ctx=crate::watch_bot::history::context(&state,crate::series_fetch::RuntimeSeriesContextRequest {
                plan:&plan,symbol:"005930",base_timeframe:"15m",base_candles:&base,market_session:Some("J"),feed_batch:None,now
            },None).await.unwrap();
            assert_eq!(ctx.series[&key].last().unwrap().close,if closed {200.} else {100.},"last_closed {target} {clock}");
            let signal=evaluate_graph_plan_with_context(&plan,&row,&base,Some(&ctx),&BTreeMap::new()).unwrap();
            assert_eq!(matches!(signal.action,Action::Buy),closed,"signal {target} {clock}: {:?}",signal);
            if clock=="15:00:00" {
                prior_context=Some((base.clone(),ctx.clone()));
                let mut forming=plan.clone();
                forming.nodes.get_mut("legacy_entry_condition_1").unwrap().data.insert("candle_reference".into(),serde_json::json!("forming"));
                let ctx=crate::watch_bot::history::context(&state,crate::series_fetch::RuntimeSeriesContextRequest {
                    plan:&forming,symbol:"005930",base_timeframe:"15m",base_candles:&base,market_session:Some("J"),feed_batch:None,now
                },None).await.unwrap();
                assert_eq!(ctx.series[&key].last().unwrap().close,200.);
                assert!(matches!(evaluate_graph_plan_with_context(&forming,&row,&base,Some(&ctx),&BTreeMap::new()).unwrap().action,Action::Buy));
            }
            if closed {
                let (past_base,past_context)=prior_context.as_ref().unwrap();
                let mut cache=build_replay_indicator_cache(&plan,past_base,Some(&ctx));
                let replay=evaluate_graph_plan_with_prepared_cache(&plan,&row,past_base,Some(&ctx),&BTreeMap::new(),cache.for_prefix(&plan,past_base,Some(&ctx))).unwrap();
                let live=evaluate_graph_plan_with_context(&plan,&row,past_base,Some(past_context),&BTreeMap::new()).unwrap();
                println!("SW-P25 {target} historical 15:00: live={:?}, Rust preview replay={:?}",live.action,replay.action);
                // Diagnostic: freezes the observed discrepancy, not approval of lookahead.
                assert!(matches!(live.action,Action::Hold));
                assert!(matches!(replay.action,Action::Buy));
            }
        }
    }
    server.abort(); let _=server.await;
    std::fs::remove_dir_all(root).unwrap();
}
