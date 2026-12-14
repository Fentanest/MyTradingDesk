//! SPL 1.2 caller-owned protection and entry-slot lifecycle. No broker I/O.
use super::model::{WatchBotBuySlot, WatchBotBuySlotState as Slot, WatchBotDailyBuys};
use super::*;
use crate::graph_runtime::protection::{self, BarInput, BarOutcome, LedgerView, ProtectConfig};

pub(super) fn settings(runtime: &ResolvedJobRuntime) -> (ProtectConfig, Option<u64>) {
    match runtime {
        ResolvedJobRuntime::Graph(plan) => (
            plan.risk.protection.clone(),
            plan.risk.max_daily_buys_per_symbol,
        ),
        _ => (ProtectConfig::default(), None),
    }
}

pub(super) fn roll_day(daily: &mut WatchBotDailyBuys, date: &str) {
    if daily.date != date {
        daily.date = date.to_string();
        daily.confirmed_ids.clear();
    }
}

pub(super) fn sync_slots(row: &mut WatchBotStockRuntime, fills: &[WatchBotFill], date: &str) {
    roll_day(&mut row.daily_buys, date);
    for fill in fills
        .iter()
        .filter(|f| f.stock_code.eq_ignore_ascii_case(&row.code))
    {
        let Some(slot) = &fill.buy_slot else { continue };
        match slot.state {
            Slot::Reserved => {
                row.daily_buys
                    .reserved_ids
                    .insert(fill.id.clone(), slot.date.clone());
            }
            Slot::Confirmed => {
                row.daily_buys.reserved_ids.remove(&fill.id);
                if slot.date == date {
                    row.daily_buys.confirmed_ids.insert(fill.id.clone());
                }
            }
            Slot::Released => {
                row.daily_buys.reserved_ids.remove(&fill.id);
            }
        }
    }
}

pub(super) fn used_slots(row: &WatchBotStockRuntime, date: &str) -> u64 {
    let confirmed = if row.daily_buys.date == date {
        row.daily_buys.confirmed_ids.len()
    } else {
        0
    };
    (confirmed
        + row
            .daily_buys
            .reserved_ids
            .values()
            .filter(|d| d.as_str() == date)
            .count()) as u64
}

/// A pre-submit reservation also covers a crash/unknown response. It is released
/// only by a definite submission rejection or the contract's history evidence.
pub(super) fn reserve(fill: &mut WatchBotFill, money: WatchBotMoney) {
    if !fill.side.eq_ignore_ascii_case("BUY") || fill.buy_slot.is_some() {
        return;
    }
    if let Ok(at) = chrono::DateTime::parse_from_rfc3339(&fill.timestamp) {
        fill.buy_slot = Some(WatchBotBuySlot {
            date: super::portfolio_risk::market_date_key(at.timestamp(), money),
            state: if fill.quantity > 0 {
                Slot::Confirmed
            } else {
                Slot::Reserved
            },
        });
    }
}

pub(super) fn confirm(fill: &mut WatchBotFill) {
    if fill.quantity > 0 {
        if let Some(slot) = &mut fill.buy_slot {
            slot.state = Slot::Confirmed;
        }
    }
}

/// Kiwoom reports cancel/reject only as free text (`ord_stat` KR, `prcs_stat_name` US).
/// A rejected cancel/amend leaves the original buy alive, so it never proves release.
fn kiwoom_buy_proven_dead(history: &GatewayOrderHistoryOrder) -> bool {
    let status = history.status.trim();
    let lower = status.to_ascii_lowercase();
    if ((status.contains("취소") || status.contains("정정")) && status.contains("거부"))
        || ["cancel_rejected", "cancel rejected", "modify_rejected", "amend_rejected"].iter().any(|word| lower.contains(word))
    {
        return false;
    }
    history.cancelled
        || matches!(lower.as_str(), "canceled" | "cancelled" | "rejected")
        || matches!(status, "거부" | "주문거부" | "매수거부")
}

