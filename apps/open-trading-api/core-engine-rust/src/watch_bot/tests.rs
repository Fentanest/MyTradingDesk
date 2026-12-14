use super::*;
use chrono::TimeZone;
use std::collections::BTreeMap;

// Share the existing process-wide fixture lock with disabled endpoint readers
// and order_api_tests. Restore consent before releasing it, including on panic.
pub(super) struct MockLiveConsent {
    previous: Option<std::ffi::OsString>,
    _fixture_guard: std::sync::MutexGuard<'static, ()>,
}
impl MockLiveConsent {
    pub(super) fn enable() -> Self {
        let guard = crate::history_cache::lock_owner_tests();
        let previous = std::env::var_os("WTS_LIVE_ORDERS_ENABLED");
        unsafe { std::env::set_var("WTS_LIVE_ORDERS_ENABLED", "true"); }
        Self { previous, _fixture_guard: guard }
    }
}
impl Drop for MockLiveConsent {
    fn drop(&mut self) {
        unsafe {
            if let Some(value) = &self.previous {
                std::env::set_var("WTS_LIVE_ORDERS_ENABLED", value);
            } else {
                std::env::remove_var("WTS_LIVE_ORDERS_ENABLED");
            }
        }
    }
}

#[tokio::test]
async fn sw_p17_saved_daily_invalid_period_rejects_preview_start_and_run_now() {
    let test_temp = crate::test_temp::TestTempDir::new("split-p3k5-f1");
    let root = test_temp.path().to_path_buf();
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(
        &root,
        "http://127.0.0.1:1",
    ));
    let builder = serde_json::json!({"algorithm":{"graph":{"nodes":[{
        "id":"average", "kind":"indicator", "title":"평균",
        "data":{"indicator_id":"sma", "params":{"period":0}}
    }]}}});
    let request = serde_json::from_value(serde_json::json!({
        "stocks":["SYNTHETIC"], "signal_timeframe":"1d", "builder_state":builder
    }))
    .unwrap();
    let response = crate::execute_strategy_at(state.clone(), request, Utc::now())
        .await
        .0;
    assert_eq!(response["status"], "error");
    let reason = response["message"].as_str().unwrap();
    assert!(reason.contains("기간은 1 이상의 정수여야 합니다"));
    let job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({"config":{
        "id":"saved-daily-241", "name":"saved", "strategy_name":"saved",
        "signal_timeframe":"1d", "builder_state":builder, "dry_run":true
    }}))
    .unwrap();
    let mut valid_config = job.config.clone();
    valid_config.builder_state.as_mut().unwrap()["algorithm"]["graph"]["nodes"][0]["data"]["params"]["period"] = 241.into();
    // Activation has no history; the execution gate below owns availability.
    super::decision::validate_moving_average_periods(&state, &valid_config).unwrap();
    let manager = &state.watch_bot;
    manager.inner.lock().await.workspaces.insert(
        workspace_key("synthetic", "prod", "dry-run"),
        WatchBotWorkspaceFile {
            jobs: vec![job],
            ..WatchBotWorkspaceFile::default()
        },
    );
    let start = manager
        .start_job(
            state.clone(),
            "synthetic",
            "prod",
            "dry-run",
            "saved-daily-241",
            false,
            "kis",
            "paper",
        )
        .await
        .unwrap_err();
    let run = manager
        .run_job_now(
            state.clone(),
            "synthetic",
            "prod",
            "dry-run",
            "saved-daily-241",
            false,
            "kis",
            "paper",
        )
        .await
        .unwrap_err();
    assert_eq!(start, reason);
    assert_eq!(run, reason);
    assert!(manager.tasks.lock().await.is_empty());
    assert!(!root.join("watch-bot").exists());
    drop(state);
}

fn ts(year: i32, month: u32, day: u32, hour: u32, minute: u32) -> i64 {
    Utc.with_ymd_and_hms(year, month, day, hour, minute, 0)
        .single()
        .expect("valid timestamp")
        .timestamp()
}

#[test]
fn strategy_fill_tracks_buy_and_sell_pnl() {
    let mut row = WatchBotStockRuntime {
        code: "005930".to_string(),
        name: "삼성전자".to_string(),
        ..WatchBotStockRuntime::default()
    };
    let settings = JobExecutionCostSettings::flat(Some(0.0), Some(0.0), 0.0);
    let buy = apply_strategy_fill_to_row(
        &mut row,
        Side::Buy,
        10,
        70000.0,
        WatchBotMoney::KRW,
        &settings,
        true,
        None,
        Some("seed".to_string()),
        BTreeMap::new(),
    );
    assert_eq!(buy.cash_delta, -700000);
    assert_eq!(row.strategy_qty, Some(10));
    assert_eq!(row.strategy_cost_amount, Some(700000));
    assert_eq!(row.strategy_market_value, Some(700000));
    assert_eq!(
        row.graph_state
            .get("position_state")
            .and_then(|value| value.as_str()),
        Some("in_position")
    );
    assert_eq!(
        row.graph_state
            .get("highest_since_entry")
            .and_then(|value| value.as_f64()),
        Some(70000.0)
    );

    let sell = apply_strategy_fill_to_row(
        &mut row,
        Side::Sell,
        10,
        73000.0,
        WatchBotMoney::KRW,
        &settings,
        true,
        None,
        None,
        BTreeMap::new(),
    );
    assert_eq!(sell.cash_delta, 730000);
    assert_eq!(row.strategy_qty, Some(0));
    assert_eq!(row.strategy_realized_pnl, Some(30000));
    assert_eq!(row.strategy_closed_trades, 1);
    assert_eq!(row.strategy_winning_trades, 1);
    assert_eq!(
        row.graph_state
            .get("position_state")
            .and_then(|value| value.as_str()),
        Some("flat")
    );
    assert_eq!(
        row.graph_state
            .get("last_exit_price")
            .and_then(|value| value.as_f64()),
        Some(73000.0)
    );
}

#[test]
fn strategy_fill_applies_workspace_costs() {
    let mut row = WatchBotStockRuntime {
        code: "000660".to_string(),
        name: "SK하이닉스".to_string(),
        ..WatchBotStockRuntime::default()
    };
    let settings = JobExecutionCostSettings::flat(Some(1.0), Some(0.2), 1.0);

    let buy = apply_strategy_fill_to_row(
        &mut row,
        Side::Buy,
        10,
        10_000.0,
        WatchBotMoney::KRW,
        &settings,
        true,
        None,
        None,
        BTreeMap::new(),
    );
    assert_eq!(buy.fill.price, 10_100);
    assert_eq!(buy.fill.gross_amount, Some(101_000));
    assert_eq!(buy.fill.fee_amount, Some(1_010));
    assert_eq!(buy.fill.tax_amount, Some(0));
    assert_eq!(buy.fill.slippage_amount, Some(1_000));
    assert_eq!(buy.cash_delta, -102_010);

    let sell = apply_strategy_fill_to_row(
        &mut row,
        Side::Sell,
        10,
        10_000.0,
        WatchBotMoney::KRW,
        &settings,
        true,
        None,
        None,
        BTreeMap::new(),
    );
    assert_eq!(sell.fill.price, 9_900);
    assert_eq!(sell.fill.gross_amount, Some(99_000));
    assert_eq!(sell.fill.fee_amount, Some(990));
    assert_eq!(sell.fill.tax_amount, Some(198));
    assert_eq!(sell.fill.slippage_amount, Some(1_000));
    assert_eq!(sell.cash_delta, 97_812);
    assert_eq!(sell.fill.realized_pnl, Some(-4_198));
}

#[test]
fn us_strategy_fill_preserves_fractional_dollars_in_the_integer_ledger() {
    let mut row = WatchBotStockRuntime {
        code: "AAPL".to_string(),
        name: "Apple".to_string(),
        ..WatchBotStockRuntime::default()
    };
    let settings = JobExecutionCostSettings::flat(Some(0.0), Some(0.0), 0.0);
    let fill = apply_strategy_fill_to_row(
        &mut row,
        Side::Buy,
        2,
        12.3456,
        WatchBotMoney::USD,
        &settings,
        true,
        None,
        None,
        BTreeMap::new(),
    );
    assert_eq!(fill.fill.price, 123_456);
    assert_eq!(fill.fill.gross_amount, Some(246_912));
    assert_eq!(row.strategy_avg_entry_price, Some(12.3456));
    assert_eq!(row.strategy_market_value, Some(246_912));
}

#[test]
fn watch_job_id_allows_space_separated_names() {
    let job_id = new_job_id("반도체 모멘텀 워치");
    assert!(job_id.starts_with("watch_"));
    assert!(job_id.len() > "watch_".len());
}

