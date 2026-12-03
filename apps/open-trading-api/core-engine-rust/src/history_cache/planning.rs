use super::*;
use crate::ls_rest::OverseasChartFetch;

#[derive(Debug, PartialEq, Eq)]
pub(super) enum SourceProvider {
    KisStock1m,
    KisIndexMinute,
    LsOverseasMinute,
    LsOverseasIndex,
    OfficialPeriod,
}

#[derive(Debug, PartialEq, Eq)]
pub(super) struct SourceSpec<'a> {
    pub provider: SourceProvider,
    pub source_timeframe: &'a str,
    pub storage_key_timeframe: &'a str,
    pub protect_key_timeframe: &'a str,
    pub assemble_in_core: bool,
}

// The table describes the source contract. Callers opt into it as their
// provider and storage paths are migrated.
pub(super) fn resolve_source_spec(key: &Key) -> SourceSpec<'_> {
    use SourceProvider::*;
    let requested = key.timeframe.as_str();
    let (provider, source, assemble) = match (key.market.as_str(), key.index(), requested) {
        (_, _, "D" | "W" | "M") => (OfficialPeriod, requested, false),
        ("us", true, "Y") if key.consumed_index_year() => (LsOverseasIndex, "M", true),
        (_, _, "Y") => (OfficialPeriod, requested, false),
        ("kr", false, _) => (KisStock1m, "1m", requested != "1m"),
        ("kr", true, "1m" | "5m" | "10m" | "60m") => (KisIndexMinute, requested, false),
        ("kr", true, _) => (KisIndexMinute, "1m", true),
        ("us", true, _) => (LsOverseasIndex, requested, false),
        _ => (LsOverseasMinute, requested, false),
    };
    SourceSpec {
        provider,
        source_timeframe: source,
        storage_key_timeframe: source,
        protect_key_timeframe: source,
        assemble_in_core: assemble,
    }
}

pub(super) fn uses_direct_v2(key: &Key) -> bool {
    use SourceProvider::*;
    let spec = resolve_source_spec(key);
    key.timeframe.ends_with('m')
        && key.timeframe != "1m"
        && !spec.assemble_in_core
        && match spec.provider {
            LsOverseasMinute | LsOverseasIndex => true,
            KisIndexMinute => matches!(key.timeframe.as_str(), "10m" | "60m"),
            _ => false,
        }
}

pub(super) enum DeskMinutePlan {
    Reuse(Box<segments::Snapshot>),
    Tail(Box<OverseasChartFetch>, [Candle; PLANNING_ANCHORS]),
    Fetch,
}

pub(super) fn desk_minute(
    root: &str,
    request: &Request,
    revalidate: bool,
) -> Result<DeskMinutePlan> {
    use DeskMinutePlan::*;
    let range = Some((request.from, request.to));
    let snapshot = if uses_direct_v2(&request.key) {
        segments::load_v2(root, &request.key, None, range)?
    } else {
        segments::load_window(root, &request.key, request.from, request.to, true)?
    };
    let Some(mut snapshot) = snapshot else {
        return Ok(Fetch);
    };
    snapshot.saved.bars.retain(|c| provider::in_minute_window(request, c.ts));
    if let Some(observation) = &mut snapshot.observation {
        observation.candles.retain(|c| provider::in_minute_window(request, c.ts));
    }
    let Some((observation, before)) = snapshot.desk_minute_evidence(request) else {
        return Ok(Fetch);
    };
    let boundary = request.as_of.timestamp().div_euclid(60) * 60;
    if !revalidate
        && before == boundary
        && snapshot.coverage.iter().any(|c| {
            c.complete && c.from <= request.from && c.to >= request.to && c.as_of >= request.as_of
        })
    {
        return Ok(Reuse(Box::new(snapshot)));
    }

    let mut closed = snapshot.saved.bars.iter().rev().filter(|c| {
        bar_timing(&request.key, c.ts).is_ok_and(|(_, end)| end <= before)
    });
    let (Some(newest), Some(older)) = (closed.next(), closed.next()) else {
        return Ok(Fetch);
    };
    // The prefix must be covered through the prior's newest row. A request
    // may extend its right edge if the first page can still prove overlap.
    let last = snapshot.saved.bars.last().expect("two closed rows").ts;
    let last_day = provider::bar_date(&request.key, last)?;
    if snapshot
        .coverage
        .iter()
        .any(|c| c.complete && c.from <= request.from && c.to >= last_day)
    {
        return Ok(Tail(Box::new(observation.clone()), [*newest, *older]));
    }
    Ok(Fetch)
}

#[cfg(test)]
#[path = "tests/planning.rs"]
mod tests;
