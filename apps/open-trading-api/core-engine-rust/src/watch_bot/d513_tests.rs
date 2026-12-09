//! D513 — 미장 일봉 신호 시점 2모드와 주문 안전 경계.
use super::*;
use crate::history_cache::UsDailySignalTiming;
use crate::watch_bot::model::{UpsertWatchBotJobRequest, WatchBotJobConfig};

fn utc(value: &str) -> chrono::DateTime<Utc> {
    value.parse().unwrap()
}
fn day(value: &str) -> i64 {
    utc(value).timestamp()
}
fn daily_key() -> crate::history_cache::Key {
    crate::history_cache::Key {
        market: "us".into(),
        axis: "NAS".into(),
        symbol: "AAPL".into(),
        timeframe: "D".into(),
        adjusted: true,
        session: "regular".into(),
    }
}
fn row(ts: i64, close: f64) -> crate::candle::Candle {
    crate::candle::Candle::new(ts, close, close + 1.0, close - 1.0, close, 10.0)
}

#[test]
fn config_deserializes_missing_timing_to_after_settlement_and_rejects_unknown_api_value() {
    let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id": "d513", "name": "d513", "strategy_name": "x"
    }))
    .unwrap();
    assert_eq!(config.us_daily_signal_timing, UsDailySignalTiming::AfterSettlement);
    let saved: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id": "d513", "name": "d513", "strategy_name": "x",
        "us_daily_signal_timing": "at_market_close"
    }))
    .unwrap();
    assert_eq!(saved.us_daily_signal_timing, UsDailySignalTiming::AtMarketClose);

    let request = |timing: Option<&str>| -> UpsertWatchBotJobRequest {
        let mut value = serde_json::json!({
            "name": "d513", "strategy_id": "sma", "strategy_name": "sma",
            "stocks": [{"code": "005930"}], "signal_timeframe": "1d",
            "market_session": "J", "execution_provider": "kis"
        });
        if let Some(timing) = timing {
            value["us_daily_signal_timing"] = serde_json::json!(timing);
        }
        serde_json::from_value(value).unwrap()
    };
    let mut unknown = request(Some("midnight"));
    assert!(api::normalize_upsert_request(&mut unknown, "prod", "live-order").is_err());
    let mut default = request(None);
    api::normalize_upsert_request(&mut default, "prod", "live-order").unwrap();
    assert_eq!(default.us_daily_signal_timing.as_deref(), Some("after_settlement"));
    let mut close = request(Some("at_market_close"));
    api::normalize_upsert_request(&mut close, "prod", "live-order").unwrap();
    assert_eq!(close.us_daily_signal_timing.as_deref(), Some("at_market_close"));
}

#[test]
fn us_daily_closed_prefix_uses_receipt_and_1d_auxiliary_waits_for_settlement() {
    let key = daily_key();
    let mon = day("2026-12-07T00:00:00Z");
    let candles = [row(mon, 100.0)];
    let at_market_close = utc("2026-12-08T01:06:00Z"); // Mon 20:06 ET
    let partial = utc("2026-12-07T21:05:00Z"); // Mon 16:05 ET
    let after_open = utc("2026-12-08T14:35:00Z"); // Tue 09:35 ET
    let clocks = |observed: chrono::DateTime<Utc>| {
        [(mon, observed.timestamp_millis())].into()
    };
    assert_eq!(
        history::closed_prefix_len_with_timing(
            &key, &candles, Some(&clocks(partial)), at_market_close,
            UsDailySignalTiming::AfterSettlement,
        ).unwrap(),
        0,
        "Mon 1d part-volume row is not a closed bar before Tue 09:30 ET",
    );
    assert_eq!(
        history::closed_prefix_len_with_timing(
            &key, &candles, Some(&clocks(partial)), at_market_close,
            UsDailySignalTiming::AtMarketClose,
        ).unwrap(),
        1,
        "at_market_close keeps ET 16:00 evaluation",
    );
    assert_eq!(
        history::closed_prefix_len_with_timing(
            &key, &candles, Some(&clocks(partial)), after_open,
            UsDailySignalTiming::AfterSettlement,
        ).unwrap(),
        0,
        "receipt at Mon 16:05 is before Tue 09:30 settlement",
    );
    assert_eq!(
        history::closed_prefix_len_with_timing(
            &key, &candles, Some(&clocks(utc("2026-12-08T14:31:00Z"))), after_open,
            UsDailySignalTiming::AfterSettlement,
        ).unwrap(),
        1,
        "settled re-receipt closes the bar",
    );

    // 5m strategy with a 1d auxiliary series: same Mon bar inclusion rule.
    let base = utc("2026-12-08T01:30:00Z"); // Mon 20:30 ET
    let aux_candles = [row(mon, 100.0)];
    let aux_clocks = clocks(partial);
    assert_eq!(
        history::closed_prefix_len_with_timing(
            &key, &aux_candles, Some(&aux_clocks), base,
            UsDailySignalTiming::AfterSettlement,
        ).unwrap(),
        0,
    );
    assert_eq!(
        history::closed_prefix_len_with_timing(
            &key, &aux_candles, Some(&aux_clocks), base,
            UsDailySignalTiming::AtMarketClose,
        ).unwrap(),
        1,
    );
}

