//! Watch-bot durable workspace persistence.
//! N9-13 keeps the bounded scalar summary in one existing delta Set. Per-leaf
//! metric paths waste the 1 KB budget; persisting rings or adding saves is rejected.
//!
//! N9-6 conclusion: high-frequency runtime checkpoints are content-addressed
//! JSON deltas layered over the last compact workspace snapshot. Rewriting the
//! complete multi-megabyte workspace every cycle was rejected because one small
//! status change caused a full-file fsync burst. Splitting the public workspace
//! contract into unrelated per-job files was also rejected: the existing atomic
//! workspace snapshot remains the recovery baseline, while deltas retain the
//! same logical JSON and fail closed when their hash chain is inconsistent.
//! P0 startup: retain only delta paths in the replay index, never all operation
//! trees (the real 8.36 GB journal exhausted RAM before the listener opened).
//! Bound compaction by bytes as well as records; a 4096-record limit alone let
//! multi-megabyte deltas accumulate for hours. Offline checkpointing validates
//! the entire reachable hash chain and archives the old base/journal.
//! P1 measured cause: singleton `jobs` matched an empty slice as a history
//! shift, replacing a 1.40/2.56 MB job for five runtime leaf changes. Require
//! actual overlap for shifts; retain timestamps/revisions, not lossy filtering.
//! Check each workspace's projected bytes and oldest delta age before writing
//! (32 MiB / one hour). A global sampled counter was rejected: another user's
//! writes can steal every check. Startup folds old chains; fsync and read-back
//! verification precede deletion, so recovery never depends on deleted deltas.
//! N7-F: hydrate only newly introduced protection fields before publishing the
//! startup base. Relying on serde defaults alone changes the next delta's before
//! hash without changing disk; rewriting unknown fields or relaxing CAS is rejected.
//! W-R04-b: a successful append carries a non-serialized raw/typed/byte-chain
//! receipt to the next append. Every steady-state commit re-hashes the base and
//! every canonical delta file without replaying JSON operations; this catches
//! same-count replacement, reordering, forks, and middle-record corruption.
//! Restart and compaction still replay the complete logical chain before any
//! state/checkpoint is published. Typed operations continue to apply to raw JSON
//! so newer unknown fields survive.
//! W-R04-c: a full checkpoint retained by the manager must refresh that
//! process-local receipt from the exact fsynced bytes. Keeping the stale receipt
//! or relaxing its typed precondition was rejected because either breaks the
//! next legitimate delta or weakens same-count replacement detection.

use std::collections::{BTreeSet, HashMap};
use std::fs::{File, OpenOptions};
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
#[cfg(test)]
use std::sync::Condvar;
use std::sync::{Arc, Mutex, OnceLock, Weak};
use std::time::{Duration, SystemTime};

use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::{Digest, Sha256};

use super::workspace::{
    empty_workspace, normalize_mode_str, normalize_workspace_kind, sanitize_user_id,
    workspace_kind_for_job, RuntimeKey, WorkspaceKey,
};
use super::{
    model::WorkspacePersistenceHead, WatchBotWorkspaceFile, WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
    WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
};

#[derive(Debug, Default)]
pub(super) struct WorkspaceLoadReport {
    pub(super) workspaces: Vec<WatchBotWorkspaceFile>,
    pub(super) unavailable_workspaces: HashMap<WorkspaceKey, String>,
    pub(super) unavailable_workspace_kinds: HashMap<String, String>,
}

const LEGACY_WORKSPACE_DELTA_SCHEMA_VERSION: u32 = 1;
const WORKSPACE_DELTA_SCHEMA_VERSION: u32 = 2;
const WORKSPACE_DELTA_COMPACT_RECORDS: usize = 4096;
const WORKSPACE_DELTA_COMPACT_BYTES: u64 = 32 * 1024 * 1024;
const WORKSPACE_DELTA_COMPACT_AGE: Duration = Duration::from_secs(3600);

type WorkspaceCommitLock = tokio::sync::Mutex<()>;

fn workspace_commit_locks() -> &'static Mutex<HashMap<PathBuf, Weak<WorkspaceCommitLock>>> {
    static LOCKS: OnceLock<Mutex<HashMap<PathBuf, Weak<WorkspaceCommitLock>>>> = OnceLock::new();
    LOCKS.get_or_init(|| Mutex::new(HashMap::new()))
}

fn workspace_commit_lock(path: &Path) -> Arc<WorkspaceCommitLock> {
    let mut locks = workspace_commit_locks()
        .lock()
        .unwrap_or_else(|error| error.into_inner());
    locks.retain(|_, lock| lock.strong_count() > 0);
    if let Some(lock) = locks.get(path).and_then(Weak::upgrade) {
        return lock;
    }
    let lock = Arc::new(WorkspaceCommitLock::new(()));
    locks.insert(path.to_path_buf(), Arc::downgrade(&lock));
    lock
}

pub(super) async fn acquire_workspace_commit(
    data_root: &str,
    workspace: &WatchBotWorkspaceFile,
) -> tokio::sync::OwnedMutexGuard<()> {
    let path = workspace_file_path(
        data_root,
        &workspace.user_id,
        &workspace.mode,
        &workspace.workspace_kind,
    );
    workspace_commit_lock(&path).lock_owned().await
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
struct WorkspaceDeltaRecord {
    schema_version: u32,
    before_sha256: String,
    after_sha256: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    prev_chain_sha256: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    record_sha256: String,
    operations: Vec<WorkspaceDeltaOperation>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
struct WorkspaceChainState {
    raw_sha256: String,
    chain_sha256: String,
    delta_records: usize,
}

fn bytes_sha256(bytes: &[u8]) -> String {
    hex::encode(Sha256::digest(bytes))
}

fn workspace_base_chain_sha256(path: &Path) -> std::io::Result<String> {
    Ok(bytes_sha256(&std::fs::read(path)?))
}

fn workspace_delta_record_unsigned_bytes(
    record: &WorkspaceDeltaRecord,
) -> std::io::Result<Vec<u8>> {
    let mut unsigned = record.clone();
    unsigned.record_sha256.clear();
    Ok(serde_json::to_vec(&unsigned)?)
}

fn workspace_delta_record_bytes(record: &mut WorkspaceDeltaRecord) -> std::io::Result<Vec<u8>> {
    record.record_sha256 = bytes_sha256(&workspace_delta_record_unsigned_bytes(record)?);
    Ok(serde_json::to_vec(record)?)
}

fn verify_workspace_delta_record_bytes(
    path: &Path,
    raw: &[u8],
) -> std::io::Result<WorkspaceDeltaRecord> {
    let record: WorkspaceDeltaRecord = serde_json::from_slice(raw).map_err(|error| {
        std::io::Error::new(
            ErrorKind::InvalidData,
            format!("invalid workspace delta JSON ({}): {error}", path.display()),
        )
    })?;
    if record.schema_version != WORKSPACE_DELTA_SCHEMA_VERSION {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            format!(
                "workspace delta byte chain requires schema {} ({} has {})",
                WORKSPACE_DELTA_SCHEMA_VERSION,
                path.display(),
                record.schema_version
            ),
        ));
    }
    if raw != serde_json::to_vec(&record)? {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            format!(
                "workspace delta is not canonical bytes ({})",
                path.display()
            ),
        ));
    }
    let actual = bytes_sha256(&workspace_delta_record_unsigned_bytes(&record)?);
    if record.record_sha256 != actual {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            format!(
                "workspace delta record byte hash mismatch ({}): expected={} actual={actual}",
                path.display(),
                record.record_sha256
            ),
        ));
    }
    let expected_name = format!("{}.json", record.after_sha256);
    if path.file_name().and_then(|name| name.to_str()) != Some(expected_name.as_str()) {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            format!(
                "workspace delta filename/content mismatch ({})",
                path.display()
            ),
        ));
    }
    Ok(record)
}

/// Validate every durable byte in the active chain without applying operations.
/// Logical before/after hashes supply ordering; record digests bind the exact
/// canonical bytes and the previous record/base digest.
fn verify_workspace_chain_bytes(path: &Path) -> std::io::Result<WorkspaceChainState> {
    let base_raw = std::fs::read(path)?;
    let base: Value = serde_json::from_slice(&base_raw).map_err(|error| {
        std::io::Error::new(
            ErrorKind::InvalidData,
            format!("invalid workspace base JSON ({}): {error}", path.display()),
        )
    })?;
    let mut current_raw_sha256 = workspace_value_hash(&base)?;
    let mut current_chain_sha256 = bytes_sha256(&base_raw);
    let mut by_before = HashMap::<String, WorkspaceDeltaRecord>::new();
    let entries = match std::fs::read_dir(workspace_delta_dir(path)) {
        Ok(entries) => entries,
        Err(error) if error.kind() == ErrorKind::NotFound => {
            return Ok(WorkspaceChainState {
                raw_sha256: current_raw_sha256,
                chain_sha256: current_chain_sha256,
                delta_records: 0,
            })
        }
        Err(error) => return Err(error),
    };
    for entry in entries {
        let entry = entry?;
        if entry.path().extension().and_then(|ext| ext.to_str()) != Some("json") {
            continue;
        }
        let raw = std::fs::read(entry.path())?;
        let record = verify_workspace_delta_record_bytes(&entry.path(), &raw)?;
        if by_before
            .insert(record.before_sha256.clone(), record)
            .is_some()
        {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                "workspace delta byte chain forks",
            ));
        }
    }
    let total = by_before.len();
    let mut applied = 0usize;
    while let Some(record) = by_before.remove(&current_raw_sha256) {
        if record.prev_chain_sha256 != current_chain_sha256 {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                format!(
                    "workspace delta previous byte hash mismatch: expected={} actual={}",
                    current_chain_sha256, record.prev_chain_sha256
                ),
            ));
        }
        current_raw_sha256 = record.after_sha256;
        current_chain_sha256 = record.record_sha256;
        applied += 1;
    }
    if applied != total {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace delta byte chain has unreachable or reordered records",
        ));
    }
    Ok(WorkspaceChainState {
        raw_sha256: current_raw_sha256,
        chain_sha256: current_chain_sha256,
        delta_records: applied,
    })
}

#[cfg(test)]
#[derive(Default)]
pub(super) struct WorkspaceFsyncTestControl {
    pub(super) entered: tokio::sync::Notify,
    released: Mutex<bool>,
    release: Condvar,
}

#[cfg(test)]
impl WorkspaceFsyncTestControl {
    pub(super) fn release(&self) {
        *self
            .released
            .lock()
            .unwrap_or_else(|error| error.into_inner()) = true;
        self.release.notify_all();
    }
}

#[cfg(test)]
fn workspace_fsync_test_hook() -> &'static Mutex<HashMap<PathBuf, Arc<WorkspaceFsyncTestControl>>> {
    static HOOK: OnceLock<Mutex<HashMap<PathBuf, Arc<WorkspaceFsyncTestControl>>>> =
        OnceLock::new();
    HOOK.get_or_init(|| Mutex::new(HashMap::new()))
}

#[cfg(test)]
pub(super) fn set_workspace_fsync_test_hook(
    path: PathBuf,
    control: Option<Arc<WorkspaceFsyncTestControl>>,
) {
    let mut hooks = workspace_fsync_test_hook()
        .lock()
        .unwrap_or_else(|error| error.into_inner());
    match control {
        Some(control) => {
            hooks.insert(path, control);
        }
        None => {
            hooks.remove(&path);
        }
    }
}

#[cfg(test)]
fn pause_workspace_delta_fsync_for_test(path: &Path) {
    let control = workspace_fsync_test_hook()
        .lock()
        .unwrap_or_else(|error| error.into_inner())
        .get(path)
        .cloned();
    let Some(control) = control else { return };
    wait_workspace_persistence_test_gate(&control);
}

#[cfg(test)]
fn wait_workspace_persistence_test_gate(control: &WorkspaceFsyncTestControl) {
    control.entered.notify_one();
    let mut released = control
        .released
        .lock()
        .unwrap_or_else(|error| error.into_inner());
    while !*released {
        released = control
            .release
            .wait(released)
            .unwrap_or_else(|error| error.into_inner());
    }
}

// Path-scoped and test-only: pause before applying the first replay record.
// The durable commit guard must still be held during publication recovery.
#[cfg(test)]
pub(super) fn workspace_replay_test_hook(
) -> &'static Mutex<HashMap<PathBuf, Arc<WorkspaceFsyncTestControl>>> {
    static HOOK: OnceLock<Mutex<HashMap<PathBuf, Arc<WorkspaceFsyncTestControl>>>> =
        OnceLock::new();
    HOOK.get_or_init(|| Mutex::new(HashMap::new()))
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(tag = "op", rename_all = "snake_case")]
enum WorkspaceDeltaOperation {
    Set {
        path: Vec<String>,
        value: Value,
    },
    Remove {
        path: Vec<String>,
    },
    Splice {
        path: Vec<String>,
        index: usize,
        delete_count: usize,
        values: Vec<Value>,
    },
}

fn workspace_dir_name(workspace_kind: &str) -> &'static str {
    if normalize_workspace_kind(workspace_kind) == WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER {
        "watch-jobs-live-order"
    } else {
        "watch-jobs-dry-run"
    }
}

pub(super) fn workspace_file_path(
    data_root: &str,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
) -> PathBuf {
    Path::new(data_root)
        .join("auto-trading")
        .join(workspace_dir_name(workspace_kind))
        .join(encode_user_path_segment(user_id))
        .join(format!("{}.json", normalize_mode_str(mode)))
}

const ENCODED_USER_DIR_PREFIX: &str = "u-";

fn encode_user_path_segment(value: &str) -> String {
    encode_identity_path_segment(&sanitize_user_id(value))
}

fn encode_identity_path_segment(value: &str) -> String {
    use std::fmt::Write as _;

    let mut encoded = String::with_capacity(ENCODED_USER_DIR_PREFIX.len() + value.len() * 2);
    encoded.push_str(ENCODED_USER_DIR_PREFIX);
    for byte in value.as_bytes() {
        write!(&mut encoded, "{byte:02x}").expect("writing to String cannot fail");
    }
    encoded
}

fn decode_user_path_segment(value: &str) -> Option<String> {
    let encoded = value.strip_prefix(ENCODED_USER_DIR_PREFIX)?;
    if encoded.is_empty() || encoded.len() % 2 != 0 {
        return None;
    }
    let mut bytes = Vec::with_capacity(encoded.len() / 2);
    for index in (0..encoded.len()).step_by(2) {
        bytes.push(u8::from_str_radix(&encoded[index..index + 2], 16).ok()?);
    }
    let decoded = String::from_utf8(bytes).ok()?;
    let normalized = sanitize_user_id(&decoded);
    (decoded == normalized).then_some(normalized)
}

fn legacy_sanitize_path_segment(value: &str) -> String {
    let trimmed = value.trim();
    if trimmed.is_empty() {
        return "default".to_string();
    }
    trimmed
        .chars()
        .map(|ch| {
            if ch.is_ascii_alphanumeric() || ch == '-' || ch == '_' {
                ch
            } else {
                '_'
            }
        })
        .collect()
}

fn emergency_stop_intent_path(data_root: &str, key: &RuntimeKey) -> PathBuf {
    Path::new(data_root)
        .join("auto-trading")
        .join("watch-job-stop-intents")
        .join(&key.workspace.workspace_kind)
        .join(encode_user_path_segment(&key.workspace.user_id))
        .join(&key.workspace.mode)
        .join(format!(
            "{}.json",
            encode_identity_path_segment(&key.job_id)
        ))
}

pub(super) fn save_emergency_stop_intent(data_root: &str, key: &RuntimeKey) -> std::io::Result<()> {
    let path = emergency_stop_intent_path(data_root, key);
    let parent = path
        .parent()
        .ok_or_else(|| std::io::Error::other("stop-intent parent is missing"))?;
    std::fs::create_dir_all(parent)?;
    let tmp_path = path.with_extension("json.tmp");
    let payload = serde_json::to_vec_pretty(&serde_json::json!({
        "user_id": &key.workspace.user_id,
        "mode": &key.workspace.mode,
        "workspace_kind": &key.workspace.workspace_kind,
        "job_id": &key.job_id,
        "requested_at": chrono::Utc::now().to_rfc3339(),
    }))?;
    let mut tmp_file = File::create(&tmp_path)?;
    use std::io::Write as _;
    tmp_file.write_all(&payload)?;
    tmp_file.sync_all()?;
    drop(tmp_file);
    std::fs::rename(&tmp_path, &path)?;
    File::open(parent)?.sync_all()?;
    Ok(())
}

pub(super) fn has_emergency_stop_intent(
    data_root: &str,
    key: &RuntimeKey,
) -> std::io::Result<bool> {
    let path = emergency_stop_intent_path(data_root, key);
    let raw = match std::fs::read_to_string(&path) {
        Ok(raw) => raw,
        Err(error) if error.kind() == ErrorKind::NotFound => return Ok(false),
        Err(error) => return Err(error),
    };
    let value: serde_json::Value = serde_json::from_str(&raw).map_err(|error| {
        std::io::Error::new(
            ErrorKind::InvalidData,
            format!(
                "invalid emergency stop-intent JSON ({}): {error}",
                path.display()
            ),
        )
    })?;
    let identity_matches = value.get("user_id").and_then(|value| value.as_str())
        == Some(key.workspace.user_id.as_str())
        && value.get("mode").and_then(|value| value.as_str()) == Some(key.workspace.mode.as_str())
        && value.get("workspace_kind").and_then(|value| value.as_str())
            == Some(key.workspace.workspace_kind.as_str())
        && value.get("job_id").and_then(|value| value.as_str()) == Some(key.job_id.as_str());
    if !identity_matches {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            format!(
                "emergency stop-intent path identity and body differ ({})",
                path.display()
            ),
        ));
    }
    Ok(true)
}

pub(super) fn clear_emergency_stop_intent(
    data_root: &str,
    key: &RuntimeKey,
) -> std::io::Result<()> {
    let path = emergency_stop_intent_path(data_root, key);
    match std::fs::remove_file(&path) {
        Ok(()) => {
            if let Some(parent) = path.parent() {
                File::open(parent)?.sync_all()?;
            }
            Ok(())
        }
        Err(error) if error.kind() == ErrorKind::NotFound => Ok(()),
        Err(error) => Err(error),
    }
}