#[test]
fn workspace_gateway_account_snapshot_is_not_summed() {
    let mut aggregate = WatchBotAccountSnapshot::default();
    let gateway = WatchBotAccountSnapshot {
        source: "gateway".to_string(),
        total_equity: Some(50_000_000),
        available_cash: Some(5_000_000),
        ..WatchBotAccountSnapshot::default()
    };
    merge_workspace_account_snapshot(&mut aggregate, &gateway);
    merge_workspace_account_snapshot(&mut aggregate, &gateway);
    assert_eq!(aggregate.total_equity, Some(50_000_000));
    assert_eq!(aggregate.available_cash, Some(5_000_000));
}

#[test]
fn default_workspace_paper_cash_is_one_hundred_million() {
    assert_eq!(
        WatchBotWorkspaceSettings::default().paper_starting_cash,
        100_000_000
    );
}

#[test]
fn dry_run_starting_cash_rebase_updates_virtual_ledger_and_curves() {
    let old_initial_capital = 10_000_000;
    let new_initial_capital = 100_000_000;
    let execution_settings = resolved_job_execution_settings(
        &WatchBotJobConfig {
            id: "settings".to_string(),
            name: "settings".to_string(),
            strategy_id: "template".to_string(),
            strategy_name: "template".to_string(),
            strategy_kind: "template".to_string(),
            params: BTreeMap::new(),
            builder_state: None,
            strategy_snapshot_yaml: None,
            strategy_snapshot_sha256: None,
            stocks: vec![],
            interval_seconds: 300,
            quantity_per_trade: Some(1),
            buy_sizing_basis: Some("fixed_quantity".to_string()),
            buy_sizing_value: Some(0.0),
            risk_stop_loss_pct: None,
            risk: None,
            sell_sizing_basis: "full".to_string(),
            sell_sizing_value: 0.0,
            signal_timeframe: "daily".to_string(),
            us_daily_signal_timing: Default::default(),
            position_limit_basis: "evaluation".to_string(),
            position_limit_amount: None,
            position_limit_ratio_pct: None,
            daily_loss_limit_pct: None,
            max_drawdown_limit_pct: None,
            consecutive_loss_limit: None,
            max_concurrent_positions: None,
            min_cash_reserve_pct: None,
            risk_policy: WatchBotRiskPolicy::default(),
            protective_stop_price: None,
            protective_take_profit_price: None,
            use_broker_stop: false,
            broker_stop_slippage_pct: None,
            broker_stop_trailing_ratchet: false,
            vi_guard: super::model::WatchBotViGuard::default(),
            rebalance_cadence: None,
            order_price_type: None,
            limit_slippage_cap_pct: None,
            approval_mode: "manual".to_string(),
            allow_auto_protective_exit: false,
            approval_policy_version: 1,
            execution_policy: WatchBotExecutionPolicy::default(),
            paper_starting_cash: new_initial_capital,
            commission_rate_pct: Some(0.0),
            tax_rate_pct: Some(0.0),
            slippage_rate_pct: Some(0.0),
            dry_run: true,
            auto_sell: true,
            enabled: false,
            cooldown_seconds: 600,
            entry_allowed_after_hhmm: None,
            entry_allowed_before_hhmm: None,
            force_exit_at_hhmm: None,
            allow_overnight: Some(true),
            execution_provider: "kis".to_string(),
            execution_profile: "prod".to_string(),
            market_session: None,
            benchmark_resolutions: BTreeMap::new(),
            created_at: String::new(),
            updated_at: String::new(),
        },
    );
    let mut symbol_curve = BTreeMap::new();
    symbol_curve.insert("2026-05-28T09:00:00+09:00".to_string(), 10_000_000);
    symbol_curve.insert("2026-05-28T10:00:00+09:00".to_string(), 12_000_000);
    symbol_curve.insert("2026-05-28T11:00:00+09:00".to_string(), 10_500_000);
    let mut symbol_curves = BTreeMap::new();
    symbol_curves.insert("005930".to_string(), symbol_curve);

    let mut job = WatchBotPersistedJob {
        ownership: WatchBotOwnershipLedger::default(),
        currency: "KRW".to_string(),
        money_scale: 1,
        config: WatchBotJobConfig {
            id: "job".to_string(),
            name: "job".to_string(),
            strategy_id: "template".to_string(),
            strategy_name: "template".to_string(),
            strategy_kind: "template".to_string(),
            params: BTreeMap::new(),
            builder_state: None,
            strategy_snapshot_yaml: None,
            strategy_snapshot_sha256: None,
            stocks: vec![WatchBotStock {
                code: "005930".to_string(),
                name: "삼성전자".to_string(),
                exchange: "kospi".to_string(),
                exchange_name: "KOSPI".to_string(),
                position_limit_amount: None,
                position_limit_ratio_pct: None,
            }],
            interval_seconds: 300,
            quantity_per_trade: Some(1),
            buy_sizing_basis: Some("fixed_quantity".to_string()),
            buy_sizing_value: Some(0.0),
            risk_stop_loss_pct: None,
            risk: None,
            sell_sizing_basis: "full".to_string(),
            sell_sizing_value: 0.0,
            signal_timeframe: "daily".to_string(),
            us_daily_signal_timing: Default::default(),
            position_limit_basis: "evaluation".to_string(),
            position_limit_amount: None,
            position_limit_ratio_pct: None,
            daily_loss_limit_pct: None,
            max_drawdown_limit_pct: None,
            consecutive_loss_limit: None,
            max_concurrent_positions: None,
            min_cash_reserve_pct: None,
            risk_policy: WatchBotRiskPolicy::default(),
            protective_stop_price: None,
            protective_take_profit_price: None,
            use_broker_stop: false,
            broker_stop_slippage_pct: None,
            broker_stop_trailing_ratchet: false,
            vi_guard: super::model::WatchBotViGuard::default(),
            rebalance_cadence: None,
            order_price_type: None,
            limit_slippage_cap_pct: None,
            approval_mode: "manual".to_string(),
            allow_auto_protective_exit: false,
            approval_policy_version: 1,
            execution_policy: WatchBotExecutionPolicy::default(),
            paper_starting_cash: old_initial_capital,
            commission_rate_pct: Some(0.0),
            tax_rate_pct: Some(0.0),
            slippage_rate_pct: Some(0.0),
            dry_run: true,
            auto_sell: true,
            enabled: true,
            cooldown_seconds: 600,
            entry_allowed_after_hhmm: None,
            entry_allowed_before_hhmm: None,
            force_exit_at_hhmm: None,
            allow_overnight: Some(true),
            execution_provider: "kis".to_string(),
            execution_profile: "prod".to_string(),
            market_session: None,
            benchmark_resolutions: BTreeMap::new(),
            created_at: String::new(),
            updated_at: String::new(),
        },
        runtime: WatchBotJobRuntime::default(),
        account: WatchBotAccountSnapshot::default(),
        account_positions: Vec::new(),
        performance: WatchBotPerformanceSummary {
            initial_capital: old_initial_capital,
            current_equity: 10_500_000,
            cash_balance: 9_000_000,
            position_value: 1_500_000,
            realized_pnl: 0,
            unrealized_pnl: 500_000,
            total_pnl: 500_000,
            total_return_pct: Some(5.0),
            max_drawdown_pct: Some(-12.5),
            closed_trades: 0,
            winning_trades: 0,
            losing_trades: 0,
            win_rate_pct: None,
            day_start_equity: 0,
            day_start_date: None,
            peak_equity: 0,
            cost_reserve: 0,
            consecutive_losses: 0,
            updated_at: Some(now_rfc3339()),
        },
        equity_curve: vec![
            WatchBotEquityPoint {
                timestamp: "2026-05-28T09:00:00+09:00".to_string(),
                equity: 10_000_000,
                cash: 10_000_000,
                position_value: 0,
                realized_pnl: 0,
                unrealized_pnl: 0,
                total_pnl: 0,
                return_pct: 0.0,
                drawdown_pct: 0.0,
            },
            WatchBotEquityPoint {
                timestamp: "2026-05-28T10:00:00+09:00".to_string(),
                equity: 12_000_000,
                cash: 9_000_000,
                position_value: 3_000_000,
                realized_pnl: 0,
                unrealized_pnl: 2_000_000,
                total_pnl: 2_000_000,
                return_pct: 20.0,
                drawdown_pct: 0.0,
            },
            WatchBotEquityPoint {
                timestamp: "2026-05-28T11:00:00+09:00".to_string(),
                equity: 10_500_000,
                cash: 9_000_000,
                position_value: 1_500_000,
                realized_pnl: 0,
                unrealized_pnl: 500_000,
                total_pnl: 500_000,
                return_pct: 5.0,
                drawdown_pct: -12.5,
            },
        ],
        symbol_curves,
        benchmark_curves: BTreeMap::new(),
        fills: Vec::new(),
        stocks: vec![WatchBotStockRuntime {
            code: "005930".to_string(),
            name: "삼성전자".to_string(),
            exchange: "kospi".to_string(),
            exchange_name: "KOSPI".to_string(),
            last_price: Some(150_000.0),
            strategy_qty: Some(10),
            strategy_cost_amount: Some(1_000_000),
            strategy_market_value: Some(1_500_000),
            strategy_realized_pnl: Some(0),
            strategy_unrealized_pnl: Some(500_000),
            curve_base_price: Some(100_000),
            ..WatchBotStockRuntime::default()
        }],
        events: Vec::new(),
        runtime_events: Vec::new(),
        approval_candidates: Vec::new(),
        research_outcomes: Vec::new(),
        journal_entries: Vec::new(),
        execution_plans: Vec::new(),
        universe_cursors: BTreeMap::new(),
        authored_stocks: None,
    };

    assert!(rebase_dry_run_job_for_starting_cash(
        &mut job,
        &execution_settings,
        old_initial_capital,
        new_initial_capital,
    ));
    assert_eq!(job.config.paper_starting_cash, new_initial_capital);
    assert_eq!(job.performance.initial_capital, new_initial_capital);
    assert_eq!(job.performance.cash_balance, 99_000_000);
    assert_eq!(job.performance.current_equity, 100_500_000);
    assert_eq!(job.account.available_cash, Some(99_000_000));
    assert_eq!(job.account.total_equity, Some(100_500_000));
    assert_eq!(job.account.purchase_amount, Some(1_000_000));
    assert_eq!(job.account.eval_amount, Some(1_500_000));
    assert!((job.performance.total_return_pct.unwrap_or_default() - 0.5).abs() < 1e-9);
    assert_eq!(job.equity_curve[2].cash, 99_000_000);
    assert_eq!(job.equity_curve[2].equity, 100_500_000);
    assert!((job.equity_curve[2].return_pct - 0.5).abs() < 1e-9);
    assert!((job.equity_curve[2].drawdown_pct + 1.4705882353).abs() < 1e-6);
    assert_eq!(
        job.symbol_curves["005930"]["2026-05-28T09:00:00+09:00"],
        100_000_000
    );
    assert_eq!(
        job.symbol_curves["005930"]["2026-05-28T11:00:00+09:00"],
        105_000_000
    );
    assert_eq!(job.stocks[0].holding_qty, Some(10));
    assert_eq!(
        job.stocks[0].holding_ratio_basis.as_deref(),
        Some("evaluation")
    );

    // The config remains in display dollars while every monetary ledger field
    // moves by USD scale=10_000. Regresses the former whole-dollar/KRW rebase.
    let mut us_job = job.clone();
    us_job.currency = "USD".to_string();
    us_job.money_scale = 10_000;
    us_job.config.paper_starting_cash = 100;
    us_job.config.stocks[0].code = "AAPL".to_string();
    us_job.config.stocks[0].exchange = "NASD".to_string();
    us_job.config.stocks[0].exchange_name = "NASDAQ".to_string();
    us_job.performance.initial_capital = 1_000_000;
    us_job.performance.cash_balance = 900_000;
    us_job.stocks[0].strategy_qty = Some(1);
    us_job.stocks[0].strategy_cost_amount = Some(100_000);
    us_job.stocks[0].strategy_market_value = Some(150_000);
    us_job.stocks[0].last_price = Some(15.0);
    us_job.equity_curve = vec![WatchBotEquityPoint {
        timestamp: "2026-08-24T00:00:00Z".to_string(),
        equity: 1_050_000,
        cash: 900_000,
        position_value: 150_000,
        ..WatchBotEquityPoint::default()
    }];
    assert!(rebase_dry_run_job_for_starting_cash(
        &mut us_job,
        &execution_settings,
        100,
        200,
    ));
    assert_eq!(us_job.config.paper_starting_cash, 200);
    assert_eq!(us_job.performance.initial_capital, 2_000_000);
    assert_eq!(us_job.performance.cash_balance, 1_900_000);
    assert_eq!(us_job.equity_curve[0].cash, 1_900_000);
}

