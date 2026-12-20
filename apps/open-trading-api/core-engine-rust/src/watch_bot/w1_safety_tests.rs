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
            let bypassed = matches!(gate, ApprovalGate::ApprovedAutoProtective(5));
            assert_eq!(bypassed, expect_bypass && *protective, "{label} allow={allow}");
            if !bypassed {
                assert!(matches!(gate, ApprovalGate::Awaiting), "{label} allow={allow}");
            }
        }
    }
}

// A BUY the user approved in the queue is plain `Approved`: it must never be
// reported as the audited auto-protective exception.
#[test]
fn w1_queue_approved_buy_is_approved_not_auto_protective() {
    use approval::{decide_candidate, gate_order, ApprovalGate};
    for allow in [false, true] {
        let config = manual_config(allow);
        let mut rows = Vec::new();
        assert!(matches!(gate_order(&config, &mut rows, "buy-key", "005930", "BUY", 5, false), ApprovalGate::Awaiting));
        let id = rows[0].id.clone();
        decide_candidate(&mut rows, &id, "approve", Some(5), None).unwrap();
        assert!(matches!(gate_order(&config, &mut rows, "buy-key", "005930", "BUY", 5, false), ApprovalGate::Approved(5)), "allow={allow}");
    }
    let mut automatic = manual_config(false);
    automatic.approval_mode = "automatic".into();
    assert!(matches!(gate_order(&automatic, &mut Vec::new(), "k", "005930", "BUY", 5, false), ApprovalGate::Approved(5)));
}

#[test]
fn w1_allow_auto_protective_exit_defaults_false_for_legacy_json() {
    let legacy: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"old","name":"old","strategy_name":"old","approval_mode":"manual"})).unwrap();
    assert!(!legacy.allow_auto_protective_exit);
    let on: WatchBotJobConfig = manual_config(true);
    assert!(on.allow_auto_protective_exit);
}

fn kst_today() -> chrono::NaiveDate {
    chrono::Utc::now().with_timezone(&crate::util::kst_offset()).date_naive()
}

/// Calendar fixture shared with the `freshness` tests: ordinary weekdays plus the
/// previous calendar day, weekends closed, today ConfirmedClosed (N2 §3).
pub(super) fn fixture_calendar() -> Vec<crate::candle_expectations::MarketCalendarEntry> {
    use chrono::Datelike;
    let today = kst_today();
    let previous = today.pred_opt().unwrap();
    let mut entries = Vec::new();
    let mut date = today - chrono::Duration::days(400);
    while date <= today {
        entries.push(if date == today {
            crate::candle_expectations::tests::entry("kr", "krx", date, crate::candle_expectations::CalendarState::ConfirmedClosed)
        } else if date == previous || date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry("kr", "krx", date, crate::candle_expectations::CalendarState::ConfirmedClosed)
        });
        date = date.succ_opt().unwrap();
    }
    // The J session date rolls to the next trading day after the close, so the
    // following fortnight needs calendar rows too.
    for ahead in 1..=14 {
        let date = today + chrono::Duration::days(ahead);
        entries.push(if date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry("kr", "krx", date, crate::candle_expectations::CalendarState::ConfirmedClosed)
        });
    }
    entries
}

/// Mock `/history-cache/` answer: one daily row per ordinary day of the requested
/// window (the bars the calendar expects) when `close` is given, else none.
pub(super) fn previous_day_history(uri: &axum::http::Uri, close: Option<f64>) -> serde_json::Value {
    use chrono::Datelike;
    let today = kst_today();
    let previous = today.pred_opt().unwrap();
    let (mut from, mut to) = (String::new(), String::from("99999999"));
    for part in uri.query().unwrap_or("").split('&') {
        if let Some(v) = part.strip_prefix("from=") { from = v.replace('-', ""); }
        if let Some(v) = part.strip_prefix("to=") { to = v.replace('-', ""); }
    }
    let mut rows = Vec::new();
    if let Some(c) = close {
        let mut date = previous;
        for _ in 0..40 {
            let text = date.format("%Y%m%d").to_string();
            if (date == previous || date.weekday().num_days_from_monday() < 5)
                && from.as_str() <= text.as_str() && text.as_str() <= to.as_str() {
                rows.push(serde_json::json!({"stck_bsop_date":text,"stck_oprc":c,"stck_hgpr":c,"stck_lwpr":c,"stck_clpr":c,"acml_vol":10}));
            }
            date -= chrono::Duration::days(1);
        }
    }
    rows.reverse();
    serde_json::json!({"rt_cd":"0","output2":rows})
}

