//! Projection of normalized chart rows. Calendar/source/settlement predicates
//! are adapter inputs; this module cannot grant persistence completeness.
use crate::session_display_candle::DisplayOhlcv;
use serde_json::{json, Value};

pub(crate) enum Observation<T> {
    Complete(T),
    Failed,
    Paused,
}

/// Display/acquisition response plan, independent of provider and session names.
/// Retained means keep the prior internally, not publish it as a fresh result.
pub(crate) enum ObservationPlan<T> {
    Ready(T),
    Retained,
    Paused(Option<T>),
    Empty,
    Superseded,
}

pub(crate) fn observation_plan<T>(
    observation: Observation<T>, current_generation: bool, retained: Option<T>,
) -> ObservationPlan<T> {
    if !current_generation { return ObservationPlan::Superseded; }
    match observation {
        Observation::Complete(value) => ObservationPlan::Ready(value),
        Observation::Paused => ObservationPlan::Paused(retained),
        Observation::Failed if retained.is_some() => ObservationPlan::Retained,
        Observation::Failed => ObservationPlan::Empty,
    }
}

/// Assemble only a display prefix. Adapter metadata supplies source evidence,
/// window, lifetime and reason; normalized rows alone contribute to OHLCV.
pub(crate) fn observed_prefix(
    mut body: Value, fields: Value, complete: bool, time: i64,
    rows: impl IntoIterator<Item = (i64, [f64; 5])>, window: std::ops::Range<i64>,
) -> Value {
    if let Some(fields) = fields.as_object() {
        body.as_object_mut().expect("observation object").extend(fields.clone());
    }
    if complete {
        let mut bar: Option<DisplayOhlcv> = None;
        for (_, [open, high, low, close, volume]) in rows.into_iter().filter(|(ts, _)| window.contains(ts)) {
            if let Some(bar) = &mut bar {
                bar.high = bar.high.max(high);
                bar.low = bar.low.min(low);
                bar.close = close;
                bar.volume += volume;
            } else {
                bar = Some(DisplayOhlcv { time, open, high, low, close, volume });
            }
        }
        if let Some(bar) = bar {
            body["forming_bar"] = json!(bar);
            body["state"] = json!("forming");
        }
    }
    body
}

/// Preserve only observation fields, never identity, lifetime or completeness.
/// A failed refresh leaves its unavailable body intact; a supply pause may show
/// the retained prefix with its original observation window/evidence.
pub(crate) fn observation_response(mut body: Value, plan: ObservationPlan<Value>) -> Result<Value, ()> {
    match plan {
        ObservationPlan::Ready(value) => return Ok(value),
        ObservationPlan::Paused(old) => {
            if let Some(old) = old {
                for field in ["forming_bar", "window_start", "window_end", "data_as_of",
                    "observed_one_minute_count", "evidence_generation", "api_authority_before", "observed_at"] {
                    body[field] = old[field].clone();
                }
                body["reason"] = json!("last_observed_prefix");
            } else {
                body["reason"] = json!("no_observed_prefix");
            }
            body["state"] = json!("supply_paused");
        }
        ObservationPlan::Retained | ObservationPlan::Empty => {}
        ObservationPlan::Superseded => return Err(()),
    }
    Ok(body)
}

pub(crate) struct ChartView<'a, T> {
    pub rows: Vec<&'a T>,
    pub total: usize,
    pub matched: usize,
    pub current: Option<&'a T>,
}

/// Acquisition/display transition only. Apply never grants storage admission,
/// verified continuity or permission to buy. Adapters supply those proofs.
#[derive(Debug, PartialEq, Eq)]
pub(crate) enum Refresh {
    Apply,
    Retain,
    Unavailable,
    Superseded,
}

pub(crate) fn refresh(complete: bool, fresh: bool, current_generation: bool, retain: bool) -> Refresh {
    if !current_generation {
        Refresh::Superseded
    } else if complete && fresh {
        Refresh::Apply
    } else if retain {
        Refresh::Retain
    } else {
        Refresh::Unavailable
    }
}

pub(crate) struct CurrentAuthority<'a, T> {
    pub row: Option<&'a T>,
    pub state: &'static str,
}

