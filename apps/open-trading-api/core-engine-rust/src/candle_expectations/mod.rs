//! U11 shares grid assembly between official and basis-preserving live entry.
//! Casting projected dates to confirmed was rejected; only admission differs.
//! N2 §11: public, read-only expected slots and official-period keys for N10/N9.
//! The N1 contract loader owns emission/merge/overlap validation; clock tables
//! are consumed, never copied. Unknown calendars cannot manufacture a grid.
//!
//! Retained LS fixtures prove interval-end labels, the 120-second closing 3m
//! bar, and 15m/30m closing-auction merges. Blind nominal subtraction was
//! rejected: 15:20 - 3m is 15:17, while the actual bucket begins at 15:18.
//! Boundary-fixed normalization below is a contract helper, not a store writer
//! or migration. Native 60m and OHLCV synthesis are deliberately outside this
//! API. Actual-bar presence and missing-bar decisions remain N9-owned.
mod calendar;
mod live_calendar;
mod live_slots;
pub use live_calendar::project_live_calendar;
pub(crate) use live_slots::live_entry_windows;
use live_slots::effective_windows;
pub use live_slots::{ExecutionWindow, LiveAxis, LiveSlots};
mod periods;
pub use calendar::{
    Calendar, CalendarEvidence, CalendarProof, CalendarState, DateProof, MarketCalendarEntry,
};
pub use periods::{DateRange, FormingReason, PeriodKey, PeriodOutcome, PeriodState, Timeframe};

use crate::calendar_contract::{clock_seconds, hash, Contract, Window};
pub(crate) use crate::util::local_epoch;
use anyhow::{bail, Context, Result};
use chrono::{DateTime, Duration, NaiveDate, Utc};
use chrono_tz::{America::New_York, Asia::Seoul, Tz};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{collections::BTreeMap, fs, path::Path};

#[derive(Clone, Copy, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub enum MarketSession {
    #[serde(rename = "J")]
    J,
    #[serde(rename = "NX")]
    Nx,
    #[serde(rename = "UN")]
    Un,
    #[serde(rename = "daytime")]
    Daytime,
    #[serde(rename = "premarket")]
    Premarket,
    #[serde(rename = "regular")]
    Regular,
    #[serde(rename = "after")]
    After,
}
impl MarketSession {
    pub fn parse(value: &str) -> Result<Self> {
        Ok(match value {
            "J" => Self::J,
            "NX" => Self::Nx,
            "UN" => Self::Un,
            "daytime" => Self::Daytime,
            "premarket" => Self::Premarket,
            "regular" => Self::Regular,
            "after" => Self::After,
            _ => bail!("contract_error: unknown market_session"),
        })
    }
    fn market(self) -> &'static str {
        if matches!(self, Self::J | Self::Nx | Self::Un) {
            "kr"
        } else {
            "us"
        }
    }
    fn zone(self) -> Tz {
        if self.market() == "kr" {
            Seoul
        } else {
            New_York
        }
    }
    fn window_matches(self, code: &str) -> bool {
        match self {
            Self::Daytime => code.starts_with("daytime_"),
            Self::Premarket => code == "premarket",
            Self::Regular => code == "regular",
            Self::After => code == "after",
            _ => true,
        }
    }

    pub(crate) fn minute_bucket_start(self, ts: i64, minutes: u32) -> i64 {
        if self.zone() == New_York {
            crate::ls_overseas_chart::expected_minute_bucket(ts, minutes)
        } else {
            let width = i64::from(minutes) * 60;
            ts.div_euclid(width) * width
        }
    }

    pub(crate) fn minute_bucket_end(self, start: i64, minutes: u32) -> i64 {
        if self.zone() == New_York && !60_u32.is_multiple_of(minutes) {
            crate::ls_overseas_chart::next_et_minute_bucket(start, minutes)
        } else {
            // Hour divisors keep both epochs of a repeated ET wall-clock label.
            start + i64::from(minutes) * 60
        }
    }

    pub(crate) fn uses_native_higher_minutes(self, minutes: u32) -> bool {
        self.zone() == New_York && minutes > 1
    }
}

