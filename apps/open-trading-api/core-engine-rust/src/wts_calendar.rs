//! SPLIT P2 input adapter. Reads the gateway artifact only, never the candle
//! ledger/provider cache. Owns the shared calendar wire DTOs.
mod frozen;
pub(crate) mod import;
pub(crate) mod types;

use crate::{
    calendar_contract::{self, Contract},
    wts_calendar::types::{CalendarState, MarketCalendarEntry},
};
use anyhow::{bail, Context, Result};
use chrono::NaiveDate;
use serde::{Deserialize, Serialize};
use std::{
    collections::BTreeMap,
    fs,
    os::unix::fs::MetadataExt,
    path::{Path, PathBuf},
    sync::{Arc, LazyLock, Mutex},
};

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct FileState {
    dev: u64,
    ino: u64,
    len: u64,
    mtime: (i64, i64),
    ctime: (i64, i64),
}
pub(crate) fn file_state(path: &Path) -> Result<FileState> {
    let m = fs::metadata(path)?;
    Ok(FileState {
        dev: m.dev(),
        ino: m.ino(),
        len: m.len(),
        mtime: (m.mtime(), m.mtime_nsec()),
        ctime: (m.ctime(), m.ctime_nsec()),
    })
}
/// `active` is the generation served to readers. `prepared` is the next
/// generation built before the import-expiry boundary so the request path never
/// re-reads the 38MB artifact at the boundary.
struct Slot {
    active: Arc<LiveSnapshot>,
    prepared: Option<Arc<LiveSnapshot>>,
}
static CACHE: LazyLock<Mutex<BTreeMap<PathBuf, Slot>>> =
    LazyLock::new(|| Mutex::new(BTreeMap::new()));
const BOUNDARY_LEAD: std::time::Duration = std::time::Duration::from_secs(30);
const BOUNDARY_POLL: std::time::Duration = std::time::Duration::from_secs(5);

#[derive(Deserialize, Serialize)]
pub(crate) struct Day {
    pub status: String,
    pub entry: MarketCalendarEntry,
}
#[derive(Deserialize, Serialize)]
pub(crate) struct Document {
    pub schema_version: u8,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub official_generation: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub frozen_history_sha256: String,
    pub contract_sha256: String,
    pub generated_at: String,
    pub entries: Vec<Day>,
}
#[derive(Clone)]
pub(crate) struct LiveSnapshot {
    pub contract: Contract,
    entries: Arc<BTreeMap<(String, String, String), MarketCalendarEntry>>,
    path: PathBuf,
    digest: String,
    file_state: FileState,
    official: bool,
    import_files: BTreeMap<PathBuf, Option<FileState>>,
    import_expires: Option<chrono::DateTime<chrono::Utc>>,
    official_files: BTreeMap<PathBuf, Option<FileState>>,
    official_checked_at: chrono::DateTime<chrono::Utc>,
}
impl LiveSnapshot {
    fn official_current(&self) -> bool {
        self.official_current_at(chrono::Utc::now())
    }
    fn official_current_at(&self, now: chrono::DateTime<chrono::Utc>) -> bool {
        self.import_expires.is_none_or(|at| now < at)
            && self
                .import_files
                .iter()
                .all(|(p, s)| &file_state(p).ok() == s)
            && (!self.official
                || (now >= self.official_checked_at
                    && self
                        .official_files
                        .iter()
                        .all(|(p, s)| &file_state(p).ok() == s)))
    }

