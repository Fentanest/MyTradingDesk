use super::{
    GatewayBalanceSummary, GatewayBatchPrice, GatewayHolding, JobExecutionCostSettings,
    PositionSizingSnapshot, WatchBotJobConfig, WatchBotMoney, WatchBotStock, WatchBotStockRuntime,
};

pub(super) struct BuyQuantityDecision {
    pub quantity: Option<u64>,
    pub note: Option<String>,
    pub blocked_reason: Option<String>,
}

pub(super) fn resolve_buy_quantity(
    config: &WatchBotJobConfig,
    stock: Option<&WatchBotStock>,
    sizing: &PositionSizingSnapshot,
    holding_qty: u64,
    allow_position_add: bool,
    // Amount this strategy has already committed (current holdings + buys queued
    // earlier in this cycle), in the limit basis. Used so the job-level 금액 한도 /
    // 총자산 비중 한도 cap the strategy *total*, not each symbol — a universe ticker
    // then stays within one budget no matter how many symbols trigger.
    strategy_committed_amount: u64,
    money: WatchBotMoney,
) -> BuyQuantityDecision {
    let base_quantity = resolve_base_buy_quantity(config, sizing);
    if base_quantity == 0 {
        return BuyQuantityDecision {
            quantity: None,
            note: None,
            blocked_reason: Some(
                "사용가능 예수금 기준으로 매수 수량을 배정할 수 없습니다.".to_string(),
            ),
        };
    }
    let mut allowed_quantity = base_quantity;
    let mut notes = Vec::new();
    let mut active_limit = false;
    if config
        .buy_sizing_basis.as_deref().unwrap_or("fixed_quantity")
        .eq_ignore_ascii_case("available_cash_pct")
    {
        notes.push(format!(
            "사용가능 예수금 {:.1}% 기준",
            config.buy_sizing_value.unwrap_or_default().clamp(0.0, 100.0)
        ));
    } else if config
        .buy_sizing_basis.as_deref().unwrap_or("fixed_quantity")
        .eq_ignore_ascii_case("risk_per_trade_pct")
    {
        notes.push(format!(
            "트레이드당 리스크 {:.2}% (손절 {:.2}%)",
            config.buy_sizing_value.unwrap_or_default().clamp(0.0, 100.0),
            config.risk_stop_loss_pct.unwrap_or_default()
        ));
    }

    if let Some(limit_amount) = effective_stock_position_limit_amount(config, stock)
        .map(|value| money.config_amount_to_ledger(value))
    {
        active_limit = true;
        let remaining_amount = limit_amount.saturating_sub(sizing.holding_basis_amount);
        let max_quantity = remaining_amount / sizing.estimated_unit_amount.max(1);
        allowed_quantity = allowed_quantity.min(max_quantity);
        notes.push(format!(
            "{} 한도 {}",
            position_limit_basis_label(&sizing.basis),
            money.format_ledger(limit_amount)
        ));
    }

    if let Some(limit_ratio_pct) = effective_stock_position_limit_ratio_pct(config, stock) {
        active_limit = true;
        let max_basis_amount =
            ((sizing.total_basis_amount as f64) * (limit_ratio_pct / 100.0)).floor() as u64;
        let remaining_amount = max_basis_amount.saturating_sub(sizing.holding_basis_amount);
        let max_quantity = remaining_amount / sizing.estimated_unit_amount.max(1);
        allowed_quantity = allowed_quantity.min(max_quantity);
        notes.push(format!(
            "{} 비중 {:.1}%",
            position_limit_basis_label(&sizing.basis),
            limit_ratio_pct
        ));
    }

    // Strategy-level total caps (job-level 금액 한도 / 총자산 비중 한도). These bound
    // the SUM of the strategy's positions, measured against what is already
    // committed, so the working set (incl. an expanded universe ticker) never
    // exceeds the budget set for this one strategy.
    if let Some(total_limit) = config
        .position_limit_amount
        .filter(|value| *value > 0)
        .map(|value| money.config_amount_to_ledger(value))
    {
        active_limit = true;
        let remaining_amount = total_limit.saturating_sub(strategy_committed_amount);
        let max_quantity = remaining_amount / sizing.estimated_unit_amount.max(1);
        allowed_quantity = allowed_quantity.min(max_quantity);
        notes.push(format!(
            "전략 금액 한도 {}",
            money.format_ledger(total_limit)
        ));
    }

    if let Some(total_ratio_pct) = config
        .position_limit_ratio_pct
        .map(|value| value.clamp(0.0, 100.0))
        .filter(|value| *value > 0.0)
    {
        active_limit = true;
        let max_total_amount =
            ((sizing.total_basis_amount as f64) * (total_ratio_pct / 100.0)).floor() as u64;
        let remaining_amount = max_total_amount.saturating_sub(strategy_committed_amount);
        let max_quantity = remaining_amount / sizing.estimated_unit_amount.max(1);
        allowed_quantity = allowed_quantity.min(max_quantity);
        notes.push(format!(
            "전략 {} 비중 {:.1}%",
            position_limit_basis_label(&sizing.basis),
            total_ratio_pct
        ));
    }

    if !active_limit {
        return BuyQuantityDecision {
            quantity: if holding_qty > 0 && !allow_position_add {
                None
            } else {
                Some(base_quantity)
            },
            note: None,
            blocked_reason: None,
        };
    }

    if allowed_quantity == 0 {
        let reason = if holding_qty > 0 {
            format!(
                "현재 보유로 {} 한도가 가득 차 추가 매수가 제한됩니다.",
                position_limit_basis_label(&sizing.basis)
            )
        } else {
            format!(
                "{} 한도 때문에 신규 진입 수량을 배정할 수 없습니다.",
                position_limit_basis_label(&sizing.basis)
            )
        };
        return BuyQuantityDecision {
            quantity: None,
            note: None,
            blocked_reason: Some(reason),
        };
    }

    let note = if allowed_quantity < base_quantity {
        Some(format!(
            "기본 {}주에서 한도 기준으로 {}주로 축소 ({})",
            base_quantity,
            allowed_quantity,
            notes.join(", ")
        ))
    } else if notes.is_empty() {
        None
    } else {
        Some(notes.join(", "))
    };

    BuyQuantityDecision {
        quantity: Some(allowed_quantity),
        note,
        blocked_reason: None,
    }
}