#[derive(Clone, Copy, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub enum PartialPolicy {
    Required,
    OptionalOrMerged,
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub enum SlotKind {
    Full,
    Partial {
        covered_seconds: i64,
        window_ref: String,
    },
    SinglePrint {
        window_ref: String,
    },
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq, PartialOrd, Ord)]
pub struct SlotProvenance {
    pub venue: String,
    pub window_ref: String,
    pub emission: String,
    /// None is exchange declaration provenance; Some is provider-only merging.
    pub provider: Option<String>,
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct Slot {
    pub ts: i64,
    /// Coverage end for session-derived slots, bucket end for native US long bars.
    pub ts_end: i64,
    pub kind: SlotKind,
    pub provenance: Vec<SlotProvenance>,
    pub provider_partial_policies: BTreeMap<String, PartialPolicy>,
    /// Caller-configured formation grace. N9 decides whether actual rows exist.
    pub settled_at: i64,
}
impl Slot {
    pub fn partial_policy(&self, provider: &str) -> PartialPolicy {
        self.provider_partial_policies
            .get(provider)
            .copied()
            .unwrap_or(PartialPolicy::Required)
    }
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub enum SlotOutcome {
    Available {
        slots: Vec<Slot>,
        calendar_proof: CalendarEvidence,
    },
    KnownClosed {
        calendar_proof: CalendarEvidence,
    },
    Unavailable {
        reason: String,
        calendar_state: CalendarState,
        proof: CalendarEvidence,
    },
}

#[derive(Clone, Debug, Deserialize)]
struct Declaration {
    code: String,
    source_window_ref: Option<String>,
    merge_target: Option<String>,
}
#[derive(Clone, Debug, Deserialize)]
struct PartialRule {
    provider: String,
    venue: String,
    window_ref: String,
    interval_minutes: u32,
    edge: String,
    covered_seconds: i64,
    policy: PartialPolicy,
    merge_destination_label: Option<String>,
}

/// Construct once per evaluation snapshot. No process-local timezone or clock
/// is read; as_of/grace are explicit inputs and the calendar can be injected.
pub struct ExpectationEngine<C> {
    calendar: C,
    contract: Contract,
    declarations: BTreeMap<String, Vec<Declaration>>,
    partial_rules: Vec<PartialRule>,
    fixture_sha256: String,
    grace_seconds: i64,
}
impl<C: Calendar> ExpectationEngine<C> {
    pub fn with_calendar(calendar: C, dir: &Path, grace_seconds: u32) -> Result<Self> {
        Self::with_loaded_calendar(calendar, dir, Contract::from_dir(dir)?, grace_seconds)
    }
    pub(crate) fn with_loaded_calendar(
        calendar: C,
        dir: &Path,
        contract: Contract,
        grace_seconds: u32,
    ) -> Result<Self> {
        let raw = fs::read(dir.join("candle-slot-contract.json"))?;
        if hash(&raw) != contract.sha256 {
            bail!("contract changed during load");
        }
        let value: Value = serde_json::from_slice(&raw)?;
        let declarations = serde_json::from_value(value["candle_slot_windows"].clone())?;
        let fixture_raw = fs::read(dir.join("candle-slot-fixtures.json"))?;
        let fixture: Value = serde_json::from_slice(&fixture_raw)?;
        if fixture["candle_slot_contract_sha256"] != contract.sha256 {
            bail!("fixture_contract_mismatch");
        }
        let partial_rules: Vec<PartialRule> = serde_json::from_value(
            fixture["fixture_results"]["partial_emission"]["observed_policies"].clone(),
        )?;
        for r in &partial_rules {
            if !contract.axes.get(&r.venue).is_some_and(|ws| {
                ws.iter()
                    .any(|w| w.code == r.window_ref && w.emission == "Continuous")
            }) || !matches!(r.interval_minutes, 1 | 3 | 5 | 15 | 30)
                || r.covered_seconds <= 0
                || r.covered_seconds >= i64::from(r.interval_minutes) * 60
                || r.edge != "close"
                || r.provider.is_empty()
                || (r.policy == PartialPolicy::OptionalOrMerged
                    && r.merge_destination_label.is_none())
            {
                bail!("invalid fixture partial rule");
            }
        }
        Ok(Self {
            calendar,
            contract,
            declarations,
            partial_rules,
            fixture_sha256: hash(&fixture_raw),
            grace_seconds: i64::from(grace_seconds),
        })
    }
    fn proof(&self, dates: Vec<DateProof>) -> CalendarEvidence {
        CalendarEvidence::new(&self.contract.sha256, &self.fixture_sha256, dates)
    }

