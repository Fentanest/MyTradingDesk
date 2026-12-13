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
        Json(serde_json::to_value(request).unwrap()),
    )
    .await
    .unwrap_err();
    assert_eq!(status, axum::http::StatusCode::BAD_REQUEST);
    assert!(body.0["message"].as_str().unwrap().contains("미장 일봉 신호 시점"));
}

#[tokio::test]
async fn unknown_upsert_field_is_http_4xx_not_500() {
    use axum::extract::State;
    use axum::Json;
    let temp = crate::test_temp::TestTempDir::new("upsert-unknown-field");
    let state = std::sync::Arc::new(EngineState {
        data_root: temp.path().to_string_lossy().into(),
        ..Default::default()
    });
    for patch in [
        serde_json::json!({"max_open_posisions": 3}),
        serde_json::json!({"risk_policy": {"max_symbol_exposure": 1}}),
    ] {
        let mut body = serde_json::json!({
            "user_id": "u", "mode": "prod", "workspace_kind": "dry-run",
            "name": "n", "strategy_id": "sma", "strategy_name": "sma",
            "stocks": [{"code": "005930", "exchange": "KRX"}],
        });
        for (k, v) in patch.as_object().unwrap() { body[k] = v.clone(); }
        let (status, _) = crate::watch_bot_api::auto_trading_upsert_job(State(state.clone()), Json(body))
            .await
            .unwrap_err();
        assert!(status.is_client_error(), "{status}");
    }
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

fn seed_us_daily_settlement_rows(root: &std::path::Path, now: chrono::DateTime<Utc>) {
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
            // Fri settled receipt after Mon 09:30 ET; Mon row is the partial-volume
            // receipt that must wait for Tue 09:30 ET under after_settlement.
            fri.to_string(): "2026-12-07T14:31:00Z",
            mon.to_string(): "2026-12-07T21:05:00Z"
        }
    });
    std::fs::write(dir.join(format!("{id}.json")), serde_json::to_vec(&saved).unwrap()).unwrap();
}

/// F1: the real `WatchBotManager::evaluate_job_once` path must use the job's
/// persisted `us_daily_signal_timing`. Only the Monday partial-volume row flips
/// the fixed strategy to BUY, so hiding that gate fails this test.
#[tokio::test]
async fn actual_evaluation_applies_configured_us_daily_signal_timing() {
    use axum::{Json, Router};
    async fn run(at_market_close: bool) -> ((String, usize, usize), Option<(String, Vec<(String, String)>)>) {
        let test_temp = guard_root();
        let root = test_temp.path().to_path_buf();
        let candle_now = utc("2026-12-08T01:06:00Z"); // Mon 20:06 ET
        seed_us_daily_settlement_rows(&root, candle_now);
        let app = Router::new().fallback(|request: axum::extract::Request| async move {
            let value = match request.uri().path() {
                "/api/markets/realtime/prices" => serde_json::json!({"quotes": [
                    {"code": "AAPL", "price": 101.0, "recv_ts": Utc::now().timestamp_millis()}
                ]}),
                "/v2/execute" => serde_json::json!({
                    "status": 200, "headers": {"tr_cont": "N"}, "attempts": 1,
                    "result": "success", "outcome_unknown": false,
                    "payload": {
                        "rsp_cd": "00000",
                        "g3204OutBlock": {"cts_date": "", "s_time": "093000", "e_time": "160000", "timediff": "-14"},
                        // Only the settled Friday row comes from the provider; the
                        // Monday partial row exists in the stored receipt above.
                        "g3204OutBlock1": [
                            {"date": "20261204", "open": 100, "high": 101, "low": 99, "close": 100, "volume": 10}
                        ]
                    }
                }),
                _ => serde_json::json!({}),
            };
            Json(value)
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let mut state = crate::series_fetch::tests::n7f_test_state(&root, &url);
        state.ls_auth = Some(crate::ls_rest::LsAuth::test_fixture_at(&url));
        let state = std::sync::Arc::new(state);
        let manager = state.watch_bot.clone();
        let mut config = serde_json::json!({
            "id": "d513-eval", "name": "d513-eval", "strategy_name": "d513-eval",
            "strategy_kind": "graph", "execution_provider": "ls", "market_session": "regular",
            "signal_timeframe": "1d", "dry_run": true, "allow_overnight": true,
            "commission_rate_pct": 0.0, "tax_rate_pct": 0.0,
            "stocks": [{"code": "AAPL", "exchange": "NAS"}],
            "builder_state": {"algorithm": {"graph": {
                "entryTrigger": "bar_close",
                "nodes": [
                    {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                    {"id": "above", "kind": "condition", "data": {
                        "mode": "expression", "expression": "close > 100.5"}},
                    {"id": "buy", "kind": "action", "data": {"action": "buy"}}
                ],
                "edges": [
                    {"source": "trigger", "target": "above"},
                    {"source": "above", "target": "buy", "branch": "true"}
                ]
            }}}
        });
        if at_market_close {
            config["us_daily_signal_timing"] = serde_json::json!("at_market_close");
        }
        let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "config": config,
            "stocks": [{"code": "AAPL"}],
            "performance": {"initial_capital": 100_000_000, "cash_balance": 0}
        }))
        .unwrap();
        // The graph's price operand (expression `close`) requires a retained C1
        // source anchor; seed the same explicit test identity the evaluation
        // harness uses for price conditions.
        {
            use crate::c1_preparation::observation::{source_key, Anchor, Anchors, SourceIdentity};
            let identity = SourceIdentity {
                market: "us".into(), listing_exchange: "NASDAQ".into(), symbol: "AAPL".into(),
                venue: "regular".into(), tr: "g3204".into(), source_period: "1m".into(),
                label: "interval_start.v1".into(), price: "trade".into(),
            };
            let source = source_key(&identity);
            let start = day("2026-12-04T00:00:00Z") * 1000;
            job.runtime.observation_sources = Some([(source.clone(), identity)].into());
            job.runtime.observation_anchors = Some(Anchors([(source, Anchor {
                first_valid_received_at_ms: start,
                effective_start_ms: start,
                source_generation: "fixture".into(),
            })].into()));
        }
        let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        workspace.kill_switch = false;
        observation_inputs::fixture_activated(&mut job);
        upsert_workspace_job(&mut workspace, job);
        manager.inner.lock().await.workspaces.insert(
            workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
            workspace,
        );
        super::history::TEST_CANDLE_NOW
            .scope(
                candle_now,
                manager.evaluate_job_once(
                    state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, "d513-eval",
                ),
            )
            .await
            .unwrap();
        let snapshot = manager
            .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
            .await;
        let job = &snapshot.jobs[0];
        let action = job.stocks[0].last_signal_action.clone().unwrap_or_default();
        let result = (action, job.fills.len(), job.runtime.order_attempts.len());
        // WTS #135 S2: the stock row carries the decision record of this very evaluation.
        let explain = job.stocks[0].last_explain.as_ref().map(|e| (
            e.signal_action.clone(),
            e.conditions.iter().map(|c| (c.node_id.clone(), c.status.clone())).collect::<Vec<_>>(),
        ));
        server.abort();
        (result, explain)
    }

    let (after_settlement, explain) = run(false).await;
    assert_eq!(
        after_settlement, ("HOLD".to_string(), 0, 0),
        "after_settlement must ignore the Mon 16:05 ET partial row: no signal, no order"
    );
    assert_eq!(explain, Some(("hold".to_string(), vec![("above".to_string(), "unmet".to_string())])));
    let (at_market_close, explain) = run(true).await;
    assert_eq!(explain, Some(("buy".to_string(), vec![("above".to_string(), "met".to_string())])));
    assert_eq!(at_market_close.0, "BUY", "at_market_close must evaluate the Mon 16:05 ET row");
    assert!(
        at_market_close.1 > 0 || at_market_close.2 > 0,
        "at_market_close must place the virtual order: {at_market_close:?}"
    );
}