#[test]
fn kr_daily_timing_is_unchanged() {
    let mut key = daily_key();
    key.market = "kr".into();
    key.axis = "J".into();
    key.symbol = "005930".into();
    key.session = "J".into();
    let bar = day("2026-12-04T00:00:00Z");
    let boundary = crate::history_cache::bar_timing(&key, bar).unwrap().1;
    let candles = [row(bar, 100.0)];
    let before: crate::watch_bot::order_candle_guard::RowClocks =
        [(bar, (boundary - 1) * 1000)].into();
    let after: crate::watch_bot::order_candle_guard::RowClocks =
        [(bar, boundary * 1000)].into();
    let now = chrono::DateTime::from_timestamp(boundary, 0).unwrap();
    assert_eq!(
        history::closed_prefix_len_with_timing(
            &key, &candles, Some(&before), now, UsDailySignalTiming::AtMarketClose,
        ).unwrap(),
        0,
    );
    assert_eq!(
        history::closed_prefix_len_with_timing(
            &key, &candles, Some(&after), now, UsDailySignalTiming::AtMarketClose,
        ).unwrap(),
        1,
    );
}

fn guard_root() -> crate::test_temp::TestTempDir {
    let test_temp = crate::test_temp::TestTempDir::new("d513-guard");
    let path = test_temp.path();
    let mut entries = Vec::new();
    for date in [
        "2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04",
        "2026-12-07", "2026-12-08", "2026-12-09",
    ] {
        let date = chrono::NaiveDate::parse_from_str(date, "%Y-%m-%d").unwrap();
        entries.push(crate::candle_expectations::tests::ordinary("kr", "krx", date));
        entries.push(crate::candle_expectations::tests::ordinary("us", "regular", date));
    }
    crate::wts_calendar::write_fixture(path, entries);
    let master = crate::us_master::catalog_path(path.to_str().unwrap());
    std::fs::create_dir_all(master.parent().unwrap()).unwrap();
    std::fs::write(master, serde_json::to_vec(&serde_json::json!({
        "synced_at":"2026-12-01T00:00:00Z", "sources":[], "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
        "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
            "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
            "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
            "exchcd":"82","eligible":true}]
    })).unwrap()).unwrap();
    test_temp
}

#[test]
fn order_guard_after_settlement_rejects_pre_settlement_receipt() {
    let test_temp = guard_root();
    let root = test_temp.path().to_str().unwrap();
    let mon = day("2026-12-07T00:00:00Z");
    let at = utc("2026-12-08T14:35:00Z"); // Tue 09:35 ET
    let early = utc("2026-12-07T21:05:00Z"); // Mon 16:05 ET
    let late = utc("2026-12-08T14:31:00Z");
    let mut input = order_candle_guard::Inputs::primary("D", &[row(mon, 100.0)], Ok(()))
        .with_us_daily_signal_timing(UsDailySignalTiming::AfterSettlement);
    input.set_primary_clocks([(mon, early.timestamp_millis())].into());
    let error = input.check(root, "AAPL", "regular", at).unwrap_err();
    assert!(error.contains("미국 일봉 야간 정산 전 부분 거래량 봉"), "{error}");
    input.set_primary_clocks([(mon, late.timestamp_millis())].into());
    input.check(root, "AAPL", "regular", at).unwrap();

    let close_at = utc("2026-12-07T21:05:00Z"); // Mon 16:05 ET
    let mut close = order_candle_guard::Inputs::primary("D", &[row(mon, 100.0)], Ok(()))
        .with_us_daily_signal_timing(UsDailySignalTiming::AtMarketClose);
    close.set_primary_clocks([(mon, early.timestamp_millis())].into());
    close.check(root, "AAPL", "regular", close_at).unwrap();
}

