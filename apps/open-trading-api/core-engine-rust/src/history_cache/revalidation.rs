//! Shared history-cache revalidation. Provider observations are never storage proof.
use crate::ls_rest::{OverseasCandle, OverseasChartFetch};
use serde::Serialize;

pub(crate) const CONTRACT: &str = "uc4_periodic_check_v1";
/// 꼬리 한 번의 페이지 상한(= 코어 UC 예산 burst). 넘으면 미연결로 남는다.
pub(crate) const TAIL_MAX_PAGES: u32 = 1;

// Shared exact comparison for stored KIS/LS anchors. A tail's tolerant
// difference counts below describe observations only and cannot admit storage.
pub(super) fn same_anchor(a: &crate::candle::Candle, b: &crate::candle::Candle) -> bool {
    a == b
}

pub(crate) fn boundary_of(fetch: &OverseasChartFetch) -> Option<i64> {
    fetch
        .first_page_requested_at
        .map(|at| at.div_euclid(60) * 60)
}

/// 점검 결과 — 응답 `desk_chart.periodic_check` 로 나간다.
#[derive(Clone, Debug, Serialize, PartialEq)]
pub(crate) struct Check {
    pub contract: &'static str,
    /// `applied` | `skipped` | `prefix_not_connected` | `error` | `full_recompletion`
    pub state: &'static str,
    pub reason: String,
    pub prior_request_generation: Option<u64>,
    pub prior_api_authority_before: Option<i64>,
    pub request_generation: Option<u64>,
    /// 이 응답이 싣는 권위 경계(미적용이면 직전 값 그대로).
    pub api_authority_before: Option<i64>,
    pub boundary_advanced: bool,
    pub pages: u32,
    pub tail_reached_start: Option<i64>,
    pub confirmed_from: Option<i64>,
    pub confirmed_to: Option<i64>,
    pub corrected: Counts,
    /// `B_old..B_new` 사이에서 새로 API 권위가 된 분(행 수).
    pub newly_authoritative_rows: usize,
    pub journal_id: Option<String>,
}

impl Check {
    // Wire adapters supply observation identity; state/reason assembly is shared.
    pub(crate) fn full_recompletion(
        budget_exhausted: bool,
        request_generation: Option<u64>,
        api_authority_before: Option<i64>,
        pages: u32,
    ) -> Self {
        let mut check = Self::not_applied(
            if budget_exhausted { "skipped" } else { "full_recompletion" },
            if budget_exhausted { "chart_validation_budget_exhausted" } else { "no_reusable_prior_observation" },
            None,
            pages,
        );
        check.request_generation = request_generation;
        check.api_authority_before = api_authority_before;
        check
    }

    pub(crate) fn not_applied(
        state: &'static str,
        reason: &str,
        prior: Option<&OverseasChartFetch>,
        pages: u32,
    ) -> Self {
        let before = prior.and_then(boundary_of);
        Self {
            contract: CONTRACT,
            state,
            reason: reason.to_string(),
            prior_request_generation: prior.map(|p| p.request_generation),
            prior_api_authority_before: before,
            request_generation: prior.map(|p| p.request_generation),
            api_authority_before: before,
            boundary_advanced: false,
            pages,
            tail_reached_start: None,
            confirmed_from: None,
            confirmed_to: None,
            corrected: Counts::default(),
            newly_authoritative_rows: 0,
            journal_id: None,
        }
    }
}

#[derive(Clone, Copy, Debug, Default, Serialize, PartialEq, Eq)]
pub(crate) struct Counts {
    pub matched: usize,
    pub price_mismatch: usize,
    pub api_only: usize,
    pub prior_only: usize,
}

impl Counts {
    pub(crate) fn changed(&self) -> bool {
        self.price_mismatch + self.api_only + self.prior_only > 0
    }
}


/// 꼬리 결과의 분류.
#[derive(Debug)]
pub(crate) enum Tail {
    /// 합친 관측과 점검 결과. 호출부가 이 관측으로 응답을 다시 조립한다.
    Connected {
        fetch: Box<OverseasChartFetch>,
        check: Check,
    },
    NotApplied(Check),
}


fn differs(a: &OverseasCandle, b: &OverseasCandle) -> Vec<&'static str> {
    let same = |x: f64, y: f64| (x - y).abs() <= 1e-9 * x.abs().max(y.abs()).max(1.0);
    let mut fields = Vec::new();
    for (name, x, y) in [
        ("open", a.open, b.open),
        ("high", a.high, b.high),
        ("low", a.low, b.low),
        ("close", a.close, b.close),
        ("volume", a.volume, b.volume),
    ] {
        if !same(x, y) {
            fields.push(name);
        }
    }
    fields
}