pub(super) fn release_from_history(
    fill: &mut WatchBotFill,
    history: &GatewayOrderHistoryOrder,
    today: &str,
    is_us: bool,
) {
    let Some(slot) = &mut fill.buy_slot else {
        return;
    };
    if slot.state != Slot::Reserved
        || fill.quantity > 0
        || history.filled_qty > 0
        || !fill
            .order_id
            .as_deref()
            .is_some_and(|id| id.eq_ignore_ascii_case(&history.order_no))
    {
        return;
    }
    let provider = fill.provider.trim().to_ascii_lowercase();
    let proven = match provider.as_str() {
        "kis" if is_us => history.cancelled,
        "kis" => history.status == "cancelled",
        "ls" => slot.date == today && history.cancelled,
        "toss" => matches!(history.status.as_str(), "CANCELED" | "REJECTED"),
        "kiwoom" => kiwoom_buy_proven_dead(history),
        _ => false,
    };
    if proven {
        slot.state = Slot::Released;
    }
}

#[derive(Default)]
pub(super) struct Pending {
    pub buy: u64,
    pub sell: u64,
    pub unresolved: usize,
    pub protection: bool,
}
pub(super) fn pending(fills: &[WatchBotFill], code: &str) -> Pending {
    let mut result = Pending::default();
    for fill in fills.iter().filter(|f| {
        f.stock_code.eq_ignore_ascii_case(code) && ownership::fill_is_active_owned_intent(f)
    }) {
        result.unresolved += 1;
        let quantity = fill
            .submitted_quantity
            .unwrap_or(fill.quantity)
            .saturating_sub(fill.quantity);
        if fill.side.eq_ignore_ascii_case("BUY") {
            result.buy = result.buy.saturating_add(quantity.max(1));
        } else {
            result.sell = result.sell.saturating_add(quantity);
            result.protection |= fill.signal_key.as_deref().is_some_and(|key| {
                key.starts_with("PROTECT_TRAIL:") || key.starts_with("PROTECT_PROFIT:")
            });
        }
    }
    result
}

pub(super) fn settle(row: &mut WatchBotStockRuntime, fills: &[WatchBotFill]) {
    protection::settle_latch(
        &mut row.protect,
        row.strategy_qty.unwrap_or_default() as i64,
        pending(fills, &row.code).unresolved,
    );
}

pub(super) fn on_fill(row: &mut WatchBotStockRuntime, side: Side, before: u64, price: f64) {
    protection::on_fill(
        &mut row.protect,
        if matches!(side, Side::Buy) {
            protection::FillSide::Buy
        } else {
            protection::FillSide::Sell
        },
        row.strategy_qty.unwrap_or_default() as i64,
        price,
        before == 0,
    );
}

pub(super) fn on_bar(
    row: &mut WatchBotStockRuntime,
    config: &ProtectConfig,
    money: WatchBotMoney,
    bar: BarInput,
) -> BarOutcome {
    #[cfg(test)]
    let _ = TEST_BAR_VISITS.try_with(|visits| visits.borrow_mut().push(bar.ts));
    protection::on_bar(
        config,
        &mut row.protect,
        LedgerView {
            qty: row.strategy_qty.unwrap_or_default() as i64,
            cost: row.strategy_cost_amount.unwrap_or_default() as i64,
            scale: money.scale as i64,
        },
        bar,
    )
}

pub(super) fn latch_decision(
    row: &WatchBotStockRuntime,
    fills: &[WatchBotFill],
    fresh: bool,
) -> OrderDecision {
    let pending = pending(fills, &row.code);
    let qty = row
        .strategy_qty
        .unwrap_or_default()
        .saturating_sub(pending.sell);
    if !row.protect.latched || !fresh || pending.buy > 0 || pending.protection || qty == 0 {
        return OrderDecision::None;
    }
    OrderDecision::Ready {
        side: Side::Sell,
        quantity: qty,
        signal_label: row
            .protect
            .latch_reason
            .map(|r| r.as_str())
            .unwrap_or("PROTECT_TRAIL"),
        note: Some("완성봉 보호 청산 래치 — 전략 몫 잔량 청산".into()),
    }
}