#[tokio::test]
async fn unknown_us_daily_timing_is_http_400_fail_closed() {
    use axum::extract::State;
    use axum::Json;
    let temp = crate::test_temp::TestTempDir::new("d513-http");
    let state = std::sync::Arc::new(EngineState {
        data_root: temp.path().to_string_lossy().into(),
        ..Default::default()
    });
    let request: UpsertWatchBotJobRequest = serde_json::from_value(serde_json::json!({
        "user_id": "u", "mode": "prod", "workspace_kind": "dry-run",
        "name": "d513", "strategy_id": "sma", "strategy_name": "sma",
        "stocks": [{"code": "AAPL", "exchange": "NAS"}],
        "signal_timeframe": "1d", "market_session": "regular",
        "execution_provider": "ls", "us_daily_signal_timing": "midnight"
    }))
    .unwrap();
    let (status, body) = crate::watch_bot_api::auto_trading_upsert_job(
        State(state),
        Json(request),
    )
    .await
    .unwrap_err();
    assert_eq!(status, axum::http::StatusCode::BAD_REQUEST);
    assert!(body.0["message"].as_str().unwrap().contains("미장 일봉 신호 시점"));
}

fn aux_plan() -> crate::graph_runtime::model::RuntimeGraphPlan {
    let mut data = serde_json::Map::new();
    data.insert("indicator_id".into(), serde_json::json!("sma"));
    data.insert("series_target".into(), serde_json::json!("self"));
    data.insert("series_timeframe".into(), serde_json::json!("1d"));
    data.insert("params".into(), serde_json::json!({"period": 1}));
    let node = crate::graph_runtime::model::RuntimeGraphNode {
        id: "aux".into(),
        kind: "indicator".into(),
        title: "aux".into(),
        data,
    };
    crate::graph_runtime::model::RuntimeGraphPlan {
        entrypoints: vec![],
        params: Default::default(),
        state_defaults: Default::default(),
        risk: Default::default(),
        position_sizing: None,
        nodes: [("aux".into(), node)].into(),
        incoming: Default::default(),
        outgoing: Default::default(),
    }
}

fn seed_legacy_us_daily(root: &std::path::Path, now: chrono::DateTime<Utc>) {
    let key = history::coordinate(root.to_str().unwrap(), "AAPL", "self", "1d", "regular").unwrap();
    let id = crate::calendar_contract::hash(&serde_json::to_vec(&key).unwrap());
    let dir = root.join("history-cache");
    std::fs::create_dir_all(&dir).unwrap();
    let fri = day("2026-12-04T00:00:00Z");
    let mon = day("2026-12-07T00:00:00Z");
    let saved = serde_json::json!({
        "key": key,
        "bars": [
            {"ts": fri, "open": 100.0, "high": 101.0, "low": 99.0, "close": 100.0, "volume": 10.0},
            {"ts": mon, "open": 101.0, "high": 102.0, "low": 100.0, "close": 101.0, "volume": 1.0}
        ],
        "covered_from": now.date_naive().checked_sub_days(chrono::Days::new(400)),
        "first_supplied_ts": fri,
        "krx_finality_version": 0,
        "received_at": {
            fri.to_string(): "2026-12-07T15:00:00Z",
            mon.to_string(): "2026-12-07T21:05:00Z"
        }
    });
    std::fs::write(dir.join(format!("{id}.json")), serde_json::to_vec(&saved).unwrap()).unwrap();
}

