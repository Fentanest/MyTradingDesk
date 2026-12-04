//! Periodic-bar finality policy.
//!
//! The table is ordered specific-to-general and describes when a period must be
//! re-received from the provider before it is treated as settled. Rows without a
//! delay keep the pre-existing rule (the caller supplies its own period close).
use super::Key;

// T + one calendar day, 06:00 KST = T's UTC date label + 21 hours.
// KIS rollback observed 2026-11-13 between 05:19:34 and 05:38:03 KST.
pub(super) const KR_STOCK_FINALITY_OFFSET: i64 = 21 * 3600;

pub(super) struct FinalityPolicy {
    market: &'static str,
    index: Option<bool>,
    periods: &'static [&'static str],
    /// `Some` when the period is re-confirmed this long after its UTC date
    /// label; `None` for the existing rule with no separate delay.
    reconfirm_after: Option<i64>,
}

// Two policy entries: a KR stock period, and every remaining market/index/minute
// coordinate (US D/W/M/Y and all minute periods) under the existing rule.
const POLICIES: &[FinalityPolicy] = &[
    FinalityPolicy {
        market: "kr",
        index: Some(false),
        periods: &["D", "W", "M", "Y"],
        reconfirm_after: Some(KR_STOCK_FINALITY_OFFSET),
    },
    FinalityPolicy {
        market: "*",
        index: None,
        periods: &["*"],
        reconfirm_after: None,
    },
];

impl FinalityPolicy {
    fn matches(&self, key: &Key) -> bool {
        (self.market == "*" || self.market == key.market)
            && self.index.is_none_or(|index| index == key.index())
            && (self.periods.contains(&"*") || self.periods.contains(&key.timeframe.as_str()))
    }
}

/// The first table row matching `key`. The final row matches every coordinate.
pub(super) fn policy(key: &Key) -> &'static FinalityPolicy {
    POLICIES
        .iter()
        .find(|policy| policy.matches(key))
        .expect("finality policy table is exhaustive")
}

/// True when a period must be re-received after its re-confirmation delay.
pub(super) fn applies(key: &Key) -> bool {
    policy(key).reconfirm_after.is_some()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn key(market: &str, symbol: &str, timeframe: &str) -> Key {
        Key {
            market: market.into(),
            axis: if market == "kr" { "J" } else { "NAS" }.into(),
            symbol: symbol.into(),
            timeframe: timeframe.into(),
            adjusted: false,
            session: if market == "kr" { "J" } else { "regular" }.into(),
        }
    }

    #[test]
    fn table_keeps_each_market_asset_period_coordinate() {
        // KR stock periods take the next-calendar-day 06:00 KST re-receive.
        for period in ["D", "W", "M", "Y"] {
            let coordinate = key("kr", "005930", period);
            assert!(applies(&coordinate), "{period}");
            assert_eq!(
                policy(&coordinate).reconfirm_after,
                Some(KR_STOCK_FINALITY_OFFSET)
            );
        }
        assert_eq!(KR_STOCK_FINALITY_OFFSET, 21 * 3600);
        // KR index periods stay on the existing rule.
        for period in ["D", "W", "M", "Y"] {
            assert!(!applies(&key("kr", "0001", period)), "{period}");
        }
        // KR minute bars stay on the existing rule.
        for period in ["1m", "5m", "60m"] {
            assert!(!applies(&key("kr", "005930", period)), "{period}");
        }
        // US periods (stock and index) stay on the existing rule.
        for symbol in ["AAPL", "SPI@SPX"] {
            for period in ["D", "W", "M", "Y"] {
                assert!(!applies(&key("us", symbol, period)), "{symbol} {period}");
            }
            for period in ["1m", "5m", "240m"] {
                assert!(!applies(&key("us", symbol, period)), "{symbol} {period}");
            }
        }
    }

    #[test]
    fn policy_table_is_exhaustive_and_ordered() {
        let coordinate = key("kr", "005930", "D");
        assert!(policy(&coordinate).reconfirm_after.is_some());
        let fallback = key("us", "AAPL", "D");
        assert!(policy(&fallback).reconfirm_after.is_none());
    }
}