fn resolve_base_buy_quantity(config: &WatchBotJobConfig, sizing: &PositionSizingSnapshot) -> u64 {
    if config
        .buy_sizing_basis.as_deref().unwrap_or("fixed_quantity")
        .eq_ignore_ascii_case("available_cash_pct")
    {
        let pct = config.buy_sizing_value.unwrap_or_default().clamp(0.0, 100.0);
        if pct <= 0.0 || sizing.available_cash == 0 {
            return 0;
        }
        let budget = ((sizing.available_cash as f64) * (pct / 100.0)).floor() as u64;
        return budget / sizing.estimated_unit_amount.max(1);
    }

    if config
        .buy_sizing_basis.as_deref().unwrap_or("fixed_quantity")
        .eq_ignore_ascii_case("risk_per_trade_pct")
    {
        return resolve_risk_based_buy_quantity(config, sizing);
    }

    if config.buy_sizing_value.unwrap_or_default().is_finite() && config.buy_sizing_value.unwrap_or_default() >= 1.0 {
        config.buy_sizing_value.unwrap_or_default().round() as u64
    } else {
        config.quantity_per_trade.unwrap_or(1).max(1)
    }
}

/// Risk-based ("R per trade") sizing — the desk-standard method.
///
/// Risk a fixed fraction of total equity on each trade, sized so that being
/// stopped out at the protective stop loses exactly that fraction:
///
///   risk_budget   = equity * (risk_pct / 100)
///   risk_per_share = entry  * (stop_pct / 100)     (per-share loss at the stop)
///   qty           = floor(risk_budget / risk_per_share)
///
/// Returns 0 (→ caller blocks the entry with a clear reason) when the inputs
/// cannot produce a safe size, so a misconfigured job never silently falls back
/// to an unbounded fixed quantity. The downstream cash-affordability cap in the
/// execution loop still applies, so a tight stop cannot overspend the account.
fn resolve_risk_based_buy_quantity(
    config: &WatchBotJobConfig,
    sizing: &PositionSizingSnapshot,
) -> u64 {
    let stop_pct = config
        .risk_stop_loss_pct
        .filter(|value| value.is_finite() && *value > 0.0)
        .map(|value| value.clamp(0.01, 100.0))
        .unwrap_or(0.0);
    risk_based_quantity(
        config.buy_sizing_value.unwrap_or_default(),
        stop_pct,
        sizing.total_basis_amount,
        sizing.estimated_unit_amount.max(1),
    )
}