#[test]
fn retryable_block_reset_clears_attempt_gate_without_touching_other_rows() {
    let mut job = WatchBotPersistedJob {
        ownership: WatchBotOwnershipLedger::default(),
        currency: "KRW".to_string(),
        money_scale: 1,
        config: WatchBotJobConfig {
            id: "job".to_string(),
            name: "job".to_string(),
            strategy_id: "template".to_string(),
            strategy_name: "template".to_string(),
            strategy_kind: "template".to_string(),
            params: BTreeMap::new(),
            builder_state: None,
            strategy_snapshot_yaml: None,
            strategy_snapshot_sha256: None,
            stocks: vec![],
            interval_seconds: 300,
            quantity_per_trade: Some(1),
            buy_sizing_basis: Some("fixed_quantity".to_string()),
            buy_sizing_value: Some(0.0),
            risk_stop_loss_pct: None,
            risk: None,
            sell_sizing_basis: "full".to_string(),
            sell_sizing_value: 0.0,
            signal_timeframe: "daily".to_string(),
            us_daily_signal_timing: Default::default(),
            position_limit_basis: "evaluation".to_string(),
            position_limit_amount: None,
            position_limit_ratio_pct: None,
            daily_loss_limit_pct: None,
            max_drawdown_limit_pct: None,
            consecutive_loss_limit: None,
            max_concurrent_positions: None,
            min_cash_reserve_pct: None,
            risk_policy: WatchBotRiskPolicy::default(),
            protective_stop_price: None,
            protective_take_profit_price: None,
            use_broker_stop: false,
            broker_stop_slippage_pct: None,
            broker_stop_trailing_ratchet: false,
            vi_guard: super::model::WatchBotViGuard::default(),
            rebalance_cadence: None,
            order_price_type: None,
            limit_slippage_cap_pct: None,
            approval_mode: "manual".to_string(),
            allow_auto_protective_exit: false,
            approval_policy_version: 1,
            execution_policy: WatchBotExecutionPolicy::default(),
            paper_starting_cash: 100_000_000,
            commission_rate_pct: Some(0.0),
            tax_rate_pct: Some(0.0),
            slippage_rate_pct: Some(0.0),
            dry_run: true,
            auto_sell: true,
            enabled: true,
            cooldown_seconds: 600,
            entry_allowed_after_hhmm: None,
            entry_allowed_before_hhmm: None,
            force_exit_at_hhmm: None,
            allow_overnight: Some(true),
            execution_provider: "kis".to_string(),
            execution_profile: "prod".to_string(),
            market_session: None,
            benchmark_resolutions: BTreeMap::new(),
            created_at: String::new(),
            updated_at: String::new(),
        },
        runtime: WatchBotJobRuntime::default(),
        account: WatchBotAccountSnapshot::default(),
        account_positions: Vec::new(),
        performance: WatchBotPerformanceSummary::default(),
        equity_curve: Vec::new(),
        symbol_curves: BTreeMap::new(),
        benchmark_curves: BTreeMap::new(),
        fills: Vec::new(),
        stocks: vec![
            WatchBotStockRuntime {
                code: "005930".to_string(),
                name: "삼성전자".to_string(),
                last_order_status: Some("cash_blocked".to_string()),
                last_attempt_at: Some(now_rfc3339()),
                last_processed_signal_key: Some("BUY:blocked".to_string()),
                ..WatchBotStockRuntime::default()
            },
            WatchBotStockRuntime {
                code: "000660".to_string(),
                name: "SK하이닉스".to_string(),
                last_order_status: Some("simulated_fill".to_string()),
                last_attempt_at: Some(now_rfc3339()),
                last_processed_signal_key: Some("BUY:filled".to_string()),
                ..WatchBotStockRuntime::default()
            },
        ],
        events: Vec::new(),
        runtime_events: Vec::new(),
        approval_candidates: Vec::new(),
        research_outcomes: Vec::new(),
        journal_entries: Vec::new(),
        execution_plans: Vec::new(),
        universe_cursors: BTreeMap::new(),
        authored_stocks: None,
    };

    assert!(clear_retryable_block_state(&mut job));
    assert_eq!(job.stocks[0].last_attempt_at, None);
    assert_eq!(job.stocks[0].last_processed_signal_key, None);
    assert!(job.stocks[1].last_attempt_at.is_some());
    assert_eq!(
        job.stocks[1].last_processed_signal_key.as_deref(),
        Some("BUY:filled")
    );
}