    #[cfg(test)]
    pub(crate) fn first_date(&self, market: &str, venue: &str) -> Result<NaiveDate> {
        self.entries
            .keys()
            .filter(|(m, v, _)| m == market && v == venue)
            .filter_map(|(_, _, d)| NaiveDate::parse_from_str(d, "%Y%m%d").ok())
            .min()
            .context("calendar_unverified")
    }
    pub fn official_readiness(&self) -> serde_json::Value {
        let example = self
            .entries
            .values()
            .find_map(|e| e.proof.official.as_ref());
        match example {
            Some(p) => {
                serde_json::json!({"status":"ready","generation_sha256":p.generation_sha256,"evidence_scope":"published_schedule"})
            }
            None => {
                let imported = self
                    .entries
                    .values()
                    .filter(|e| import::tagged(e))
                    .collect::<Vec<_>>();
                if imported.is_empty() {
                    serde_json::json!({"status":"legacy"})
                } else {
                    serde_json::json!({"status":"ready", "evidence_scope":import::KIND,
                        "unverified_rows":imported.iter().filter(|e|e.state==CalendarState::Unverified).count(),
                        "stale":imported.iter().any(|e|e.proof.import.as_ref().is_some_and(|p|
                            chrono::DateTime::parse_from_rfc3339(&p.checked_at).is_ok_and(|at|!import::past_verified(&e.market, &e.date, at.with_timezone(&chrono::Utc), chrono::Utc::now()) && chrono::Utc::now().signed_duration_since(at)>chrono::Duration::hours(48))))})
                }
            }
        }
    }
    pub fn generation(&self) -> String {
        calendar_contract::hash(format!("{}:{}", self.digest, self.contract.sha256).as_bytes())
    }
    pub fn entry(&self, market: &str, venue: &str, date: &str) -> Result<MarketCalendarEntry> {
        self.entries
            .get(&(market.into(), venue.into(), date.into()))
            .cloned()
            .context("calendar_unverified")
    }
    pub fn is_current(&self) -> Result<bool> {
        Ok(file_state(&self.path)? == self.file_state
            && Contract::load()?.sha256 == self.contract.sha256
            && self.official_current())
    }
}
// Supply the existing slot engine without reopening the candle calendar or
// changing its confirmed-date/boundary admission rules.
impl crate::candle_expectations::Calendar for Arc<LiveSnapshot> {
    fn entry(&self, market: &str, venue: &str, date: NaiveDate) -> Result<MarketCalendarEntry> {
        self.as_ref()
            .entry(market, venue, &date.format("%Y%m%d").to_string())
    }
}
pub(crate) fn unverified_us_session(entry: &MarketCalendarEntry, session: &str) -> bool {
    if entry.market != "us"
        || (entry.source != "wts:official-calendar"
            && !entry.proof.import.as_ref().is_some_and(|p| p.admitted))
        || !entry.state.is_open()
    {
        return false;
    }
    let Some(b) = &entry.boundary_overrides else {
        return false;
    };
    let codes: &[&str] = match session {
        "daytime" => &["daytime_previous", "daytime_current"],
        "premarket" => &["premarket"],
        "regular" => &["regular"],
        "after" => &["after"],
        _ => return false,
    };
    codes.iter().any(|code| {
        !b.windows.iter().any(|w| w.window_code == *code)
            && !b.suppressed_windows.iter().any(|c| c == code)
    })
}
pub(crate) fn validate_boundary(contract: &Contract, entry: &MarketCalendarEntry) -> Result<()> {
    if let Some(b) = &entry.boundary_overrides {
        if !entry.state.is_open()
            || entry.proof.source_refs.len() != entry.proof.source_row_hashes.len()
        {
            bail!("invalid boundary evidence");
        }
        let sources = entry
            .proof
            .source_refs
            .iter()
            .cloned()
            .zip(entry.proof.source_row_hashes.iter().cloned())
            .collect::<Vec<_>>();
        contract.validate(&entry.market, &entry.venue, &entry.date, b, &sources)?;
    }
    Ok(())
}
// D3 / SPLIT §7: the gateway combines an exact KIS date with the reviewed
// ordinary WTS schedule. This is not permission to use legacy date-only proof,
// rule-projected weekdays, or unknown special-day boundaries for history.
pub(crate) fn ordinary_kr_schedule(entry: &MarketCalendarEntry) -> bool {
    (crate::wts_official_native::ordinary(entry))
        || entry.market == "kr"
            && matches!(entry.venue.as_str(), "krx" | "nxt")
            && entry.state == CalendarState::ConfirmedOpen
            && entry.basis == "confirmed"
            && entry.source == "wts:official-calendar+kis:CTCA0903R/opnd_yn"
            && entry.proof.kind == "wts-kis-ordinary-v1"
            && entry.boundary_overrides.is_none()
}

// The gateway has replaced external ledger evidence with the fixed file and
// row hashes. Only reviewed ordinary schedules can establish minute boundaries;
// date-only imports outside the official table remain daily-only.
pub(crate) fn historical_entry(entry: &MarketCalendarEntry) -> bool {
    let p = &entry.proof;
    let hash = |s: &String| s.len() == 64 && s.bytes().all(|c| c.is_ascii_hexdigit());
    p.kind == "wts-historical-snapshot-v1"
        && entry.date.as_str() <= "20251231"
        && entry.state.is_confirmed()
        && entry.basis == "confirmed"
        && matches!(
            (entry.market.as_str(), entry.venue.as_str()),
            ("kr", "krx" | "nxt") | ("us", "regular")
        )
        && matches!(
            entry.source.as_str(),
            "wts:historical-calendar" | "wts:historical-calendar+official-schedule"
        )
        && p.source_refs
            == [
                "wts:wts-calendar-history-20261013.json",
                "wts:historical-row",
            ]
        && p.source_row_hashes.len() == 2
        && p.source_row_hashes.iter().all(hash)
}
pub(crate) fn historical_ordinary_schedule(entry: &MarketCalendarEntry) -> bool {
    historical_entry(entry)
        && entry.state == CalendarState::ConfirmedOpen
        && entry.source == "wts:historical-calendar+official-schedule"
        && entry.boundary_overrides.is_none()
}

