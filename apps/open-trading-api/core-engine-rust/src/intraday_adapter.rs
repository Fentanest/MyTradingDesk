//! N16 unknown producer on existing chart routes. Content identities are not
//! capture proof. Missing source/calendar facts stay unavailable; no new broker
//! request, writer, timetable, TTL or positive capability is introduced here.
use crate::{
    intraday_evidence::{Codec, ProducerResult},
    intraday_generation as binding,
};
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use std::{path::Path, sync::OnceLock};

pub fn unavailable(payload: &mut Value, reason: &str) {
    if let Some(o) = payload.as_object_mut() {
        o.remove("intraday_evidence");
        o.insert(
            "intraday_evidence_result".into(),
            serde_json::to_value(ProducerResult {
                error: Some(reason.into()),
                evidence: None,
            })
            .unwrap(),
        );
    }
}
fn codec() -> Result<&'static Codec, &'static str> {
    static CODEC: OnceLock<Result<Codec, &'static str>> = OnceLock::new();
    CODEC
        .get_or_init(|| load_bundle(&crate::calendar_contract::contract_dir()))
        .as_ref()
        .map_err(|e| *e)
}
pub fn load_bundle(dir: &Path) -> Result<Codec, &'static str> {
    use crate::generated_intraday_bundle::*;
    let read = |file: &str, want: &str| -> Result<Vec<u8>, &'static str> {
        let b = std::fs::read(dir.join(file)).map_err(|_| "generation_unavailable:policy")?;
        let got: String = Sha256::digest(&b)
            .iter()
            .map(|b| format!("{b:02x}"))
            .collect();
        if got != want {
            return Err("generation_unavailable:policy");
        };
        Ok(b)
    };
    let schema = read("intraday-evidence-v1.schema.json", SCHEMA_SHA256)?;
    let us = read("us-session-contract.json", US_CONTRACT_SHA256)?;
    let raw = std::fs::read(dir.join("intraday-evidence-policy-v1.json"))
        .or_else(|_| std::fs::read(dir.join("generated/intraday-evidence-policy-v1.json")))
        .map_err(|_| "generation_unavailable:policy")?;
    let policy: Value =
        serde_json::from_slice(&raw).map_err(|_| "generation_unavailable:policy")?;
    if policy["policy"].as_str() != Some(POLICY_GENERATION) {
        return Err("generation_unavailable:policy");
    };
    Codec::new(&schema, &us).map_err(|_| "invalid_producer_context")
}
/// Build all non-response fields first; the temporary descriptor is internal
/// and is never sent. Only the final content-bound object reaches the codec.
pub struct ProducerClock {
    pub as_of: i64,
    pub fetched_at: Option<i64>,
}
pub fn produce(
    codec: &Codec,
    kind: &str,
    identity: Value,
    generation: Value,
    clock: ProducerClock,
    fetch: Value,
    rows: &Value,
) -> ProducerResult {
    let ProducerClock { as_of, fetched_at } = clock;
    for key in ["calendar", "slot_contract", "policy"] {
        if generation[key].as_str().is_none_or(str::is_empty) {
            return ProducerResult {
                error: Some(format!("generation_unavailable:{key}")),
                evidence: None,
            };
        }
    }
    let mut e = json!({"schema_version":1,"capabilities":[],"status":"unavailable","reason":"evidence_not_available","identity":identity,"as_of_ts":as_of,"data_as_of_ts":null,"fetched_at_ts":fetched_at,"fresh_until_ts":null,"retry_after_ts":null,"generation":generation,"observation":null,"fetch":fetch,"slots":[],"proofs":[],"coverage":{"window_complete":false,"verified_prefix_end_ts":null},"truncated":false,"next_from_ts":null});
    let result = binding::rows(rows).and_then(|rows_hash| binding::response(kind, &e, &rows_hash));
    match result {
        Ok(response) => e["generation"]["response"] = json!(response),
        Err(reason) => {
            return ProducerResult {
                error: Some(reason.into()),
                evidence: None,
            }
        }
    }
    let input = json!({"identity":e["identity"],"generation":e["generation"],"as_of_ts":as_of,"fetched_at_ts":fetched_at,"fetch":e["fetch"]});
    codec.unknown(&input)
}
fn install(payload: &mut Value, result: ProducerResult) {
    if let Some(e) = result.evidence {
        payload
            .as_object_mut()
            .unwrap()
            .remove("intraday_evidence_result");
        payload["intraday_evidence"] = e
    } else {
        unavailable(
            payload,
            result
                .error
                .as_deref()
                .unwrap_or("invalid_producer_context"),
        )
    }
}
/// Existing legacy/period paths cannot prove a single normalized source window.
/// This transport result is deliberate support status, not a new chart failure.
pub fn unsupported(payload: &mut Value) {
    unavailable(payload, "range_not_supported")
}
#[cfg(test)]
#[path = "intraday_adapter/tests.rs"]
mod tests;