/// 직전 API 관측과 꼬리를 판정·병합한다(순수). `tail` 은 `since = boundary_of(prior)`
/// 로 받은 결과다.
fn splice(prior: &OverseasChartFetch, tail: OverseasChartFetch, minutes: u32) -> Tail {
    let Some(before) = boundary_of(prior) else {
        return Tail::NotApplied(Check::not_applied(
            "error",
            "prior_boundary_missing",
            Some(prior),
            tail.pages,
        ));
    };
    // Even a later well-formed row or an end signal cannot prove a range that
    // also contained a malformed row. Preserve the prior display and boundary.
    if tail.parse_errors > 0 {
        return Tail::NotApplied(Check::not_applied(
            "error", "tail_parse_failed", Some(prior), tail.pages,
        ));
    }
    let full_listing = tail.end_signal.is_some() && !tail.truncated;
    if !tail.reached_floor && !full_listing {
        let mut check = Check::not_applied(
            "prefix_not_connected",
            "tail_continuation_remaining",
            Some(prior),
            tail.pages,
        );
        check.tail_reached_start = tail.candles.iter().map(|c| c.ts).min();
        return Tail::NotApplied(check);
    }
    let Some(after) = boundary_of(&tail) else {
        return Tail::NotApplied(Check::not_applied(
            "error",
            "tail_boundary_missing",
            Some(prior),
            tail.pages,
        ));
    };
    if after < before {
        // A tail requested before the prior's first page cannot move time back.
        return Tail::NotApplied(Check::not_applied(
            "error",
            "tail_older_than_prior",
            Some(prior),
            tail.pages,
        ));
    }
    let tail_min = tail.candles.iter().map(|c| c.ts).min();
    // Confirmed range: the whole listing when the provider ended it, otherwise
    // from the earliest re-observed row. Prior rows before it stay untouched.
    let from = if full_listing {
        i64::MIN
    } else {
        tail_min.unwrap_or(before)
    };
    let bar_end = |ts: i64| ts.saturating_add(i64::from(minutes) * 60);
    let prior_in: std::collections::BTreeMap<i64, &OverseasCandle> = prior
        .candles
        .iter()
        .filter(|c| c.ts >= from && bar_end(c.ts) <= before)
        .map(|c| (c.ts, c))
        .collect();
    let tail_in: std::collections::BTreeMap<i64, &OverseasCandle> = tail
        .candles
        .iter()
        .filter(|c| c.ts >= from && bar_end(c.ts) <= before)
        .map(|c| (c.ts, c))
        .collect();
    let mut counts = Counts::default();
    for (ts, api) in &tail_in {
        match prior_in.get(ts) {
            Some(old) => {
                let fields = differs(api, old);
                if fields.is_empty() {
                    counts.matched += 1;
                } else {
                    counts.price_mismatch += 1;
                }
            }
            None => {
                counts.api_only += 1;
            }
        }
    }
    for ts in prior_in.keys() {
        if !tail_in.contains_key(ts) {
            counts.prior_only += 1;
        }
    }
    let newly = tail
        .candles
        .iter()
        .filter(|c| {
            let end = bar_end(c.ts);
            before < end && end <= after
        })
        .count();
    let pages = tail.pages;
    let fetch = if full_listing {
        tail
    } else {
        let mut merged = prior.clone();
        merged.candles = prior
            .candles
            .iter()
            .filter(|c| c.ts < from)
            .cloned()
            .chain(tail.candles.iter().cloned())
            .collect();
        merged.candles.sort_by_key(|c| c.ts);
        merged.candles.dedup_by_key(|c| c.ts);
        merged.request_generation = tail.request_generation;
        merged.first_page_requested_at = tail.first_page_requested_at;
        merged.completed_at = tail.completed_at;
        merged.parse_errors = prior.parse_errors + tail.parse_errors;
        merged.pages = tail.pages;
        merged.genuine_empty = merged.candles.is_empty() && prior.genuine_empty;
        merged
    };
    let check = Check {
        contract: CONTRACT,
        state: "applied",
        reason: if counts.changed() {
            "corrected".into()
        } else {
            "unchanged".into()
        },
        prior_request_generation: Some(prior.request_generation),
        prior_api_authority_before: Some(before),
        request_generation: Some(fetch.request_generation),
        api_authority_before: Some(after),
        boundary_advanced: after > before,
        pages,
        tail_reached_start: tail_min,
        confirmed_from: tail_min.map(|t| if full_listing { t.min(before) } else { t }),
        confirmed_to: Some(after),
        corrected: counts,
        newly_authoritative_rows: newly,
        journal_id: None,
    };
    Tail::Connected {
        fetch: Box::new(fetch),
        check,
    }
}