pub(crate) fn validate_live_entry(contract: &Contract, entry: &MarketCalendarEntry) -> Result<()> {
    if entry.proof.kind == "wts-historical-snapshot-v1" && !historical_entry(entry) {
        bail!("wts_history_proof");
    }
    if (import::tagged(entry) && !entry.proof.import.as_ref().is_some_and(|p| p.admitted))
        || entry.state == CalendarState::Unverified
        || entry.proof.proof_id.is_empty()
    {
        bail!("calendar_unverified");
    }
    if !entry.basis.is_empty() && entry.basis != entry.state.basis()
        || !entry.state.is_confirmed() && entry.basis != "rule_projected"
    {
        bail!("calendar_basis_mismatch");
    }
    validate_boundary(contract, entry)
}
pub(crate) fn load(root: &str) -> Result<Arc<LiveSnapshot>> {
    load_at(root, chrono::Utc::now())
}

fn parse_local_clock_secs(raw: &str) -> Option<i64> {
    let trimmed = raw.trim();
    if let Ok(secs) = calendar_contract::clock_seconds(trimmed) {
        return (0..=86_400).contains(&secs).then_some(secs);
    }
    let digits = trimmed.replace(':', "");
    if digits.len() == 4 || digits.len() == 6 {
        let h: i64 = digits[0..2].parse().ok()?;
        let m: i64 = digits[2..4].parse().ok()?;
        let s: i64 = if digits.len() == 6 {
            digits[4..6].parse().ok()?
        } else {
            0
        };
        if (0..=24).contains(&h) && (0..60).contains(&m) && (0..60).contains(&s) {
            let total = h * 3600 + m * 60 + s;
            return (0..=86_400).contains(&total).then_some(total);
        }
    }
    None
}

/// D546: 지수 분봉 정규장 경계에 공식 달력의 확정 조기 폐장/특수 세션 시각만 반영한다.
/// 달력이 없거나 미확정·불확실하면 `None`을 반환해 호출부가 기본값(US 09:30..16:00 ET,
/// KR 09:00..15:30 KST)을 유지하게 하며, 달력 부재로 데이터를 차단하지 않는다.
#[derive(Default)]
pub(crate) struct IndexRegularWindowLookup {
    snapshot: Option<Arc<LiveSnapshot>>,
    cache: BTreeMap<(&'static str, String), Option<(i64, i64)>>,
}

impl IndexRegularWindowLookup {
    /// Load the calendar snapshot at most once per request/batch so per-bar filtering
    /// never repeats `Contract::load()`, file stats, global locks, or `validate_live_entry`.
    pub(crate) fn load(root: Option<&str>) -> Self {
        let snapshot = root.and_then(|r| load(r).ok());
        Self {
            snapshot,
            cache: BTreeMap::new(),
        }
    }

