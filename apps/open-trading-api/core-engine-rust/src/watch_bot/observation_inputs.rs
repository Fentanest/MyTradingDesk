//! Bounded acquisition of A0 first-valid-trade facts for C1 observation epochs.
//! The endpoint is diagnostic evidence only: an absent or ambiguous fact keeps
//! that input pending and never fabricates an activation timestamp.

use std::collections::{HashMap, HashSet};

use crate::c1_preparation::{
    feed::{FirstTrade, Request},
    requirements::{Checked, Unavailable},
};
use crate::state::EngineState;

use super::WatchBotPersistedJob;

fn listing(stock: &super::WatchBotStock) -> String {
    if stock.exchange_name.trim().is_empty() {
        stock.exchange.trim().to_ascii_uppercase()
    } else {
        stock.exchange_name.trim().to_ascii_uppercase()
    }
}

fn markets(listing: &str) -> &'static [&'static str] {
    match listing {
        "NAS" | "NASDAQ" => &["us-nasdaq"],
        "NYS" | "NYSE" => &["us-nyse"],
        "AMS" | "AMEX" => &["us-amex"],
        "KOSPI" => &["kospi"],
        "KOSDAQ" => &["kosdaq"],
        _ => &["kospi", "kosdaq"],
    }
}

fn expected_listing(listing: &str) -> &str {
    match listing {
        "NASDAQ" | "NAS" => "NAS",
        "NYSE" | "NYS" => "NYS",
        "AMEX" | "AMS" => "AMS",
        "KOSPI" => "KOSPI",
        "KOSDAQ" => "KOSDAQ",
        _ => "",
    }
}

fn index_symbol(code: &str) -> bool {
    let code = code.trim().to_ascii_uppercase();
    code.starts_with('@')
        || matches!(
            code.as_str(),
            "KOSPI" | "KOSDAQ" | "SPX" | "S&P500" | "NASDAQ" | "DJI"
        )
}

pub(super) async fn acquire(
    state: &EngineState,
    job: &WatchBotPersistedJob,
    user: &str,
    mode: &str,
) -> HashMap<String, Checked<FirstTrade>> {
    let mut groups = HashMap::<String, Vec<String>>::new();
    let mut result = HashMap::new();
    for stock in &job.config.stocks {
        let code = stock.code.trim().to_ascii_uppercase();
        if index_symbol(&code) {
            // The canonical index anchor policy is intentionally undecided.
            result.insert(code, Err(Unavailable::UnsupportedRequirement));
            continue;
        }
        for market in markets(&listing(stock)) {
            groups
                .entry((*market).to_string())
                .or_default()
                .push(code.clone());
        }
    }

    let mut batches = HashMap::<String, Vec<serde_json::Value>>::new();
    let mut failed = HashSet::<String>::new();
    for (market, mut codes) in groups {
        codes.sort();
        codes.dedup();
        for chunk in codes.chunks(20) {
            match super::gateway::fetch_gateway_observations(
                &state.http,
                &state.gateway_internal_url,
                user,
                mode,
                &market,
                chunk,
            )
            .await
            {
                Ok(value) if value["observation_status"].as_str() == Some("ok") => {
                    if let Some(items) = value["observation_batches"].as_array() {
                        for code in chunk {
                            batches
                                .entry(code.clone())
                                .or_default()
                                .extend(items.clone());
                        }
                    } else {
                        failed.extend(chunk.iter().cloned());
                    }
                }
                _ => failed.extend(chunk.iter().cloned()),
            }
        }
    }

    let now = chrono::Utc::now();
    let now_ns =
        i128::from(now.timestamp()) * 1_000_000_000 + i128::from(now.timestamp_subsec_nanos());
    let venue = job.config.market_session.as_deref().unwrap_or_default();
    for stock in &job.config.stocks {
        let code = stock.code.trim().to_ascii_uppercase();
        if result.contains_key(&code) {
            continue;
        }
        let payload = serde_json::json!({
            "observation_status": if failed.contains(&code) { "unavailable" } else { "ok" },
            "observation_batches": batches.get(&code),
        });
        let stock_listing = listing(stock);
        let fact = crate::c1_preparation::feed::first_trade(
            &payload,
            &Request {
                symbol: &code,
                listing_exchange: expected_listing(&stock_listing),
                venue,
                source_period: "1m",
                label: "interval_start.v1",
                price: "trade",
            },
            now_ns,
        );
        result.insert(code, fact);
    }
    result
}

