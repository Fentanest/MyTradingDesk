use std::collections::BTreeMap;

use chrono::Utc;

use crate::graph_runtime::state::{
    apply_graph_state_updates, sync_builtin_state_from_fill, sync_builtin_state_from_price,
};

use super::lifecycle::now_rfc3339;
use super::{JobExecutionCostSettings, Side, WatchBotFill, WatchBotMoney, WatchBotStockRuntime};

pub(super) struct StrategyFillOutcome {
    pub cash_delta: i64,
    pub fill: WatchBotFill,
}

pub(super) fn refresh_strategy_row_metrics(
    row: &mut WatchBotStockRuntime,
    market_price: f64,
    money: WatchBotMoney,
) {
    let qty = row.strategy_qty.unwrap_or_default();
    let cost_amount = row.strategy_cost_amount.unwrap_or_default();
    let ledger_price = money.to_ledger(market_price);
    let market_value = qty.saturating_mul(ledger_price);
    row.strategy_market_value = Some(market_value);
    row.strategy_cost_amount = Some(cost_amount);
    row.strategy_unrealized_pnl = Some(market_value as i64 - cost_amount as i64);
    if qty == 0 {
        row.strategy_peak_price = None;
        row.strategy_trough_price = None;
        row.trailing_active = false;
        row.trailing_reference_price = None;
        row.current_regime = None;
        row.current_regime_score = None;
    }
    sync_builtin_state_from_price(
        row,
        if market_price.is_finite() && market_price > 0.0 {
            Some(market_price)
        } else {
            None
        },
    );
}

