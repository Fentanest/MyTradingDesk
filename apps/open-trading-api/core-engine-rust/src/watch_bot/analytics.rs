use std::collections::{BTreeMap, HashMap};

use super::ledger::StrategyFillOutcome;
use super::lifecycle::now_rfc3339;
use super::{
    build_virtual_position_sizing_snapshot, normalize_position_limit_basis, resolve_job_money,
    GatewayBalanceSummary, JobExecutionSettings, WatchBotAccountSnapshot, WatchBotEquityPoint,
    WatchBotEquityTailPoint, WatchBotFill, WatchBotJobConfig, WatchBotPerformanceSummary,
    WatchBotPersistedJob, WatchBotStockRuntime, EQUITY_TAIL_MAX_POINTS, MAX_EQUITY_POINTS_PER_JOB,
};

#[cfg(test)]
pub(super) fn merge_workspace_account_snapshot(
    aggregate: &mut WatchBotAccountSnapshot,
    snapshot: &WatchBotAccountSnapshot,
) {
    if snapshot.source == "gateway" {
        *aggregate = snapshot.clone();
        return;
    }
    merge_distinct_account_snapshot(aggregate, snapshot);
}

pub(super) fn merge_distinct_account_snapshot(
    aggregate: &mut WatchBotAccountSnapshot,
    snapshot: &WatchBotAccountSnapshot,
) {
    if aggregate.source.trim().is_empty() {
        *aggregate = snapshot.clone();
        aggregate.source = "distinct_account_sum".into();
    } else {
        aggregate.deposit = aggregate.deposit.zip(snapshot.deposit).map(|(a, b)| a.saturating_add(b));
        aggregate.purchase_amount = aggregate.purchase_amount.zip(snapshot.purchase_amount).map(|(a, b)| a.saturating_add(b));
        aggregate.eval_amount = aggregate.eval_amount.zip(snapshot.eval_amount).map(|(a, b)| a.saturating_add(b));
        aggregate.total_eval = aggregate.total_eval.zip(snapshot.total_eval).map(|(a, b)| a.saturating_add(b));
        aggregate.available_cash = aggregate.available_cash.zip(snapshot.available_cash).map(|(a, b)| a.saturating_add(b));
        aggregate.total_equity = aggregate.total_equity.zip(snapshot.total_equity).map(|(a, b)| a.saturating_add(b));
        aggregate.updated_at = snapshot.updated_at.clone().or(aggregate.updated_at.clone());
    }
    // An unknown contributor cannot become a confirmed partial sum, in either order.
    if snapshot.source == "unavailable" || aggregate.source == "unavailable"
        || [aggregate.deposit, aggregate.purchase_amount, aggregate.eval_amount,
            aggregate.total_eval, aggregate.available_cash, aggregate.total_equity]
            .iter().any(Option::is_none)
    {
        aggregate.source = "unavailable".into();
        aggregate.note = Some("계좌 미확인".into());
        aggregate.deposit = None;
        aggregate.purchase_amount = None;
        aggregate.eval_amount = None;
        aggregate.total_eval = None;
        aggregate.available_cash = None;
        aggregate.total_equity = None;
    }
}