fn mode_from_file(file: &Path) -> Option<String> {
    let stem = file.file_stem()?.to_str()?;
    if stem.eq_ignore_ascii_case("prod") || stem.eq_ignore_ascii_case("vps") {
        Some(normalize_mode_str(stem))
    } else {
        None
    }
}

pub(super) fn load_all_workspaces(data_root: &str) -> WorkspaceLoadReport {
    let mut report = WorkspaceLoadReport::default();
    migrate_monolithic_legacy_workspaces(data_root, &mut report);
    for workspace_kind in [
        WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
    ] {
        let base = Path::new(data_root)
            .join("auto-trading")
            .join(workspace_dir_name(workspace_kind));
        load_workspace_dir(&base, workspace_kind, &mut report);
    }

    let mut unique = HashMap::<WorkspaceKey, WatchBotWorkspaceFile>::new();
    for workspace in report.workspaces.drain(..) {
        let key = super::workspace_key(
            &workspace.user_id,
            &workspace.mode,
            &workspace.workspace_kind,
        );
        if report.unavailable_workspaces.contains_key(&key) {
            continue;
        }
        if unique.contains_key(&key) {
            unique.remove(&key);
            report.unavailable_workspaces.insert(
                key,
                "같은 작업 저장소가 두 개 있어 열지 않았습니다.".to_string(),
            );
        } else {
            unique.insert(key, workspace);
        }
    }
    report.workspaces = unique.into_values().collect();
    let max_seq = report
        .workspaces
        .iter()
        .flat_map(|w| w.jobs.iter())
        .flat_map(|j| j.events.iter())
        .filter_map(|e| e.seq)
        .max()
        .unwrap_or(0);
    super::lifecycle::seed_event_seq(max_seq.max(super::notifier::load_dispatched_cursor(data_root)));
    report
}

fn workspace_persistence_value(workspace: &WatchBotWorkspaceFile) -> serde_json::Result<Value> {
    fn omit_protection_text(row: &mut Value) {
        if let Some(stop) = row.get_mut("broker_stop_protection").and_then(Value::as_object_mut) {
            stop.remove("protection_text");
        }
    }

    // The API derives this text from the current phase and reason. Keep it
    // out of persistence so a transition cannot remove a key that was never
    // present in an older checkpoint.
    let mut value = serde_json::to_value(workspace)?;
    for job in value["jobs"].as_array_mut().into_iter().flatten() {
        for row in job["stocks"].as_array_mut().into_iter().flatten() {
            omit_protection_text(row);
        }
        if let Some(positions) = job["ownership"]["positions"].as_object_mut() {
            for position in positions.values_mut() {
                omit_protection_text(&mut position["accounting"]);
                omit_protection_text(&mut position["runtime"]);
                // The decision record is a live diagnostic of the stock row, never an ownership fact.
                for key in ["accounting", "runtime"] {
                    if let Some(copy) = position[key].as_object_mut() {
                        copy.remove("last_explain");
                    }
                }
            }
        }
    }
    Ok(value)
}

pub(super) fn save_workspace_file(
    data_root: &str,
    workspace: &WatchBotWorkspaceFile,
) -> std::io::Result<()> {
    let _metrics_stage = super::cycle_metrics::enter(super::cycle_metrics::Stage::Persistence);
    let path = workspace_file_path(
        data_root,
        &workspace.user_id,
        &workspace.mode,
        &workspace.workspace_kind,
    );
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)?;
    }
    let raw_value = workspace_persistence_value(workspace)?;
    publish_workspace_checkpoint(&path, &raw_value)?;
    cleanup_workspace_deltas(&path);
    Ok(())
}

/// Publish a full checkpoint and replace the process-local append receipt with
/// the checkpoint that was actually fsynced. Callers that keep the workspace in
/// memory must use this path; retaining the pre-checkpoint receipt makes the
/// next delta compare a legitimate durable snapshot with a stale typed hash.
pub(super) fn save_workspace_file_with_head(
    data_root: &str,
    workspace: &mut WatchBotWorkspaceFile,
) -> std::io::Result<()> {
    let _seq_order = event_seq_commit_lock();
    super::lifecycle::assign_pending_event_seqs(workspace);
    save_workspace_file_with_head_inner(data_root, workspace)?;
    super::notifier::after_commit(data_root, workspace);
    Ok(())
}

/// 순번 부여 → 저장 → 알림 큐 투입을 프로세스 전체에서 한 번에 하나씩 하게 해, 다른 워크스페이스가 더 큰
/// 순번을 먼저 큐에 올려 작은 순번의 알림이 커서 아래로 떨어지는 일을 막는다.
fn event_seq_commit_lock() -> std::sync::MutexGuard<'static, ()> {
    static LOCK: Mutex<()> = Mutex::new(());
    LOCK.lock().unwrap_or_else(|e| e.into_inner())
}

fn save_workspace_file_with_head_inner(
    data_root: &str,
    workspace: &mut WatchBotWorkspaceFile,
) -> std::io::Result<()> {
    let raw_value = workspace_persistence_value(workspace)?;
    let typed_sha256 = workspace_value_hash(&raw_value)?;
    let chain_sha256 = bytes_sha256(&serde_json::to_vec_pretty(&raw_value)?);
    save_workspace_file(data_root, workspace)?;
    workspace.persistence_head = Some(WorkspacePersistenceHead {
        raw_sha256: typed_sha256.clone(),
        raw_value,
        chain_sha256,
        typed_sha256,
        delta_records: 0,
    });
    Ok(())
}

fn publish_workspace_checkpoint(path: &Path, value: &Value) -> std::io::Result<()> {
    let tmp_path = path.with_extension("json.tmp");
    let payload = serde_json::to_vec_pretty(value)?;
    let mut tmp_file = File::create(&tmp_path)?;
    use std::io::Write as _;
    tmp_file.write_all(&payload)?;
    tmp_file.sync_all()?;
    drop(tmp_file);
    let verified: Value = serde_json::from_slice(&std::fs::read(&tmp_path)?)?;
    if verified != *value {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace checkpoint verification failed",
        ));
    }
    std::fs::rename(tmp_path, path)?;
    if let Some(parent) = path.parent() {
        File::open(parent)?.sync_all()?;
    }
    Ok(())
}

fn cleanup_workspace_deltas(path: &Path) {
    // A full snapshot is a compaction boundary. Old deltas name their exact
    // `before_sha256`, so they could not apply to this new base, but removing
    // them keeps restart work bounded. Rename happens first: a crash before
    // cleanup leaves only harmless, non-matching old records.
    let delta_dir = workspace_delta_dir(path);
    match std::fs::remove_dir_all(&delta_dir) {
        Ok(()) => {
            if let Some(parent) = delta_dir.parent() {
                if let Ok(dir) = File::open(parent) {
                    let _ = dir.sync_all();
                }
            }
        }
        Err(error) if error.kind() == ErrorKind::NotFound => {}
        // The renamed base is already durable. Old records cannot match its
        // content hash, so cleanup failure must not make the caller restore an
        // older in-memory snapshot after a successful commit.
        Err(error) => {
            tracing::error!(path = %delta_dir.display(), %error, "workspace delta cleanup failed; retained for retry")
        }
    }
}

fn workspace_delta_dir(path: &Path) -> PathBuf {
    path.with_extension("json.deltas")
}

fn workspace_value_hash(value: &Value) -> std::io::Result<String> {
    let bytes = serde_json::to_vec(value)?;
    Ok(hex::encode(Sha256::digest(bytes)))
}

fn push_workspace_delta(
    old: &Value,
    new: &Value,
    path: &mut Vec<String>,
    operations: &mut Vec<WorkspaceDeltaOperation>,
) {
    if old == new {
        return;
    }
    // Keep the bounded scalar summary one Set: leaf paths would exceed 1 KB/cycle.
    if path.len() == 4
        && path[0] == "jobs"
        && path[2] == "runtime"
        && path[3] == "last_cycle_metrics"
    {
        operations.push(WorkspaceDeltaOperation::Set {
            path: path.clone(),
            value: new.clone(),
        });
        return;
    }
    match (old, new) {
        (Value::Object(old_map), Value::Object(new_map)) => {
            let keys = old_map
                .keys()
                .chain(new_map.keys())
                .cloned()
                .collect::<BTreeSet<_>>();
            for key in keys {
                path.push(key.clone());
                match (old_map.get(&key), new_map.get(&key)) {
                    (Some(old_value), Some(new_value)) => {
                        push_workspace_delta(old_value, new_value, path, operations)
                    }
                    (None, Some(new_value)) => operations.push(WorkspaceDeltaOperation::Set {
                        path: path.clone(),
                        value: new_value.clone(),
                    }),
                    (Some(_), None) => {
                        operations.push(WorkspaceDeltaOperation::Remove { path: path.clone() })
                    }
                    (None, None) => unreachable!(),
                }
                path.pop();
            }
        }
        (Value::Array(old_items), Value::Array(new_items)) => {
            let old_len = old_items.len();
            let new_len = new_items.len();

            // Runtime event/fill histories prepend and trim; point histories
            // append and trim. Express those as two tiny splices instead of
            // replacing every shifted array element.
            if old_len == new_len && old_len > 1 && new_items[1..] == old_items[..old_len - 1] {
                operations.push(WorkspaceDeltaOperation::Splice {
                    path: path.clone(),
                    index: 0,
                    delete_count: 0,
                    values: vec![new_items[0].clone()],
                });
                operations.push(WorkspaceDeltaOperation::Splice {
                    path: path.clone(),
                    index: new_len,
                    delete_count: 1,
                    values: Vec::new(),
                });
                return;
            }
            if old_len == new_len && old_len > 1 && new_items[..new_len - 1] == old_items[1..] {
                operations.push(WorkspaceDeltaOperation::Splice {
                    path: path.clone(),
                    index: 0,
                    delete_count: 1,
                    values: Vec::new(),
                });
                operations.push(WorkspaceDeltaOperation::Splice {
                    path: path.clone(),
                    index: new_len - 1,
                    delete_count: 0,
                    values: vec![new_items[new_len - 1].clone()],
                });
                return;
            }
            if new_len == old_len + 1 && new_items[1..] == old_items[..] {
                operations.push(WorkspaceDeltaOperation::Splice {
                    path: path.clone(),
                    index: 0,
                    delete_count: 0,
                    values: vec![new_items[0].clone()],
                });
                return;
            }
            if new_len == old_len + 1 && new_items[..old_len] == old_items[..] {
                operations.push(WorkspaceDeltaOperation::Splice {
                    path: path.clone(),
                    index: old_len,
                    delete_count: 0,
                    values: vec![new_items[old_len].clone()],
                });
                return;
            }
            if old_len == new_len + 1 && old_items[1..] == new_items[..] {
                operations.push(WorkspaceDeltaOperation::Splice {
                    path: path.clone(),
                    index: 0,
                    delete_count: 1,
                    values: Vec::new(),
                });
                return;
            }
            if old_len == new_len + 1 && old_items[..new_len] == new_items[..] {
                operations.push(WorkspaceDeltaOperation::Splice {
                    path: path.clone(),
                    index: new_len,
                    delete_count: 1,
                    values: Vec::new(),
                });
                return;
            }
            if old_len == new_len {
                for index in 0..old_len {
                    path.push(index.to_string());
                    push_workspace_delta(&old_items[index], &new_items[index], path, operations);
                    path.pop();
                }
                return;
            }

            let mut prefix = 0;
            while prefix < old_len && prefix < new_len && old_items[prefix] == new_items[prefix] {
                prefix += 1;
            }
            let mut suffix = 0;
            while suffix < old_len - prefix
                && suffix < new_len - prefix
                && old_items[old_len - 1 - suffix] == new_items[new_len - 1 - suffix]
            {
                suffix += 1;
            }
            operations.push(WorkspaceDeltaOperation::Splice {
                path: path.clone(),
                index: prefix,
                delete_count: old_len - prefix - suffix,
                values: new_items[prefix..new_len - suffix].to_vec(),
            });
        }
        _ => operations.push(WorkspaceDeltaOperation::Set {
            path: path.clone(),
            value: new.clone(),
        }),
    }
}

fn workspace_value_at_path_mut<'a>(
    root: &'a mut Value,
    path: &[String],
) -> std::io::Result<&'a mut Value> {
    let mut current = root;
    for segment in path {
        current = match current {
            Value::Object(map) => map.get_mut(segment).ok_or_else(|| {
                std::io::Error::new(
                    ErrorKind::InvalidData,
                    format!("workspace delta object path is missing: {segment}"),
                )
            })?,
            Value::Array(items) => {
                let index = segment.parse::<usize>().map_err(|_| {
                    std::io::Error::new(
                        ErrorKind::InvalidData,
                        format!("workspace delta array index is invalid: {segment}"),
                    )
                })?;
                items.get_mut(index).ok_or_else(|| {
                    std::io::Error::new(
                        ErrorKind::InvalidData,
                        format!("workspace delta array index is out of range: {index}"),
                    )
                })?
            }
            _ => {
                return Err(std::io::Error::new(
                    ErrorKind::InvalidData,
                    format!("workspace delta path crosses a scalar: {segment}"),
                ))
            }
        };
    }
    Ok(current)
}

fn apply_workspace_delta_operation(
    root: &mut Value,
    operation: &WorkspaceDeltaOperation,
) -> std::io::Result<()> {
    match operation {
        WorkspaceDeltaOperation::Set { path, value } => {
            if path.is_empty() {
                *root = value.clone();
                return Ok(());
            }
            let parent = workspace_value_at_path_mut(root, &path[..path.len() - 1])?;
            let segment = &path[path.len() - 1];
            match parent {
                Value::Object(map) => {
                    map.insert(segment.clone(), value.clone());
                    Ok(())
                }
                Value::Array(items) => {
                    let index = segment.parse::<usize>().map_err(|_| {
                        std::io::Error::new(ErrorKind::InvalidData, "invalid delta array index")
                    })?;
                    let slot = items.get_mut(index).ok_or_else(|| {
                        std::io::Error::new(
                            ErrorKind::InvalidData,
                            "delta array index out of range",
                        )
                    })?;
                    *slot = value.clone();
                    Ok(())
                }
                _ => Err(std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace delta set parent is scalar",
                )),
            }
        }
        WorkspaceDeltaOperation::Remove { path } => {
            if path.is_empty() {
                return Err(std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace delta cannot remove the root",
                ));
            }
            let parent = workspace_value_at_path_mut(root, &path[..path.len() - 1])?;
            let segment = &path[path.len() - 1];
            match parent {
                Value::Object(map) => map.remove(segment).map(|_| ()).ok_or_else(|| {
                    std::io::Error::new(ErrorKind::InvalidData, "delta remove key is missing")
                }),
                Value::Array(items) => {
                    let index = segment.parse::<usize>().map_err(|_| {
                        std::io::Error::new(ErrorKind::InvalidData, "invalid delta array index")
                    })?;
                    if index >= items.len() {
                        return Err(std::io::Error::new(
                            ErrorKind::InvalidData,
                            "delta remove index out of range",
                        ));
                    }
                    items.remove(index);
                    Ok(())
                }
                _ => Err(std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace delta remove parent is scalar",
                )),
            }
        }
        WorkspaceDeltaOperation::Splice {
            path,
            index,
            delete_count,
            values,
        } => {
            let target = workspace_value_at_path_mut(root, path)?;
            let items = target.as_array_mut().ok_or_else(|| {
                std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace delta splice target is not an array",
                )
            })?;
            let end = index.checked_add(*delete_count).ok_or_else(|| {
                std::io::Error::new(ErrorKind::InvalidData, "workspace delta splice overflow")
            })?;
            if *index > items.len() || end > items.len() {
                return Err(std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace delta splice range is out of bounds",
                ));
            }
            items.splice(*index..end, values.clone());
            Ok(())
        }
    }
}

fn load_workspace_value(path: &Path) -> std::io::Result<Value> {
    load_workspace_value_from_dir(path, &workspace_delta_dir(path))
}

