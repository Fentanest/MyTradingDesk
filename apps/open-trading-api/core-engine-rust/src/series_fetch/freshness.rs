//! N7-F freshness consumes N2 expectations, never a second market calendar.
//! Historical minute reads end before the current session's live leg; the
//! merged series must independently reach the latest settled slot. Requiring
//! today's feed in yesterday's physical CSV would disable healthy entries.
//! The market trading-date projection is shared with auxiliary minute
//! validation so US daytime wrap cannot silently use the ET wall date.
use chrono::{DateTime, NaiveDate, Utc};
use serde::Deserialize;

#[derive(Clone, Debug, Eq, Hash, PartialEq)]
pub(crate) struct MinuteCoordinate {
    pub market: &'static str,
    pub listing: &'static str,
    pub symbol: String,
    pub axis: &'static str,
    pub session: String,
}

#[derive(Clone, Debug, Deserialize, Eq, PartialEq)]
struct Sink {
    provider: String,
    market: String,
    listing_exchange: String,
    symbol: String,
    feed_axis: String,
    tr: String,
    channel: String,
}

impl MinuteCoordinate {
    fn owns(&self, sink: &Sink) -> bool {
        sink.market == self.market && sink.listing_exchange == self.listing
            && sink.symbol == self.symbol && sink.feed_axis == self.axis
            && sink.channel == "trade" && !sink.provider.is_empty() && !sink.tr.is_empty()
    }
}

// These fields must be explicit. An absent JSON member is not the feed's null
// assertion that a registration or a socket generation is still active.
fn nullable_time<'de, D: serde::Deserializer<'de>>(d: D) -> Result<Option<DateTime<Utc>>, D::Error> {
    Option::deserialize(d)
}

#[derive(Deserialize)]
struct Registration {
    sink: Sink,
    owner_id: Option<String>,
    generation_id: String,
    registration_revision: u64,
    apply_state: String,
    confirmed_at: Option<DateTime<Utc>>,
    #[serde(deserialize_with = "nullable_time")]
    ended_at: Option<DateTime<Utc>>,
    discard_count: u64,
}

#[derive(Deserialize)]
struct Generation {
    generation_id: String,
    #[serde(deserialize_with = "nullable_time")]
    ended_at: Option<DateTime<Utc>>,
    last_read_at: Option<DateTime<Utc>>,
    discard_count: u64,
}

#[derive(Deserialize)]
struct ReceiverFacts {
    schema_version: u32,
    observed_at_unix_ms: i64,
    complete: bool,
    registrations_complete: bool,
    internal_discard_tracking_complete: bool,
    registrations: Vec<Registration>,
    generations: Vec<Generation>,
}

#[derive(Deserialize)]
struct Boundary {
    minute_end_utc: i64,
    emitted_at: DateTime<Utc>,
    owner_id: String,
    sink: Sink,
    state: String,
    observed_trade: bool,
}

#[derive(Deserialize)]
struct DemandTuple {
    market: String,
    confirmed_listing: Option<String>,
    symbol: String,
    market_session: Option<String>,
    #[serde(default)]
    channel: Option<String>,
}

#[derive(Deserialize)]
struct UnservedTuple {
    tuple: DemandTuple,
}

pub(crate) struct FeedContinuity {
    facts: ReceiverFacts,
    boundaries: Vec<Boundary>,
    unavailable: Vec<DemandTuple>,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct RepairBaseline {
    sink: Sink,
    owner_id: String,
    generation_id: String,
    registration_revision: u64,
    registration_discard_count: u64,
    generation_discard_count: u64,
}

#[derive(Debug, PartialEq, Eq)]
pub(crate) enum MinuteAdvanceError {
    BoundaryPending,
    Unverified,
}

impl FeedContinuity {
    pub(crate) fn from_status(status: &std::collections::HashMap<String, String>) -> Option<Self> {
        if !matches!(status.get("bot_demand_state").map(String::as_str), Some("ok" | "session_axis_unavailable"))
            || status.get("demand_overflow_list_complete")?.as_str() != "true"
        {
            return None;
        }
        let facts: ReceiverFacts = serde_json::from_str(status.get("subscription_facts")?).ok()?;
        if facts.schema_version != 1 || facts.observed_at_unix_ms <= 0 || !facts.complete
            || !facts.registrations_complete || !facts.internal_discard_tracking_complete
        {
            return None;
        }
        let mut unavailable: Vec<DemandTuple> = serde_json::from_str(status.get("demand_overflow_tuples")?).ok()?;
        let unserved: Vec<UnservedTuple> = serde_json::from_str(status.get("demand_unserved_tuples")?).ok()?;
        unavailable.extend(unserved.into_iter().map(|row| row.tuple));
        let boundaries = serde_json::from_str(status.get("minute_boundaries")?).ok()?;
        Some(Self { facts, boundaries, unavailable })
    }