#[test]
fn virtual_sizing_uses_virtual_totals() {
    let config = WatchBotJobConfig {
        id: "job".to_string(),
        name: "job".to_string(),
        strategy_id: "template".to_string(),
        strategy_name: "template".to_string(),
        strategy_kind: "template".to_string(),
        params: BTreeMap::new(),
        builder_state: None,
        strategy_snapshot_yaml: None,
        strategy_snapshot_sha256: None,
        stocks: vec![],
        interval_seconds: 300,
        quantity_per_trade: Some(1),
        buy_sizing_basis: Some("fixed_quantity".to_string()),
        buy_sizing_value: Some(0.0),
        risk_stop_loss_pct: None,
            risk: None,
        sell_sizing_basis: "full".to_string(),
        sell_sizing_value: 0.0,
        signal_timeframe: "daily".to_string(),
        us_daily_signal_timing: Default::default(),
        position_limit_basis: "evaluation".to_string(),
        position_limit_amount: Some(1_000_000),
        position_limit_ratio_pct: Some(25.0),
        daily_loss_limit_pct: None,
        max_drawdown_limit_pct: None,
        consecutive_loss_limit: None,
        max_concurrent_positions: None,
        min_cash_reserve_pct: None,
        risk_policy: WatchBotRiskPolicy::default(),
        protective_stop_price: None,
        protective_take_profit_price: None,
        use_broker_stop: false,
        broker_stop_slippage_pct: None,
        broker_stop_trailing_ratchet: false,
        vi_guard: super::model::WatchBotViGuard::default(),
        rebalance_cadence: None,
        order_price_type: None,
        limit_slippage_cap_pct: None,
        approval_mode: "manual".to_string(),
        allow_auto_protective_exit: false,
        approval_policy_version: 1,
        execution_policy: WatchBotExecutionPolicy::default(),
        paper_starting_cash: 10_000_000,
        commission_rate_pct: Some(0.0),
        tax_rate_pct: Some(0.0),
        slippage_rate_pct: Some(0.0),
        dry_run: true,
        auto_sell: true,
        enabled: false,
        cooldown_seconds: 600,
        entry_allowed_after_hhmm: None,
        entry_allowed_before_hhmm: None,
        force_exit_at_hhmm: None,
        allow_overnight: Some(true),
        execution_provider: "kis".to_string(),
        execution_profile: "prod".to_string(),
        market_session: None,
        benchmark_resolutions: BTreeMap::new(),
        created_at: String::new(),
        updated_at: String::new(),
    };
    let row = WatchBotStockRuntime {
        strategy_qty: Some(5),
        strategy_cost_amount: Some(350_000),
        strategy_market_value: Some(400_000),
        ..WatchBotStockRuntime::default()
    };
    let settings = JobExecutionCostSettings::flat(Some(0.0), Some(0.0), 0.0);
    let sizing = build_virtual_position_sizing_snapshot(
        &config,
        &row,
        &settings,
        9_600_000,
        9_950_000,
        10_000_000,
        80_000.0,
        WatchBotMoney::KRW,
    );
    assert_eq!(sizing.holding_eval_amount, 400_000);
    assert_eq!(sizing.total_basis_amount, 10_000_000);
    assert!(sizing.holding_ratio_pct.unwrap_or_default() > 3.0);
}

#[test]
fn live_fill_reconciliation_rebuilds_strategy_ledger_from_actual_history() {
    let settings = super::cost_schedule::JobCostPolicy::explicit(0.1, 0.2, 0.0);
    let mut fills = vec![WatchBotFill {
        broker_stop_intent: None,
        is_broker_stop_ledger: false,
        parent_stop_order_id: None,
        cancel_operation_id: None,
        buy_slot: None,
        id: "fill-live".to_string(),
        timestamp: now_rfc3339(),
        stock_code: "005930".to_string(),
        stock_name: "삼성전자".to_string(),
        side: "BUY".to_string(),
        quantity: 0,
        price: 70_000,
        amount: 0,
        gross_amount: Some(0),
        fee_amount: Some(0),
        tax_amount: Some(0),
        slippage_amount: Some(0),
        dry_run: false,
        provider: "kis".to_string(),
        profile: "prod".to_string(),
        account: "12345678".to_string(),
        client_intent_id: Some("intent-live".to_string()),
        order_id: Some("1001".to_string()),
        broker_order_bound_at: Some(now_rfc3339()),
        signal_key: Some("signal-live".to_string()),
        root_client_intent_id: Some("intent-live".to_string()),
        order_type: Some("limit".to_string()),
        venue: Some("KRX".to_string()),
        broker_ord_dvsn: None,
        broker_org_no: Some("org-live".to_string()),
        order_session: None,
        pending_replace_after_cancel: false,
        cancel_replace_count: 0,
        submitted_quantity: Some(10),
        remaining_quantity: Some(10),
        reconciliation_status: Some("submitted".to_string()),
        reconciled_at: None,
        note: Some("initial".to_string()),
        realized_pnl: None,
        position_qty_after: Some(0),
        graph_state_updates: BTreeMap::from([(
            "position_state".to_string(),
            serde_json::Value::String("long".to_string()),
        )]),
        fund_tax: None,
        cost_settled: false,
        estimated_fee_amount: None,
        estimated_tax_amount: None,
        folded_cost_reserve: None,
    }];
    let history = vec![GatewayOrderHistoryOrder {
        order_date: crate::util::today_kst_date().format("%Y%m%d").to_string(),
        order_no: "1001".to_string(),
        stock_code: "005930".to_string(),
        stock_name: "삼성전자".to_string(),
        order_type: "매수".to_string(),
        order_qty: 10,
        avg_price: 71_000,
        total_filled_amount: 710_000,
        filled_qty: 10,
        unfilled_qty: 0,
        status: "filled".to_string(),
        ..GatewayOrderHistoryOrder::default()
    }];
    reconcile_live_fill_records(&mut fills, &history, &settings);
    assert_eq!(fills[0].quantity, 10);
    assert_eq!(fills[0].price, 71_000);
    assert_eq!(fills[0].reconciliation_status.as_deref(), Some("filled"));

    let rows = vec![WatchBotStockRuntime {
        code: "005930".to_string(),
        name: "삼성전자".to_string(),
        ..WatchBotStockRuntime::default()
    }];
    let performance = WatchBotPerformanceSummary {
        initial_capital: 1_000_000,
        cash_balance: 1_000_000,
        ..WatchBotPerformanceSummary::default()
    };
    let mut price_map = HashMap::new();
    price_map.insert(
        "005930".to_string(),
        GatewayBatchPrice {
            stock_code: "005930".to_string(),
            stock_name: "삼성전자".to_string(),
            price: 72_000.0,
            ..GatewayBatchPrice::default()
        },
    );
    let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "currency": "KRW",
        "money_scale": 1,
        "config": {
            "id": "job-reconcile",
            "name": "reconcile",
            "strategy_name": "strategy",
            "paper_starting_cash": 1_000_000
        }
    }))
    .unwrap();
    job.fills = fills;
    job.stocks = rows.clone();
    job.performance = performance;
    ownership::ensure_job_ownership(&mut job, "/missing", WatchBotMoney::KRW);
    let mut projected_rows = rows;
    ownership::rebuild_job_owned_state(
        &mut job,
        &mut projected_rows,
        &price_map,
        WatchBotMoney::KRW,
    );
    assert_eq!(projected_rows[0].strategy_qty, Some(10));
    assert_eq!(projected_rows[0].strategy_cost_amount, Some(710_710));
    assert_eq!(job.performance.cash_balance, 289_290);
    assert_eq!(
        projected_rows[0]
            .graph_state
            .get("position_state")
            .and_then(|value| value.as_str()),
        Some("long")
    );
}

