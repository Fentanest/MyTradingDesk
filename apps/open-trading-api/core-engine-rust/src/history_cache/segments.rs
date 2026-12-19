//! Received native rows, split by date. Legacy Saved files remain readable and
//! are never migrated by this writer. Observation clocks are separate from LRU.
use super::*;
use std::{collections::BTreeSet, path::PathBuf, time::SystemTime};

const FORMAT: u8 = 1;
// WTS #158: US index minute bars switched from raw LS t3518 end-labels to
// interval_start regular-session bars. Bumping only US index minute coordinates
// invalidates stale end-labeled segments cleanly without disturbing other keys.
const US_INDEX_MINUTE_FORMAT: u8 = 2;

fn expected_format(key: &Key) -> u8 {
    if key.market == "us" && key.index() && key.timeframe.ends_with('m') {
        US_INDEX_MINUTE_FORMAT
    } else {
        FORMAT
    }
}
const SEGMENT_BYTES: usize = 4 * 1024 * 1024;
const INDEX_BYTES: usize = 1024 * 1024;
const COVERAGE_RANGES: usize = 4096;
// Existing public chart limit; unlike MAX_BARS this is not a trading input cap.
pub(super) const SCREEN_ROWS: usize = 200_000;

#[derive(Clone, Debug, Serialize, Deserialize)]
pub(super) struct Coverage {
    pub from: NaiveDate,
    pub to: NaiveDate,
    pub as_of: DateTime<Utc>,
    pub complete: bool,
}
#[derive(Clone, Serialize, Deserialize)]
struct Part {
    format: u8,
    key: Key,
    bars: Vec<Candle>,
    // Row evidence belongs to the immutable part generation, not index/LRU clocks.
    // Old parts have no evidence until those rows are actually received again.
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    received_at: BTreeMap<i64, DateTime<Utc>>,
    observation: Option<crate::ls_rest::OverseasChartFetch>,
}
#[derive(Clone, Serialize, Deserialize)]
struct PartInfo {
    file: String,
    first: i64,
    last: i64,
    rows: usize,
    bytes: u64,
}
#[derive(Clone, Serialize, Deserialize)]
struct Index {
    format: u8,
    key: Key,
    // Opaque cache mutation identity, never an ordered source revision.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    observation_id: Option<String>,
    parts: BTreeMap<String, PartInfo>,
    coverage: Vec<Coverage>,
    observed_at: Option<DateTime<Utc>>,
    last_used_at: DateTime<Utc>,
    latest_ts: Option<i64>,
    first_supplied_ts: Option<i64>,
    pending_before: Option<NaiveDate>,
    covered_from: Option<NaiveDate>,
    krx_finality_version: u8,
    header: Option<crate::ls_rest::OverseasChartFetch>,
}
pub(super) struct Snapshot {
    pub saved: Saved,
    pub observed_at: Option<DateTime<Utc>>,
    pub coverage: Vec<Coverage>,
    pub observation: Option<crate::ls_rest::OverseasChartFetch>,
    pub missing: Vec<(NaiveDate, NaiveDate)>,
}
impl Snapshot {
    pub(super) fn desk_minute_evidence(
        &self,
        request: &Request,
    ) -> Option<(&crate::ls_rest::OverseasChartFetch, i64)> {
        let observation = self.observation.as_ref()?;
        let before = revalidation::boundary_of(observation)?;
        let source_start = request.from.pred_opt()?.format("%Y%m%d").to_string();
        if !self.missing.is_empty()
            || self.saved.pending_before.is_some()
            || observation.tr != "g3203"
            || observation.requested_start_date != source_start
            || observation.parse_errors != 0
            || observation.truncated
            || observation.completed_at.is_none_or(|at| at < before)
            || !(observation.reached_floor || observation.end_signal.is_some())
            || self.saved.bars.is_empty()
            || self.saved.bars.len() != observation.candles.len()
            || self.saved.bars.iter().zip(&observation.candles).any(|(row, wire)| {
                !self.saved.received_at.contains_key(&row.ts)
                    || !revalidation::same_anchor(row, &Candle::new(
                        wire.ts, wire.open, wire.high, wire.low, wire.close, wire.volume,
                    ))
            })
        {
            return None;
        }
        Some((observation, before))
    }
}
#[derive(Clone, Debug, Serialize)]
pub(crate) struct CacheIssue {
    pub path: String,
    pub kind: String,
    pub reason: String,
}
#[derive(Debug, thiserror::Error)]
#[error("cache content corrupt: {0}")]
struct Corrupt(String);
fn corrupt(reason: impl ToString) -> anyhow::Error {
    Corrupt(reason.to_string()).into()
}
fn unavailable(error: &anyhow::Error) -> bool {
    error.is::<Corrupt>()
        || error
            .downcast_ref::<std::io::Error>()
            .is_some_and(|e| e.kind() == std::io::ErrorKind::NotFound)
}
fn issue(root: &str, path: &Path, kind: &str, error: &anyhow::Error) {
    tracing::warn!(path = %path.display(), kind, %error, "history cache degraded");
    let mut all = STATUS.lock().unwrap_or_else(|e| e.into_inner());
    let status = all.entry(root.into()).or_insert_with(|| Status {
        limit_bytes: MAX_DISK_BYTES,
        ..Default::default()
    });
    let path = path.to_string_lossy().into_owned();
    status.issues.retain(|i| i.path != path);
    status.issues.push(CacheIssue {
        path,
        kind: kind.into(),
        reason: error.to_string(),
    });
}
fn clear_issue(root: &str, path: &Path) {
    if let Some(status) = STATUS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .get_mut(root)
    {
        status.issues.retain(|i| {
            i.path != path.to_string_lossy()
                || matches!(i.kind.as_str(), "recovered_index" | "evicted_index")
        });
    }
}
fn index_outcome(root: &str, path: &Path, kind: &str) {
    let mut all = STATUS.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(issue) = all.get_mut(root).and_then(|s| {
        s.issues
            .iter_mut()
            .find(|i| i.path == path.to_string_lossy() && i.kind == "corrupt_index")
    }) {
        issue.kind = kind.into();
        tracing::warn!(path=%path.display(),kind,reason=%issue.reason,"history cache damaged index resolved");
    }
}
#[derive(Clone, Debug, Default, Serialize)]
pub(crate) struct Status {
    pub used_bytes: u64,
    pub limit_bytes: u64,
    pub protected_bytes: u64,
    pub protected_overflow: bool,
    pub quarantined_bytes: u64,
    pub unreclaimable_bytes: u64,
    pub budget_overflow: bool,
    pub issues: Vec<CacheIssue>,
}
pub(crate) const VIEW_LEASE_SECS: i64 = 180;

struct View {
    generation: u64,
    ids: BTreeSet<String>,
    expires_at: DateTime<Utc>,
}
#[derive(Default)]
struct Pins {
    active: BTreeMap<(String, String), usize>,
    views: BTreeMap<(String, String), View>,
    job_owners: BTreeMap<(String, String), BTreeSet<String>>,
}
static PINS: LazyLock<std::sync::Mutex<Pins>> =
    LazyLock::new(|| std::sync::Mutex::new(Pins::default()));
static STATUS: LazyLock<std::sync::Mutex<BTreeMap<String, Status>>> =
    LazyLock::new(|| std::sync::Mutex::new(BTreeMap::new()));
pub(crate) struct Pin {
    root: String,
    ids: Vec<String>,
}
impl Drop for Pin {
    fn drop(&mut self) {
        let mut p = PINS.lock().unwrap_or_else(|e| e.into_inner());
        for id in &self.ids {
            let key = (self.root.clone(), id.clone());
            if let Some(n) = p.active.get_mut(&key) {
                *n -= 1;
                if *n == 0 {
                    p.active.remove(&key);
                }
            }
        }
    }
}
fn protect_key(key: &Key) -> Key {
    Key {
        timeframe: planning::resolve_source_spec(key).protect_key_timeframe.into(),
        ..key.clone()
    }
}
// The old reader still consumes an existing legacy KR rollup during Stage A.
// Do not reserve an absent rollup or a consumption-only yearly index.
fn protection_ids(root: &str, keys: &[Key]) -> Result<BTreeSet<String>> {
    let mut ids = BTreeSet::new();
    for key in keys {
        let source = protect_key(key);
        ids.insert(source.file_id()?);
        if key.market == "kr" && source != *key {
            let id = key.file_id()?;
            if Path::new(root).join("history-cache").join(format!("{id}.json")).try_exists()? {
                ids.insert(id);
            }
        }
    }
    Ok(ids)
}