/// Current identity comes from the source/calendar predicate, not the last
/// displayed row or a provisional historical row's finality.
pub(crate) fn current_authority<T>(
    rows: &[T], current: impl Fn(&T) -> bool, seeded: impl Fn(&T) -> bool, expected: bool,
) -> CurrentAuthority<'_, T> {
    let row = rows.iter().rev().find(|row| current(row));
    let state = match row {
        Some(row) if seeded(row) => "seeded",
        Some(_) => "present",
        None if expected => "missing_retryable",
        None => "not_expected",
    };
    CurrentAuthority { row, state }
}

#[derive(Debug, PartialEq, Eq)]
pub(crate) enum EmptyState { Rows, Failure, Window, AxisEmpty }

/// One response classification after normalized selection. Source adapters
/// retain their wire wording; partial rows do not hide an acquisition failure.
pub(crate) fn empty_state(count: usize, total: usize, failed: bool, scoped: bool, axis_empty: bool) -> EmptyState {
    if count > 0 { EmptyState::Rows }
    else if failed { EmptyState::Failure }
    else if scoped && total > 0 { EmptyState::Window }
    else if axis_empty { EmptyState::AxisEmpty }
    else { EmptyState::Window }
}

pub(crate) fn project<'a, T>(
    rows: &'a [T],
    include: impl Fn(&T) -> bool,
    current: impl Fn(&T) -> bool,
    limit: usize,
) -> ChartView<'a, T> {
    let current = current_authority(rows, current, |_| false, true).row;
    let mut selected: Vec<_> = rows.iter().filter(|row| include(row)).collect();
    let matched = selected.len();
    if matched > limit {
        selected.drain(..matched - limit);
    }
    ChartView {
        rows: selected,
        total: rows.len(),
        matched,
        current,
    }
}