/// Daily rows for every weekday of the requested window up to `last` (`%Y%m%d`).
pub(super) fn fresh_daily_history(uri: &axum::http::Uri, last: &str, close: f64) -> serde_json::Value {
    use chrono::Datelike;
    let (mut from, mut to) = (String::new(), String::from("99999999"));
    for part in uri.query().unwrap_or("").split('&') {
        if let Some(v) = part.strip_prefix("from=") { from = v.replace('-', ""); }
        if let Some(v) = part.strip_prefix("to=") { to = v.replace('-', ""); }
    }
    let end = chrono::NaiveDate::parse_from_str(last, "%Y%m%d").unwrap();
    let mut rows = Vec::new();
    let mut date = end;
    for _ in 0..30 {
        let text = date.format("%Y%m%d").to_string();
        if date.weekday().num_days_from_monday() < 5 && from.as_str() <= text.as_str() && text.as_str() <= to.as_str() {
            rows.push(serde_json::json!({"stck_bsop_date":text,"stck_oprc":close,"stck_hgpr":close,"stck_lwpr":close,"stck_clpr":close,"acml_vol":10}));
        }
        date -= chrono::Duration::days(1);
    }
    rows.reverse();
    serde_json::json!({"rt_cd":"0","output2":rows})
}

pub(super) struct Harness {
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
    let history_close = fresh_candle_close;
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
                let value = if request.uri().path().contains("/history-cache/") {
                    previous_day_history(request.uri(), history_close)
                } else if request.uri().path() == "/api/markets/realtime/prices" {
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
    let entries = fixture_calendar();
    crate::wts_calendar::write_fixture(&root, entries.clone());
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

async fn run(h: &Harness, mut job: WatchBotPersistedJob) -> WatchBotPersistedJob {
    observation_inputs::fixture_activated(&mut job);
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

/// Re-enter the position in place (same workspace, same persisted revision) and
/// evaluate once more.
async fn reenter_and_run_again(h: &Harness, id: &str, qty: u64) -> WatchBotPersistedJob {
    let manager = h.state.watch_bot.clone();
    {
        let mut inner = manager.inner.lock().await;
        let workspace = inner.workspaces.get_mut(&workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)).unwrap();
        let job = workspace.jobs.iter_mut().find(|j| j.config.id == id).unwrap();
        job.stocks[0].strategy_qty = Some(qty);
        save_workspace_file_with_head(&h.state.data_root, workspace).unwrap();
    }
    manager.evaluate_job_once(h.state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, id).await.unwrap();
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
    use execution_quality::{protective_exit, ProtectiveExitKind};
    let stop = protective_exit(10, 94.0, Some(95.0), Some(110.0)).map(|(_, kind)| kind);
    let target = protective_exit(10, 111.0, Some(95.0), Some(110.0)).map(|(_, kind)| kind);
    assert_eq!(stop, Some(ProtectiveExitKind::Stop));
    assert_eq!(target, Some(ProtectiveExitKind::TakeProfit));
    assert_eq!(protective_exit(10, 100.0, Some(95.0), Some(110.0)), None);
    let config = manual_config(true);
    for (kind, expect_auto) in [(stop, true), (target, false)] {
        let tp = kind == Some(ProtectiveExitKind::TakeProfit);
        let hard = protect_ledger::is_hard_protective_exit(Side::Sell, false, "PROTECTIVE_SELL", "x", tp);
        let mut rows = Vec::new();
        let gate = approval::gate_order(&config, &mut rows, "k", "005930", "SELL", 10, hard);
        assert_eq!(matches!(gate, approval::ApprovalGate::ApprovedAutoProtective(10)), expect_auto, "{kind:?}");
    }
}

// Cycle level: an ordinary strategy SELL still waits out the cooldown, and the same
// job without a recent attempt does fill (so the skip is the cooldown, nothing else).
#[tokio::test]
async fn w1_ordinary_sell_keeps_cooldown_in_a_real_cycle() {
    let no_stop = |extra: serde_json::Value| { let mut v = serde_json::json!({"config":{"protective_stop_price":null}}); merge(&mut v, extra); v };
    let recent = (chrono::Utc::now() - chrono::Duration::seconds(5)).to_rfc3339();
    let h = harness(Some(90.0)).await;
    *h.quote.lock().unwrap() = Some(100.0);
    let cooling = run(&h, job("w1-sell-cool", "sell", no_stop(serde_json::json!({"stocks":[{"code":"005930","strategy_qty":10,"last_attempt_at":recent}]})))).await;
    assert!(cooling.fills.is_empty(), "ordinary SELL must wait out the cooldown: {:?}", cooling.events);
    h.server.abort();
    let h = harness(Some(90.0)).await;
    *h.quote.lock().unwrap() = Some(100.0);
    let free = run(&h, job("w1-sell-free", "sell", no_stop(serde_json::json!({})))).await;
    assert_eq!(free.fills.len(), 1, "control without cooldown must fill: {:?}", free.events);
    h.server.abort();
}

// B2 cycle level: after a first protective exit and a re-entry, the second
// PROTECTIVE_SELL is not swallowed by the constant HOLD:0 duplicate key.
#[tokio::test]
async fn w1_second_protective_sell_after_reentry_fills_in_a_real_cycle() {
    let h = harness(Some(90.0)).await;
    *h.quote.lock().unwrap() = Some(90.0);
    let first = run(&h, job("w1-twice", "buy", serde_json::json!({}))).await;
    assert_eq!(first.fills.len(), 1, "{:?}", first.events);
    let first_key = first.stocks[0].last_processed_signal_key.clone().unwrap();
    assert!(!first_key.starts_with("HOLD"), "{first_key}");
    // Re-entered position (10 shares again), same price breach.
    let second = reenter_and_run_again(&h, "w1-twice", 10).await;
    assert_eq!(second.fills.len(), 2, "second protective exit must not be deduplicated: {:?}", second.events);
    assert_ne!(second.stocks[0].last_processed_signal_key.as_deref(), Some(first_key.as_str()));
    h.server.abort();
}

// W8-a boundary (the counterpart of the N7-F tests in freshness.rs, which run on a
// FRESH bar): with a STALE bar a live quote through the stop still must not produce a
// dry-run protective fill. Quote-only protection is not exempt from the candle gate.
#[tokio::test]
async fn w1_w8a_dry_run_stale_candles_block_quote_protection_sell() {
    let h = harness(None).await;
    *h.quote.lock().unwrap() = Some(90.0); // below the 95 stop
    let after = run(&h, job("w1-w8a", "buy", serde_json::json!({}))).await;
    assert!(after.fills.is_empty(), "{:?}", after.events);
    assert_eq!(after.runtime.total_dry_runs, 0);
    assert!(after.stocks[0].last_attempt_at.is_none(), "blocked attempt must not start cooldown");
    assert!(after.events.iter().any(|e| e.dry_run && e.message.contains("봉 신선도 미확인")), "{:?}", after.events);
    assert_eq!(h.non_get.load(Ordering::SeqCst), 0);
    h.server.abort();
}

/// WTS #162 safety (a)+(c): `POSITION_SIZING_INVALID` protection-only mode still enforces the
/// stale-candle guard — a STALE bar blocks protective SELL (0 fills, 0 BUYs, no cooldown),
/// while the FRESH-bar control executes the protective SELL (1 SELL fill, 0 BUYs).
#[tokio::test]
async fn issue_162_protection_only_invalid_sizing_blocks_stale_bars_and_fills_on_fresh_bars() {
    let bad_sizing = || serde_json::json!({
        "config": {"builder_state": {"positionSizing": {"enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": -100}}}
    });
    // Fresh-bar control: enters protection-only, fills protective SELL, 0 BUYs.
    let fresh = harness(Some(90.0)).await;
    *fresh.quote.lock().unwrap() = Some(90.0); // below the 95 stop
    let after_fresh = run(&fresh, job("w162-fresh", "buy", bad_sizing())).await;
    assert_eq!(after_fresh.runtime.buy_halt.as_ref().map(|h| h.reason.as_str()), Some("STRATEGY_PARAM_INVALID_PROTECTION_ONLY"));
    assert!(after_fresh.runtime.last_error.as_deref().is_some_and(|e| e.contains("POSITION_SIZING_INVALID")), "{:?}", after_fresh.runtime.last_error);
    assert_eq!(after_fresh.fills.len(), 1, "fresh control must execute protective SELL: {:?}", after_fresh.events);
    assert_eq!(after_fresh.fills[0].side, "SELL");
    assert!(after_fresh.fills.iter().all(|f| f.side != "BUY"), "protection-only must emit 0 BUYs");
    assert_eq!(fresh.non_get.load(Ordering::SeqCst), 0);
    fresh.server.abort();

    // Stale-bar case: enters protection-only, MUST block even protective SELL.
    let stale = harness(None).await;
    *stale.quote.lock().unwrap() = Some(90.0); // below the 95 stop
    let after_stale = run(&stale, job("w162-stale", "buy", bad_sizing())).await;
    assert_eq!(after_stale.runtime.buy_halt.as_ref().map(|h| h.reason.as_str()), Some("STRATEGY_PARAM_INVALID_PROTECTION_ONLY"));
    assert!(after_stale.runtime.last_error.as_deref().is_some_and(|e| e.contains("POSITION_SIZING_INVALID")), "{:?}", after_stale.runtime.last_error);
    assert!(after_stale.fills.is_empty(), "stale bar must block protective SELL in protection-only: {:?}", after_stale.events);
    assert_eq!(after_stale.runtime.total_dry_runs, 0);
    assert!(after_stale.stocks[0].last_attempt_at.is_none(), "blocked attempt must not start cooldown");
    assert_eq!(after_stale.stocks[0].last_order_status.as_deref(), Some("stale_candles"));
    assert!(after_stale.events.iter().any(|e| e.dry_run && e.message.contains("봉 신선도 미확인")), "{:?}", after_stale.events);
    assert_eq!(stale.non_get.load(Ordering::SeqCst), 0);
    stale.server.abort();
}

// S2 safety tests reuse this module's mock harness.
pub(super) fn job_for_s2(id: &str, risk: serde_json::Value, graph_state: serde_json::Value) -> WatchBotPersistedJob {
    let mut v = serde_json::json!({
        "config": {"protective_stop_price":null,"builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
            {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
            {"id":"risk","kind":"risk","data":{"rule":"RULE"}},
            {"id":"sell","kind":"action","title":"Sell","data":{"action":"sell"}}],
            "edges":[{"source":"trigger","target":"risk"},{"source":"risk","target":"sell","branch":"true"}]}},"risk":risk}},
        "stocks":[{"code":"005930","strategy_qty":10,"graph_state":graph_state}]});
    let rule = if risk.get("timeStop").is_some() { "time_stop" } else if risk.get("takeProfit").is_some() { "take_profit" } else { "stop_loss" };
    v["config"]["builder_state"]["algorithm"]["graph"]["nodes"][1]["data"]["rule"] = rule.into();
    job(id, "sell", v)
}
pub(super) async fn harness_for_s2(close: Option<f64>) -> Harness { harness(close).await }
pub(super) async fn run_for_s2(h: &Harness, job: WatchBotPersistedJob) -> WatchBotPersistedJob { run(h, job).await }
impl Harness {
    pub(super) fn non_get_count(&self) -> usize { self.non_get.load(Ordering::SeqCst) }
    pub(super) fn abort(&self) { self.server.abort(); }
}