pub(super) fn apply_strategy_fill_to_row(
    row: &mut WatchBotStockRuntime,
    side: Side,
    quantity: u64,
    price: f64,
    money: WatchBotMoney,
    settings: &JobExecutionCostSettings,
    dry_run: bool,
    order_id: Option<String>,
    note: Option<String>,
    graph_state_updates: BTreeMap<String, serde_json::Value>,
) -> StrategyFillOutcome {
    let previous_qty = row.strategy_qty.unwrap_or_default();
    let previous_cost = row.strategy_cost_amount.unwrap_or_default();
    let mut realized_pnl = None;
    let cash_delta;
    let mut filled_quantity = quantity;
    let slippage_rate = (settings.slippage_rate_pct.max(0.0) / 100.0).clamp(0.0, 1.0);
    let ledger_price = money.to_ledger(price);
    let effective_price = match side {
        Side::Buy => ((ledger_price as f64) * (1.0 + slippage_rate))
            .round()
            .max(1.0) as u64,
        Side::Sell => ((ledger_price as f64) * (1.0 - slippage_rate))
            .round()
            .max(1.0) as u64,
    };
    match side {
        Side::Buy => {
            let gross_amount = quantity.saturating_mul(effective_price);
            let known_fee = settings.fee_amount(gross_amount, quantity);
            let fee_amount = known_fee.unwrap_or_default();
            add_cost_reserve(row, super::cost_schedule::unconfirmed_cost_bound(money.is_us(), money.scale, gross_amount, 0, known_fee.is_none(), false));
            let amount = gross_amount.saturating_add(fee_amount);
            let next_qty = previous_qty.saturating_add(quantity);
            let next_cost = previous_cost.saturating_add(amount);
            row.strategy_qty = Some(next_qty);
            row.strategy_cost_amount = Some(next_cost);
            row.strategy_avg_entry_price =
                Some(money.to_display(next_cost) / next_qty.max(1) as f64);
            let effective_price_f64 = money.to_display(effective_price);
            row.strategy_peak_price = Some(
                row.strategy_peak_price
                    .map(|value| value.max(effective_price_f64))
                    .unwrap_or(effective_price_f64),
            );
            row.strategy_trough_price = Some(
                row.strategy_trough_price
                    .map(|value| value.min(effective_price_f64))
                    .unwrap_or(effective_price_f64),
            );
            cash_delta = -(amount as i64);
        }
        Side::Sell => {
            let closable_qty = previous_qty.min(quantity);
            let gross_amount = closable_qty.saturating_mul(effective_price);
            filled_quantity = closable_qty;
            if closable_qty > 0 {
                let closed_cost = sold_cost(previous_cost, closable_qty, previous_qty);
                let known_fee = settings.fee_amount(gross_amount, closable_qty);
                let known_tax = settings.sell_tax_amount(gross_amount, closable_qty);
                let fee_amount = known_fee.unwrap_or_default();
                let tax_amount = known_tax.unwrap_or_default();
                let net_amount = gross_amount.saturating_sub(fee_amount.saturating_add(tax_amount));
                // Realized PnL holds confirmed amounts only; the unknown part is
                // a separate reserve that the win/loss count and breakers honor.
                let pnl = net_amount as i64 - closed_cost as i64;
                let reserve = super::cost_schedule::unconfirmed_cost_bound(money.is_us(), money.scale, gross_amount, pnl, known_fee.is_none(), known_tax.is_none());
                add_cost_reserve(row, reserve);
                let remaining_qty = previous_qty.saturating_sub(closable_qty);
                let remaining_cost = previous_cost.saturating_sub(closed_cost);
                row.strategy_qty = Some(remaining_qty);
                row.strategy_cost_amount = Some(remaining_cost);
                row.strategy_avg_entry_price = if remaining_qty > 0 {
                    Some(money.to_display(remaining_cost) / remaining_qty as f64)
                } else {
                    None
                };
                let total_realized = row.strategy_realized_pnl.unwrap_or_default() + pnl;
                row.strategy_realized_pnl = Some(total_realized);
                row.strategy_closed_trades = row.strategy_closed_trades.saturating_add(1);
                if pnl - reserve as i64 >= 0 {
                    row.strategy_winning_trades = row.strategy_winning_trades.saturating_add(1);
                } else {
                    row.strategy_losing_trades = row.strategy_losing_trades.saturating_add(1);
                }
                realized_pnl = Some(pnl);
            }
            let fee_amount = settings.fee_amount(gross_amount, closable_qty).unwrap_or_default();
            let tax_amount = settings.sell_tax_amount(gross_amount, closable_qty).unwrap_or_default();
            let net_amount = gross_amount.saturating_sub(fee_amount.saturating_add(tax_amount));
            cash_delta = net_amount as i64;
        }
    }
    let effective_display_price = money.to_display(effective_price);
    refresh_strategy_row_metrics(row, effective_display_price, money);
    sync_builtin_state_from_fill(row, side, previous_qty, effective_display_price);
    apply_graph_state_updates(row, &graph_state_updates);
    let gross_amount = filled_quantity.saturating_mul(effective_price);
    // Unknown components stay None on the fill; the cash arithmetic above
    // can only use the known part.
    let fee_amount = settings.fee_amount(gross_amount, filled_quantity);
    let tax_amount = if matches!(side, Side::Sell) {
        settings.sell_tax_amount(gross_amount, filled_quantity)
    } else {
        Some(0)
    };
    let note = super::execution_types::cost_unknown_note(note, fee_amount, tax_amount, matches!(side, Side::Sell) && settings.sell_estimated);
    let slippage_amount = ledger_price
        .abs_diff(effective_price)
        .saturating_mul(filled_quantity);
    StrategyFillOutcome {
        cash_delta,
        fill: WatchBotFill {
            buy_slot: None,
            id: format!("fill_{}", Utc::now().timestamp_millis()),
            timestamp: now_rfc3339(),
            stock_code: row.code.clone(),
            stock_name: row.name.clone(),
            side: match side {
                Side::Buy => "BUY".to_string(),
                Side::Sell => "SELL".to_string(),
            },
            quantity: filled_quantity,
            price: effective_price,
            amount: gross_amount
                .saturating_add(fee_amount.unwrap_or_default())
                .saturating_add(tax_amount.unwrap_or_default()),
            gross_amount: Some(gross_amount),
            fee_amount,
            tax_amount,
            slippage_amount: Some(slippage_amount),
            dry_run,
            provider: String::new(),
            profile: String::new(),
            account: String::new(),
            client_intent_id: None,
            order_id,
            broker_order_bound_at: None,
            signal_key: None,
            root_client_intent_id: None,
            order_type: None,
            venue: None,
            broker_org_no: None,
            cancel_replace_count: 0,
            submitted_quantity: Some(filled_quantity),
            remaining_quantity: Some(0),
            reconciliation_status: Some(if dry_run {
                "simulated_fill".to_string()
            } else {
                "estimated_fill".to_string()
            }),
            reconciled_at: Some(now_rfc3339()),
            note,
            realized_pnl,
            position_qty_after: row.strategy_qty,
            graph_state_updates,
        },
    }
}

/// round_half_up(C*q/Q), without floating-point cost loss.
pub(super) fn sold_cost(cost: u64, qty: u64, owned: u64) -> u64 {
    if owned == 0 { return 0; }
    ((u128::from(cost) * u128::from(qty) + u128::from(owned) / 2) / u128::from(owned)) as u64
}

/// AU-W-COST-F3: accumulate the conservative bound of unresolved fill costs.
pub(super) fn add_cost_reserve(row: &mut WatchBotStockRuntime, reserve: u64) {
    if reserve > 0 {
        row.strategy_cost_reserve = Some(row.strategy_cost_reserve.unwrap_or_default().saturating_add(reserve));
    }
}