#[test]
fn stock_detail_links_intent_submit_and_reconciliation_by_identity() {
    let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "currency": "KRW",
        "money_scale": 1,
        "config": {"id": "job-timeline", "name": "timeline", "strategy_name": "strategy"},
        "stocks": [{"code": "005930", "name": "삼성전자"}]
    }))
    .unwrap();
    job.fills.push(WatchBotFill {
        id: "intent-1".to_string(),
        timestamp: "2026-08-29T00:00:00+00:00".to_string(),
        stock_code: "005930".to_string(),
        stock_name: "삼성전자".to_string(),
        side: "BUY".to_string(),
        quantity: 4,
        submitted_quantity: Some(10),
        remaining_quantity: Some(6),
        client_intent_id: Some("intent-1".to_string()),
        order_id: Some("broker-1".to_string()),
        broker_order_bound_at: Some("2026-08-29T00:00:01+00:00".to_string()),
        reconciliation_status: Some("partial_cancelled".to_string()),
        reconciled_at: Some("2026-08-29T00:00:03+00:00".to_string()),
        provider: "kis".to_string(),
        profile: "prod".to_string(),
        account: "acct".to_string(),
        ..WatchBotFill::default()
    });
    job.journal_entries.push(WatchBotJournalEntry {
        id: "journal-1".to_string(),
        stock_code: "005930".to_string(),
        strategy_id: "strategy".to_string(),
        compared_strategy_ids: vec!["benchmark-strategy".to_string()],
        thesis: "evidence-backed thesis".to_string(),
        evidence: vec!["source-a".to_string()],
        screenshot_refs: vec!["screenshots/a.png".to_string()],
        postmortem: "kept".to_string(),
        created_at: "2026-08-29T00:00:00+00:00".to_string(),
        updated_at: "2026-08-29T00:00:04+00:00".to_string(),
    });
    let detail = build_stock_detail_response(
        "user",
        "prod",
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        job,
        "005930",
    )
    .unwrap();
    assert_eq!(detail.order_timeline.len(), 3);
    assert_eq!(detail.order_timeline[0].phase, "intent");
    assert_eq!(detail.order_timeline[1].phase, "broker_submit");
    assert_eq!(detail.order_timeline[2].status, "partial_cancelled");
    assert!(detail.order_timeline.iter().all(|row| {
        row.client_intent_id.as_deref() == Some("intent-1")
            && (row.phase == "intent" || row.order_id.as_deref() == Some("broker-1"))
    }));
    assert_eq!(detail.journal_entries.len(), 1);
    assert_eq!(detail.journal_entries[0].strategy_id, "strategy");
    assert_eq!(
        detail.journal_entries[0].screenshot_refs,
        vec!["screenshots/a.png"]
    );
}

#[test]
fn dashboard_dedupes_jobs_sharing_one_broker_account() {
    fn job(id: &str, observed: &str, cash: u64, quantity: u64) -> WatchBotPersistedJob {
        let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "currency": "KRW",
            "money_scale": 1,
            "config": {
                "id": id,
                "name": id,
                "strategy_name": "strategy",
                "execution_provider": "kis",
                "execution_profile": "prod"
            }
        }))
        .unwrap();
        let summary = GatewayBalanceSummary {
            deposit: cash, settlement_deposit: Some(cash), total_eval: Some(cash),
            ..Default::default()
        };
        job.account = super::analytics::build_gateway_account_snapshot(&job.config, &summary, false);
        job.account.updated_at = Some(observed.to_string());
        job.account_positions = vec![WatchBotAccountPosition {
            stock_code: "005930".to_string(),
            stock_name: "삼성전자".to_string(),
            quantity,
            eval_amount: Some(quantity * 100),
            ..WatchBotAccountPosition::default()
        }];
        job
    }
    let workspace = WatchBotWorkspaceFile {
        jobs: vec![
            job("old-job", "2026-08-29T00:00:00+00:00", 1_000, 1),
            job("new-job", "2026-08-29T00:01:00+00:00", 2_000, 2),
        ],
        ..WatchBotWorkspaceFile::default()
    };
    let dashboard = build_dashboard_response(
        "user",
        "prod",
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        &workspace,
    );
    assert_eq!(dashboard.account_sources.len(), 1);
    assert_eq!(dashboard.portfolio_positions.len(), 1);
    assert_eq!(dashboard.account.available_cash, Some(2_000));
    assert_eq!(dashboard.portfolio_positions[0].quantity, 2);
}

#[test]
fn gateway_price_freshness_uses_ten_second_receive_window() {
    let now = 1_800_000_000_000_i64;
    assert!(gateway::gateway_price_is_fresh_at(now - 10_000, now));
    assert!(!gateway::gateway_price_is_fresh_at(now - 10_001, now));
    assert!(!gateway::gateway_price_is_fresh_at(now + 1, now));
    assert!(!gateway::gateway_price_is_fresh_at(0, now));
}

#[test]
fn time_window_rules_open_and_close_at_expected_boundaries() {
    let current = 9 * 60 + 10;
    assert!(is_new_entry_window_open_at_minutes(
        Some("09:10"),
        Some("14:20"),
        current
    ));
    assert!(!is_new_entry_window_open_at_minutes(
        Some("09:11"),
        Some("14:20"),
        current
    ));
    assert!(!is_new_entry_window_open_at_minutes(
        Some("09:10"),
        Some("09:09"),
        current
    ));
    assert!(is_force_exit_due_at_minutes(Some("15:15"), 15 * 60 + 15));
    assert!(!is_force_exit_due_at_minutes(Some("15:15"), 15 * 60 + 14));
    assert!(!is_force_exit_due_at_minutes(None, 15 * 60 + 30));
}

#[test]
fn signal_dedup_key_is_stable_for_same_completed_bar_and_force_sell() {
    let candle_ts = ts(2026, 6, 5, 1, 0);
    let buy_key = signal_dedup_key("BUY", candle_ts, false, 0);
    let same_bar_key = signal_dedup_key("BUY", candle_ts, false, 0);
    let next_bar_key = signal_dedup_key("BUY", candle_ts + 180, false, 0);
    let force_sell_key = signal_dedup_key("BUY", candle_ts, true, 3);

    assert_eq!(buy_key, format!("BUY:{candle_ts}"));
    assert_eq!(buy_key, same_bar_key);
    assert_ne!(buy_key, next_bar_key);
    assert_eq!(force_sell_key, format!("FORCE_SELL:{candle_ts}"));
    assert!(should_skip_duplicate_signal(Some(&buy_key), &same_bar_key));
    assert!(!should_skip_duplicate_signal(Some(&buy_key), &next_bar_key));
    assert!(!should_skip_duplicate_signal(None, &buy_key));
}

#[test]
fn normalize_watch_stocks_clears_ratio_when_only_one_stock_is_tracked() {
    let stocks = normalize_watch_stocks_with_defaults(
        vec![WatchBotStock {
            code: "005930".to_string(),
            name: "삼성전자".to_string(),
            exchange: "kospi".to_string(),
            exchange_name: "KOSPI".to_string(),
            position_limit_amount: Some(500_000),
            position_limit_ratio_pct: Some(25.0),
        }],
        None,
        Some(40.0),
    );
    assert_eq!(stocks.len(), 1);
    assert_eq!(stocks[0].position_limit_amount, Some(500_000));
    assert_eq!(stocks[0].position_limit_ratio_pct, None);
}

