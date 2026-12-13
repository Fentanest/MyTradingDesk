//! Opt-in "why did the watch bot decide this" record for the last evaluated bar.
//!
//! Only the final order pass of a live watch-bot evaluation carries a collector;
//! backtest / replay / state-warm-up passes pass `None`, so their hot path pays
//! nothing. The collector only *observes*: it never changes a decision and never
//! recomputes an indicator (values are read from the evaluation's own cache).

use serde::{Deserialize, Serialize};

pub const STATUS_MET: &str = "met";
pub const STATUS_UNMET: &str = "unmet";
pub const STATUS_UNREACHED: &str = "unreached";
pub const STATUS_ERROR: &str = "error";

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct ExplainConditionItem {
    pub node_id: String,
    pub title: String,
    /// Exactly one of `met` / `unmet` / `unreached` / `error`.
    pub status: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub operator: Option<String>,
    #[serde(default)]
    pub left_label: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub left_value: Option<f64>,
    #[serde(default)]
    pub right_label: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub right_value: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct ExplainIndicatorValue {
    pub node_id: String,
    pub title: String,
    pub indicator_id: String,
    pub series_target: String,
    pub series_timeframe: String,
    /// Value at the evaluated bar; `None` when it is missing or not finite.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub value: Option<f64>,
}

#[derive(Debug, Clone, PartialEq, Default, Serialize, Deserialize)]
pub struct SignalExplain {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub evaluated_bar_ts: Option<i64>,
    /// `buy` / `sell` / `hold`.
    pub signal_action: String,
    pub signal_reason: String,
    #[serde(default)]
    pub conditions: Vec<ExplainConditionItem>,
    #[serde(default)]
    pub indicators: Vec<ExplainIndicatorValue>,
}

/// Operand facts one condition evaluation leaves behind (filled only when a trace is passed).
#[derive(Debug, Clone, Default)]
pub(crate) struct ConditionTrace {
    pub operator: Option<String>,
    pub left_label: String,
    pub left_value: Option<f64>,
    pub right_label: String,
    pub right_value: Option<f64>,
    /// Set when the condition could not be judged (missing / NaN input, short history).
    pub error: Option<String>,
}

#[derive(Debug, Default)]
pub(crate) struct ExplainCollector {
    /// Index of the bar the primary series is judged at (the closed bar, normally the
    /// last one); `None` = the last candle.
    pub primary_index: Option<usize>,
    pub conditions: Vec<ExplainConditionItem>,
    pub indicators: Vec<ExplainIndicatorValue>,
}

pub(crate) fn finite(value: f64) -> Option<f64> {
    value.is_finite().then_some(value)
}

impl ExplainCollector {
    pub(crate) fn record(&mut self, item: ExplainConditionItem) {
        match self.conditions.iter_mut().find(|c| c.node_id == item.node_id) {
            Some(existing) => *existing = item,
            None => self.conditions.push(item),
        }
    }

    pub(crate) fn has(&self, node_id: &str) -> bool {
        self.conditions.iter().any(|c| c.node_id == node_id)
    }

    pub(crate) fn record_trace(
        &mut self,
        node_id: &str,
        title: &str,
        outcome: Result<Option<bool>, String>,
        trace: ConditionTrace,
    ) {
        // Three-valued result: an unknown condition (`None`) is an `error` with its reason,
        // never `unmet` - nothing was decided, and the engine does not act on it either.
        let (status, error) = match outcome {
            Err(error) => (STATUS_ERROR, Some(error)),
            Ok(None) => (
                STATUS_ERROR,
                Some(trace.error.clone().unwrap_or_else(|| {
                    "미정: 지표·피연산자 값이 없습니다(자료 부족 또는 계산 불가)".to_string()
                })),
            ),
            Ok(Some(_)) if trace.error.is_some() => (STATUS_ERROR, trace.error.clone()),
            Ok(Some(true)) => (STATUS_MET, None),
            Ok(Some(false)) => (STATUS_UNMET, None),
        };
        self.record(ExplainConditionItem {
            node_id: node_id.to_string(),
            title: title.to_string(),
            status: status.to_string(),
            operator: trace.operator,
            left_label: trace.left_label,
            left_value: trace.left_value,
            right_label: trace.right_label,
            right_value: trace.right_value,
            error,
        });
    }

    pub(crate) fn record_unreached(&mut self, node_id: &str, title: &str) {
        self.record(ExplainConditionItem {
            node_id: node_id.to_string(),
            title: title.to_string(),
            status: STATUS_UNREACHED.to_string(),
            operator: None,
            left_label: String::new(),
            left_value: None,
            right_label: String::new(),
            right_value: None,
            error: None,
        });
    }
}
