//! C1 consumer facts. Capture labels are diagnostic, not loss-free proof.
//! Anchors never move on reconnect/expiry; metadata absence is not explicit loss.
use super::requirements::{Checked, Unavailable};
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;

pub use super::observation_core::{canonical, digest, source_key, Anchor, SourceIdentity};
#[cfg(test)]
pub use super::observation_core::{
    aggregate_grid, capture_fact, eligible, first_trade_ns, lookup_key, requirements_revision,
    session_values, Observation,
};

pub fn ceil_ns_to_ms(ns: i128) -> Checked<i64> {
    let q = ns.div_euclid(1_000_000);
    let q = q
        .checked_add(i128::from(ns.rem_euclid(1_000_000) != 0))
        .ok_or(Unavailable::InvalidInput)?;
    i64::try_from(q).map_err(|_| Unavailable::InvalidInput)
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Anchors(pub BTreeMap<String, Anchor>);
impl Anchors {
    pub fn is_empty(&self) -> bool {
        self.0.is_empty()
    }

    pub fn accept(
        &mut self,
        identity: &SourceIdentity,
        activated: i64,
        first_ns: i128,
        generation: String,
    ) -> Checked<bool> {
        let k = source_key(identity);
        if self.0.contains_key(&k) {
            return Ok(false);
        }
        let first = ceil_ns_to_ms(first_ns)?;
        let a = Anchor {
            first_valid_received_at_ms: first,
            effective_start_ms: activated.max(first),
            source_generation: generation,
        };
        if self.0.len() >= 2048 {
            return Err(Unavailable::ObservationCapacity);
        }
        let mut next = self.clone();
        next.0.insert(k, a);
        if serde_json::to_vec(&next).unwrap().len() > 512 * 1024 {
            return Err(Unavailable::ObservationCapacity);
        };
        *self = next;
        Ok(true)
    }
}