pub(super) fn buy_block(
    row: &WatchBotStockRuntime,
    halt: Option<&super::model::WatchBotBuyHalt>,
    limit: Option<u64>,
    date: &str,
) -> Option<String> {
    if row.protect.latched {
        return Some("PROTECT_EXIT_LATCHED: 보호 청산 종결 전 신규 BUY 보류".into());
    }
    if let Some(halt) = halt {
        return Some(format!("BUY_HALT: {}", halt.reason));
    }
    if limit.is_some_and(|n| used_slots(row, date) >= n) {
        return Some("DAILY_BUY_LIMIT: 종목별 하루 매수 한도 도달".into());
    }
    None
}

pub(super) fn risk_sell_reason(reason: &str) -> Option<&'static str> {
    ["STOP_LOSS", "BREAK_EVEN", "TRAILING_STOP", "TIME_STOP", "TIME_WINDOW_GUARD"]
        .into_iter()
        .find(|s| reason == *s)
}

/// Single source for "hard protective exit" (W1 / WTS #139 U1): used by the
/// cooldown exemption, the duplicate-signal key and the manual-approval bypass.
/// Absolute-price take-profit (`take_profit_exit`) is a target, not a hard stop,
/// so it keeps cooldown and manual approval.
pub(super) fn is_hard_protective_exit(
    side: Side, protect_latched: bool, signal_label: &str, signal_reason: &str,
    take_profit_exit: bool,
) -> bool {
    matches!(side, Side::Sell)
        && !take_profit_exit
        && (protect_latched
            || matches!(signal_label, "PROTECTIVE_SELL" | "FORCE_SELL" | "PROTECT_TRAIL" | "PROTECT_PROFIT"
                | "STOP_LOSS" | "BREAK_EVEN" | "TIME_STOP" | "TRAILING_STOP" | "TIME_WINDOW_GUARD")
            || matches!(signal_reason, "STOP_LOSS" | "BREAK_EVEN" | "TIME_STOP" | "TRAILING_STOP" | "TIME_WINDOW_GUARD"))
}

/// Decision key for quote-driven protective exits. The protection pass has no
/// bar (`candle_ts == 0`), so the plain `LABEL:ts` key would be a constant that
/// later de-duplication and consumed approval rows block forever. Holding size
/// and the newest fill id change after a partial exit or re-entry.
pub(super) fn protective_signal_key(
    label: &str, take_profit_exit: bool, candle_ts: i64, holding: u64,
    fills: &[crate::watch_bot::WatchBotFill], code: &str,
) -> String {
    let last_fill = fills.iter().find(|f| f.stock_code.eq_ignore_ascii_case(code))
        .map(|f| f.id.as_str()).unwrap_or("none");
    let kind = if take_profit_exit { "TP" } else { "STOP" };
    format!("{label}:{kind}:{candle_ts}:{holding}:{last_fill}")
}

pub(super) fn mismatch(job: &WatchBotPersistedJob, code: &str) -> Option<String> {
    ownership::confirmed_ownership_mismatch(job, code)
}

/// Return the unchanged original quantity for hard risk exits; cap only general exits.
pub(super) fn sell_decision(
    decision: OrderDecision,
    reason: &str,
    config: &ProtectConfig,
    bull: Option<bool>,
    holding: u64,
) -> OrderDecision {
    match decision {
        OrderDecision::Ready {
            side: Side::Sell,
            quantity,
            signal_label,
            note,
        } => {
            let risk = risk_sell_reason(reason);
            OrderDecision::Ready {
                side: Side::Sell,
                quantity: if risk.is_some() {
                    holding
                } else {
                    protection::bull_sell_qty(config, bull, holding as i64, quantity as i64) as u64
                },
                signal_label: risk.unwrap_or(signal_label),
                note,
            }
        }
        other => other,
    }
}