/// Pure core of risk-based sizing (see [`resolve_risk_based_buy_quantity`]).
/// Returns 0 on any unusable input so the caller blocks the entry rather than
/// guessing a size.
pub(super) fn risk_based_quantity(
    risk_pct: f64,
    stop_pct: f64,
    equity: u64,
    entry_unit_amount: u64,
) -> u64 {
    let risk_pct = if risk_pct.is_finite() {
        risk_pct.clamp(0.0, 100.0)
    } else {
        0.0
    };
    let stop_pct = if stop_pct.is_finite() {
        stop_pct.clamp(0.0, 100.0)
    } else {
        0.0
    };
    if risk_pct <= 0.0 || stop_pct <= 0.0 || equity == 0 {
        return 0;
    }
    let risk_budget = (equity as f64) * (risk_pct / 100.0);
    let risk_per_share = (entry_unit_amount.max(1) as f64) * (stop_pct / 100.0);
    if !(risk_per_share.is_finite() && risk_per_share >= 1.0) {
        return 0;
    }
    let qty = (risk_budget / risk_per_share).floor();
    if qty.is_finite() && qty >= 1.0 {
        qty as u64
    } else {
        0
    }
}

#[cfg(test)]
mod tests {
    use super::{risk_based_quantity, build_position_sizing_snapshot, WatchBotJobConfig, JobExecutionCostSettings, WatchBotMoney};

    #[test]
    fn swp4f1_unconfirmed_cash_never_enters_sizing() {
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"fixture", "name":"fixture", "strategy_name":"fixture"
        })).unwrap();
        let settings = JobExecutionCostSettings { commission_rate_pct: 0.0, tax_rate_pct: 0.0, slippage_rate_pct: 0.0 };
        let size = |wire| {
            serde_json::from_value::<super::super::gateway_types::GatewayBalanceSummaryInput>(wire)
                .unwrap().confirmed().map(|summary| build_position_sizing_snapshot(
                    &config, &settings, None, &summary, 10.0, WatchBotMoney::KRW))
        };
        assert!(size(serde_json::json!({"deposit":null,"total_eval":null,
            "purchase_amount":0,"eval_amount":0,"cash_state":"unavailable","valuation_status":"partial"})).is_none());
        let zero = size(serde_json::json!({"deposit":0,"total_eval":0,
            "purchase_amount":0,"eval_amount":0,"cash_state":"actual","valuation_status":"complete"})).unwrap();
        assert_eq!(zero.available_cash, 0);
        assert_eq!(zero.total_basis_amount, 0);
    }

    #[test]
    fn risk_sizing_matches_one_r_definition() {
        // 100,000,000 equity, risk 1% = 1,000,000 budget. Stop 5% of a
        // 50,000 unit = 2,500 per-share risk → 400 shares.
        assert_eq!(risk_based_quantity(1.0, 5.0, 100_000_000, 50_000), 400);
    }

    #[test]
    fn risk_sizing_scales_inversely_with_stop_distance() {
        // Tighter stop → larger size for the same risk budget.
        let wide = risk_based_quantity(1.0, 10.0, 100_000_000, 50_000);
        let tight = risk_based_quantity(1.0, 2.0, 100_000_000, 50_000);
        assert_eq!(wide, 200);
        assert_eq!(tight, 1000);
        assert!(tight > wide);
    }

    #[test]
    fn risk_sizing_returns_zero_on_missing_or_bad_inputs() {
        assert_eq!(risk_based_quantity(0.0, 5.0, 100_000_000, 50_000), 0); // no risk %
        assert_eq!(risk_based_quantity(1.0, 0.0, 100_000_000, 50_000), 0); // no stop
        assert_eq!(risk_based_quantity(1.0, 5.0, 0, 50_000), 0); // no equity
        assert_eq!(risk_based_quantity(f64::NAN, 5.0, 100_000_000, 50_000), 0);
        assert_eq!(
            risk_based_quantity(1.0, f64::INFINITY, 100_000_000, 50_000),
            0
        );
    }

    #[test]
    fn risk_sizing_floors_partial_shares() {
        // budget 500,000 / per-share risk 3,000 = 166.67 → 166.
        assert_eq!(risk_based_quantity(0.5, 6.0, 100_000_000, 50_000), 166);
    }
}