/// Frozen acquisition facts for the single-day US route. Calendar slots are
/// consulted once before the source leg, never presented as received coverage.
pub struct UsPending {
    snapshot: Option<std::sync::Arc<crate::wts_calendar::LiveSnapshot>>,
    value: Value,
}
pub fn begin_us(
    data_root: &str,
    day: &str,
    days: Option<u32>,
    minutes: Option<u32>,
    as_of: i64,
) -> UsPending {
    let mut pending = UsPending {
        snapshot: None,
        value: json!({"error":"range_not_supported","as_of":as_of}),
    };
    if days != Some(1) || minutes.is_none() {
        return pending;
    }
    let load = || -> anyhow::Result<_> {
        use crate::candle_expectations::{ExpectationEngine, SlotOutcome};
        let date = chrono::NaiveDate::parse_from_str(day, "%Y%m%d")?;
        let snapshot = crate::wts_calendar::load(data_root)?;
        let engine = ExpectationEngine::with_loaded_calendar(
            snapshot.clone(),
            &crate::calendar_contract::contract_dir(),
            snapshot.contract.clone(),
            0,
        )?;
        let mut windows = serde_json::Map::new();
        for session in ["daytime", "premarket", "regular", "after"] {
            if let SlotOutcome::Available {
                slots,
                calendar_proof,
            } = engine.expected_slots(session, date, &format!("{}m", minutes.unwrap()))?
            {
                let from = slots.iter().map(|s| s.ts).min();
                let to = slots.iter().map(|s| s.ts_end).max();
                windows.insert(session.into(),json!({"from":from,"to":to,"calendar":calendar_proof.proof_id,"slot":calendar_proof.candle_slot_contract_sha256}));
            }
        }
        if !snapshot.is_current()? {
            anyhow::bail!("changed")
        }
        Ok((
            snapshot,
            json!({"date":date.to_string(),"as_of":as_of,"windows":windows}),
        ))
    };
    match load() {
        Ok((snapshot, value)) => {
            pending.snapshot = Some(snapshot);
            pending.value = value
        }
        Err(_) => pending.value["error"] = json!("generation_unavailable:calendar"),
    };
    pending
}
impl UsPending {
    pub fn finish(mut self) -> Value {
        if self
            .snapshot
            .as_ref()
            .is_some_and(|s| !s.is_current().unwrap_or(false))
        {
            self.value = json!({"error":"generation_changed"})
        };
        self.value
    }
}
pub fn us_chart(payload: &mut Value, acquired: Option<&Value>) {
    let Some(a) = acquired else {
        unsupported(payload);
        return;
    };
    if let Some(reason) = a["error"].as_str() {
        unavailable(payload, reason);
        return;
    }
    let codec = match codec() {
        Ok(c) => c,
        Err(r) => {
            unavailable(payload, r);
            return;
        }
    };
    let session = payload["session"].as_str().unwrap_or("");
    let w = &a["windows"][session];
    let (Some(from), Some(to)) = (w["from"].as_i64(), w["to"].as_i64()) else {
        unsupported(payload);
        return;
    };
    if from >= to {
        unsupported(payload);
        return;
    }
    // The response resolver has an explicit LS listing axis. A guessed default
    // is removed again by with_exchange_basis before the response is returned.
    let listing = match payload["exchcd"].as_str() {
        Some("82") => "NAS",
        _ => {
            unavailable(payload, "invalid_producer_context");
            return;
        }
    };
    let period = payload["period"].as_str().unwrap_or("");
    if !period.ends_with('m') || payload["bar_labeling"] != "interval_start" {
        unsupported(payload);
        return;
    }
    let identity = json!({"provider":"ls","market":"US","listing_exchange":listing,"symbol":payload["symbol"],"venue":session,"price_basis":"unknown","source_period":period,"label_version":"interval_start.v1","trading_date":a["date"],"from_ts":from,"to_ts":to});
    let generation = json!({"calendar":w["calendar"],"slot_contract":w["slot"],"source":null,"evidence":null,"policy":crate::generated_intraday_bundle::POLICY_GENERATION});
    let outcome = payload["live_leg_outcome"].as_str().unwrap_or("unknown");
    let state = match outcome {
        "skipped" => "not_attempted",
        "error" => "failed",
        "bars" | "no_row" => "returned",
        _ => "unknown",
    };
    let stop = if outcome.is_empty() {
        "unknown"
    } else {
        outcome
    };
    let result = produce(
        codec,
        "us_chart",
        identity,
        generation,
        ProducerClock {
            as_of: a["as_of"].as_i64().unwrap_or(0),
            fetched_at: None,
        },
        json!({"state":state,"stop_reason":stop,"page_chain_hash":null}),
        &payload["candles"],
    );
    install(payload, result)
}