pub(super) fn merge_workspace_performance(
    aggregate: &mut WatchBotPerformanceSummary,
    next: &WatchBotPerformanceSummary,
) {
    aggregate.initial_capital = aggregate
        .initial_capital
        .saturating_add(next.initial_capital);
    aggregate.current_equity = aggregate.current_equity.saturating_add(next.current_equity);
    aggregate.cash_balance = aggregate.cash_balance.saturating_add(next.cash_balance);
    aggregate.position_value = aggregate.position_value.saturating_add(next.position_value);
    aggregate.cost_reserve = aggregate.cost_reserve.saturating_add(next.cost_reserve);
    aggregate.realized_pnl += next.realized_pnl;
    aggregate.unrealized_pnl += next.unrealized_pnl;
    aggregate.total_pnl += next.total_pnl;
    aggregate.closed_trades = aggregate.closed_trades.saturating_add(next.closed_trades);
    aggregate.winning_trades = aggregate.winning_trades.saturating_add(next.winning_trades);
    aggregate.losing_trades = aggregate.losing_trades.saturating_add(next.losing_trades);
    aggregate.updated_at = next
        .updated_at
        .clone()
        .or_else(|| aggregate.updated_at.clone());
    aggregate.max_drawdown_pct = match (aggregate.max_drawdown_pct, next.max_drawdown_pct) {
        (Some(left), Some(right)) => Some(left.min(right)),
        (None, Some(right)) => Some(right),
        (left, None) => left,
    };
    aggregate.total_return_pct = if aggregate.initial_capital > 0 {
        Some(
            ((aggregate.current_equity as f64 - aggregate.initial_capital as f64)
                / aggregate.initial_capital as f64)
                * 100.0,
        )
    } else {
        None
    };
    aggregate.win_rate_pct = if aggregate.closed_trades > 0 {
        Some((aggregate.winning_trades as f64 / aggregate.closed_trades as f64) * 100.0)
    } else {
        None
    };
}

pub(super) fn seed_job_performance(
    initial_capital: u64,
    performance: &mut WatchBotPerformanceSummary,
    live_total_equity: u64,
) {
    if performance.initial_capital == 0 {
        performance.initial_capital = if initial_capital > 0 {
            initial_capital
        } else {
            live_total_equity.max(1)
        };
    }
    if performance.cash_balance == 0 {
        performance.cash_balance = performance.initial_capital;
    }
}

fn apply_signed_delta(value: u64, delta: i128) -> u64 {
    if delta >= 0 {
        value.saturating_add(delta as u64)
    } else {
        value.saturating_sub((-delta) as u64)
    }
}

fn rebase_symbol_curves_for_initial_capital(
    curves: &mut BTreeMap<String, BTreeMap<String, u64>>,
    old_initial_capital: u64,
    new_initial_capital: u64,
) {
    if old_initial_capital == 0 || old_initial_capital == new_initial_capital {
        return;
    }
    let old_initial_capital = old_initial_capital as u128;
    let new_initial_capital = new_initial_capital as u128;
    for series in curves.values_mut() {
        for value in series.values_mut() {
            let scaled = ((*value as u128)
                .saturating_mul(new_initial_capital)
                .saturating_add(old_initial_capital / 2))
                / old_initial_capital;
            *value = scaled.max(1) as u64;
        }
    }
}

fn recompute_equity_curve_metrics(
    points: &mut [WatchBotEquityPoint],
    initial_capital: u64,
) -> Option<f64> {
    let mut peak_equity = 0_u64;
    let mut max_drawdown_pct: Option<f64> = None;
    for point in points.iter_mut() {
        peak_equity = peak_equity.max(point.equity);
        point.return_pct = if initial_capital > 0 {
            ((point.equity as f64 - initial_capital as f64) / initial_capital as f64) * 100.0
        } else {
            0.0
        };
        point.drawdown_pct = if peak_equity > 0 {
            ((point.equity as f64 / peak_equity as f64) - 1.0) * 100.0
        } else {
            0.0
        };
        max_drawdown_pct = Some(
            max_drawdown_pct
                .unwrap_or(point.drawdown_pct)
                .min(point.drawdown_pct),
        );
    }
    max_drawdown_pct
}

fn infer_virtual_market_price(row: &WatchBotStockRuntime, money: super::WatchBotMoney) -> f64 {
    if let Some(price) = row
        .last_price
        .filter(|value| value.is_finite() && *value > 0.0)
    {
        return price;
    }
    let qty = row.strategy_qty.unwrap_or_default();
    if qty == 0 {
        return 0.0;
    }
    if let Some(market_value) = row.strategy_market_value.filter(|value| *value > 0) {
        return money.to_display((market_value / qty).max(1));
    }
    if let Some(cost_amount) = row.strategy_cost_amount.filter(|value| *value > 0) {
        return money.to_display((cost_amount / qty).max(1));
    }
    0.0
}