pub(crate) fn pin(root: &str, key: &Key) -> Result<Pin> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let ids = protection_ids(root, std::slice::from_ref(key))?
        .into_iter()
        .collect::<Vec<_>>();
    Ok(pin_ids(root, ids))
}

// Callers hold STORE before registering the active pin.
fn pin_ids(root: &str, ids: Vec<String>) -> Pin {
    let mut pins = PINS.lock().unwrap_or_else(|e| e.into_inner());
    for id in &ids {
        *pins.active.entry((root.into(), id.clone())).or_default() += 1;
    }
    Pin {
        root: root.into(),
        ids,
    }
}
// The job's caller releases this owner when the job stops.
pub(crate) fn set_job_owner(root: &str, owner: &str, keys: &[Key]) -> Result<()> {
    anyhow::ensure!(
        !owner.is_empty() && owner.len() <= 128,
        "invalid cache pin owner"
    );
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let ids = protection_ids(root, keys)?;
    let mut p = PINS.lock().unwrap_or_else(|e| e.into_inner());
    let id = (root.into(), owner.into());
    if ids.is_empty() {
        p.job_owners.remove(&id);
    } else {
        p.job_owners.insert(id, ids);
    }
    drop(p);
    // Registration also observes pre-existing files after a process restart;
    // protected overflow must not wait for another provider write to appear.
    make_room(root, 0, MAX_DISK_BYTES)?;
    Ok(())
}
fn prune_expired_views_locked(pins: &mut Pins, root: &str, now: DateTime<Utc>) {
    pins.views.retain(|(r, _), view| Path::new(r) != Path::new(root) || view.expires_at > now);
}

#[derive(Debug, thiserror::Error)]
#[error("invalid history cache view owner, prefix, or coordinates")]
pub(super) struct InvalidView;

fn validate_view_owner(owner: &str) -> Result<()> {
    anyhow::ensure!(owner.starts_with("view:") && (6..=128).contains(&owner.len()), InvalidView);
    Ok(())
}

#[derive(Serialize)]
pub(super) struct Attached {
    attached: bool,
    stale: bool,
    generation: u64,
    expires_at_ms: Option<i64>,
    protected_ids: BTreeSet<String>,
    status: Status,
}

pub(super) fn attach_view_owner(root: &str, owner: &str, generation: u64, keys: &[Key]) -> Result<Attached> {
    attach_view_owner_at(root, owner, generation, keys, Utc::now())
}

fn attach_view_owner_at(
    root: &str, owner: &str, generation: u64, keys: &[Key], now: DateTime<Utc>,
) -> Result<Attached> {
    validate_view_owner(owner)?;
    anyhow::ensure!(keys.len() <= 8 && keys.iter().all(|key| key.validate().is_ok()), InvalidView);
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let id = (root.into(), owner.into());
    let mut pins = PINS.lock().unwrap_or_else(|e| e.into_inner());
    prune_expired_views_locked(&mut pins, root, now);
    if let Some(view) = pins.views.get(&id).filter(|view| view.generation > generation) {
        return Ok(Attached {
            attached: false,
            stale: true,
            generation: view.generation,
            expires_at_ms: Some(view.expires_at.timestamp_millis()),
            protected_ids: view.ids.clone(),
            status: status(root),
        });
    }
    drop(pins);
    let ids = protection_ids(root, keys)?;
    let mut pins = PINS.lock().unwrap_or_else(|e| e.into_inner());
    let expires_at = now + chrono::TimeDelta::seconds(VIEW_LEASE_SECS);
    let attached = !ids.is_empty();
    let (expires_at_ms, changed) = if attached {
        let expires_at = pins.views.get(&id).filter(|view| view.generation == generation)
            .map_or(expires_at, |view| view.expires_at.max(expires_at));
        pins.views.insert(id, View { generation, ids: ids.clone(), expires_at });
        (Some(expires_at.timestamp_millis()), true)
    } else {
        (None, pins.views.remove(&id).is_some())
    };
    drop(pins);
    Ok(Attached {
        attached,
        stale: false,
        generation,
        expires_at_ms,
        protected_ids: ids,
        status: if changed { make_room_at(root, 0, MAX_DISK_BYTES, now)? } else { status(root) },
    })
}

#[derive(Serialize)]
pub(super) struct Renewed {
    renewed: bool,
    expired: bool,
    stale: bool,
    expires_at_ms: Option<i64>,
}

pub(super) fn renew_view_owner(root: &str, owner: &str, generation: u64) -> Result<Renewed> {
    renew_view_owner_at(root, owner, generation, Utc::now())
}

fn renew_view_owner_at(root: &str, owner: &str, generation: u64, now: DateTime<Utc>) -> Result<Renewed> {
    validate_view_owner(owner)?;
    let mut pins = PINS.lock().unwrap_or_else(|e| e.into_inner());
    prune_expired_views_locked(&mut pins, root, now);
    let view = pins.views.get_mut(&(root.into(), owner.into()));
    let expired = view.is_none();
    let mut result = Renewed { renewed: false, expired, stale: false, expires_at_ms: None };
    if let Some(view) = view {
        result.renewed = generation == view.generation;
        result.stale = generation < view.generation;
        if result.renewed {
            view.expires_at = view.expires_at.max(now + chrono::TimeDelta::seconds(VIEW_LEASE_SECS));
            result.expires_at_ms = Some(view.expires_at.timestamp_millis());
        }
    }
    Ok(result)
}

#[derive(Serialize)]
pub(super) struct Detached {
    detached: bool,
    status: Status,
}

pub(super) fn detach_view_owner(root: &str, owner: &str, generation: u64) -> Result<Detached> {
    detach_view_owner_at(root, owner, generation, Utc::now())
}

fn detach_view_owner_at(root: &str, owner: &str, generation: u64, now: DateTime<Utc>) -> Result<Detached> {
    validate_view_owner(owner)?;
    detach_views_at(root, now, |name, view| name == owner && generation >= view.generation)
}

pub(super) fn detach_view_prefix(root: &str, prefix: &str) -> Result<Detached> {
    detach_view_prefix_at(root, prefix, Utc::now())
}

fn detach_view_prefix_at(root: &str, prefix: &str, now: DateTime<Utc>) -> Result<Detached> {
    anyhow::ensure!(prefix.len() < 128 && prefix.strip_prefix("view:")
        .and_then(|rest| rest.strip_suffix(':'))
        .is_some_and(|session| !session.is_empty() && !session.contains(':')), InvalidView);
    detach_views_at(root, now, |name, _| name.starts_with(prefix))
}

fn detach_views_at(
    root: &str, now: DateTime<Utc>, matches: impl Fn(&str, &View) -> bool,
) -> Result<Detached> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let mut pins = PINS.lock().unwrap_or_else(|e| e.into_inner());
    prune_expired_views_locked(&mut pins, root, now);
    let before = pins.views.len();
    pins.views.retain(|(r, owner), view| r != root || !matches(owner, view));
    let detached = pins.views.len() != before;
    drop(pins);
    let status = if detached { make_room_at(root, 0, MAX_DISK_BYTES, now)? } else { status(root) };
    Ok(Detached { detached, status })
}

