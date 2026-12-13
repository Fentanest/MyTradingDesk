//! WTS #139 W1 regression tests. Mock gateway only: no broker request is sent.
use super::*;
use std::sync::{
    atomic::{AtomicBool, AtomicUsize, Ordering},
    Arc,
};

#[test]
fn w1_hard_protective_exit_is_one_shared_definition() {
    use protect_ledger::is_hard_protective_exit as hard_raw;
    let hard = |side, latched, label: &str, reason: &str| hard_raw(side, latched, label, reason, false);
    for label in ["PROTECTIVE_SELL", "FORCE_SELL", "PROTECT_TRAIL", "PROTECT_PROFIT", "STOP_LOSS",
        "BREAK_EVEN", "TIME_STOP", "TRAILING_STOP", "TIME_WINDOW_GUARD"] {
        assert!(hard(Side::Sell, false, label, "x"), "{label}");
        assert!(!hard(Side::Buy, false, label, "x"), "{label} BUY");
    }
    for reason in ["STOP_LOSS", "BREAK_EVEN", "TIME_STOP", "TRAILING_STOP", "TIME_WINDOW_GUARD"] {
        assert!(hard(Side::Sell, false, "SELL", reason), "{reason}");
    }
    assert!(hard(Side::Sell, true, "SELL", "x"));
    // Absolute take-profit is a target, not a hard stop: it keeps cooldown and approval.
    assert!(!hard_raw(Side::Sell, false, "PROTECTIVE_SELL", "x", true));
    assert!(!hard_raw(Side::Sell, true, "PROTECTIVE_SELL", "x", true));
    for label in ["SELL", "BUY", "LONG_HORIZON_SELL"] {
        assert!(!hard(Side::Sell, false, label, "strategy"), "{label}");
    }
}

fn manual_config(allow: bool) -> WatchBotJobConfig {
    serde_json::from_value(serde_json::json!({"id":"w1","name":"w1","strategy_name":"w1",
        "dry_run":false,"approval_mode":"manual","allow_auto_protective_exit":allow})).unwrap()
}

#[test]
fn w1_manual_approval_holds_protective_exit_by_default_and_bypasses_only_with_option() {
    use approval::{gate_order, ApprovalGate};
    let hard = [("PROTECTIVE_SELL", true), ("STOP_LOSS", true), ("PROTECT_TRAIL", true), ("FORCE_SELL", true)];
    let ordinary = [("BUY", false), ("SELL", false), ("LONG_HORIZON_SELL", false)];
    for (allow, expect_bypass) in [(false, false), (true, true)] {
        let config = manual_config(allow);
        for (label, protective) in hard.iter().chain(ordinary.iter()) {
            let mut rows = Vec::new();
            let gate = gate_order(&config, &mut rows, &format!("k-{label}-{allow}"), "005930",
                if *label == "BUY" { "BUY" } else { "SELL" }, 5, *protective);
            let bypassed = matches!(gate, ApprovalGate::Approved(5));
            assert_eq!(bypassed, expect_bypass && *protective, "{label} allow={allow}");
            if !bypassed {
                assert!(matches!(gate, ApprovalGate::Awaiting), "{label} allow={allow}");
            }
        }
    }
}

#[test]
fn w1_allow_auto_protective_exit_defaults_false_for_legacy_json() {
    let legacy: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"old","name":"old","strategy_name":"old","approval_mode":"manual"})).unwrap();
    assert!(!legacy.allow_auto_protective_exit);
    let on: WatchBotJobConfig = manual_config(true);
    assert!(on.allow_auto_protective_exit);
}

struct Harness {
    _tmp: crate::test_temp::TestTempDir,
    state: Arc<EngineState>,
    quote: Arc<std::sync::Mutex<Option<f64>>>,
    non_get: Arc<AtomicUsize>,
    server: tokio::task::JoinHandle<()>,
    _flag: Arc<AtomicBool>,
}

