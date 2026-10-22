use crate::kis_rest::Side;
use serde_json::Value;
use std::collections::BTreeMap;

#[derive(Debug, Clone)]
pub(super) struct PositionSizingSnapshot {
    pub(super) basis: String,
    pub(super) holding_eval_amount: u64,
    pub(super) holding_purchase_amount: u64,
    pub(super) holding_basis_amount: u64,
    pub(super) total_basis_amount: u64,
    pub(super) available_cash: u64,
    pub(super) holding_ratio_pct: Option<f64>,
    pub(super) estimated_unit_amount: u64,
}

/// One order's charges (`cost_schedule`). `None` = unknown (never 0): new
/// buys are held, sells continue and record the unknown component as `None`.
#[derive(Debug, Clone, Default)]
pub(super) struct JobExecutionCostSettings {
    pub(super) commission: Option<Vec<super::cost_schedule::ChargeFields>>,
    /// Sell-side charges (KR transaction/rural tax, US SEC fee).
    pub(super) sell_charges: Option<Vec<super::cost_schedule::ChargeFields>>,
    /// Only the KR ETF/ETN fund income tax is unknown (gateway `partial`).
    pub(super) sell_fund_tax_unknown: bool,
    pub(super) slippage_rate_pct: f64,
    /// Ledger units per displayed currency unit.
    pub(super) scale: u64,
}

impl JobExecutionCostSettings {
    /// User-entered flat percents in KRW (tests and fixtures).
    #[cfg(test)]
    pub(super) fn flat(commission_pct: Option<f64>, tax_pct: Option<f64>, slippage_rate_pct: f64) -> Self {
        use super::cost_schedule::user_pct_charge;
        Self {
            commission: commission_pct.map(|pct| vec![user_pct_charge(pct, false, false)]),
            sell_charges: tax_pct.map(|pct| vec![user_pct_charge(pct, false, true)]),
            sell_fund_tax_unknown: false,
            slippage_rate_pct,
            scale: 1,
        }
    }

    /// A new buy needs its commission and a sell schedule that is known except,
    /// at most, the fund income tax.
    pub(super) fn buy_allowed(&self) -> bool {
        self.commission.is_some() && (self.sell_charges.is_some() || self.sell_fund_tax_unknown)
    }

    pub(super) fn fee_amount(&self, gross: u64, quantity: u64) -> Option<u64> {
        super::cost_schedule::charges_ledger_amount(self.commission.as_deref()?, gross, quantity, self.scale)
    }

    pub(super) fn sell_tax_amount(&self, gross: u64, quantity: u64) -> Option<u64> {
        super::cost_schedule::charges_ledger_amount(self.sell_charges.as_deref()?, gross, quantity, self.scale)
    }

    /// Commission percent for estimates only; an unknown commission never
    /// reaches an order (the buy is held first).
    pub(super) fn commission_pct_estimate(&self) -> f64 {
        self.commission.as_deref().map(super::cost_schedule::charges_rate_pct).unwrap_or_default()
    }
}

/// Fill note suffix when a sell cost component could not be resolved.
pub(super) fn cost_unknown_note(note: Option<String>, fee: Option<u64>, tax: Option<u64>) -> Option<String> {
    if fee.is_some() && tax.is_some() {
        return note;
    }
    Some(match note.filter(|text| !text.trim().is_empty()) {
        Some(text) if text.ends_with("비용 미확인") => text,
        Some(text) => format!("{text} · 비용 미확인"),
        None => "비용 미확인".to_string(),
    })
}

#[derive(Debug, Clone)]
pub(super) struct JobExecutionSettings {
    pub(super) paper_starting_cash: u64,
    pub(super) costs: super::cost_schedule::JobCostPolicy,
}

#[derive(Debug, Clone)]
pub(super) enum OrderDecision {
    None,
    Ready {
        side: Side,
        quantity: u64,
        signal_label: &'static str,
        note: Option<String>,
    },
    Blocked {
        signal_label: &'static str,
        message: String,
    },
}

#[derive(Debug, Clone)]
pub(super) struct PendingOrderCandidate {
    pub(super) row_index: usize,
    pub(super) stock_code: String,
    /// Display-currency price (KRW or USD). Conversion to the integer ledger is
    /// explicit at sizing/fill boundaries.
    pub(super) market_price: f64,
    pub(super) signal_key: String,
    pub(super) side: Side,
    pub(super) quantity: u64,
    pub(super) signal_label: &'static str,
    pub(super) note: Option<String>,
    pub(super) holding_ratio_pct: Option<f64>,
    pub(super) graph_state_updates: BTreeMap<String, Value>,
    /// B6: true when `market_price` came from a live quote, false when it fell
    /// back to a (possibly stale) candle close because the live quote was
    /// missing. Used to gate limit live orders off a stale reference price.
    pub(super) price_is_live: bool,
}
