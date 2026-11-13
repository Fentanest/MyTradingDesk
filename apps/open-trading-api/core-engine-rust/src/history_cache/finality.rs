//! KR stock period finality is independent of the trading calendar.
use super::Key;

// T + one calendar day, 06:00 KST = T's UTC date label + 21 hours.
// KIS rollback observed 2026-11-13 between 05:19:34 and 05:38:03 KST.
pub(super) const KR_STOCK_FINALITY_OFFSET: i64 = 21 * 3600;

pub(super) fn applies(key: &Key) -> bool {
    key.market == "kr"
        && !key.index()
        && matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y")
}