/// `fresh_candle_close`: Some(c) writes a fresh previous-day D bar closing at `c`;
/// None leaves only stale bars.
async fn harness(fresh_candle_close: Option<f64>) -> Harness {
    let tmp = crate::test_temp::TestTempDir::new("w1-safety");
    let root = tmp.path().to_path_buf();
    let quote = Arc::new(std::sync::Mutex::new(None::<f64>));
    let non_get = Arc::new(AtomicUsize::new(0));
    let app = axum::Router::new().fallback({
        let quote = quote.clone();
        let non_get = non_get.clone();
        move |request: axum::extract::Request| {
            let quote = quote.clone();
            let non_get = non_get.clone();
            async move {
                if request.method() != axum::http::Method::GET { non_get.fetch_add(1, Ordering::SeqCst); }
                let value = if request.uri().path() == "/api/markets/realtime/prices" {
                    let q = *quote.lock().unwrap();
                    serde_json::json!({"quotes": q.map(|p| vec![serde_json::json!(
                        {"code":"005930","price":p,"recv_ts":chrono::Utc::now().timestamp_millis()})]).unwrap_or_default()})
                } else { serde_json::json!({}) };
                axum::Json(value)
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
    std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
    std::fs::create_dir_all(root.join("candle-store/krx/D")).unwrap();
    let today = chrono::Utc::now().with_timezone(&crate::util::kst_offset()).date_naive();
    let previous = today.pred_opt().unwrap();
    let entries = vec![
        crate::candle_expectations::tests::ordinary("kr", "krx", previous),
        crate::candle_expectations::tests::entry("kr", "krx", today,
            crate::candle_expectations::CalendarState::ConfirmedClosed),
    ];
    std::fs::write(root.join("shared/market-calendar/market-ledger.json"),
        serde_json::to_vec(&serde_json::json!({"schema_version":2,
            "generated_at":chrono::Utc::now().to_rfc3339(),"entries":entries})).unwrap()).unwrap();
    let stale = previous.pred_opt().unwrap().and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
    let first = stale - 500 * 86400;
    let mut csv = format!("{first},90,90,90,90,10\n{stale},90,90,90,90,10\n");
    if let Some(close) = fresh_candle_close {
        let fresh = previous.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
        csv.push_str(&format!("{fresh},{close},{close},{close},{close},10\n"));
    }
    std::fs::write(root.join("candle-store/krx/D/005930.csv"), csv).unwrap();
    let state = Arc::new(EngineState {
        candles: crate::candle::CandleStore::new(),
        fundamentals: crate::fundamentals::FundamentalsStore::new(),
        http: reqwest::Client::builder().no_proxy().build().unwrap(),
        auth: None, ls_auth: None,
        data_root: root.to_str().unwrap().into(),
        gateway_internal_url: url.clone(), context_service_url: url,
        realtime_hub: crate::ws::RealtimeHub::new(),
        watch_bot: WatchBotManager::default(),
    });
    Harness { _tmp: tmp, state, quote, non_get, server, _flag: Arc::new(AtomicBool::new(false)) }
}

fn merge(base: &mut serde_json::Value, extra: serde_json::Value) {
    match (base, extra) {
        (serde_json::Value::Object(b), serde_json::Value::Object(e)) => {
            for (k, v) in e { merge(b.entry(k).or_insert(serde_json::Value::Null), v); }
        }
        (b, e) => *b = e,
    }
}

fn job(id: &str, graph_action: &str, extra: serde_json::Value) -> WatchBotPersistedJob {
    let mut value = serde_json::json!({
        "config": {"id":id,"name":id,"strategy_name":id,"stocks":[{"code":"005930"}],
            "market_session":"J","dry_run":true,"allow_overnight":true,"protective_stop_price":95.0,
            "cooldown_seconds":600,"execution_provider":"ls","strategy_kind":"graph",
            "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"act","kind":"action","title":"fixture-entry","data":{"action":graph_action}}],
                "edges":[{"source":"trigger","target":"act"}]}}}},
        "stocks":[{"code":"005930","strategy_qty":10}]});
    merge(&mut value, extra);
    serde_json::from_value(value).unwrap()
}

async fn run(h: &Harness, job: WatchBotPersistedJob) -> WatchBotPersistedJob {
    let id = job.config.id.clone();
    let manager = h.state.watch_bot.clone();
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
    upsert_workspace_job(&mut workspace, job);
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN), workspace);
    manager.evaluate_job_once(h.state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, &id)
        .await.unwrap();
    let snapshot = manager.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN).await;
    snapshot.jobs.into_iter().find(|j| j.config.id == id).unwrap()
}

// Defect 2: a non-latched protective exit must not wait out `cooldown_seconds`.
#[tokio::test]
async fn w1_cooldown_does_not_delay_non_latched_protective_exit() {
    let h = harness(Some(90.0)).await;
    *h.quote.lock().unwrap() = Some(90.0);
    let recent = (chrono::Utc::now() - chrono::Duration::seconds(5)).to_rfc3339();
    let job = job("w1-cooldown", "buy", serde_json::json!({"stocks":[{"code":"005930","strategy_qty":10,"last_attempt_at":recent}]}));
    let after = run(&h, job).await;
    assert_eq!(after.fills.len(), 1, "protective SELL must pass cooldown: {:?}", after.events);
    assert_eq!(h.non_get.load(Ordering::SeqCst), 0);
    h.server.abort();
}

