//! Remaining SPL harness B: frozen F19 relations + management boundaries.
use super::*;
use serde_json::{json, Value};
use std::collections::BTreeMap;

fn fixture() -> Value {
    serde_json::from_str(include_str!("../../../../../contracts/strategy/fixtures/F19-duplicate-fingerprint.json")).unwrap()
}
fn job(id: &str, input: &Value) -> WatchBotPersistedJob {
    serde_json::from_value(json!({"config": {"id": id, "name": id, "strategy_name": id,
        "strategy_id": input["document"], "params": input["param_overrides"],
        "signal_timeframe": input["signal_timeframe"], "market_session": input["session"],
        "execution_provider": "kis", "execution_profile": "prod", "enabled": true, "dry_run": false,
        "created_at": id, "stocks": [{"code":"005930","exchange":"kospi"}]},
        "stocks":[{"code":"005930", "exchange":"kospi", "strategy_qty": 1}]})).unwrap()
}
fn state(root: &std::path::Path, f: &Value) -> EngineState {
    let state = EngineState { data_root: root.to_string_lossy().into_owned(), ..Default::default() };
    for (id, doc) in f["documents"].as_object().unwrap() {
        let path = crate::strategy_candidates(&state.data_root, id).remove(0);
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        std::fs::write(path, serde_yaml::to_string(doc).unwrap()).unwrap();
    }
    state
}
#[test]
fn f19_fingerprints_and_jcs() {
    let f = fixture();
    let hashes: BTreeMap<_, _> = f["fingerprint_inputs"].as_object().unwrap().iter().map(|(name, input)| {
        let hash = super::fingerprint::document_digest(f["documents"][input["document"].as_str().unwrap()].clone(), &serde_json::from_value(input["param_overrides"].clone()).unwrap(), input["signal_timeframe"].as_str().unwrap(), input["session"].as_str().unwrap()).unwrap();
        (name.clone(), hash)
    }).collect();
    for relation in f["expected_fingerprint_relations"].as_array().unwrap() {
        assert_eq!(hashes[relation["a"].as_str().unwrap()] == hashes[relation["b"].as_str().unwrap()], relation["equal"].as_bool().unwrap(), "{relation}");
    }
    let mut nullable = f["documents"]["D0"].clone();
    nullable["strategy"]["trading"] = Value::Null;
    assert_eq!(super::fingerprint::document_digest(nullable, &BTreeMap::new(), "5m", "J").unwrap(), hashes["D0@5m"]);
    let doc = &f["documents"]["D0"];
    let builder = json!({"algorithm": {"builderMode":"stage_builder", "graph": {
        "entryTrigger":"bar_close", "entrypoints":doc["strategy"]["graph"]["entrypoints"],
        "nodes":doc["strategy"]["graph"]["nodes"],"edges":[]},
        "runtimeParams":[{"name":"period","defaultValue":20,"type":"int","min":2,"max":240,"step":1}]},
        "indicators":[{"indicatorId":"sma","alias":"ma","params":{"period":"$period"}}],
        "entry":{"logic":"AND","conditions":[{"left":{"type":"price","priceField":"close"},"operator":"cross_above","right":{"type":"indicator","indicatorAlias":"ma"}}]},
        "exit":{"logic":"OR","conditions":[{"left":{"type":"price","priceField":"close"},"operator":"cross_below","right":{"type":"indicator","indicatorAlias":"ma"}}]},
        "risk":{"trailingStop":{"enabled":true,"percent":5},"profitProtect":{"enabled":true,"activationProfitPct":10,"protectProfitPct":3},"maxDailyBuysPerSymbol":3},
        "watchBot":doc["watch_bot"]});
    let projected = super::fingerprint_builder::document(&builder).unwrap();
    assert_eq!(super::fingerprint::document_digest(projected, &BTreeMap::new(), "5m", "J").unwrap(), hashes["D0@5m"]);
    assert_eq!(serde_jcs::to_string(&json!({"\u{e000}":0,"\u{1f600}":0})).unwrap(), "{\"😀\":0,\"\u{e000}\":0}");
    assert_eq!(serde_jcs::to_string(&json!({"z":5.0,"a":1e-7,"n":-0.0})).unwrap(), r#"{"a":1e-7,"n":0,"z":5}"#);
}
#[tokio::test]
async fn swint2_event_source_status_keeps_transport_details_out_of_snapshot() {
    let test_temp = crate::test_temp::TestTempDir::new("swint2-event");
    let root = test_temp.path().to_path_buf();
    let manager = WatchBotManager::default();
    let f = fixture();
    let mut workspace = empty_workspace("status-test", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.jobs.push(job("J1", &f["fingerprint_inputs"]["D0@5m"]));
    let key = workspace_key("status-test", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    manager.inner.lock().await.workspaces.insert(key, workspace);
    for (status, detail, expected) in [
        ("connecting", "KIS H0STCNI0 native fill notice", "연결 중"),
        ("reconnecting", "fill stream HTTP 403 Forbidden", "재연결 중"),
        ("connected", "native fill notice connected (gateway SSE)", "연결됨"),
        // SW-INT2-F3: a raw cause on blocked/degraded becomes a short Korean reason, a Korean one stays.
        // Real blocked causes are source-setting resolution errors.
        ("blocked", "FILL_NOTICE_SOURCE must be socket or gateway", "연결 불가 — 설정 확인 필요"),
        ("degraded", "order history read failed", "확인 실패 · 다음 주기 재시도"),
        ("blocked", "LS증권 계좌 미설정 · 체결 확인 불가", "LS증권 계좌 미설정 · 체결 확인 불가"),
    ] {
        manager.set_event_source_status(root.to_str().unwrap(), "status-test", "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "J1", "broker-fill-kis", status, detail, 2).await.unwrap();
        let snapshot = manager.get_job("status-test", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "J1").await.unwrap();
        let source = &snapshot.runtime.event_sources["broker-fill-kis"];
        assert_eq!(source.message, expected);
        assert_eq!(source.status, status);
        assert_eq!(source.reconnects, 2);
    }
}

#[tokio::test]
async fn f19_save_start_restart_and_halt_lifecycle() {
    let _consent = super::tests::MockLiveConsent::enable();
    let test_temp = crate::test_temp::TestTempDir::new("spl-s4b");
    let root = test_temp.path().to_path_buf();
    let f = fixture();
    let state = Arc::new(state(&root, &f));
    let first = job("J1", &f["fingerprint_inputs"]["D0@5m"]);
    let second = job("J2", &f["fingerprint_inputs"]["D1@5m"]);
    let mut disabled = first.clone();
    disabled.config.enabled = false;
    super::fingerprint::revalidate_restart(&state, std::slice::from_mut(&mut disabled));
    assert!(!disabled.config.enabled);
    assert_eq!(disabled.runtime.max_daily_buys_per_symbol, Some(3));
    for attempt in f["save_or_start_attempts"].as_array().unwrap() {
        let mut other = job(attempt["job"].as_str().unwrap(), &f["fingerprint_inputs"][attempt["fingerprint_input"].as_str().unwrap()]);
        let mut existing = first.clone();
        existing.config.stocks = serde_json::from_value(json!([{"code":"A"},{"code":"B"}])).unwrap();
        if attempt.get("precondition").is_some() { existing.config.enabled = false; }
        other.config.stocks = attempt["symbols"].as_array().unwrap().iter().map(|c| serde_json::from_value(json!({"code":c})).unwrap()).collect();
        if attempt["account_scope"] != "X" { other.config.execution_profile = "paper".into(); }
        let result = super::fingerprint::validate_duplicate(&state, &other, &[existing]);
        assert_eq!(result.is_err(), attempt["expected"]["result"] == "rejected", "{attempt}: {result:?}");
    }
    let mut workspace = empty_workspace("s4b", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.jobs = vec![second.clone(), first.clone()];
    let key = workspace_key("s4b", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    state.watch_bot.inner.lock().await.workspaces.insert(key.clone(), workspace.clone());
    let error = state.watch_bot.start_job(state.clone(), "s4b", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "J2", true, "kis", "prod").await.unwrap_err();
    assert!(error.contains("STRATEGY_DUPLICATE_ACTIVE") && error.contains("J1") && error.contains("005930"), "{error}");
    let mut request = request_json_from_config(&second.config);
    request["live_confirmed"] = json!(true);
    request["user_id"] = json!("s4b"); request["mode"] = json!("prod"); request["workspace_kind"] = json!("live-order");
    let error = state.watch_bot.upsert_job(state.clone(), serde_json::from_value(request).unwrap()).await.unwrap_err();
    assert!(error.contains("STRATEGY_DUPLICATE_ACTIVE"), "{error}");
    assert_eq!(serde_json::to_value(&state.watch_bot.inner.lock().await.workspaces[&key]).unwrap(), serde_json::to_value(&workspace).unwrap(), "rejected save/start must not mutate the durable precondition");
    // Same server account in another workspace must still reject both entry points.
    {
        let mut guard = state.watch_bot.inner.lock().await;
        guard.workspaces.get_mut(&key).unwrap().jobs.retain(|j| j.config.id != "J1");
        let mut remote = empty_workspace("other-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        remote.jobs.push(first.clone());
        guard.workspaces.insert(workspace_key("other-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER), remote);
    }
    let error = state.watch_bot.start_job(state.clone(), "s4b", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "J2", true, "kis", "prod").await.unwrap_err();
    assert!(error.contains("STRATEGY_DUPLICATE_ACTIVE"));
    let mut request = request_json_from_config(&second.config);
    request["live_confirmed"] = json!(true); request["user_id"] = json!("s4b");
    request["mode"] = json!("prod"); request["workspace_kind"] = json!("live-order");
    let error = state.watch_bot.upsert_job(state.clone(), serde_json::from_value(request).unwrap()).await.unwrap_err();
    assert!(error.contains("STRATEGY_DUPLICATE_ACTIVE"));
    {
        let mut guard = state.watch_bot.inner.lock().await;
        super::manager_api::revalidate_live_fingerprints(&state, &mut guard);
        assert!(guard.workspaces[&key].jobs[0].config.enabled);
        assert!(guard.workspaces[&key].jobs[0].runtime.buy_halt.is_some());
        let remote = workspace_key("other-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        assert!(guard.workspaces[&remote].jobs[0].runtime.buy_halt.is_none());
    }
    assert!(super::fingerprint::revalidate_restart(&state, &mut workspace.jobs));
    assert!(workspace.jobs[1].runtime.buy_halt.is_none());
    let later = &mut workspace.jobs[0];
    assert!(later.config.enabled);
    assert!(super::protect_ledger::buy_block(&later.stocks[0], later.runtime.buy_halt.as_ref(), None, "2026-10-10").unwrap().contains("DUPLICATE_STRATEGY_FINGERPRINT"));
    assert_eq!(later.runtime.buy_halt.as_ref().unwrap().reason, "DUPLICATE_STRATEGY_FINGERPRINT");
    let bytes = serde_json::to_vec(later).unwrap();
    *later = serde_json::from_slice(&bytes).unwrap();
    assert!(!super::fingerprint::finish_halted(later));
    later.stocks[0].strategy_qty = Some(0);
    later.fills.push(serde_json::from_value(json!({"id":"unknown", "timestamp":"2026-10-10T00:00:00Z", "stock_code":"005930", "stock_name":"s", "side":"BUY", "quantity":0,"price":0,"amount":0,"dry_run":false,"client_intent_id":"unknown","order_status":"unknown"})).unwrap());
    assert!(!super::fingerprint::finish_halted(later));
    later.fills.clear();
    assert!(super::fingerprint::finish_halted(later));
    assert!(!later.config.enabled);
    assert_eq!(later.runtime.last_error.as_deref(), Some("DUPLICATE_STRATEGY_FINGERPRINT"));
}
#[tokio::test]
async fn f1_n2_duplicate_cleanup_does_not_block_original_job() {
    let test_temp = crate::test_temp::TestTempDir::new("spl-s4b-f1");
    let root = test_temp.path().to_path_buf();
    let f = fixture();
    let state = state(&root, &f);
    let mut jobs = vec![job("J1", &f["fingerprint_inputs"]["D0@5m"]), job("J2", &f["fingerprint_inputs"]["D1@5m"])];
    super::fingerprint::revalidate_restart(&state, &mut jobs);
    assert!(jobs[0].runtime.buy_halt.is_none());
    assert!(jobs[1].config.enabled);
    assert_eq!(jobs[1].runtime.buy_halt.as_ref().unwrap().reason, "DUPLICATE_STRATEGY_FINGERPRINT");
    jobs[1].runtime.status = "running".into();
    jobs[0].config.name = "edited original".into();
    // Save/start/restart share this admission check; cleanup still owns a share.
    super::fingerprint::validate_duplicate(&state, &jobs[0], &jobs[1..]).unwrap();
    jobs[1].runtime.buy_halt.as_mut().unwrap().reason = "OTHER_REASON".into();
    assert!(super::fingerprint::validate_duplicate(&state, &jobs[0], &jobs[1..]).unwrap_err().contains("STRATEGY_DUPLICATE_ACTIVE"));
}

#[tokio::test]
async fn f1_s10_bootstrap_revalidates_live_fingerprints() {
    let test_temp = crate::test_temp::TestTempDir::new("spl-s4b-f1");
    let root = test_temp.path().to_path_buf();
    let f = fixture();
    let state = Arc::new(state(&root, &f));
    let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
    let key = workspace_key("f1", "prod", kind);
    let mut workspace = empty_workspace("f1", "prod", kind);
    workspace.jobs = vec![job("J2", &f["fingerprint_inputs"]["D1@5m"]), job("J1", &f["fingerprint_inputs"]["D0@5m"])];
    // Existing in-memory workspaces are also revalidated. No loaded jobs means
    // bootstrap has no loops to spawn, so this exercises the real call offline.
    state.watch_bot.inner.lock().await.workspaces.insert(key.clone(), workspace);
    state.watch_bot.bootstrap(state.clone()).await;
    let guard = state.watch_bot.inner.lock().await;
    let jobs = &guard.workspaces[&key].jobs;
    assert!(jobs[1].config.enabled && jobs[1].runtime.buy_halt.is_none());
    assert!(jobs[0].config.enabled);
    assert_eq!(jobs[0].runtime.buy_halt.as_ref().unwrap().reason, "DUPLICATE_STRATEGY_FINGERPRINT");
    assert!(state.watch_bot.tasks.lock().await.is_empty());
}

#[tokio::test]
async fn f1_s4_persist_update_stops_finished_cleanup() {
    let test_temp = crate::test_temp::TestTempDir::new("spl-s4b-f1");
    let root = test_temp.path().to_path_buf();
    let f = fixture();
    let state = state(&root, &f);
    let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
    let key = workspace_key("f1", "prod", kind);
    let mut later = job("J2", &f["fingerprint_inputs"]["D1@5m"]);
    later.runtime.buy_halt = Some(super::model::WatchBotBuyHalt { reason: "DUPLICATE_STRATEGY_FINGERPRINT".into(), since: now_rfc3339() });
    later.runtime.status = "running".into();
    let mut workspace = empty_workspace("f1", "prod", kind);
    workspace.jobs.push(later.clone());
    state.watch_bot.inner.lock().await.workspaces.insert(key, workspace);
    later.stocks[0].strategy_qty = Some(0);
    state.watch_bot.persist_job_update(&state.data_root, "f1", "prod", kind, later.runtime.state_revision, "fixture", later).await.unwrap();
    let loaded = load_all_workspaces(&state.data_root);
    assert_eq!(loaded.workspaces.len(), 1);
    let saved = &loaded.workspaces[0].jobs[0];
    assert!(!saved.config.enabled);
    assert_eq!(saved.runtime.status, "stopped");
    assert_eq!(saved.runtime.last_error.as_deref(), Some("DUPLICATE_STRATEGY_FINGERPRINT"));
}

#[tokio::test]
async fn broker_fraction_allowed_at_start_save_restart() {
    let _consent = super::tests::MockLiveConsent::enable();
    let test_temp = crate::test_temp::TestTempDir::new("spl-s4b");
    let root = test_temp.path().to_path_buf();
    let mut f = fixture();
    f["documents"]["D0"]["risk"]["regime_guard"] = json!({"enabled":true,"bull_floor":50,"regime_lookback":2,"rsi_period":2,"trend_period":2,"bull_sell_fraction":0.5});
    let mut engine = state(&root, &f);
    engine.gateway_internal_url = "http://127.0.0.1:1".into();
    let state = Arc::new(engine);
    let mut candidate = job("J1", &f["fingerprint_inputs"]["D0@5m"]);
    candidate.config.use_broker_stop = true;
    let mut workspace = empty_workspace("s4b", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.jobs.push(candidate.clone());
    state.watch_bot.inner.lock().await.workspaces.insert(workspace_key("s4b", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER), workspace.clone());
    let started = state.watch_bot.start_job(state.clone(), "s4b", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "J1", true, "kis", "prod").await.unwrap();
    assert!(started.config.enabled && started.config.use_broker_stop);
    let mut request = request_json_from_config(&candidate.config);
    request["live_confirmed"] = json!(true);
    request["user_id"] = json!("s4b"); request["mode"] = json!("prod"); request["workspace_kind"] = json!("live-order");
    let saved = state.watch_bot.upsert_job(state.clone(), serde_json::from_value(request).unwrap()).await.unwrap();
    assert!(saved.config.enabled && saved.config.use_broker_stop);
    super::fingerprint::revalidate_restart(&state, &mut workspace.jobs);
    assert!(workspace.jobs[0].config.enabled && workspace.jobs[0].config.use_broker_stop);
    assert_eq!(workspace.jobs[0].runtime.last_error, None);
    std::fs::remove_dir_all(root).unwrap();
}
#[tokio::test]
async fn operator_rebase_preserves_protection_and_records_reason() {
    let f = fixture();
    let mut job = job("J1", &f["fingerprint_inputs"]["D0@5m"]);
    job.stocks[0].protect = crate::graph_runtime::protection::ProtectState {
        cursor_ts: Some(100), gap: Some(crate::graph_runtime::protection::ProtectGap { from_ts:200,to_ts:Some(300),reason:"range_unavailable".into(),since:400 }),
        peak:Some(120.0), trail_armed:true, protect_armed:true, exit_level:Some(114.0),latched:true,..Default::default()
    };
    let bar = crate::history_cache::Bar { bar_observed_at: None, current_bar: false, provider_received: false, candle: crate::candle::Candle { ts:300,open:100.0,high:100.0,low:100.0,close:100.0,volume:1.0 },state:crate::candle_expectations::PeriodState::Closed,settlement_at:360 };
    let original = job.clone();
    let now = chrono::DateTime::from_timestamp(400,0).unwrap();
    assert!(super::protect_rebase::apply(&mut job,"005930",std::slice::from_ref(&bar),&[(300,360)],"", "operator",now).is_err());
    super::protect_rebase::apply(&mut job,"005930",std::slice::from_ref(&bar),&[(300,360)],"공급원 복원 불가", "operator",now).unwrap();
    let row = &job.stocks[0];
    assert_eq!(row.protect.cursor_ts,Some(299)); assert!(row.protect.gap.is_none());
    assert_eq!((row.protect.peak,row.protect.exit_level,row.protect.latched,row.protect.trail_armed,row.protect.protect_armed),(Some(120.0),Some(114.0),true,true,true));
    assert_eq!(row.protect_rebases[0].from_cursor_ts,Some(100));
    assert_eq!(row.protect_rebases[0].operator,"operator");
    let restored: WatchBotPersistedJob = serde_json::from_slice(&serde_json::to_vec(&job).unwrap()).unwrap();
    assert_eq!(restored.stocks[0].protect_rebases[0].reason,"공급원 복원 불가");
    // Exercise the operator API's real CAS and durable save; only history is synthetic.
    let test_temp = crate::test_temp::TestTempDir::new("spl-s4b");
    let root = test_temp.path().to_path_buf();
    let state = Arc::new(EngineState { data_root: root.to_string_lossy().into_owned(), ..Default::default() });
    let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    workspace.jobs.push(original);
    save_workspace_file(&state.data_root, &workspace).unwrap();
    state.watch_bot.inner.lock().await.workspaces.insert(workspace_key("operator", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER), workspace);
    let request = super::model::ProtectRebaseRequest { user_id:"operator".into(), mode:"prod".into(), workspace_kind:WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER.into(), reason:"공급원 복원 불가".into() };
    let accepted = super::protect_ledger::TEST_HISTORY.scope((vec![bar], vec![(300,360)], vec![]),
        state.watch_bot.rebase_protection(state.clone(), request, "J1", "005930")).await.unwrap();
    assert_eq!(accepted.stocks[0].protect.cursor_ts, Some(299));
    let loaded = load_all_workspaces(&state.data_root);
    assert!(loaded.unavailable_workspaces.is_empty());
    assert_eq!(loaded.workspaces[0].jobs[0].stocks[0].protect_rebases[0].reason, "공급원 복원 불가");
}

/// 영속 설정 → 요청 JSON. 요청 DTO 가 받지 않는 설정 전용 키(저장 메타·마이그레이션 표식)는 뺀다.
fn request_json_from_config(config: &WatchBotJobConfig) -> serde_json::Value {
    let mut value = serde_json::to_value(config).unwrap();
    let object = value.as_object_mut().unwrap();
    for key in ["approval_policy_version", "benchmark_resolutions", "created_at", "updated_at", "vi_block_migrated_from_market_halt"] {
        object.remove(key);
    }
    value
}
