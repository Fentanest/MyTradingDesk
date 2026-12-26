//! Shared fixtures for the history-cache provider tests.
use super::super::{provider, Key, Request};

pub(crate) fn provider(
    base: &str,
    deadline: Option<tokio::time::Instant>,
) -> provider::BrokerProvider {
    provider::BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: base.to_string(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(base.to_string())),
        deadline,
    }
}

pub(crate) fn thursday() -> chrono::NaiveDate {
    chrono::NaiveDate::from_ymd_opt(2026, 10, 8).unwrap()
}

#[allow(clippy::too_many_arguments)]
pub(crate) fn request(
    market: &str,
    axis: &str,
    symbol: &str,
    timeframe: &str,
    adjusted: bool,
    session: &str,
    from: &str,
    to: &str,
    as_of: &str,
    min_bars: usize,
) -> Request {
    Request {
        key: Key {
            market: market.into(),
            axis: axis.into(),
            symbol: symbol.into(),
            timeframe: timeframe.into(),
            adjusted,
            session: session.into(),
        },
        from: from.parse().unwrap(),
        to: to.parse().unwrap(),
        as_of: as_of.parse().unwrap(),
        min_bars,
    }
}
