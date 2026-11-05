//! Projection of normalized chart rows. Calendar/source/settlement predicates
//! are adapter inputs; this module cannot grant persistence completeness.

pub(crate) struct ChartView<'a, T> {
    pub rows: Vec<&'a T>,
    pub total: usize,
    pub matched: usize,
    pub current: Option<&'a T>,
}

pub(crate) fn project<'a, T>(
    rows: &'a [T],
    include: impl Fn(&T) -> bool,
    current: impl Fn(&T) -> bool,
    limit: usize,
) -> ChartView<'a, T> {
    let current = rows.iter().rev().find(|row| current(row));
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
}
