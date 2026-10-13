//! N17 writer-receipt file adapter.
//!
//! This module owns the versioned two-file parsing and fixture decision table.
//! C1 consumes the public receipt through the read-only shared mount. N15 may
//! reuse the exported current-authority result later; allocator tokens and
//! Redis fencing remain N17-only.
//! W-A1 ④-b classifies all consumed bars from one snapshot, preserves failure
//! owner/sink identity, and carries the accepted cursor for the process lifetime.
use chrono::{DateTime, Duration, Utc};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{Mutex, OnceLock};

pub(crate) const EXPECTED_N17_CONTRACT_SHA256: Option<&str> =
    Some("0d9764263652fe07389ec520495172ea65637095b7231b7c4e1d80d2de83ffee");
const RECEIPT_ENVELOPE: &str = "writer-receipt.json";
const RECEIPT_BODY: &str = "writer-receipt.body.json";
const MAX_AGE_SECONDS: i64 = 120;
pub(crate) const N17_WRITER_RECEIPT_ROOT: &str = "/app/data/shared/writer-authority";

#[derive(Clone, Debug, Deserialize, Serialize)]
pub(crate) struct WriterReceipt {
    pub schema_version: u32,
    pub producer_revision: String,
    pub shared_file_sha256: Option<String>,
    pub source_kind: String,
    pub stream_generation: Option<String>,
    pub store_revision: Option<u64>,
    pub whole_byte_count: Option<u64>,
}

#[derive(Clone, Debug, Deserialize, Serialize)]
pub(crate) struct WriterReceiptEnvelope {
    pub receipt: WriterReceipt,
    pub outcome: String,
    pub body_file: Option<String>,
    pub contract_sha256: Option<String>,
    pub authority_epoch_id: Option<String>,
    pub publisher_boot_id: Option<String>,
    pub heartbeat_at: Option<String>,
}

#[derive(Clone, Debug, Deserialize)]
struct WriterSink {
    provider: String,
    market: String,
    listing_exchange: String,
    symbol: String,
    feed_axis: String,
    tr: String,
    channel: String,
}

impl WriterSink {
    fn same(&self, other: &EvidenceSink) -> bool {
        (other.provider.is_empty() || self.provider == other.provider)
            && (other.market.is_empty() || self.market == other.market)
            && (other.listing_exchange.is_empty()
                || self.listing_exchange == other.listing_exchange)
            && self.symbol == other.symbol
            && (other.feed_axis.is_empty() || self.feed_axis == other.feed_axis)
            && (other.tr.is_empty() || self.tr == other.tr)
            && (other.channel.is_empty() || self.channel == other.channel)
    }
}

#[derive(Clone, Debug, Deserialize)]
struct EpochRecord {
    epoch_id: String,
    previous_epoch_id: Option<String>,
}

#[derive(Clone, Debug, Deserialize)]
struct OwnerRecord {
    owner_id: String,
    authority_epoch_id: String,
    bound: bool,
    process_boot_id: Option<String>,
    shard_id: Option<u64>,
    socket_generation: Option<u64>,
    registration_revision: Option<u64>,
    sink: WriterSink,
}

#[derive(Clone, Debug, Deserialize)]
struct FlushRecord {
    owner_id: String,
    sink: WriterSink,
    bucket_ts: i64,
    o: f64,
    h: f64,
    l: f64,
    c: f64,
    v: f64,
    origin: String,
    flush_seq: u64,
    publication_revision: u64,
    outcome: String,
}

#[derive(Clone, Debug, Deserialize)]
struct FailureRecord {
    owner_id: String,
    stage: String,
    bucket_from: i64,
    bucket_to: i64,
    outcome: String,
    observe_applied: Option<bool>,
}

#[derive(Clone, Debug, Deserialize)]
struct RevisionRange {
    from_revision: u64,
    #[serde(default)]
    to_revision: Option<u64>,
}

impl RevisionRange {
    fn contains(&self, revision: u64) -> bool {
        revision >= self.from_revision && revision <= self.to_revision.unwrap_or(u64::MAX)
    }
}

#[derive(Clone, Debug, Deserialize)]
struct BootTransition {
    last_published_revision: Option<u64>,
    first_revision_of_this_boot: u64,
}