pub(super) fn refresh_dry_run_job_snapshots(
    job: &mut WatchBotPersistedJob,
    execution_settings: &JobExecutionSettings,
) {
    let money = resolve_job_money(&job.config.stocks).unwrap_or(super::WatchBotMoney::KRW);
    let total_purchase = job
        .stocks
        .iter()
        .map(|row| row.strategy_cost_amount.unwrap_or_default())
        .sum::<u64>();
    let total_market = job
        .stocks
        .iter()
        .map(|row| row.strategy_market_value.unwrap_or_default())
        .sum::<u64>();
    for row in &mut job.stocks {
        let sizing = build_virtual_position_sizing_snapshot(
            &job.config,
            row,
            &execution_settings.costs.for_stock(&row.code, None),
            job.performance.cash_balance,
            job.performance.cash_balance.saturating_add(total_purchase),
            job.performance.cash_balance.saturating_add(total_market),
            infer_virtual_market_price(row, money),
            money,
        );
        row.holding_qty = row.strategy_qty;
        row.pending_qty = Some(0);
        row.holding_eval_amount = Some(sizing.holding_eval_amount);
        row.holding_purchase_amount = Some(sizing.holding_purchase_amount);
        row.holding_ratio_pct = sizing.holding_ratio_pct;
        row.holding_ratio_basis = Some(sizing.basis);
    }
    job.account = build_virtual_account_snapshot(&job.config, &job.performance, &job.stocks);
    job.performance =
        rebuild_job_performance(job.performance.clone(), &job.stocks, &job.account, money);
}

pub(super) fn rebase_dry_run_job_for_starting_cash(
    job: &mut WatchBotPersistedJob,
    execution_settings: &JobExecutionSettings,
    old_initial_capital: u64,
    new_initial_capital: u64,
) -> bool {
    if !job.config.dry_run || old_initial_capital == new_initial_capital {
        return false;
    }
    let money = resolve_job_money(&job.config.stocks).unwrap_or(super::WatchBotMoney::KRW);
    let old_ledger = money.config_amount_to_ledger(old_initial_capital).max(1);
    let new_ledger = money.config_amount_to_ledger(new_initial_capital).max(1);
    let delta = new_ledger as i128 - old_ledger as i128;
    job.config.paper_starting_cash = new_initial_capital.max(1);
    job.performance.initial_capital = new_ledger;
    job.performance.cash_balance = apply_signed_delta(job.performance.cash_balance, delta);
    rebase_symbol_curves_for_initial_capital(&mut job.symbol_curves, old_ledger, new_ledger);
    for point in &mut job.equity_curve {
        point.cash = apply_signed_delta(point.cash, delta);
        point.equity = apply_signed_delta(point.equity, delta);
    }
    refresh_dry_run_job_snapshots(job, execution_settings);
    if let Some(max_drawdown_pct) =
        recompute_equity_curve_metrics(&mut job.equity_curve, job.performance.initial_capital)
    {
        job.performance.max_drawdown_pct = Some(max_drawdown_pct);
    }
    true
}

pub(super) fn actual_account_total_equity(
    summary: &GatewayBalanceSummary,
    account_has_holdings: bool,
) -> Option<u64> {
    let total_eval = summary.total_eval?;
    if total_eval > 0 {
        Some(total_eval)
    } else if account_has_holdings {
        None
    } else {
        summary.settlement_deposit
    }
}