pub(super) fn protected(root: &str, now: DateTime<Utc>) -> BTreeSet<String> {
    let mut pins = PINS.lock().unwrap_or_else(|e| e.into_inner());
    prune_expired_views_locked(&mut pins, root, now);
    let root = Path::new(root);
    let mut ids = BTreeSet::new();
    ids.extend(pins.active.keys().filter(|(r, _)| Path::new(r) == root).map(|(_, id)| id.clone()));
    for ((r, _), view) in &pins.views {
        if Path::new(r) == root {
            ids.extend(view.ids.iter().cloned());
        }
    }
    for ((r, _), job) in &pins.job_owners {
        if Path::new(r) == root {
            ids.extend(job.iter().cloned());
        }
    }
    ids
}
pub(crate) fn status(root: &str) -> Status {
    STATUS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .get(root)
        .cloned()
        .unwrap_or(Status {
            limit_bytes: MAX_DISK_BYTES,
            ..Default::default()
        })
}
fn base(root: &str) -> PathBuf {
    Path::new(root).join("history-cache/segments-v1")
}
fn base_v2(root: &str) -> PathBuf {
    Path::new(root).join("history-cache/segments-v2")
}
fn directory(root: &str, key: &Key) -> Result<PathBuf> {
    Ok(base(root).join(key.file_id()?))
}
fn index_at(dir: &Path) -> PathBuf {
    dir.join("index.json")
}
fn index_bytes(dir: &Path) -> Result<Option<Vec<u8>>> {
    use std::io::Read;
    let file = match std::fs::File::open(index_at(dir)) {
        Ok(file) => file,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(e) => return Err(e.into()),
    };
    if file.metadata()?.len() > INDEX_BYTES as u64 {
        return Err(corrupt("cache index byte limit"));
    }
    let mut raw = Vec::new();
    file.take(INDEX_BYTES as u64 + 1).read_to_end(&mut raw)?;
    if raw.len() > INDEX_BYTES {
        return Err(corrupt("cache index byte limit"));
    }
    Ok(Some(raw))
}
fn bucket_span(key: &Key, bucket: &str) -> Result<(NaiveDate, NaiveDate)> {
    if key.timeframe.ends_with('m') {
        let day = NaiveDate::parse_from_str(bucket, "%Y%m%d").map_err(corrupt)?;
        if day.format("%Y%m%d").to_string() != bucket {
            return Err(corrupt("noncanonical cache date bucket"));
        }
        Ok((day, day))
    } else {
        let year = bucket.parse::<i32>().map_err(corrupt)?;
        let first = NaiveDate::from_ymd_opt(year, 1, 1)
            .ok_or_else(|| corrupt("invalid cache bucket year"))?;
        if first.format("%Y").to_string() != bucket {
            return Err(corrupt("noncanonical cache year bucket"));
        }
        Ok((
            NaiveDate::from_ymd_opt(year, 1, 1)
                .ok_or_else(|| corrupt("invalid cache bucket year"))?,
            NaiveDate::from_ymd_opt(year, 12, 31)
                .ok_or_else(|| corrupt("invalid cache bucket year"))?,
        ))
    }
}
fn validate_buckets(index: &Index) -> Result<()> {
    for (bucket, part) in &index.parts {
        bucket_span(&index.key, bucket)?;
        if !part.file.starts_with(&format!("{bucket}-")) {
            return Err(corrupt("native index bucket/file mismatch"));
        }
    }
    Ok(())
}
fn read_index(dir: &Path, key: &Key) -> Result<Option<Index>> {
    let Some(raw) = index_bytes(dir)? else {
        return Ok(None);
    };
    let index: Index = serde_json::from_slice(&raw).map_err(corrupt)?;
    if index.format != expected_format(key) || index.key != *key {
        return Err(corrupt("invalid native cache index"));
    }
    validate_buckets(&index)?;
    Ok(Some(index))
}
// Content damage is a cold coordinate, not a permanent read/write failure.
// Real I/O errors remain errors; index replacement waits for the next commit.
fn recoverable_index(root: &str, dir: &Path, key: &Key) -> Result<Option<Index>> {
    match read_index(dir, key) {
        Ok(index) => Ok(index),
        Err(error) => {
            issue(
                root,
                &index_at(dir),
                if error.is::<Corrupt>() {
                    "corrupt_index"
                } else {
                    "index_io"
                },
                &error,
            );
            // Capacity accounting must see the damage found here (it is not a
            // change of the directories the guard watches).
            sync_coordinate(root, &before(root), dir);
            if error.is::<Corrupt>() {
                Ok(None)
            } else {
                Err(error)
            }
        }
    }
}
fn read_part(dir: &Path, key: &Key, info: &PartInfo) -> Result<Part> {
    if info.file.contains('/') || info.file.contains('\\') || !info.file.ends_with(".json") {
        return Err(corrupt("invalid native segment path"));
    }
    use std::io::Read;
    let file = std::fs::File::open(dir.join(&info.file))?;
    if file.metadata()?.len() > SEGMENT_BYTES as u64 {
        return Err(corrupt("cache segment byte limit"));
    }
    let mut raw = Vec::new();
    file.take(SEGMENT_BYTES as u64 + 1).read_to_end(&mut raw)?;
    if raw.len() > SEGMENT_BYTES {
        return Err(corrupt("cache segment byte limit"));
    }
    let digest = info
        .file
        .strip_suffix(".json")
        .and_then(|name| name.rsplit_once('-'))
        .map(|(_, digest)| digest)
        .ok_or_else(|| corrupt("missing native segment generation"))?;
    if crate::calendar_contract::hash(&raw) != digest {
        return Err(corrupt("native segment generation mismatch"));
    }
    let part: Part = serde_json::from_slice(&raw).map_err(corrupt)?;
    if part.format != expected_format(key)
        || part.key != *key
        || !part.bars.iter().all(valid_bar)
        || !part.bars.windows(2).all(|w| w[0].ts < w[1].ts)
    {
        return Err(corrupt("invalid native segment"));
    }
    let bucket = info
        .file
        .strip_suffix(".json")
        .and_then(|s| s.rsplit_once('-'))
        .unwrap()
        .0;
    if part.bars.first().map(|c| c.ts) != Some(info.first)
        || part.bars.last().map(|c| c.ts) != Some(info.last)
        || part
            .bars
            .first()
            .map(|c| date_bucket(key, c))
            .transpose()
            .map_err(corrupt)?
            .as_deref()
            != Some(bucket)
        || part
            .bars
            .last()
            .map(|c| date_bucket(key, c))
            .transpose()
            .map_err(corrupt)?
            .as_deref()
            != Some(bucket)
    {
        return Err(corrupt("native segment/index bounds mismatch"));
    }
    Ok(part)
}
// Usage is not observation evidence. Legacy price bytes and mtime stay intact.
fn usage_path(root: &str, id: &str) -> PathBuf {
    Path::new(root).join("history-cache/usage-v1").join(id)
}
pub(super) fn touch_legacy(path: &Path, key: &Key) -> Result<()> {
    let root = path
        .parent()
        .and_then(Path::parent)
        .context("invalid cache path")?
        .to_string_lossy();
    let usage = usage_path(&root, &key.file_id()?);
    let guard = before(&root);
    let result = (|| -> Result<()> {
        std::fs::create_dir_all(usage.parent().unwrap())?;
        atomic(&usage, Utc::now().timestamp_millis().to_string().as_bytes())
    })();
    sync_legacy(&root, &guard, &key.file_id()?);
    match result {
        Ok(()) => clear_issue(&root, &usage),
        Err(e) => issue(&root, &usage, "usage_io", &e),
    }
    Ok(())
}
fn compact_coverage(coverage: &mut Vec<Coverage>) {
    // Incomplete walks are not coverage evidence. A union uses the oldest
    // observation time, never claiming a newer confirmation for an older span.
    coverage.retain(|c| c.complete && c.from <= c.to);
    coverage.sort_by_key(|c| (c.from, c.to));
    let mut merged: Vec<Coverage> = Vec::new();
    for next in coverage.drain(..) {
        if let Some(prior) = merged
            .last_mut()
            .filter(|p| next.from <= p.to.succ_opt().unwrap_or(p.to))
        {
            prior.to = prior.to.max(next.to);
            prior.as_of = prior.as_of.min(next.as_of);
        } else {
            merged.push(next);
        }
    }
    // Evict only old proof, never prices. Disjoint historical query windows
    // cannot grow the index without bound either; absent proof means recheck.
    if merged.len() > COVERAGE_RANGES {
        merged.sort_by_key(|c| (c.as_of, c.to));
        merged.drain(..merged.len() - COVERAGE_RANGES);
        merged.sort_by_key(|c| (c.from, c.to));
    }
    *coverage = merged;
}
fn subtract_missing(
    mut coverage: Vec<Coverage>,
    missing: &[(NaiveDate, NaiveDate)],
) -> Vec<Coverage> {
    for (from, to) in missing {
        let mut kept = vec![];
        for c in coverage {
            if c.to < *from || c.from > *to {
                kept.push(c);
                continue;
            }
            if c.from < *from {
                kept.push(Coverage {
                    to: from.pred_opt().unwrap(),
                    ..c.clone()
                });
            }
            if c.to > *to {
                kept.push(Coverage {
                    from: to.succ_opt().unwrap(),
                    ..c
                });
            }
        }
        coverage = kept;
    }
    coverage
}
// Removes the process-unique temp file unless the rename consumed it.
struct TempFile(Option<PathBuf>);
impl Drop for TempFile {
    fn drop(&mut self) {
        if let Some(path) = self.0.take() {
            let _ = std::fs::remove_file(path);
        }
    }
}
static TEMP_SEQ: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
// One-time nonce per process boot: hex PID + 16-hex-digit nanoseconds since epoch.
// Survives PID reuse across container restarts because the timestamp differs.
static PROCESS_NONCE: std::sync::OnceLock<String> = std::sync::OnceLock::new();
fn process_nonce() -> &'static str {
    PROCESS_NONCE.get_or_init(|| {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos() as u64)
            .unwrap_or(0);
        format!("{:x}-{:016x}", std::process::id(), nanos)
    })
}
// Write the bytes to a unique temp name, flush them, then rename over `path`.
// The directory entry is flushed separately (sync_dir_entry) so one commit with
// several files pays for one directory sync.
fn write_durable(path: &Path, bytes: &[u8]) -> Result<()> {
    use std::io::Write;
    #[cfg(test)]
    {
        anyhow::ensure!(!FAIL_WRITE.lock().unwrap().iter().any(|p| p == path), "injected write failure");
        let hold = HOLD_WRITE.lock().unwrap().clone();
        if let Some((_marker, entered, release)) = hold.filter(|h| path.to_string_lossy().contains(&h.0)) {
            let _ = entered.send(());
            let (open, cv) = &*release;
            let _open = cv.wait_while(open.lock().unwrap(), |open| !*open).unwrap();
        }
    }
    let seq = TEMP_SEQ.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
    let name = path.file_name().context("invalid cache file name")?.to_string_lossy();
    let tmp = path.with_file_name(format!(".{name}.tmp-{}-{seq}", process_nonce()));
    let mut guard = TempFile(Some(tmp.clone()));
    let mut file = std::fs::File::create(&tmp)?;
    file.write_all(bytes)?;
    file.sync_all()?;
    drop(file);
    std::fs::rename(&tmp, path)?;
    guard.0 = None;
    Ok(())
}
fn sync_dir_entry(dir: &Path) -> Result<()> {
    std::fs::File::open(dir)?.sync_all()?;
    Ok(())
}
fn atomic(path: &Path, bytes: &[u8]) -> Result<()> {
    write_durable(path, bytes)?;
    sync_dir_entry(path.parent().context("invalid cache path")?)
}
fn date_bucket(key: &Key, c: &Candle) -> Result<String> {
    let date = provider::bar_date(key, c.ts)?;
    Ok(if key.timeframe.ends_with('m') {
        date.format("%Y%m%d").to_string()
    } else {
        date.format("%Y").to_string()
    })
}
// Caller holds STORE so index, rows and observation clock describe one snapshot.
pub(super) fn load_locked(root: &str, key: &Key, touch: bool) -> Result<Option<Snapshot>> {
    load_locked_limit(root, key, touch, None)
}
fn load_locked_limit(
    root: &str,
    key: &Key,
    touch: bool,
    limit: Option<usize>,
) -> Result<Option<Snapshot>> {
    load_selected(root, key, directory(root, key)?, touch, limit, None, false)
}
pub(super) fn period_window(
    key: &Key,
    (from, to): (NaiveDate, NaiveDate),
) -> Result<(NaiveDate, NaiveDate)> {
    if matches!(key.timeframe.as_str(), "W" | "M" | "Y") {
        let tf = crate::candle_expectations::Timeframe::parse(&key.timeframe)?;
        Ok((tf.bounds(from)?.0, tf.bounds(to)?.1))
    } else {
        Ok((from, to))
    }
}