pub(super) fn effective_stock_position_limit_amount(
    _config: &WatchBotJobConfig,
    stock: Option<&WatchBotStock>,
) -> Option<u64> {
    // Per-symbol cap only. The job-level 금액 한도(config.position_limit_amount) is a
    // strategy-total cap applied separately in resolve_buy_quantity, not a per-symbol
    // fallback.
    stock
        .and_then(|item| item.position_limit_amount)
        .filter(|value| *value > 0)
}

pub(super) fn effective_stock_position_limit_ratio_pct(
    config: &WatchBotJobConfig,
    stock: Option<&WatchBotStock>,
) -> Option<f64> {
    if config.stocks.len() <= 1 {
        return None;
    }
    // Per-symbol cap only (job-level 총자산 비중 한도 is handled as a strategy-total cap).
    stock
        .and_then(|item| item.position_limit_ratio_pct)
        .map(|value| value.clamp(0.0, 100.0))
        .filter(|value| *value > 0.0)
}

pub(super) fn configured_stock_limit_amount_count(config: &WatchBotJobConfig) -> usize {
    let configured = config
        .stocks
        .iter()
        .filter(|stock| stock.position_limit_amount.unwrap_or_default() > 0)
        .count();
    if configured > 0 {
        configured
    } else if config.position_limit_amount.unwrap_or_default() > 0 {
        config.stocks.len()
    } else {
        0
    }
}

pub(super) fn configured_stock_limit_ratio_count(config: &WatchBotJobConfig) -> usize {
    if config.stocks.len() <= 1 {
        return 0;
    }
    let configured = config
        .stocks
        .iter()
        .filter(|stock| stock.position_limit_ratio_pct.unwrap_or_default() > 0.0)
        .count();
    if configured > 0 {
        configured
    } else if config.position_limit_ratio_pct.unwrap_or_default() > 0.0 {
        config.stocks.len()
    } else {
        0
    }
}

pub(super) fn build_position_sizing_snapshot(
    config: &WatchBotJobConfig,
    settings: &JobExecutionCostSettings,
    holding: Option<&GatewayHolding>,
    balance_summary: &GatewayBalanceSummary,
    fallback_price: f64,
    money: WatchBotMoney,
) -> PositionSizingSnapshot {
    let basis = normalize_position_limit_basis(&config.position_limit_basis);
    let holding_qty = holding.map(|item| item.quantity).unwrap_or_default();
    let holding_purchase_amount = holding
        .map(|item| item.avg_price.saturating_mul(item.quantity))
        .unwrap_or_default();
    let holding_eval_amount = holding.map(|item| item.eval_amount).unwrap_or_default();
    let market_unit_price = holding
        .and_then(|item| {
            if item.current_price > 0 {
                Some(item.current_price)
            } else {
                None
            }
        })
        .unwrap_or_else(|| {
            if fallback_price > 0.0 {
                money.to_ledger(fallback_price)
            } else if holding_purchase_amount > 0 && holding_qty > 0 {
                (holding_purchase_amount / holding_qty).max(1)
            } else {
                1
            }
        });
    let estimated_unit_amount = effective_buy_unit_amount(market_unit_price.max(1), settings);

    let (holding_basis_amount, total_basis_amount) = if basis == "purchase" {
        (
            holding_purchase_amount,
            balance_summary
                .purchase_amount
                .saturating_add(balance_summary.deposit),
        )
    } else {
        (
            holding_eval_amount,
            if balance_summary.total_eval > 0 {
                balance_summary.total_eval
            } else {
                balance_summary
                    .eval_amount
                    .saturating_add(balance_summary.deposit)
            },
        )
    };

    let holding_ratio_pct = if holding_basis_amount > 0 && total_basis_amount > 0 {
        Some((holding_basis_amount as f64 / total_basis_amount as f64) * 100.0)
    } else {
        None
    };

    PositionSizingSnapshot {
        basis,
        holding_eval_amount,
        holding_purchase_amount,
        holding_basis_amount,
        total_basis_amount,
        available_cash: balance_summary.deposit,
        holding_ratio_pct,
        estimated_unit_amount: estimated_unit_amount.max(1),
    }
}