    pub fn expected_slots(
        &self,
        market_session: &str,
        trading_date: NaiveDate,
        interval: &str,
    ) -> Result<SlotOutcome> {
        let session = MarketSession::parse(market_session)?;
        let step = minute_step(interval)?;
        let day = match self.day(session, trading_date, true) {
            Ok(day) => day,
            Err(e) => {
                return Ok(SlotOutcome::Unavailable {
                    reason: e.to_string(),
                    calendar_state: CalendarState::Unverified,
                    proof: self.proof(vec![]),
                })
            }
        };
        let calendar_proof = self.proof(day.proofs());
        if !day.open() {
            return Ok(SlotOutcome::KnownClosed { calendar_proof });
        }
        let slots = self.assemble_slots(session, trading_date, step, &day.entries)?;
        if slots.is_empty() {
            Ok(SlotOutcome::KnownClosed { calendar_proof })
        } else {
            Ok(SlotOutcome::Available {
                slots,
                calendar_proof,
            })
        }
    }

    fn assemble_slots(
        &self,
        session: MarketSession,
        trading_date: NaiveDate,
        step: i64,
        entries: &[MarketCalendarEntry],
    ) -> Result<Vec<Slot>> {
        let minutes = (step / 60) as u32;
        let mut labels: BTreeMap<i64, Accumulator> = BTreeMap::new();
        for entry in entries.iter().filter(|e| e.state.is_open()) {
            let axis = if session.market() == "us" {
                "us"
            } else {
                &entry.venue
            };
            let windows = self.effective_windows(entry)?;
            let mut axis_labels = BTreeMap::new();
            for w in windows
                .iter()
                .filter(|w| session.window_matches(&w.code) && w.emission != "None")
            {
                let d = self.declarations[axis]
                    .iter()
                    .find(|d| d.code == w.code)
                    .context("missing declaration")?;
                if d.merge_target.is_some() {
                    continue;
                }
                let start = local_epoch(trading_date, w.start, session.zone())
                    .context("ambiguous_or_nonexistent_boundary")?;
                let end = local_epoch(trading_date, w.end, session.zone())
                    .context("ambiguous_or_nonexistent_boundary")?;
                let provenance = SlotProvenance {
                    venue: entry.venue.clone(),
                    window_ref: d
                        .source_window_ref
                        .clone()
                        .unwrap_or_else(|| w.code.clone()),
                    emission: w.emission.clone(),
                    provider: None,
                };
                let mut ts = session.minute_bucket_start(start, minutes);
                while ts < end {
                    let bucket_end = session.minute_bucket_end(ts, minutes);
                    let mut acc = Accumulator::default();
                    acc.provenance.push(provenance.clone());
                    if w.emission == "Continuous" {
                        let a = start.max(ts);
                        let b = end.min(bucket_end);
                        acc.coverage.push((a, b));
                        if b == end && b - a < step {
                            for rule in self.partial_rules.iter().filter(|r| {
                                r.venue == entry.venue
                                    && r.window_ref == w.code
                                    && i64::from(r.interval_minutes) * 60 == step
                            }) {
                                // A provider merge is proved only at the observed clock boundary;
                                // an early close with a different print does not inherit it.
                                let proved =
                                    rule.merge_destination_label.as_ref().is_none_or(|label| {
                                        windows.iter().any(|p| {
                                            p.emission == "SinglePrintAtBoundary"
                                                && clock_label(p.start) == *label
                                        })
                                    });
                                if proved && b - a == rule.covered_seconds {
                                    acc.policies.insert(rule.provider.clone(), rule.policy);
                                }
                            }
                        }
                    } else {
                        acc.print_at = Some(start);
                    }
                    // SPLIT-P3B: an hourly bucket can contain several disjoint
                    // windows and the closing print. Union their actual coverage
                    // just as the source 1m grid does; keep shorter-slot rules.
                    if step > 1800 {
                        let bucket: &mut Accumulator = axis_labels.entry(ts).or_default();
                        bucket.print_at = bucket.print_at.max(acc.print_at);
                        bucket.extend(acc);
                    } else if axis_labels.insert(ts, acc).is_some() {
                        bail!("contract_error: duplicate effective slot");
                    }
                    ts = bucket_end;
                }
            }
            // Exchange opening print is merged only through N1's validated relationship.
            for d in &self.declarations[axis] {
                let Some(target) = &d.merge_target else {
                    continue;
                };
                let Some(print) = windows.iter().find(|w| w.code == d.code) else {
                    continue;
                };
                let Some(continuous) = windows.iter().find(|w| &w.code == target) else {
                    bail!("contract_error: effective merge target absent");
                };
                if print.start != continuous.start {
                    bail!("contract_error: effective merge boundaries differ");
                }
                let print_ts = local_epoch(trading_date, print.start, session.zone())
                    .context("ambiguous_or_nonexistent_boundary")?;
                let ts = session.minute_bucket_start(print_ts, minutes);
                if let Some(acc) = axis_labels.get_mut(&ts) {
                    acc.provenance.push(SlotProvenance {
                        venue: entry.venue.clone(),
                        window_ref: d.source_window_ref.clone().context("auction source")?,
                        emission: "SinglePrintAtBoundary".into(),
                        provider: None,
                    });
                }
            }
            // Retained LS 15m/30m fixture: closing print carries continuous tail.
            // Keep the partial slot (optional only for that provider), and label
            // the merged print at its boundary with two provenance components.
            let tails: Vec<_> = axis_labels
                .values()
                .filter(|a| a.coverage.len() == 1)
                .flat_map(|a| {
                    a.policies
                        .iter()
                        .filter(|(_, p)| **p == PartialPolicy::OptionalOrMerged)
                        .map(|(provider, _)| (provider.clone(), a.provenance[0].clone()))
                })
                .collect();
            for (provider, mut provenance) in tails {
                for rule in self.partial_rules.iter().filter(|r| {
                    r.provider == provider
                        && r.venue == entry.venue
                        && r.window_ref == provenance.window_ref
                        && i64::from(r.interval_minutes) * 60 == step
                }) {
                    let Some(label) = &rule.merge_destination_label else {
                        continue;
                    };
                    if let Some(print) = windows.iter().find(|p| {
                        p.emission == "SinglePrintAtBoundary" && clock_label(p.start) == *label
                    }) {
                        let print_ts = local_epoch(trading_date, print.start, session.zone())
                    .context("ambiguous_or_nonexistent_boundary")?;
                        let ts = session.minute_bucket_start(print_ts, minutes);
                        if let Some(acc) = axis_labels.get_mut(&ts) {
                            provenance.provider = Some(provider.clone());
                            acc.provenance.push(provenance.clone());
                        }
                    }
                }
            }
            // Cross-venue UN overlaps are unioned. Intravenue collisions above
            // remain errors; integrated prices cannot identify execution venue.
            for (ts, acc) in axis_labels {
                labels.entry(ts).or_default().extend(acc);
            }
        }
        let slots = labels
            .into_iter()
            .map(|(ts, acc)| {
                if session.uses_native_higher_minutes(minutes) && minutes > 60 {
                    // A session can cover only part of a native bar. Its
                    // direct label still settles at the native bucket end.
                    let end = session.minute_bucket_end(ts, minutes);
                    let mut slot = acc.finish(ts, end - ts, self.grace_seconds);
                    slot.ts_end = end;
                    slot.settled_at = end.saturating_add(self.grace_seconds);
                    slot
                } else {
                    acc.finish(ts, step, self.grace_seconds)
                }
            })
            .collect();
        Ok(slots)
    }

