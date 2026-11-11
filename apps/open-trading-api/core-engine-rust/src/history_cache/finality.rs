//! Legacy cache metadata classification only; receipt age never gates data use.
use super::Key;

pub(super) fn applies(key: &Key) -> bool {
    key.market == "kr"
        && key.axis == "J"
        && !key.index()
        && matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y")
}