fn build_virtual_account_snapshot(
    config: &WatchBotJobConfig,
    performance: &WatchBotPerformanceSummary,
    rows: &[WatchBotStockRuntime],
) -> WatchBotAccountSnapshot {
    let purchase_amount = rows
        .iter()
        .map(|row| row.strategy_cost_amount.unwrap_or_default())
        .sum::<u64>();
    let eval_amount = rows
        .iter()
        .map(|row| row.strategy_market_value.unwrap_or_default())
        .sum::<u64>();
    WatchBotAccountSnapshot {
        source: "virtual".to_string(),
        basis: normalize_position_limit_basis(&config.position_limit_basis),
        deposit: Some(performance.cash_balance),
        purchase_amount: Some(purchase_amount),
        eval_amount: Some(eval_amount),
        total_eval: Some(performance.cash_balance.saturating_add(eval_amount)),
        available_cash: Some(performance.cash_balance),
        total_equity: Some(performance.cash_balance.saturating_add(eval_amount)),
        updated_at: Some(now_rfc3339()),
        note: Some("가상 매매 기준".to_string()),
    }
}

pub(super) fn build_gateway_account_snapshot(
    config: &WatchBotJobConfig,
    summary: &GatewayBalanceSummary,
    account_has_holdings: bool,
) -> WatchBotAccountSnapshot {
    WatchBotAccountSnapshot {
        source: "gateway".to_string(),
        basis: normalize_position_limit_basis(&config.position_limit_basis),
        deposit: Some(summary.deposit),
        purchase_amount: Some(summary.purchase_amount),
        eval_amount: Some(summary.eval_amount),
        total_eval: summary.total_eval,
        available_cash: resolve_job_money(&config.stocks).ok()
            .and_then(|money| super::sizing::available_buy_cash(config, summary, money)),
        total_equity: actual_account_total_equity(summary, account_has_holdings),
        // 실제 잔고 관측 시각. 낡은 시각을 "방금" 으로 덮어 보이지 않는다(미확인이면 None).
        updated_at: summary.observed_at.map(|at| at.to_rfc3339()),
        note: Some(if summary.total_eval.is_none() {
            "해외 계좌 평가 기준 미확인 · 매수 보류"
        } else {
            "실제 계좌 기준"
        }.to_string()),
    }
}

pub(super) fn rebuild_job_performance(
    mut previous: WatchBotPerformanceSummary,
    rows: &[WatchBotStockRuntime],
    account: &WatchBotAccountSnapshot,
    money: super::WatchBotMoney,
) -> WatchBotPerformanceSummary {
    let position_value = rows
        .iter()
        .map(|row| row.strategy_market_value.unwrap_or_default())
        .sum::<u64>();
    let realized_pnl = rows
        .iter()
        .map(|row| row.strategy_realized_pnl.unwrap_or_default())
        .sum::<i64>();
    let unrealized_pnl = rows
        .iter()
        .map(|row| row.strategy_unrealized_pnl.unwrap_or_default())
        .sum::<i64>();
    let closed_trades = rows
        .iter()
        .map(|row| row.strategy_closed_trades)
        .sum::<u64>();
    let winning_trades = rows
        .iter()
        .map(|row| row.strategy_winning_trades)
        .sum::<u64>();
    let losing_trades = rows
        .iter()
        .map(|row| row.strategy_losing_trades)
        .sum::<u64>();
    // Capture the prior cumulative win/loss counts before overwriting so the
    // circuit-breaker streak can be advanced by this cycle's delta (테마 A: A7).
    let new_wins = winning_trades.saturating_sub(previous.winning_trades);
    let new_losses = losing_trades.saturating_sub(previous.losing_trades);
    previous.position_value = position_value;
    previous.current_equity = previous.cash_balance.saturating_add(position_value);
    // AU-W-COST-F5: the breaker basis is net of the unresolved-cost bound, and
    // so are its day-start and peak (an old bound is not a new day's loss).
    previous.cost_reserve = rows
        .iter()
        .map(|row| row.strategy_cost_reserve.unwrap_or_default())
        .fold(0u64, u64::saturating_add);
    // Advance circuit-breaker tracking (peak / day-start equity / loss streak).
    // These fields only feed the opt-in breakers in `portfolio_risk`; jobs with
    // no limits configured are unaffected.
    let tracking = super::portfolio_risk::update_circuit_tracking(
        previous.day_start_equity,
        previous.day_start_date.as_deref(),
        previous.peak_equity,
        previous.consecutive_losses,
        previous.current_equity.saturating_sub(previous.cost_reserve),
        &super::portfolio_risk::market_date_key(chrono::Utc::now().timestamp(), money),
        new_wins,
        new_losses,
    );
    previous.day_start_equity = tracking.day_start_equity;
    previous.day_start_date = tracking.day_start_date;
    previous.peak_equity = tracking.peak_equity;
    previous.consecutive_losses = tracking.consecutive_losses;
    previous.realized_pnl = realized_pnl;
    previous.unrealized_pnl = unrealized_pnl;
    previous.total_pnl = realized_pnl + unrealized_pnl;
    previous.closed_trades = closed_trades;
    previous.winning_trades = winning_trades;
    previous.losing_trades = losing_trades;
    previous.win_rate_pct = if closed_trades > 0 {
        Some((winning_trades as f64 / closed_trades as f64) * 100.0)
    } else {
        None
    };
    previous.total_return_pct = if previous.initial_capital > 0 {
        Some(
            ((previous.current_equity as f64 - previous.initial_capital as f64)
                / previous.initial_capital as f64)
                * 100.0,
        )
    } else {
        None
    };
    previous.updated_at = account.updated_at.clone().or_else(|| Some(now_rfc3339()));
    previous
}