#[test]
fn resolve_buy_quantity_uses_stock_specific_limits_and_ignores_single_stock_ratio() {
    let multi_stock_config = WatchBotJobConfig {
        id: "job".to_string(),
        name: "job".to_string(),
        strategy_id: "template".to_string(),
        strategy_name: "template".to_string(),
        strategy_kind: "template".to_string(),
        params: BTreeMap::new(),
        builder_state: None,
        strategy_snapshot_yaml: None,
        strategy_snapshot_sha256: None,
        stocks: vec![
            WatchBotStock {
                code: "005930".to_string(),
                name: "삼성전자".to_string(),
                exchange: "kospi".to_string(),
                exchange_name: "KOSPI".to_string(),
                position_limit_amount: Some(300_000),
                position_limit_ratio_pct: Some(10.0),
            },
            WatchBotStock {
                code: "000660".to_string(),
                name: "SK하이닉스".to_string(),
                exchange: "kospi".to_string(),
                exchange_name: "KOSPI".to_string(),
                position_limit_amount: None,
                position_limit_ratio_pct: None,
            },
        ],
        interval_seconds: 300,
        quantity_per_trade: Some(10),
        buy_sizing_basis: Some("fixed_quantity".to_string()),
        buy_sizing_value: Some(0.0),
        risk_stop_loss_pct: None,
            risk: None,
        sell_sizing_basis: "full".to_string(),
        sell_sizing_value: 0.0,
        signal_timeframe: "daily".to_string(),
        us_daily_signal_timing: Default::default(),
        position_limit_basis: "evaluation".to_string(),
        position_limit_amount: Some(1_000_000),
        position_limit_ratio_pct: Some(50.0),
        daily_loss_limit_pct: None,
        max_drawdown_limit_pct: None,
        consecutive_loss_limit: None,
        max_concurrent_positions: None,
        min_cash_reserve_pct: None,
        risk_policy: WatchBotRiskPolicy::default(),
        protective_stop_price: None,
        protective_take_profit_price: None,
        use_broker_stop: false,
        broker_stop_slippage_pct: None,
        broker_stop_trailing_ratchet: false,
        vi_guard: super::model::WatchBotViGuard::default(),
        rebalance_cadence: None,
        order_price_type: None,
        limit_slippage_cap_pct: None,
        approval_mode: "manual".to_string(),
        allow_auto_protective_exit: false,
        approval_policy_version: 1,
        execution_policy: WatchBotExecutionPolicy::default(),
        paper_starting_cash: 10_000_000,
        commission_rate_pct: Some(0.0),
        tax_rate_pct: Some(0.0),
        slippage_rate_pct: Some(0.0),
        dry_run: true,
        auto_sell: true,
        enabled: false,
        cooldown_seconds: 600,
        entry_allowed_after_hhmm: None,
        entry_allowed_before_hhmm: None,
        force_exit_at_hhmm: None,
        allow_overnight: Some(true),
        execution_provider: "kis".to_string(),
        execution_profile: "prod".to_string(),
        market_session: None,
        benchmark_resolutions: BTreeMap::new(),
        created_at: String::new(),
        updated_at: String::new(),
    };
    let sizing = PositionSizingSnapshot {
        basis: "evaluation".to_string(),
        holding_eval_amount: 0,
        holding_purchase_amount: 0,
        holding_basis_amount: 0,
        total_basis_amount: 10_000_000,
        available_cash: 10_000_000,
        holding_ratio_pct: None,
        estimated_unit_amount: 100_000,
    };
    let multi_stock_decision = resolve_buy_quantity(
        &multi_stock_config,
        multi_stock_config.stocks.first(),
        &sizing,
        0,
        false,
        0,
        WatchBotMoney::KRW,
    );
    // Per-symbol amount cap (300k -> 3) still binds, below the job-level totals.
    assert_eq!(multi_stock_decision.quantity, Some(3));

    let single_stock_config = WatchBotJobConfig {
        stocks: vec![WatchBotStock {
            code: "005930".to_string(),
            name: "삼성전자".to_string(),
            exchange: "kospi".to_string(),
            exchange_name: "KOSPI".to_string(),
            position_limit_amount: None,
            position_limit_ratio_pct: Some(10.0),
        }],
        position_limit_amount: None,
        position_limit_ratio_pct: Some(5.0),
        quantity_per_trade: Some(20),
        buy_sizing_basis: Some("fixed_quantity".to_string()),
        buy_sizing_value: Some(0.0),
        risk_stop_loss_pct: None,
            risk: None,
        sell_sizing_basis: "full".to_string(),
        sell_sizing_value: 0.0,
        ..multi_stock_config
    };
    let single_stock_decision = resolve_buy_quantity(
        &single_stock_config,
        single_stock_config.stocks.first(),
        &sizing,
        0,
        false,
        0,
        WatchBotMoney::KRW,
    );
    // The per-symbol ratio is still skipped for a single-stock job, but the job-level
    // 총자산 비중 한도(5% of 10M = 500k -> 5 shares @100k) now caps the strategy total.
    assert_eq!(single_stock_decision.quantity, Some(5));

    // The job-level total cap measures against what the strategy has already
    // committed: 300k committed leaves 200k (2 shares), and a full 500k blocks.
    let partially_committed = resolve_buy_quantity(
        &single_stock_config,
        single_stock_config.stocks.first(),
        &sizing,
        0,
        false,
        300_000,
        WatchBotMoney::KRW,
    );
    assert_eq!(partially_committed.quantity, Some(2));
    let fully_committed = resolve_buy_quantity(
        &single_stock_config,
        single_stock_config.stocks.first(),
        &sizing,
        0,
        false,
        500_000,
        WatchBotMoney::KRW,
    );
    assert_eq!(fully_committed.quantity, None);
}

#[test]
fn completed_signal_candles_excludes_in_progress_latest_bar() {
    let candles = vec![
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 0), 10.0, 11.0, 9.0, 10.5, 100.0),
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 5), 10.5, 12.0, 10.0, 11.5, 120.0),
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 10), 11.5, 13.0, 11.0, 12.5, 140.0),
    ];

    use crate::candle_expectations::PeriodState::{Closed, Forming};
    let rows = candles.iter().copied().zip([Closed, Closed, Forming]).map(|(candle, state)| {
        crate::history_cache::Bar { candle, state, settlement_at: candle.ts + 300,
            bar_observed_at: None, current_bar: state == Forming, provider_received: false }
    }).collect();
    let (completed, _) = history::observed_history_rows(rows, false);
    assert_eq!(completed.len(), 2);
    assert_eq!(completed[0].ts, candles[0].ts);
    assert_eq!(completed[1].ts, candles[1].ts);
}

#[test]
fn refresh_runtime_context_populates_intraday_regime_trail_and_opening_range() {
    let mut params = BTreeMap::new();
    params.insert("opening_bars".to_string(), serde_json::json!(2));
    params.insert("lookback_bars".to_string(), serde_json::json!(2));
    params.insert("offset_bars".to_string(), serde_json::json!(1));
    params.insert("trend_period".to_string(), serde_json::json!(2));
    params.insert("rsi_period".to_string(), serde_json::json!(2));
    params.insert("regime_lookback".to_string(), serde_json::json!(2));
    params.insert("bull_floor".to_string(), serde_json::json!(50.0));
    params.insert("base_trail_pct".to_string(), serde_json::json!(2.0));
    params.insert("bull_trail_pct".to_string(), serde_json::json!(4.0));
    params.insert("overheat_rsi".to_string(), serde_json::json!(75.0));

    let config = WatchBotJobConfig {
        id: "job".to_string(),
        name: "job".to_string(),
        strategy_id: "adaptive_exit_regime_15m".to_string(),
        strategy_name: "adaptive".to_string(),
        strategy_kind: "template".to_string(),
        params,
        builder_state: None,
        strategy_snapshot_yaml: None,
        strategy_snapshot_sha256: None,
        stocks: vec![],
        interval_seconds: 300,
        quantity_per_trade: Some(1),
        buy_sizing_basis: Some("fixed_quantity".to_string()),
        buy_sizing_value: Some(0.0),
        risk_stop_loss_pct: None,
            risk: None,
        sell_sizing_basis: "full".to_string(),
        sell_sizing_value: 0.0,
        signal_timeframe: "15m".to_string(),
        us_daily_signal_timing: Default::default(),
        position_limit_basis: "evaluation".to_string(),
        position_limit_amount: None,
        position_limit_ratio_pct: None,
        daily_loss_limit_pct: None,
        max_drawdown_limit_pct: None,
        consecutive_loss_limit: None,
        max_concurrent_positions: None,
        min_cash_reserve_pct: None,
        risk_policy: WatchBotRiskPolicy::default(),
        protective_stop_price: None,
        protective_take_profit_price: None,
        use_broker_stop: false,
        broker_stop_slippage_pct: None,
        broker_stop_trailing_ratchet: false,
        vi_guard: super::model::WatchBotViGuard::default(),
        rebalance_cadence: None,
        order_price_type: None,
        limit_slippage_cap_pct: None,
        approval_mode: "manual".to_string(),
        allow_auto_protective_exit: false,
        approval_policy_version: 1,
        execution_policy: WatchBotExecutionPolicy::default(),
        paper_starting_cash: 100_000_000,
        commission_rate_pct: Some(0.0),
        tax_rate_pct: Some(0.0),
        slippage_rate_pct: Some(0.0),
        dry_run: true,
        auto_sell: true,
        enabled: true,
        cooldown_seconds: 600,
        entry_allowed_after_hhmm: None,
        entry_allowed_before_hhmm: None,
        force_exit_at_hhmm: None,
        allow_overnight: Some(true),
        execution_provider: "kis".to_string(),
        execution_profile: "prod".to_string(),
        market_session: None,
        benchmark_resolutions: BTreeMap::new(),
        created_at: String::new(),
        updated_at: String::new(),
    };
    let candles = vec![
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 0), 10.0, 11.0, 9.0, 10.0, 100.0),
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 15), 10.0, 12.0, 9.5, 11.0, 120.0),
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 30), 11.0, 13.0, 10.5, 12.0, 140.0),
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 45), 12.0, 14.0, 11.5, 13.0, 160.0),
    ];
    let mut row = WatchBotStockRuntime {
        code: "005930".to_string(),
        name: "삼성전자".to_string(),
        strategy_qty: Some(5),
        ..WatchBotStockRuntime::default()
    };

    refresh_runtime_context(&mut row, &config, &candles, 13.0);

    assert_eq!(row.opening_range_high, Some(12.0));
    assert_eq!(row.opening_range_low, Some(9.0));
    assert_eq!(row.opening_range_mid, Some(10.5));
    assert!(row.opening_range_range_pct.unwrap_or_default() > 33.0);
    assert_eq!(row.current_regime.as_deref(), Some("supercycle"));
    assert!(row.current_regime_score.unwrap_or_default() > 0.5);
    assert!(row.trailing_active);
    assert!(row.trailing_reference_price.unwrap_or_default() > 0.0);
    assert_eq!(row.strategy_peak_price, Some(13.0));
    assert_eq!(row.strategy_trough_price, Some(13.0));
    assert_eq!(
        row.graph_state
            .get("highest_since_entry")
            .and_then(|value| value.as_f64()),
        Some(13.0)
    );
    assert_eq!(
        row.graph_state
            .get("lowest_since_entry")
            .and_then(|value| value.as_f64()),
        Some(13.0)
    );
}