/// The durable anchor of the symbol's observation source, or the same
/// `Unavailable` class `observed_rows` reports while the start is pending.
fn anchor_for<'a>(
    job: &'a WatchBotPersistedJob,
    symbol: &str,
    fact: Option<&Checked<FirstTrade>>,
) -> Checked<&'a crate::c1_preparation::observation::Anchor> {
    let symbol = symbol.trim().to_ascii_uppercase();
    let session = job.config.market_session.as_deref().unwrap_or_default();
    let live_identity = match fact {
        Some(Ok(first)) => Some(first.identity.clone()),
        Some(Err(Unavailable::ObservationStartPending)) | None => None,
        Some(Err(error)) => return Err(error.clone()),
    };
    let retained = job
        .runtime
        .observation_sources
        .as_ref()
        .into_iter()
        .flat_map(|sources| sources.iter())
        .filter(|(key, identity)| {
            identity.symbol.eq_ignore_ascii_case(&symbol)
                && identity.venue == session
                && identity.source_period == "1m"
                && identity.label == "interval_start.v1"
                && identity.price == "trade"
                && **key == crate::c1_preparation::observation::source_key(identity)
        })
        .map(|(_, identity)| identity.clone())
        .collect::<Vec<_>>();
    let identity = live_identity
        .or_else(|| (retained.len() == 1).then(|| retained[0].clone()))
        .ok_or(Unavailable::ObservationStartPending)?;
    let key = crate::c1_preparation::observation::source_key(&identity);
    job.runtime
        .observation_anchors
        .as_ref()
        .and_then(|anchors| anchors.0.get(&key))
        .ok_or(Unavailable::ObservationStartPending)
}

/// Bind an existing candle response to the durable anchor. Confirmed bars from
/// before the activation are indicator warmup (user decision 2026-12-12): every
/// row is returned once the whole response passes the integrity checks, and the
/// "orders only after activation" rule is the settlement gate below, not a cut of
/// the input. Every `Unavailable` except `ObservationStartPending` still blocks.
pub(super) fn observed_rows<'a>(
    job: &WatchBotPersistedJob,
    symbol: &str,
    rows: &'a [crate::candle::Candle],
    fact: Option<&Checked<FirstTrade>>,
) -> Checked<&'a [crate::candle::Candle]> {
    anchor_for(job, symbol, fact)?;
    // The response length is checked before the row walk, so a small indicator
    // period cannot hide an oversized prefix.
    crate::c1_preparation::requirements::count(
        u64::try_from(rows.len()).map_err(|_| Unavailable::RequirementLimit)?,
    )?;
    if rows.windows(2).any(|pair| pair[0].ts >= pair[1].ts) {
        return Err(Unavailable::InvalidInput);
    }
    if rows.iter().any(|row| {
        ![row.open, row.high, row.low, row.close, row.volume]
            .iter()
            .all(|value| value.is_finite())
            || row.open <= 0.0
            || row.high <= 0.0
            || row.low <= 0.0
            || row.close <= 0.0
            || row.volume < 0.0
            || row.low > row.open.min(row.close)
            || row.high < row.open.max(row.close)
            || row.low > row.high
    }) {
        return Err(Unavailable::InvalidInput);
    }
    Ok(rows)
}

/// `max(activated_at, effective_start)` in epoch ms: a new strategy order is only
/// allowed for a bar whose canonical settlement is at or after it. An anchor that
/// is not fixed yet leaves `activated_at`; an absent observation context fails closed.
pub(super) fn order_gate_ms(
    job: &WatchBotPersistedJob,
    symbol: &str,
    fact: Option<&Checked<FirstTrade>>,
) -> Checked<i64> {
    let context = job
        .runtime
        .observation_context
        .as_ref()
        .ok_or(Unavailable::ObservationStartPending)?;
    // An anchor that is not fixed yet leaves the activation time as the gate.
    match anchor_for(job, symbol, fact) {
        Ok(anchor) => Ok(context.activated_at_ms.max(anchor.effective_start_ms)),
        Err(Unavailable::ObservationStartPending) => Ok(context.activated_at_ms),
        Err(error) => Err(error),
    }
}

/// Applies the activation gate to one strategy signal. Only a Buy or a Sell is gated;
/// a held position's protective exit from a triggered `risk` node is exempt. The
/// settlement is read lazily so exempt and non-order signals never need it.
pub(super) fn activation_gate(
    action: &crate::strategy::Action,
    protective_exit_of_held: bool,
    gate_ms: Result<i64, String>,
    bar_settlement_ms: impl FnOnce() -> Result<i64, String>,
) -> Result<(), String> {
    use crate::strategy::Action;
    if protective_exit_of_held || !matches!(action, Action::Buy | Action::Sell) {
        return Ok(());
    }
    if settled_since_activation(bar_settlement_ms()?, gate_ms?) {
        Ok(())
    } else {
        Err("활성화 이전에 마감된 봉이라 주문하지 않습니다".to_string())
    }
}