fn load_selected(
    root: &str,
    key: &Key,
    dir: PathBuf,
    touch: bool,
    limit: Option<usize>,
    range: Option<(NaiveDate, NaiveDate)>,
    edges: bool,
) -> Result<Option<Snapshot>> {
    let read = recoverable_index(root, &dir, key)?;
    let Some(mut index) = read else {
        return Ok(None);
    };
    // A window coverage consumer may need the nearest stored dates on either
    // side as boundary witnesses. It never needs the whole coordinate.
    let selection = range.map(|window| period_window(key, window)).transpose()?;
    let selection = selection.map(|(from, to)| {
        if !edges {
            return (from, to);
        }
        let spans = index
            .parts
            .keys()
            .map(|b| bucket_span(key, b).expect("validated bucket"))
            .collect::<Vec<_>>();
        let before = spans
            .iter()
            .filter(|(_, last)| *last < from)
            .max_by_key(|(_, last)| *last)
            .map(|(first, _)| *first);
        let after = spans
            .iter()
            .filter(|(first, _)| *first > to)
            .min_by_key(|(first, _)| *first)
            .map(|(_, last)| *last);
        (before.unwrap_or(from), after.unwrap_or(to))
    });
    let mut bars = BTreeMap::new();
    let mut received_at = BTreeMap::new();
    let mut wire = BTreeMap::new();
    let mut parts = index
        .parts
        .iter()
        .filter_map(|(bucket, part)| {
            let (first, last) = bucket_span(key, bucket).expect("index buckets validated");
            selection
                .is_none_or(|(from, to)| first <= to && last >= from)
                .then_some((bucket, part))
        })
        .collect::<Vec<_>>();
    parts.sort_by_key(|(_, part)| std::cmp::Reverse(part.last));
    let mut loaded = 0;
    let mut missing = vec![];
    for (bucket, info) in parts {
        if limit.is_some_and(|limit| loaded >= limit) {
            break;
        }
        let part = match read_part(&dir, key, info) {
            Ok(part) => {
                clear_issue(root, &dir.join(&info.file));
                part
            }
            Err(e) if unavailable(&e) => {
                issue(
                    root,
                    &dir.join(&info.file),
                    if e.is::<Corrupt>() {
                        "corrupt_segment"
                    } else {
                        "missing_segment"
                    },
                    &e,
                );
                let (from, to) = bucket_span(key, bucket)?;
                missing.push(selection.map_or((from, to), |(lo, hi)| (from.max(lo), to.min(hi))));
                continue;
            }
            Err(e) => {
                issue(root, &dir.join(&info.file), "read_io", &e);
                return Err(e);
            }
        };
        loaded += part.bars.len();
        received_at.extend(part.received_at);
        bars.extend(part.bars.into_iter().map(|c| (c.ts, c)));
        if let Some(obs) = part.observation {
            wire.extend(obs.candles.into_iter().map(|c| (c.ts, c)));
        }
    }
    if let Some((from, to)) = selection {
        bars.retain(|_, c| provider::bar_date(key, c.ts).is_ok_and(|d| (from..=to).contains(&d)));
        wire.retain(|ts, _| bars.contains_key(ts));
    }
    if let Some(limit) = limit {
        while bars.len() > limit {
            bars.pop_first();
        }
        wire.retain(|ts, _| bars.contains_key(ts));
    }
    received_at.retain(|ts, _| bars.contains_key(ts));
    let observation = index.header.take().map(|mut header| {
        header.candles = wire.into_values().collect();
        header
    });
    if touch {
        index.last_used_at = Utc::now();
        let mut persisted = index.clone();
        persisted.header = observation.as_ref().map(|v| {
            let mut h = v.clone();
            h.candles.clear();
            h
        });
        let guard = before(root);
        match atomic(&index_at(&dir), &serde_json::to_vec(&persisted)?) {
            Ok(()) => {
                sync_coordinate(root, &guard, &dir);
                clear_issue(root, &index_at(&dir))
            }
            Err(e) => issue(root, &index_at(&dir), "usage_io", &e),
        }
    }
    Ok(Some(Snapshot {
        saved: Saved {
            key: key.clone(),
            bars: bars.into_values().collect(),
            pending_before: index.pending_before,
            covered_from: index.covered_from,
            first_supplied_ts: index.first_supplied_ts,
            krx_finality_version: index.krx_finality_version,
            received_at,
        },
        observed_at: index.observed_at,
        coverage: subtract_missing(index.coverage, &missing)
            .into_iter()
            .filter_map(|mut c| {
                if let Some((from, to)) = if edges { selection } else { range } {
                    c.from = c.from.max(from);
                    c.to = c.to.min(to);
                }
                (c.from <= c.to).then_some(c)
            })
            .collect(),
        observation,
        missing,
    }))
}
pub(super) fn load_native(root: &str, key: &Key, touch: bool) -> Result<Option<Snapshot>> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    load_locked(root, key, touch)
}

pub(super) fn load_recent(root: &str, key: &Key, limit: usize) -> Result<Option<Snapshot>> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    load_locked_limit(root, key, true, Some(limit))
}

// Caller holds STORE. Only intersecting immutable files are opened; all
// remaining index metadata and legacy values stay on disk unchanged.
fn load_window_locked(
    root: &str,
    key: &Key,
    from: NaiveDate,
    to: NaiveDate,
    touch: bool,
) -> Result<Option<Snapshot>> {
    anyhow::ensure!(from <= to, "invalid cache read range");
    load_selected(root, key, directory(root, key)?, touch, None, Some((from, to)), false)
}
pub(super) fn load_window(
    root: &str,
    key: &Key,
    from: NaiveDate,
    to: NaiveDate,
    touch: bool,
) -> Result<Option<Snapshot>> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    load_window_locked(root, key, from, to, touch)
}