/// Consume only received completed bars, in label order. Empty calendar slots
/// and continuity annotations never stand in for observed prices.
pub(super) fn consume_bars(
    row: &mut WatchBotStockRuntime,
    config: &ProtectConfig,
    money: WatchBotMoney,
    bars: &[crate::history_cache::Bar],
    through: i64,
) -> Option<bool> {
    let mut closed = bars.iter().filter(|b| {
        b.state == crate::candle_expectations::PeriodState::Closed && b.settlement_at <= through
    }).collect::<Vec<_>>();
    closed.sort_by_key(|b| b.candle.ts);
    closed.dedup_by_key(|b| b.candle.ts);
    let closes = closed.iter().map(|b| b.candle.close).collect::<Vec<_>>();
    let regimes = config.regime.as_ref().map(|r| protection::bull_regime(r, &closes));
    let bull = regimes.as_ref().and_then(|r| r.last()).and_then(|r| r.bull);
    // ATR trail: Wilder ATR per completed bar; warm-up bars stay `None` (never a 0/NaN line).
    let atr = config
        .trail
        .as_ref()
        .and_then(|t| t.atr_period)
        .map(|period| crate::graph_runtime::state::atr_series(
            &closed.iter().map(|b| b.candle).collect::<Vec<_>>(),
            period,
        ));
    if !config.enabled() || row.strategy_qty.unwrap_or_default() == 0 {
        return bull;
    }
    let first = row.protect.cursor_ts
        .or_else(|| row.graph_state.get("entry_time").and_then(|v| v.as_i64()));
    row.protect.gap = None;
    for (i, bar) in closed.iter().enumerate() {
        if first.is_some_and(|cursor| bar.candle.ts <= cursor) { continue; }
        on_bar(row, config, money, BarInput {
            ts: bar.candle.ts, settled_at: bar.settlement_at, high: bar.candle.high, close: bar.candle.close,
            bull: regimes.as_ref().and_then(|r| r.get(i)).and_then(|r| r.bull),
            atr: atr.as_ref().and_then(|a| a.get(i)).copied().flatten(),
        });
    }
    bull
}

pub(super) type ProtectionHistory = (Vec<crate::history_cache::Bar>, Vec<(i64, i64)>);

/// W1's calculation clock, applied to actual provider rows only. Verification
/// flags and missing calendar entries do not grant or withhold these prices.
pub(super) fn received_history(response: crate::history_cache::Response) -> Result<ProtectionHistory, String> {
    if response.health == crate::history_cache::Health::QueryFailed
        || response.reason.as_deref() == Some("provider_response_invalid") {
        return Err(response.reason.unwrap_or_else(|| "protection history fetch failed".into()));
    }
    let mut bars = response.bars;
    bars.sort_by_key(|bar| bar.candle.ts);
    bars.dedup_by_key(|bar| bar.candle.ts);
    // observed_bar derives this field from bar_timing; consume and readiness
    // must use this exact same end, including any producer settlement delay.
    let slots = bars.iter().map(|bar| (bar.candle.ts, bar.settlement_at)).collect();
    Ok((bars, slots))
}

/// Operator quantity changes are not fills. Keep the adjustment time durable
/// until its received baseline close can be resolved, without replaying older bars.
pub(super) fn ownership_quantity_changed(row: &mut WatchBotStockRuntime, before: u64, at: i64, fills: &[WatchBotFill]) {
    let after = row.strategy_qty.unwrap_or_default();
    if after == 0 {
        on_fill(row, Side::Sell, before, 0.0);
        settle(row, fills);
    } else if before == 0 {
        let latched = row.protect.latched;
        let latch_reason = row.protect.latch_reason;
        let latch_bar_ts = row.protect.latch_bar_ts;
        row.protect = protection::ProtectState {
            latched, latch_reason, latch_bar_ts,
            gap: Some(protection::ProtectGap { from_ts: at, to_ts: None, reason: "range_unavailable".into(), since: at }),
            ..Default::default()
        };
    }
}