/// P1-23 (#162): POSITION_SIZING_INVALID protection-only mode must run the YAML
/// protective exits (`risk.stop_loss`, `trailing_stop`, `break_even`,
/// `profit_protect`, `time_stop.max_bars`) for held symbols while emitting zero
/// BUYs for flat symbols of the same job.
#[tokio::test]
async fn issue_162_protection_only_runs_yaml_protective_exits_and_never_buys_flat_symbols() {
    let bad_sizing = serde_json::json!({
        "enabled": true, "basis": "equity_pct", "value": 10, "fixedCash": -100
    });
    struct Scenario {
        name: &'static str,
        risk: serde_json::Value,
        peak: Option<f64>,
        graph_state: serde_json::Value,
        protect_peak: Option<f64>,
        expected_reason: Option<&'static str>,
        expected_key_prefix: Option<&'static str>,
    }
    let scenarios = [
        Scenario {
            name: "stop_loss",
            risk: serde_json::json!({"stopLoss": {"enabled": true, "percent": 10}}),
            peak: None,
            graph_state: serde_json::json!({}),
            protect_peak: None,
            expected_reason: Some("STOP_LOSS"),
            expected_key_prefix: None,
        },
        Scenario {
            name: "trailing_stop",
            risk: serde_json::json!({"trailingStop": {"enabled": true, "percent": 10}}),
            peak: Some(120.0),
            graph_state: serde_json::json!({}),
            protect_peak: Some(120.0),
            expected_reason: None,
            expected_key_prefix: Some("PROTECT_TRAIL:"),
        },
        Scenario {
            name: "break_even",
            risk: serde_json::json!({"breakEven": {"enabled": true, "percent": 5}}),
            peak: Some(110.0),
            graph_state: serde_json::json!({}),
            protect_peak: None,
            expected_reason: Some("BREAK_EVEN"),
            expected_key_prefix: None,
        },
        Scenario {
            name: "time_stop_max_bars",
            risk: serde_json::json!({"timeStop": {"enabled": true, "maxBars": 1}}),
            peak: None,
            graph_state: serde_json::json!({"entry_time": 1}),
            protect_peak: None,
            expected_reason: Some("TIME_STOP"),
            expected_key_prefix: None,
        },
        Scenario {
            name: "profit_protect",
            risk: serde_json::json!({"profitProtect": {
                "enabled": true, "activationProfitPct": 10, "protectProfitPct": 2
            }}),
            peak: None,
            graph_state: serde_json::json!({}),
            protect_peak: Some(120.0),
            expected_reason: None,
            expected_key_prefix: Some("PROTECT_PROFIT:"),
        },
    ];
    for scenario in scenarios {
        let h = harness(Some(90.0)).await;
        *h.quote.lock().unwrap() = Some(90.0);
        let mut held = serde_json::json!({
            "code": "005930",
            "strategy_qty": 10,
            "strategy_avg_entry_price": 100.0,
            "strategy_cost_amount": 1000,
            "graph_state": scenario.graph_state,
        });
        if let Some(peak) = scenario.peak {
            held["strategy_peak_price"] = serde_json::json!(peak);
        }
        let extra = serde_json::json!({
            "config": {
                "protective_stop_price": null,
                "stocks": [{"code": "005930"}, {"code": "000660"}],
                "builder_state": {
                    "positionSizing": bad_sizing,
                    "risk": scenario.risk,
                }
            },
            "stocks": [held, {"code": "000660", "strategy_qty": 0}]
        });
        let mut job = job(&format!("w162-p123-{}", scenario.name), "buy", extra);
        if let Some(peak) = scenario.protect_peak {
            job.stocks[0].protect.peak = Some(peak);
        }
        job.config.stocks = vec![
            serde_json::from_value(serde_json::json!({"code": "005930"})).unwrap(),
            serde_json::from_value(serde_json::json!({"code": "000660"})).unwrap(),
        ];
        let after = if scenario.protect_peak.is_some() {
            let bar = crate::history_cache::Bar {
                bar_observed_at: None,
                current_bar: false,
                provider_received: false,
                candle: crate::candle::Candle::new(100, 90.0, 90.0, 90.0, 90.0, 10.0),
                state: crate::candle_expectations::PeriodState::Closed,
                settlement_at: 101,
            };
            super::protect_ledger::TEST_HISTORY
                .scope((vec![bar], vec![(100, 101)], vec![]), run(&h, job))
                .await
        } else {
            run(&h, job).await
        };
        let label = scenario.name;
        assert_eq!(
            after.runtime.buy_halt.as_ref().map(|h| h.reason.as_str()),
            Some("STRATEGY_PARAM_INVALID_PROTECTION_ONLY"),
            "{label}: {:?}",
            after.runtime.last_error
        );
        assert!(
            after.runtime.last_error.as_deref().is_some_and(|e| e.contains("POSITION_SIZING_INVALID")),
            "{label}: {:?}",
            after.runtime.last_error
        );
        let sells: Vec<_> = after
            .fills
            .iter()
            .filter(|f| f.side == "SELL" && f.stock_code == "005930")
            .collect();
        assert_eq!(sells.len(), 1, "{label}: expected one protective SELL: {:?}", after.events);
        assert_eq!(sells[0].quantity, 10, "{label}");
        assert!(after.fills.iter().all(|f| f.side != "BUY"), "{label}: 0 BUYs: {:?}", after.fills);
        assert!(
            after.fills.iter().all(|f| f.stock_code != "000660"),
            "{label}: flat symbol must not trade: {:?}",
            after.fills
        );
        let held_row = after.stocks.iter().find(|r| r.code == "005930").unwrap();
        if let Some(reason) = scenario.expected_reason {
            assert_eq!(held_row.last_signal_reason.as_deref(), Some(reason), "{label}: {:?}", after.events);
        }
        if let Some(prefix) = scenario.expected_key_prefix {
            assert!(
                held_row.last_processed_signal_key.as_deref().is_some_and(|key| key.starts_with(prefix)),
                "{label}: {:?}",
                held_row.last_processed_signal_key
            );
        }
        h.server.abort();
    }
}

/// P1-19: explicit force_exit_at_hhmm must fire even when allow_overnight stays at
/// its default true; the old `!allow_overnight` guard made it a silent no-op.
#[tokio::test]
async fn force_exit_at_hhmm_fires_with_allow_overnight_true() {
    let h = harness(Some(100.0)).await;
    *h.quote.lock().unwrap() = Some(100.0);
    let extra = serde_json::json!({
        "config": {
            "allow_overnight": true,
            "force_exit_at_hhmm": "00:00",
            "protective_stop_price": null,
            "auto_sell": true
        }
    });
    let after = run(&h, job("p1-19-force", "sell", extra)).await;
    assert_eq!(after.fills.len(), 1, "{:?}", after.events);
    assert_eq!(after.fills[0].side, "SELL");
    assert_eq!(after.fills[0].quantity, 10);
    assert!(
        after.stocks[0]
            .last_processed_signal_key
            .as_deref()
            .is_some_and(|key| key.starts_with("FORCE_SELL:")),
        "{:?}",
        after.stocks[0].last_processed_signal_key
    );
    h.server.abort();
}