    fn capture(&self, coordinate: &MinuteCoordinate, at: DateTime<Utc>) -> Option<(&Registration, &Generation)> {
        if self.facts.observed_at_unix_ms > at.timestamp_millis() || self.unavailable.iter().any(|tuple| {
            tuple.market == coordinate.market && tuple.symbol == coordinate.symbol
                && tuple.channel.as_deref().is_none_or(|ch| ch.eq_ignore_ascii_case("trade"))
                && tuple.confirmed_listing.as_deref().is_none_or(|v| v == coordinate.listing)
                && tuple.market_session.as_deref().is_none_or(|v| v.eq_ignore_ascii_case(&coordinate.session))
        }) {
            return None;
        }
        let mut registrations = self.facts.registrations.iter().filter(|row| coordinate.owns(&row.sink)
            && row.ended_at.is_none() && row.apply_state == "confirmed");
        let registration = registrations.next()?;
        if registrations.next().is_some() || registration.registration_revision == 0
            || registration.generation_id.is_empty() || registration.owner_id.as_deref().is_none_or(str::is_empty)
            || registration.confirmed_at?.timestamp_millis() > self.facts.observed_at_unix_ms
        {
            return None;
        }
        let mut generations = self.facts.generations.iter().filter(|row| row.generation_id == registration.generation_id);
        let generation = generations.next()?;
        (generations.next().is_none() && generation.ended_at.is_none()).then_some((registration, generation))
    }

    pub(crate) fn baseline(&self, coordinate: &MinuteCoordinate, at: DateTime<Utc>) -> Option<RepairBaseline> {
        let (registration, generation) = self.capture(coordinate, at)?;
        Some(RepairBaseline {
            sink: registration.sink.clone(), owner_id: registration.owner_id.clone()?,
            generation_id: registration.generation_id.clone(), registration_revision: registration.registration_revision,
            registration_discard_count: registration.discard_count, generation_discard_count: generation.discard_count,
        })
    }

    pub(crate) fn sampled_after(&self, instant: DateTime<Utc>) -> bool {
        self.facts.observed_at_unix_ms >= instant.timestamp_millis()
    }

    fn minute(&self, coordinate: &MinuteCoordinate, baseline: &RepairBaseline, end: i64, at: DateTime<Utc>, observed: bool, advancing: bool) -> Result<(), MinuteAdvanceError> {
        use MinuteAdvanceError::{BoundaryPending, Unverified};
        let (registration, generation) = self.capture(coordinate, at).ok_or(Unverified)?;
        let start = end.checked_sub(60).ok_or(Unverified)?;
        let minute_start = DateTime::from_timestamp(start, 0).ok_or(Unverified)?;
        let read_at = generation.last_read_at.ok_or(Unverified)?;
        if registration.confirmed_at.ok_or(Unverified)? > minute_start
            || read_at.timestamp_millis() > self.facts.observed_at_unix_ms
        {
            return Err(Unverified);
        }
        let owned = self.boundaries.iter().filter(|boundary| boundary.sink == baseline.sink
            && boundary.owner_id == baseline.owner_id);
        let mut candidates = owned.clone().filter(|boundary| boundary.minute_end_utc == end);
        let Some(boundary) = candidates.next() else {
            // The clock replaces the active writers' boundaries together. Its
            // previous minute can still be visible while this one is closing.
            let mut previous = owned.filter(|boundary| boundary.minute_end_utc == start);
            if advancing && read_at.timestamp() >= start
                && self.boundaries.iter().all(|boundary| boundary.minute_end_utc < end)
                && previous.next().is_some_and(|boundary| boundary.state == "emitted"
                    && boundary.emitted_at >= minute_start
                    && boundary.emitted_at.timestamp_millis() <= self.facts.observed_at_unix_ms)
                && previous.next().is_none()
            {
                return Err(BoundaryPending);
            }
            return Err(Unverified);
        };
        (candidates.next().is_none() && boundary.state == "emitted" && boundary.observed_trade == observed
            && read_at.timestamp() >= end && boundary.emitted_at.timestamp() >= end
            && boundary.emitted_at.timestamp_millis() <= self.facts.observed_at_unix_ms).then_some(()).ok_or(Unverified)
    }
}

#[derive(Clone, Debug)]
pub(crate) struct MinuteContinuity {
    pub repaired_through: i64,
    pub verified_no_trade_through: i64,
    baseline: RepairBaseline,
    no_trade_start: i64,
}

impl MinuteContinuity {
    pub fn after_repair(repaired_through: i64, before: RepairBaseline, after: RepairBaseline) -> Option<Self> {
        (before == after && repaired_through > 0 && repaired_through % 60 == 0)
            .then_some(Self { repaired_through, verified_no_trade_through: repaired_through,
                no_trade_start: repaired_through, baseline: after })
    }

