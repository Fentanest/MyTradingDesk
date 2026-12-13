//! N16-C1 observation lifecycle owned by watch-job control and persistence.
//! Evaluation may propose anchors, but it cannot issue epochs or erase anchors
//! already published by a newer control revision.

use std::sync::atomic::{AtomicU64, Ordering};

use serde_json::{json, Value};
use sha2::{Digest, Sha256};

use std::collections::HashMap;

use super::{WatchBotJobConfig, WatchBotPersistedJob};
use crate::c1_preparation::{
    feed::FirstTrade,
    lifecycle::{Candidate, Event},
    observation::{canonical, digest, source_key},
    requirements::{Checked, Unavailable},
};

const POLICY: &str = "n16-c1:first-valid-trade:v1;effective=max(activation,ceil(received_ns/ms));anchors=fixed;capture=diagnostic;limit=100000";
static EPOCH_SEQUENCE: AtomicU64 = AtomicU64::new(0);

pub(super) fn policy_revision() -> String {
    digest(POLICY.as_bytes())
}

fn requirement_value(config: &WatchBotJobConfig) -> Value {
    let mut value = json!({
        "strategy_id": config.strategy_id,
        "strategy_kind": config.strategy_kind,
        "strategy_name": config.strategy_name,
        "params": config.params,
        "builder_state": config.builder_state,
        "stocks": config.stocks,
        "signal_timeframe": config.signal_timeframe,
        "market_session": config.market_session,
        "benchmark_resolutions": config.benchmark_resolutions,
    });
    // 고정된 전략 스냅샷이 있을 때만 키를 넣어 기존 작업의 revision 은 그대로 둔다.
    if let Some(hash) = &config.strategy_snapshot_sha256 {
        value["strategy_snapshot_sha256"] = json!(hash);
    }
    value
}

pub(super) fn requirements_revision(config: &WatchBotJobConfig) -> String {
    digest(&canonical(&requirement_value(config)))
}

fn new_epoch_id(now_ms: i64) -> String {
    let sequence = EPOCH_SEQUENCE.fetch_add(1, Ordering::SeqCst);
    let mut hasher = Sha256::new();
    hasher.update(now_ms.to_be_bytes());
    hasher.update(std::process::id().to_be_bytes());
    hasher.update(sequence.to_be_bytes());
    hasher.update(
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap_or_default()
            .as_nanos()
            .to_be_bytes(),
    );
    let mut bytes: [u8; 16] = hasher.finalize()[..16]
        .try_into()
        .expect("sha256 prefix is 16 bytes");
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    format!(
        "{:08x}-{:04x}-{:04x}-{:04x}-{:012x}",
        u32::from_be_bytes(bytes[0..4].try_into().unwrap()),
        u16::from_be_bytes(bytes[4..6].try_into().unwrap()),
        u16::from_be_bytes(bytes[6..8].try_into().unwrap()),
        u16::from_be_bytes(bytes[8..10].try_into().unwrap()),
        u64::from_be_bytes([
            0, 0, bytes[10], bytes[11], bytes[12], bytes[13], bytes[14], bytes[15],
        ])
    )
}

fn candidate(job: &WatchBotPersistedJob) -> Candidate {
    Candidate {
        observation_context: job.runtime.observation_context.clone(),
        anchors: job.runtime.observation_anchors.clone().unwrap_or_default(),
    }
}

fn publish(job: &mut WatchBotPersistedJob, candidate: Candidate) {
    job.runtime.observation_context = candidate.observation_context;
    job.runtime.observation_anchors = (!candidate.anchors.is_empty()).then_some(candidate.anchors);
    if job.runtime.observation_context.is_none() {
        job.runtime.observation_sources = None;
    }
}

