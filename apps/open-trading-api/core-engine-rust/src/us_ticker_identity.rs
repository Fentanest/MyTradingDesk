//! TR-1 bounded identity policy. Unknown identities are annotations only.
//! Daily timestamps denote UTC dates; minute timestamps use the ET date.
//! The registry is embedded so deployment never silently loses the guard.
use anyhow::{ensure, Result};
use chrono::NaiveDate;
use serde::{Deserialize, Serialize};
use std::{
    collections::{BTreeSet, HashMap},
    sync::LazyLock,
};

pub use crate::master_parser_core::normalize_symbol;

pub(crate) const SOURCE: &str = include_str!("us_ticker_identity/registry.json");

#[derive(Debug, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Registry {
    schema_version: u32,
    pub revision: String,
    pub entries: Vec<Entry>,
}

#[derive(Debug, Deserialize, Serialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Entry {
    pub symbol: String,
    // Null explicitly means exchange identity still unverified; never guessed.
    pub exchange: Option<String>,
    pub valid_from: Option<NaiveDate>,
    pub quarantine_from: Option<NaiveDate>,
    pub quarantine_to: Option<NaiveDate>,
    pub status: Status,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub rules: Vec<Rule>,
    pub evidence_urls: Vec<String>,
    pub checked_on: NaiveDate,
}

/// OR predicates inside the entry's inclusive quarantine interval. Explicit
/// closed dates are facts approved in TR-1 revision 1, not calendar overrides.
#[derive(Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(tag = "kind", rename_all = "snake_case", deny_unknown_fields)]
pub(crate) enum Rule {
    FlatOhlcZeroVolume,
    NonTradingPeriodLabel {
        known_closed_dates: BTreeSet<NaiveDate>,
    },
}

#[derive(Debug, PartialEq, Eq, Deserialize, Serialize)]
#[serde(rename_all = "snake_case")]
pub(crate) enum Status {
    ReuseConfirmed,
    SameCompanySyntheticRows,
    IdentityUnverified,
}

pub(crate) fn parse(source: &str) -> Result<Registry> {
    let registry: Registry = serde_json::from_str(source)?;
    ensure!(
        registry.schema_version == 2 && !registry.revision.is_empty(),
        "invalid identity schema"
    );
    let mut seen = BTreeSet::new();
    for e in &registry.entries {
        ensure!(
            crate::us_ticker_identity::normalize_symbol(&e.symbol).as_ref() == Some(&e.symbol)
                && seen.insert(&e.symbol),
            "invalid/duplicate identity symbol"
        );
        ensure!(
            e.exchange
                .as_deref()
                .is_none_or(|v| matches!(v, "NAS" | "NYS" | "AMS")),
            "invalid exchange"
        );
        ensure!(
            !e.evidence_urls.is_empty()
                && e.evidence_urls.iter().all(|u| u.starts_with("https://")),
            "missing identity evidence"
        );
        match e.status {
            Status::ReuseConfirmed => ensure!(
                e.exchange.is_some()
                    && e.valid_from.is_some()
                    && e.quarantine_to.is_some()
                    && e.quarantine_to < e.valid_from
                    && e.quarantine_from.is_none()
                    && e.rules.is_empty(),
                "invalid reuse boundary"
            ),
            Status::SameCompanySyntheticRows => ensure!(
                e.exchange.is_some()
                    && e.valid_from.is_none()
                    && e.quarantine_from.is_some()
                    && e.quarantine_to.is_some()
                    && e.quarantine_from <= e.quarantine_to
                    && e.rules.len() == 2
                    && e.rules.iter().filter(|r| matches!(r, Rule::FlatOhlcZeroVolume)).count() == 1
                    && e.rules.iter().any(|r| matches!(r, Rule::NonTradingPeriodLabel { known_closed_dates }
                        if !known_closed_dates.is_empty() && known_closed_dates.iter().all(|d| Some(*d) >= e.quarantine_from && Some(*d) <= e.quarantine_to))),
                "invalid synthetic interval"
            ),
            Status::IdentityUnverified => ensure!(
                e.valid_from.is_none() && e.quarantine_from.is_none() && e.quarantine_to.is_none() && e.rules.is_empty(),
                "unverified identity cannot filter data"
            ),
        }
    }
    Ok(registry)
}

pub(crate) fn registry() -> &'static Registry {
    static REGISTRY: LazyLock<Registry> =
        LazyLock::new(|| parse(SOURCE).expect("versioned identity registry"));
    &REGISTRY
}

pub(crate) fn entry(symbol: &str) -> Option<&'static Entry> {
    static INDEX: LazyLock<HashMap<&'static str, &'static Entry>> = LazyLock::new(|| {
        crate::master_parser_core::build_symbol_index(&registry().entries, |e| e.symbol.as_str())
    });
    INDEX.get(symbol).copied()
}


pub(crate) fn annotation(symbol: &str) -> serde_json::Value {
    entry(symbol)
        .map(|e| {
            serde_json::json!({"status":e.status,
        "exchange":e.exchange,"valid_from":e.valid_from,"checked_on":e.checked_on,
        "registry_revision":registry().revision})
        })
        .unwrap_or(serde_json::Value::Null)
}


#[cfg(test)]
pub(crate) mod tests;