pub(super) fn load_window_edges(
    root: &str,
    key: &Key,
    from: NaiveDate,
    to: NaiveDate,
) -> Result<Option<Snapshot>> {
    anyhow::ensure!(from <= to, "invalid cache read range");
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    load_selected(root, key, directory(root, key)?, true, None, Some((from, to)), true)
}

/// The windowed read of the v2 directory, with the same contract as [`load_window`]. Keys that
/// `planning::uses_direct_v2` writes live only there, so a v1 window read never sees them.
pub(super) fn load_v2_window(
    root: &str,
    key: &Key,
    from: NaiveDate,
    to: NaiveDate,
    touch: bool,
) -> Result<Option<Snapshot>> {
    anyhow::ensure!(from <= to, "invalid cache read range");
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    load_selected(root, key, base_v2(root).join(key.file_id()?), touch, None, Some((from, to)), false)
}

// DirectNativeV1 selection is physically isolated from v1 and legacy JSON.
#[allow(dead_code)] // M1 connects the direct-source reader.
pub(super) fn load_v2(
    root: &str,
    key: &Key,
    limit: Option<usize>,
    range: Option<(NaiveDate, NaiveDate)>,
) -> Result<Option<Snapshot>> {
    anyhow::ensure!(range.is_none_or(|(from, to)| from <= to), "invalid cache read range");
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    load_selected(root, key, base_v2(root).join(key.file_id()?), true, limit, range, false)
}

// Query planning needs actual preceding values, not the lifetime minimum in
// first_supplied_ts. Walk stored buckets backwards only until its witnesses exist.
pub(super) fn load_before(
    root: &str,
    key: &Key,
    from: NaiveDate,
    count: usize,
) -> Result<Vec<(Candle, Option<DateTime<Utc>>)>> {
    let (from, _) = period_window(key, (from, from))?;
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let dir = directory(root, key)?;
    let Some(index) = recoverable_index(root, &dir, key)? else {
        return Ok(vec![]);
    };
    let mut before = Vec::new();
    for (bucket, info) in index.parts.iter().rev() {
        if bucket_span(key, bucket)?.0 >= from {
            continue;
        }
        let part = match read_part(&dir, key, info) {
            Ok(part) => part,
            Err(error) if unavailable(&error) => {
                issue(
                    root,
                    &dir.join(&info.file),
                    "planning_prefix_unavailable",
                    &error,
                );
                continue;
            }
            Err(error) => {
                issue(root, &dir.join(&info.file), "read_io", &error);
                return Err(error);
            }
        };
        before.extend(
            part.bars
                .into_iter()
                .rev()
                .filter(|c| provider::bar_date(key, c.ts).is_ok_and(|d| d < from))
                .take(count - before.len())
                .map(|c| (c, part.received_at.get(&c.ts).copied())),
        );
        if before.len() == count {
            break;
        }
    }
    Ok(before)
}

#[derive(Clone)]
struct Candidate {
    id: String,
    paths: Vec<PathBuf>,
    used: SystemTime,
    bytes: u64,
    pinned: bool,
    quarantined: bool,
    reclaimable: bool,
    // (mtime, len) of the file whose content decided this entry: the legacy price
    // file or a coordinate's index.json. A stat per entry notices an in-place
    // rewrite the directory mtimes cannot see, without parsing anything.
    stamp: Option<(SystemTime, u64)>,
}
fn stamp_of(path: &Path) -> Option<(SystemTime, u64)> {
    std::fs::metadata(path).ok().and_then(|m| Some((m.modified().ok()?, m.len())))
}

// In-memory capacity index. A cold root is scanned once; later commits update
// single entries, so a page write never re-reads every cache index. The guard is
// the mtime of the directories whose entries come and go; any change we did not
// make ourselves (or an mtime too fresh to tell) makes the next use rebuild.
#[derive(Clone, PartialEq, Eq, Default)]
struct Guard {
    mtimes: [Option<SystemTime>; 4],
    racy: bool,
}
struct DiskIndex {
    guard: Guard,
    entries: BTreeMap<PathBuf, Candidate>,
}
static DISK: LazyLock<std::sync::Mutex<BTreeMap<String, DiskIndex>>> =
    LazyLock::new(|| std::sync::Mutex::new(BTreeMap::new()));
#[cfg(test)]
pub(super) static FULL_SCANS: std::sync::Mutex<BTreeMap<String, usize>> = std::sync::Mutex::new(BTreeMap::new());
// Test-only failure injection for one exact destination path (the unique temp
// name makes a pre-created blocking directory impossible).
#[cfg(test)]
pub(super) static FAIL_WRITE: std::sync::Mutex<Vec<PathBuf>> = std::sync::Mutex::new(Vec::new());

// Test-only: a write whose destination path contains the marker reports it
// entered, then blocks (on its blocking thread) until released.
#[cfg(test)]
pub(super) static HOLD_WRITE: std::sync::Mutex<Option<(String, std::sync::mpsc::Sender<()>, std::sync::Arc<(std::sync::Mutex<bool>, std::sync::Condvar)>)>> =
    std::sync::Mutex::new(None);