/// A failed/incomplete refresh preserves the last observation only in the same
/// identity and issued generation. Expiry remains a separate consumer input.
#[derive(Default)]
pub(crate) struct RetainedView<T> {
    identity: String,
    issued: u64,
    value: Option<T>,
}
impl<T> RetainedView<T> {
    pub fn is_current(&self, identity: &str, generation: u64) -> bool {
        self.identity == identity && self.issued == generation
    }
    pub fn issue(&mut self, identity: &str, generation: u64) {
        if generation > self.issued {
            if self.identity != identity {
                self.value = None;
            }
            self.identity = identity.into();
            self.issued = generation;
        }
    }
    pub fn retain(&mut self, identity: &str, generation: u64, value: Option<T>) -> bool {
        if self.identity != identity || self.issued != generation {
            return false;
        }
        if value.is_some() {
            self.value = value;
        }
        true
    }
    pub fn refresh(&mut self, identity: &str, generation: u64, value: Option<T>, complete: bool, fresh: bool) -> Refresh {
        let state = refresh(complete, fresh, self.identity == identity && self.issued == generation,
            self.identity == identity && self.value.is_some());
        if state == Refresh::Apply && value.is_some() {
            self.value = value;
        }
        state
    }
    pub fn current(&self, identity: &str, generation: u64) -> Option<&T> {
        (self.identity == identity && self.issued == generation)
            .then_some(self.value.as_ref())
            .flatten()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn observation_plan_materializes_prefix_pause_and_failure_without_promoting_evidence() {
        let base = json!({"identity":"selected", "state":"unavailable", "forming_bar":null,
            "valid_until":400, "retry_at":400, "completion":null});
        let fields = json!({"window_start":100, "window_end":200, "observed_at":210,
            "data_as_of":null, "evidence_generation":"api:7", "api_authority_before":200,
            "observed_one_minute_count":2, "reason":"api_observed"});
        let rows = [(99, [9.0; 5]), (100, [10.0, 14.0, 9.0, 12.0, 3.0]),
            (160, [12.0, 13.0, 8.0, 11.0, 5.0]), (200, [99.0; 5])];
        let complete = observed_prefix(base.clone(), fields.clone(), true, 50, rows, 100..200);
        let shown = observation_response(base.clone(), observation_plan(
            Observation::Complete(complete.clone()), true, None)).unwrap();
        assert_eq!(shown["forming_bar"], json!({"time":50,"open":10.0,"high":14.0,"low":8.0,"close":11.0,"volume":8.0}));
        assert_eq!(shown["state"], "forming");
        assert!(shown["completion"].is_null());
        let failed = observed_prefix(base.clone(), fields, false, 50, rows, 100..200);
        let plan = observation_plan(Observation::Failed, true, Some(complete.clone()));
        assert!(matches!(plan, ObservationPlan::Retained));
        assert_eq!(observation_response(failed.clone(), plan).unwrap(), failed);
        assert!(failed["forming_bar"].is_null());
        let empty = observed_prefix(base.clone(), json!({}), true, 50, [], 100..200);
        assert_eq!(empty, base, "a completed empty observation cannot invent a bar");
        let mut next = base.clone();
        next["valid_until"] = json!(500);
        let paused = observation_response(next, observation_plan(Observation::Paused, true, Some(complete.clone()))).unwrap();
        assert_eq!(paused["forming_bar"], complete["forming_bar"]);
        assert_eq!(paused["window_end"], 200);
        assert_eq!(paused["observed_at"], 210);
        assert_eq!(paused["valid_until"], 500);
        assert_eq!(paused["state"], "supply_paused");
        assert_eq!(paused["reason"], "last_observed_prefix");
        assert!(paused["completion"].is_null());
        assert!(matches!(observation_plan::<Value>(Observation::Failed, true, None), ObservationPlan::Empty));
        let paused = observation_response(base.clone(), observation_plan(Observation::Paused, true, None)).unwrap();
        assert_eq!(paused["reason"], "no_observed_prefix");
        assert!(paused["forming_bar"].is_null());
        assert!(observation_response(base, observation_plan(Observation::Complete(complete), false, None)).is_err());
    }

    #[test]
    fn normalized_views_keep_scope_current_and_limits_independent() {
        // Same rows from either decoder. Historical provisional != current.
        for (selected, other) in [("J", "NX"), ("regular", "after")] {
            let rows = [
                (100, selected, false),
                (200, other, true),
                (300, selected, false),
            ];
            let view = project(&rows, |r| r.1 == selected, |r| r.2, 1);
            assert_eq!(view.total, 3);
            assert_eq!(view.matched, 2);
            assert_eq!(view.rows, vec![&rows[2]]);
            assert_eq!(view.current, Some(&rows[1])); // authority is not the displayed tail
            assert!(project(&rows, |_| false, |_| false, 1).rows.is_empty());
        }
    }

    #[test]
    fn incomplete_refresh_retains_only_issued_identity() {
        let mut view = RetainedView::<i32>::default();
        view.issue("session-1", 1);
        assert!(view.retain("session-1", 1, Some(10)));
        view.issue("session-1", 2);
        assert!(view.retain("session-1", 2, None));
        assert_eq!(view.current("session-1", 2), Some(&10));
        assert!(!view.retain("session-1", 1, Some(99)));
        view.issue("session-2", 3);
        assert_eq!(view.current("session-2", 3), None);
        assert!(!view.retain("session-1", 2, Some(99)));
    }

    #[test]
    fn observed_view_transition_does_not_promote_expired_or_failed_data() {
        for identity in ["KR:UN:20261105", "US:regular:20261105"] {
            let mut view = RetainedView::<i32>::default();
            view.issue(identity, 1);
            assert_eq!(view.refresh(identity, 1, Some(10), true, true), Refresh::Apply);
            view.issue(identity, 2);
            assert_eq!(view.refresh(identity, 2, Some(99), false, true), Refresh::Retain);
            assert_eq!(view.refresh(identity, 2, Some(99), true, false), Refresh::Retain);
            assert_eq!(view.current(identity, 2), Some(&10));
            assert_eq!(view.refresh(identity, 1, Some(99), true, true), Refresh::Superseded);
            view.issue("next-session", 3);
            assert_eq!(view.refresh("next-session", 3, None, false, true), Refresh::Unavailable);
            assert_eq!(view.current("next-session", 3), None);
        }
        assert_eq!(empty_state(0, 0, true, false, true), EmptyState::Failure);
        assert_eq!(empty_state(0, 0, false, false, true), EmptyState::AxisEmpty);
        assert_eq!(empty_state(0, 1, false, true, true), EmptyState::Window);
        let rows = [(100, "provisional"), (200, "forming")];
        assert_eq!(current_authority(&rows, |r| r.0 == 300, |_| false, true).state, "missing_retryable");
        assert_eq!(current_authority(&rows, |r| r.0 == 200, |_| false, true).state, "present");
        assert_eq!(current_authority(&rows, |_| false, |_| false, false).state, "not_expected");
    }
}