// Only verified disk evidence authorizes a tail. That same prior remains
// available after a process restart, without a separate in-memory authority.
pub(super) async fn acquire<P: super::provider::Provider>(
    request: &super::Request,
    provider: &mut P,
    calls: &mut usize,
    periodic: bool,
    tail: Option<(Box<OverseasChartFetch>, [super::Candle; super::PLANNING_ANCHORS])>,
) -> Result<(super::provider::Batch, Option<Check>), super::provider::Failure> {
    let Some((prior, anchors)) = tail else {
        let batch = Box::pin(provider.fetch(request, calls)).await?;
        let check = periodic.then(|| Check::full_recompletion(
            false,
            batch.observation.as_ref().map(|fetch| fetch.request_generation),
            batch.observation.as_ref().and_then(boundary_of),
            *calls as u32,
        ));
        return Ok((batch, check));
    };

    let minutes = crate::candle_time::minute_ncnt(&request.key.timeframe)
        .ok_or_else(super::provider::Failure::invalid)?;
    let mut batch = match Box::pin(provider.fetch_tail(request, calls, anchors[1].ts)).await {
        Ok(batch) => batch,
        Err(failure) => super::provider::Batch { failure: Some(failure), ..Default::default() },
    };
    let observed = batch.observation.take();
    let outcome = if let Some(failure) = &batch.failure {
        Tail::NotApplied(Check::not_applied("error", failure.reason, Some(&prior), *calls as u32))
    } else if batch.damaged_rows {
        Tail::NotApplied(Check::not_applied("error", "tail_parse_failed", Some(&prior), *calls as u32))
    } else if let Some(observed) = observed {
        if batch.rights_changed || anchors.iter().any(|old| {
            batch.bars.get(&old.ts).is_some_and(|new| !same_anchor(old, new))
        }) {
            Tail::NotApplied(Check::not_applied("prefix_not_connected", "tail_overlap_changed", Some(&prior), *calls as u32))
        } else if batch.pending_before.is_some() || anchors.iter().any(|old| {
            !batch.bars.contains_key(&old.ts) || !batch.row_received.contains_key(&old.ts)
        }) {
            Tail::NotApplied(Check::not_applied("prefix_not_connected", "tail_overlap_unverified", Some(&prior), *calls as u32))
        } else {
            splice(&prior, observed, minutes)
        }
    } else {
        Tail::NotApplied(Check::not_applied("error", "tail_fetch_failed", Some(&prior), *calls as u32))
    };
    let check = match outcome {
        Tail::Connected { fetch, check } => {
            batch.observation = Some(*fetch);
            check
        }
        Tail::NotApplied(check) => {
            // Keep actual received rows for partial display, with the older
            // authority explicitly retained and no new completion evidence.
            batch.pending_before.get_or_insert(request.to);
            batch.observation = Some(*prior);
            check
        }
    };
    Ok((batch, Some(check)))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::ls_rest::EndSignal;

    const B0: i64 = 1_789_133_400; // 2026-09-09 09:30 ET (13:30Z)

    fn bar(ts: i64, close: f64) -> OverseasCandle {
        OverseasCandle {
            ts,
            open: close,
            high: close + 1.0,
            low: close - 1.0,
            close,
            volume: 5.0,
            amount: 0.0,
            local_date: "20260909".into(),
            local_time: String::new(),
            session: Some("regular"),
            trading_date: "2026-09-09".into(),
        }
    }

    fn prior() -> OverseasChartFetch {
        OverseasChartFetch {
            tr: "g3203".into(),
            request_generation: 10,
            first_page_requested_at: Some(B0 + 10 * 60 + 17),
            completed_at: Some(B0 + 10 * 60 + 20),
            requested_start_date: "20260902".into(),
            end_signal: Some(EndSignal::TrContN),
            // prior API authority: minutes 0..10 (the 10th minute was forming)
            candles: (0..11).map(|m| bar(B0 + m * 60, 100.0 + m as f64)).collect(),
            ..Default::default()
        }
    }

    fn tail(first_page: i64, rows: Vec<OverseasCandle>, reached: bool) -> OverseasChartFetch {
        OverseasChartFetch {
            tr: "g3203".into(),
            request_generation: 20,
            first_page_requested_at: Some(first_page),
            completed_at: Some(first_page + 2),
            requested_start_date: "20260902".into(),
            reached_floor: reached,
            truncated: !reached,
            pages: 1,
            candles: rows,
            ..Default::default()
        }
    }

    #[test]
    fn full_recompletion_preserves_unknown_boundary_and_budget_skip() {
        let unknown = Check::full_recompletion(false, None, None, 2);
        assert_eq!(unknown.state, "full_recompletion");
        assert_eq!(unknown.reason, "no_reusable_prior_observation");
        assert_eq!(unknown.api_authority_before, None);
        let skipped = Check::full_recompletion(true, Some(7), Some(120), 0);
        assert_eq!(skipped.state, "skipped");
        assert_eq!(skipped.reason, "chart_validation_budget_exhausted");
        assert_eq!(skipped.request_generation, Some(7));
        assert_eq!(skipped.api_authority_before, Some(120));
        assert!(!skipped.boundary_advanced);
        assert_eq!(skipped.confirmed_from, None);
    }

    #[test]
    fn uc4_connected_tail_corrects_only_the_confirmed_range_and_advances_boundary() {
        let p = prior();
        let before = boundary_of(&p).unwrap();
        assert_eq!(before, B0 + 600);
        // Tail re-observes minutes 7..13 (first page three minutes later): minute 8
        // was revised by the provider, minute 9 disappeared, minute 10 (socket
        // era, never API authority) is now API authority.
        let mut rows: Vec<_> = (7..14).filter(|m| *m != 9).map(|m| bar(B0 + m * 60, 100.0 + m as f64)).collect();
        rows[1].close = 999.0;
        let Tail::Connected { fetch, check } =
            splice(&p, tail(B0 + 13 * 60 + 5, rows, true), 1)
        else {
            panic!("connected");
        };
        assert_eq!(check.state, "applied");
        assert_eq!(check.reason, "corrected");
        assert_eq!(check.api_authority_before, Some(B0 + 13 * 60));
        assert!(check.boundary_advanced);
        assert_eq!(check.confirmed_from, Some(B0 + 7 * 60));
        assert_eq!(
            check.corrected,
            Counts { matched: 1, price_mismatch: 1, api_only: 0, prior_only: 1 }
        );
        assert_eq!(check.newly_authoritative_rows, 3); // minutes 10, 11, 12
        // Rows before the confirmed range are the prior's, untouched.
        assert_eq!(fetch.candles.iter().filter(|c| c.ts < B0 + 7 * 60).count(), 7);
        assert!(fetch.candles.iter().all(|c| c.ts != B0 + 9 * 60));
        assert_eq!(fetch.candles.iter().find(|c| c.ts == B0 + 8 * 60).unwrap().close, 999.0);
        // D1 inputs: the combined observation keeps the prior's range and end.
        assert_eq!(fetch.requested_start_date, "20260902");
        assert_eq!(fetch.end_signal, Some(EndSignal::TrContN));
        assert_eq!(fetch.request_generation, 20);
        assert_eq!(boundary_of(&fetch), Some(B0 + 13 * 60));
    }

    #[test]
    fn s1_hour_enters_authority_at_period_end() {
        let hour = B0 - 30 * 60; // 09:00 ET
        let previous = bar(hour - 3600, 100.);
        let prior = tail(B0, vec![previous.clone(), bar(hour, 101.)], true);
        let at_0945 = tail(hour + 45 * 60, vec![previous.clone(), bar(hour, 102.)], true);
        let Tail::Connected { fetch, check } = splice(&prior, at_0945, 60) else {
            panic!("09:45 tail did not connect");
        };
        assert_eq!(check.corrected, Counts { matched: 1, ..Default::default() });
        assert_eq!(check.newly_authoritative_rows, 0);
        assert_eq!(fetch.candles.last().unwrap().close, 102.);

        let close = hour + 3600;
        let at_1000 = tail(close, vec![previous.clone(), bar(hour, 103.), bar(close, 104.)], true);
        let Tail::Connected { fetch, check } = splice(&fetch, at_1000, 60) else {
            panic!("10:00 tail did not connect");
        };
        assert_eq!(check.corrected, Counts { matched: 1, ..Default::default() });
        assert_eq!(check.newly_authoritative_rows, 1);
        assert_eq!(check.api_authority_before, Some(close));

        let next = tail(close + 60, vec![previous, bar(hour, 105.), bar(close, 106.)], true);
        let Tail::Connected { check, .. } = splice(&fetch, next, 60) else {
            panic!("10:01 tail did not connect");
        };
        assert_eq!(check.corrected, Counts { matched: 1, price_mismatch: 1, ..Default::default() });
        assert_eq!(check.newly_authoritative_rows, 0);
    }

    #[test]
    fn uc4_unchanged_tail_advances_boundary_without_findings() {
        let p = prior();
        let rows: Vec<_> = (8..12).map(|m| bar(B0 + m * 60, 100.0 + m as f64)).collect();
        let Tail::Connected { check, fetch } = splice(&p, tail(B0 + 12 * 60 + 1, rows, true), 1) else {
            panic!("connected");
        };
        assert_eq!(check.reason, "unchanged");
        assert!(!check.corrected.changed());
        assert_eq!(check.corrected.matched, 2);
        assert_eq!(fetch.candles.len(), 12);
    }

    #[test]
    fn uc4_unconnected_tail_keeps_prior_boundary_and_values() {
        let p = prior();
        // One page whose earliest start (minute 11) is after the prior
        // boundary (minute 10) and the provider still had more pages.
        let rows: Vec<_> = (11..14).map(|m| bar(B0 + m * 60, 1.0)).collect();
        let Tail::NotApplied(check) = splice(&p, tail(B0 + 14 * 60, rows, false), 1) else {
            panic!("not connected");
        };
        assert_eq!(check.state, "prefix_not_connected");
        assert_eq!(check.reason, "tail_continuation_remaining");
        assert_eq!(check.api_authority_before, Some(B0 + 600));
        assert!(!check.boundary_advanced);
        assert_eq!(check.request_generation, Some(10));
        assert_eq!(check.tail_reached_start, Some(B0 + 11 * 60));
    }

    #[test]
    fn uc4_malformed_tail_never_deletes_prior_rows_or_advances_boundary() {
        let p = prior();
        for end_signal in [None, Some(EndSignal::TrContN)] {
            let mut t = tail(B0 + 13 * 60, (7..14).filter(|m| *m != 8)
                .map(|m| bar(B0 + m * 60, 100.0 + m as f64)).collect(), true);
            t.parse_errors = 1; // The missing minute 8 row failed to parse.
            t.end_signal = end_signal;
            let Tail::NotApplied(check) = splice(&p, t, 1) else { panic!("malformed tail applied"); };
            assert_eq!(check.state, "error");
            assert_eq!(check.reason, "tail_parse_failed");
            assert_eq!(check.api_authority_before, boundary_of(&p));
            assert!(!check.boundary_advanced);
            assert_eq!(check.corrected.prior_only, 0);
            assert!(check.journal_id.is_none());
        }
    }

    #[test]
    fn uc4_full_listing_tail_is_a_full_observation() {
        let p = prior();
        let mut t = tail(B0 + 12 * 60, (0..12).map(|m| bar(B0 + m * 60, 100.0 + m as f64)).collect(), false);
        t.truncated = false;
        t.end_signal = Some(EndSignal::TrContN);
        let Tail::Connected { fetch, check, .. } = splice(&p, t, 1) else {
            panic!("connected");
        };
        assert_eq!(check.corrected.matched, 10);
        assert_eq!(fetch.candles.len(), 12);
        assert_eq!(fetch.request_generation, 20);
    }

    #[test]
    fn uc4_older_tail_never_moves_the_boundary_back() {
        let p = prior();
        let Tail::NotApplied(check) = splice(&p, tail(B0 + 60, vec![bar(B0, 1.0)], true), 1) else {
            panic!("rejected");
        };
        assert_eq!(check.reason, "tail_older_than_prior");
        assert_eq!(check.api_authority_before, Some(B0 + 600));
    }
    #[test]
    fn uc4_volume_only_tail_counts_price_mismatch() {
        let p = prior();
        let mut rows: Vec<_> = (9..12).map(|m| bar(B0 + m * 60, 100.0 + m as f64)).collect();
        rows[0].volume = 77.0;
        let t = tail(B0 + 12 * 60, rows, true);
        let Tail::Connected { check, .. } = splice(&p, t, 1) else {
            panic!();
        };
        assert_eq!(check.corrected.price_mismatch, 1);
    }


}