fn guard_now(root: &str) -> Guard {
    let cache = Path::new(root).join("history-cache");
    let dirs = [cache.clone(), base(root), base_v2(root), cache.join("usage-v1")];
    let now = SystemTime::now();
    let mut guard = Guard::default();
    for (slot, dir) in guard.mtimes.iter_mut().zip(dirs) {
        *slot = std::fs::metadata(dir).and_then(|m| m.modified()).ok();
        if slot.is_some_and(|m| now.duration_since(m).map_or(true, |age| age < std::time::Duration::from_millis(100))) {
            guard.racy = true;
        }
    }
    guard
}
/// Snapshot taken before a cache mutation; `Guard` equality proves nobody else
/// changed the tree in between.
pub(super) struct Before(std::cell::RefCell<Guard>);
pub(super) fn before(root: &str) -> Before {
    Before(std::cell::RefCell::new(guard_now(root)))
}
fn disk_apply(root: &str, before: &Before, f: impl FnOnce(&mut BTreeMap<PathBuf, Candidate>) -> Result<()>) {
    let mut all = DISK.lock().unwrap_or_else(|e| e.into_inner());
    let Some(idx) = all.get_mut(root) else { return };
    // `idx.guard.racy` is only set by a scan taken while a directory was too fresh
    // to trust. Our own earlier mutations leave fresh mtimes but are known state.
    if idx.guard.racy || idx.guard.mtimes != before.0.borrow().mtimes || f(&mut idx.entries).is_err() {
        all.remove(root);
        return;
    }
    // The change just made is ours and already applied to `entries`: record its mtimes as known.
    idx.guard = Guard { racy: false, ..guard_now(root) };
    // Several syncs may share one snapshot; the next one starts from our own result.
    *before.0.borrow_mut() = idx.guard.clone();
}
fn sync_coordinate(root: &str, before: &Before, dir: &Path) {
    let scanned = (|| -> Result<Option<Candidate>> {
        if dir.symlink_metadata().is_err() {
            return Ok(None);
        }
        scan_coordinate(root, dir).map(Some)
    })();
    disk_apply(root, before, |entries| {
        match scanned? {
            Some(c) => entries.insert(dir.to_path_buf(), c),
            None => entries.remove(dir),
        };
        Ok(())
    });
}
pub(super) fn sync_legacy(root: &str, before: &Before, id: &str) {
    let path = Path::new(root).join("history-cache").join(format!("{id}.json"));
    let scanned = match std::fs::metadata(&path) {
        Ok(meta) => scan_legacy_file(root, &path, &meta).map(Some),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(None),
        Err(e) => Err(e.into()),
    };
    disk_apply(root, before, |entries| {
        match scanned? {
            Some(c) => entries.insert(path, c),
            None => entries.remove(&path),
        };
        Ok(())
    });
}
fn scan_legacy_file(root: &str, path: &Path, m: &std::fs::Metadata) -> Result<Candidate> {
    let id = path.file_stem().unwrap().to_string_lossy().into_owned();
    let mut candidate = Candidate {
        id: id.clone(),
        paths: vec![path.to_path_buf()],
        used: m.modified().unwrap_or(SystemTime::UNIX_EPOCH),
        bytes: m.len(),
        pinned: false,
        quarantined: false,
        reclaimable: true,
        stamp: Some((m.modified().unwrap_or(SystemTime::UNIX_EPOCH), m.len())),
    };
    // The legacy price file has its own usage clock. Damage to
    // the native index cannot promote this healthy file to bad data.
    let usage = usage_path(root, &id);
    match std::fs::metadata(&usage) {
        Ok(meta) => {
            candidate.used = candidate.used.max(meta.modified()?);
            candidate.bytes += meta.len();
            candidate.paths.push(usage);
        }
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
        Err(e) => issue(root, &usage, "usage_io", &e.into()),
    }
    Ok(candidate)
}
fn scan_coordinate(root: &str, path: &Path) -> Result<Candidate> {
    let id = path.file_name().unwrap().to_string_lossy().into_owned();
    let parsed = (|| -> Result<Option<Index>> {
        let Some(raw) = index_bytes(path)? else {
            return Ok(None);
        };
        let index: Index = serde_json::from_slice(&raw).map_err(corrupt)?;
        if index.key.file_id()? != id || index.format != expected_format(&index.key) {
            return Err(corrupt("invalid cache coordinate"));
        }
        validate_buckets(&index)?;
        Ok(Some(index))
    })();
    let (used_at, quarantined, reclaimable) = match parsed {
        Ok(Some(index)) => {
            let index_path = index_at(path);
            if status(root).issues.iter().any(|i| {
                i.path == index_path.to_string_lossy() && matches!(i.kind.as_str(), "index_io")
            }) {
                clear_issue(root, &index_path);
            }
            (SystemTime::from(index.last_used_at), false, true)
        }
        Ok(None) => (SystemTime::UNIX_EPOCH, false, true),
        Err(error) => {
            issue(
                root,
                &index_at(path),
                if error.is::<Corrupt>() { "corrupt_index" } else { "index_io" },
                &error,
            );
            // The index no longer proves its usage clock. Its file
            // mtime is only a fallback within the damaged-data tier.
            let modified = std::fs::metadata(index_at(path))
                .and_then(|m| m.modified())
                .unwrap_or(SystemTime::UNIX_EPOCH);
            (modified, true, error.is::<Corrupt>())
        }
    };
    let bytes = std::fs::read_dir(path)?
        .map(|e| e.and_then(|v| v.metadata()).map(|m| m.len()))
        .collect::<std::io::Result<Vec<_>>>()?
        .into_iter()
        .sum::<u64>();
    Ok(Candidate {
        id,
        paths: vec![path.to_path_buf()],
        used: used_at,
        bytes,
        pinned: false,
        quarantined,
        reclaimable,
        stamp: stamp_of(&index_at(path)),
    })
}
// A temp name is `.{file}.tmp-{nonce}-{seq}` where nonce is `{hex_pid}-{hex_nanos}`.
// Files not matching the current boot's nonce (including old PID-only format) are
// crash leftovers; remove them so they never inflate the capacity count.
fn remove_crashed_temps(dir: &Path) {
    let Ok(read) = std::fs::read_dir(dir) else { return };
    let nonce = process_nonce();
    let own_prefix = format!("{nonce}-");
    for e in read.flatten() {
        let name = e.file_name().to_string_lossy().into_owned();
        let Some((_, tail)) = name.starts_with('.').then(|| name.rsplit_once(".tmp-")).flatten() else { continue };
        if !tail.starts_with(own_prefix.as_str()) && e.file_type().is_ok_and(|t| t.is_file()) {
            let _ = std::fs::remove_file(e.path());
        }
    }
}
fn scan_full(root: &str) -> Result<BTreeMap<PathBuf, Candidate>> {
    #[cfg(test)]
    {
        *FULL_SCANS.lock().unwrap().entry(root.into()).or_default() += 1;
    }
    let mut entries = BTreeMap::new();
    let legacy = Path::new(root).join("history-cache");
    remove_crashed_temps(&legacy);
    remove_crashed_temps(&legacy.join("usage-v1"));
    if legacy.exists() {
        for e in std::fs::read_dir(&legacy)? {
            let e = e?;
            if e.file_type()?.is_file() && e.path().extension().is_some_and(|s| s == "json") {
                let c = scan_legacy_file(root, &e.path(), &e.metadata()?)?;
                entries.insert(e.path(), c);
            }
        }
    }
    for base in [base(root), base_v2(root)] {
        if !base.try_exists()? {
            continue;
        }
        for e in std::fs::read_dir(base)? {
            let e = e?;
            if e.file_type()?.is_dir() {
                entries.insert(e.path(), scan_coordinate(root, &e.path())?);
            }
        }
    }
    Ok(entries)
}
#[cfg(test)]
fn scan(root: &str) -> Result<Vec<Candidate>> {
    scan_protected(root, &protected(root, Utc::now()))
}
// Cached view; rebuilt only when the guard shows the tree changed behind us.
fn scan_protected(root: &str, protected: &BTreeSet<String>) -> Result<Vec<Candidate>> {
    let guard = guard_now(root);
    let mut all = DISK.lock().unwrap_or_else(|e| e.into_inner());
    if all.get(root).is_none_or(|idx| idx.guard.racy || idx.guard.mtimes != guard.mtimes) {
        let entries = scan_full(root)?;
        all.insert(root.into(), DiskIndex { guard, entries });
    } else if let Some(idx) = all.get_mut(root) {
        // Same directories, but an entry's own file may have been rewritten in place.
        let changed = idx.entries.iter()
            .filter(|(path, c)| {
                let legacy = path.extension().is_some_and(|e| e == "json");
                let now = if legacy { stamp_of(path) } else { stamp_of(&index_at(path)) };
                now != c.stamp
            })
            .map(|(path, _)| path.clone())
            .collect::<Vec<_>>();
        for path in changed {
            let fresh = match std::fs::symlink_metadata(&path) {
                Err(_) => None,
                Ok(m) if m.is_dir() => Some(scan_coordinate(root, &path)?),
                Ok(m) => Some(scan_legacy_file(root, &path, &m)?),
            };
            match fresh {
                Some(c) => idx.entries.insert(path, c),
                None => idx.entries.remove(&path),
            };
        }
    }
    Ok(all[root]
        .entries
        .values()
        .cloned()
        .map(|mut c| {
            c.pinned = protected.contains(&c.id);
            c
        })
        .collect())
}

fn make_room(root: &str, incoming: u64, limit: u64) -> Result<Status> {
    make_room_at(root, incoming, limit, Utc::now())
}

fn make_room_at(root: &str, incoming: u64, limit: u64, now: DateTime<Utc>) -> Result<Status> {
    let before = before(root);
    let mut candidates = scan_protected(root, &protected(root, now))?;
    candidates.sort_by_key(|c| (!c.quarantined, c.used));
    let mut used = candidates.iter().map(|c| c.bytes).sum::<u64>();
    let fixed_bytes = candidates
        .iter()
        .filter(|c| c.pinned || !c.reclaimable)
        .map(|c| c.bytes)
        .sum::<u64>()
        .saturating_add(incoming);
    let mut evicted = vec![];
    for c in candidates.iter_mut().filter(|c| !c.pinned && c.reclaimable) {
        if used.saturating_add(incoming) <= limit {
            break;
        }
        // Reclaim damaged, unprotected coordinates first. If immovable data
        // alone exceeds the budget, do not sacrifice every healthy coordinate.
        if !c.quarantined && fixed_bytes > limit {
            break;
        }
        for path in &c.paths {
            // A path someone already removed is already evicted.
            match std::fs::symlink_metadata(path) {
                Ok(m) if m.is_dir() => {
                    for file in std::fs::read_dir(path)? {
                        std::fs::remove_file(file?.path())?;
                    }
                    std::fs::remove_dir(path)?;
                }
                Ok(_) => std::fs::remove_file(path)?,
                Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
                Err(e) => return Err(e.into()),
            }
        }
        evicted.push(c.paths[0].clone());
        used = used.saturating_sub(c.bytes);
        c.bytes = 0;
        if c.quarantined {
            for path in c.paths.iter().filter(|p| p.extension().is_none()) {
                index_outcome(root, &index_at(path), "evicted_index");
            }
        }
    }
    if !evicted.is_empty() {
        // The whole eviction is one tree change; entries leave the index with it.
        disk_apply(root, &before, |entries| {
            for path in &evicted {
                entries.remove(path);
            }
            Ok(())
        });
    }
    Ok(publish_budget_status(root, &candidates, incoming, limit))
}