#[test]
fn graph_state_preserves_custom_position_state_during_price_sync() {
    let config = WatchBotJobConfig {
        id: "graph_state_sync".to_string(),
        name: "Graph State Sync".to_string(),
        strategy_name: "Graph State Sync".to_string(),
        strategy_kind: "template".to_string(),
        signal_timeframe: "15m".to_string(),
        us_daily_signal_timing: Default::default(),
        ..WatchBotJobConfig {
            id: String::new(),
            name: String::new(),
            strategy_id: String::new(),
            strategy_name: String::new(),
            strategy_kind: "template".to_string(),
            params: BTreeMap::new(),
            builder_state: None,
            strategy_snapshot_yaml: None,
            strategy_snapshot_sha256: None,
            stocks: Vec::new(),
            interval_seconds: 300,
            quantity_per_trade: Some(1),
            buy_sizing_basis: Some("fixed_quantity".to_string()),
            buy_sizing_value: Some(0.0),
            risk_stop_loss_pct: None,
            risk: None,
            sell_sizing_basis: "full".to_string(),
            sell_sizing_value: 0.0,
            signal_timeframe: "15m".to_string(),
            us_daily_signal_timing: Default::default(),
            position_limit_basis: "evaluation".to_string(),
            position_limit_amount: None,
            position_limit_ratio_pct: None,
            daily_loss_limit_pct: None,
            max_drawdown_limit_pct: None,
            consecutive_loss_limit: None,
            max_concurrent_positions: None,
            min_cash_reserve_pct: None,
            risk_policy: WatchBotRiskPolicy::default(),
            protective_stop_price: None,
            protective_take_profit_price: None,
            use_broker_stop: false,
            broker_stop_slippage_pct: None,
            broker_stop_trailing_ratchet: false,
            vi_guard: super::model::WatchBotViGuard::default(),
            rebalance_cadence: None,
            order_price_type: None,
            limit_slippage_cap_pct: None,
            approval_mode: "manual".to_string(),
            allow_auto_protective_exit: false,
            approval_policy_version: 1,
            execution_policy: WatchBotExecutionPolicy::default(),
            paper_starting_cash: 100_000_000,
            commission_rate_pct: None,
            tax_rate_pct: None,
            slippage_rate_pct: None,
            dry_run: true,
            auto_sell: true,
            enabled: true,
            cooldown_seconds: 600,
            entry_allowed_after_hhmm: None,
            entry_allowed_before_hhmm: None,
            force_exit_at_hhmm: None,
            allow_overnight: Some(true),
            execution_provider: "kis".to_string(),
            execution_profile: "prod".to_string(),
            market_session: None,
            benchmark_resolutions: BTreeMap::new(),
            created_at: String::new(),
            updated_at: String::new(),
        }
    };
    let candles = vec![
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 0), 10.0, 11.0, 9.0, 10.0, 100.0),
        crate::candle::Candle::new(ts(2026, 6, 5, 9, 15), 10.0, 12.0, 9.5, 11.0, 120.0),
    ];
    let mut row = WatchBotStockRuntime {
        code: "005930".to_string(),
        name: "삼성전자".to_string(),
        strategy_qty: Some(0),
        graph_state: BTreeMap::from([(
            "position_state".to_string(),
            serde_json::Value::String("waiting_rebound".to_string()),
        )]),
        ..WatchBotStockRuntime::default()
    };

    refresh_runtime_context(&mut row, &config, &candles, 11.0);

    assert_eq!(
        row.graph_state
            .get("position_state")
            .and_then(|value| value.as_str()),
        Some("waiting_rebound")
    );
}

#[test]
fn runtime_state_transition_messages_capture_opening_range_regime_and_trail_changes() {
    let before = super::helpers::WatchBotStrategyStateSnapshot::default();
    let after = super::helpers::WatchBotStrategyStateSnapshot {
        regime: Some("supercycle".to_string()),
        regime_score: Some(4.0),
        trailing_active: true,
        trailing_reference_price: Some(12_480.0),
        opening_range_high: Some(12_000.0),
        opening_range_low: Some(9_000.0),
        opening_range_mid: Some(10_500.0),
        opening_range_range_pct: Some(33.33),
    };

    let messages = runtime_state_transition_messages(&before, &after);
    assert!(messages
        .iter()
        .any(|message| message.contains("시초 범위가 확보되었습니다")));
    assert!(messages
        .iter()
        .any(|message| message.contains("슈퍼사이클 상태로 전환")));
    assert!(messages
        .iter()
        .any(|message| message.contains("적응형 트레일이 활성화되었습니다")));
}

fn equity_point(timestamp: &str, equity: u64) -> WatchBotEquityPoint {
    WatchBotEquityPoint {
        timestamp: timestamp.to_string(),
        equity,
        ..WatchBotEquityPoint::default()
    }
}

#[test]
fn equity_tail_keeps_short_curves_verbatim_and_serializes_t_equity() {
    let curve: Vec<WatchBotEquityPoint> = (0..5)
        .map(|index| {
            equity_point(
                &format!("2026-07-26T09:00:0{index}+09:00"),
                10_000_000 + index as u64,
            )
        })
        .collect();
    let tail = analytics::downsample_equity_tail(&curve, EQUITY_TAIL_MAX_POINTS);
    assert_eq!(tail.len(), 5);
    assert_eq!(tail[0].t, "2026-07-26T09:00:00+09:00");
    assert_eq!(tail[4].t, "2026-07-26T09:00:04+09:00");
    assert!((tail[4].equity - 10_000_004.0).abs() < f64::EPSILON);
    // 프론트 합의 wire 포맷: {"t": ..., "equity": ...}
    assert_eq!(
        serde_json::to_value(&tail[0]).expect("serialize equity tail point"),
        serde_json::json!({"t": "2026-07-26T09:00:00+09:00", "equity": 10_000_000.0}),
    );
    // 빈 곡선 → 빈 배열.
    assert!(analytics::downsample_equity_tail(&[], EQUITY_TAIL_MAX_POINTS).is_empty());
}

#[test]
fn equity_tail_downsamples_long_curves_to_max_points_keeping_last_point() {
    let curve: Vec<WatchBotEquityPoint> = (0..357)
        .map(|index| {
            equity_point(
                &format!("2026-07-26T09:{:02}:{:02}+09:00", index / 60, index % 60),
                1_000_000 + index as u64,
            )
        })
        .collect();
    let tail = analytics::downsample_equity_tail(&curve, EQUITY_TAIL_MAX_POINTS);
    assert_eq!(tail.len(), EQUITY_TAIL_MAX_POINTS);
    // 첫/마지막 포인트가 반드시 포함되고 시간순이 유지된다.
    assert_eq!(tail[0].t, curve[0].timestamp);
    assert_eq!(tail.last().unwrap().t, curve.last().unwrap().timestamp);
    assert!((tail.last().unwrap().equity - 1_000_356.0).abs() < f64::EPSILON);
    for pair in tail.windows(2) {
        assert!(pair[0].t < pair[1].t);
    }
}