fn load_workspace_value_from_dir(path: &Path, delta_dir: &Path) -> std::io::Result<Value> {
    let raw = std::fs::read(path)?;
    let mut current_chain_sha256 = bytes_sha256(&raw);
    let mut value: Value = serde_json::from_slice(&raw).map_err(|error| {
        std::io::Error::new(
            ErrorKind::InvalidData,
            format!("invalid workspace base JSON ({}): {error}", path.display()),
        )
    })?;
    let entries = match std::fs::read_dir(delta_dir) {
        Ok(entries) => entries,
        Err(error) if error.kind() == ErrorKind::NotFound => return Ok(value),
        Err(error) => return Err(error),
    };
    let started = std::time::Instant::now();
    let mut bytes = 0u64;
    let mut by_before = HashMap::<String, PathBuf>::new();
    let mut chain_schema = None;
    for entry in entries {
        let entry = entry?;
        if entry.path().extension().and_then(|ext| ext.to_str()) != Some("json") {
            continue;
        }
        let raw = std::fs::read(entry.path())?;
        bytes += raw.len() as u64;
        let record: WorkspaceDeltaRecord = serde_json::from_slice(&raw).map_err(|error| {
            std::io::Error::new(
                ErrorKind::InvalidData,
                format!(
                    "invalid workspace delta JSON ({}): {error}",
                    entry.path().display()
                ),
            )
        })?;
        if !matches!(
            record.schema_version,
            LEGACY_WORKSPACE_DELTA_SCHEMA_VERSION | WORKSPACE_DELTA_SCHEMA_VERSION
        ) {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                format!(
                    "unsupported workspace delta schema: {}",
                    record.schema_version
                ),
            ));
        }
        if chain_schema
            .replace(record.schema_version)
            .is_some_and(|schema| schema != record.schema_version)
        {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                "workspace delta chain mixes legacy and byte-chain schemas",
            ));
        }
        if record.schema_version == WORKSPACE_DELTA_SCHEMA_VERSION {
            verify_workspace_delta_record_bytes(&entry.path(), &raw)?;
        } else if !record.prev_chain_sha256.is_empty() || !record.record_sha256.is_empty() {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                "legacy workspace delta unexpectedly contains byte-chain fields",
            ));
        }
        if by_before
            .insert(record.before_sha256.clone(), entry.path())
            .is_some()
        {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                format!("workspace delta chain forks at {}", record.before_sha256),
            ));
        }
        if by_before.len() & 255 == 0 {
            tracing::info!(
                records = by_before.len(),
                bytes,
                "workspace recovery indexing deltas"
            );
        }
    }

    let mut current_hash = workspace_value_hash(&value)?;
    let mut applied = BTreeSet::new();
    while let Some(record_path) = by_before.get(&current_hash) {
        let raw = std::fs::read(record_path)?;
        bytes += raw.len() as u64;
        let record: WorkspaceDeltaRecord = serde_json::from_slice(&raw)?;
        if record.schema_version == WORKSPACE_DELTA_SCHEMA_VERSION {
            verify_workspace_delta_record_bytes(record_path, &raw)?;
        }
        if record.before_sha256 != current_hash
            || !matches!(
                record.schema_version,
                LEGACY_WORKSPACE_DELTA_SCHEMA_VERSION | WORKSPACE_DELTA_SCHEMA_VERSION
            )
        {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                "workspace delta changed during recovery",
            ));
        }
        if !applied.insert(current_hash.clone()) {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                "workspace delta chain contains a cycle",
            ));
        }
        if record.schema_version == WORKSPACE_DELTA_SCHEMA_VERSION
            && record.prev_chain_sha256 != current_chain_sha256
        {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                format!(
                    "workspace delta previous byte hash mismatch: expected={} actual={}",
                    current_chain_sha256, record.prev_chain_sha256
                ),
            ));
        }
        #[cfg(test)]
        if applied.len() == 1 {
            let control = workspace_replay_test_hook()
                .lock()
                .unwrap_or_else(|error| error.into_inner())
                .get(path)
                .cloned();
            if let Some(control) = control {
                wait_workspace_persistence_test_gate(&control);
            }
        }
        for operation in &record.operations {
            apply_workspace_delta_operation(&mut value, operation)?;
        }
        let actual_after = workspace_value_hash(&value)?;
        if actual_after != record.after_sha256 {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                format!(
                    "workspace delta after hash mismatch: expected={} actual={actual_after}",
                    record.after_sha256
                ),
            ));
        }
        current_hash = actual_after;
        if record.schema_version == WORKSPACE_DELTA_SCHEMA_VERSION {
            current_chain_sha256 = record.record_sha256;
        }
        if applied.len() & 255 == 0 {
            tracing::info!(
                records = applied.len(),
                bytes,
                "workspace recovery replaying deltas"
            );
        }
    }
    if applied.len() != by_before.len() {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace delta chain has unreachable or reordered records",
        ));
    }
    tracing::info!(
        indexed = by_before.len(),
        applied = applied.len(),
        bytes,
        elapsed_ms = started.elapsed().as_millis(),
        "workspace recovery complete"
    );
    Ok(value)
}

// P0 deliberately archived the original 8.36 GB. Retire only its exact paired
// archive/backup format, replaying and verifying the hash in the archive name.
// Preserve one durable final checkpoint as the audit/recovery receipt, not the
// multi-gigabyte chain. Interrupted cleanup is retried at the next bootstrap.
fn retire_workspace_archives(path: &Path) -> std::io::Result<()> {
    let parent = path
        .parent()
        .ok_or_else(|| std::io::Error::other("workspace parent missing"))?;
    let name = path.file_name().unwrap().to_string_lossy();
    let prefix = format!("{name}.checkpoint-");
    for entry in std::fs::read_dir(parent)? {
        let entry = entry?;
        let entry_name = entry.file_name();
        let Some(hash) = entry_name
            .to_str()
            .and_then(|name| name.strip_prefix(&prefix))
            .and_then(|name| name.strip_suffix(".archive"))
        else {
            continue;
        };
        if hash.len() != 64
            || !hash.bytes().all(|byte| byte.is_ascii_hexdigit())
            || !entry.file_type()?.is_dir()
        {
            continue;
        }
        let backup = path.with_extension(format!("json.pre-checkpoint-{hash}.bak"));
        let receipt = path.with_extension(format!("json.retired-{hash}.bak"));
        if receipt.exists() {
            let value: Value = serde_json::from_slice(&std::fs::read(&receipt)?)?;
            if workspace_value_hash(&value)? != hash {
                return Err(std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace archive receipt hash mismatch",
                ));
            }
            File::open(&receipt)?.sync_all()?;
            File::open(parent)?.sync_all()?;
        } else {
            let value = load_workspace_value_from_dir(&backup, &entry.path())?;
            if workspace_value_hash(&value)? != hash {
                return Err(std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace archive terminal hash mismatch",
                ));
            }
            publish_workspace_checkpoint(&receipt, &value)?;
        }
        std::fs::remove_dir_all(entry.path())?;
        match std::fs::remove_file(&backup) {
            Ok(()) => {}
            Err(error) if error.kind() == ErrorKind::NotFound => {}
            Err(error) => return Err(error),
        }
        File::open(parent)?.sync_all()?;
        tracing::info!(
            checkpoint_sha256 = hash,
            "workspace archive retired; verified checkpoint retained"
        );
    }
    Ok(())
}

/// Explicit offline maintenance only: no EngineState, runtime, or broker client.
/// Preserve the original bytes for review; publish the validated checkpoint
/// before archiving the journal, so interruption cannot discard committed state.
pub(crate) fn checkpoint_workspace(path: &Path) -> std::io::Result<()> {
    let value = load_workspace_value(path)?;
    let hash = workspace_value_hash(&value)?;
    let backup = path.with_extension(format!("json.pre-checkpoint-{hash}.bak"));
    std::fs::hard_link(path, &backup)?;
    let body = serde_json::to_string_pretty(&value)? + "\n";
    crate::backfill_util::write_atomic(path, &body).map_err(std::io::Error::other)?;
    let deltas = workspace_delta_dir(path);
    if deltas.exists() {
        std::fs::rename(
            &deltas,
            path.with_extension(format!("json.checkpoint-{hash}.archive")),
        )?;
        File::open(path.parent().unwrap())?.sync_all()?;
    }
    tracing::info!(
        checkpoint_sha256 = hash,
        "workspace checkpoint published; original base and deltas archived"
    );
    Ok(())
}

fn confirmed_workspace_head(
    path: &Path,
    before: &WatchBotWorkspaceFile,
    before_value: &Value,
) -> std::io::Result<WorkspacePersistenceHead> {
    let typed_sha256 = workspace_value_hash(before_value)?;
    // This is deliberately O(all durable bytes), but not O(JSON replay). The
    // process-local receipt is trusted only after the complete byte chain is
    // re-derived, including the base and middle records.
    let durable_chain = verify_workspace_chain_bytes(path)?;
    if let Some(head) = &before.persistence_head {
        if head.typed_sha256 != typed_sha256 {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                "workspace cached typed precondition mismatch",
            ));
        }
        if durable_chain.delta_records == head.delta_records
            && durable_chain.raw_sha256 == head.raw_sha256
            && durable_chain.chain_sha256 == head.chain_sha256
        {
            return Ok(head.clone());
        }
        if durable_chain.delta_records == head.delta_records {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                format!(
                    "workspace cached byte-chain precondition mismatch: expected_raw={} expected_chain={}",
                    head.raw_sha256, head.chain_sha256
                ),
            ));
        }
        // A different process (including a rolling-upgrade writer) advanced or
        // compacted the chain. Revalidate the reachable chain below instead of
        // forking from the cached receipt.
    }

    // A process restart or a caller that has not committed this workspace yet
    // has no trusted head. Validate the complete chain once, then carry that
    // confirmed raw value forward so ordinary appends only inspect the tail.
    let raw_value = load_workspace_value(path)?;
    let recovered: WatchBotWorkspaceFile =
        serde_json::from_value(raw_value.clone()).map_err(|error| {
            std::io::Error::new(
                ErrorKind::InvalidData,
                format!("workspace raw projection is invalid: {error}"),
            )
        })?;
    if workspace_persistence_value(&recovered)? != *before_value {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace typed precondition mismatch",
        ));
    }
    if workspace_value_hash(&raw_value)? != durable_chain.raw_sha256 {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace byte-chain terminal state does not match full replay",
        ));
    }
    Ok(WorkspacePersistenceHead {
        raw_sha256: workspace_value_hash(&raw_value)?,
        raw_value,
        chain_sha256: durable_chain.chain_sha256,
        typed_sha256,
        delta_records: durable_chain.delta_records,
    })
}

/// Recovery after a durable save could not publish its candidate. Caller owns
/// the workspace commit guard. Replay and revalidate before replacing memory;
/// do not checkpoint or roundtrip away unknown raw fields.
pub(super) fn replay_workspace_after_publication_failure(
    data_root: &str,
    identity: &WatchBotWorkspaceFile,
) -> std::io::Result<WatchBotWorkspaceFile> {
    let path = workspace_file_path(
        data_root,
        &identity.user_id,
        &identity.mode,
        &identity.workspace_kind,
    );
    let raw_value = load_workspace_value(&path)?;
    let mut recovered: WatchBotWorkspaceFile = serde_json::from_value(raw_value)?;
    if recovered.user_id != identity.user_id
        || recovered.mode != identity.mode
        || recovered.workspace_kind != identity.workspace_kind
    {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace publication recovery identity mismatch",
        ));
    }
    let typed_value = workspace_persistence_value(&recovered)?;
    recovered.persistence_head = Some(confirmed_workspace_head(&path, &recovered, &typed_value)?);
    Ok(recovered)
}

// Scan metadata only, independently for each workspace. The oldest record's
// absolute mtime survives restarts; no local calendar or process-global clock.
fn workspace_delta_budget_exceeded(
    path: &Path,
    additional: u64,
    now: SystemTime,
) -> std::io::Result<bool> {
    let entries = match std::fs::read_dir(workspace_delta_dir(path)) {
        Ok(entries) => entries,
        Err(error) if error.kind() == ErrorKind::NotFound => {
            return Ok(additional >= WORKSPACE_DELTA_COMPACT_BYTES)
        }
        Err(error) => return Err(error),
    };
    let mut bytes = additional;
    let mut count = 0;
    let mut expired = false;
    for entry in entries {
        let entry = entry?;
        let metadata = entry.metadata()?;
        // Include interrupted temporary writes in the byte budget too.
        bytes = bytes.saturating_add(metadata.len());
        count += 1;
        expired |= now.duration_since(metadata.modified()?).unwrap_or_default()
            >= WORKSPACE_DELTA_COMPACT_AGE;
    }
    Ok(bytes >= WORKSPACE_DELTA_COMPACT_BYTES
        || count >= WORKSPACE_DELTA_COMPACT_RECORDS
        || expired)
}

fn save_workspace_delta(
    data_root: &str,
    before: &WatchBotWorkspaceFile,
    after: &mut WatchBotWorkspaceFile,
) -> std::io::Result<()> {
    save_workspace_delta_at(data_root, before, after, SystemTime::now())
}

fn save_workspace_delta_at(
    data_root: &str,
    before: &WatchBotWorkspaceFile,
    after: &mut WatchBotWorkspaceFile,
    now: SystemTime,
) -> std::io::Result<()> {
    let path = workspace_file_path(
        data_root,
        &after.user_id,
        &after.mode,
        &after.workspace_kind,
    );
    if !path.exists() {
        return save_workspace_file_with_head_inner(data_root, after);
    }
    let before_value = workspace_persistence_value(before)?;
    let after_value = workspace_persistence_value(after)?;
    // The base and delta chain may contain fields written by a newer binary.
    // Replay once when no confirmed process-local head exists; later appends
    // validate that head's tail record and apply only this binary's typed
    // operations so unknown fields survive without chain-length work.
    let confirmed = confirmed_workspace_head(&path, before, &before_value)?;
    let mut operations = Vec::new();
    push_workspace_delta(
        &before_value,
        &after_value,
        &mut Vec::new(),
        &mut operations,
    );
    let mut raw_after = confirmed.raw_value.clone();
    for operation in &operations {
        apply_workspace_delta_operation(&mut raw_after, operation)?;
    }
    // SPL-S4B explicitly retires this known field. Ordinary unknown fields
    // still survive the typed delta; record the removal in the same hash chain.
    let retired_paths = raw_after["jobs"].as_array().into_iter().flatten().enumerate()
        .filter(|(_, job)| job.pointer("/config/risk_policy/max_daily_entry_orders").is_some())
        .map(|(index, _)| vec!["jobs".into(), index.to_string(), "config".into(), "risk_policy".into(), "max_daily_entry_orders".into()])
        .collect::<Vec<_>>();
    for path in retired_paths {
        let operation = WorkspaceDeltaOperation::Remove { path };
        apply_workspace_delta_operation(&mut raw_after, &operation)?;
        operations.push(operation);
    }
    let before_sha256 = confirmed.raw_sha256.clone();
    let after_sha256 = workspace_value_hash(&raw_after)?;
    let after_typed_sha256 = workspace_value_hash(&after_value)?;
    let projected: WatchBotWorkspaceFile =
        serde_json::from_value(raw_after.clone()).map_err(|error| {
            std::io::Error::new(
                ErrorKind::InvalidData,
                format!("workspace updated raw projection is invalid: {error}"),
            )
        })?;
    if workspace_persistence_value(&projected)? != after_value {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace updated typed projection mismatch",
        ));
    }
    let mut next_head = WorkspacePersistenceHead {
        raw_value: raw_after.clone(),
        raw_sha256: after_sha256.clone(),
        chain_sha256: confirmed.chain_sha256.clone(),
        typed_sha256: after_typed_sha256,
        delta_records: confirmed.delta_records,
    };
    if operations.is_empty() {
        // No new record for an unchanged state. Maintenance may still fold an
        // expired chain, including workspaces whose producer has become idle.
        if workspace_delta_budget_exceeded(&path, 0, now)? {
            let replayed = load_workspace_value(&path)?;
            if replayed != confirmed.raw_value {
                return Err(std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace no-op compaction replay mismatch",
                ));
            }
            publish_workspace_checkpoint(&path, &raw_after)?;
            cleanup_workspace_deltas(&path);
            next_head.delta_records = 0;
            next_head.chain_sha256 = workspace_base_chain_sha256(&path)?;
        }
        after.persistence_head = Some(next_head);
        return Ok(());
    }
    if confirmed.raw_sha256 != before_sha256 {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            format!("workspace delta precondition mismatch: expected={before_sha256}"),
        ));
    }
    let record = WorkspaceDeltaRecord {
        schema_version: WORKSPACE_DELTA_SCHEMA_VERSION,
        before_sha256,
        after_sha256,
        prev_chain_sha256: confirmed.chain_sha256.clone(),
        record_sha256: String::new(),
        operations,
    };
    let mut record = record;
    let raw = workspace_delta_record_bytes(&mut record)?;
    if workspace_delta_budget_exceeded(&path, raw.len() as u64, now)? {
        // Compaction is a publication boundary. Re-run the complete logical
        // replay and byte-chain validation immediately before replacing the
        // base; a cached raw projection alone is not sufficient.
        let replayed = load_workspace_value(&path)?;
        if replayed != confirmed.raw_value {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                "workspace compaction replay mismatch",
            ));
        }
        publish_workspace_checkpoint(&path, &raw_after)?;
        cleanup_workspace_deltas(&path);
        let readback = load_workspace_value(&path)?;
        if readback != raw_after {
            return Err(std::io::Error::new(
                ErrorKind::InvalidData,
                "workspace compacted readback mismatch",
            ));
        }
        next_head.delta_records = 0;
        next_head.chain_sha256 = workspace_base_chain_sha256(&path)?;
        after.persistence_head = Some(next_head);
        return Ok(());
    }
    let delta_dir = workspace_delta_dir(&path);
    std::fs::create_dir_all(&delta_dir)?;
    let file_name = format!("{}.json", record.after_sha256);
    let final_path = delta_dir.join(&file_name);
    if final_path.exists() {
        let existing: WorkspaceDeltaRecord =
            serde_json::from_slice(&std::fs::read(&final_path)?)
                .map_err(|error| std::io::Error::new(ErrorKind::InvalidData, error))?;
        if existing == record {
            next_head.delta_records = next_head.delta_records.saturating_add(1);
            next_head.chain_sha256 = record.record_sha256.clone();
            after.persistence_head = Some(next_head);
            return Ok(());
        }
        return Err(std::io::Error::new(
            ErrorKind::AlreadyExists,
            format!("workspace delta hash collision ({})", final_path.display()),
        ));
    }
    let nonce = chrono::Utc::now().timestamp_nanos_opt().unwrap_or_default();
    let temp_path = delta_dir.join(format!(".{file_name}.{}.{nonce}.tmp", std::process::id()));
    let mut temp = OpenOptions::new()
        .create_new(true)
        .write(true)
        .open(&temp_path)?;
    use std::io::Write as _;
    temp.write_all(&raw)?;
    #[cfg(test)]
    pause_workspace_delta_fsync_for_test(&path);
    temp.sync_all()?;
    drop(temp);
    std::fs::rename(&temp_path, &final_path)?;
    File::open(&delta_dir)?.sync_all()?;
    let readback_raw = std::fs::read(&final_path)?;
    let readback = verify_workspace_delta_record_bytes(&final_path, &readback_raw)?;
    if readback != record {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace delta readback mismatch",
        ));
    }
    let expected_records = next_head.delta_records.saturating_add(1);
    let appended_chain = verify_workspace_chain_bytes(&path)?;
    if appended_chain.raw_sha256 != next_head.raw_sha256
        || appended_chain.chain_sha256 != record.record_sha256
        || appended_chain.delta_records != expected_records
    {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace delta chain changed during append",
        ));
    }
    next_head.delta_records = expected_records;
    next_head.chain_sha256 = appended_chain.chain_sha256;
    after.persistence_head = Some(next_head);
    Ok(())
}

pub(super) fn save_workspace_file_or_restore(
    data_root: &str,
    workspace: &mut WatchBotWorkspaceFile,
    durable_snapshot: WatchBotWorkspaceFile,
) -> Result<(), String> {
    let path = workspace_file_path(
        data_root,
        &workspace.user_id,
        &workspace.mode,
        &workspace.workspace_kind,
    );
    let _commit = workspace_commit_lock(&path).try_lock_owned().map_err(|_| {
        *workspace = durable_snapshot.clone();
        "다른 저장이 진행 중이어서 이번 변경을 저장하지 못했습니다".to_string()
    })?;
    save_workspace_file_or_restore_locked(data_root, workspace, durable_snapshot)
}