// Defect 1: dry-run honours the stale-candle gate like live orders, and a blocked
// attempt does not start the cooldown clock.
#[tokio::test]
async fn w1_dry_run_stale_candles_block_fill_and_keep_cooldown_clock() {
    let h = harness(None).await;
    *h.quote.lock().unwrap() = Some(100.0);
    let no_stop = serde_json::json!({"config":{"protective_stop_price":null}});
    let after = run(&h, job("w1-stale", "sell", no_stop)).await;
    assert!(after.fills.is_empty(), "{:?}", after.events);
    assert_eq!(after.runtime.total_dry_runs, 0);
    assert!(after.stocks[0].last_attempt_at.is_none(), "blocked attempt must not start cooldown");
    assert!(after.events.iter().any(|e| e.kind == "risk" && e.dry_run), "{:?}", after.events);
    assert_eq!(h.non_get.load(Ordering::SeqCst), 0);
    h.server.abort();
}

// B2: the quote-driven protection pass has no bar (candle_ts 0). Its decision key
// must change after a partial exit or re-entry so a consumed approval row or the
// duplicate-signal check of the first exit cannot block the second one.
#[test]
fn w1_protective_signal_key_is_not_a_constant_hold_zero() {
    use protect_ledger::protective_signal_key as key;
    let fill = |id: &str| -> WatchBotFill {
        serde_json::from_value(serde_json::json!({"id":id,"stock_code":"005930"})).unwrap()
    };
    let first = key("PROTECTIVE_SELL", false, 0, 10, &[fill("b1")], "005930");
    assert_eq!(first, key("PROTECTIVE_SELL", false, 0, 10, &[fill("b1")], "005930"));
    let partial = key("PROTECTIVE_SELL", false, 0, 4, &[fill("s1"), fill("b1")], "005930");
    let reentry = key("PROTECTIVE_SELL", false, 0, 10, &[fill("b2"), fill("s1"), fill("b1")], "005930");
    assert_ne!(first, partial);
    assert_ne!(first, reentry);
    assert_ne!(first, key("PROTECTIVE_SELL", true, 0, 10, &[fill("b1")], "005930"));
    assert!(!first.starts_with("HOLD"));
    assert!(helpers::should_skip_duplicate_signal(Some(&first), &first));
    assert!(!helpers::should_skip_duplicate_signal(Some(&first), &reentry));
    // A consumed approval row of the first exit does not reject the second one.
    let mut config = manual_config(false);
    config.approval_mode = "manual".into();
    let mut rows = Vec::new();
    approval::gate_order(&config, &mut rows, &first, "005930", "SELL", 10, false);
    rows[0].status = "consumed".into();
    assert!(matches!(approval::gate_order(&config, &mut rows, &first, "005930", "SELL", 10, false), approval::ApprovalGate::Rejected));
    assert!(matches!(approval::gate_order(&config, &mut rows, &reentry, "005930", "SELL", 10, false), approval::ApprovalGate::Awaiting));
}

// B4: absolute stop bypasses manual approval (with the option), absolute take-profit never.
#[test]
fn w1_absolute_stop_bypasses_manual_approval_but_take_profit_waits() {
    use crate::graph_runtime::risk_policy::{PROTECTIVE_STOP_REASON, PROTECTIVE_TAKE_PROFIT_REASON};
    let stop = execution_quality::protective_exit_reason(10, 94.0, Some(95.0), Some(110.0));
    let target = execution_quality::protective_exit_reason(10, 111.0, Some(95.0), Some(110.0));
    assert_eq!(stop, Some(PROTECTIVE_STOP_REASON));
    assert_eq!(target, Some(PROTECTIVE_TAKE_PROFIT_REASON));
    let config = manual_config(true);
    for (reason, expect_auto) in [(stop, true), (target, false)] {
        let tp = reason == Some(PROTECTIVE_TAKE_PROFIT_REASON);
        let hard = protect_ledger::is_hard_protective_exit(Side::Sell, false, "PROTECTIVE_SELL", "x", tp);
        let mut rows = Vec::new();
        let gate = approval::gate_order(&config, &mut rows, "k", "005930", "SELL", 10, hard);
        assert_eq!(matches!(gate, approval::ApprovalGate::Approved(10)), expect_auto, "{reason:?}");
    }
}
