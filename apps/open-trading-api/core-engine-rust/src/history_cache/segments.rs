//! Received native rows, split by date. Legacy Saved files remain readable and
//! are never migrated by this writer. Observation clocks are separate from LRU.
use super::*;
use std::{collections::BTreeSet, path::PathBuf, time::SystemTime};

const FORMAT: u8 = 1;
const SEGMENT_BYTES: usize = 4 * 1024 * 1024;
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
}
#[derive(Clone, Debug, Default, Serialize)]
pub(crate) struct Status {
    pub used_bytes: u64,
    pub limit_bytes: u64,
    pub protected_bytes: u64,
    pub protected_overflow: bool,
}
#[derive(Default)]
struct Pins {
    active: BTreeMap<(String, String), usize>,
    owners: BTreeMap<(String, String), BTreeSet<String>>,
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
// N-minute views and jobs pin the native coordinate, not seven duplicate files.
pub(crate) fn native_key(key: &Key) -> Key {
    let mut key = key.clone();
    if key.timeframe.ends_with('m') {
        key.timeframe = "1m".into();
    }
    key
}
pub(crate) fn pin(root: &str, key: &Key) -> Result<Pin> {
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let ids = BTreeSet::from([key.file_id()?, native_key(key).file_id()?])
        .into_iter()
        .collect::<Vec<_>>();
    let mut pins = PINS.lock().unwrap_or_else(|e| e.into_inner());
    for id in &ids {
        *pins.active.entry((root.into(), id.clone())).or_default() += 1;
    }
    Ok(Pin {
        root: root.into(),
        ids,
    })
}
// Owner lifetime belongs to the mounted view/job. Callers replace its exact
// coordinates and release it on detach/stop; a watchlist is never an owner.
pub(crate) fn set_owner(root: &str, owner: &str, keys: &[Key]) -> Result<()> {
    anyhow::ensure!(
        !owner.is_empty() && owner.len() <= 128,
        "invalid cache pin owner"
    );
    let _store = STORE.lock().unwrap_or_else(|e| e.into_inner());
    let mut ids = BTreeSet::new();
    for key in keys {
        ids.insert(key.file_id()?);
        ids.insert(native_key(key).file_id()?);
    }
    let mut p = PINS.lock().unwrap_or_else(|e| e.into_inner());
    let id = (root.into(), owner.into());
    if ids.is_empty() {
        p.owners.remove(&id);
    } else {
        p.owners.insert(id, ids);
    }
    drop(p);
    // Registration also observes pre-existing files after a process restart;
    // protected overflow must not wait for another provider write to appear.
    make_room(root, 0, MAX_DISK_BYTES)?;
    Ok(())
}
fn protected(root: &str, id: &str) -> bool {
    let p = PINS.lock().unwrap_or_else(|e| e.into_inner());
    p.active.contains_key(&(root.into(), id.into()))
        || p.owners
            .iter()
            .any(|((r, _), ids)| r == root && ids.contains(id))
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
fn directory(root: &str, key: &Key) -> Result<PathBuf> {
    Ok(base(root).join(key.file_id()?))
}
fn index_at(dir: &Path) -> PathBuf {
    dir.join("index.json")
}
fn read_index(dir: &Path, key: &Key) -> Result<Option<Index>> {
    let path = index_at(dir);
    if !path.exists() {
        return Ok(None);
    }
    anyhow::ensure!(
        std::fs::metadata(&path)?.len() <= 1024 * 1024,
        "cache index byte limit"
    );
    let index: Index = serde_json::from_slice(&std::fs::read(path)?)?;
    anyhow::ensure!(
        index.format == FORMAT && index.key == *key,
        "invalid native cache index"
    );
    Ok(Some(index))
}
fn read_part(dir: &Path, key: &Key, info: &PartInfo) -> Result<Part> {
    anyhow::ensure!(
        !info.file.contains('/') && !info.file.contains('\\') && info.file.ends_with(".json"),
        "invalid native segment path"
    );
    let raw = std::fs::read(dir.join(&info.file))?;
    anyhow::ensure!(raw.len() <= SEGMENT_BYTES, "cache segment byte limit");
    let digest = info
        .file
        .strip_suffix(".json")
        .and_then(|name| name.rsplit_once('-'))
        .map(|(_, digest)| digest)
        .context("missing native segment generation")?;
    anyhow::ensure!(
        crate::calendar_contract::hash(&raw) == digest,
        "native segment generation mismatch"
    );
    let part: Part = serde_json::from_slice(&raw)?;
    anyhow::ensure!(
        part.format == FORMAT
            && part.key == *key
            && part.bars.iter().all(valid_bar)
            && part.bars.windows(2).all(|w| w[0].ts < w[1].ts),
        "invalid native segment"
    );
    Ok(part)
}
fn atomic(path: &Path, bytes: &[u8]) -> Result<()> {
    let tmp = path.with_extension("tmp");
    std::fs::write(&tmp, bytes)?;
    std::fs::rename(tmp, path)?;
    Ok(())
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
    let dir = directory(root, key)?;
    let Some(mut index) = read_index(&dir, key)? else {
        return Ok(None);
    };
    let mut bars = BTreeMap::new();
    let mut wire = BTreeMap::new();
    let mut parts = index.parts.values().collect::<Vec<_>>();
    parts.sort_by_key(|part| std::cmp::Reverse(part.last));
    let mut loaded = 0;
    for info in parts {
        if limit.is_some_and(|limit| loaded >= limit) {
            break;
        }
        let part = read_part(&dir, key, info)?;
        loaded += part.bars.len();
        bars.extend(part.bars.into_iter().map(|c| (c.ts, c)));
        if let Some(obs) = part.observation {
            wire.extend(obs.candles.into_iter().map(|c| (c.ts, c)));
        }
    }
    if let Some(limit) = limit {
        while bars.len() > limit {
            bars.pop_first();
        }
        wire.retain(|ts, _| bars.contains_key(ts));
    }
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
        atomic(&index_at(&dir), &serde_json::to_vec(&persisted)?)?;
    }
    Ok(Some(Snapshot {
        saved: Saved {
            key: key.clone(),
            bars: bars.into_values().collect(),
            pending_before: index.pending_before,
            covered_from: index.covered_from,
            first_supplied_ts: index.first_supplied_ts,
            krx_finality_version: index.krx_finality_version,
        },
        observed_at: index.observed_at,
        coverage: index.coverage,
        observation,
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

struct Candidate {
    id: String,
    paths: Vec<PathBuf>,
    used: SystemTime,
    bytes: u64,
    pinned: bool,
}
fn scan(root: &str) -> Result<Vec<Candidate>> {
    let mut entries = BTreeMap::<String, Candidate>::new();
    let legacy = Path::new(root).join("history-cache");
    if legacy.exists() {
        for e in std::fs::read_dir(&legacy)? {
            let e = e?;
            if e.file_type()?.is_file() && e.path().extension().is_some_and(|s| s == "json") {
                let path = e.path();
                let id = path.file_stem().unwrap().to_string_lossy().into_owned();
                let m = e.metadata()?;
                entries.insert(
                    id.clone(),
                    Candidate {
                        id: id.clone(),
                        paths: vec![path],
                        used: m.modified().unwrap_or(SystemTime::UNIX_EPOCH),
                        bytes: m.len(),
                        pinned: protected(root, &id),
                    },
                );
            }
        }
    }
    if base(root).exists() {
        for e in std::fs::read_dir(base(root))? {
            let e = e?;
            if !e.file_type()?.is_dir() {
                continue;
            }
            let id = e.file_name().to_string_lossy().into_owned();
            let path = e.path();
            let raw = match std::fs::read(index_at(&path)) {
                Ok(raw) => raw,
                Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
                    let bytes = std::fs::read_dir(&path)?
                        .map(|v| v.and_then(|e| e.metadata()).map(|m| m.len()))
                        .collect::<std::io::Result<Vec<_>>>()?
                        .into_iter()
                        .sum();
                    entries.insert(
                        id.clone(),
                        Candidate {
                            id: id.clone(),
                            paths: vec![path],
                            used: SystemTime::UNIX_EPOCH,
                            bytes,
                            pinned: protected(root, &id),
                        },
                    );
                    continue;
                }
                Err(e) => return Err(e.into()),
            };
            let index: Index = serde_json::from_slice(&raw)?;
            anyhow::ensure!(
                index.key.file_id()? == id && index.format == FORMAT,
                "invalid cache coordinate"
            );
            let bytes = std::fs::read_dir(&path)?
                .map(|e| e.and_then(|v| v.metadata()).map(|m| m.len()))
                .collect::<std::io::Result<Vec<_>>>()?
                .into_iter()
                .sum::<u64>();
            let entry = entries.entry(id.clone()).or_insert(Candidate {
                id: id.clone(),
                paths: vec![],
                used: SystemTime::UNIX_EPOCH,
                bytes: 0,
                pinned: protected(root, &id),
            });
            entry.used = entry.used.max(SystemTime::from(index.last_used_at));
            entry.bytes += bytes;
            entry.paths.push(path);
        }
    }
    Ok(entries.into_values().collect())
}
fn make_room(root: &str, incoming: u64, limit: u64) -> Result<Status> {
    let mut candidates = scan(root)?;
    candidates.sort_by_key(|c| c.used);
    let mut used = candidates.iter().map(|c| c.bytes).sum::<u64>();
    let protected_bytes = candidates
        .iter()
        .filter(|c| c.pinned)
        .map(|c| c.bytes)
        .sum::<u64>();
    for c in candidates.iter().filter(|c| !c.pinned) {
        if used.saturating_add(incoming) <= limit {
            break;
        }
        for path in &c.paths {
            if path.is_dir() {
                for file in std::fs::read_dir(path)? {
                    std::fs::remove_file(file?.path())?;
                }
                std::fs::remove_dir(path)?;
            } else {
                std::fs::remove_file(path)?;
            }
        }
        used = used.saturating_sub(c.bytes);
    }
    let status = Status {
        used_bytes: used.saturating_add(incoming),
        limit_bytes: limit,
        protected_bytes,
        protected_overflow: used.saturating_add(incoming) > limit,
    };
    if status.protected_overflow {
        tracing::warn!(
            used_bytes = status.used_bytes,
            limit_bytes = limit,
            protected_bytes,
            "history cache protected coordinates exceed disk budget; retained"
        );
    }
    STATUS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .insert(root.into(), status.clone());
    Ok(status)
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
    let mut index = read_index(&dir, &r.key)?.unwrap_or(Index {
        format: FORMAT,
        key: r.key.clone(),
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
    if index.latest_ts.is_none() {
        let legacy_path = Path::new(root)
            .join("history-cache")
            .join(format!("{}.json", r.key.file_id()?));
        if let Some(legacy) = load_legacy_locked(&legacy_path, &r.key)? {
            index.latest_ts = legacy.bars.last().map(|c| c.ts);
            index.first_supplied_ts = legacy
                .first_supplied_ts
                .or_else(|| legacy.bars.first().map(|c| c.ts));
            index.observed_at = std::fs::metadata(&legacy_path)
                .and_then(|m| m.modified())
                .ok()
                .map(DateTime::<Utc>::from);
        }
    }
    let received_latest = batch.bars.last_key_value().map(|(ts, _)| *ts);
    if received_latest.is_some_and(|ts| index.latest_ts.is_none_or(|old| ts >= old)) {
        index.observed_at = batch.received_at.or(index.observed_at);
        if let Some(obs) = &batch.observation {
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
    index.pending_before = batch.pending_before;
    index.last_used_at = Utc::now();
    if let Some(mut coverage) = coverage {
        coverage.complete &= batch.failure.is_none()
            && batch.pending_before.is_none()
            && batch
                .observation
                .as_ref()
                .is_none_or(|o| o.parse_errors == 0);
        index
            .coverage
            .retain(|old| old.from != coverage.from || old.to != coverage.to);
        index.coverage.push(coverage);
    }
    let mut grouped = BTreeMap::<String, Vec<Candle>>::new();
    for c in batch.bars.values() {
        anyhow::ensure!(valid_bar(c), "invalid received native row");
        grouped.entry(date_bucket(&r.key, c)?).or_default().push(*c);
    }
    let mut pending = vec![];
    for (bucket, rows) in grouped {
        let old = index
            .parts
            .get(&bucket)
            .map(|info| read_part(&dir, &r.key, info))
            .transpose()?;
        let mut bars = old
            .as_ref()
            .map(|p| {
                p.bars
                    .iter()
                    .map(|c| (c.ts, *c))
                    .collect::<BTreeMap<_, _>>()
            })
            .unwrap_or_default();
        bars.extend(rows.into_iter().map(|c| (c.ts, c)));
        let mut obs = old.and_then(|p| p.observation);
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
            format: FORMAT,
            key: r.key.clone(),
            bars: bars.into_values().collect(),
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
    // The complete source window is retained. No 2048-row tail truncation.
    let count = index.parts.values().map(|p| p.rows).sum::<usize>();
    if count > SCREEN_ROWS {
        tracing::warn!(
            rows = count,
            screen_rows = SCREEN_ROWS,
            "history cache source spans exceed largest output window; retained while pinned"
        );
    }
    let raw_index = serde_json::to_vec(&index)?;
    let incoming =
        pending.iter().map(|(_, v)| v.len() as u64).sum::<u64>() + raw_index.len() as u64;
    make_room(root, incoming, limit)?;
    std::fs::create_dir_all(&dir)?;
    for (path, raw) in pending {
        atomic(&path, &raw)?;
    }
    atomic(&index_at(&dir), &raw_index)?;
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
        }
    }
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
    let dir = base(&root.to_string_lossy()).join(id);
    if dir.exists() {
        for file in std::fs::read_dir(&dir)? {
            let file = file?;
            anyhow::ensure!(
                file.file_type()?.is_file(),
                "unexpected cache segment directory"
            );
            std::fs::remove_file(file.path())?;
        }
        std::fs::remove_dir(dir)?;
    }
    Ok(())
}

#[cfg(test)]
#[path = "tests/segments.rs"]
mod tests;