fn entry_cursor(received: &[(i64, i64)], through: i64) -> Option<i64> {
    received.iter().rev().find(|(_, end)| *end <= through).map(|(ts, _)| *ts)
}

fn initialize_owned_tracking(row: &mut WatchBotStockRuntime, bars: &[crate::history_cache::Bar], received: &[(i64, i64)], at: i64) -> bool {
    let Some(cursor) = entry_cursor(received, at) else { return false };
    let Some(bar) = bars.iter().find(|b| b.candle.ts == cursor
        && b.settlement_at <= at && b.state == crate::candle_expectations::PeriodState::Closed) else { return false };
    row.protect.cursor_ts = Some(cursor);
    row.protect.peak = Some(bar.candle.close);
    row.protect.gap = None;
    true
}

#[cfg(test)]
tokio::task_local! {
    pub(super) static TEST_BAR_VISITS: std::cell::RefCell<Vec<i64>>;
    pub(super) static TEST_HISTORY: (Vec<crate::history_cache::Bar>, Vec<(i64, i64)>, Vec<crate::history_cache::Continuity>);
}

pub(super) async fn advance(
    state: &EngineState,
    job_config: &WatchBotJobConfig,
    row: &mut WatchBotStockRuntime,
    config: &ProtectConfig,
    money: WatchBotMoney,
    session: &str,
    now: chrono::DateTime<Utc>,
) -> (Option<bool>, Option<i64>) {
    if !config.enabled() && config.regime.is_none() {
        return (None, None);
    }
    let minimum = config.regime.as_ref().map_or(1, |r| {
        (r.rsi_period + r.regime_lookback).max(r.trend_period)
    }).max(config.trail.as_ref().and_then(|t| t.atr_period).map_or(1, |p| p + 1));
    // An explicit rebase may retain an unset peak. Its first accepted bar seeds
    // that peak; do not replace the operator's cursor with a new ownership epoch.
    let operator_rebased = row.protect_rebases.last().is_some_and(|record| Some(record.to_cursor_ts) == row.protect.cursor_ts);
    if config.enabled() && row.strategy_qty.unwrap_or_default() > 0 && row.protect.peak.is_none() && row.protect.gap.is_none() && !operator_rebased {
        ownership_quantity_changed(row, 0, now.timestamp(), &[]);
    }
    let initialization_at = row.protect.gap.as_ref().filter(|_| row.strategy_qty.unwrap_or_default() > 0 && row.protect.peak.is_none()).map(|g| g.since);
    #[cfg(test)]
    if let Ok((bars, _, _)) = TEST_HISTORY.try_with(Clone::clone) {
        let received = bars.iter().map(|b| (b.candle.ts, b.settlement_at)).collect::<Vec<_>>();
        return apply_history(row, config, money, &bars, &received, now.timestamp(), initialization_at);
    }
    let result = super::history::fetch_from(
        state,
        &row.code,
        "self",
        &job_config.signal_timeframe,
        session,
        now,
        minimum,
        Some(tokio::time::Instant::now() + super::history::CYCLE_HISTORY_BUDGET),
        initialization_at.or(row.protect.cursor_ts),
    )
    .await;
    let result = result.and_then(received_history);
    match result {
        Ok((bars, received)) => {
            apply_history(row, config, money, &bars, &received, now.timestamp(), initialization_at)
        }
        Err(reason) => {
            row.protect.gap = Some(protection::ProtectGap {
                from_ts: row.protect.cursor_ts.unwrap_or(now.timestamp()),
                to_ts: None,
                reason: "fetch_failed".into(),
                since: row
                    .protect
                    .gap
                    .as_ref()
                    .map_or(now.timestamp(), |g| g.since),
            });
            tracing::warn!(code = %row.code, %reason, "protection history fetch failed");
            row.last_order_message = Some("보호 기준 조회 실패".into());
            (None, None)
        }
    }
}