pub(super) fn build_virtual_position_sizing_snapshot(
    config: &WatchBotJobConfig,
    row: &WatchBotStockRuntime,
    settings: &JobExecutionCostSettings,
    cash_balance: u64,
    total_purchase_base: u64,
    total_eval_base: u64,
    market_price: f64,
    money: WatchBotMoney,
) -> PositionSizingSnapshot {
    let basis = normalize_position_limit_basis(&config.position_limit_basis);
    let holding_purchase_amount = row.strategy_cost_amount.unwrap_or_default();
    let holding_eval_amount = row.strategy_market_value.unwrap_or_default();
    let estimated_unit_amount =
        effective_buy_unit_amount(money.to_ledger(market_price).max(1), settings);
    let (holding_basis_amount, total_basis_amount) = if basis == "purchase" {
        (
            holding_purchase_amount,
            total_purchase_base.max(cash_balance.saturating_add(holding_purchase_amount)),
        )
    } else {
        (
            holding_eval_amount,
            total_eval_base.max(cash_balance.saturating_add(holding_eval_amount)),
        )
    };
    let holding_ratio_pct = if holding_basis_amount > 0 && total_basis_amount > 0 {
        Some((holding_basis_amount as f64 / total_basis_amount as f64) * 100.0)
    } else {
        None
    };
    PositionSizingSnapshot {
        basis,
        holding_eval_amount,
        holding_purchase_amount,
        holding_basis_amount,
        total_basis_amount,
        available_cash: cash_balance,
        holding_ratio_pct,
        estimated_unit_amount,
    }
}

pub(super) fn normalize_position_limit_basis(value: &str) -> String {
    if value.eq_ignore_ascii_case("purchase") {
        "purchase".to_string()
    } else {
        "evaluation".to_string()
    }
}

pub(super) fn position_limit_basis_label(value: &str) -> &'static str {
    if value.eq_ignore_ascii_case("purchase") {
        "매입금액"
    } else {
        "평가금액"
    }
}

pub(super) fn resolve_runtime_price(quote: Option<&GatewayBatchPrice>, candle_close: f64) -> f64 {
    quote
        .map(|item| item.price)
        .filter(|value| value.is_finite() && *value > 0.0)
        .unwrap_or(candle_close)
}

pub(super) fn effective_buy_unit_amount(
    market_price: u64,
    settings: &JobExecutionCostSettings,
) -> u64 {
    if market_price == 0 {
        return 0;
    }
    let slippage_rate = (settings.slippage_rate_pct.max(0.0) / 100.0).clamp(0.0, 1.0);
    let fee_rate = (settings.commission_rate_pct.max(0.0) / 100.0).clamp(0.0, 1.0);
    let gross = market_price as f64 * (1.0 + slippage_rate);
    let fee = gross * fee_rate;
    (gross + fee).round().max(1.0) as u64
}

pub(super) fn affordable_quantity_for_cash(
    cash_balance: u64,
    market_price: u64,
    settings: &JobExecutionCostSettings,
) -> u64 {
    let unit_amount = effective_buy_unit_amount(market_price, settings);
    if unit_amount == 0 {
        return 0;
    }
    cash_balance / unit_amount
}

pub(super) fn apply_cash_delta(current_cash: u64, delta: i64) -> u64 {
    if delta >= 0 {
        current_cash.saturating_add(delta as u64)
    } else {
        current_cash.saturating_sub(delta.unsigned_abs())
    }
}