pub(super) fn save_workspace_file_or_restore_locked(
    data_root: &str,
    workspace: &mut WatchBotWorkspaceFile,
    durable_snapshot: WatchBotWorkspaceFile,
) -> Result<(), String> {
    let _metrics_stage = super::cycle_metrics::enter(super::cycle_metrics::Stage::Persistence);
    let _seq_order = event_seq_commit_lock();
    super::lifecycle::assign_pending_event_seqs(workspace);
    if let Err(error) = save_workspace_delta(data_root, &durable_snapshot, workspace) {
        *workspace = durable_snapshot;
        tracing::warn!(%error, "workspace durable commit failed; in-memory state restored");
        return Err("작업 저장 실패".to_string());
    }
    super::notifier::after_commit(data_root, workspace);
    Ok(())
}

fn path_workspace_key(user_dir: &Path, file: &Path, workspace_kind: &str) -> Option<WorkspaceKey> {
    let user_id = decode_user_path_segment(user_dir.file_name()?.to_str()?)?;
    let mode = mode_from_file(file)?;
    Some(super::workspace_key(&user_id, &mode, workspace_kind))
}

fn mark_kind_unavailable(
    report: &mut WorkspaceLoadReport,
    workspace_kind: &str,
    path: &Path,
    error: &dyn std::fmt::Display,
) {
    tracing::warn!(path = %path.display(), %error, "workspace kind directory unavailable");
    report.unavailable_workspace_kinds.insert(
        normalize_workspace_kind(workspace_kind),
        "작업 저장소 사용 불가".to_string(),
    );
}

fn mark_encoded_user_unavailable(
    report: &mut WorkspaceLoadReport,
    workspace_kind: &str,
    user_dir: &Path,
    path: &Path,
    error: &dyn std::fmt::Display,
) {
    let user_id = user_dir
        .file_name()
        .and_then(|value| value.to_str())
        .and_then(decode_user_path_segment);
    let Some(user_id) = user_id else {
        mark_kind_unavailable(report, workspace_kind, path, error);
        return;
    };
    tracing::warn!(path = %path.display(), %error, "workspace user directory unavailable");
    let cause = "작업 저장소 사용 불가".to_string();
    for mode in ["prod", "vps"] {
        report.unavailable_workspaces.insert(
            super::workspace_key(&user_id, mode, workspace_kind),
            cause.clone(),
        );
    }
}

fn load_workspace_dir(base: &Path, workspace_kind: &str, report: &mut WorkspaceLoadReport) {
    let users = match std::fs::read_dir(base) {
        Ok(users) => users,
        Err(error) if error.kind() == ErrorKind::NotFound => return,
        Err(error) => {
            mark_kind_unavailable(report, workspace_kind, base, &error);
            return;
        }
    };
    for user_entry in users {
        let user_dir = match user_entry {
            Ok(entry) => entry,
            Err(error) => {
                mark_kind_unavailable(report, workspace_kind, base, &error);
                continue;
            }
        };
        let Some(directory_name) = user_dir
            .path()
            .file_name()
            .and_then(|value| value.to_str())
            .map(str::to_string)
        else {
            mark_kind_unavailable(report, workspace_kind, &user_dir.path(), &"invalid path");
            continue;
        };
        if decode_user_path_segment(&directory_name).is_some() {
            load_encoded_workspace_user_dir(&user_dir.path(), workspace_kind, report);
        } else {
            load_and_migrate_legacy_workspace_user_dir(
                base,
                &user_dir.path(),
                &directory_name,
                workspace_kind,
                report,
            );
        }
    }
}

fn hydrate_legacy_protection_fields(
    value: &mut Value,
    workspace: &WatchBotWorkspaceFile,
) -> std::io::Result<bool> {
    fn hydrate(
        value: Option<&mut Value>,
        protection: &super::model::WatchBotProtection,
    ) -> std::io::Result<bool> {
        let Some(object) = value.and_then(Value::as_object_mut) else {
            return Ok(false);
        };
        let Value::Object(defaults) = serde_json::to_value(protection)? else {
            unreachable!()
        };
        let mut changed = false;
        for (key, value) in defaults {
            if let serde_json::map::Entry::Vacant(entry) = object.entry(key) {
                entry.insert(value);
                changed = true;
            }
        }
        Ok(changed)
    }
    let mut changed = false;
    if let Some(jobs) = value.get_mut("jobs").and_then(Value::as_array_mut) {
        for (raw, job) in jobs.iter_mut().zip(&workspace.jobs) {
            changed |= hydrate(raw.get_mut("runtime"), &job.runtime.protection)?;
            if let Some(rows) = raw.get_mut("stocks").and_then(Value::as_array_mut) {
                for (raw, row) in rows.iter_mut().zip(&job.stocks) {
                    changed |= hydrate(Some(raw), &row.protection)?;
                }
            }
            if let Some(positions) = raw
                .get_mut("ownership")
                .and_then(|v| v.get_mut("positions"))
                .and_then(Value::as_object_mut)
            {
                for (code, position) in &job.ownership.positions {
                    if let Some(raw) = positions.get_mut(code) {
                        changed |=
                            hydrate(raw.get_mut("accounting"), &position.accounting.protection)?;
                        changed |= hydrate(raw.get_mut("runtime"), &position.runtime.protection)?;
                    }
                }
            }
        }
    }
    Ok(changed)
}

fn hydrate_legacy_observation_fields(
    value: &mut Value,
    workspace: &mut WatchBotWorkspaceFile,
) -> std::io::Result<bool> {
    let raw_jobs = value
        .get_mut("jobs")
        .and_then(Value::as_array_mut)
        .ok_or_else(|| {
            std::io::Error::new(ErrorKind::InvalidData, "workspace jobs must be an array")
        })?;
    if raw_jobs.len() != workspace.jobs.len() {
        return Err(std::io::Error::new(
            ErrorKind::InvalidData,
            "workspace typed/raw job count mismatch",
        ));
    }
    let now_ms = chrono::Utc::now().timestamp_millis();
    let mut changed = false;
    for (raw_job, job) in raw_jobs.iter_mut().zip(workspace.jobs.iter_mut()) {
        let job_changed =
            super::observation::bootstrap_legacy(job, now_ms).map_err(std::io::Error::other)?;
        if !job_changed {
            continue;
        }
        let runtime = raw_job
            .get_mut("runtime")
            .and_then(Value::as_object_mut)
            .ok_or_else(|| {
                std::io::Error::new(
                    ErrorKind::InvalidData,
                    "workspace job runtime must be an object",
                )
            })?;
        runtime.insert(
            "observation_context".into(),
            serde_json::to_value(&job.runtime.observation_context)?,
        );
        match &job.runtime.observation_anchors {
            Some(anchors) => {
                runtime.insert("observation_anchors".into(), serde_json::to_value(anchors)?);
            }
            None => {
                runtime.remove("observation_anchors");
            }
        }
        match &job.runtime.observation_sources {
            Some(sources) => {
                runtime.insert("observation_sources".into(), serde_json::to_value(sources)?);
            }
            None => {
                runtime.remove("observation_sources");
            }
        }
        changed = true;
    }
    Ok(changed)
}

fn load_encoded_workspace_user_dir(
    user_dir: &Path,
    workspace_kind: &str,
    report: &mut WorkspaceLoadReport,
) {
    let files = match std::fs::read_dir(user_dir) {
        Ok(files) => files,
        Err(error) => {
            mark_encoded_user_unavailable(report, workspace_kind, user_dir, user_dir, &error);
            return;
        }
    };
    for file_entry in files {
        let file = match file_entry {
            Ok(file) => file,
            Err(error) => {
                mark_encoded_user_unavailable(report, workspace_kind, user_dir, user_dir, &error);
                continue;
            }
        };
        if file.path().extension().and_then(|ext| ext.to_str()) != Some("json") {
            continue;
        }
        let Some(path_key) = path_workspace_key(user_dir, &file.path(), workspace_kind) else {
            mark_encoded_user_unavailable(
                report,
                workspace_kind,
                user_dir,
                &file.path(),
                &"invalid encoded path",
            );
            continue;
        };
        let mut value = match load_workspace_value(&file.path()) {
            Ok(value) => value,
            Err(error) => {
                tracing::warn!(path = %file.path().display(), %error, "workspace file unreadable");
                report.unavailable_workspaces.insert(path_key, "작업 상태 복구 실패".to_string());
                continue;
            }
        };
        let mut workspace = match serde_json::from_value::<WatchBotWorkspaceFile>(value.clone()) {
            Ok(workspace) => workspace,
            Err(error) => {
                tracing::warn!(path = %file.path().display(), %error, "workspace JSON corrupt");
                report.unavailable_workspaces.insert(path_key, "작업 상태 복구 실패".to_string());
                continue;
            }
        };
        workspace.user_id = sanitize_user_id(&workspace.user_id);
        workspace.mode = normalize_mode_str(&workspace.mode);
        workspace.workspace_kind = normalize_workspace_kind(workspace_kind);
        let content_key = super::workspace_key(
            &workspace.user_id,
            &workspace.mode,
            &workspace.workspace_kind,
        );
        if content_key != path_key {
            tracing::warn!(path = %file.path().display(), "workspace path identity and body identity differ");
            let cause = "작업 상태 복구 실패".to_string();
            report
                .unavailable_workspaces
                .insert(path_key, cause.clone());
            report.unavailable_workspaces.insert(content_key, cause);
            continue;
        }
        // Bootstrap has no workspace writers yet. Validate the full reachable
        // chain and schema/identity before publishing, then retire old records.
        let protection_upgraded = match hydrate_legacy_protection_fields(&mut value, &workspace) {
            Ok(changed) => changed,
            Err(error) => {
                tracing::warn!(path = %file.path().display(), %error, "workspace protection upgrade failed");
                report.unavailable_workspaces.insert(path_key, "작업 상태 복구 실패".to_string());
                continue;
            }
        };
        let observation_upgraded =
            match hydrate_legacy_observation_fields(&mut value, &mut workspace) {
                Ok(changed) => changed,
                Err(error) => {
                    tracing::warn!(path = %file.path().display(), %error, "workspace observation upgrade failed");
                    report.unavailable_workspaces.insert(path_key, "작업 상태 복구 실패".to_string());
                    continue;
                }
            };
        if protection_upgraded || observation_upgraded || workspace_delta_dir(&file.path()).exists()
        {
            if let Err(error) = publish_workspace_checkpoint(&file.path(), &value) {
                tracing::warn!(path = %file.path().display(), %error, "workspace startup checkpoint failed");
                report.unavailable_workspaces.insert(path_key, "작업 상태 복구 실패".to_string());
                continue;
            }
            cleanup_workspace_deltas(&file.path());
        }
        if let Err(error) = retire_workspace_archives(&file.path()) {
            tracing::error!(path = %file.path().display(), %error, "workspace archive retirement failed; originals retained for retry");
        }
        workspace
            .jobs
            .sort_by(|left, right| right.config.updated_at.cmp(&left.config.updated_at));
        report.workspaces.push(workspace);
    }
}

fn load_and_migrate_legacy_workspace_user_dir(
    base: &Path,
    user_dir: &Path,
    directory_name: &str,
    workspace_kind: &str,
    report: &mut WorkspaceLoadReport,
) {
    let files = match std::fs::read_dir(user_dir) {
        Ok(files) => files,
        Err(error) => {
            mark_kind_unavailable(report, workspace_kind, user_dir, &error);
            return;
        }
    };
    let mut workspaces = Vec::new();
    let mut raw_user_id: Option<String> = None;
    for file_entry in files {
        let file = match file_entry {
            Ok(file) => file,
            Err(error) => {
                mark_kind_unavailable(report, workspace_kind, user_dir, &error);
                return;
            }
        };
        if file.path().extension().and_then(|ext| ext.to_str()) != Some("json") {
            continue;
        }
        let Some(path_mode) = mode_from_file(&file.path()) else {
            mark_kind_unavailable(report, workspace_kind, &file.path(), &"invalid legacy mode");
            return;
        };
        let raw = match std::fs::read_to_string(file.path()) {
            Ok(raw) => raw,
            Err(error) => {
                mark_kind_unavailable(report, workspace_kind, &file.path(), &error);
                return;
            }
        };
        let mut workspace = match serde_json::from_str::<WatchBotWorkspaceFile>(&raw) {
            Ok(workspace) => workspace,
            Err(error) => {
                mark_kind_unavailable(report, workspace_kind, &file.path(), &error);
                return;
            }
        };
        workspace.user_id = sanitize_user_id(&workspace.user_id);
        workspace.mode = normalize_mode_str(&workspace.mode);
        workspace.workspace_kind = normalize_workspace_kind(workspace_kind);
        if legacy_sanitize_path_segment(&workspace.user_id) != directory_name
            || workspace.mode != path_mode
        {
            let key = super::workspace_key(
                &workspace.user_id,
                &workspace.mode,
                &workspace.workspace_kind,
            );
            tracing::warn!(path = %file.path().display(), "legacy workspace path identity and body identity differ");
            report.unavailable_workspaces.insert(key, "이전 형식 작업 저장소 변환 실패".to_string());
            mark_kind_unavailable(
                report,
                workspace_kind,
                user_dir,
                &"ambiguous legacy identity",
            );
            return;
        }
        if raw_user_id
            .as_ref()
            .is_some_and(|existing| existing != &workspace.user_id)
        {
            mark_kind_unavailable(
                report,
                workspace_kind,
                user_dir,
                &"colliding legacy identities",
            );
            return;
        }
        raw_user_id = Some(workspace.user_id.clone());
        workspace
            .jobs
            .sort_by(|left, right| right.config.updated_at.cmp(&left.config.updated_at));
        workspaces.push(workspace);
    }
    let Some(raw_user_id) = raw_user_id else {
        return;
    };
    let target_dir = base.join(encode_user_path_segment(&raw_user_id));
    if target_dir.exists() {
        for workspace in &workspaces {
            tracing::warn!(target = %target_dir.display(), "legacy workspace migration target already exists");
            let cause = "이전 형식 작업 저장소 변환 실패".to_string();
            for alias in [&workspace.user_id, directory_name] {
                report.unavailable_workspaces.insert(
                    super::workspace_key(alias, &workspace.mode, &workspace.workspace_kind),
                    cause.clone(),
                );
            }
        }
        return;
    }
    if let Err(error) = std::fs::rename(user_dir, &target_dir) {
        for workspace in &workspaces {
            tracing::warn!(from = %user_dir.display(), to = %target_dir.display(), %error, "legacy workspace directory migration failed");
            let cause = "이전 형식 작업 저장소 변환 실패".to_string();
            for alias in [&workspace.user_id, directory_name] {
                report.unavailable_workspaces.insert(
                    super::workspace_key(alias, &workspace.mode, &workspace.workspace_kind),
                    cause.clone(),
                );
            }
        }
        return;
    }
    // This loader publishes the renamed legacy workspaces in the current
    // process, so migrate enabled jobs before they can start. Preserve raw
    // unknown fields exactly as the encoded-directory bootstrap does.
    for workspace in &mut workspaces {
        let path = target_dir.join(format!("{}.json", workspace.mode));
        let mut value = match load_workspace_value(&path) {
            Ok(value) => value,
            Err(error) => {
                mark_kind_unavailable(report, workspace_kind, &path, &error);
                return;
            }
        };
        let protection = match hydrate_legacy_protection_fields(&mut value, workspace) {
            Ok(changed) => changed,
            Err(error) => {
                mark_kind_unavailable(report, workspace_kind, &path, &error);
                return;
            }
        };
        let observation = match hydrate_legacy_observation_fields(&mut value, workspace) {
            Ok(changed) => changed,
            Err(error) => {
                mark_kind_unavailable(report, workspace_kind, &path, &error);
                return;
            }
        };
        if protection || observation || workspace_delta_dir(&path).exists() {
            if let Err(error) = publish_workspace_checkpoint(&path, &value) {
                mark_kind_unavailable(report, workspace_kind, &path, &error);
                return;
            }
            cleanup_workspace_deltas(&path);
        }
    }
    report.workspaces.extend(workspaces);
}

fn mark_legacy_kind_unavailable(
    report: &mut WorkspaceLoadReport,
    path: &Path,
    error: &dyn std::fmt::Display,
) {
    for kind in [
        WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
    ] {
        mark_kind_unavailable(report, kind, path, error);
    }
}

