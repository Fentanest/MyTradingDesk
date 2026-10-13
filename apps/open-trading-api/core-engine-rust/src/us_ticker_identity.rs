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

/// 티커 정규화 — 대문자 + `A-Z0-9.-` 만 허용, 1~16자.
///
/// 파일명이 되는 값이라 **경로 조작 방어선**이기도 하다(`..`, `/` 가 섞이면 스토어
/// 밖으로 쓸 수 있다). 허용 문자가 아니면 `None` 이고, 호출부는 그것을 "이 종목은
/// 스토어 대상이 아니다"로 다룬다 — 추측해서 고치지 않는다.
pub fn normalize_symbol(raw: &str) -> Option<String> {
    let s = raw.trim().to_ascii_uppercase();
    if s.is_empty() || s.len() > 16 {
        return None;
    }
    if s.bytes()
        .all(|b| b.is_ascii_uppercase() || b.is_ascii_digit() || b == b'.' || b == b'-')
        && !s.contains("..")
    {
        Some(s)
    } else {
        None
    }
}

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
        registry()
            .entries
            .iter()
            .map(|e| (e.symbol.as_str(), e))
            .collect()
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