pub(super) fn push_fill(fills: &mut Vec<WatchBotFill>, fill: StrategyFillOutcome) {
    if fill.fill.quantity == 0
        && fill.fill.submitted_quantity.unwrap_or_default() == 0
        && fill.fill.order_id.is_none()
    {
        return;
    }
    fills.insert(0, fill.fill);
}

pub(super) fn push_equity_point(
    points: &mut Vec<WatchBotEquityPoint>,
    performance: &mut WatchBotPerformanceSummary,
) {
    let peak_equity = points
        .iter()
        .map(|point| point.equity)
        .max()
        .unwrap_or(performance.current_equity)
        .max(performance.current_equity);
    let drawdown_pct = if peak_equity > 0 {
        ((performance.current_equity as f64 / peak_equity as f64) - 1.0) * 100.0
    } else {
        0.0
    };
    performance.max_drawdown_pct = Some(
        performance
            .max_drawdown_pct
            .unwrap_or(drawdown_pct)
            .min(drawdown_pct),
    );
    points.push(WatchBotEquityPoint {
        timestamp: now_rfc3339(),
        equity: performance.current_equity,
        cash: performance.cash_balance,
        position_value: performance.position_value,
        realized_pnl: performance.realized_pnl,
        unrealized_pnl: performance.unrealized_pnl,
        total_pnl: performance.total_pnl,
        return_pct: performance.total_return_pct.unwrap_or_default(),
        drawdown_pct,
    });
    if points.len() > MAX_EQUITY_POINTS_PER_JOB {
        let overflow = points.len() - MAX_EQUITY_POINTS_PER_JOB;
        points.drain(0..overflow);
    }
}

/// 균등 간격 다운샘플 인덱스. `len > max_points`이면 첫/마지막 포인트를 포함해
/// strictly increasing 인덱스 `max_points`개를 돌려준다(마지막 포인트 항상 포함).
fn downsample_indices(len: usize, max_points: usize) -> Vec<usize> {
    if len == 0 || max_points == 0 {
        return Vec::new();
    }
    if len <= max_points {
        return (0..len).collect();
    }
    if max_points == 1 {
        return vec![len - 1];
    }
    // len > max_points 이므로 (len-1)/(max_points-1) >= 1 → 인덱스 중복 없음.
    (0..max_points)
        .map(|index| index * (len - 1) / (max_points - 1))
        .collect()
}

/// 잡 equity_curve → 대시보드 스파크라인용 `equity_tail` 다운샘플.
pub(super) fn downsample_equity_tail(
    points: &[WatchBotEquityPoint],
    max_points: usize,
) -> Vec<WatchBotEquityTailPoint> {
    downsample_indices(points.len(), max_points)
        .into_iter()
        .map(|index| WatchBotEquityTailPoint {
            t: points[index].timestamp.clone(),
            equity: points[index].equity as f64,
        })
        .collect()
}