fn read_monolithic_user_workspaces(
    user_dir: &Path,
    staged: bool,
    report: &mut WorkspaceLoadReport,
) -> Option<(String, Vec<WatchBotWorkspaceFile>)> {
    let directory_name = match user_dir
        .file_name()
        .and_then(|value| value.to_str())
        .map(str::to_string)
    {
        Some(directory_name) => directory_name,
        None => {
            mark_legacy_kind_unavailable(report, user_dir, &"invalid legacy user path");
            return None;
        }
    };
    let staged_user_id = if staged {
        match decode_user_path_segment(&directory_name) {
            Some(user_id) => Some(user_id),
            None => {
                mark_legacy_kind_unavailable(
                    report,
                    user_dir,
                    &"invalid staged legacy user identity",
                );
                return None;
            }
        }
    } else {
        None
    };
    let files = match std::fs::read_dir(user_dir) {
        Ok(files) => files,
        Err(error) => {
            mark_legacy_kind_unavailable(report, user_dir, &error);
            return None;
        }
    };
    let mut legacy_workspaces = Vec::new();
    let mut raw_user_id: Option<String> = None;
    for file_entry in files {
        let file = match file_entry {
            Ok(file) => file,
            Err(error) => {
                mark_legacy_kind_unavailable(report, user_dir, &error);
                return None;
            }
        };
        if file.path().extension().and_then(|ext| ext.to_str()) != Some("json") {
            continue;
        }
        let Some(path_mode) = mode_from_file(&file.path()) else {
            mark_legacy_kind_unavailable(report, &file.path(), &"invalid legacy mode");
            return None;
        };
        let raw = match std::fs::read_to_string(file.path()) {
            Ok(raw) => raw,
            Err(error) => {
                mark_legacy_kind_unavailable(report, &file.path(), &error);
                return None;
            }
        };
        let mut legacy_workspace = match serde_json::from_str::<WatchBotWorkspaceFile>(&raw) {
            Ok(workspace) => workspace,
            Err(error) => {
                mark_legacy_kind_unavailable(report, &file.path(), &error);
                return None;
            }
        };
        legacy_workspace.user_id = sanitize_user_id(&legacy_workspace.user_id);
        legacy_workspace.mode = normalize_mode_str(&legacy_workspace.mode);
        let path_identity_matches = if let Some(staged_user_id) = staged_user_id.as_deref() {
            legacy_workspace.user_id == staged_user_id
        } else {
            legacy_sanitize_path_segment(&legacy_workspace.user_id) == directory_name
        };
        if !path_identity_matches || legacy_workspace.mode != path_mode {
            for kind in [
                WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            ] {
                tracing::warn!(path = %file.path().display(), "legacy workspace path identity and body identity differ");
                report.unavailable_workspaces.insert(
                    super::workspace_key(&legacy_workspace.user_id, &path_mode, kind),
                    "이전 형식 작업 저장소 변환 실패".to_string(),
                );
            }
            mark_legacy_kind_unavailable(report, user_dir, &"ambiguous monolithic legacy identity");
            return None;
        }
        if raw_user_id
            .as_ref()
            .is_some_and(|existing| existing != &legacy_workspace.user_id)
        {
            mark_legacy_kind_unavailable(
                report,
                user_dir,
                &"colliding monolithic legacy identities",
            );
            return None;
        }
        raw_user_id = Some(legacy_workspace.user_id.clone());
        legacy_workspaces.push(legacy_workspace);
    }

    let raw_user_id = raw_user_id.or(staged_user_id)?;
    let mut split = Vec::new();
    for mut legacy_workspace in legacy_workspaces {
        let mut split_workspaces: HashMap<String, WatchBotWorkspaceFile> = HashMap::new();
        for job in legacy_workspace.jobs.drain(..) {
            let workspace_kind = workspace_kind_for_job(job.config.dry_run);
            let entry = split_workspaces
                .entry(workspace_kind.clone())
                .or_insert_with(|| {
                    empty_workspace(
                        &legacy_workspace.user_id,
                        &legacy_workspace.mode,
                        &workspace_kind,
                    )
                });
            entry.updated_at = legacy_workspace.updated_at.clone();
            entry.kill_switch = legacy_workspace.kill_switch;
            entry.settings = legacy_workspace.settings.clone();
            entry.job_revision_clock = legacy_workspace.job_revision_clock;
            entry.jobs.push(job);
        }
        for mut workspace in split_workspaces.into_values() {
            workspace
                .jobs
                .sort_by(|left, right| right.config.updated_at.cmp(&left.config.updated_at));
            split.push(workspace);
        }
    }
    Some((raw_user_id, split))
}

fn mark_monolithic_migration_unavailable(
    report: &mut WorkspaceLoadReport,
    workspaces: &[WatchBotWorkspaceFile],
    cause: String,
) {
    tracing::warn!(%cause, "monolithic legacy workspace migration failed");
    let cause = "이전 형식 작업 저장소 변환 실패".to_string();
    for workspace in workspaces {
        report.unavailable_workspaces.insert(
            super::workspace_key(
                &workspace.user_id,
                &workspace.mode,
                &workspace.workspace_kind,
            ),
            cause.clone(),
        );
    }
}

fn workspace_file_matches(path: &Path, expected: &WatchBotWorkspaceFile) -> bool {
    load_workspace_value(path)
        .ok()
        .and_then(|actual| {
            workspace_persistence_value(expected)
                .ok()
                .map(|expected| actual == expected)
        })
        .unwrap_or(false)
}

fn complete_staged_monolithic_migration(
    data_root: &str,
    staged_dir: &Path,
    workspaces: &[WatchBotWorkspaceFile],
    report: &mut WorkspaceLoadReport,
) {
    for workspace in workspaces {
        let target = workspace_file_path(
            data_root,
            &workspace.user_id,
            &workspace.mode,
            &workspace.workspace_kind,
        );
        if target.exists() && !workspace_file_matches(&target, workspace) {
            mark_monolithic_migration_unavailable(
                report,
                workspaces,
                format!(
                    "monolithic legacy 이행 대상이 다른 내용으로 이미 존재합니다 ({})",
                    target.display()
                ),
            );
            return;
        }
        if !target.exists() {
            if let Err(error) = save_workspace_file(data_root, workspace) {
                mark_monolithic_migration_unavailable(
                    report,
                    workspaces,
                    format!(
                        "monolithic legacy 이행 대상 저장에 실패했습니다 ({}): {error}",
                        target.display()
                    ),
                );
                return;
            }
        }
    }
    if let Err(error) = std::fs::remove_dir_all(staged_dir) {
        mark_monolithic_migration_unavailable(
            report,
            workspaces,
            format!(
                "monolithic legacy staged 원본 회수에 실패했습니다 ({}): {error}",
                staged_dir.display()
            ),
        );
        return;
    }
    if let Some(parent) = staged_dir.parent() {
        if let Ok(directory) = File::open(parent) {
            let _ = directory.sync_all();
        }
    }
}

fn migrate_monolithic_directory(
    data_root: &str,
    user_dir: &Path,
    staging_base: &Path,
    staged: bool,
    report: &mut WorkspaceLoadReport,
) {
    let Some((raw_user_id, workspaces)) = read_monolithic_user_workspaces(user_dir, staged, report)
    else {
        return;
    };
    if workspaces.is_empty() {
        return;
    }
    if staged {
        complete_staged_monolithic_migration(data_root, user_dir, &workspaces, report);
        return;
    }

    for workspace in &workspaces {
        let target = workspace_file_path(
            data_root,
            &workspace.user_id,
            &workspace.mode,
            &workspace.workspace_kind,
        );
        if target.exists() {
            mark_monolithic_migration_unavailable(
                report,
                &workspaces,
                format!(
                    "monolithic legacy 이행 대상이 이미 존재해 자동 선택을 거부했습니다 ({})",
                    target.display()
                ),
            );
            return;
        }
    }
    if let Err(error) = std::fs::create_dir_all(staging_base) {
        mark_monolithic_migration_unavailable(
            report,
            &workspaces,
            format!(
                "monolithic legacy staging 디렉터리를 만들 수 없습니다 ({}): {error}",
                staging_base.display()
            ),
        );
        return;
    }
    let staged_dir = staging_base.join(encode_user_path_segment(&raw_user_id));
    if staged_dir.exists() {
        mark_monolithic_migration_unavailable(
            report,
            &workspaces,
            format!(
                "monolithic legacy staging identity가 이미 존재합니다 ({})",
                staged_dir.display()
            ),
        );
        return;
    }
    if let Err(error) = std::fs::rename(user_dir, &staged_dir) {
        mark_monolithic_migration_unavailable(
            report,
            &workspaces,
            format!(
                "monolithic legacy 원자 staging에 실패했습니다 ({} -> {}): {error}",
                user_dir.display(),
                staged_dir.display()
            ),
        );
        return;
    }
    if let Ok(directory) = File::open(staging_base) {
        let _ = directory.sync_all();
    }
    if let Some(parent) = user_dir.parent() {
        if let Ok(directory) = File::open(parent) {
            let _ = directory.sync_all();
        }
    }
    complete_staged_monolithic_migration(data_root, &staged_dir, &workspaces, report);
}

fn migrate_monolithic_tree(
    data_root: &str,
    base: &Path,
    staging_base: &Path,
    staged: bool,
    report: &mut WorkspaceLoadReport,
) {
    let users = match std::fs::read_dir(base) {
        Ok(users) => users,
        Err(error) if error.kind() == ErrorKind::NotFound => return,
        Err(error) => {
            mark_legacy_kind_unavailable(report, base, &error);
            return;
        }
    };
    for user_entry in users {
        let user_dir = match user_entry {
            Ok(entry) => entry,
            Err(error) => {
                mark_legacy_kind_unavailable(report, base, &error);
                continue;
            }
        };
        migrate_monolithic_directory(data_root, &user_dir.path(), staging_base, staged, report);
    }
}