/// WTS #135 S2 r2: a stock whose evaluation ends before the graph runs (here: no history
/// coordinate for an unknown symbol) must not keep the previous cycle's decision record.
#[tokio::test]
async fn an_early_exit_before_the_graph_clears_the_previous_decision_record() {
    use axum::{Json, Router};
    let test_temp = guard_root();
    let root = test_temp.path().to_path_buf();
    let app = Router::new().fallback(|| async { Json(serde_json::json!({})) });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut state = crate::series_fetch::tests::n7f_test_state(&root, &url);
    state.ls_auth = Some(crate::ls_rest::LsAuth::test_fixture_at(&url));
    let state = std::sync::Arc::new(state);
    let manager = state.watch_bot.clone();
    let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "config": {
            "id": "r2-early", "name": "r2-early", "strategy_name": "r2-early",
            "strategy_kind": "graph", "execution_provider": "ls", "market_session": "regular",
            "signal_timeframe": "1d", "dry_run": true, "allow_overnight": true,
            "stocks": [{"code": "ZZZZ", "exchange": "NAS"}],
            "builder_state": {"algorithm": {"graph": {
                "entryTrigger": "bar_close",
                "nodes": [
                    {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                    {"id": "above", "kind": "condition", "data": {"mode": "expression", "expression": "close > 1"}},
                    {"id": "buy", "kind": "action", "data": {"action": "buy"}}
                ],
                "edges": [
                    {"source": "trigger", "target": "above"},
                    {"source": "above", "target": "buy", "branch": "true"}
                ]
            }}}
        },
        "stocks": [{"code": "ZZZZ", "last_explain": {
            "signal_action": "buy", "signal_reason": "previous cycle", "conditions": [], "indicators": []}}],
        "performance": {"initial_capital": 100_000_000, "cash_balance": 0}
    }))
    .unwrap();
    assert!(job.stocks[0].last_explain.is_some());
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
    workspace.kill_switch = false;
    observation_inputs::fixture_activated(&mut job);
    upsert_workspace_job(&mut workspace, job);
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
        workspace,
    );
    super::history::TEST_CANDLE_NOW
        .scope(
            utc("2026-12-08T01:06:00Z"),
            manager.evaluate_job_once(state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, "r2-early"),
        )
        .await
        .ok();
    let snapshot = manager.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).await;
    server.abort();
    assert!(snapshot.jobs[0].stocks[0].last_explain.is_none(), "stale record survived an early exit");
}