#[test]
fn workspace_equity_tail_sums_jobs_with_initial_capital_and_forward_fill() {
    // 잡 A: 10:00=1_000 → 10:02=1_200 (initial 1_000).
    // 잡 B: 10:01=520 (initial 500) — 최초 포인트 이전에는 initial로 기여.
    let job_a = vec![
        equity_point("2026-07-26T10:00:00+09:00", 1_000),
        equity_point("2026-07-26T10:02:00+09:00", 1_200),
    ];
    let job_b = vec![equity_point("2026-07-26T10:01:00+09:00", 520)];
    let tail = analytics::aggregate_workspace_equity_tail(&[
        (job_a.as_slice(), 1_000),
        (job_b.as_slice(), 500),
    ]);
    assert_eq!(tail.len(), 3);
    assert_eq!(tail[0].t, "2026-07-26T10:00:00+09:00");
    assert!((tail[0].equity - 1_500.0).abs() < f64::EPSILON); // A=1000 + B=initial 500
    assert_eq!(tail[1].t, "2026-07-26T10:01:00+09:00");
    assert!((tail[1].equity - 1_520.0).abs() < f64::EPSILON); // A=ffill 1000 + B=520
    assert_eq!(tail[2].t, "2026-07-26T10:02:00+09:00");
    assert!((tail[2].equity - 1_720.0).abs() < f64::EPSILON); // A=1200 + B=ffill 520

    // 곡선이 빈 잡은 전 구간 initial_capital 상수로 기여한다(성과 합산 관례와 동일).
    let mixed = analytics::aggregate_workspace_equity_tail(&[(job_b.as_slice(), 500), (&[], 300)]);
    assert_eq!(mixed.len(), 1);
    assert!((mixed[0].equity - 820.0).abs() < f64::EPSILON);

    // 빈 곡선 잡만 있으면 빈 배열.
    assert!(analytics::aggregate_workspace_equity_tail(&[(&[], 1_000)]).is_empty());
    assert!(analytics::aggregate_workspace_equity_tail(&[]).is_empty());
}

#[test]
fn workspace_equity_tail_downsamples_combined_curve() {
    let curve: Vec<WatchBotEquityPoint> = (0..250)
        .map(|index| {
            equity_point(
                &format!("2026-07-26T10:{:02}:{:02}+09:00", index / 60, index % 60),
                2_000_000 + index as u64,
            )
        })
        .collect();
    let tail = analytics::aggregate_workspace_equity_tail(&[(curve.as_slice(), 2_000_000)]);
    assert_eq!(tail.len(), EQUITY_TAIL_MAX_POINTS);
    assert_eq!(tail[0].t, curve[0].timestamp);
    assert_eq!(tail.last().unwrap().t, curve.last().unwrap().timestamp);
    assert!((tail.last().unwrap().equity - 2_000_249.0).abs() < f64::EPSILON);
}

#[test]
fn swp4f1_nullable_account_legacy_snapshot_and_mixed_aggregation() {
    let legacy = serde_json::json!({"source":"gateway", "deposit":100,
        "purchase_amount":20, "eval_amount":30, "total_eval":130,
        "available_cash":100, "total_equity":130});
    let known: WatchBotAccountSnapshot = serde_json::from_value(legacy.clone()).unwrap();
    let roundtrip = serde_json::to_value(&known).unwrap();
    for field in ["deposit", "purchase_amount", "eval_amount", "total_eval", "available_cash", "total_equity"] {
        assert_eq!(roundtrip[field], legacy[field]);
    }
    let mut unknown = known.clone();
    unknown.source = "unavailable".into();
    unknown.note = Some("계좌 미확인".into());
    assert!(serde_json::to_value(&unknown).unwrap()["available_cash"].is_null());
    let missing: WatchBotAccountSnapshot = serde_json::from_value(serde_json::json!({})).unwrap();
    assert_eq!(missing.deposit, None);
    for snapshots in [[&known, &unknown], [&unknown, &known]] {
        let mut aggregate = WatchBotAccountSnapshot::default();
        for snapshot in snapshots { super::analytics::merge_distinct_account_snapshot(&mut aggregate, snapshot); }
        let json = serde_json::to_value(&aggregate).unwrap();
        for field in ["deposit", "purchase_amount", "eval_amount", "total_eval", "available_cash", "total_equity"] {
            assert!(json[field].is_null(), "{field}");
        }
        assert_eq!(aggregate.source, "unavailable");
    }
    let mut total = WatchBotAccountSnapshot::default();
    super::analytics::merge_distinct_account_snapshot(&mut total, &known);
    super::analytics::merge_distinct_account_snapshot(&mut total, &known);
    assert_eq!(total.available_cash, Some(200));
    assert_eq!(total.total_equity, Some(260));
}

fn us_orb_config(session: &str) -> WatchBotJobConfig {
    let mut params = BTreeMap::new();
    params.insert("opening_bars".to_string(), serde_json::json!(3));
    WatchBotJobConfig {
        id: "job".to_string(),
        name: "job".to_string(),
        strategy_id: "adaptive_exit_regime_15m".to_string(),
        strategy_name: "adaptive".to_string(),
        strategy_kind: "template".to_string(),
        params,
        builder_state: None,
        strategy_snapshot_yaml: None,
        strategy_snapshot_sha256: None,
        stocks: vec![],
        interval_seconds: 300,
        quantity_per_trade: Some(1),
        buy_sizing_basis: Some("fixed_quantity".to_string()),
        buy_sizing_value: Some(0.0),
        risk_stop_loss_pct: None,
            risk: None,
        sell_sizing_basis: "full".to_string(),
        sell_sizing_value: 0.0,
        signal_timeframe: "15m".to_string(),
        us_daily_signal_timing: Default::default(),
        position_limit_basis: "evaluation".to_string(),
        position_limit_amount: None,
        position_limit_ratio_pct: None,
        daily_loss_limit_pct: None,
        max_drawdown_limit_pct: None,
        consecutive_loss_limit: None,
        max_concurrent_positions: None,
        min_cash_reserve_pct: None,
        risk_policy: WatchBotRiskPolicy::default(),
        protective_stop_price: None,
        protective_take_profit_price: None,
        use_broker_stop: false,
        broker_stop_slippage_pct: None,
        broker_stop_trailing_ratchet: false,
        vi_guard: super::model::WatchBotViGuard::default(),
        rebalance_cadence: None,
        order_price_type: None,
        limit_slippage_cap_pct: None,
        approval_mode: "manual".to_string(),
        allow_auto_protective_exit: false,
        approval_policy_version: 1,
        execution_policy: WatchBotExecutionPolicy::default(),
        paper_starting_cash: 100_000_000,
        commission_rate_pct: Some(0.0),
        tax_rate_pct: Some(0.0),
        slippage_rate_pct: Some(0.0),
        dry_run: true,
        auto_sell: true,
        enabled: true,
        cooldown_seconds: 600,
        entry_allowed_after_hhmm: None,
        entry_allowed_before_hhmm: None,
        force_exit_at_hhmm: None,
        allow_overnight: Some(true),
        execution_provider: "kis".to_string(),
        execution_profile: "prod".to_string(),
        market_session: Some(session.to_string()),
        benchmark_resolutions: BTreeMap::new(),
        created_at: String::new(),
        updated_at: String::new(),
    }
}

#[test]
fn refresh_runtime_context_us_regular_opening_range_follows_the_selected_window() {
    use chrono::TimeZone as _;
    let et = |h: u32, m: u32| {
        chrono_tz::America::New_York
            .with_ymd_and_hms(2024, 7, 1, h, m, 0)
            .unwrap()
            .timestamp()
    };
    // Pre-market highs are 500+, regular-session highs 100..102 (opening_bars = 3).
    let bar = |h, m, high: f64| crate::candle::Candle::new(et(h, m), high - 0.5, high, high - 1.0, high - 0.5, 10.0);
    let mut candles = vec![bar(8, 0, 500.0), bar(8, 15, 501.0), bar(9, 15, 502.0)];
    let config = us_orb_config("regular");
    let mut row = WatchBotStockRuntime::default();

    // Pre-market current bar: no regular opening range yet.
    refresh_runtime_context(&mut row, &config, &candles, 100.0);
    assert_eq!(row.opening_range_high, None);
    assert_eq!(row.opening_range_low, None);

    // Range still forming after two regular bars.
    candles.extend([bar(9, 30, 100.0), bar(9, 45, 101.0)]);
    refresh_runtime_context(&mut row, &config, &candles, 100.0);
    assert_eq!(row.opening_range_high, None);

    // Third regular bar freezes the range from regular bars only (no pre-market 500+).
    candles.push(bar(10, 0, 102.0));
    refresh_runtime_context(&mut row, &config, &candles, 100.0);
    assert_eq!(row.opening_range_high, Some(102.0));
    assert_eq!(row.opening_range_low, Some(99.0));
    assert_eq!(row.opening_range_mid, Some(100.5));

    // After-hours current bar is outside the selected window: yesterday-style value is not kept.
    candles.push(bar(16, 0, 300.0));
    refresh_runtime_context(&mut row, &config, &candles, 100.0);
    assert_eq!(row.opening_range_high, None);
    assert_eq!(row.opening_range_range_pct, None);
}