/// 워크스페이스 집계 equity_tail.
///
/// `merge_workspace_performance`가 잡별 initial_capital/current_equity를 단순 합산하는
/// 관례에 맞춰, 시점별 워크스페이스 equity = Σ(각 잡의 그 시점 equity)로 계산한다.
/// 각 잡은 자신의 최초 포인트 이전 구간에는 initial_capital로, 이후에는 직전 값
/// forward-fill로 기여한다. 합산 뒤 최대 `EQUITY_TAIL_MAX_POINTS`개로 다운샘플한다.
///
/// 타임스탬프는 `now_rfc3339` 단일 생성원이 만든 동일 포맷 문자열이라는 전제 하에
/// 사전순 정렬로 시간순을 얻는다(잡별 curve 자체는 append 순서 = 시간순).
pub(super) fn aggregate_workspace_equity_tail(
    job_curves: &[(&[WatchBotEquityPoint], u64)],
) -> Vec<WatchBotEquityTailPoint> {
    let mut timestamps: Vec<&str> = job_curves
        .iter()
        .flat_map(|(curve, _)| curve.iter().map(|point| point.timestamp.as_str()))
        .collect();
    timestamps.sort_unstable();
    timestamps.dedup();
    if timestamps.is_empty() {
        return Vec::new();
    }
    let mut combined: Vec<WatchBotEquityTailPoint> = timestamps
        .into_iter()
        .map(|timestamp| WatchBotEquityTailPoint {
            t: timestamp.to_string(),
            equity: 0.0,
        })
        .collect();
    for (curve, initial_capital) in job_curves {
        let mut cursor = 0usize;
        let mut last_equity = *initial_capital as f64;
        for point in combined.iter_mut() {
            while cursor < curve.len() && curve[cursor].timestamp.as_str() <= point.t.as_str() {
                last_equity = curve[cursor].equity as f64;
                cursor += 1;
            }
            point.equity += last_equity;
        }
    }
    if combined.len() <= EQUITY_TAIL_MAX_POINTS {
        return combined;
    }
    downsample_indices(combined.len(), EQUITY_TAIL_MAX_POINTS)
        .into_iter()
        .map(|index| combined[index].clone())
        .collect()
}

pub(super) fn push_symbol_curve_points(
    curves: &mut BTreeMap<String, BTreeMap<String, u64>>,
    performance: &WatchBotPerformanceSummary,
    rows: &[WatchBotStockRuntime],
    money: super::WatchBotMoney,
) {
    let timestamp = now_rfc3339();
    let initial_capital = performance.initial_capital.max(1);
    for row in rows {
        let Some(base_price) = row.curve_base_price.filter(|value| *value > 0) else {
            continue;
        };
        let Some(last_price) = row.last_price.filter(|value| *value > 0.0) else {
            continue;
        };
        let normalized = ((last_price / money.to_display(base_price)) * initial_capital as f64)
            .round()
            .max(1.0) as u64;
        let series = curves.entry(row.code.clone()).or_default();
        series.insert(timestamp.clone(), normalized);
        while series.len() > MAX_EQUITY_POINTS_PER_JOB {
            let Some(first_key) = series.keys().next().cloned() else {
                break;
            };
            series.remove(&first_key);
        }
    }
}

pub(super) fn push_benchmark_curve_points(
    curves: &mut BTreeMap<String, BTreeMap<String, f64>>,
    benchmark_prices: &HashMap<String, f64>,
) {
    let timestamp = now_rfc3339();
    for (label, price) in benchmark_prices {
        if !price.is_finite() || *price <= 0.0 {
            continue;
        }
        let series = curves.entry(label.clone()).or_default();
        series.insert(timestamp.clone(), *price);
        while series.len() > MAX_EQUITY_POINTS_PER_JOB {
            let Some(first_key) = series.keys().next().cloned() else {
                break;
            };
            series.remove(&first_key);
        }
    }
}