/// WTS #135 S2 r3: an event cycle for stock A skips stock B without evaluating it, so B's
/// decision record (from its own last evaluation) must stay.
#[tokio::test]
async fn an_event_cycle_for_one_stock_keeps_the_decision_record_of_the_skipped_stock() {
    use axum::{Json, Router};
    let test_temp = guard_root();
    let root = test_temp.path().to_path_buf();
    let app = Router::new().fallback(|request: axum::extract::Request| async move {
        Json(match request.uri().path() {
            "/api/domestic-stock/order/history" | "/api/domestic-stock/order/pending" =>
                serde_json::json!({"data": {"orders": []}}),
            "/api/domestic-stock/account/holdings" => serde_json::json!({"data": []}),
            "/api/domestic-stock/account/balance" => serde_json::json!({"data": {"deposit": 1000, "settlement_deposit": 1000,
                "total_eval": 1000, "purchase_amount": 0, "eval_amount": 0}}),
            "/api/markets/realtime/prices" => serde_json::json!({"quotes": [
                {"code": "005930", "price": 70000.0, "recv_ts": Utc::now().timestamp_millis()},
                {"code": "000660", "price": 70000.0, "recv_ts": Utc::now().timestamp_millis()}]}),
            _ => serde_json::json!({}),
        })
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut state = crate::series_fetch::tests::n7f_test_state(&root, &url);
    state.ls_auth = Some(crate::ls_rest::LsAuth::test_fixture_at(&url));
    let state = std::sync::Arc::new(state);
    let manager = state.watch_bot.clone();
    let record = |reason: &str| serde_json::json!({
        "signal_action": "hold", "signal_reason": reason, "conditions": [], "indicators": []});
    let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "config": {
            "id": "r3-skip", "name": "r3-skip", "strategy_name": "r3-skip",
            "strategy_kind": "graph", "execution_provider": "toss", "execution_profile": "prod", "market_session": "UN",
            "signal_timeframe": "1d", "dry_run": false, "enabled": true, "allow_overnight": true,
            "stocks": [{"code": "005930"}, {"code": "000660"}],
            "builder_state": {"algorithm": {"graph": {
                "entryTrigger": "bar_close",
                "nodes": [
                    {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                    {"id": "above", "kind": "condition", "data": {"mode": "expression", "expression": "close > 1"}},
                    {"id": "buy", "kind": "action", "data": {"action": "buy"}}
                ],
                "edges": [
                    {"source": "trigger", "target": "above"},
                    {"source": "above", "target": "buy", "branch": "true"}
                ]
            }}}
        },
        "stocks": [
            {"code": "005930", "last_explain": record("a")},
            {"code": "000660", "last_explain": record("b")}
        ],
        "performance": {"initial_capital": 100_000_000, "cash_balance": 0}
    }))
    .unwrap();
    let event = WatchBotRuntimeEventRecord {
        dedupe_key: "r3-quote".into(),
        status: "accepted".into(),
        event: WatchBotRuntimeEventEnvelope {
            kind: "quote_tick".into(), provider: "toss".into(), market: "kr".into(), session: Some("UN".into()),
            symbol: "005930".into(), event_at: "2026-12-08T01:05:00+00:00".into(),
            received_at: "2026-12-08T01:05:01+00:00".into(), source: "ls-redis-sse".into(),
            data: [
                ("price".to_string(), serde_json::json!(70_000.0)),
                ("event_epoch".to_string(), serde_json::json!(1796691900i64)),
                ("recv_ts".to_string(), serde_json::json!(1796691901000i64)),
                ("local_date".to_string(), serde_json::json!("2026-12-08")),
                ("timezone".to_string(), serde_json::json!("Asia/Seoul")),
            ].into(),
            ..Default::default()
        },
        ..Default::default()
    };
    job.runtime_events.push(event.clone());
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.kill_switch = false;
    observation_inputs::fixture_activated(&mut job);
    upsert_workspace_job(&mut workspace, job);
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER),
        workspace,
    );
    let outcome = super::history::TEST_CANDLE_NOW
        .scope(
            utc("2026-12-08T01:06:00Z"),
            manager.evaluate_job_event_once(state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "r3-skip", &event),
        )
        .await;
    eprintln!("event cycle result: {outcome:?}");
    let snapshot = manager.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await;
    server.abort();
    let rows = &snapshot.jobs[0].stocks;
    let reason = |code: &str| rows.iter().find(|r| r.code == code).and_then(|r| r.last_explain.as_ref()).map(|e| e.signal_reason.clone());
    // the evaluated stock's record was replaced (the stock loop really ran)
    assert_ne!(reason("005930"), Some("a".to_string()), "the event stock was not evaluated: {outcome:?}");
    assert_eq!(reason("000660"), Some("b".to_string()), "the skipped stock lost its record");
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
        investor_flow: None,
        market: None,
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