#[derive(Clone, Debug, Deserialize)]
struct WriterReceiptBody {
    schema_version: u32,
    producer_revision: String,
    authority_epoch_id: String,
    publication_revision: u64,
    retained_from_revision: Option<u64>,
    boot_transition: Option<BootTransition>,
    epoch_history: Vec<EpochRecord>,
    owners: Vec<OwnerRecord>,
    flushes: Vec<FlushRecord>,
    failures: Vec<FailureRecord>,
    #[serde(default)]
    truncated_ranges: Vec<RevisionRange>,
    log_truncated: Option<RevisionRange>,
    backlog_truncated: Option<RevisionRange>,
    backlog_overflow: Option<RevisionRange>,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) enum ReceiptUnavailable {
    N17AuthorityNotAdopted,
    MissingAuthority,
    OldProducer,
    UnsupportedIndexAnchor,
    PartialCapture,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) enum ReceiptEvidenceState {
    ReceiptBacked,
    ReceiptBackedGenerated,
    StoreFailure,
    RetiredFenced,
    AuthorityUnverified,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct AcceptedCursor {
    pub epoch_id: String,
    pub revision: u64,
}

#[cfg(test)]
#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct ConsumedReceipt {
    pub stream_generation: String,
    pub store_revision: u64,
    pub state: ReceiptEvidenceState,
    pub cursor: AcceptedCursor,
    pub current_authority_verified: bool,
    pub explicit_failures: Vec<ReceiptFailureWindow>,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct ConsumedReceiptBatch {
    pub stream_generation: String,
    pub store_revision: u64,
    pub states: Vec<ReceiptEvidenceState>,
    /// Per-bar collector identity resolved from the immutable owner table.
    /// Socket generations are shard-local, so shard_id is part of the key.
    pub collection_generations: Vec<Option<String>>,
    pub cursor: AcceptedCursor,
    pub current_authority_verified: bool,
    pub explicit_failures: Vec<ReceiptFailureWindow>,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct ReceiptFailureWindow {
    pub owner_id: String,
    pub sink: EvidenceSink,
    pub bucket_from: i64,
    pub bucket_to: i64,
    pub state: ReceiptEvidenceState,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct EvidenceSink {
    pub provider: String,
    pub market: String,
    pub listing_exchange: String,
    pub symbol: String,
    pub feed_axis: String,
    pub tr: String,
    pub channel: String,
}

impl EvidenceSink {
    pub(crate) fn accepts(&self, other: &EvidenceSink) -> bool {
        (other.provider.is_empty() || self.provider == other.provider)
            && (other.market.is_empty() || self.market == other.market)
            && (other.listing_exchange.is_empty()
                || self.listing_exchange == other.listing_exchange)
            && self.symbol == other.symbol
            && (other.feed_axis.is_empty() || self.feed_axis == other.feed_axis)
            && (other.tr.is_empty() || self.tr == other.tr)
            && (other.channel.is_empty() || self.channel == other.channel)
    }
}

impl From<&WriterSink> for EvidenceSink {
    fn from(sink: &WriterSink) -> Self {
        Self {
            provider: sink.provider.clone(),
            market: sink.market.clone(),
            listing_exchange: sink.listing_exchange.clone(),
            symbol: sink.symbol.clone(),
            feed_axis: sink.feed_axis.clone(),
            tr: sink.tr.clone(),
            channel: sink.channel.clone(),
        }
    }
}

#[derive(Clone, Debug)]
pub(crate) struct EvidenceBar {
    pub owner_id: String,
    pub flush_seq: u64,
    pub sink: EvidenceSink,
    pub bucket_ts: i64,
    pub o: f64,
    pub h: f64,
    pub l: f64,
    pub c: f64,
    pub v: f64,
    pub origin: String,
}

#[derive(Default)]
struct RuntimeReceiptConsumer {
    cursor: Option<AcceptedCursor>,
}

impl RuntimeReceiptConsumer {
    fn consume(
        &mut self,
        root: &Path,
        expected_contract: Option<&str>,
        now: DateTime<Utc>,
        bars: &[EvidenceBar],
    ) -> Result<ConsumedReceiptBatch, ReceiptUnavailable> {
        let consumed = consume_writer_receipt_files_batch(
            root,
            expected_contract,
            now,
            self.cursor.as_ref(),
            bars,
        )?;
        self.cursor = Some(consumed.cursor.clone());
        Ok(consumed)
    }
}

static RUNTIME_RECEIPT_CONSUMER: OnceLock<Mutex<RuntimeReceiptConsumer>> = OnceLock::new();

/// Read one immutable envelope/body snapshot and classify every bar against it.
/// The accepted cursor belongs to the process-lifetime consumer, not to an
/// individual symbol or HTTP response.
pub(crate) fn consume_runtime_writer_receipt_batch(
    now: DateTime<Utc>,
    bars: &[EvidenceBar],
) -> Result<ConsumedReceiptBatch, ReceiptUnavailable> {
    let consumer =
        RUNTIME_RECEIPT_CONSUMER.get_or_init(|| Mutex::new(RuntimeReceiptConsumer::default()));
    let mut consumer = consumer
        .lock()
        .unwrap_or_else(|poisoned| poisoned.into_inner());
    consumer.consume(
        Path::new(N17_WRITER_RECEIPT_ROOT),
        EXPECTED_N17_CONTRACT_SHA256,
        now,
        bars,
    )
}

fn digest(bytes: &[u8]) -> String {
    hex::encode(Sha256::digest(bytes))
}

fn body_path(root: &Path, envelope: &WriterReceiptEnvelope) -> Result<PathBuf, ReceiptUnavailable> {
    match envelope.body_file.as_deref() {
        Some(RECEIPT_BODY) => Ok(root.join(RECEIPT_BODY)),
        _ => Err(ReceiptUnavailable::MissingAuthority),
    }
}

fn old_producer(envelope: &WriterReceiptEnvelope, expected_contract: &str) -> bool {
    envelope.receipt.schema_version != 1
        || envelope.receipt.producer_revision.trim().is_empty()
        || envelope.receipt.producer_revision == "unversioned"
        || envelope.contract_sha256.as_deref() != Some(expected_contract)
        || envelope.outcome == "rejected_retired"
}

fn epoch_transition_valid(previous: &AcceptedCursor, body: &WriterReceiptBody) -> bool {
    if previous.epoch_id == body.authority_epoch_id {
        return body.publication_revision >= previous.revision;
    }
    if body
        .epoch_history
        .windows(2)
        .any(|pair| pair[1].previous_epoch_id.as_deref() != Some(pair[0].epoch_id.as_str()))
    {
        return false;
    }
    let mut current = body.authority_epoch_id.as_str();
    for _ in 0..body.epoch_history.len() {
        if current == previous.epoch_id {
            return true;
        }
        let Some(record) = body
            .epoch_history
            .iter()
            .find(|entry| entry.epoch_id == current)
        else {
            return false;
        };
        let Some(parent) = record.previous_epoch_id.as_deref() else {
            return false;
        };
        current = parent;
    }
    false
}

fn revision_is_uncertain(body: &WriterReceiptBody, revision: u64) -> bool {
    if body
        .retained_from_revision
        .is_some_and(|retained| revision < retained)
    {
        return true;
    }
    for marker in &body.truncated_ranges {
        if marker.contains(revision) {
            return true;
        }
    }
    for marker in [
        body.log_truncated.as_ref(),
        body.backlog_truncated.as_ref(),
        body.backlog_overflow.as_ref(),
    ]
    .into_iter()
    .flatten()
    {
        if marker.contains(revision) {
            return true;
        }
    }
    if let Some(transition) = &body.boot_transition {
        let start = transition
            .last_published_revision
            .unwrap_or(0)
            .saturating_add(1);
        if revision >= start && revision <= transition.first_revision_of_this_boot {
            return true;
        }
    }
    false
}

fn evidence_state(body: &WriterReceiptBody, bar: Option<&EvidenceBar>) -> ReceiptEvidenceState {
    let Some(bar) = bar else {
        return ReceiptEvidenceState::AuthorityUnverified;
    };
    let mut failure_state = None;
    for failure in body.failures.iter().filter(|failure| {
        failure.owner_id == bar.owner_id
            && bar.bucket_ts >= failure.bucket_from
            && bar.bucket_ts <= failure.bucket_to
    }) {
        let candidate = match (failure.stage.as_str(), failure.outcome.as_str()) {
            ("tick_commit", "commit_unknown" | "authority_unavailable")
                if failure.observe_applied == Some(false) =>
            {
                ReceiptEvidenceState::StoreFailure
            }
            ("flush", "authority_unavailable") => ReceiptEvidenceState::StoreFailure,
            (_, "rejected_retired") => ReceiptEvidenceState::RetiredFenced,
            _ => ReceiptEvidenceState::AuthorityUnverified,
        };
        let priority = |state: &ReceiptEvidenceState| match state {
            ReceiptEvidenceState::StoreFailure => 3,
            ReceiptEvidenceState::RetiredFenced => 2,
            _ => 1,
        };
        if failure_state
            .as_ref()
            .is_none_or(|current| priority(&candidate) > priority(current))
        {
            failure_state = Some(candidate);
        }
    }
    if let Some(state) = failure_state {
        return state;
    }
    let Some(owner) = body
        .owners
        .iter()
        .find(|owner| owner.owner_id == bar.owner_id)
    else {
        return ReceiptEvidenceState::AuthorityUnverified;
    };
    if !owner.bound
        || owner
            .process_boot_id
            .as_deref()
            .unwrap_or_default()
            .is_empty()
        || owner.shard_id.is_none()
        || owner.socket_generation.unwrap_or(0) == 0
        || owner.registration_revision.unwrap_or(0) == 0
        || !body
            .epoch_history
            .iter()
            .any(|epoch| epoch.epoch_id == owner.authority_epoch_id)
    {
        return ReceiptEvidenceState::AuthorityUnverified;
    }
    let Some(flush) = body.flushes.iter().rev().find(|flush| {
        flush.owner_id == bar.owner_id
            && flush.flush_seq == bar.flush_seq
            && flush.bucket_ts == bar.bucket_ts
            && flush.sink.same(&bar.sink)
    }) else {
        return ReceiptEvidenceState::AuthorityUnverified;
    };
    if revision_is_uncertain(body, flush.publication_revision)
        || flush.outcome != "accepted"
        || flush.o != bar.o
        || flush.h != bar.h
        || flush.l != bar.l
        || flush.c != bar.c
        || flush.v != bar.v
        || flush.origin != bar.origin
    {
        return ReceiptEvidenceState::AuthorityUnverified;
    }
    if flush.origin == "observed" {
        ReceiptEvidenceState::ReceiptBacked
    } else {
        ReceiptEvidenceState::ReceiptBackedGenerated
    }
}

fn collection_generation(body: &WriterReceiptBody, bar: &EvidenceBar) -> Option<String> {
    let owner = body
        .owners
        .iter()
        .find(|owner| owner.owner_id == bar.owner_id && owner.sink.same(&bar.sink))?;
    let boot = owner.process_boot_id.as_deref()?.trim();
    let shard = owner.shard_id?;
    let socket = owner.socket_generation?;
    if boot.is_empty() || socket == 0 {
        return None;
    }
    Some(format!("{boot}/{shard}/{socket}"))
}

fn failure_state(failure: &FailureRecord) -> ReceiptEvidenceState {
    match (failure.stage.as_str(), failure.outcome.as_str()) {
        ("tick_commit", "commit_unknown" | "authority_unavailable")
            if failure.observe_applied == Some(false) =>
        {
            ReceiptEvidenceState::StoreFailure
        }
        ("flush", "authority_unavailable") => ReceiptEvidenceState::StoreFailure,
        (_, "rejected_retired") => ReceiptEvidenceState::RetiredFenced,
        _ => ReceiptEvidenceState::AuthorityUnverified,
    }
}

#[cfg(test)]
pub(crate) fn consume_writer_receipt_files(
    root: &Path,
    expected_contract: Option<&str>,
    now: DateTime<Utc>,
    previous: Option<&AcceptedCursor>,
    bar: Option<&EvidenceBar>,
) -> Result<ConsumedReceipt, ReceiptUnavailable> {
    consume_writer_receipt_with_reader(root, expected_contract, now, previous, bar, |path| {
        fs::read(path)
    })
}

pub(crate) fn consume_writer_receipt_files_batch(
    root: &Path,
    expected_contract: Option<&str>,
    now: DateTime<Utc>,
    previous: Option<&AcceptedCursor>,
    bars: &[EvidenceBar],
) -> Result<ConsumedReceiptBatch, ReceiptUnavailable> {
    consume_writer_receipt_batch_with_reader(root, expected_contract, now, previous, bars, |path| {
        fs::read(path)
    })
}

#[cfg(test)]
fn consume_writer_receipt_with_reader<F>(
    root: &Path,
    expected_contract: Option<&str>,
    now: DateTime<Utc>,
    previous: Option<&AcceptedCursor>,
    bar: Option<&EvidenceBar>,
    read: F,
) -> Result<ConsumedReceipt, ReceiptUnavailable>
where
    F: FnMut(&Path) -> std::io::Result<Vec<u8>>,
{
    let bars = bar.into_iter().cloned().collect::<Vec<_>>();
    let batch = consume_writer_receipt_batch_with_reader(
        root,
        expected_contract,
        now,
        previous,
        &bars,
        read,
    )?;
    Ok(ConsumedReceipt {
        stream_generation: batch.stream_generation,
        store_revision: batch.store_revision,
        state: batch
            .states
            .into_iter()
            .next()
            .unwrap_or(ReceiptEvidenceState::AuthorityUnverified),
        cursor: batch.cursor,
        current_authority_verified: batch.current_authority_verified,
        explicit_failures: batch.explicit_failures,
    })
}

fn consume_writer_receipt_batch_with_reader<F>(
    root: &Path,
    expected_contract: Option<&str>,
    now: DateTime<Utc>,
    previous: Option<&AcceptedCursor>,
    bars: &[EvidenceBar],
    mut read: F,
) -> Result<ConsumedReceiptBatch, ReceiptUnavailable>
where
    F: FnMut(&Path) -> std::io::Result<Vec<u8>>,
{
    for digest_attempt in 0..2 {
        let envelope_raw =
            read(&root.join(RECEIPT_ENVELOPE)).map_err(|_| ReceiptUnavailable::MissingAuthority)?;
        let envelope: WriterReceiptEnvelope = serde_json::from_slice(&envelope_raw)
            .map_err(|_| ReceiptUnavailable::MissingAuthority)?;
        if envelope.outcome == "retired_by_rollback" {
            return Err(ReceiptUnavailable::N17AuthorityNotAdopted);
        }
        if envelope.receipt.source_kind == "index" {
            return Err(ReceiptUnavailable::UnsupportedIndexAnchor);
        }
        let Some(expected_contract) = expected_contract else {
            return Err(ReceiptUnavailable::N17AuthorityNotAdopted);
        };
        if old_producer(&envelope, expected_contract) {
            return Err(ReceiptUnavailable::OldProducer);
        }
        let expected_len = envelope
            .receipt
            .whole_byte_count
            .ok_or(ReceiptUnavailable::PartialCapture)?;
        let body_raw =
            read(&body_path(root, &envelope)?).map_err(|_| ReceiptUnavailable::MissingAuthority)?;
        if body_raw.len() as u64 != expected_len {
            return Err(ReceiptUnavailable::PartialCapture);
        }
        if envelope.receipt.shared_file_sha256.as_deref() != Some(&digest(&body_raw)) {
            if digest_attempt == 0 {
                continue;
            }
            return Err(ReceiptUnavailable::MissingAuthority);
        }
        let body: WriterReceiptBody =
            serde_json::from_slice(&body_raw).map_err(|_| ReceiptUnavailable::MissingAuthority)?;
        let generation = envelope
            .receipt
            .stream_generation
            .clone()
            .filter(|value| !value.trim().is_empty())
            .ok_or(ReceiptUnavailable::MissingAuthority)?;
        let revision = envelope
            .receipt
            .store_revision
            .ok_or(ReceiptUnavailable::MissingAuthority)?;
        if body.schema_version != 1
            || body.producer_revision != envelope.receipt.producer_revision
            || body.publication_revision != revision
            || envelope.authority_epoch_id.as_deref() != Some(body.authority_epoch_id.as_str())
            || envelope
                .publisher_boot_id
                .as_deref()
                .unwrap_or_default()
                .is_empty()
        {
            return Err(ReceiptUnavailable::MissingAuthority);
        }
        let heartbeat: DateTime<Utc> = envelope
            .heartbeat_at
            .as_deref()
            .ok_or(ReceiptUnavailable::MissingAuthority)?
            .parse()
            .map_err(|_| ReceiptUnavailable::MissingAuthority)?;
        let current_authority_verified =
            now.signed_duration_since(heartbeat) < Duration::seconds(MAX_AGE_SECONDS);
        match envelope.outcome.as_str() {
            "accepted" => {}
            "authority_unavailable" | "commit_unknown" => {
                return Err(ReceiptUnavailable::MissingAuthority)
            }
            _ => return Err(ReceiptUnavailable::OldProducer),
        }
        let transition_ok = previous
            .map(|cursor| epoch_transition_valid(cursor, &body))
            .unwrap_or(true);
        let states = bars
            .iter()
            .map(|bar| {
                if transition_ok {
                    evidence_state(&body, Some(bar))
                } else {
                    ReceiptEvidenceState::AuthorityUnverified
                }
            })
            .collect::<Vec<_>>();
        let collection_generations = bars
            .iter()
            .map(|bar| collection_generation(&body, bar))
            .collect::<Vec<_>>();
        let regressed_same_epoch = previous.is_some_and(|cursor| {
            cursor.epoch_id == body.authority_epoch_id && revision < cursor.revision
        });
        let cursor = if regressed_same_epoch {
            previous.cloned().expect("checked above")
        } else {
            AcceptedCursor {
                epoch_id: body.authority_epoch_id,
                revision,
            }
        };
        let explicit_failures = body
            .failures
            .iter()
            .filter_map(|failure| {
                let owner = body
                    .owners
                    .iter()
                    .find(|owner| owner.owner_id == failure.owner_id)?;
                bars.iter()
                    .any(|bar| bar.owner_id == failure.owner_id && owner.sink.same(&bar.sink))
                    .then(|| ReceiptFailureWindow {
                        owner_id: failure.owner_id.clone(),
                        sink: EvidenceSink::from(&owner.sink),
                        bucket_from: failure.bucket_from,
                        bucket_to: failure.bucket_to,
                        state: failure_state(failure),
                    })
            })
            .collect();
        return Ok(ConsumedReceiptBatch {
            stream_generation: generation,
            store_revision: revision,
            states,
            collection_generations,
            cursor,
            current_authority_verified,
            explicit_failures,
        });
    }
    Err(ReceiptUnavailable::MissingAuthority)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn fixture(name: &str) -> PathBuf {
        Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../contracts/fixtures/n17-writer-receipt-v1")
            .join(name)
    }

    fn now() -> DateTime<Utc> {
        "2026-09-20T00:01:00Z".parse().unwrap()
    }

    fn bar(owner: &str, origin: &str) -> EvidenceBar {
        EvidenceBar {
            owner_id: owner.into(),
            flush_seq: 1,
            sink: EvidenceSink {
                provider: "ls".into(),
                market: "kr".into(),
                listing_exchange: "kospi".into(),
                symbol: "005930".into(),
                feed_axis: "unified".into(),
                tr: "US3".into(),
                channel: "trade".into(),
            },
            bucket_ts: 1_758_326_400,
            o: 70_000.0,
            h: 70_100.0,
            l: 69_900.0,
            c: 70_050.0,
            v: 12.0,
            origin: origin.into(),
        }
    }

    const OWNER: &str = "33333333-3333-4333-8333-333333333333";
    const OTHER_OWNER: &str = "44444444-4444-4444-8444-444444444444";

    fn marker_counterfactual(name: &str, marker: &str) -> PathBuf {
        let source = fixture(name);
        let root = Path::new("/tmp/mtd-w-a1-4-shared")
            .join(format!("marker-{}-{name}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        fs::create_dir_all(&root).unwrap();
        let mut body: serde_json::Value =
            serde_json::from_slice(&fs::read(source.join(RECEIPT_BODY)).unwrap()).unwrap();
        if marker == "boot_transition" {
            body.as_object_mut().unwrap().remove("boot_transition");
        } else {
            body["truncated_ranges"]
                .as_array_mut()
                .unwrap()
                .retain(|range| range["kind"].as_str() != Some(marker));
        }
        let mut body_raw = serde_json::to_vec(&body).unwrap();
        body_raw.push(b'\n');
        let mut envelope: serde_json::Value =
            serde_json::from_slice(&fs::read(source.join(RECEIPT_ENVELOPE)).unwrap()).unwrap();
        envelope["receipt"]["shared_file_sha256"] = serde_json::Value::String(digest(&body_raw));
        envelope["receipt"]["whole_byte_count"] = serde_json::Value::from(body_raw.len() as u64);
        let mut envelope_raw = serde_json::to_vec(&envelope).unwrap();
        envelope_raw.push(b'\n');
        fs::write(root.join(RECEIPT_BODY), body_raw).unwrap();
        fs::write(root.join(RECEIPT_ENVELOPE), envelope_raw).unwrap();
        root
    }

    fn foreign_owner_failure_fixture() -> PathBuf {
        let source = fixture("retired_old_new_success");
        let root = Path::new("/tmp/mtd-w-a1-4-shared")
            .join(format!("foreign-owner-{}", std::process::id()));
        let _ = fs::remove_dir_all(&root);
        fs::create_dir_all(&root).unwrap();
        let mut body: serde_json::Value =
            serde_json::from_slice(&fs::read(source.join(RECEIPT_BODY)).unwrap()).unwrap();
        body["failures"][0]["stage"] = "flush".into();
        body["failures"][0]["outcome"] = "authority_unavailable".into();
        let body_raw = serde_json::to_vec(&body).unwrap();
        let mut envelope: serde_json::Value =
            serde_json::from_slice(&fs::read(source.join(RECEIPT_ENVELOPE)).unwrap()).unwrap();
        envelope["receipt"]["shared_file_sha256"] = digest(&body_raw).into();
        envelope["receipt"]["whole_byte_count"] = (body_raw.len() as u64).into();
        fs::write(root.join(RECEIPT_BODY), body_raw).unwrap();
        fs::write(
            root.join(RECEIPT_ENVELOPE),
            serde_json::to_vec(&envelope).unwrap(),
        )
        .unwrap();
        root
    }

    #[test]
    fn n16_writer_receipt_roundtrip_normal() {
        let got = consume_writer_receipt_files(
            &fixture("normal_observed"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            Some(&bar(OWNER, "observed")),
        )
        .unwrap();
        assert_eq!(got.state, ReceiptEvidenceState::ReceiptBacked);
    }

    #[test]
    fn n16_writer_receipt_rejects_five_typed_categories() {
        let cases = [
            (
                "normal_observed",
                None,
                ReceiptUnavailable::N17AuthorityNotAdopted,
            ),
            (
                "old_schema",
                EXPECTED_N17_CONTRACT_SHA256,
                ReceiptUnavailable::OldProducer,
            ),
            (
                "unsupported_index",
                EXPECTED_N17_CONTRACT_SHA256,
                ReceiptUnavailable::UnsupportedIndexAnchor,
            ),
            (
                "partial_capture",
                EXPECTED_N17_CONTRACT_SHA256,
                ReceiptUnavailable::PartialCapture,
            ),
            (
                "missing_digest",
                EXPECTED_N17_CONTRACT_SHA256,
                ReceiptUnavailable::MissingAuthority,
            ),
        ];
        for (name, expected, want) in cases {
            let got = consume_writer_receipt_files(&fixture(name), expected, now(), None, None)
                .unwrap_err();
            assert_eq!(got, want, "fixture={name}");
        }
        for name in ["old_contract", "unversioned", "retired"] {
            assert_eq!(
                consume_writer_receipt_files(
                    &fixture(name),
                    EXPECTED_N17_CONTRACT_SHA256,
                    now(),
                    None,
                    None
                )
                .unwrap_err(),
                ReceiptUnavailable::OldProducer,
                "fixture={name}"
            );
        }
        for name in [
            "missing_identity",
            "missing_revision",
            "missing_file",
            "identity_mismatch",
        ] {
            assert_eq!(
                consume_writer_receipt_files(
                    &fixture(name),
                    EXPECTED_N17_CONTRACT_SHA256,
                    now(),
                    None,
                    None
                )
                .unwrap_err(),
                ReceiptUnavailable::MissingAuthority,
                "fixture={name}"
            );
        }
    }

    #[test]
    fn n16_writer_receipt_stale_heartbeat_keeps_historical_fact() {
        let got = consume_writer_receipt_files(
            &fixture("stale"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            Some(&bar(OWNER, "observed")),
        )
        .unwrap();
        assert_eq!(got.state, ReceiptEvidenceState::ReceiptBacked);
        assert!(!got.current_authority_verified);
    }

    #[test]
    fn n16_writer_receipt_failure_priority_scans_all_matches() {
        let got = consume_writer_receipt_files(
            &fixture("multiple_failure_priority"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            Some(&bar(OWNER, "observed")),
        )
        .unwrap();
        assert_eq!(got.state, ReceiptEvidenceState::StoreFailure);
        assert!(got.explicit_failures.iter().any(|failure| {
            failure.state == ReceiptEvidenceState::StoreFailure
                && failure.owner_id == OWNER
                && failure.sink.symbol == "005930"
                && failure.bucket_from <= bar(OWNER, "observed").bucket_ts
                && bar(OWNER, "observed").bucket_ts <= failure.bucket_to
        }));
    }

    #[test]
    fn n16_writer_receipt_foreign_owner_failure_is_not_exported_for_new_owner() {
        let root = foreign_owner_failure_fixture();
        let got = consume_writer_receipt_files_batch(
            &root,
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            &[bar(OTHER_OWNER, "observed")],
        )
        .unwrap();
        assert_eq!(got.states, vec![ReceiptEvidenceState::ReceiptBacked]);
        assert!(got.explicit_failures.is_empty());
        fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn n16_writer_receipt_batch_reads_one_snapshot_for_all_bars() {
        let root = fixture("normal_observed");
        let bars = [bar(OWNER, "observed"), bar(OWNER, "observed")];
        let mut reads = 0;
        let got = consume_writer_receipt_batch_with_reader(
            &root,
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            &bars,
            |path| {
                reads += 1;
                fs::read(path)
            },
        )
        .unwrap();
        assert_eq!(reads, 2, "one envelope and one body read");
        assert_eq!(
            got.states,
            vec![
                ReceiptEvidenceState::ReceiptBacked,
                ReceiptEvidenceState::ReceiptBacked
            ]
        );
        assert_eq!(
            got.collection_generations,
            vec![
                Some("55555555-5555-4555-8555-555555555555/1/2".into()),
                Some("55555555-5555-4555-8555-555555555555/1/2".into()),
            ]
        );
    }

    #[test]
    fn n16_writer_receipt_regression_does_not_lower_cursor() {
        let previous = AcceptedCursor {
            epoch_id: "22222222-2222-4222-8222-222222222222".into(),
            revision: 11,
        };
        let mut consumer = RuntimeReceiptConsumer {
            cursor: Some(previous.clone()),
        };
        let got = consumer
            .consume(
                &fixture("normal_observed"),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                &[bar(OWNER, "observed")],
            )
            .unwrap();
        assert_eq!(got.states, vec![ReceiptEvidenceState::AuthorityUnverified]);
        assert_eq!(got.cursor, previous);
        let repeated = consumer
            .consume(
                &fixture("normal_observed"),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                &[bar(OWNER, "observed")],
            )
            .unwrap();
        assert_eq!(
            repeated.states,
            vec![ReceiptEvidenceState::AuthorityUnverified]
        );
        assert_eq!(repeated.cursor, previous);
        assert_eq!(consumer.cursor, Some(previous));
    }

    #[test]
    fn n16_writer_receipt_broken_chain_rebases_after_one_unverified_snapshot() {
        let previous = AcceptedCursor {
            epoch_id: "11111111-1111-4111-8111-111111111111".into(),
            revision: 8,
        };
        let mut consumer = RuntimeReceiptConsumer {
            cursor: Some(previous.clone()),
        };
        let first = consumer
            .consume(
                &fixture("normal_observed"),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                &[bar(OWNER, "observed")],
            )
            .unwrap();
        assert_eq!(
            first.states,
            vec![ReceiptEvidenceState::AuthorityUnverified]
        );
        assert_ne!(first.cursor.epoch_id, previous.epoch_id);
        let rebased = consumer
            .consume(
                &fixture("normal_observed"),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                &[bar(OWNER, "observed")],
            )
            .unwrap();
        assert_eq!(rebased.states, vec![ReceiptEvidenceState::ReceiptBacked]);
    }

    #[test]
    fn n16_writer_receipt_digest_mismatch_is_reread_once() {
        let root = fixture("normal_observed");
        let valid_envelope = fs::read(root.join(RECEIPT_ENVELOPE)).unwrap();
        let mut torn: serde_json::Value = serde_json::from_slice(&valid_envelope).unwrap();
        torn["receipt"]["shared_file_sha256"] = serde_json::Value::String("0".repeat(64));
        let torn_envelope = serde_json::to_vec(&torn).unwrap();
        let mut envelope_reads = 0;
        let got = consume_writer_receipt_with_reader(
            &root,
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            Some(&bar(OWNER, "observed")),
            |path| {
                if path.ends_with(RECEIPT_ENVELOPE) {
                    envelope_reads += 1;
                    if envelope_reads == 1 {
                        return Ok(torn_envelope.clone());
                    }
                    return Ok(valid_envelope.clone());
                }
                fs::read(path)
            },
        )
        .unwrap();
        assert_eq!(envelope_reads, 2);
        assert_eq!(got.state, ReceiptEvidenceState::ReceiptBacked);
    }

    #[test]
    fn n16_writer_receipt_outcome_four_paths() {
        assert!(consume_writer_receipt_files(
            &fixture("normal_observed"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            None
        )
        .is_ok());
        assert_eq!(
            consume_writer_receipt_files(
                &fixture("retired"),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                None,
                None
            )
            .unwrap_err(),
            ReceiptUnavailable::OldProducer
        );
        for name in ["outcome_authority_unavailable", "outcome_commit_unknown"] {
            assert_eq!(
                consume_writer_receipt_files(
                    &fixture(name),
                    EXPECTED_N17_CONTRACT_SHA256,
                    now(),
                    None,
                    None
                )
                .unwrap_err(),
                ReceiptUnavailable::MissingAuthority
            );
        }
        assert_eq!(
            consume_writer_receipt_files(
                &fixture("rollback_tombstone"),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                None,
                None
            )
            .unwrap_err(),
            ReceiptUnavailable::N17AuthorityNotAdopted
        );
    }

    #[test]
    fn n16_writer_receipt_evidence_states() {
        let cases = [
            (
                "normal_observed",
                bar(OWNER, "observed"),
                ReceiptEvidenceState::ReceiptBacked,
            ),
            (
                "generated_filler",
                bar(OWNER, "filler"),
                ReceiptEvidenceState::ReceiptBackedGenerated,
            ),
            (
                "tick_commit_unknown",
                bar(OWNER, "observed"),
                ReceiptEvidenceState::StoreFailure,
            ),
            (
                "tick_authority_unavailable",
                bar(OWNER, "observed"),
                ReceiptEvidenceState::StoreFailure,
            ),
            (
                "retired_fenced",
                bar(OWNER, "observed"),
                ReceiptEvidenceState::RetiredFenced,
            ),
            (
                "flush_commit_unknown",
                bar(OWNER, "observed"),
                ReceiptEvidenceState::AuthorityUnverified,
            ),
            (
                "flush_authority_unavailable",
                bar(OWNER, "observed"),
                ReceiptEvidenceState::StoreFailure,
            ),
            (
                "unbound_owner",
                bar(OWNER, "observed"),
                ReceiptEvidenceState::AuthorityUnverified,
            ),
        ];
        for (name, evidence, want) in cases {
            let got = consume_writer_receipt_files(
                &fixture(name),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                None,
                Some(&evidence),
            )
            .unwrap();
            assert_eq!(got.state, want, "fixture={name}");
        }
    }

    #[test]
    fn n16_writer_receipt_v04_v05_counterexamples() {
        for (name, marker) in [
            ("boot_crash", "boot_transition"),
            ("log_truncated", "log_truncated"),
            ("backlog_truncated", "backlog_truncated"),
            ("backlog_overflow", "backlog_overflow"),
        ] {
            let got = consume_writer_receipt_files(
                &fixture(name),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                None,
                Some(&bar(OWNER, "observed")),
            )
            .unwrap();
            assert_eq!(
                got.state,
                ReceiptEvidenceState::AuthorityUnverified,
                "fixture={name}"
            );

            let without_marker = marker_counterfactual(name, marker);
            let without = consume_writer_receipt_files(
                &without_marker,
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                None,
                Some(&bar(OWNER, "observed")),
            )
            .unwrap();
            assert_eq!(
                without.state,
                ReceiptEvidenceState::ReceiptBacked,
                "fixture={name} must become backed when only {marker} is removed"
            );
            fs::remove_dir_all(without_marker).unwrap();
        }
        let got = consume_writer_receipt_files(
            &fixture("same_value_different_owner"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            Some(&bar(OTHER_OWNER, "observed")),
        )
        .unwrap();
        assert_eq!(got.state, ReceiptEvidenceState::AuthorityUnverified);

        let previous = AcceptedCursor {
            epoch_id: "11111111-1111-4111-8111-111111111111".into(),
            revision: 8,
        };
        let got = consume_writer_receipt_files(
            &fixture("epoch_historical"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            Some(&previous),
            Some(&bar(OWNER, "observed")),
        )
        .unwrap();
        assert_eq!(got.state, ReceiptEvidenceState::ReceiptBacked);

        for name in ["epoch_reversed", "epoch_history_truncated"] {
            let got = consume_writer_receipt_files(
                &fixture(name),
                EXPECTED_N17_CONTRACT_SHA256,
                now(),
                Some(&previous),
                Some(&bar(OWNER, "observed")),
            )
            .unwrap();
            assert_eq!(
                got.state,
                ReceiptEvidenceState::AuthorityUnverified,
                "fixture={name}"
            );
        }

        let got = consume_writer_receipt_files(
            &fixture("retired_old_new_success"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            Some(&bar(OTHER_OWNER, "observed")),
        )
        .unwrap();
        assert_eq!(got.state, ReceiptEvidenceState::ReceiptBacked);

        let zero = EvidenceBar {
            v: 0.0,
            ..bar(OWNER, "observed")
        };
        let got = consume_writer_receipt_files(
            &fixture("zero_volume_observed"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            Some(&zero),
        )
        .unwrap();
        assert_eq!(got.state, ReceiptEvidenceState::ReceiptBacked);
        let filler = EvidenceBar {
            v: 0.0,
            ..bar(OWNER, "filler")
        };
        let got = consume_writer_receipt_files(
            &fixture("zero_volume_filler"),
            EXPECTED_N17_CONTRACT_SHA256,
            now(),
            None,
            Some(&filler),
        )
        .unwrap();
        assert_eq!(got.state, ReceiptEvidenceState::ReceiptBackedGenerated);
    }
}