    fn effective_windows(&self, entry: &MarketCalendarEntry) -> Result<Vec<Window>> {
        effective_windows(&self.contract, entry)
    }
}

/// Select an integrated feed using the declared session clocks, without calendar
/// admission or expected-bar completeness. Order readers keep their own authority.
pub(crate) fn declared_session_windows(session: &str, date: NaiveDate) -> Result<Vec<ExecutionWindow>> {
    let session = MarketSession::parse(session)?;
    let contract = Contract::from_dir(&crate::calendar_contract::contract_dir())?;
    let axes: &[&str] = match session {
        MarketSession::J => &["krx"],
        MarketSession::Nx => &["nxt"],
        MarketSession::Un => &["krx", "nxt"],
        _ => &["us"],
    };
    let mut out = Vec::new();
    for axis in axes {
        for window in contract.axes.get(*axis).context("unknown window axis")?
            .iter().filter(|w| w.emission != "None" && session.window_matches(&w.code)) {
            let start_ts = local_epoch(date, window.start, session.zone())
                .context("ambiguous_or_nonexistent_boundary")?;
            out.push(ExecutionWindow {
                venue: (*axis).into(), window_ref: window.code.clone(), start_ts,
                end_ts: if window.emission == "SinglePrintAtBoundary" { start_ts }
                    else { local_epoch(date, window.end, session.zone())
                        .context("ambiguous_or_nonexistent_boundary")? },
                emission: window.emission.clone(),
            });
        }
    }
    Ok(out)
}

fn minute_step(interval: &str) -> Result<i64> {
    match interval {
        "1m" => Ok(60),
        "3m" => Ok(180),
        "5m" => Ok(300),
        "10m" => Ok(600),
        "15m" => Ok(900),
        "30m" => Ok(1800),
        "60m" => Ok(3600),
        "120m" => Ok(7200),
        "240m" => Ok(14400),
        _ => {
            bail!("contract_error: expected_slots accepts 1m/3m/5m/10m/15m/30m/60m/120m/240m only")
        }
    }
}
fn clock_label(seconds: i64) -> String {
    let s = seconds.rem_euclid(86400);
    format!("{:02}{:02}{:02}", s / 3600, s / 60 % 60, s % 60)
}

/// Pure normalization contract, intentionally not connected to ingestion or
/// existing rows. `previous_end` must be from the same continuous window.
/// SinglePrint/provider-merged auction rows use their boundary without calling
/// this helper. With no previous row, use the declared bucket boundary.
/// Returned coverage start is distinct from its bucket label when
/// a window opens at sub-minute precision (NXT main 09:00:30).
pub fn boundary_fixed_start(
    label: i64,
    interval: &str,
    window_start: i64,
    previous_end: Option<i64>,
) -> Result<i64> {
    let step = minute_step(interval)?;
    if window_start >= label || previous_end.is_some_and(|p| p < window_start || p >= label) {
        bail!("contract_error: invalid normalization boundary");
    }
    Ok((label - step)
        .max(window_start)
        .max(previous_end.unwrap_or_else(|| (label - 1).div_euclid(step) * step)))
}

#[derive(Default)]
struct Accumulator {
    coverage: Vec<(i64, i64)>,
    print_at: Option<i64>,
    provenance: Vec<SlotProvenance>,
    policies: BTreeMap<String, PartialPolicy>,
}
impl Accumulator {
    fn extend(&mut self, other: Self) {
        if !self.coverage.is_empty() && !other.coverage.is_empty() {
            let providers: Vec<_> = self
                .policies
                .keys()
                .chain(other.policies.keys())
                .cloned()
                .collect();
            for provider in providers {
                let left = self
                    .policies
                    .get(&provider)
                    .copied()
                    .unwrap_or(PartialPolicy::Required);
                let right = other
                    .policies
                    .get(&provider)
                    .copied()
                    .unwrap_or(PartialPolicy::Required);
                if left == PartialPolicy::Required || right == PartialPolicy::Required {
                    self.policies.insert(provider, PartialPolicy::Required);
                }
            }
        }
        self.coverage.extend(other.coverage);
        self.print_at = self.print_at.max(other.print_at);
        self.provenance.extend(other.provenance);
        for (provider, policy) in other.policies {
            self.policies
                .entry(provider)
                .and_modify(|p| {
                    if policy == PartialPolicy::Required {
                        *p = policy;
                    }
                })
                .or_insert(policy);
        }
    }
    fn finish(mut self, ts: i64, step: i64, grace: i64) -> Slot {
        self.coverage.sort();
        let mut merged: Vec<(i64, i64)> = Vec::new();
        for (a, b) in self.coverage {
            if let Some(last) = merged.last_mut().filter(|last| a <= last.1) {
                last.1 = last.1.max(b);
            } else {
                merged.push((a, b));
            }
        }
        let covered: i64 = merged.iter().map(|(a, b)| b - a).sum();
        self.provenance.sort();
        self.provenance.dedup();
        let window_ref = self
            .provenance
            .iter()
            .filter(|p| p.emission == "Continuous")
            .map(|p| format!("{}:{}", p.venue, p.window_ref))
            .collect::<Vec<_>>()
            .join("+");
        let kind = if covered == step {
            SlotKind::Full
        } else if covered > 0 {
            SlotKind::Partial {
                covered_seconds: covered,
                window_ref,
            }
        } else {
            SlotKind::SinglePrint {
                window_ref: self
                    .provenance
                    .iter()
                    .filter(|p| p.emission == "SinglePrintAtBoundary")
                    .map(|p| format!("{}:{}", p.venue, p.window_ref))
                    .collect::<Vec<_>>()
                    .join("+"),
            }
        };
        let ts_end = merged
            .last()
            .map(|(_, b)| *b)
            .unwrap_or(ts)
            .max(self.print_at.unwrap_or(ts));
        // A Full union has no partial exemption, even if one component does.
        if matches!(kind, SlotKind::Full) {
            self.policies.clear();
        }
        Slot {
            ts,
            ts_end,
            kind,
            provenance: self.provenance,
            provider_partial_policies: self.policies,
            settled_at: ts_end.saturating_add(grace),
        }
    }
}

#[cfg(test)]
pub(crate) mod tests;