/// The single order gate: `bar_settlement_ms >= gate_ms`.
pub(super) fn settled_since_activation(bar_settlement_ms: i64, gate_ms: i64) -> bool {
    bar_settlement_ms >= gate_ms
}

/// Fixture jobs are seeded straight into a workspace and never go through
/// `explicit_start`, so they carry no observation context. A started job always
/// has one (the order gate fails closed without it); this gives a fixture the
/// context of a job activated long before its first bar.
#[cfg(test)]
pub(super) fn fixture_activated(job: &mut WatchBotPersistedJob) {
    if job.runtime.observation_context.is_none() {
        job.runtime.observation_context = Some(crate::c1_preparation::lifecycle::Context {
            schema_version: 1,
            epoch_id: "fixture".into(),
            activated_at_ms: 0,
            reason: "explicit_start".into(),
            policy_revision: "fixture".into(),
            requirements_revision: "fixture".into(),
        });
    }
}

pub(super) fn source_failure(reason: &str) -> Unavailable {
    let reason = reason.to_ascii_lowercase();
    if reason.contains("gap") || reason.contains("빈 구간") {
        Unavailable::ExplicitGap
    } else if reason.contains("generation") || reason.contains("changed") || reason.contains("바뀌었") {
        Unavailable::Generation
    } else if reason.contains("invalid") || reason.contains("duplicate") || reason.contains("올바르지 않") {
        Unavailable::InvalidInput
    } else {
        Unavailable::Insufficient
    }
}

/// Screen text for a realtime minute-feed failure. It keeps the
/// `source_failure` class of the raw error, which is logged by the caller.
pub(super) fn forming_failure_text(error: &str) -> String {
    match source_failure(error) {
        Unavailable::ExplicitGap => "실시간 분봉에 빈 구간이 있습니다",
        Unavailable::Generation => "실시간 분봉 자료가 바뀌었습니다",
        Unavailable::InvalidInput => "실시간 분봉 자료가 올바르지 않습니다",
        _ => "실시간 분봉을 받지 못했습니다",
    }
    .to_string()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn unresolved_index_policy_is_never_mapped_to_an_equity_feed() {
        assert!(index_symbol("@KOSPI"));
        assert!(index_symbol("SPX"));
        assert!(!index_symbol("005930"));
    }

    #[test]
    fn source_market_mapping_is_explicit() {
        assert_eq!(markets("NASDAQ"), &["us-nasdaq"]);
        assert_eq!(markets("KOSPI"), &["kospi"]);
        assert_eq!(markets(""), &["kospi", "kosdaq"]);
    }

    #[test]
    fn actual_visible_prefix_limit_precedes_row_walk() {
        let identity = crate::c1_preparation::observation::SourceIdentity {
            market: "kospi".into(),
            listing_exchange: "KOSPI".into(),
            symbol: "005930".into(),
            venue: "J".into(),
            tr: "S3_".into(),
            source_period: "1m".into(),
            label: "interval_start.v1".into(),
            price: "trade".into(),
        };
        let key = crate::c1_preparation::observation::source_key(&identity);
        let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "config": {
                "id":"c1", "name":"c1", "strategy_name":"fixture",
                "dry_run":true, "market_session":"J"
            },
            "runtime": {}
        }))
        .unwrap();
        job.runtime.observation_anchors = Some(crate::c1_preparation::observation::Anchors(
            std::collections::BTreeMap::from([(
                key.clone(),
                crate::c1_preparation::observation::Anchor {
                    first_valid_received_at_ms: 0,
                    effective_start_ms: 0,
                    source_generation: "g".into(),
                },
            )]),
        ));
        job.runtime.observation_sources = Some(std::collections::BTreeMap::from([(key, identity)]));
        // Repeated timestamps would be InvalidInput if the row walk occurred.
        let rows = vec![crate::candle::Candle::new(1, 1.0, 1.0, 1.0, 1.0, 1.0); 100_001];
        assert_eq!(
            observed_rows(&job, "005930", &rows, None),
            Err(Unavailable::RequirementLimit)
        );
        job.runtime.observation_anchors = None;
        assert_eq!(
            observed_rows(&job, "005930", &rows[..1], None),
            Err(Unavailable::ObservationStartPending)
        );
    }
}