pub(super) fn explicit_start(
    job: &mut WatchBotPersistedJob,
    was_enabled: bool,
    now_ms: i64,
) -> Result<bool, String> {
    let requirements = requirements_revision(&job.config);
    let mut state = candidate(job);
    let mut changed = state
        .transition(
            Event::ExplicitStart {
                was_enabled,
                accepted: true,
            },
            &new_epoch_id(now_ms),
            now_ms,
            &policy_revision(),
            &requirements,
        )
        .map_err(|error| {
            tracing::warn!(?error, "observation start transition failed");
            "감시 시작 상태를 기록하지 못했습니다".to_string()
        })?;
    if !changed {
        changed = state
            .transition(Event::RequirementsChanged, "", now_ms, "", &requirements)
            .map_err(|error| {
            tracing::warn!(?error, "observation revision transition failed");
            "감시 조건 변경을 기록하지 못했습니다".to_string()
        })?;
    }
    if changed {
        publish(job, state);
        if !was_enabled {
            job.runtime.observation_sources = None;
        }
    }
    Ok(changed)
}

pub(super) fn bootstrap_legacy(
    job: &mut WatchBotPersistedJob,
    now_ms: i64,
) -> Result<bool, String> {
    if !job.config.enabled {
        return Ok(false);
    }
    let requirements = requirements_revision(&job.config);
    let mut state = candidate(job);
    let mut changed = state
        .transition(
            Event::Bootstrap { enabled: true },
            &new_epoch_id(now_ms),
            now_ms,
            &policy_revision(),
            &requirements,
        )
        .map_err(|error| {
            tracing::warn!(?error, "observation bootstrap transition failed");
            "감시 재개 상태를 기록하지 못했습니다".to_string()
        })?;
    if !changed {
        changed = state
            .transition(Event::RequirementsChanged, "", now_ms, "", &requirements)
            .map_err(|error| {
            tracing::warn!(?error, "observation revision transition failed");
            "감시 조건 변경을 기록하지 못했습니다".to_string()
        })?;
    }
    if changed {
        publish(job, state);
    }
    Ok(changed)
}

/// Rebind an existing observation epoch to the requirements produced by an
/// accepted config update. The source anchors remain fixed; cache consumers
/// key their derived values by the updated revision.
pub(super) fn refresh_requirements(job: &mut WatchBotPersistedJob) -> Result<bool, String> {
    let requirements = requirements_revision(&job.config);
    let mut state = candidate(job);
    let changed = state
        .transition(Event::RequirementsChanged, "", 0, "", &requirements)
        .map_err(|error| {
            tracing::warn!(?error, "observation revision transition failed");
            "감시 조건 변경을 기록하지 못했습니다".to_string()
        })?;
    if changed {
        publish(job, state);
    }
    Ok(changed)
}