fn publish_budget_status(root: &str, candidates: &[Candidate], incoming: u64, limit: u64) -> Status {
    let used_bytes = candidates.iter().map(|c| c.bytes).sum::<u64>().saturating_add(incoming);
    let protected_bytes = candidates.iter().filter(|c| c.pinned).map(|c| c.bytes).sum::<u64>();
    let status = Status {
        used_bytes,
        limit_bytes: limit,
        protected_bytes,
        protected_overflow: protected_bytes.saturating_add(incoming) > limit,
        quarantined_bytes: candidates.iter().filter(|c| c.quarantined).map(|c| c.bytes).sum(),
        unreclaimable_bytes: candidates.iter().filter(|c| !c.pinned && !c.reclaimable).map(|c| c.bytes).sum(),
        budget_overflow: used_bytes > limit,
        issues: status(root).issues,
    };
    if status.budget_overflow {
        tracing::warn!(
            used_bytes = status.used_bytes,
            limit_bytes = limit,
            protected_bytes,
            quarantined_bytes = status.quarantined_bytes,
            unreclaimable_bytes = status.unreclaimable_bytes,
            "history cache pinned or quarantined coordinates exceed disk budget; retained"
        );
    }
    STATUS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .insert(root.into(), status.clone());
    status
}
// Only actually received rows enter the new format. Saved/merged legacy rows
// must never be passed as a newly received batch or migrated implicitly.
pub(super) fn write_received(
    root: &str,
    r: &Request,
    batch: &provider::Batch,
    coverage: Option<Coverage>,
) -> Result<()> {
    write_with_limit(root, r, batch, coverage, MAX_DISK_BYTES)
}
fn write_with_limit(
    root: &str,
    r: &Request,
    batch: &provider::Batch,
    coverage: Option<Coverage>,
    limit: u64,
) -> Result<()> {
    anyhow::ensure!(
        !r.key.timeframe.ends_with('m') || r.key.timeframe == "1m",
        "native 1m source required"
    );
    let _pin = pin(root, &r.key)?;
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let dir = directory(root, &r.key)?;
    write_locked(root, r, batch, coverage, limit, dir, true)
}

#[allow(dead_code)] // M1 activates the first DirectNativeV1 TR write.
pub(super) fn write_received_v2(
    root: &str,
    r: &Request,
    batch: &provider::Batch,
    coverage: Option<Coverage>,
) -> Result<()> {
    anyhow::ensure!(r.key.timeframe.ends_with('m')
        && crate::candle_time::minute_ncnt(&r.key.timeframe).is_some(), "native minute source required");
    let id = r.key.file_id()?;
    let dir = base_v2(root).join(&id);
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let _pin = pin_ids(root, vec![id]);
    write_locked(root, r, batch, coverage, MAX_DISK_BYTES, dir, false)
}

fn write_locked(
    root: &str,
    r: &Request,
    batch: &provider::Batch,
    coverage: Option<Coverage>,
    limit: u64,
    dir: PathBuf,
    inherit_legacy: bool,
) -> Result<()> {
    let mut index = recoverable_index(root, &dir, &r.key)?.unwrap_or(Index {
        format: expected_format(&r.key),
        key: r.key.clone(),
        observation_id: None,
        parts: BTreeMap::new(),
        coverage: vec![],
        observed_at: None,
        last_used_at: Utc::now(),
        latest_ts: None,
        first_supplied_ts: None,
        pending_before: None,
        covered_from: None,
        krx_finality_version: 0,
        header: None,
    });
    if inherit_legacy && index.latest_ts.is_none() {
        let legacy_path = Path::new(root)
            .join("history-cache")
            .join(format!("{}.json", r.key.file_id()?));
        if let Some(legacy) = load_legacy_locked(&legacy_path, &r.key)? {
            index.latest_ts = legacy.bars.last().map(|c| c.ts);
            index.first_supplied_ts = legacy
                .first_supplied_ts
                .or_else(|| legacy.bars.first().map(|c| c.ts));
            index.covered_from = index.covered_from.into_iter().chain(legacy.covered_from).min();
            index.krx_finality_version = index.krx_finality_version.max(legacy.krx_finality_version);
            if r.key.timeframe == "1m" {
                index.observed_at = std::fs::metadata(&legacy_path)
                    .and_then(|m| m.modified())
                    .ok()
                    .map(DateTime::<Utc>::from);
            }
        }
    }
    if finality::applies(&r.key) {
        index.krx_finality_version = index.krx_finality_version.max(2);
    }
    let received_latest = batch.bars.last_key_value().map(|(ts, _)| *ts);
    let received_head = received_latest.filter(|ts| index.latest_ts.is_none_or(|old| *ts >= old));
    if received_head.is_some() {
        index.observed_at = batch.received_at.or(index.observed_at);
    }
    if let Some(obs) = &batch.observation {
        // The final page can finish the current head's acquisition metadata.
        // An older acquisition cannot replace another producer's newer head.
        let same_acquisition = index.header.as_ref().is_some_and(|saved| {
            saved.request_generation == obs.request_generation
        });
        if received_head.is_some() || same_acquisition {
            let mut h = obs.clone();
            h.candles.clear();
            index.header = Some(h);
        }
    }
    index.latest_ts = index.latest_ts.into_iter().chain(received_latest).max();
    index.first_supplied_ts = index
        .first_supplied_ts
        .into_iter()
        .chain(batch.bars.keys().next().copied())
        .min();
    index.observation_id = Some(window_observation::nonce()?);
    index.pending_before = batch.pending_before;
    index.last_used_at = Utc::now();
    let mut grouped = BTreeMap::<String, Vec<Candle>>::new();
    for c in batch.bars.values() {
        anyhow::ensure!(valid_bar(c), "invalid received native row");
        grouped.entry(date_bucket(&r.key, c)?).or_default().push(*c);
    }
    let grouped_buckets: BTreeSet<String> = grouped.keys().cloned().collect();
    let kr_index_period = is_kr_index_period(&r.key);
    let as_of_ts = r.as_of.timestamp();
    let mut pending = vec![];
    for (bucket, rows) in grouped {
        let old = match index.parts.get(&bucket) {
            Some(info) => match read_part(&dir, &r.key, info) {
                Ok(part) => Some(part),
                Err(e) if unavailable(&e) => {
                    issue(root, &dir.join(&info.file), "segment_replacement", &e);
                    if r.key.chronological_us_minutes() {
                        // A replacement page does not repair an older full
                        // coverage claim for the lost bucket.
                        let missing = bucket_span(&r.key, &bucket)?;
                        index.coverage = subtract_missing(std::mem::take(&mut index.coverage), &[missing]);
                    }
                    None
                }
                Err(e) => return Err(e),
            },
            None => None,
        };
        let mut bars = BTreeMap::new();
        let mut received_at = BTreeMap::new();
        let mut obs = None;
        if let Some(old) = old {
            let Part { bars: old_bars, received_at: old_received, observation: old_obs, .. } = old;
            received_at = old_received;
            obs = old_obs;
            for c in old_bars {
                let keep = !kr_index_period
                    || kr_index_period_row_retained(
                        &r.key,
                        c.ts,
                        as_of_ts,
                        received_at.get(&c.ts).copied(),
                    );
                if keep {
                    bars.insert(c.ts, c);
                }
            }
            received_at.retain(|ts, _| bars.contains_key(ts));
        }
        for row in &rows {
            // Replacing a row without its actual clock must remove older proof.
            received_at.remove(&row.ts);
            if let Some(at) = batch.row_received.get(&row.ts) { received_at.insert(row.ts, *at); }
        }
        bars.extend(rows.into_iter().map(|c| (c.ts, c)));
        if kr_index_period {
            if let Some(obs) = obs.as_mut() {
                obs.candles.retain(|c| bars.contains_key(&c.ts));
            }
        }
        if let Some(received) = &batch.observation {
            let mut wire = obs
                .as_ref()
                .map(|p| {
                    p.candles
                        .iter()
                        .cloned()
                        .map(|c| (c.ts, c))
                        .collect::<BTreeMap<_, _>>()
                })
                .unwrap_or_default();
            wire.extend(
                received
                    .candles
                    .iter()
                    .filter(|c| {
                        bars.contains_key(&c.ts)
                            && batch.bars.get(&c.ts).is_some_and(|bar| {
                                revalidation::same_anchor(
                                    bar,
                                    &Candle::new(c.ts, c.open, c.high, c.low, c.close, c.volume),
                                )
                            })
                    })
                    .cloned()
                    .map(|c| (c.ts, c)),
            );
            let mut h = received.clone();
            h.candles = wire.into_values().collect();
            obs = Some(h);
        }
        let part = Part {
            format: expected_format(&r.key),
            key: r.key.clone(),
            bars: bars.into_values().collect(),
            received_at,
            observation: obs,
        };
        let raw = serde_json::to_vec(&part)?;
        anyhow::ensure!(raw.len() <= SEGMENT_BYTES, "native segment byte limit");
        let file = format!("{bucket}-{}.json", crate::calendar_contract::hash(&raw));
        index.parts.insert(
            bucket,
            PartInfo {
                file: file.clone(),
                first: part.bars.first().unwrap().ts,
                last: part.bars.last().unwrap().ts,
                rows: part.bars.len(),
                bytes: raw.len() as u64,
            },
        );
        pending.push((dir.join(file), raw));
    }
    if kr_index_period {
        // Buckets that received no new rows this commit can still contain old
        // forming rows (for example a year bucket holding only a forming month
        // date). Replace surviving closed rows or remove the empty bucket and
        // let the unreferenced-file cleanup below delete its generation.
        let stale: Vec<String> = index
            .parts
            .keys()
            .filter(|bucket| !grouped_buckets.contains(*bucket))
            .cloned()
            .collect();
        for bucket in stale {
            let Some(info) = index.parts.get(&bucket).cloned() else { continue };
            let old = match read_part(&dir, &r.key, &info) {
                Ok(part) => part,
                Err(e) if unavailable(&e) => {
                    issue(root, &dir.join(&info.file), "segment_replacement", &e);
                    index.parts.remove(&bucket);
                    continue;
                }
                Err(e) => return Err(e),
            };
            let before = old.bars.len();
            let Part { bars: old_bars, received_at: old_received, observation: old_obs, .. } = old;
            let mut received_at = old_received;
            let mut bars = Vec::new();
            for c in old_bars {
                if kr_index_period_row_retained(
                    &r.key,
                    c.ts,
                    as_of_ts,
                    received_at.get(&c.ts).copied(),
                ) {
                    bars.push(c);
                }
            }
            if bars.len() == before {
                continue;
            }
            if bars.is_empty() {
                index.parts.remove(&bucket);
                continue;
            }
            let kept: BTreeSet<i64> = bars.iter().map(|c| c.ts).collect();
            received_at.retain(|ts, _| kept.contains(ts));
            let observation = old_obs.map(|mut obs| {
                obs.candles.retain(|c| kept.contains(&c.ts));
                obs
            });
            let part = Part {
                format: expected_format(&r.key),
                key: r.key.clone(),
                bars,
                received_at,
                observation,
            };
            let raw = serde_json::to_vec(&part)?;
            anyhow::ensure!(raw.len() <= SEGMENT_BYTES, "native segment byte limit");
            let file = format!("{bucket}-{}.json", crate::calendar_contract::hash(&raw));
            index.parts.insert(
                bucket.clone(),
                PartInfo {
                    file: file.clone(),
                    first: part.bars.first().unwrap().ts,
                    last: part.bars.last().unwrap().ts,
                    rows: part.bars.len(),
                    bytes: raw.len() as u64,
                },
            );
            pending.push((dir.join(file), raw));
        }
        index.latest_ts = index.parts.values().map(|part| part.last).max();
    }
    if let Some(mut coverage) = coverage {
        coverage.complete &= batch.failure.is_none()
            && batch.pending_before.is_none()
            && (!r.key.chronological_us_minutes() || !batch.damaged_rows)
            && batch
                .observation
                .as_ref()
                .is_none_or(|o| o.parse_errors == 0);
        if !r.key.timeframe.ends_with('m') && coverage.complete && coverage.from <= coverage.to {
            index.covered_from = index.covered_from.into_iter().chain(Some(coverage.from)).min();
        }
        index.coverage.push(coverage);
    }
    // The complete source window is retained. No 2048-row tail truncation.
    let count = index.parts.values().map(|p| p.rows).sum::<usize>();
    if count > SCREEN_ROWS {
        tracing::warn!(
            rows = count,
            screen_rows = SCREEN_ROWS,
            "history cache source spans exceed largest output window; retained while pinned"
        );
    }
    compact_coverage(&mut index.coverage);
    // A coordinate with neither rows nor completed-window proof says nothing;
    // do not create a new empty cache directory for it.
    if index.parts.is_empty() && index.coverage.is_empty() && !dir.try_exists()? {
        return Ok(());
    }
    let raw_index = serde_json::to_vec(&index)?;
    anyhow::ensure!(raw_index.len() <= INDEX_BYTES, "cache index byte limit");
    let incoming =
        pending.iter().map(|(_, v)| v.len() as u64).sum::<u64>() + raw_index.len() as u64;
    make_room(root, incoming, limit)?;
    let guard = before(root);
    // Durability scope: file contents and the coordinate directory entries are
    // fsynced; the new coordinate directory's own entry in its segments-v1/v2
    // parent is NOT fsynced. After a crash a brand-new coordinate may vanish
    // (a cache miss, refetched), never a torn or half-visible one.
    // A failure part-way leaves some files written: the capacity index must
    // still be re-synced from disk, or its byte total drifts from reality.
    let written = (|| -> Result<()> {
        std::fs::create_dir_all(&dir)?;
        // Every file is flushed, then one directory sync makes the renames durable.
        for (path, raw) in pending {
            write_durable(&path, &raw)?;
        }
        write_durable(&index_at(&dir), &raw_index)?;
        sync_dir_entry(&dir)?;
        index_outcome(root, &index_at(&dir), "recovered_index");
        let referenced = index
            .parts
            .values()
            .map(|part| part.file.as_str())
            .collect::<BTreeSet<_>>();
        for file in std::fs::read_dir(&dir)? {
            let file = file?;
            let name = file.file_name().to_string_lossy().into_owned();
            if name != "index.json" && !referenced.contains(name.as_str()) {
                std::fs::remove_file(file.path())?;
                clear_issue(root, &file.path());
            }
        }
        Ok(())
    })();
    sync_coordinate(root, &guard, &dir);
    written?;
    make_room(root, 0, limit)?;
    Ok(())
}