    pub(crate) fn window(&mut self, market: &'static str, yyyymmdd: &str) -> Option<(i64, i64)> {
        let snapshot = self.snapshot.as_ref()?;
        let key = (market, yyyymmdd.to_owned());
        if let Some(&cached) = self.cache.get(&key) {
            return cached;
        }
        let computed = confirmed_index_regular_window_in_snapshot(snapshot, market, yyyymmdd);
        self.cache.insert(key, computed);
        computed
    }
}

fn confirmed_index_regular_window_in_snapshot(
    snapshot: &LiveSnapshot,
    market: &str,
    yyyymmdd: &str,
) -> Option<(i64, i64)> {
    let (venue, default_open, default_close) = match market {
        "us" => ("regular", 9 * 3600 + 30 * 60, 16 * 3600),
        "kr" => ("krx", 9 * 3600, 15 * 3600 + 30 * 60),
        _ => return None,
    };
    let entry = snapshot.entry(market, venue, yyyymmdd).ok()?;
    validate_live_entry(&snapshot.contract, &entry).ok()?;
    if entry.state != CalendarState::ConfirmedOpen {
        return None;
    }
    let obs_close = entry
        .holiday_observation
        .as_ref()
        .filter(|obs| obs.kind == "early_close")
        .and_then(|obs| obs.regular_close_local.as_deref())
        .and_then(parse_local_clock_secs);
    let (ov_open, ov_close) = entry
        .boundary_overrides
        .as_ref()
        .map(|overrides| {
            let reg = overrides
                .windows
                .iter()
                .find(|w| w.window_code == "regular");
            let open = reg.and_then(|w| parse_local_clock_secs(&w.start));
            let close = if market == "kr" {
                overrides
                    .windows
                    .iter()
                    .find(|w| w.window_code == "closing_auction")
                    .and_then(|w| {
                        let s = parse_local_clock_secs(&w.start)?;
                        let e = parse_local_clock_secs(&w.end)?;
                        Some(if e - s == 1 { s } else { e })
                    })
                    .or_else(|| reg.and_then(|w| parse_local_clock_secs(&w.end)))
            } else {
                reg.and_then(|w| parse_local_clock_secs(&w.end))
            };
            (open, close)
        })
        .unwrap_or((None, None));
    if obs_close.is_none() && ov_open.is_none() && ov_close.is_none() {
        return None;
    }
    let open = ov_open.unwrap_or(default_open);
    let close = obs_close.or(ov_close).unwrap_or(default_close);
    (0 <= open && open < close && close <= 86_400).then_some((open, close))
}
fn load_at(root: &str, now: chrono::DateTime<chrono::Utc>) -> Result<Arc<LiveSnapshot>> {
    let path = PathBuf::from(root).join("shared/wts-calendar.json");
    let state = file_state(&path)?;
    if state.len > calendar_contract::MAX_MARKET_BYTES {
        bail!("wts_calendar_byte_cap");
    }
    let contract = Contract::load()?;
    let old = {
        let mut cache = CACHE
            .lock()
            .map_err(|_| anyhow::anyhow!("wts calendar cache poisoned"))?;
        match cache.get_mut(&path) {
            Some(slot) => {
                if slot.active.official_current_at(now)
                    && state == slot.active.file_state
                    && contract.sha256 == slot.active.contract.sha256
                {
                    return Ok(Arc::clone(&slot.active));
                }
                // A prepared generation is promoted only while still exactly current;
                // otherwise it is discarded so a stale generation never survives.
                if let Some(next) = slot.prepared.take() {
                    if next.official_current_at(now)
                        && state == next.file_state
                        && contract.sha256 == next.contract.sha256
                    {
                        slot.active = Arc::clone(&next);
                        return Ok(next);
                    }
                }
                Some(Arc::clone(&slot.active))
            }
            None => None,
        }
    };
    // Build outside the lock so readers of a valid generation never wait on file I/O.
    let snapshot = build_snapshot_at(root, now, old.as_ref())?;
    CACHE
        .lock()
        .map_err(|_| anyhow::anyhow!("wts calendar cache poisoned"))?
        .insert(
            path,
            Slot {
                active: Arc::clone(&snapshot),
                prepared: None,
            },
        );
    Ok(snapshot)
}
/// Builds a snapshot from disk as of `now`. Does not touch the cache.
fn build_snapshot_at(
    root: &str,
    now: chrono::DateTime<chrono::Utc>,
    old: Option<&Arc<LiveSnapshot>>,
) -> Result<Arc<LiveSnapshot>> {
    let path = PathBuf::from(root).join("shared/wts-calendar.json");
    #[cfg(test)]
    tests::build_hook(&path);
    let state = file_state(&path)?;
    if state.len > calendar_contract::MAX_MARKET_BYTES {
        bail!("wts_calendar_byte_cap");
    }
    let contract = Contract::load()?;
    let raw = fs::read(&path)?;
    if file_state(&path)? != state || raw.len() as u64 != state.len {
        bail!("calendar changed during load");
    }
    let digest = calendar_contract::hash(&raw);
    if let Some(old) = old {
        if old.official_current_at(now)
            && digest == old.digest
            && contract.sha256 == old.contract.sha256
        {
            return Ok(Arc::new(LiveSnapshot {
                file_state: state,
                ..(**old).clone()
            }));
        }
    }
    let doc: Document = serde_json::from_slice(&raw)?;
    if !matches!(doc.schema_version, 1 | 2)
        || doc.contract_sha256 != contract.sha256
        || doc.entries.len() > calendar_contract::MAX_MARKET_ENTRIES
    {
        bail!("wts_calendar_schema_contract");
    }
    let frozen = if doc.frozen_history_sha256.is_empty() {
        None
    } else {
        if doc.frozen_history_sha256 != frozen::SHA256 {
            bail!("wts_frozen_sha256");
        }
        Some(frozen::load(&contract)?)
    };
    if doc.schema_version == 2
        && doc.official_generation.is_empty()
        && (!doc.entries.iter().any(|r| import::tagged(&r.entry))
            || doc.entries.iter().any(|r| {
                !import::tagged(&r.entry)
                    && crate::wts_official_native::tagged(&r.entry)
                    && frozen
                        .as_ref()
                        .is_none_or(|history| !matches!(history.validate(r), Ok(true)))
            }))
    {
        bail!("official generation required");
    }
    let official = if doc.schema_version == 2 && !doc.official_generation.is_empty() {
        let c = crate::wts_official_native::OfficialCalendar::load_generation(
            Path::new(root),
            Some(&doc.official_generation),
        )?;
        if c.doc["generation_sha256"] != doc.official_generation {
            bail!("official generation mismatch")
        };
        Some(c)
    } else {
        None
    };
    let mut entries = BTreeMap::new();
    let mut importer = import::Reader::default();
    if let Some(history) = &frozen {
        importer
            .files
            .insert(history.path.clone(), Some(history.state.clone()));
    }
    for mut row in doc.entries {
        let frozen_row = match &frozen {
            Some(history) => history.validate(&row)?,
            None => false,
        };
        if frozen_row {
            if let Some(p) = row.entry.proof.official.as_mut() {
                p.verified = true;
            }
        }
        if !frozen_row
            && frozen.is_some()
            && row.entry.date.as_str() <= "20251231"
            && !import::tagged(&row.entry)
        {
            bail!("wts_frozen_row_missing");
        }
        if import::tagged(&row.entry) {
            if !matches!(
                row.status.as_str(),
                "open" | "closed" | "special_open" | "early_close" | "unknown"
            ) {
                bail!("wts_calendar_status")
            }
            importer.replay(root, &contract, &mut row, &doc.generated_at, now);
        }
        let mut e = row.entry;
        if frozen_row {
            // Exact row replay against the fixed migration replaces live official replay.
        } else if !import::tagged(&e) && crate::wts_official_native::tagged(&e) {
            let c = official.as_ref().context("official schema/proof")?;
            if e.proof
                .official
                .as_ref()
                .context("official proof")?
                .generation_sha256
                != doc.official_generation
            {
                bail!("mixed official generation")
            };
            let published = chrono::DateTime::parse_from_rfc3339(&doc.generated_at)?
                .with_timezone(&chrono::Utc);
            let expected = c.wts_entry(&e.venue, &e.date, published)?;
            if !c.has_local_failures()
                && serde_json::to_value(&expected)? != serde_json::to_value(&e)?
            {
                bail!("official WTS projection mismatch {}/{}", e.venue, e.date)
            };
            e = c.wts_entry(&e.venue, &e.date, now)?;
        } else if doc.schema_version == 2
            && e.market == "kr"
            && !historical_entry(&e)
            && !import::tagged(&e)
        {
            bail!("official KR evidence required")
        };
        // The artifact is self-contained. Old provider/raw references require
        // ledger replay and cannot be silently admitted by this reader.
        if !e.proof.provider_record_refs.is_empty()
            || !e.proof.raw_response_refs.is_empty()
            || e.holiday_observation.is_some()
        {
            bail!("wts_calendar_external_evidence");
        }
        if e.proof.kind == "wts-historical-snapshot-v1"
            && !historical_entry(&e)
            && !import::tagged(&e)
        {
            bail!("wts_history_proof");
        }
        let date = NaiveDate::parse_from_str(&e.date, "%Y%m%d")?;
        if date.format("%Y%m%d").to_string() != e.date
            || !matches!(
                (e.market.as_str(), e.venue.as_str()),
                ("kr", "krx" | "nxt") | ("us", "regular")
            )
        {
            bail!("wts_calendar_coordinate");
        }
        let status = if !frozen_row && crate::wts_official_native::tagged(&e) {
            if e.state == CalendarState::Unverified {
                "unknown"
            } else if !e.state.is_open() {
                "closed"
            } else if e.boundary_overrides.is_some() {
                "special_open"
            } else {
                "open"
            }
        } else {
            row.status.as_str()
        };
        let valid = match status {
            "open" => e.state.is_open(),
            "closed" => matches!(
                e.state,
                CalendarState::ConfirmedClosed | CalendarState::RuleProjectedClosed
            ),
            "early_close" | "special_open" => e.state.is_open() && e.boundary_overrides.is_some(),
            "unknown" => e.state == CalendarState::Unverified && e.boundary_overrides.is_none(),
            _ => false,
        };
        if !valid {
            bail!("wts_calendar_status_basis_proof");
        }
        if entries
            .insert((e.market.clone(), e.venue.clone(), e.date.clone()), e)
            .is_some()
        {
            bail!("wts_calendar_duplicate");
        }
    }
    let digest = if let Some(c) = official.as_ref().filter(|c| c.has_local_failures()) {
        calendar_contract::hash(format!("{}:{}", digest, c.integrity_hash()).as_bytes())
    } else {
        digest
    };
    let digest = if !importer.files.is_empty() {
        calendar_contract::hash(&serde_json::to_vec(&(
            digest,
            entries.values().collect::<Vec<_>>(),
        ))?)
    } else {
        digest
    };
    let snapshot = Arc::new(LiveSnapshot {
        contract,
        entries: Arc::new(entries),
        path: path.clone(),
        digest,
        file_state: state,
        official: doc.schema_version == 2,
        import_files: importer.files,
        import_expires: importer.expires,
        official_files: official
            .as_ref()
            .map(|c| c.files.clone())
            .unwrap_or_default(),
        official_checked_at: now,
    });
    if file_state(&snapshot.path)? != snapshot.file_state || !snapshot.official_current_at(now) {
        bail!("calendar changed during load");
    }
    Ok(snapshot)
}

/// One step of the boundary prewarmer (blocking; run it inside `spawn_blocking`).
/// Builds the next generation `BOUNDARY_LEAD` before the active import expiry and
/// returns how long to wait before the next step.
pub(crate) fn prepare_boundary_step(
    root: &str,
    now: chrono::DateTime<chrono::Utc>,
) -> std::time::Duration {
    let path = PathBuf::from(root).join("shared/wts-calendar.json");
    let (active, has_prepared) = match CACHE.lock() {
        Ok(cache) => match cache.get(&path) {
            Some(slot) => (Arc::clone(&slot.active), slot.prepared.is_some()),
            None => return BOUNDARY_POLL,
        },
        Err(_) => return BOUNDARY_POLL,
    };
    let Some(expiry) = active.import_expires else {
        return BOUNDARY_POLL;
    };
    let until = |at: chrono::DateTime<chrono::Utc>| (at - now).to_std().unwrap_or_default();
    if has_prepared {
        if now >= expiry {
            // Request path promotes or discards; promote early here when still exact.
            if let (Ok(state), Ok(contract)) = (file_state(&path), Contract::load()) {
                if let Ok(mut cache) = CACHE.lock() {
                    if let Some(slot) = cache.get_mut(&path) {
                        if Arc::ptr_eq(&slot.active, &active) {
                            if let Some(next) = slot.prepared.take() {
                                if next.official_current_at(now)
                                    && state == next.file_state
                                    && contract.sha256 == next.contract.sha256
                                {
                                    slot.active = next;
                                }
                            }
                        }
                    }
                }
            }
            return BOUNDARY_POLL;
        }
        return until(expiry).min(BOUNDARY_POLL);
    }
    if now >= expiry {
        // Missed boundary: the request path reloads at the current time.
        return BOUNDARY_POLL;
    }
    let lead = expiry - chrono::Duration::from_std(BOUNDARY_LEAD).unwrap();
    if now < lead {
        return until(lead).min(BOUNDARY_POLL);
    }
    match build_snapshot_at(root, expiry, Some(&active)) {
        Ok(next) => {
            if let Ok(mut cache) = CACHE.lock() {
                if let Some(slot) = cache.get_mut(&path) {
                    if Arc::ptr_eq(&slot.active, &active) {
                        slot.prepared = Some(next);
                    }
                }
            }
        }
        Err(error) => tracing::warn!("WTS calendar boundary generation failed: {error:#}"),
    }
    BOUNDARY_POLL
}

/// Warms the calendar once at boot and keeps the next generation prepared ahead of
/// every import-expiry boundary, so no request ever rebuilds at the boundary.
pub(crate) fn spawn_boundary_prewarmer(data_root: String) {
    tokio::spawn(async move {
        if PathBuf::from(&data_root)
            .join("shared/wts-calendar.json")
            .exists()
        {
            let root = data_root.clone();
            match tokio::task::spawn_blocking(move || load(&root).map(|_| ())).await {
                Ok(Ok(())) => {}
                Ok(Err(error)) => tracing::warn!("WTS calendar warm load failed: {error:#}"),
                Err(error) => tracing::warn!("WTS calendar warm load panicked: {error}"),
            }
        }
        loop {
            let root = data_root.clone();
            let wait = tokio::task::spawn_blocking(move || {
                prepare_boundary_step(&root, chrono::Utc::now())
            })
            .await
            .unwrap_or(BOUNDARY_POLL);
            tokio::time::sleep(wait.max(std::time::Duration::from_millis(250))).await;
        }
    });
}

#[cfg(test)]
pub(crate) fn write_fixture(root: &std::path::Path, entries: Vec<MarketCalendarEntry>) {
    let entries = entries
        .into_iter()
        .map(|mut entry| {
            if entry.basis.is_empty() {
                entry.basis = entry.state.basis().into();
            }
            let status = if entry.state == CalendarState::Unverified {
                "unknown"
            } else if !entry.state.is_open() {
                "closed"
            } else if entry.boundary_overrides.is_some() {
                "special_open"
            } else {
                "open"
            };
            Day {
                status: status.into(),
                entry,
            }
        })
        .collect();
    let doc = Document {
        schema_version: 1,
        official_generation: String::new(),
        frozen_history_sha256: String::new(),
        contract_sha256: Contract::load().unwrap().sha256,
        generated_at: "fixture".into(),
        entries,
    };
    fs::create_dir_all(root.join("shared")).unwrap();
    fs::write(
        root.join("shared/wts-calendar.json"),
        serde_json::to_vec(&doc).unwrap(),
    )
    .unwrap();
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::mpsc;
    type Hook = (PathBuf, mpsc::Sender<()>, mpsc::Receiver<()>);
    static BUILD_HOOK: Mutex<Option<Hook>> = Mutex::new(None);
    /// Test seam: pauses the first build of the hooked path until released.
    pub(super) fn build_hook(path: &Path) {
        let hook = {
            let mut g = BUILD_HOOK.lock().unwrap();
            if g.as_ref().is_some_and(|h| h.0 == path) {
                g.take()
            } else {
                None
            }
        };
        if let Some((_, entered, release)) = hook {
            entered.send(()).unwrap();
            release.recv().unwrap();
        }
    }
    fn boundary_fixture(
        name: &str,
    ) -> (
        crate::test_temp::TestTempDir,
        String,
        chrono::DateTime<chrono::Utc>,
    ) {
        let t = crate::test_temp::TestTempDir::new(name);
        fs::create_dir_all(t.path().join("shared")).unwrap();
        let raw =
            fs::read(calendar_contract::contract_dir().join("fixtures/wts-calendar/parity.json"))
                .unwrap();
        fs::write(t.path().join("shared/wts-calendar.json"), raw).unwrap();
        let root = t.path().to_str().unwrap().to_string();
        let expiry = chrono::Utc::now() + chrono::Duration::hours(1);
        let active = load(&root).unwrap();
        let path = t.path().join("shared/wts-calendar.json");
        let mut aged = (*active).clone();
        aged.import_expires = Some(expiry);
        CACHE.lock().unwrap().get_mut(&path).unwrap().active = Arc::new(aged);
        (t, root, expiry)
    }
    fn slot(root: &str) -> (Arc<LiveSnapshot>, Option<Arc<LiveSnapshot>>) {
        let c = CACHE.lock().unwrap();
        let s = &c[&PathBuf::from(root).join("shared/wts-calendar.json")];
        (Arc::clone(&s.active), s.prepared.clone())
    }
    fn set_prepared_expiry(root: &str, at: chrono::DateTime<chrono::Utc>) -> Arc<LiveSnapshot> {
        let mut c = CACHE.lock().unwrap();
        let s = c
            .get_mut(&PathBuf::from(root).join("shared/wts-calendar.json"))
            .unwrap();
        let mut p = (**s.prepared.as_ref().unwrap()).clone();
        p.import_expires = Some(at);
        let p = Arc::new(p);
        s.prepared = Some(Arc::clone(&p));
        p
    }
    fn s30(n: i64) -> chrono::Duration {
        chrono::Duration::seconds(n)
    }
    #[test]
    fn boundary_prepared_generation_promotes_without_reload_and_never_early() {
        let (_t, root, expiry) = boundary_fixture("rt3-116-promote");
        let (active, _) = slot(&root);
        // Far from the boundary: nothing is built.
        assert!(prepare_boundary_step(&root, expiry - s30(120)) <= BOUNDARY_POLL);
        assert!(slot(&root).1.is_none());
        // Inside the lead window: the next generation is prepared.
        prepare_boundary_step(&root, expiry - s30(20));
        let prepared = set_prepared_expiry(&root, expiry + s30(3600));
        // Before the boundary the active generation is still served.
        assert!(Arc::ptr_eq(
            &load_at(&root, expiry - s30(1)).unwrap(),
            &active
        ));
        // At the boundary the prepared generation is promoted with no file re-read.
        let at = load_at(&root, expiry).unwrap();
        assert!(Arc::ptr_eq(&at, &prepared));
        assert!(slot(&root).1.is_none());
        // Past the new generation's own expiry it is never served again.
        let later = load_at(&root, expiry + s30(3600)).unwrap();
        assert!(!Arc::ptr_eq(&later, &prepared));
    }
    #[test]
    fn boundary_prepared_generation_is_discarded_when_file_changes_and_fails_closed() {
        let (t, root, expiry) = boundary_fixture("rt3-116-discard");
        prepare_boundary_step(&root, expiry - s30(20));
        assert!(slot(&root).1.is_some());
        fs::write(t.path().join("shared/wts-calendar.json"), b"{invalid").unwrap();
        assert!(load_at(&root, expiry).is_err());
        assert!(slot(&root).1.is_none());
    }
    #[test]
    fn boundary_build_does_not_block_readers_of_the_active_generation() {
        let (t, root, expiry) = boundary_fixture("rt3-116-nolock");
        let (active, _) = slot(&root);
        let (entered_tx, entered_rx) = mpsc::channel();
        let (release_tx, release_rx) = mpsc::channel();
        *BUILD_HOOK.lock().unwrap() = Some((
            t.path().join("shared/wts-calendar.json"),
            entered_tx,
            release_rx,
        ));
        let r = root.clone();
        let builder = std::thread::spawn(move || prepare_boundary_step(&r, expiry - s30(20)));
        entered_rx
            .recv_timeout(std::time::Duration::from_secs(10))
            .unwrap();
        let (tx, rx) = mpsc::channel();
        let r = root.clone();
        std::thread::spawn(move || tx.send(load_at(&r, expiry - s30(20)).unwrap()).unwrap());
        let got = rx.recv_timeout(std::time::Duration::from_secs(5));
        release_tx.send(()).unwrap();
        builder.join().unwrap();
        assert!(Arc::ptr_eq(&got.expect("reader blocked by build"), &active));
    }
    #[test]
    fn p2b_f1_cache_reuses_and_refreshes_generation() {
        let test_temp = crate::test_temp::TestTempDir::new("p2b-f1-cache");
        let root = test_temp.path().to_path_buf();
        fs::create_dir_all(root.join("shared")).unwrap();
        let path = root.join("shared/wts-calendar.json");
        let raw =
            fs::read(calendar_contract::contract_dir().join("fixtures/wts-calendar/parity.json"))
                .unwrap();
        fs::write(&path, &raw).unwrap();
        let first = load(root.to_str().unwrap()).unwrap();
        assert!(Arc::ptr_eq(&first, &load(root.to_str().unwrap()).unwrap()));
        // Atomic identical publication reuses parsed entries, only metadata changes.
        let tmp = path.with_extension("tmp");
        fs::write(&tmp, &raw).unwrap();
        fs::rename(&tmp, &path).unwrap();
        assert!(!first.is_current().unwrap());
        let identical = load(root.to_str().unwrap()).unwrap();
        assert!(Arc::ptr_eq(&first.entries, &identical.entries));
        let mut doc: Document = serde_json::from_slice(&raw).unwrap();
        let row = doc
            .entries
            .iter_mut()
            .find(|r| r.entry.market == "us" && r.entry.date == "20261127")
            .unwrap();
        row.status = "unknown".into();
        row.entry.state = CalendarState::Unverified;
        row.entry.basis = "unverified".into();
        row.entry.boundary_overrides = None;
        fs::write(&tmp, serde_json::to_vec(&doc).unwrap()).unwrap();
        fs::rename(&tmp, &path).unwrap();
        assert!(!identical.is_current().unwrap());
        let fresh = load(root.to_str().unwrap()).unwrap();
        assert_eq!(
            fresh.entry("us", "regular", "20261127").unwrap().state,
            CalendarState::Unverified
        );
        assert!(first
            .entry("us", "regular", "20261127")
            .unwrap()
            .state
            .is_open());
        assert_ne!(fresh.digest, first.digest);
        fs::write(&path, b"{invalid").unwrap();
        assert!(load(root.to_str().unwrap()).is_err());
    }

    #[test]
    fn p3g_live_and_intraday_consumers_preserve_legacy_decisions() {
        let test_temp = crate::test_temp::TestTempDir::new("p3g-parity");
        let root = test_temp.path().to_path_buf();
        fs::create_dir_all(root.join("shared")).unwrap();
        let raw =
            fs::read(calendar_contract::contract_dir().join("fixtures/wts-calendar/parity.json"))
                .unwrap();
        let doc: Document = serde_json::from_slice(&raw).unwrap();
        fs::write(root.join("shared/wts-calendar.json"), &raw).unwrap();
        let root_str = root.to_str().unwrap();
        // Fixed legacy decisions; no removed calendar reader is needed.
        for (market, venue, date, admitted) in [
            ("kr", "krx", "20261005", true),     // holiday
            ("us", "regular", "20261127", true), // early close
            ("kr", "nxt", "20260102", true),     // special open, omitted pre window
            ("kr", "krx", "20261009", false),    // source conflict
            ("kr", "krx", "20260102", true),     // officially confirmed special windows
            ("kr", "krx", "20261119", false),    // unconfirmed special windows
            ("kr", "krx", "20270104", false),    // unsupported year
        ] {
            let new = crate::calendar_rules::market_live_entry(root_str, market, venue, date);
            assert_eq!(admitted, new.is_ok(), "{market}/{venue}/{date}");
            if admitted {
                let expected = doc
                    .entries
                    .iter()
                    .find(|row| {
                        row.entry.market == market
                            && row.entry.venue == venue
                            && row.entry.date == date
                    })
                    .unwrap();
                assert_eq!(expected.entry, new.unwrap());
            }
        }
        // 2026-11-27 New York: pre 04:00–09:30, regular 09:30–13:00,
        // after 13:00–17:00. Slot coverage starts at the session boundary.
        let windows = serde_json::json!({
            "premarket": {
                "from": 1795770000,
                "to": 1795789800,
                "calendar": "fb0365eae29f16220fdd021fbe72879678a898fe7de16a677aeba751ea17b833",
                "slot": "64d3e1f27a4754bc3b5a0b3ec217e65a5364b4b10b7f794ebfcf1e17b9a5847c"
            },
            "regular": {
                "from": 1795789800,
                "to": 1795802400,
                "calendar": "fb0365eae29f16220fdd021fbe72879678a898fe7de16a677aeba751ea17b833",
                "slot": "64d3e1f27a4754bc3b5a0b3ec217e65a5364b4b10b7f794ebfcf1e17b9a5847c"
            },
            "after": {
                "from": 1795802400,
                "to": 1795816800,
                "calendar": "fb0365eae29f16220fdd021fbe72879678a898fe7de16a677aeba751ea17b833",
                "slot": "64d3e1f27a4754bc3b5a0b3ec217e65a5364b4b10b7f794ebfcf1e17b9a5847c"
            }
        });
        let acquired =
            crate::intraday_adapter::begin_us(root_str, "20261127", Some(1), Some(1), 0).finish();
        assert_eq!(acquired["windows"], windows);
        assert!(acquired["windows"].get("daytime").is_none());
        let unknown =
            crate::intraday_adapter::begin_us(root_str, "20280104", Some(1), Some(1), 0).finish();
        assert_eq!(unknown["windows"], serde_json::json!({}));
        assert!(
            crate::calendar_rules::market_live_entry(root_str, "us", "regular", "20261127").is_ok()
        );
    }
}
