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

/// Per-order rates in percent. `None` = unknown (never 0): new buys are held,
/// sells continue and record the unknown component as `None`.
#[derive(Debug, Clone, Copy)]
pub(super) struct JobExecutionCostSettings {
    pub(super) commission_rate_pct: Option<f64>,
    /// Sell-side charges (KR transaction/rural tax, US SEC fee).
    pub(super) tax_rate_pct: Option<f64>,
    pub(super) slippage_rate_pct: f64,
}

impl JobExecutionCostSettings {
    pub(super) fn is_known(&self) -> bool {
        self.commission_rate_pct.is_some() && self.tax_rate_pct.is_some()
    }

    pub(super) fn fee_amount(&self, gross: u64) -> Option<u64> {
        rate_amount(gross, self.commission_rate_pct)
    }

    pub(super) fn sell_tax_amount(&self, gross: u64) -> Option<u64> {
        rate_amount(gross, self.tax_rate_pct)
    }
}

fn rate_amount(gross: u64, rate_pct: Option<f64>) -> Option<u64> {
    rate_pct.map(|pct| ((gross as f64) * (pct.max(0.0) / 100.0).clamp(0.0, 1.0)).floor() as u64)
}

/// Fill note suffix when a sell cost component could not be resolved.
pub(super) fn cost_unknown_note(note: Option<String>, fee: Option<u64>, tax: Option<u64>) -> Option<String> {
    if fee.is_some() && tax.is_some() {
        return note;
    }
    Some(match note.filter(|text| !text.trim().is_empty()) {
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