#[tokio::test]
async fn actual_context_drops_partial_us_1d_aux_after_settlement_only() {
    use axum::{routing::post, Json, Router};
    async fn run(timing: UsDailySignalTiming) -> Vec<i64> {
        let test_temp = guard_root();
        let root = test_temp.path().to_path_buf();
        let now = utc("2026-12-08T01:30:00Z"); // Mon 20:30 ET
        seed_legacy_us_daily(&root, now);
        let app = Router::new().route(
            "/v2/execute",
            post(|Json(_): Json<serde_json::Value>| async move {
                Json(serde_json::json!({
                    "status": 200, "headers": {"tr_cont": "N"}, "attempts": 1,
                    "result": "success", "outcome_unknown": false,
                    "payload": {"rsp_cd": "00000", "g3204OutBlock": {"cts_date": "", "s_time": "093000", "e_time": "160000", "timediff": "-14"},
                        "g3204OutBlock1": [{"date": "20261204", "open": 100, "high": 101, "low": 99, "close": 100, "volume": 10}]}
                }))
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let state = std::sync::Arc::new(EngineState {
            data_root: root.to_string_lossy().into(),
            ls_auth: Some(crate::ls_rest::LsAuth::test_fixture_at(&url)),
            ..Default::default()
        });
        let plan = aux_plan();
        let base = vec![
            crate::candle::Candle::new(day("2026-12-08T01:25:00Z"), 100.0, 101.0, 99.0, 100.0, 10.0),
        ];
        let context = history::context(
            &state,
            crate::series_fetch::RuntimeSeriesContextRequest {
                plan: &plan,
                symbol: "AAPL",
                base_timeframe: "5m",
                base_candles: &base,
                market_session: Some("regular"),
                feed_batch: None,
                now,
                us_daily_signal_timing: timing,
                base_clocks: None,
            },
            None,
            None,
        ).await.unwrap();
        let aux = &context.series[&crate::graph_runtime::model::RuntimeSeriesRef::new("self", "1d")];
        let result = aux.iter().map(|c| c.ts).collect();
        server.abort();
        result
    }
    assert_eq!(
        run(UsDailySignalTiming::AfterSettlement).await,
        [day("2026-12-04T00:00:00Z")]
    );
    assert_eq!(
        run(UsDailySignalTiming::AtMarketClose).await,
        [day("2026-12-04T00:00:00Z"), day("2026-12-07T00:00:00Z")]
    );
}

#[tokio::test]
async fn context_after_settlement_with_zero_closed_aux_returns_explicit_error() {
    use axum::{routing::post, Json, Router};
    let test_temp = guard_root();
    let root = test_temp.path().to_path_buf();
    let now = utc("2026-12-08T01:30:00Z");
    let key = history::coordinate(root.to_str().unwrap(), "AAPL", "self", "1d", "regular").unwrap();
    let id = crate::calendar_contract::hash(&serde_json::to_vec(&key).unwrap());
    let mon = day("2026-12-07T00:00:00Z");
    std::fs::create_dir_all(root.join("history-cache")).unwrap();
    std::fs::write(
        root.join("history-cache").join(format!("{id}.json")),
        serde_json::to_vec(&serde_json::json!({
            "key": key,
            "bars": [{"ts": mon, "open": 101.0, "high": 102.0, "low": 100.0, "close": 101.0, "volume": 1.0}],
            "covered_from": now.date_naive().checked_sub_days(chrono::Days::new(400)),
            "first_supplied_ts": mon,
            "krx_finality_version": 0,
            "received_at": {mon.to_string(): "2026-12-07T21:05:00Z"}
        })).unwrap(),
    ).unwrap();
    let app = Router::new().route(
        "/v2/execute",
        post(|Json(_): Json<serde_json::Value>| async move {
            Json(serde_json::json!({
                "status": 200, "headers": {"tr_cont": "N"}, "attempts": 1,
                "result": "success", "outcome_unknown": false,
                "payload": {"rsp_cd": "00000", "g3204OutBlock": {"cts_date": ""},
                    "g3204OutBlock1": []}
            }))
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = std::sync::Arc::new(EngineState {
        data_root: root.to_string_lossy().into(),
        ls_auth: Some(crate::ls_rest::LsAuth::test_fixture_at(&url)),
        ..Default::default()
    });
    let plan = aux_plan();
    let base = vec![crate::candle::Candle::new(day("2026-12-08T01:25:00Z"), 100.0, 101.0, 99.0, 100.0, 10.0)];
    let error = history::context(
        &state,
        crate::series_fetch::RuntimeSeriesContextRequest {
            plan: &plan,
            symbol: "AAPL",
            base_timeframe: "5m",
            base_candles: &base,
            market_session: Some("regular"),
            feed_batch: None,
            now,
            us_daily_signal_timing: UsDailySignalTiming::AfterSettlement,
            base_clocks: None,
        },
        None,
        None,
    ).await.unwrap_err();
    assert_eq!(error, "필요한 확정 봉이 아직 없습니다");
    server.abort();
}

#[test]
fn preview_visibility_shifts_us_daily_by_selected_timing() {
    use std::collections::HashMap;
    let test_temp = guard_root();
    let root = test_temp.path().to_str().unwrap();
    let now = utc("2026-12-08T01:30:00Z");
    let plan = aux_plan();
    let reference = crate::graph_runtime::model::RuntimeSeriesRef::new("self", "1d");
    let mon = day("2026-12-07T00:00:00Z");
    let context = crate::graph_runtime::model::RuntimeSeriesContext {
        base_timeframe: "1d".into(),
        series: HashMap::from([(reference.clone(), vec![row(mon, 100.0)])]),
        benchmarks: HashMap::new(),
        benchmark_errors: HashMap::new(),
    };
    let after = history::preview_visibility(
        root, "AAPL", "regular", now, &plan, &[], &context,
        UsDailySignalTiming::AfterSettlement,
    ).unwrap().1;
    assert_eq!(after.series[&reference][0].ts, day("2026-12-08T14:30:00Z"));
    let close = history::preview_visibility(
        root, "AAPL", "regular", now, &plan, &[], &context,
        UsDailySignalTiming::AtMarketClose,
    ).unwrap().1;
    assert_eq!(close.series[&reference][0].ts, day("2026-12-07T21:00:00Z"));
}
