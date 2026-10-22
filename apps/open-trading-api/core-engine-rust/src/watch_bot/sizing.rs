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
        let settings = JobExecutionCostSettings { commission_rate_pct: Some(0.0), tax_rate_pct: Some(0.0), slippage_rate_pct: 0.0 };
        let size = |wire| {
            serde_json::from_value::<super::super::gateway_types::GatewayBalanceSummaryInput>(wire)
                .unwrap().confirmed().and_then(|summary| build_position_sizing_snapshot(
                    &config, &settings, None, &summary, false, 10.0, WatchBotMoney::KRW))
        };
        assert!(size(serde_json::json!({"deposit":null,"total_eval":null,
            "purchase_amount":0,"eval_amount":0,"cash_state":"unavailable","valuation_status":"partial"})).is_none());
        let zero = size(serde_json::json!({"deposit":0,"total_eval":0,
            "purchase_amount":0,"eval_amount":0,"settlement_deposit":0,"cash_state":"actual","valuation_status":"complete"})).unwrap();
        assert_eq!(zero.available_cash, 0);
        assert_eq!(zero.total_basis_amount, 0);
    }

    #[test]
    fn swp4f4_settlement_cash_prevents_understated_purchase_weight() {
        use super::*;
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f4", "name":"fixture", "strategy_name":"fixture",
            "position_limit_basis":"purchase", "position_limit_ratio_pct":80.0,
            "quantity_per_trade":1
        })).unwrap();
        let settings = JobExecutionCostSettings { commission_rate_pct:Some(0.0), tax_rate_pct:Some(0.0), slippage_rate_pct:0.0 };
        // Unsettled BUY, settled control, unsettled SELL, explicit zero D+2.
        for (purchase, d0, d2, expected_total, expected_quantity) in [
            (100, 125, 25, 125, None),
            (50, 75, 75, 125, Some(1)),
            (100, 25, 125, 225, Some(1)),
            (100, 125, 0, 100, None),
        ] {
            let holding = GatewayHolding { stock_code:"005930".into(), stock_name:String::new(),
                quantity:purchase / 10, available_quantity:None, avg_price:Some(10), current_price:Some(10), eval_amount:Some(purchase) };
            let summary = GatewayBalanceSummary { deposit:d0, settlement_deposit:Some(d2),
                total_eval:Some(expected_total), purchase_amount:purchase, eval_amount:purchase };
            let sizing = build_position_sizing_snapshot(&config, &settings, Some(&holding), &summary, true, 10.0, WatchBotMoney::KRW).unwrap();
            assert_eq!(sizing.total_basis_amount, expected_total);
            assert_eq!(sizing.holding_ratio_pct, Some(purchase as f64 / expected_total as f64 * 100.0));
            assert_eq!(resolve_buy_quantity(&config, None, &sizing, holding.quantity, true, purchase, WatchBotMoney::KRW).quantity,
                expected_quantity);
        }
    }

    #[test]
    fn swp4f4_unknown_settlement_blocks_only_buys() {
        use super::*;
        use super::super::{gateway_types::GatewayBalanceSummaryInput, decision::desired_order_for_signal,
            OrderDecision, Side};
        use crate::{strategy::Action, graph_runtime::interpreter::GraphOrderSize};
        let mut config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f4", "name":"fixture", "strategy_name":"fixture",
            "position_limit_basis":"purchase", "auto_sell":true
        })).unwrap();
        let settings = JobExecutionCostSettings { commission_rate_pct:Some(0.0), tax_rate_pct:Some(0.0), slippage_rate_pct:0.0 };
        let wire = serde_json::json!({"deposit":125,"total_eval":125,"purchase_amount":100,"eval_amount":100});
        for provider in ["kis", "kiwoom", "toss"] {
            let summary = serde_json::from_value::<GatewayBalanceSummaryInput>(wire.clone()).unwrap()
                .confirmed_domestic(provider).unwrap();
            let sizing = build_position_sizing_snapshot(&config, &settings, None, &summary, false, 10.0, WatchBotMoney::KRW);
            assert!(sizing.is_none(), "{provider}: D0/unknown is not D+2");
            assert!(matches!(desired_order_for_signal(&config,None,&Action::Buy,10,0,sizing.as_ref(),GraphOrderSize::Full,None,true,100,WatchBotMoney::KRW),
                OrderDecision::Blocked { signal_label:"BUY", .. }));
            assert!(matches!(desired_order_for_signal(&config,None,&Action::Sell,10,0,sizing.as_ref(),GraphOrderSize::Full,None,true,100,WatchBotMoney::KRW),
                OrderDecision::Ready { side:Side::Sell, .. }));
        }
        let ls = serde_json::from_value::<GatewayBalanceSummaryInput>(wire).unwrap().confirmed_domestic("ls").unwrap();
        assert_eq!(ls.settlement_deposit, Some(125));
        let missing: GatewayBalanceSummaryInput = serde_json::from_value(serde_json::json!({
            "deposit":null,"total_eval":null,"purchase_amount":100,"eval_amount":100
        })).unwrap();
        assert!(missing.confirmed_domestic("ls").is_none());
        // Overseas buying power is not proof of cash on the holdings basis.
        let overseas = GatewayBalanceSummary { deposit:12500,total_eval:None,purchase_amount:10000,eval_amount:10000,settlement_deposit:None };
        assert!(build_position_sizing_snapshot(&config,&settings,None,&overseas,true,10.0,WatchBotMoney::USD).is_none());
        // Evaluation basis retains its separately supplied total valuation.
        config.position_limit_basis = "evaluation".into();
        config.execution_provider = "ls".into();
        assert_eq!(build_position_sizing_snapshot(&config,&settings,None,&ls,true,10.0,WatchBotMoney::KRW).unwrap().total_basis_amount,125);
    }

    #[test]
    fn swp4f6_cash_cap_and_yaml_use_settlement() {
        use super::*;
        use super::super::{gateway_types::GatewayBalanceSummaryInput, effective_policy,
            decision::runtime_from_strategy};
        let costs = JobExecutionCostSettings { commission_rate_pct:Some(0.0), tax_rate_pct:Some(0.0), slippage_rate_pct:0.0 };
        let mut config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f6", "name":"fixture", "strategy_name":"fixture", "dry_run":false,
            "position_limit_basis":"evaluation", "buy_sizing_basis":"available_cash_pct", "buy_sizing_value":100.0
        })).unwrap();
        // Unsettled purchase, unsettled sale, settled control, missing and zero D2.
        for provider in ["kis", "kiwoom"] {
            config.execution_provider = provider.into();
            for (d0, d2) in [(125,Some(25)), (25,Some(125)), (25,Some(25)), (125,None), (125,Some(0))] {
                let summary = serde_json::from_value::<GatewayBalanceSummaryInput>(serde_json::json!({
                    "deposit":d0,"settlement_deposit":d2,"total_eval":225,"purchase_amount":100,"eval_amount":100
                })).unwrap().confirmed_domestic(provider).unwrap();
                let sizing = build_position_sizing_snapshot(&config,&costs,None,&summary,true,1.0,WatchBotMoney::KRW);
                assert_eq!(sizing.as_ref().map(|s| s.available_cash), d2, "{provider}: D0={d0}");
                // This is also the live candidate-distribution cash source.
                assert_eq!(available_buy_cash(&config,&summary,WatchBotMoney::KRW),d2);
                let Some(sizing) = sizing else { continue; };
                assert_eq!(resolve_base_buy_quantity(&config,&sizing), d2.unwrap());
                assert_eq!(affordable_quantity_for_cash(sizing.available_cash,1,&costs), d2.unwrap());
                let mut yaml_config = config.clone();
                yaml_config.buy_sizing_basis = None;
                yaml_config.buy_sizing_value = None;
                yaml_config.quantity_per_trade = None;
                // Cash percentage and fixed quantity both obey the same cash ceiling.
                for rule in ["{basis: cash_pct, value: 100}", "{basis: fixed_qty, value: 200}"] {
                    let doc = crate::parser::parse_yaml_str(&format!(
                        "metadata: {{name: f6}}\nstrategy:\n  id: f6\n  position_sizing: {rule}\n"
                    )).unwrap();
                    let runtime = runtime_from_strategy(&doc,&yaml_config).unwrap();
                    assert_eq!(effective_policy::order_config(&yaml_config,&runtime,&sizing,WatchBotMoney::KRW)
                        .quantity_per_trade, d2);
                }
            }
        }
        // LS D+2 and Toss buying power retain their established cash axis.
        for provider in ["ls", "toss"] {
            config.execution_provider = provider.into();
            let summary = serde_json::from_value::<GatewayBalanceSummaryInput>(serde_json::json!({
                "deposit":25,"total_eval":125,"purchase_amount":100,"eval_amount":100
            })).unwrap().confirmed_domestic(provider).unwrap();
            assert_eq!(build_position_sizing_snapshot(&config,&costs,None,&summary,true,1.0,WatchBotMoney::KRW)
                .unwrap().available_cash,25);
        }
    }

    #[test]
    fn swp4f5_wire_settlement_controls_unsettled_buy() {
        use super::*;
        use super::super::{gateway_types::GatewayBalanceSummaryInput, decision::desired_order_for_signal,
            OrderDecision, Side};
        use crate::{strategy::Action, graph_runtime::interpreter::GraphOrderSize};
        let mut config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f5", "name":"fixture", "strategy_name":"fixture",
            "position_limit_basis":"purchase", "quantity_per_trade":1
        })).unwrap();
        let settings = JobExecutionCostSettings { commission_rate_pct:Some(0.0), tax_rate_pct:Some(0.0), slippage_rate_pct:0.0 };
        let holding = GatewayHolding { stock_code:"005930".into(), stock_name:String::new(),
            quantity:10, available_quantity:None, avg_price:Some(10), current_price:Some(10), eval_amount:Some(100) };
        let old = serde_json::json!({"deposit":125,"total_eval":125,"purchase_amount":100,"eval_amount":100});
        // Same unsettled purchase: old/unknown gateway blocks; new D2 permits
        // one share at 90%, but blocks at 80% (the holding already uses 80%).
        for (cash, cap, expected_buy) in [(None,90.0,false),(Some(25),90.0,true),(Some(25),80.0,false)] {
            let mut wire = old.clone();
            if let Some(cash) = cash { wire["settlement_deposit"] = serde_json::json!(cash); }
            let summary = serde_json::from_value::<GatewayBalanceSummaryInput>(wire.clone()).unwrap()
                .confirmed_domestic("kis").unwrap();
            assert_eq!(summary.settlement_deposit, cash);
            // The numeric DTO must also consume the field, not serde(skip) it.
            assert_eq!(serde_json::from_value::<GatewayBalanceSummary>(wire).unwrap().settlement_deposit, cash);
            config.position_limit_ratio_pct = Some(cap);
            let sizing = build_position_sizing_snapshot(&config,&settings,Some(&holding),&summary,true,10.0,WatchBotMoney::KRW);
            assert_eq!(sizing.as_ref().map(|s| s.total_basis_amount), cash.map(|c| 100 + c));
            let decision = desired_order_for_signal(&config,None,&Action::Buy,10,0,sizing.as_ref(),GraphOrderSize::Full,None,true,100,WatchBotMoney::KRW);
            if expected_buy {
                assert!(matches!(decision, OrderDecision::Ready { side:Side::Buy, quantity:1, .. }));
            } else {
                assert!(matches!(decision, OrderDecision::Blocked { signal_label:"BUY", .. }));
            }
        }
        // Old LS fallback, explicit new LS zero/value, and null semantics.
        for (provider, field, expected) in [("ls",None,Some(125)),("ls",Some(serde_json::json!(0)),Some(0)),
            ("ls",Some(serde_json::json!(25)),Some(25)),("ls",Some(serde_json::Value::Null),None),
            ("kis",Some(serde_json::Value::Null),None)] {
            let mut wire = old.clone();
            if let Some(field) = field { wire["settlement_deposit"] = field; }
            let input = serde_json::from_value::<GatewayBalanceSummaryInput>(wire).unwrap();
            assert_eq!(input.confirmed_domestic(provider).unwrap().settlement_deposit, expected);
        }
    }

    #[test]
    fn swp4f5_zero_valuation_uses_only_confirmed_cash_without_holdings() {
        use super::*;
        use super::super::{analytics::{actual_account_total_equity, build_gateway_account_snapshot},
            decision::desired_order_for_signal, OrderDecision, Side};
        use crate::{strategy::Action, graph_runtime::interpreter::GraphOrderSize};
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f5", "name":"fixture", "strategy_name":"fixture",
            "position_limit_basis":"evaluation", "auto_sell":true, "quantity_per_trade":1
        })).unwrap();
        let settings = JobExecutionCostSettings { commission_rate_pct:Some(0.0), tax_rate_pct:Some(0.0), slippage_rate_pct:0.0 };
        for (held, total_eval, cash, expected) in [
            (true,0,Some(25),None), (false,0,Some(25),Some(25)),
            (false,0,None,None), (false,0,Some(0),Some(0)), (true,125,Some(25),Some(125)),
        ] {
            let summary = GatewayBalanceSummary { deposit:125, total_eval:Some(total_eval),
                purchase_amount:if held {100} else {0}, eval_amount:0, settlement_deposit:cash };
            // A zero-priced holding still counts. None for this symbol must
            // also respect other account holdings via the account-wide flag.
            let holding = GatewayHolding { stock_code:"005930".into(), stock_name:String::new(),
                quantity:if held {10} else {0}, available_quantity:None, avg_price:Some(10), current_price:Some(0), eval_amount:Some(0) };
            let sizing = build_position_sizing_snapshot(&config,&settings,Some(&holding),&summary,held,10.0,WatchBotMoney::KRW);
            assert_eq!(sizing.as_ref().map(|s| s.total_basis_amount), expected);
            assert_eq!(build_position_sizing_snapshot(&config,&settings,None,&summary,held,10.0,WatchBotMoney::KRW)
                .map(|s| s.total_basis_amount), expected);
            assert_eq!(actual_account_total_equity(&summary,held), expected);
            assert_eq!(build_gateway_account_snapshot(&config,&summary,held).total_equity, expected);
            if expected.is_none() {
                assert!(matches!(desired_order_for_signal(&config,None,&Action::Buy,holding.quantity,0,sizing.as_ref(),GraphOrderSize::Full,None,true,100,WatchBotMoney::KRW),
                    OrderDecision::Blocked { signal_label:"BUY", .. }));
            }
            if held {
                assert!(matches!(desired_order_for_signal(&config,None,&Action::Sell,holding.quantity,0,sizing.as_ref(),GraphOrderSize::Full,None,true,100,WatchBotMoney::KRW),
                    OrderDecision::Ready { side:Side::Sell, quantity:10, .. }));
            }
        }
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

