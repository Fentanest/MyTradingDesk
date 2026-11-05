//! Projection of normalized chart rows. Calendar/source/settlement predicates
//! are adapter inputs; this module cannot grant persistence completeness.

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
