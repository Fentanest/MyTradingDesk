//! N7-F: entry candle health and quote-based protection are independent.
//! Reusing a candle close as a protective quote is rejected: it hides outages.

use super::model::WatchBotProtection;
use super::*;
use std::collections::HashSet;

pub(super) fn entry_signal(
    mut signal: strategy::SignalResult,
    candle_health: &Result<(), String>,
    price_is_live: bool,
) -> strategy::SignalResult {
    if matches!(signal.action, strategy::Action::Buy) && (candle_health.is_err() || !price_is_live)
    {
        signal.action = strategy::Action::Hold;
        signal.strength = 0.0;
        signal.reason = candle_health
            .as_ref()
            .err()
            .cloned()
            .unwrap_or_else(|| "entry_quote_unavailable".into());
    }
    signal
}

fn protection_required(config: &WatchBotJobConfig, row: &WatchBotStockRuntime) -> bool {
    row.strategy_qty.unwrap_or_default() > 0
        && [
            config.protective_stop_price,
            config.protective_take_profit_price,
        ]
        .into_iter()
        .flatten()
        .any(|p| p.is_finite() && p > 0.0)
}

/// Emits once per symbol/cycle, including rechecks after slow graph/order reads.
/// The caller resets the set each cycle, so persistent outages keep alerting.
/// Native stop identifiers are intentionally never changed by quote health.
pub(super) fn observe_protection(
    row: &mut WatchBotStockRuntime,
    config: &WatchBotJobConfig,
    quote: Option<&GatewayBatchPrice>,
    now: chrono::DateTime<Utc>,
    events: &mut Vec<WatchBotEvent>,
    alerted_this_cycle: &mut HashSet<String>,
) -> Option<&'static str> {
    observe_protection_exit(row, config, quote, now, events, alerted_this_cycle).map(|(reason, _)| reason)
}

/// Same observation, also reporting whether the stop or the target was breached.
pub(super) fn observe_protection_exit(
    row: &mut WatchBotStockRuntime,
    config: &WatchBotJobConfig,
    quote: Option<&GatewayBatchPrice>,
    now: chrono::DateTime<Utc>,
    events: &mut Vec<WatchBotEvent>,
    alerted_this_cycle: &mut HashSet<String>,
) -> Option<(&'static str, super::execution_quality::ProtectiveExitKind)> {
    let live = quote.filter(|q| {
        q.price.is_finite()
            && q.price > 0.0
            && super::gateway::gateway_price_is_fresh_at(q.recv_ts, now.timestamp_millis())
    });
    let required = protection_required(config, row);
    let status = if required && live.is_none() {
        "degraded"
    } else {
        "active"
    };
    if row.protection.protection_status != status || row.protection.since.is_none() {
        row.protection.since = Some(now.to_rfc3339());
    }
    row.protection.protection_status = status.into();
    if let Some(q) = live {
        row.protection.last_fresh_quote_at =
            chrono::DateTime::from_timestamp_millis(q.recv_ts).map(|ts| ts.to_rfc3339());
    }
    let observed = quote.map(|q| q.recv_ts).filter(|ts| *ts > 0).or_else(|| {
        row.protection
            .last_fresh_quote_at
            .as_deref()
            .and_then(|ts| chrono::DateTime::parse_from_rfc3339(ts).ok())
            .map(|ts| ts.timestamp_millis())
    });
    row.protection.quote_age = observed.map(|ts| now.timestamp_millis().saturating_sub(ts));
    row.protection.reason = if !required {
        Some("protection_not_required".into())
    } else if live.is_none() {
        Some("protective_price_unavailable".into())
    } else {
        None
    };
    if required && live.is_none() && alerted_this_cycle.insert(row.code.to_ascii_uppercase()) {
        push_event(events, new_event("protective_price_unavailable", "critical",
            Some(&row.code), Some(&row.name),
            "최근 시세가 없어 보호 가격 판단을 보류합니다. 증권사에 걸어 둔 보호 주문은 유지합니다.".into(),
            config.dry_run, None).alert("system_error"));
    }
    live.and_then(|q| {
        super::execution_quality::protective_exit(
            row.strategy_qty.unwrap_or_default(),
            q.price,
            config.protective_stop_price,
            config.protective_take_profit_price,
        )
    })
}