#[allow(clippy::too_many_arguments)]
fn apply_history(row: &mut WatchBotStockRuntime, config: &ProtectConfig, money: WatchBotMoney,
    bars: &[crate::history_cache::Bar], received: &[(i64, i64)],
    through: i64, initialization_at: Option<i64>,
) -> (Option<bool>, Option<i64>) {
    if let Some(at) = initialization_at {
        if !initialize_owned_tracking(row, bars, received, at) {
            row.last_order_message = Some("보호 기준 확인 대기 — 소유 조정 시점 종가 확인 중".into());
            return (None, None);
        }
    }
    let last = entry_cursor(received, through);
    if config.enabled() && last.is_none() {
        row.last_order_message = Some("보호 기준 확인 대기 — 시세 구간 없음".into());
        row.protect.gap = Some(protection::ProtectGap {
            from_ts: row.protect.cursor_ts.unwrap_or(through), to_ts: None,
            reason: "range_unavailable".into(), since: through,
        });
        return (None, None);
    }
    let bull = consume_bars(row, config, money, bars, through);
    if config.enabled() && row.strategy_qty.unwrap_or_default() == 0 {
        let entry_ready = received.last().is_some_and(|(_, end)| *end <= through);
        row.protect.gap = if entry_ready { None } else {
            row.last_order_message = Some("보호 기준 확인 대기 — 시세 구간 없음".into());
            Some(protection::ProtectGap { from_ts: last.unwrap_or(through), to_ts: None,
                reason: "range_unavailable".into(), since: through })
        };
    }
    (bull, last)
}

/// The ordinary ownership reducer may replay cumulative fills. Protection sees
/// only the newly reported increments, before that reducer, never its replay.
pub(super) async fn apply_fill_changes(
    state: &EngineState,
    job: &mut WatchBotPersistedJob,
    before: &[WatchBotFill],
    config: &ProtectConfig,
    money: WatchBotMoney,
    session: &str,
    event_at: chrono::DateTime<Utc>,
) -> Result<(), String> {
    let mut changes = job
        .fills
        .iter()
        .filter_map(|fill| {
            let old = before.iter().find(|old| old.id == fill.id);
            let previous = old.map_or(0, |f| f.quantity);
            if fill.quantity <= previous {
                return None;
            }
            let mut delta = fill.clone();
            delta.quantity -= previous;
            delta.gross_amount = Some(
                fill.gross_amount
                    .unwrap_or(fill.price.saturating_mul(fill.quantity))
                    .saturating_sub(old.map_or(0, |f| {
                        f.gross_amount.unwrap_or(f.price.saturating_mul(f.quantity))
                    })),
            );
            // AU-W-COST-F1: an unknown cost stays unknown in the increment.
            delta.fee_amount = fill.fee_amount.map(|fee| {
                fee.saturating_sub(old.and_then(|f| f.fee_amount).unwrap_or_default())
            });
            delta.tax_amount = fill.tax_amount.map(|tax| {
                tax.saturating_sub(old.and_then(|f| f.tax_amount).unwrap_or_default())
            });
            delta.price = delta.gross_amount.unwrap_or_default() / delta.quantity;
            Some(delta)
        })
        .collect::<Vec<_>>();
    // Native events contain exactly one increment. Aggregate REST rows have no
    // execution timestamp in the current gateway contract; see S4A report.
    changes.sort_by(|a, b| a.timestamp.cmp(&b.timestamp));
    for mut fill in changes {
        let Some(row) = job
            .stocks
            .iter_mut()
            .find(|r| r.code.eq_ignore_ascii_case(&fill.stock_code))
        else {
            continue;
        };
        let (_, entry_cursor) =
            advance(state, &job.config, row, config, money, session, event_at).await;
        apply_fill_delta(row, &mut fill, config, money, entry_cursor)?;
        settle(row, &job.fills);
    }
    let today = super::portfolio_risk::market_date_key(event_at.timestamp(), money);
    for row in &mut job.stocks {
        sync_slots(row, &job.fills, &today);
        settle(row, &job.fills);
    }
    Ok(())
}