/// Accept first-trade facts under the current epoch/revision owner. Capacity is
/// evaluated on the exact combined durable payload. A rejected new fact leaves
/// all previously accepted anchors intact and only marks that input unavailable.
pub(super) fn accept_first_trades(
    job: &mut WatchBotPersistedJob,
    facts: &mut HashMap<String, Checked<FirstTrade>>,
) -> bool {
    let Some(context) = job.runtime.observation_context.clone() else {
        for fact in facts.values_mut() {
            *fact = Err(Unavailable::ObservationStartPending);
        }
        return false;
    };
    let mut candidate = candidate(job);
    let mut sources = job.runtime.observation_sources.clone().unwrap_or_default();
    let mut changed = false;
    let mut codes = facts.keys().cloned().collect::<Vec<_>>();
    codes.sort();
    for code in codes {
        let Some(fact) = facts.get_mut(&code) else {
            continue;
        };
        let Ok(first) = fact.as_ref() else {
            continue;
        };
        let key = source_key(&first.identity);
        if candidate.anchors.0.contains_key(&key) {
            continue;
        }
        let mut proposed = candidate.clone();
        match proposed.accept_anchor(
            &context.epoch_id,
            &context.requirements_revision,
            &first.identity,
            first.received_ns,
            first.generation.clone(),
        ) {
            Ok(true) => {
                let mut proposed_sources = sources.clone();
                proposed_sources.insert(key, first.identity.clone());
                let within_combined_cap = serde_json::to_vec(&serde_json::json!({
                    "anchors": proposed.anchors,
                    "sources": proposed_sources,
                }))
                .is_ok_and(|bytes| bytes.len() <= 512 * 1024);
                if within_combined_cap {
                    candidate = proposed;
                    sources = proposed_sources;
                    changed = true;
                } else {
                    *fact = Err(Unavailable::ObservationCapacity);
                }
            }
            Ok(false) => {}
            Err(error) => *fact = Err(error),
        }
    }
    if changed {
        publish(job, candidate);
        job.runtime.observation_sources = Some(sources);
    }
    changed
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn epoch_ids_are_uuid_v4_shaped_and_unique() {
        let first = new_epoch_id(1);
        let second = new_epoch_id(1);
        assert_ne!(first, second);
        assert_eq!(first.len(), 36);
        assert_eq!(&first[14..15], "4");
        assert!(matches!(&first[19..20], "8" | "9" | "a" | "b"));
    }

    #[test]
    fn policy_revision_is_content_hash() {
        assert_eq!(policy_revision().len(), 64);
        assert_eq!(policy_revision(), digest(POLICY.as_bytes()));
    }

    #[test]
    fn accepted_anchor_is_fixed_and_combined_payload_is_owned() {
        let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "config":{"id":"c1","name":"c1","strategy_name":"fixture","enabled":true},
            "runtime":{}
        }))
        .unwrap();
        bootstrap_legacy(&mut job, 1_000).unwrap();
        let identity = crate::c1_preparation::observation::SourceIdentity {
            market: "kospi".into(),
            listing_exchange: "KOSPI".into(),
            symbol: "005930".into(),
            venue: "J".into(),
            tr: "S3_".into(),
            source_period: "1m".into(),
            label: "interval_start.v1".into(),
            price: "trade".into(),
        };
        let mut facts = HashMap::from([(
            "005930".into(),
            Ok(FirstTrade {
                identity: identity.clone(),
                received_ns: 1_000_000_001,
                generation: "g1".into(),
            }),
        )]);
        assert!(accept_first_trades(&mut job, &mut facts));
        let before = job.runtime.observation_anchors.clone();
        facts.insert(
            "005930".into(),
            Ok(FirstTrade {
                identity,
                received_ns: 9_000_000_000,
                generation: "g2".into(),
            }),
        );
        assert!(!accept_first_trades(&mut job, &mut facts));
        assert_eq!(job.runtime.observation_anchors, before);
    }

    #[test]
    fn c1_requirement_change_preserves_epoch_and_fixed_anchors() {
        let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "config":{"id":"c1","name":"c1","strategy_name":"fixture","enabled":true},
            "runtime":{}
        }))
        .unwrap();
        bootstrap_legacy(&mut job, 1_000).unwrap();
        let identity = crate::c1_preparation::observation::SourceIdentity {
            market: "kospi".into(),
            listing_exchange: "KOSPI".into(),
            symbol: "005930".into(),
            venue: "J".into(),
            tr: "S3_".into(),
            source_period: "1m".into(),
            label: "interval_start.v1".into(),
            price: "trade".into(),
        };
        let mut facts = HashMap::from([(
            "005930".into(),
            Ok(FirstTrade {
                identity,
                received_ns: 1_000_000_001,
                generation: "g1".into(),
            }),
        )]);
        assert!(accept_first_trades(&mut job, &mut facts));
        let before_context = job.runtime.observation_context.clone().unwrap();
        let before_anchors = job.runtime.observation_anchors.clone();
        let before_sources = job.runtime.observation_sources.clone();

        job.config.signal_timeframe = "5m".into();
        assert!(refresh_requirements(&mut job).unwrap());
        let after_context = job.runtime.observation_context.clone().unwrap();
        assert_eq!(after_context.epoch_id, before_context.epoch_id);
        assert_eq!(
            after_context.activated_at_ms,
            before_context.activated_at_ms
        );
        assert_ne!(
            after_context.requirements_revision,
            before_context.requirements_revision
        );
        assert_eq!(job.runtime.observation_anchors, before_anchors);
        assert_eq!(job.runtime.observation_sources, before_sources);
        assert!(!refresh_requirements(&mut job).unwrap());
    }
}