/// Domestic KIS/Kiwoom deposit is D0. All buy cash consumers share D+2;
/// LS deposit already is D+2, Toss and overseas retain their buying-power axis.
pub(super) fn available_buy_cash(
    config: &WatchBotJobConfig,
    summary: &GatewayBalanceSummary,
    money: WatchBotMoney,
) -> Option<u64> {
    if !money.is_us()
        && matches!(super::api::normalize_execution_provider(&config.execution_provider).as_str(), "kis" | "kiwoom")
    {
        summary.settlement_deposit
    } else {
        Some(summary.deposit)
    }
}

pub(super) fn build_position_sizing_snapshot(
    config: &WatchBotJobConfig,
    settings: &JobExecutionCostSettings,
    holding: Option<&GatewayHolding>,
    balance_summary: &GatewayBalanceSummary,
    account_has_holdings: bool,
    fallback_price: f64,
    money: WatchBotMoney,
) -> Option<PositionSizingSnapshot> {
    let basis = normalize_position_limit_basis(&config.position_limit_basis);
    let holding_qty = holding.map(|item| item.quantity).unwrap_or_default();
    // SW-INT2-F2: an unknown holding amount leaves the weight unknown. The
    // snapshot is None, which blocks only new buys; sells use quantities.
    let holding_purchase_amount = match holding {
        Some(item) => item.avg_price?.saturating_mul(item.quantity),
        None => 0,
    };
    let holding_eval_amount = match holding {
        Some(item) => item.eval_amount?,
        None => 0,
    };
    let market_unit_price = holding
        .and_then(|item| item.current_price.filter(|price| *price > 0))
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
                .checked_add(balance_summary.settlement_deposit?)?,
        )
    } else {
        (
            holding_eval_amount,
            super::analytics::actual_account_total_equity(balance_summary, account_has_holdings)?,
        )
    };

    let holding_ratio_pct = if holding_basis_amount > 0 && total_basis_amount > 0 {
        Some((holding_basis_amount as f64 / total_basis_amount as f64) * 100.0)
    } else {
        None
    };

    Some(PositionSizingSnapshot {
        basis,
        holding_eval_amount,
        holding_purchase_amount,
        holding_basis_amount,
        total_basis_amount,
        available_cash: available_buy_cash(config, balance_summary, money)?,
        holding_ratio_pct,
        estimated_unit_amount: estimated_unit_amount.max(1),
    })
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
    // An unknown commission never reaches an order: the BUY is held as
    // `cost_unconfirmed` before submission. This is only the estimate.
    let fee_rate = (settings.commission_rate_pct.unwrap_or_default().max(0.0) / 100.0).clamp(0.0, 1.0);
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