pub(super) fn apply_fill_delta(
    row: &mut WatchBotStockRuntime,
    fill: &mut WatchBotFill,
    config: &ProtectConfig,
    money: WatchBotMoney,
    entry_cursor: Option<i64>,
) -> Result<(), String> {
    let before_qty = row.strategy_qty.unwrap_or_default();
    if config.enabled()
        && (row.protect.gap.is_some() || (before_qty == 0 && entry_cursor.is_none()))
    {
        return Err(
            "PROTECT_GAP_PENDING: 체결 이전 완성봉 확보 후 체결 사건을 재시도합니다".into(),
        );
    }
    super::reconcile::apply_reconciled_fill_to_row(row, fill, money);
    let side = if fill.side.eq_ignore_ascii_case("BUY") {
        Side::Buy
    } else {
        Side::Sell
    };
    if config.enabled() {
        if before_qty == 0 && matches!(side, Side::Buy) {
            row.protect.cursor_ts = entry_cursor.or(row.protect.cursor_ts);
        }
        on_fill(row, side, before_qty, money.to_display(fill.price));
    }
    Ok(())
}

pub(super) fn copy_runtime_projection(job: &mut WatchBotPersistedJob, row: &WatchBotStockRuntime) {
    if let Some(stored) = job
        .stocks
        .iter_mut()
        .find(|r| r.code.eq_ignore_ascii_case(&row.code))
    {
        *stored = row.clone();
    }
}

#[cfg(test)]
#[derive(Debug)]
pub(super) enum StopCancelResult {
    Confirmed,
    Failed(String),
    Unknown(String),
}
#[cfg(test)]
impl StopCancelResult {
    pub(super) fn from_result(result: Result<(), String>) -> Self {
        match result {
            Ok(()) => Self::Confirmed,
            Err(error) => match super::order_outcome::error_outcome(&error) {
                super::order_outcome::Outcome::Rejected(_) | super::order_outcome::Outcome::NotSent => Self::Failed(error),
                _ => Self::Unknown(error),
            },
        }
    }
}
#[cfg(test)]
pub(super) fn accept_stop_cancel(row: &mut WatchBotStockRuntime, result: StopCancelResult) -> bool {
    match result {
        StopCancelResult::Confirmed => {
            row.broker_stop_order_no = None;
            row.broker_stop_org_no = None;
            true
        }
        StopCancelResult::Failed(reason) | StopCancelResult::Unknown(reason) => {
            row.last_order_status = Some("broker_stop_cancel_unconfirmed".into());
            tracing::warn!(%reason, code = %row.code, "broker stop cancel unconfirmed");
            row.last_order_message = Some(
                "보호 주문 취소 미확인 — 매도 보류, 보호 주문 유지".to_string(),
            );
            false
        }
    }
}

#[cfg(test)]
#[path = "protect_ledger_tests.rs"]
mod tests;

/// Never advance past another accepted fill that has not reached the ledger.
pub(super) fn pending_fill_cutoff(
    job: &WatchBotPersistedJob,
    code: &str,
    applied_key: Option<&str>,
    now: chrono::DateTime<Utc>,
) -> chrono::DateTime<Utc> {
    job.runtime_events
        .iter()
        .filter(|record| {
            record.event.kind == "order_fill"
                && record.event.symbol.eq_ignore_ascii_case(code)
                && record.status != "processed"
                && applied_key != Some(record.dedupe_key.as_str())
        })
        .filter_map(|record| {
            chrono::DateTime::parse_from_rfc3339(&record.event.event_at)
                .ok()
                .map(|at| at.with_timezone(&Utc))
        })
        .min()
        .map_or(now, |at| at.min(now))
}
