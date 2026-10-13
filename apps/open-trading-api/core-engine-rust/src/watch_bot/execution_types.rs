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

#[derive(Debug, Clone, Copy)]
pub(super) struct JobExecutionCostSettings {
    pub(super) commission_rate_pct: f64,
    pub(super) tax_rate_pct: f64,
    pub(super) slippage_rate_pct: f64,
}

#[derive(Debug, Clone, Copy)]
pub(super) struct JobExecutionSettings {
    pub(super) paper_starting_cash: u64,
    pub(super) costs: JobExecutionCostSettings,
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