    /// Repeated reads of the latest boundary must still agree with the writer.
    /// A failed proof never advances either cursor.
    pub fn advance(&mut self, coordinate: &MinuteCoordinate, facts: &FeedContinuity, end: i64, at: DateTime<Utc>,
        has_trade: impl Fn(i64, &str, &str) -> Option<bool>,
    ) -> Result<(), MinuteAdvanceError> {
        use MinuteAdvanceError::Unverified;
        if facts.baseline(coordinate, at).as_ref() != Some(&self.baseline) || end > at.timestamp() || end % 60 != 0 {
            return Err(Unverified);
        }
        if end == self.repaired_through && end == self.verified_no_trade_through {
            has_trade(end.checked_sub(60).ok_or(Unverified)?, &self.baseline.owner_id, &self.baseline.sink.provider).ok_or(Unverified)?;
            return Ok(());
        }
        if end < self.verified_no_trade_through || end - self.verified_no_trade_through > 24 * 3600 {
            return Err(Unverified);
        }
        let start = end.checked_sub(60).ok_or(Unverified)?;
        let observed = |slot| has_trade(slot, &self.baseline.owner_id, &self.baseline.sink.provider);
        // A real, finalized row may bridge to the next empty minute. A blank
        // cannot be skipped, even if the latest boundary is otherwise valid.
        if (self.verified_no_trade_through..start).step_by(60).any(|slot| observed(slot) != Some(true)) {
            return Err(Unverified);
        }
        let traded = observed(start).ok_or(Unverified)?;
        facts.minute(coordinate, &self.baseline, end, at, traded, end > self.verified_no_trade_through)?;
        if end == self.verified_no_trade_through && traded { return Err(Unverified); }
        if !traded {
            if start > self.verified_no_trade_through { self.no_trade_start = start; }
            self.verified_no_trade_through = end;
        }
        Ok(())
    }

    pub fn no_trade(&self) -> Option<NoTradeCoverage> {
        (self.repaired_through < self.verified_no_trade_through).then_some(NoTradeCoverage {
            start: self.no_trade_start, end: self.verified_no_trade_through,
        })
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) struct NoTradeCoverage {
    start: i64,
    end: i64,
}

impl NoTradeCoverage {
    pub fn covers(self, start: i64, end: i64) -> bool {
        self.start <= start && start < end && end <= self.end && start % 60 == 0 && end % 60 == 0
    }
}

pub(crate) fn session_venue(session: &str) -> Result<&'static str, String> {
    match session {
        "J" => Ok("krx"),
        "NX" => Ok("nxt"),
        "UN" => Ok("unified"),
        "regular" | "premarket" | "after" | "daytime" => Ok("us"),
        _ => Err("candle_freshness: market_session unavailable".into()),
    }
}

pub(crate) fn trading_date(
    session: &str,
    now: DateTime<Utc>,
    intraday: bool,
) -> Result<NaiveDate, String> {
    let venue = session_venue(session)?;
    if venue == "us" {
        if intraday && session == "daytime" {
            NaiveDate::parse_from_str(
                &crate::us_session::at(now.timestamp()).trading_date,
                "%Y-%m-%d",
            )
            .map_err(|e| e.to_string())
        } else {
            Ok(now
                .with_timezone(&chrono_tz::America::New_York)
                .date_naive())
        }
    } else {
        Ok(now.with_timezone(&chrono_tz::Asia::Seoul).date_naive())
    }
}

pub(crate) fn check(
    candles: &[crate::candle::Candle],
    required: &Result<i64, String>,
) -> Result<(), String> {
    let required = *required.as_ref().map_err(Clone::clone)?;
    check_window(candles, required, required, None)
}

pub(crate) fn check_window(
    candles: &[crate::candle::Candle], required: i64, end: i64, coverage: Option<NoTradeCoverage>,
) -> Result<(), String> {
    if candles
        .iter()
        .any(|c| c.ts == required && crate::history_cache::valid_bar(c))
        || (candles.iter().any(crate::history_cache::valid_bar)
            && coverage.is_some_and(|proof| proof.covers(required, end)))
    {
        Ok(())
    } else {
        tracing::debug!(required, newest = ?candles.last().map(|c| c.ts), "required closed candle missing");
        Err("필요한 최근 완성봉 없음".to_string())
    }
}

#[cfg(test)]
mod tests {
    use super::check;

    #[test]
    fn n7f_check_rejects_prior_session_bar_for_latest_required_end() {
        // Preserve the live check assertion from the retired required_end test:
        // 2026-09-02 15:30 KST history cannot satisfy 2026-09-03 10:04 KST.
        let history: i64 = 1788330600;
        let latest: i64 = 1788397440;
        assert!(check(
            &[crate::candle::Candle::new(
                history, 100.0, 100.0, 100.0, 100.0, 0.0
            )],
            &Ok(latest)
        )
        .is_err());
    }
}