// Invalidation/cold fixture reset, not LRU eviction. The caller already owns
// STORE; invalid prices must not survive in a shadow segment after invalidation.
pub(super) fn discard_locked(path: &Path) -> Result<()> {
    let root = path
        .parent()
        .and_then(Path::parent)
        .context("invalid cache path")?;
    let Some(id) = path.file_stem() else {
        return Ok(());
    };
    let root_str = root.to_string_lossy();
    let guard = before(&root_str);
    let usage = usage_path(&root_str, &id.to_string_lossy());
    match std::fs::remove_file(&usage) {
        Ok(()) => {}
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
        Err(e) => return Err(e.into()),
    }
    let dir = base(&root_str).join(id);
    let discarded = discard_directory(&dir);
    sync_legacy(&root_str, &guard, &id.to_string_lossy());
    sync_coordinate(&root_str, &guard, &dir);
    discarded
}

pub(super) fn discard_v2(root: &str, key: &Key) -> Result<()> {
    anyhow::ensure!(planning::uses_direct_v2(key), "direct v2 coordinate required");
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let base = base_v2(root);
    if !base.try_exists()? { return Ok(()); }
    anyhow::ensure!(base.symlink_metadata()?.is_dir(), "invalid v2 cache directory");
    let dir = base.join(key.file_id()?);
    let guard = before(root);
    let discarded = discard_directory(&dir);
    sync_coordinate(root, &guard, &dir);
    discarded?;
    if let Some(status) = STATUS.lock().unwrap_or_else(|e| e.into_inner()).get_mut(root) {
        status.issues.retain(|issue| !Path::new(&issue.path).starts_with(&dir));
    }
    let candidates = scan_protected(root, &protected(root, Utc::now()))?;
    publish_budget_status(root, &candidates, 0, MAX_DISK_BYTES);
    Ok(())
}

fn discard_directory(dir: &Path) -> Result<()> {
    let metadata = match dir.symlink_metadata() {
        Ok(metadata) => metadata,
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(()),
        Err(error) => return Err(error.into()),
    };
    anyhow::ensure!(metadata.is_dir(), "invalid cache segment directory");
    let files = std::fs::read_dir(dir)?.collect::<std::io::Result<Vec<_>>>()?;
    for file in &files {
        anyhow::ensure!(file.file_type()?.is_file(), "unexpected cache segment directory entry");
    }
    for file in files { std::fs::remove_file(file.path())?; }
    std::fs::remove_dir(dir)?;
    Ok(())
}

#[cfg(test)]
#[path = "tests/segments.rs"]
mod tests;

// Caller holds the native coordinate owner (and a pin). LRU reads do not change
// this identity; every write_received commit does, including equal-valued rows.
pub(super) fn observation_id(root: &str, key: &Key) -> Result<Option<String>> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let dir = if planning::uses_direct_v2(key) {
        base_v2(root).join(key.file_id()?)
    } else {
        directory(root, key)?
    };
    Ok(recoverable_index(root, &dir, key)?.and_then(|i| i.observation_id))
}