fn migrate_monolithic_legacy_workspaces(data_root: &str, report: &mut WorkspaceLoadReport) {
    let auto_trading = Path::new(data_root).join("auto-trading");
    let staging_base = auto_trading.join("watch-jobs-migrating");
    migrate_monolithic_tree(data_root, &staging_base, &staging_base, true, report);
    migrate_monolithic_tree(
        data_root,
        &auto_trading.join("watch-jobs"),
        &staging_base,
        false,
        report,
    );
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn workspace_checkpoint_roundtrips_computed_float_metrics() {
        let test_temp = isolated_path("float-checkpoint-roundtrip");
        let root = test_temp.path().join("data");
        std::fs::create_dir_all(&root).unwrap();
        let path = root.join("workspace.json");
        let reported_return = f64::from_bits((1200.0_f64 / 1_000_000.0).to_bits() + 1);
        let mut metrics = vec![(reported_return, 1200.0_f64 / 1_000_000.0 * 100.0)];
        let mut seed = 0x9e37_79b9_7f4a_7c15_u64;
        for _ in 0..512 {
            seed ^= seed << 13;
            seed ^= seed >> 7;
            seed ^= seed << 17;
            let holding = (seed % 1_000_000) as f64;
            metrics.push((holding / 1_000_000.0, holding / 1_000_000.0 * 100.0));
        }
        for (index, (total_return_pct, holding_ratio_pct)) in metrics.into_iter().enumerate() {
            let value = serde_json::json!({
                "total_return_pct": total_return_pct,
                "holding_ratio_pct": holding_ratio_pct,
            });
            publish_workspace_checkpoint(&path, &value)
                .unwrap_or_else(|error| panic!("checkpoint {index} failed: {error}"));
            let saved: Value = serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
            assert_eq!(saved, value, "checkpoint {index} changed on reload");
        }
    }

    #[test]
    fn the_decision_record_is_not_persisted_in_ownership_copies() {
        let record = serde_json::json!({"signal_action": "hold", "signal_reason": "r", "conditions": [], "indicators": []});
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        let job: super::super::WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "config": {"id": "j", "name": "j", "strategy_name": "fixture"},
            "stocks": [{"code": "005930", "last_explain": record}],
            "ownership": {"positions": {"005930": {
                "stock": {"code": "005930"},
                "accounting": {"code": "005930", "last_explain": record},
                "runtime": {"code": "005930", "last_explain": record}
            }}},
        })).unwrap();
        assert!(job.stocks[0].last_explain.is_some());
        assert!(job.ownership.positions["005930"].runtime.last_explain.is_some());
        workspace.jobs.push(job);
        let saved = workspace_persistence_value(&workspace).unwrap();
        let position = &saved["jobs"][0]["ownership"]["positions"]["005930"];
        assert!(position["accounting"].get("last_explain").is_none());
        assert!(position["runtime"].get("last_explain").is_none());
    }

    #[test]
    fn persisted_jobs_write_vi_option_only_under_canonical_key() {
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        for (id, on) in [("on", true), ("off", false)] {
            workspace.jobs.push(serde_json::from_value(serde_json::json!({
                "config": {"id": id, "name": id, "strategy_name": "fixture", "block_buy_on_vi": on},
            })).unwrap());
        }
        let saved = workspace_persistence_value(&workspace).unwrap();
        // #89: the legacy rollback mirror is gone; only the canonical key is written.
        assert!(saved["jobs"][0]["config"].get("block_buy_on_market_halt").is_none());
        assert!(saved["jobs"][1]["config"].get("block_buy_on_market_halt").is_none());
        assert_eq!(saved["jobs"][0]["config"]["block_buy_on_vi"], true);
        assert_eq!(saved["jobs"][1]["config"]["block_buy_on_vi"], false);
        // API responses already keep the new key only.
        let api = serde_json::to_value(&workspace.jobs[0]).unwrap();
        assert!(api["config"].get("block_buy_on_market_halt").is_none());
    }

    #[test]
    fn migrated_job_edit_saves_against_checkpoint_without_migration_marker() {
        for migrated in [false, true] {
            let test_temp = isolated_path("migration-marker-delta");
            let root = test_temp.path().join("data");
            let mut before = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
            before.jobs.push(serde_json::from_value(serde_json::json!({
                "config": {"id": "j", "name": "j", "strategy_name": "fixture",
                    "block_buy_on_market_halt": true},
            })).unwrap());
            save_workspace_file(root.to_str().unwrap(), &before).unwrap();
            let path = workspace_file_path(
                root.to_str().unwrap(), "operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
            );
            // Rewrite as the previous version saved it: legacy key only.
            let mut raw: Value = serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
            for key in ["vi_block_migrated_from_market_halt", "block_buy_on_vi"] {
                raw["jobs"][0]["config"].as_object_mut().unwrap().remove(key);
            }
            raw["jobs"][0]["config"]["block_buy_on_market_halt"] = Value::Bool(true);
            std::fs::write(&path, serde_json::to_vec_pretty(&raw).unwrap()).unwrap();
            let before: WatchBotWorkspaceFile = serde_json::from_value(raw).unwrap();
            assert!(before.jobs[0].config.vi_guard.vi_block_migrated_from_market_halt);

            let mut after = before.clone();
            after.job_revision_clock += 1;
            // The user saves again with the new key; marker true = unchanged edit.
            after.jobs[0].config.vi_guard.vi_block_migrated_from_market_halt = migrated;
            save_workspace_delta(root.to_str().unwrap(), &before, &mut after)
                .unwrap_or_else(|error| panic!("migrated={migrated}: {error}"));
            let saved = load_workspace_value(&path).unwrap();
            let reloaded: WatchBotWorkspaceFile = serde_json::from_value(saved).unwrap();
            assert!(reloaded.jobs[0].config.vi_guard.block_buy_on_vi);
            assert_eq!(reloaded.jobs[0].config.vi_guard.vi_block_migrated_from_market_halt, migrated);
        }
    }

    #[test]
    fn legacy_mirror_checkpoint_delta_edit_keeps_canonical_value_then_compacts_away() {
        for (initial, inverted) in [(true, false), (false, true)] {
            let test_temp = isolated_path("legacy-mirror-delta");
            let root = test_temp.path().join("data");
            let root_str = root.to_str().unwrap();
            let mut seeded = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
            seeded.jobs.push(serde_json::from_value(serde_json::json!({
                "config": {"id": "j", "name": "j", "strategy_name": "fixture",
                    "block_buy_on_vi": initial},
            })).unwrap());
            save_workspace_file(root_str, &seeded).unwrap();
            let path = workspace_file_path(
                root_str, "operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
            );
            // Recreate a checkpoint written by #84: both keys carry one value.
            let mut raw: Value = serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
            raw["jobs"][0]["config"]["block_buy_on_market_halt"] = Value::Bool(initial);
            std::fs::write(&path, serde_json::to_vec_pretty(&raw).unwrap()).unwrap();

            let mut before: WatchBotWorkspaceFile = serde_json::from_value(raw).unwrap();
            assert_eq!(before.jobs[0].config.vi_guard.block_buy_on_vi, initial);
            let mut after = before.clone();
            after.job_revision_clock += 1;
            after.jobs[0].config.vi_guard.block_buy_on_vi = inverted;
            save_workspace_delta(root_str, &before, &mut after)
                .unwrap_or_else(|error| panic!("{initial}->{inverted} first delta: {error}"));

            // A second delta (rename) must still accept the chain.
            before = after.clone();
            after = before.clone();
            after.job_revision_clock += 1;
            after.jobs[0].config.name = "renamed".into();
            save_workspace_delta(root_str, &before, &mut after)
                .unwrap_or_else(|error| panic!("{initial}->{inverted} second delta: {error}"));

            // The stale legacy value in the base must not undo the canonical save.
            let reloaded: WatchBotWorkspaceFile =
                serde_json::from_value(load_workspace_value(&path).unwrap()).unwrap();
            assert_eq!(
                reloaded.jobs[0].config.vi_guard.block_buy_on_vi, inverted,
                "{initial}->{inverted}"
            );
            assert_eq!(reloaded.jobs[0].config.name, "renamed");

            // A full checkpoint drops the retired legacy key.
            save_workspace_file(root_str, &reloaded).unwrap();
            let compacted: Value = serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
            assert!(
                compacted["jobs"][0]["config"].get("block_buy_on_market_halt").is_none(),
                "{initial}->{inverted}"
            );
            assert_eq!(compacted["jobs"][0]["config"]["block_buy_on_vi"], inverted);
        }
    }

    fn isolated_path(label: &str) -> crate::test_temp::TestTempDir {
        crate::test_temp::TestTempDir::new(&format!("mytradingdesk-{label}"))
    }

    fn workspace_with_delta_chain(
        label: &str,
        records: u64,
    ) -> (crate::test_temp::TestTempDir, WatchBotWorkspaceFile, PathBuf) {
        let test_temp = isolated_path(label);
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        for revision in 1..=records {
            let before = workspace.clone();
            workspace.job_revision_clock = revision;
            workspace.updated_at = format!("revision-{revision}");
            save_workspace_delta(root.to_str().unwrap(), &before, &mut workspace).unwrap();
        }
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "operator",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        (test_temp, workspace, path)
    }

    fn ordered_delta_paths(path: &Path) -> Vec<PathBuf> {
        let base: Value = serde_json::from_slice(&std::fs::read(path).unwrap()).unwrap();
        let mut current = workspace_value_hash(&base).unwrap();
        let mut by_before = HashMap::new();
        for entry in std::fs::read_dir(workspace_delta_dir(path)).unwrap() {
            let path = entry.unwrap().path();
            if path.extension().and_then(|ext| ext.to_str()) != Some("json") {
                continue;
            }
            let record: WorkspaceDeltaRecord =
                serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
            by_before.insert(record.before_sha256, (record.after_sha256, path));
        }
        let mut ordered = Vec::new();
        while let Some((after, path)) = by_before.remove(&current) {
            current = after;
            ordered.push(path);
        }
        assert!(
            by_before.is_empty(),
            "fixture chain must be fully reachable"
        );
        ordered
    }

    fn assert_cached_append_fails_closed(
        root: &Path,
        workspace: &WatchBotWorkspaceFile,
        marker: &str,
    ) {
        let before = workspace.clone();
        let mut after = before.clone();
        after.job_revision_clock = after.job_revision_clock.saturating_add(1);
        after.updated_at = marker.to_string();
        assert!(
            save_workspace_delta(root.to_str().unwrap(), &before, &mut after).is_err(),
            "corrupt chain must reject append: {marker}"
        );
    }

    #[test]
    fn corrupt_workspace_is_unavailable_and_never_replaced_with_empty() {
        let test_temp = isolated_path("corrupt-workspace");
        let root = test_temp.path().join("data");
        let file = root
            .join("auto-trading")
            .join("watch-jobs-live-order")
            .join(encode_user_path_segment("operator"))
            .join("prod.json");
        std::fs::create_dir_all(file.parent().unwrap()).unwrap();
        std::fs::write(&file, b"{ definitely-not-json").unwrap();

        let report = load_all_workspaces(root.to_str().unwrap());
        let key =
            super::super::workspace_key("operator", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        assert!(report.workspaces.is_empty());
        assert!(report.unavailable_workspaces.contains_key(&key));
        let mut state = super::super::WatchBotState {
            workspaces: HashMap::new(),
            unavailable_workspaces: report.unavailable_workspaces,
            unavailable_workspace_kinds: report.unavailable_workspace_kinds,
        };
        assert!(super::super::available_workspace_mut(
            &mut state,
            &key,
            "operator",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        )
        .is_err());
        assert_eq!(
            std::fs::read_to_string(&file).unwrap(),
            "{ definitely-not-json"
        );
    }

    #[test]
    fn corrupt_exact_workspace_does_not_block_another_user() {
        let test_temp = isolated_path("corrupt-exact-scope");
        let root = test_temp.path().join("data");
        let good = empty_workspace("healthy-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        save_workspace_file(root.to_str().unwrap(), &good).unwrap();
        let corrupt = workspace_file_path(
            root.to_str().unwrap(),
            "broken-user",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        std::fs::create_dir_all(corrupt.parent().unwrap()).unwrap();
        std::fs::write(&corrupt, b"{ corrupt exact workspace").unwrap();

        let report = load_all_workspaces(root.to_str().unwrap());
        assert_eq!(report.workspaces.len(), 1);
        assert_eq!(report.workspaces[0].user_id, "healthy-user");
        assert!(report.unavailable_workspace_kinds.is_empty());
        assert!(report
            .unavailable_workspaces
            .contains_key(&super::super::workspace_key(
                "broken-user",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            )));
        assert!(!report
            .unavailable_workspaces
            .contains_key(&super::super::workspace_key(
                "healthy-user",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            )));
    }

    #[test]
    fn encoded_user_directory_failure_blocks_only_that_user_and_kind() {
        let test_temp = isolated_path("encoded-user-directory-failure");
        let root = test_temp.path().join("data");
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let good = empty_workspace("healthy-user", "prod", kind);
        save_workspace_file(root.to_str().unwrap(), &good).unwrap();
        let broken_user = "broken-user";
        let broken_path = root
            .join("auto-trading")
            .join("watch-jobs-live-order")
            .join(encode_user_path_segment(broken_user));
        std::fs::write(&broken_path, b"not a directory").unwrap();

        let report = load_all_workspaces(root.to_str().unwrap());
        assert_eq!(report.workspaces.len(), 1);
        assert_eq!(report.workspaces[0].user_id, "healthy-user");
        assert!(report.unavailable_workspace_kinds.is_empty());
        for mode in ["prod", "vps"] {
            assert!(report
                .unavailable_workspaces
                .contains_key(&super::super::workspace_key(broken_user, mode, kind)));
            assert!(!report
                .unavailable_workspaces
                .contains_key(&super::super::workspace_key("healthy-user", mode, kind)));
        }
    }

    #[test]
    fn encoded_user_invalid_mode_and_iterator_failure_are_user_scoped() {
        let test_temp = isolated_path("encoded-user-invalid-mode");
        let root = test_temp.path().join("data");
        let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
        let user_id = "mode-user";
        let user_dir = root
            .join("auto-trading")
            .join("watch-jobs-dry-run")
            .join(encode_user_path_segment(user_id));
        std::fs::create_dir_all(&user_dir).unwrap();
        std::fs::write(user_dir.join("unexpected.json"), b"{}").unwrap();

        let report = load_all_workspaces(root.to_str().unwrap());
        assert!(report.unavailable_workspace_kinds.is_empty());
        for mode in ["prod", "vps"] {
            assert!(report
                .unavailable_workspaces
                .contains_key(&super::super::workspace_key(user_id, mode, kind)));
        }

        let mut synthetic = WorkspaceLoadReport::default();
        mark_encoded_user_unavailable(
            &mut synthetic,
            kind,
            &user_dir,
            &user_dir,
            &"synthetic DirEntry failure",
        );
        assert!(synthetic.unavailable_workspace_kinds.is_empty());
        for mode in ["prod", "vps"] {
            assert!(synthetic
                .unavailable_workspaces
                .contains_key(&super::super::workspace_key(user_id, mode, kind)));
        }
    }

    #[test]
    fn user_path_encoding_is_reversible_and_collision_free() {
        let ids = [
            "a@b.com",
            "a.b.com",
            "a_b_com",
            "홍길동@example.com",
            "a::b",
        ];
        let encoded = ids
            .iter()
            .map(|id| encode_user_path_segment(id))
            .collect::<std::collections::HashSet<_>>();
        assert_eq!(encoded.len(), ids.len());
        for id in ids {
            assert_eq!(
                decode_user_path_segment(&encode_user_path_segment(id)).as_deref(),
                Some(id)
            );
        }
        assert_eq!(
            encode_user_path_segment("  a@b.com  "),
            encode_user_path_segment("a@b.com")
        );
        assert!(decode_user_path_segment("a_b_com").is_none());
    }

    #[test]
    fn special_user_round_trip_preserves_workspace_identity() {
        let test_temp = isolated_path("encoded-round-trip");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace(
            "홍길동@example.com::desk",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        workspace.kill_switch = true;
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();

        let path = workspace_file_path(
            root.to_str().unwrap(),
            &workspace.user_id,
            &workspace.mode,
            &workspace.workspace_kind,
        );
        assert!(path.exists());
        assert_eq!(
            path.parent()
                .unwrap()
                .file_name()
                .unwrap()
                .to_str()
                .unwrap(),
            encode_user_path_segment(&workspace.user_id)
        );

        let first = load_all_workspaces(root.to_str().unwrap());
        assert!(first.unavailable_workspaces.is_empty());
        assert!(first.unavailable_workspace_kinds.is_empty());
        assert_eq!(first.workspaces.len(), 1);
        assert_eq!(first.workspaces[0].user_id, workspace.user_id);
        assert!(first.workspaces[0].kill_switch);

        save_workspace_file(root.to_str().unwrap(), &first.workspaces[0]).unwrap();
        let second = load_all_workspaces(root.to_str().unwrap());
        assert_eq!(second.workspaces.len(), 1);
        assert_eq!(second.workspaces[0].user_id, workspace.user_id);
    }

    #[test]
    fn safe_legacy_directory_migrates_atomically_and_idempotently() {
        let test_temp = isolated_path("legacy-migration");
        let root = test_temp.path().join("data");
        let base = root.join("auto-trading").join("watch-jobs-live-order");
        let legacy = base.join("a_b_com");
        std::fs::create_dir_all(&legacy).unwrap();
        let workspace = empty_workspace("a@b.com", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        std::fs::write(
            legacy.join("prod.json"),
            serde_json::to_vec_pretty(&workspace).unwrap(),
        )
        .unwrap();

        let first = load_all_workspaces(root.to_str().unwrap());
        assert_eq!(first.workspaces.len(), 1);
        assert!(first.unavailable_workspaces.is_empty());
        assert!(!legacy.exists());
        let migrated = base.join(encode_user_path_segment("a@b.com"));
        assert!(migrated.join("prod.json").exists());

        let second = load_all_workspaces(root.to_str().unwrap());
        assert_eq!(second.workspaces.len(), 1);
        assert!(second.unavailable_workspaces.is_empty());
        assert_eq!(second.workspaces[0].user_id, "a@b.com");
    }

    #[test]
    fn ambiguous_legacy_directory_is_fail_closed_without_mutation() {
        let test_temp = isolated_path("legacy-collision");
        let root = test_temp.path().join("data");
        let legacy = root
            .join("auto-trading")
            .join("watch-jobs-live-order")
            .join("a_b_com");
        std::fs::create_dir_all(&legacy).unwrap();
        let prod = empty_workspace("a@b.com", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let vps = empty_workspace("a.b.com", "vps", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let prod_bytes = serde_json::to_vec_pretty(&prod).unwrap();
        let vps_bytes = serde_json::to_vec_pretty(&vps).unwrap();
        std::fs::write(legacy.join("prod.json"), &prod_bytes).unwrap();
        std::fs::write(legacy.join("vps.json"), &vps_bytes).unwrap();

        let report = load_all_workspaces(root.to_str().unwrap());
        assert!(report.workspaces.is_empty());
        assert!(report
            .unavailable_workspace_kinds
            .contains_key(WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER));
        assert_eq!(std::fs::read(legacy.join("prod.json")).unwrap(), prod_bytes);
        assert_eq!(std::fs::read(legacy.join("vps.json")).unwrap(), vps_bytes);
    }

    #[test]
    fn monolithic_legacy_uses_body_identity_for_lossy_user_paths() {
        let test_temp = isolated_path("monolithic-legacy-identity");
        let root = test_temp.path().join("data");
        let legacy = root.join("auto-trading").join("watch-jobs").join("a_b_com");
        std::fs::create_dir_all(&legacy).unwrap();
        let mut workspace = empty_workspace("a@b.com", "prod", "legacy");
        let job: super::super::WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "currency": "KRW",
            "money_scale": 1,
            "config": {
                "id": "legacy-live",
                "name": "legacy live",
                "strategy_name": "strategy",
                "dry_run": false,
                "execution_provider": "kis",
                "execution_profile": "prod"
            }
        }))
        .unwrap();
        workspace.jobs.push(job);
        std::fs::write(
            legacy.join("prod.json"),
            serde_json::to_vec_pretty(&workspace).unwrap(),
        )
        .unwrap();

        let report = load_all_workspaces(root.to_str().unwrap());
        assert!(report.unavailable_workspaces.is_empty());
        assert!(report.unavailable_workspace_kinds.is_empty());
        assert_eq!(report.workspaces.len(), 1);
        assert_eq!(report.workspaces[0].user_id, "a@b.com");
        assert_eq!(
            report.workspaces[0].workspace_kind,
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER
        );
        assert!(!legacy.exists(), "소비한 모놀리식 원본은 남지 않아야 한다");
        assert!(workspace_file_path(
            root.to_str().unwrap(),
            "a@b.com",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        )
        .exists());

        save_workspace_file(root.to_str().unwrap(), &report.workspaces[0]).unwrap();
        let restarted = load_all_workspaces(root.to_str().unwrap());
        assert!(restarted.unavailable_workspaces.is_empty());
        assert!(restarted.unavailable_workspace_kinds.is_empty());
        assert_eq!(restarted.workspaces.len(), 1);
    }

    #[test]
    fn interrupted_monolithic_staging_completes_without_duplicate_lock() {
        let test_temp = isolated_path("monolithic-staged-recovery");
        let root = test_temp.path().join("data");
        let user_id = "staged@example.com";
        let staged = root
            .join("auto-trading")
            .join("watch-jobs-migrating")
            .join(encode_user_path_segment(user_id));
        std::fs::create_dir_all(&staged).unwrap();
        let mut legacy = empty_workspace(user_id, "prod", "legacy");
        for (id, dry_run) in [("legacy-live", false), ("legacy-dry", true)] {
            let job: super::super::WatchBotPersistedJob =
                serde_json::from_value(serde_json::json!({
                    "currency": "KRW",
                    "money_scale": 1,
                    "config": {
                        "id": id,
                        "name": id,
                        "strategy_name": "strategy",
                        "dry_run": dry_run,
                        "execution_provider": "kis",
                        "execution_profile": "prod"
                    }
                }))
                .unwrap();
            legacy.jobs.push(job);
        }
        std::fs::write(
            staged.join("prod.json"),
            serde_json::to_vec_pretty(&legacy).unwrap(),
        )
        .unwrap();

        // A crash may leave one split target durable while the staged source
        // remains. Recovery must accept the identical target and finish the rest.
        let mut existing_live =
            empty_workspace(user_id, "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        existing_live.updated_at = legacy.updated_at.clone();
        existing_live.kill_switch = legacy.kill_switch;
        existing_live.settings = legacy.settings.clone();
        existing_live.job_revision_clock = legacy.job_revision_clock;
        existing_live.jobs.push(legacy.jobs[0].clone());
        save_workspace_file(root.to_str().unwrap(), &existing_live).unwrap();

        let recovered = load_all_workspaces(root.to_str().unwrap());
        assert!(recovered.unavailable_workspaces.is_empty());
        assert!(recovered.unavailable_workspace_kinds.is_empty());
        assert_eq!(recovered.workspaces.len(), 2);
        assert!(!staged.exists());
        assert!(workspace_file_path(
            root.to_str().unwrap(),
            user_id,
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        )
        .exists());

        let restarted = load_all_workspaces(root.to_str().unwrap());
        assert_eq!(restarted.workspaces.len(), 2);
        assert!(restarted.unavailable_workspaces.is_empty());
    }

    #[test]
    fn corrupt_monolithic_legacy_locks_unknown_raw_aliases_without_mutation() {
        let test_temp = isolated_path("monolithic-legacy-corrupt");
        let root = test_temp.path().join("data");
        let file = root
            .join("auto-trading")
            .join("watch-jobs")
            .join("a_b_com")
            .join("prod.json");
        std::fs::create_dir_all(file.parent().unwrap()).unwrap();
        let original = b"{ corrupt legacy workspace";
        std::fs::write(&file, original).unwrap();

        let report = load_all_workspaces(root.to_str().unwrap());
        assert!(report.workspaces.is_empty());
        assert!(report
            .unavailable_workspace_kinds
            .contains_key(WATCH_BOT_WORKSPACE_KIND_DRY_RUN));
        assert!(report
            .unavailable_workspace_kinds
            .contains_key(WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER));
        let mut state = super::super::WatchBotState {
            workspaces: HashMap::new(),
            unavailable_workspaces: report.unavailable_workspaces,
            unavailable_workspace_kinds: report.unavailable_workspace_kinds,
        };
        let raw_alias =
            super::super::workspace_key("a@b.com", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        assert!(super::super::available_workspace_mut(
            &mut state,
            &raw_alias,
            "a@b.com",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        )
        .is_err());
        assert_eq!(std::fs::read(&file).unwrap(), original);
    }

    #[test]
    fn structured_workspace_key_does_not_alias_delimiter_user_ids() {
        assert_ne!(
            super::super::workspace_key("a::prod", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER),
            super::super::workspace_key("a", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER)
        );
        assert_eq!(
            super::super::workspace_key("  a  ", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER),
            super::super::workspace_key("a", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER)
        );
    }

    #[test]
    fn failed_durable_commit_restores_in_memory_workspace() {
        let test_temp = isolated_path("write-fault");
        let root_file = test_temp.path().join("data");
        std::fs::write(&root_file, b"not-a-directory").unwrap();
        let mut workspace =
            empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let durable = workspace.clone();
        workspace.kill_switch = true;
        workspace.updated_at = "mutated-only-in-memory".to_string();

        assert!(save_workspace_file_or_restore(
            root_file.to_str().unwrap(),
            &mut workspace,
            durable.clone(),
        )
        .is_err());
        assert_eq!(
            serde_json::to_value(&workspace).unwrap(),
            serde_json::to_value(&durable).unwrap()
        );
        assert_eq!(std::fs::read(&root_file).unwrap(), b"not-a-directory");
        std::fs::remove_file(root_file).unwrap();
    }

    #[test]
    fn n913_scalar_delta_is_one_set_below_1kb_and_replays_exactly() {
        let metrics = serde_json::json!({
            "logical_cycle_total":u64::MAX,"evaluation_attempt_total":u64::MAX,
            "stages":{"workspace_universe":u64::MAX,"quotes_prefilter":u64::MAX,
                "account_reconcile":u64::MAX,"store_history":u64::MAX,"forming_candles":u64::MAX,
                "indicators_graph":u64::MAX,"decision_risk":u64::MAX,"order_transport":u64::MAX,"persistence":u64::MAX},
            "remainder":u64::MAX,"attempts":u32::MAX,"trigger":"position_closed","dry_run":false,
            "success":false,"stock_count":u32::MAX,"code_revision":"f".repeat(40),
            "interval_seconds":u64::MAX,"signal_timeframe":"x".repeat(8)
        });
        let metrics = serde_json::to_value(
            serde_json::from_value::<super::super::cycle_metrics::CycleMetrics>(metrics).unwrap(),
        )
        .unwrap();
        let old = serde_json::json!({"jobs":[{"runtime":{"last_cycle_metrics":{"logical_cycle_total":0}}}]});
        let new = serde_json::json!({"jobs":[{"runtime":{"last_cycle_metrics":metrics}}]});
        let mut ops = Vec::new();
        push_workspace_delta(&old, &new, &mut Vec::new(), &mut ops);
        assert_eq!(ops.len(), 1);
        let mut operation = serde_json::to_value(&ops[0]).unwrap();
        operation["path"][1] = serde_json::json!(u64::MAX.to_string());
        let bound = serde_json::to_vec(&operation).unwrap().len() + 1; // comma in existing operations
        assert!(bound <= 1024, "worst scalar Set={bound}");
        let mut replay = old;
        apply_workspace_delta_operation(&mut replay, &ops[0]).unwrap();
        assert_eq!(replay, new);
        println!("N913 worst-case additional scalar Set including comma/index={bound} bytes <=1024; delta files added=0");
    }

    #[test]
    fn workspace_delta_is_small_and_reconstructs_identical_large_state() {
        let rows = (0..12_000)
            .map(|index| {
                serde_json::json!({
                    "code": format!("SYM{index:05}"),
                    "status": "idle",
                    "history": [100.0, 101.0, 102.0, 103.0]
                })
            })
            .collect::<Vec<_>>();
        let before = serde_json::json!({
            "runtime": {"status": "running", "updated_at": "before"},
            "stocks": rows,
        });
        let mut after = before.clone();
        after["runtime"]["updated_at"] = Value::String("after".to_string());

        let mut operations = Vec::new();
        push_workspace_delta(&before, &after, &mut Vec::new(), &mut operations);
        let record = WorkspaceDeltaRecord {
            schema_version: WORKSPACE_DELTA_SCHEMA_VERSION,
            before_sha256: workspace_value_hash(&before).unwrap(),
            after_sha256: workspace_value_hash(&after).unwrap(),
            prev_chain_sha256: "fixture-base-chain".into(),
            record_sha256: String::new(),
            operations,
        };
        let full_bytes = serde_json::to_vec_pretty(&after).unwrap().len();
        let delta_bytes = serde_json::to_vec(&record).unwrap().len();
        assert!(
            delta_bytes * 100 < full_bytes,
            "delta must be at least 100x smaller: full={full_bytes} delta={delta_bytes}"
        );
        println!(
            "N9-6 synthetic fixture write bytes: full={full_bytes} delta={delta_bytes} reduction={:.2}%",
            100.0 * (1.0 - delta_bytes as f64 / full_bytes as f64)
        );

        let mut reconstructed = before;
        for operation in &record.operations {
            apply_workspace_delta_operation(&mut reconstructed, operation).unwrap();
        }
        assert_eq!(reconstructed, after);
        assert_eq!(
            workspace_value_hash(&reconstructed).unwrap(),
            record.after_sha256
        );
    }

    #[test]
    fn incremental_workspace_commit_keeps_base_and_reloads_logical_state() {
        let test_temp = isolated_path("workspace-delta-round-trip");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let path = workspace_file_path(
            root.to_str().unwrap(),
            &workspace.user_id,
            &workspace.mode,
            &workspace.workspace_kind,
        );
        let base_before = std::fs::read(&path).unwrap();
        let durable = workspace.clone();
        workspace.kill_switch = true;
        workspace.updated_at = "2026-09-05T12:34:56+09:00".to_string();
        save_workspace_file_or_restore(root.to_str().unwrap(), &mut workspace, durable).unwrap();

        assert_eq!(std::fs::read(&path).unwrap(), base_before);
        let delta_dir = workspace_delta_dir(&path);
        assert_eq!(
            std::fs::read_dir(&delta_dir)
                .unwrap()
                .filter_map(Result::ok)
                .count(),
            1
        );
        let loaded = load_all_workspaces(root.to_str().unwrap());
        assert!(loaded.unavailable_workspaces.is_empty());
        assert_eq!(loaded.workspaces.len(), 1);
        assert!(loaded.workspaces[0].kill_switch);
        assert_eq!(loaded.workspaces[0].updated_at, workspace.updated_at);

        save_workspace_file(root.to_str().unwrap(), &loaded.workspaces[0]).unwrap();
        assert!(!delta_dir.exists());
        let compacted = load_all_workspaces(root.to_str().unwrap());
        assert!(compacted.workspaces[0].kill_switch);
    }

    #[test]
    fn full_checkpoint_refreshes_typed_head_before_next_delta() {
        let test_temp = isolated_path("workspace-full-checkpoint-head");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        save_workspace_file_with_head(root.to_str().unwrap(), &mut workspace).unwrap();

        let before_delta = workspace.clone();
        workspace.updated_at = "after-delta".to_string();
        save_workspace_file_or_restore(root.to_str().unwrap(), &mut workspace, before_delta)
            .unwrap();
        assert_eq!(
            workspace.persistence_head.as_ref().unwrap().delta_records,
            1
        );

        workspace.kill_switch = true;
        workspace.updated_at = "after-full-checkpoint".to_string();
        save_workspace_file_with_head(root.to_str().unwrap(), &mut workspace).unwrap();
        let checkpoint_head = workspace.persistence_head.as_ref().unwrap();
        assert_eq!(checkpoint_head.delta_records, 0);
        assert_eq!(
            checkpoint_head.typed_sha256,
            workspace_value_hash(&serde_json::to_value(&workspace).unwrap()).unwrap()
        );

        let before_next_delta = workspace.clone();
        workspace.updated_at = "after-next-delta".to_string();
        save_workspace_file_or_restore(root.to_str().unwrap(), &mut workspace, before_next_delta)
            .unwrap();
        let loaded = load_all_workspaces(root.to_str().unwrap());
        assert!(loaded.unavailable_workspaces.is_empty());
        assert_eq!(loaded.workspaces[0].updated_at, "after-next-delta");
        assert!(loaded.workspaces[0].kill_switch);
    }

    #[test]
    fn bounded_recovery_child() {
        let Ok(path) = std::env::var("N7D_WORKSPACE_FIXTURE") else {
            return;
        };
        let value = load_workspace_value(Path::new(&path)).unwrap();
        assert_eq!(value["generation"], 256);
        let status = std::fs::read_to_string("/proc/self/status").unwrap();
        let peak_kib: u64 = status
            .lines()
            .find(|line| line.starts_with("VmHWM:"))
            .unwrap()
            .split_whitespace()
            .nth(1)
            .unwrap()
            .parse()
            .unwrap();
        println!(
            "workspace recovery: delta_records=256 delta_payload=128MiB peak_rss_kib={peak_kib}"
        );
        assert!(
            peak_kib < 64 * 1024,
            "recovery retained delta operation trees: {peak_kib} KiB"
        );
    }

    #[test]
    fn workspace_recovery_memory_is_bounded_and_checkpoint_preserves_state() {
        let test_temp = isolated_path("bounded-recovery");
        let root = test_temp.path().join("data");
        std::fs::create_dir_all(&root).unwrap();
        let path = root.join("base.json");
        let mut value = serde_json::json!({"generation": 0, "blob": "initial"});
        std::fs::write(&path, serde_json::to_vec(&value).unwrap()).unwrap();
        let dir = workspace_delta_dir(&path);
        std::fs::create_dir(&dir).unwrap();
        for generation in 1..=256 {
            let before = workspace_value_hash(&value).unwrap();
            value = serde_json::json!({"generation": generation, "blob": "x".repeat(512 * 1024)});
            let after = workspace_value_hash(&value).unwrap();
            let record = WorkspaceDeltaRecord {
                schema_version: 1,
                before_sha256: before,
                after_sha256: after.clone(),
                prev_chain_sha256: String::new(),
                record_sha256: String::new(),
                operations: vec![WorkspaceDeltaOperation::Set {
                    path: vec![],
                    value: value.clone(),
                }],
            };
            std::fs::write(
                dir.join(format!("{after}.json")),
                serde_json::to_vec(&record).unwrap(),
            )
            .unwrap();
        }
        let output = std::process::Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "watch_bot::persistence::tests::bounded_recovery_child",
                "--nocapture",
            ])
            .env("N7D_WORKSPACE_FIXTURE", &path)
            .output()
            .unwrap();
        println!("{}", String::from_utf8_lossy(&output.stdout));
        assert!(
            output.status.success(),
            "{}",
            String::from_utf8_lossy(&output.stderr)
        );
        checkpoint_workspace(&path).unwrap();
        assert!(!dir.exists());
        assert_eq!(load_workspace_value(&path).unwrap(), value);
        assert!(root.read_dir().unwrap().any(|item| item
            .unwrap()
            .path()
            .extension()
            .is_some_and(|e| e == "archive")));
    }

    #[test]
    fn oversized_workspace_delta_checkpoints_instead_of_accumulating() {
        let test_temp = isolated_path("oversized-delta");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let before = workspace.clone();
        workspace.updated_at = "x".repeat(WORKSPACE_DELTA_COMPACT_BYTES as usize);
        save_workspace_delta(root.to_str().unwrap(), &before, &mut workspace).unwrap();
        let path = workspace_file_path(
            root.to_str().unwrap(),
            &workspace.user_id,
            &workspace.mode,
            &workspace.workspace_kind,
        );
        assert!(!workspace_delta_dir(&path).exists());
        assert_eq!(
            load_workspace_value(&path).unwrap(),
            serde_json::to_value(&workspace).unwrap()
        );
    }
    fn chain_usage(path: &Path) -> (u64, usize) {
        match std::fs::read_dir(workspace_delta_dir(path)) {
            Ok(entries) => entries
                .map(|entry| entry.unwrap().metadata().unwrap().len())
                .fold((0, 0), |(bytes, count), size| (bytes + size, count + 1)),
            Err(error) if error.kind() == ErrorKind::NotFound => (0, 0),
            Err(error) => panic!("{error}"),
        }
    }

    #[test]
    fn singleton_job_delta_preserves_leaves_and_history_shifts() {
        let before = serde_json::json!({"jobs": [{"blob": "x".repeat(2 * 1024 * 1024), "runtime": {"revision": 1}}]});
        let mut after = before.clone();
        after["jobs"][0]["runtime"]["revision"] = 2.into();
        let mut operations = Vec::new();
        push_workspace_delta(&before, &after, &mut Vec::new(), &mut operations);
        assert!(serde_json::to_vec(&operations).unwrap().len() < 200);
        let mut replay = before;
        for operation in &operations {
            apply_workspace_delta_operation(&mut replay, operation).unwrap();
        }
        assert_eq!(replay, after);
        for (before, after) in [
            (serde_json::json!([1, 2, 3]), serde_json::json!([0, 1, 2])),
            (serde_json::json!([1, 2, 3]), serde_json::json!([2, 3, 4])),
            (serde_json::json!([]), serde_json::json!([1])),
            (serde_json::json!([1]), serde_json::json!([])),
        ] {
            let mut operations = Vec::new();
            push_workspace_delta(&before, &after, &mut Vec::new(), &mut operations);
            let mut replay = before;
            for operation in &operations {
                apply_workspace_delta_operation(&mut replay, operation).unwrap();
            }
            assert_eq!(replay, after);
        }
    }

    #[test]
    fn workspace_unchanged_does_not_write() {
        let test_temp = isolated_path("no-op");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "operator",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        let modified = path.metadata().unwrap().modified().unwrap();
        for _ in 0..2160 {
            let before = workspace.clone();
            save_workspace_delta(root.to_str().unwrap(), &before, &mut workspace).unwrap();
        }
        assert_eq!(path.metadata().unwrap().modified().unwrap(), modified);
        assert_eq!(chain_usage(&path), (0, 0));
    }

    #[test]
    fn workspace_six_hours_growth_is_bounded_and_replays_identically() {
        let test_temp = isolated_path("six-hours");
        let root = test_temp.path().join("data");
        // The full 2 MiB soak is run explicitly with N9_WORKSPACE_SOAK_BYTES.
        // Keep the same 2160 commits and disk/replay assertions in every TZ
        // run; singleton size and byte-pressure tests separately use 2 MiB.
        let payload_bytes = std::env::var("N9_WORKSPACE_SOAK_BYTES")
            .ok()
            .map(|value| value.parse::<usize>().unwrap())
            .unwrap_or(16 * 1024);
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        workspace.jobs.push(
            serde_json::from_value(serde_json::json!({"config": {
                "id": "singleton", "name": "load", "strategy_name": "fixture", "dry_run": true,
                "builder_state": {"payload": "x".repeat(payload_bytes)}
            }}))
            .unwrap(),
        );
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "operator",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        let mut peak_bytes = 0;
        let mut peak_files = 0;
        let mut written = 0;
        // Set record mtimes to simulated absolute time. The production policy
        // reads these exact metadata values, without sleeping or broker work.
        let start = SystemTime::UNIX_EPOCH + Duration::from_secs(1_788_566_400);
        for cycle in 1..=2160 {
            let before = workspace.clone();
            workspace.job_revision_clock = cycle;
            workspace.updated_at = cycle.to_string();
            workspace.jobs[0].runtime.state_revision = cycle;
            let now = start + Duration::from_secs(cycle * 10);
            save_workspace_delta_at(root.to_str().unwrap(), &before, &mut workspace, now).unwrap();
            let (bytes, files) = chain_usage(&path);
            peak_bytes = peak_bytes.max(bytes);
            peak_files = peak_files.max(files);
            if files == 0 {
                written += path.metadata().unwrap().len();
                assert_eq!(
                    load_workspace_value(&path).unwrap(),
                    workspace_persistence_value(&workspace).unwrap()
                );
            } else {
                let value = workspace_persistence_value(&workspace).unwrap();
                let delta = workspace_delta_dir(&path)
                    .join(format!("{}.json", workspace_value_hash(&value).unwrap()));
                let file = File::options().write(true).open(delta).unwrap();
                written += file.metadata().unwrap().len();
                file.set_times(std::fs::FileTimes::new().set_modified(now))
                    .unwrap();
            }
            assert!(bytes + path.metadata().unwrap().len() < 64 * 1024 * 1024);
            assert!(files <= 360);
        }
        assert!(
            peak_bytes < 1024 * 1024,
            "singleton rewrite regression: {peak_bytes}"
        );
        assert_eq!(
            load_workspace_value(&path).unwrap(),
            workspace_persistence_value(&workspace).unwrap()
        );
        println!("P1 six hours: cycles=2160 base={} peak_delta_bytes={peak_bytes} peak_files={peak_files} total_written={written}", path.metadata().unwrap().len());
    }

    #[test]
    fn workspace_single_save_latency_probe_compares_full_replay_and_byte_chain() {
        let test_temp = isolated_path("single-save-latency");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        workspace.jobs.push(
            serde_json::from_value(serde_json::json!({"config": {
                "id": "singleton", "name": "load", "strategy_name": "fixture", "dry_run": true,
                "builder_state": {"payload": "x".repeat(16 * 1024)}
            }}))
            .unwrap(),
        );
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let now = SystemTime::now();
        for cycle in 1..=360 {
            let before = workspace.clone();
            workspace.job_revision_clock = cycle;
            workspace.jobs[0].runtime.state_revision = cycle;
            workspace.updated_at = cycle.to_string();
            save_workspace_delta_at(root.to_str().unwrap(), &before, &mut workspace, now).unwrap();
        }
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "operator",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );

        let mut full_before = workspace.clone();
        full_before.persistence_head = None;
        let mut full_after = full_before.clone();
        full_after.job_revision_clock += 1;
        full_after.jobs[0].runtime.state_revision += 1;
        full_after.updated_at = "full-validation".to_string();
        let full_started = std::time::Instant::now();
        save_workspace_delta_at(root.to_str().unwrap(), &full_before, &mut full_after, now)
            .unwrap();
        let full_readback = load_workspace_value(&path).unwrap();
        let full_elapsed = full_started.elapsed();
        assert_eq!(full_readback, workspace_persistence_value(&full_after).unwrap());

        let incremental_before = full_after.clone();
        let mut incremental_after = incremental_before.clone();
        incremental_after.job_revision_clock += 1;
        incremental_after.jobs[0].runtime.state_revision += 1;
        incremental_after.updated_at = "incremental-validation".to_string();
        let incremental_started = std::time::Instant::now();
        save_workspace_delta_at(
            root.to_str().unwrap(),
            &incremental_before,
            &mut incremental_after,
            now,
        )
        .unwrap();
        let incremental_elapsed = incremental_started.elapsed();
        assert_eq!(
            load_workspace_value(&path).unwrap(),
            workspace_persistence_value(&incremental_after).unwrap()
        );
        println!(
            "W-R04-b single_save chain=360 full_replay_us={} byte_chain_us={}",
            full_elapsed.as_micros(),
            incremental_elapsed.as_micros()
        );
    }

    // WTS #70: measure the real cost of byte-chain verification and full replay
    // at three delta depths. Timing is recorded, never asserted, so CI load
    // cannot make the contract flaky.
    #[test]
    fn n7f_chain_verification_and_replay_cost_by_delta_depth() {
        fn durable_bytes(path: &Path) -> u64 {
            let mut total = std::fs::metadata(path).map(|meta| meta.len()).unwrap_or(0);
            if let Ok(entries) = std::fs::read_dir(workspace_delta_dir(path)) {
                for entry in entries {
                    total += entry.unwrap().metadata().unwrap().len();
                }
            }
            total
        }

        let identity = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        for target in [1usize, 16, 48] {
            let (test_temp, workspace, path) =
                workspace_with_delta_chain(&format!("n7f-chain-cost-{target}"), target as u64);
            let root = test_temp.path().join("data");
            let bytes = durable_bytes(&path);

            let started = std::time::Instant::now();
            let durable = verify_workspace_chain_bytes(&path).unwrap();
            let verify_ms = started.elapsed().as_secs_f64() * 1_000.0;
            assert_eq!(durable.delta_records, target, "durable delta count at depth {target}");

            let started = std::time::Instant::now();
            let recovered =
                replay_workspace_after_publication_failure(root.to_str().unwrap(), &identity).unwrap();
            let replay_ms = started.elapsed().as_secs_f64() * 1_000.0;
            let head = recovered.persistence_head.as_ref().unwrap();
            assert_eq!(head.delta_records, target);
            assert_eq!(head.chain_sha256, durable.chain_sha256);
            assert_eq!(head.raw_sha256, durable.raw_sha256);
            assert_eq!(recovered.updated_at, format!("revision-{target}"));
            assert_eq!(recovered.job_revision_clock, target as u64);
            assert_eq!(
                serde_json::to_value(&recovered).unwrap(),
                serde_json::to_value(&workspace).unwrap()
            );
            eprintln!(
                "[N7F-CHAIN-COST] deltas={} durable_bytes={} verify_ms={:.3} replay_ms={:.3}",
                target, bytes, verify_ms, replay_ms
            );
        }
    }

    #[test]
    fn workspace_byte_budget_compacts_before_crossing_limit() {
        let test_temp = isolated_path("byte-budget");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "operator",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        for generation in 0..18 {
            let before = workspace.clone();
            workspace.updated_at = format!("{generation}{}", "x".repeat(2 * 1024 * 1024));
            save_workspace_delta(root.to_str().unwrap(), &before, &mut workspace).unwrap();
            assert!(chain_usage(&path).0 < WORKSPACE_DELTA_COMPACT_BYTES);
            assert_eq!(
                load_workspace_value(&path).unwrap(),
                serde_json::to_value(&workspace).unwrap()
            );
        }
        assert!(chain_usage(&path).1 < 18, "byte compaction never ran");
    }

    #[test]
    fn workspace_failed_compaction_preserves_base_and_chain() {
        let test_temp = isolated_path("compaction-fault");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let before = workspace.clone();
        workspace.updated_at = "changed".into();
        save_workspace_delta(root.to_str().unwrap(), &before, &mut workspace).unwrap();
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "operator",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        let usage = chain_usage(&path);
        std::fs::create_dir(path.with_extension("json.tmp")).unwrap();
        let now = SystemTime::now() + WORKSPACE_DELTA_COMPACT_AGE + Duration::from_secs(1);
        let before = workspace.clone();
        assert!(
            save_workspace_delta_at(root.to_str().unwrap(), &before, &mut workspace, now).is_err()
        );
        assert_eq!(chain_usage(&path), usage);
        assert_eq!(
            load_workspace_value(&path).unwrap(),
            serde_json::to_value(&workspace).unwrap()
        );
    }

    #[test]
    fn workspace_startup_retires_active_and_p0_archived_chains() {
        let test_temp = isolated_path("startup-retirement");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let before = workspace.clone();
        workspace.updated_at = "archived".into();
        save_workspace_delta(root.to_str().unwrap(), &before, &mut workspace).unwrap();
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "operator",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        checkpoint_workspace(&path).unwrap();
        let archived_value = serde_json::to_value(&workspace).unwrap();
        let before = workspace.clone();
        workspace.updated_at = "current".into();
        save_workspace_delta(root.to_str().unwrap(), &before, &mut workspace).unwrap();
        let report = load_all_workspaces(root.to_str().unwrap());
        assert!(report.unavailable_workspaces.is_empty());
        assert_eq!(
            serde_json::to_value(&report.workspaces[0]).unwrap(),
            serde_json::to_value(&workspace).unwrap()
        );
        assert_eq!(chain_usage(&path), (0, 0));
        assert!(
            !path.parent().unwrap().read_dir().unwrap().any(|entry| entry
                .unwrap()
                .path()
                .extension()
                .is_some_and(|extension| extension == "archive"))
        );
        let hash = workspace_value_hash(&archived_value).unwrap();
        let receipt: Value = serde_json::from_slice(
            &std::fs::read(path.with_extension(format!("json.retired-{hash}.bak"))).unwrap(),
        )
        .unwrap();
        assert_eq!(receipt, archived_value);
        // A restart after cleanup is idempotent.
        assert_eq!(
            load_all_workspaces(root.to_str().unwrap()).workspaces.len(),
            1
        );
    }

    #[test]
    fn workspace_corrupt_chain_is_never_retired() {
        for archived in [false, true] {
            let test_temp = isolated_path(if archived {
                "corrupt-archive"
            } else {
                "corrupt-active"
            });
            let root = test_temp.path().join("data");
            let mut workspace =
                empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
            save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
            let before = workspace.clone();
            workspace.updated_at = "changed".into();
            save_workspace_delta(root.to_str().unwrap(), &before, &mut workspace).unwrap();
            let path = workspace_file_path(
                root.to_str().unwrap(),
                "operator",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
            );
            let hash = workspace_value_hash(&serde_json::to_value(&workspace).unwrap()).unwrap();
            let dir = if archived {
                checkpoint_workspace(&path).unwrap();
                path.with_extension(format!("json.checkpoint-{hash}.archive"))
            } else {
                workspace_delta_dir(&path)
            };
            let record_path = dir.join(format!("{hash}.json"));
            let mut record: Value =
                serde_json::from_slice(&std::fs::read(&record_path).unwrap()).unwrap();
            record["after_sha256"] = "wrong-hash".into();
            let corrupt = serde_json::to_vec(&record).unwrap();
            std::fs::write(&record_path, &corrupt).unwrap();
            let base = std::fs::read(&path).unwrap();
            let report = load_all_workspaces(root.to_str().unwrap());
            assert_eq!(report.workspaces.len(), usize::from(archived));
            assert_eq!(std::fs::read(&record_path).unwrap(), corrupt);
            assert_eq!(std::fs::read(&path).unwrap(), base);
            assert!(!path
                .with_extension(format!("json.retired-{hash}.bak"))
                .exists());
        }
    }

    #[test]
    fn workspace_cached_head_rejects_middle_operation_byte_corruption() {
        let (test_temp, workspace, path) = workspace_with_delta_chain("middle-operation", 3);
        let root = test_temp.path().join("data");
        let middle = ordered_delta_paths(&path)[1].clone();
        let mut record: Value = serde_json::from_slice(&std::fs::read(&middle).unwrap()).unwrap();
        record["operations"][0]["value"] = Value::String("tampered-operation".into());
        std::fs::write(&middle, serde_json::to_vec(&record).unwrap()).unwrap();

        assert_cached_append_fails_closed(&root, &workspace, "after-middle-corruption");
    }

    #[test]
    fn workspace_cached_head_rejects_delta_file_replacement() {
        let (test_temp, workspace, path) = workspace_with_delta_chain("delta-replacement", 3);
        let root = test_temp.path().join("data");
        let ordered = ordered_delta_paths(&path);
        let replacement = std::fs::read(&ordered[2]).unwrap();
        std::fs::write(&ordered[1], replacement).unwrap();

        assert_cached_append_fails_closed(&root, &workspace, "after-delta-replacement");
    }

    #[test]
    fn workspace_cached_head_rejects_delta_chain_reordering() {
        let (test_temp, workspace, path) = workspace_with_delta_chain("delta-reordering", 3);
        let root = test_temp.path().join("data");
        let ordered = ordered_delta_paths(&path);
        let first: WorkspaceDeltaRecord =
            serde_json::from_slice(&std::fs::read(&ordered[0]).unwrap()).unwrap();
        let mut second: WorkspaceDeltaRecord =
            serde_json::from_slice(&std::fs::read(&ordered[1]).unwrap()).unwrap();
        second.prev_chain_sha256 = first.prev_chain_sha256;
        let raw = workspace_delta_record_bytes(&mut second).unwrap();
        std::fs::write(&ordered[1], raw).unwrap();

        assert_cached_append_fails_closed(&root, &workspace, "after-delta-reordering");
    }

    #[test]
    fn workspace_cached_head_rejects_same_count_external_branch() {
        let (test_temp, workspace, path) = workspace_with_delta_chain("same-count-branch", 3);
        let root = test_temp.path().join("data");
        let ordered = ordered_delta_paths(&path);
        let last_path = ordered.last().unwrap();
        let mut branch: WorkspaceDeltaRecord =
            serde_json::from_slice(&std::fs::read(last_path).unwrap()).unwrap();
        branch.after_sha256 = "b".repeat(64);
        branch.operations = vec![WorkspaceDeltaOperation::Set {
            path: vec!["updated_at".into()],
            value: Value::String("external-branch".into()),
        }];
        let branch_raw = workspace_delta_record_bytes(&mut branch).unwrap();
        std::fs::remove_file(last_path).unwrap();
        std::fs::write(
            workspace_delta_dir(&path).join(format!("{}.json", branch.after_sha256)),
            branch_raw,
        )
        .unwrap();
        assert_eq!(ordered_delta_paths(&path).len(), 3);

        assert_cached_append_fails_closed(&root, &workspace, "after-same-count-branch");
    }

    #[test]
    fn workspace_compaction_replays_and_rejects_preexisting_corruption() {
        let (test_temp, mut workspace, path) = workspace_with_delta_chain("compaction-corrupt", 3);
        let root = test_temp.path().join("data");
        let ordered = ordered_delta_paths(&path);
        let first: WorkspaceDeltaRecord =
            serde_json::from_slice(&std::fs::read(&ordered[0]).unwrap()).unwrap();
        let mut previous_chain = first.record_sha256;
        for (index, delta_path) in ordered.iter().enumerate().skip(1) {
            let mut record: WorkspaceDeltaRecord =
                serde_json::from_slice(&std::fs::read(delta_path).unwrap()).unwrap();
            record.prev_chain_sha256 = previous_chain;
            if index == 1 {
                record.operations[0] = WorkspaceDeltaOperation::Set {
                    path: vec!["updated_at".into()],
                    value: Value::String("corrupt-before-compaction".into()),
                };
            }
            let raw = workspace_delta_record_bytes(&mut record).unwrap();
            previous_chain = record.record_sha256.clone();
            std::fs::write(delta_path, raw).unwrap();
        }
        // Simulate a receipt that knows the rewritten bytes but not their
        // semantic damage. Only the mandatory pre-compaction replay can reject
        // the operation/after-state mismatch before publishing a checkpoint.
        workspace.persistence_head.as_mut().unwrap().chain_sha256 = previous_chain;
        let base_before = std::fs::read(&path).unwrap();
        let before = workspace.clone();
        workspace.updated_at = "force-compaction".into();
        let now = SystemTime::now() + WORKSPACE_DELTA_COMPACT_AGE + Duration::from_secs(1);
        assert!(
            save_workspace_delta_at(root.to_str().unwrap(), &before, &mut workspace, now,).is_err()
        );
        assert_eq!(std::fs::read(&path).unwrap(), base_before);
        assert_eq!(ordered_delta_paths(&path).len(), 3);
    }

    #[test]
    fn measured_workspace_pairs_use_small_exact_deltas() {
        let Ok(directory) = std::env::var("N9_WORKSPACE_PAIRS") else {
            return;
        };
        for entry in std::fs::read_dir(directory).unwrap() {
            let path = entry.unwrap().path();
            let name = path.file_name().unwrap().to_str().unwrap();
            let Some(prefix) = name.strip_suffix("before.json") else {
                continue;
            };
            let before: Value = serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
            let after: Value = serde_json::from_slice(
                &std::fs::read(path.with_file_name(format!("{prefix}after.json"))).unwrap(),
            )
            .unwrap();
            let mut operations = Vec::new();
            push_workspace_delta(&before, &after, &mut Vec::new(), &mut operations);
            let record = WorkspaceDeltaRecord {
                schema_version: 1,
                before_sha256: workspace_value_hash(&before).unwrap(),
                after_sha256: workspace_value_hash(&after).unwrap(),
                prev_chain_sha256: String::new(),
                record_sha256: String::new(),
                operations,
            };
            let mut replay = before;
            for operation in &record.operations {
                apply_workspace_delta_operation(&mut replay, operation).unwrap();
            }
            assert_eq!(replay, after);
            let test_temp = isolated_path("measured-checkpoint");
            let checkpoint = test_temp.path().join("data");
            let typed: WatchBotWorkspaceFile = serde_json::from_value(after.clone()).unwrap();
            publish_workspace_checkpoint(&checkpoint, &serde_json::to_value(typed).unwrap())
                .unwrap();
            std::fs::remove_file(checkpoint).unwrap();
            let bytes = serde_json::to_vec(&record).unwrap().len();
            assert!(bytes < 2048);
            println!(
                "P1 measured {prefix}: full={} delta={bytes} operations={} identical=true",
                serde_json::to_vec(&after).unwrap().len(),
                record.operations.len()
            );
        }
    }

    #[test]
    fn c1_enabled_legacy_job_migrates_once_and_disabled_job_stays_none() {
        let test_temp = isolated_path("c1-legacy-bootstrap");
        let root = test_temp.path().join("data");
        let mut workspace = empty_workspace("c1-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        for (id, enabled) in [("enabled", true), ("disabled", false)] {
            let job: super::super::WatchBotPersistedJob =
                serde_json::from_value(serde_json::json!({
                "config": {
                    "id": id, "name": id, "strategy_name": "fixture",
                    "dry_run": true, "enabled": enabled,
                    "market_session": if enabled { Some("krx") } else { None::<&str> }
                },
                "runtime": {}
                }))
                .unwrap();
            workspace.jobs.push(job);
        }
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "c1-user",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        let mut raw = serde_json::to_value(&workspace).unwrap();
        raw["future_root"] = serde_json::json!({"kept": 42});
        raw["jobs"][0]["runtime"]["future_runtime"] = serde_json::json!("kept");
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        publish_workspace_checkpoint(&path, &raw).unwrap();

        let first = load_all_workspaces(root.to_str().unwrap());
        assert!(first.unavailable_workspaces.is_empty());
        let enabled = first.workspaces[0]
            .jobs
            .iter()
            .find(|job| job.config.id == "enabled")
            .unwrap();
        let epoch = enabled
            .runtime
            .observation_context
            .as_ref()
            .unwrap()
            .epoch_id
            .clone();
        assert_eq!(
            enabled.runtime.observation_context.as_ref().unwrap().reason,
            "legacy_migration"
        );
        assert!(first.workspaces[0]
            .jobs
            .iter()
            .find(|job| job.config.id == "disabled")
            .unwrap()
            .runtime
            .observation_context
            .is_none());
        let stored = load_workspace_value(&path).unwrap();
        assert_eq!(stored["future_root"]["kept"], 42);
        assert_eq!(stored["jobs"][0]["runtime"]["future_runtime"], "kept");

        let second = load_all_workspaces(root.to_str().unwrap());
        let reloaded = second.workspaces[0]
            .jobs
            .iter()
            .find(|job| job.config.id == "enabled")
            .unwrap();
        assert_eq!(
            reloaded
                .runtime
                .observation_context
                .as_ref()
                .unwrap()
                .epoch_id,
            epoch
        );
    }

    #[test]
    fn n2_market_session_migration_is_explicit_and_fail_closed() {
        let mut workspace = empty_workspace("n2-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        for (id, enabled, session) in [
            ("krx", true, Some("krx")),
            ("nxt", true, Some("nxt")),
            ("unified", true, Some("unified")),
            ("missing", true, None),
            ("unknown", true, Some("mystery")),
            ("editable", false, None),
        ] {
            let job: super::super::WatchBotPersistedJob =
                serde_json::from_value(serde_json::json!({
                    "config": {
                        "id": id, "name": id, "strategy_name": "fixture",
                        "dry_run": true, "enabled": enabled,
                        "market_session": session
                    },
                    "runtime": {}
                }))
                .unwrap();
            workspace.jobs.push(job);
        }

        assert!(super::super::migrate_legacy_job_execution_settings(
            &mut workspace
        ));
        let job = |id: &str| {
            workspace
                .jobs
                .iter()
                .find(|job| job.config.id == id)
                .unwrap()
        };
        for (id, session) in [("krx", "J"), ("nxt", "NX"), ("unified", "UN")] {
            assert!(job(id).config.enabled);
            assert_eq!(job(id).config.market_session.as_deref(), Some(session));
        }
        for id in ["missing", "unknown"] {
            assert!(!job(id).config.enabled);
            assert_eq!(job(id).runtime.status, "blocked");
            assert!(job(id)
                .runtime
                .last_error
                .as_deref()
                .unwrap()
                .contains("거래 시간 설정"));
        }
        assert!(!job("editable").config.enabled);
        assert!(job("editable").config.market_session.is_none());

        // The normalized/blocked form is stable on later startups.
        assert!(!super::super::migrate_legacy_job_execution_settings(
            &mut workspace
        ));
    }

    #[test]
    fn c1_raw_delta_preserves_unknown_fields_and_readback_matches() {
        let test_temp = isolated_path("c1-raw-delta");
        let root = test_temp.path().join("data");
        let mut before = empty_workspace("c1-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
        let job: super::super::WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "config": {"id":"job","name":"job","strategy_name":"fixture","dry_run":true},
        "runtime": {}
        }))
        .unwrap();
        before.jobs.push(job);
        let path = workspace_file_path(
            root.to_str().unwrap(),
            "c1-user",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        );
        let mut raw = serde_json::to_value(&before).unwrap();
        raw["future_root"] = serde_json::json!({"unknown": true});
        raw["jobs"][0]["config"]["risk_policy"]["max_daily_entry_orders"] = 5.into();
        raw["jobs"][0]["config"]["risk_policy"]["future_policy"] = true.into();
        raw["jobs"][0]["runtime"]["future_runtime"] = serde_json::json!([1, 2, 3]);
        std::fs::create_dir_all(path.parent().unwrap()).unwrap();
        publish_workspace_checkpoint(&path, &raw).unwrap();

        let mut after = before.clone();
        after.jobs[0].runtime.status = "running".into();
        save_workspace_delta_at(
            root.to_str().unwrap(),
            &before,
            &mut after,
            SystemTime::now(),
        )
        .unwrap();
        let readback = load_workspace_value(&path).unwrap();
        assert_eq!(readback["future_root"]["unknown"], true);
        assert!(readback["jobs"][0]["config"]["risk_policy"].get("max_daily_entry_orders").is_none());
        assert_eq!(readback["jobs"][0]["config"]["risk_policy"]["future_policy"], true);
        assert_eq!(
            readback["jobs"][0]["runtime"]["future_runtime"],
            serde_json::json!([1, 2, 3])
        );
        let typed: WatchBotWorkspaceFile = serde_json::from_value(readback).unwrap();
        assert_eq!(typed.jobs[0].runtime.status, "running");

        // A rolling-upgrade writer may append an unknown-only change after our
        // cached receipt. The durable record count invalidates that receipt, so
        // the next save replays once and preserves the newer raw value.
        let external_before = load_workspace_value(&path).unwrap();
        let mut external_after = external_before.clone();
        external_after["future_root"]["version"] = 2.into();
        let mut external_record = WorkspaceDeltaRecord {
            schema_version: WORKSPACE_DELTA_SCHEMA_VERSION,
            before_sha256: workspace_value_hash(&external_before).unwrap(),
            after_sha256: workspace_value_hash(&external_after).unwrap(),
            prev_chain_sha256: after
                .persistence_head
                .as_ref()
                .unwrap()
                .chain_sha256
                .clone(),
            record_sha256: String::new(),
            operations: vec![WorkspaceDeltaOperation::Set {
                path: vec!["future_root".into(), "version".into()],
                value: 2.into(),
            }],
        };
        let external_path =
            workspace_delta_dir(&path).join(format!("{}.json", external_record.after_sha256));
        let external_raw = workspace_delta_record_bytes(&mut external_record).unwrap();
        std::fs::write(external_path, external_raw).unwrap();

        let before_second = after.clone();
        after.jobs[0].runtime.status = "idle".into();
        save_workspace_delta_at(
            root.to_str().unwrap(),
            &before_second,
            &mut after,
            SystemTime::now(),
        )
        .unwrap();
        let second_readback = load_workspace_value(&path).unwrap();
        assert_eq!(second_readback["future_root"]["version"], 2);
        assert_eq!(
            second_readback["jobs"][0]["runtime"]["future_runtime"],
            serde_json::json!([1, 2, 3])
        );
    }
}
