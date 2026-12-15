use super::*;
use crate::ls_rest::OverseasChartFetch;

#[derive(Debug, PartialEq, Eq)]
pub(super) enum SourceProvider {
    KisStock1m,
    KisIndexMinute,
    LsOverseasMinute,
    LsOverseasIndex,
    KisOfficialPeriod,
    LsOfficialPeriod,
    Unsupported,
}

/// Which broker lane executes a source. This is the only market decision the
/// provider reads; market strings stay in the table below.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) enum SourceLane {
    Kis,
    Ls,
    Unsupported,
}

#[derive(Debug, PartialEq, Eq)]
pub(super) struct SourceSpec<'a> {
    pub provider: SourceProvider,
    pub lane: SourceLane,
    pub source_timeframe: &'a str,
    pub storage_key_timeframe: &'a str,
    pub protect_key_timeframe: &'a str,
    pub assemble_in_core: bool,
}

// The table describes the source contract. Callers opt into it as their
// provider and storage paths are migrated.
pub(super) fn resolve_source_spec(key: &Key) -> SourceSpec<'_> {
    use SourceLane::{Kis, Ls};
    use SourceProvider::*;
    let requested = key.timeframe.as_str();
    let (provider, lane, source, assemble) =
        match (key.market.as_str(), key.index(), requested) {
            ("kr", _, "D" | "W" | "M" | "Y") => (KisOfficialPeriod, Kis, requested, false),
            ("us", true, "Y") if key.consumed_index_year() => (LsOverseasIndex, Ls, "M", true),
            ("us", _, "D" | "W" | "M" | "Y") => (LsOfficialPeriod, Ls, requested, false),
            ("kr", false, _) => (KisStock1m, Kis, "1m", requested != "1m"),
            ("kr", true, "1m" | "5m" | "10m" | "60m") => {
                (KisIndexMinute, Kis, requested, false)
            }
            ("kr", true, _) => (KisIndexMinute, Kis, "1m", true),
            ("us", true, _) => (LsOverseasIndex, Ls, requested, false),
            ("us", false, _) => (LsOverseasMinute, Ls, requested, false),
            // Not in the table: never fall through to a provider lane.
            _ => (SourceProvider::Unsupported, SourceLane::Unsupported, requested, false),
        };
    SourceSpec {
        provider,
        lane,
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

pub(super) fn daily_window(root: &str, request: &Request) -> Result<Option<segments::Snapshot>> {
    // Coverage is clipped to the window it is read through. Read one day past
    // the request so a clipped end beyond request.to proves the verified tail
    // lies strictly after it; the newest verified day keeps its overlap recheck.
    let Some(after) = request.to.succ_opt() else {
        return Ok(None);
    };
    let Some(mut snapshot) = segments::load_window(root, &request.key, request.from, after, true)?
    else {
        return Ok(None);
    };
    let key = &request.key;
    snapshot
        .saved
        .bars
        .retain(|c| provider::bar_date(key, c.ts).is_ok_and(|d| d <= request.to));
    if !snapshot.missing.is_empty()
        || snapshot.saved.pending_before.is_some()
        || snapshot.saved.bars.len() < request.min_bars
        || !snapshot.coverage.iter().any(|c| {
            c.complete && c.from <= request.from && c.to > request.to && c.as_of >= request.as_of
        })
    {
        return Ok(None);
    }
    if finality::applies_storage(&request.key) {
        for row in &snapshot.saved.bars {
            let boundary = finality::storage_settled_at(&request.key, row.ts)
                .context("storage settlement boundary")?;
            if boundary <= request.as_of.timestamp()
                && snapshot
                    .saved
                    .received_at
                    .get(&row.ts)
                    .is_none_or(|at| at.timestamp() < boundary)
            {
                return Ok(None);
            }
        }
    }
    Ok(Some(snapshot))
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
    queued_at: i64,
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
    let mut filter = provider::MinuteWindowFilter::new(Some(root), request);
    snapshot.saved.bars.retain(|c| filter.admits(c.ts));
    if let Some(observation) = &mut snapshot.observation {
        observation.candles.retain(|c| filter.admits(c.ts));
    }
    let Some((observation, before)) = snapshot.desk_minute_evidence(request) else {
        return Ok(Fetch);
    };
    let boundary = request.as_of.timestamp().div_euclid(60) * 60;
    // The observation completed after this request arrived, so the request was
    // queued somewhere upstream (route slot or owner) and may join it. A request
    // that arrived after completion still rechecks its own as_of.
    let queued_behind = observation
        .completed_at
        .is_some_and(|completed| completed >= queued_at);
    if !revalidate
        && before == boundary
        && snapshot.coverage.iter().any(|c| {
            c.complete
                && c.from <= request.from
                && c.to >= request.to
                && (queued_behind || c.as_of >= request.as_of)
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