pub(super) fn aggregate_protection(job: &mut WatchBotPersistedJob) {
    let rows = job
        .stocks
        .iter()
        .filter(|r| protection_required(&job.config, r))
        .collect::<Vec<_>>();
    let mut protection = rows
        .iter()
        .filter(|r| r.protection.protection_status == "degraded")
        .min_by_key(|r| &r.protection.since)
        .or_else(|| {
            rows.iter()
                .min_by_key(|r| &r.protection.last_fresh_quote_at)
        })
        .map(|r| r.protection.clone())
        .unwrap_or_else(|| WatchBotProtection {
            protection_status: "active".into(),
            since: Some(now_rfc3339()),
            reason: Some("protection_not_required".into()),
            ..WatchBotProtection::default()
        });
    if job.runtime.protection.protection_status == protection.protection_status
        && job.runtime.protection.since.is_some()
    {
        protection.since = job.runtime.protection.since.clone();
    }
    job.runtime.protection = protection;
}

#[cfg(test)]
mod tests {
    use super::super::*;
    use super::{aggregate_protection, entry_signal, observe_protection};
    use std::collections::{BTreeMap, HashSet};

    #[test]
    fn n7f_fresh_baseline() {
        let builder = serde_json::json!({"algorithm":{"graph":{
            "entryTrigger":"bar_close",
            "nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","title":"fixture-entry","data":{"action":"buy"}}
            ],
            "edges":[{"source":"trigger","target":"buy"}]
        }}});
        let plan =
            crate::graph_runtime::model::build_plan_from_builder_state(&builder, &BTreeMap::new())
                .unwrap()
                .unwrap();
        let candles = vec![
            crate::candle::Candle::new(1788483600, 100.0, 101.0, 99.0, 100.0, 10.0),
            crate::candle::Candle::new(1788483660, 100.0, 101.0, 99.0, 100.0, 10.0),
        ];
        let signal = crate::graph_runtime::interpreter::evaluate_graph_plan(
            &plan,
            &WatchBotStockRuntime::default(),
            &candles,
        )
        .unwrap();
        let signal = entry_signal(
            strategy::SignalResult {
                code: "005930".into(),
                name: String::new(),
                strength: 1.0,
                reason: signal.reason,
                action: signal.action,
            },
            &Ok(()),
            true,
        );
        let signals = usize::from(matches!(signal.action, crate::strategy::Action::Buy));
        let mut job = fixture_job();
        let now = Utc::now();
        let quote = GatewayBatchPrice {
            price: 90.0,
            recv_ts: now.timestamp_millis(),
            ..Default::default()
        };
        let protective = usize::from(
            observe_protection(
                &mut job.stocks[0],
                &job.config,
                Some(&quote),
                now,
                &mut job.events,
                &mut HashSet::new(),
            )
            .is_some(),
        );
        println!("N7-F fresh fixture: entry_signals={signals}, protective_decisions={protective}, broker_requests=0");
        assert_eq!((signals, protective), (1, 1));
    }

    fn fixture_job() -> WatchBotPersistedJob {
        serde_json::from_value(serde_json::json!({
            "config": {"id":"n7f", "name":"fixture", "strategy_name":"fixture", "stocks":[{"code":"005930"}],
                "market_session":"J", "dry_run":true, "allow_overnight":true, "protective_stop_price":95.0},
            "stocks":[{"code":"005930", "strategy_qty":10, "broker_stop_order_no":"native-stop", "broker_stop_org_no":"native-org"}]
        })).unwrap()
    }

    #[tokio::test]
    async fn n7f_evaluation_cycle_with_mock_gateway_never_sends_a_broker_request() {
        use std::sync::{
            atomic::{AtomicBool, AtomicUsize, Ordering},
            Arc,
        };
        let test_temp = crate::test_temp::TestTempDir::new("n7f-cycle");
        let root = test_temp.path().to_path_buf();
        let quotes_enabled = Arc::new(AtomicBool::new(false));
        let non_get = Arc::new(AtomicUsize::new(0));
        let app = axum::Router::new().fallback({
            let enabled = quotes_enabled.clone();
            let non_get = non_get.clone();
            move |request: axum::extract::Request| {
                let enabled = enabled.clone(); let non_get = non_get.clone();
                async move {
                    if request.method() != axum::http::Method::GET { non_get.fetch_add(1, Ordering::SeqCst); }
                    let value = if request.uri().path().contains("/history-cache/") {
                        // Fresh previous-session daily bar (W8-a: dry-run needs a verified bar;
                        // the stale-bar block is asserted in w1_safety_tests).
                        super::super::w1_safety_tests::previous_day_history(request.uri(), Some(90.0))
                    } else if request.uri().path() == "/api/markets/realtime/prices" {
                        serde_json::json!({"quotes": if enabled.load(Ordering::SeqCst) {
                            vec![serde_json::json!({"code":"005930", "price":90.0, "recv_ts":Utc::now().timestamp_millis()})]
                        } else { vec![] }})
                    } else { serde_json::json!({}) };
                    axum::Json(value)
                }
            }
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move {
            axum::serve(listener, app).await.unwrap();
        });
        std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
        std::fs::create_dir_all(root.join("candle-store/krx/D")).unwrap();
        let today = Utc::now()
            .with_timezone(&crate::util::kst_offset())
            .date_naive();
        let previous = today.pred_opt().unwrap();
        let entries = super::super::w1_safety_tests::fixture_calendar();
        crate::wts_calendar::write_fixture(&root, entries.clone());
        std::fs::write(
            root.join("shared/market-calendar/market-ledger.json"),
            serde_json::to_vec(&serde_json::json!({
                "schema_version":2,"generated_at":Utc::now().to_rfc3339(),"entries":entries
            }))
            .unwrap(),
        )
        .unwrap();
        let stale = previous
            .pred_opt()
            .unwrap()
            .and_hms_opt(0, 0, 0)
            .unwrap()
            .and_utc()
            .timestamp();
        let first = stale - 500 * 86400;
        // W1/B1: dry-run honours the stale-candle gate like live orders, so the
        // N7-F quote outage/recovery runs on a fresh previous-session daily bar.
        // The stale-bar block is asserted in w1_safety_tests.
        let fresh_bar = previous.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
        std::fs::write(
            root.join("candle-store/krx/D/005930.csv"),
            format!("{first},90,90,90,90,10\n{stale},90,90,90,90,10\n{fresh_bar},90,90,90,90,10\n"),
        )
        .unwrap();
        // Explicit test state: no credential loader, broker auth, updater or supervisor.
        let state = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::builder().no_proxy().build().unwrap(),
            auth: None,
            ls_auth: None,

            data_root: root.to_str().unwrap().into(),
            gateway_internal_url: url.clone(),
            context_service_url: url,
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: WatchBotManager::default(),
        });
        let manager = state.watch_bot.clone();
        let mut job = fixture_job();
        job.config.execution_provider = "ls".into();
        job.config.strategy_kind = "graph".into();
        job.config.builder_state = Some(serde_json::json!({"algorithm":{"graph":{
            "entryTrigger":"bar_close", "nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","title":"fixture-entry","data":{"action":"buy"}}
            ], "edges":[{"source":"trigger","target":"buy"}]
        }}}));
        let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        upsert_workspace_job(&mut workspace, job);
        manager.inner.lock().await.workspaces.insert(
            workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
            workspace,
        );
        for cycle in 1..=2 {
            manager
                .evaluate_job_once(
                    state.clone(),
                    "fixture",
                    "prod",
                    WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                    "n7f",
                )
                .await
                .unwrap();
            let snapshot = manager
                .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
                .await;
            let job = &snapshot.jobs[0];
            assert_eq!(job.stocks[0].last_signal_action.as_deref(), Some("HOLD"));
            assert_eq!(
                job.stocks[0].broker_stop_order_no.as_deref(),
                Some("native-stop")
            );
            assert_eq!(job.runtime.protection.protection_status, "degraded");
            assert_eq!(
                job.events
                    .iter()
                    .filter(|e| e.kind == "protective_price_unavailable")
                    .count(),
                cycle
            );
            assert!(job.fills.is_empty());
        }
        quotes_enabled.store(true, Ordering::SeqCst);
        manager
            .evaluate_job_once(
                state.clone(),
                "fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                "n7f",
            )
            .await
            .unwrap();
        let snapshot = manager
            .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
            .await;
        let job = &snapshot.jobs[0];
        assert_eq!(job.stocks[0].last_signal_action.as_deref(), Some("HOLD"));
        assert_eq!(
            job.fills.len(),
            1,
            "fresh quote alone must restore protective dry-run SELL: {:?}",
            job.events
        );
        assert_eq!(non_get.load(Ordering::SeqCst), 0);
        println!("N7-F actual evaluation mock: stale/no quote cycles=2, BUY=0, protective_fills=0, critical=2, native_stop=preserved; quote recovery: protective_dry_fills=1, broker_requests=0");
        let mut forced = fixture_job();
        forced.config = job.config.clone();
        forced.config.id = "n7f-force".into();
        forced.config.allow_overnight = Some(false);
        forced.config.force_exit_at_hhmm = Some("00:00".into());
        forced.config.protective_stop_price = None;
        {
            let mut inner = manager.inner.lock().await;
            let workspace = inner
                .workspaces
                .get_mut(&workspace_key(
                    "fixture",
                    "prod",
                    WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                ))
                .unwrap();
            upsert_workspace_job(workspace, forced);
            save_workspace_file_with_head(&state.data_root, workspace).unwrap();
        }
        for enabled in [false, true] {
            quotes_enabled.store(enabled, Ordering::SeqCst);
            manager
                .evaluate_job_once(
                    state.clone(),
                    "fixture",
                    "prod",
                    WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                    "n7f-force",
                )
                .await
                .unwrap();
            let snapshot = manager
                .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
                .await;
            let forced = snapshot
                .jobs
                .iter()
                .find(|j| j.config.id == "n7f-force")
                .unwrap();
            assert_eq!(
                forced.fills.len(),
                usize::from(enabled),
                "force exit needs a fresh quote, fresh candles never stand in for it"
            );
        }
        assert_eq!(non_get.load(Ordering::SeqCst), 0);
        println!("N7-F force-exit actual mock: no quote fills=0, fresh quote fills=1; broker_requests=0");
        let fresh_end = previous.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
        std::fs::write(
            root.join("candle-store/krx/D/005930.csv"),
            format!("{first},90,90,90,90,10\n{stale},90,90,90,90,10\n{fresh_end},90,90,90,90,10\n"),
        )
        .unwrap();
        let mut fresh_job = fixture_job();
        fresh_job.config = job.config.clone();
        fresh_job.config.id = "n7f-fresh".into();
        {
            let mut inner = manager.inner.lock().await;
            let workspace = inner
                .workspaces
                .get_mut(&workspace_key(
                    "fixture",
                    "prod",
                    WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                ))
                .unwrap();
            upsert_workspace_job(workspace, fresh_job);
            save_workspace_file_with_head(&state.data_root, workspace).unwrap();
        }
        manager
            .evaluate_job_once(
                state.clone(),
                "fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                "n7f-fresh",
            )
            .await
            .unwrap();
        let snapshot = manager
            .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
            .await;
        let fresh_job = snapshot
            .jobs
            .iter()
            .find(|j| j.config.id == "n7f-fresh")
            .unwrap();
        // N2 §3: ConfirmedClosed blocks new BUY even when candles and quotes
        // are fresh; SELL/protective risk handling must continue on that day.
        assert_eq!(
            fresh_job.stocks[0].last_signal_action.as_deref(),
            Some("HOLD")
        );
        assert_eq!(fresh_job.fills.len(), 1);
        assert_eq!(non_get.load(Ordering::SeqCst), 0);
        println!("N7-F actual fresh store+quote mock on N2 ConfirmedClosed: entry_signals=0, protective_dry_fills=1, broker_requests=0");
        server.abort();
    }

    #[test]
    fn n7f_invalid_or_future_quote_cannot_activate_protection() {
        let now = Utc::now();
        for (price, timestamp) in [
            (0.0, now.timestamp_millis()),
            (f64::NAN, now.timestamp_millis()),
            (90.0, 0),
            (90.0, now.timestamp_millis() + 1),
            (90.0, now.timestamp_millis() - 10_001),
        ] {
            let mut job = fixture_job();
            let quote = GatewayBatchPrice {
                price,
                recv_ts: timestamp,
                ..Default::default()
            };
            assert!(observe_protection(
                &mut job.stocks[0],
                &job.config,
                Some(&quote),
                now,
                &mut job.events,
                &mut HashSet::new()
            )
            .is_none());
            assert_eq!(job.stocks[0].protection.protection_status, "degraded");
            assert!(job.stocks[0].protection.last_fresh_quote_at.is_none());
            assert_eq!(job.events.len(), 1);
        }
    }

    #[test]
    fn n7f_quote_expiry_rechecks_emit_one_critical_per_cycle() {
        let mut job = fixture_job();
        let now = Utc::now();
        let mut alerted = HashSet::new();
        for _ in 0..3 {
            observe_protection(
                &mut job.stocks[0],
                &job.config,
                None,
                now,
                &mut job.events,
                &mut alerted,
            );
        }
        assert_eq!(job.events.len(), 1);
        alerted.clear();
        observe_protection(
            &mut job.stocks[0],
            &job.config,
            None,
            now,
            &mut job.events,
            &mut alerted,
        );
        assert_eq!(job.events.len(), 2);
    }

    #[test]
    fn n7f_legacy_workspace_can_commit_its_first_protection_update() {
        fn strip_protection(value: &mut serde_json::Value) {
            match value {
                serde_json::Value::Object(object) => {
                    if object.contains_key("protection_status") {
                        for key in [
                            "protection_status",
                            "since",
                            "last_fresh_quote_at",
                            "quote_age",
                            "reason",
                        ] {
                            object.remove(key);
                        }
                    }
                    for value in object.values_mut() {
                        strip_protection(value);
                    }
                }
                serde_json::Value::Array(array) => {
                    for value in array {
                        strip_protection(value);
                    }
                }
                _ => {}
            }
        }
        let test_temp = crate::test_temp::TestTempDir::new("n7f-legacy");
        let root = test_temp.path().to_path_buf();
        let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        workspace.jobs.push(fixture_job());
        workspace.jobs[0]
            .ownership
            .positions
            .insert("005930".into(), WatchBotOwnedPosition::default());
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let path = super::super::persistence::workspace_file_path(
            root.to_str().unwrap(),
            "fixture",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        let mut value = serde_json::to_value(&workspace).unwrap();
        strip_protection(&mut value);
        std::fs::write(&path, serde_json::to_vec(&value).unwrap()).unwrap();
        let mut loaded = super::super::persistence::load_all_workspaces(root.to_str().unwrap())
            .workspaces
            .remove(0);
        let before = loaded.clone();
        loaded.jobs[0].runtime.protection.since = Some(now_rfc3339());
        super::super::persistence::save_workspace_file_or_restore(
            root.to_str().unwrap(),
            &mut loaded,
            before,
        )
        .unwrap();
        assert_eq!(
            loaded.jobs[0].runtime.protection.protection_status,
            "degraded"
        );
        let reloaded = super::super::persistence::load_all_workspaces(root.to_str().unwrap());
        assert_eq!(
            reloaded.workspaces[0].jobs[0].runtime.protection.since,
            loaded.jobs[0].runtime.protection.since
        );
    }

    #[test]
    fn n7f_stale_store_no_quote_is_durable_and_quote_recovery_keeps_protection() {
        let test_temp = crate::test_temp::TestTempDir::new("n7f-stale");
        let root = test_temp.path().to_path_buf();
        // Fixed stale-history input; the remaining assertions exercise WTS safety.
        let health = Err("historical_data_unavailable: stale candle fixture".to_string());
        let buy = || strategy::SignalResult {
            code: "005930".into(),
            name: String::new(),
            strength: 1.0,
            reason: "cached-entry".into(),
            action: strategy::Action::Buy,
        };
        let mut job = fixture_job();
        let now = chrono::DateTime::from_timestamp(1788483720, 0).unwrap();
        for cycle in 0..2 {
            assert!(matches!(
                entry_signal(buy(), &health, false).action,
                strategy::Action::Hold
            ));
            assert!(observe_protection(
                &mut job.stocks[0],
                &job.config,
                None,
                now + chrono::Duration::seconds(cycle),
                &mut job.events,
                &mut HashSet::new()
            )
            .is_none());
            aggregate_protection(&mut job);
            assert_eq!(job.events.len(), cycle as usize + 1);
            assert_eq!(
                job.events.last().unwrap().kind,
                "protective_price_unavailable"
            );
            assert_eq!(job.events.last().unwrap().level, "critical");
            assert_eq!(job.runtime.protection.protection_status, "degraded");
            assert_eq!(
                job.stocks[0].broker_stop_order_no.as_deref(),
                Some("native-stop")
            );
        }
        let since = job.runtime.protection.since.clone();
        let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        workspace.jobs.push(job);
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let mut job = super::super::persistence::load_all_workspaces(root.to_str().unwrap())
            .workspaces
            .remove(0)
            .jobs
            .remove(0);
        assert_eq!(job.runtime.protection.since, since);
        let fresh = GatewayBatchPrice {
            price: 90.0,
            recv_ts: now.timestamp_millis(),
            ..Default::default()
        };
        assert!(matches!(
            entry_signal(buy(), &health, true).action,
            strategy::Action::Hold
        ));
        assert!(observe_protection(
            &mut job.stocks[0],
            &job.config,
            Some(&fresh),
            now,
            &mut job.events,
            &mut HashSet::new()
        )
        .is_some());
        aggregate_protection(&mut job);
        assert_eq!(job.runtime.protection.protection_status, "active");
        assert_eq!(job.runtime.protection.quote_age, Some(0));
        assert!(job.runtime.protection.last_fresh_quote_at.is_some());
        let json = serde_json::to_value(job_summary(&job)).unwrap();
        assert_eq!(json["protection_status"], "active");
        let stale = now + chrono::Duration::seconds(11);
        assert!(observe_protection(
            &mut job.stocks[0],
            &job.config,
            Some(&fresh),
            stale,
            &mut job.events,
            &mut HashSet::new()
        )
        .is_none());
        assert_eq!(job.stocks[0].protection.quote_age, Some(11000));
        assert!(matches!(
            entry_signal(buy(), &Ok(()), false).action,
            strategy::Action::Hold
        ));
        let mut sell = buy();
        sell.action = strategy::Action::Sell;
        assert!(matches!(
            entry_signal(sell, &health, true).action,
            strategy::Action::Sell
        ));
        println!("N7-F stale fixture: entry_signals=0, protective_decisions=0, critical=1/cycle, native_stop=unchanged; fresh_quote_only: entry_signals=0, protective_decisions=1; external_requests=0");
    }
}
