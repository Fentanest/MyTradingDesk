//! CALIMP-P2 independent replay of the Go mcal-convert-v1 rules. No network or writer.
use super::*;
use crate::calendar_contract::{hash, BoundaryOverrides, BoundaryWindow};
use chrono::{DateTime, Duration, TimeZone, Utc};
use serde_json::{value::RawValue, Value};

pub const KIND: &str = "market-calendar-import-v1";
const SOURCE: &str = "market-calendar:import";
#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq, Default)]
#[serde(default)]
pub struct Evidence {
    pub generation_id: String,
    pub manifest_sha256: String,
    pub file_sha256: String,
    pub converter_version: String,
    pub received_at: String,
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub source_grades: BTreeMap<String, String>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub regular_break: String,
    #[serde(skip)]
    pub admitted: bool,
    #[serde(skip)]
    pub checked_at: String,
}
pub fn tagged(e: &MarketCalendarEntry) -> bool {
    e.proof.kind == KIND || e.source == SOURCE || e.proof.import.is_some()
}
pub fn ordinary(e: &MarketCalendarEntry) -> bool {
    e.proof.import.as_ref().is_some_and(|p| p.admitted)
        && e.state == CalendarState::ConfirmedOpen
        && e.boundary_overrides.is_none()
}
fn market_zone(market: &str) -> chrono_tz::Tz {
    if market == "us" {
        chrono_tz::America::New_York
    } else {
        chrono_tz::Asia::Seoul
    }
}
pub(super) fn past(market: &str, date: &str, now: DateTime<Utc>) -> bool {
    date < now
        .with_timezone(&market_zone(market))
        .format("%Y%m%d")
        .to_string()
        .as_str()
}
pub(super) fn past_verified(
    market: &str,
    date: &str,
    checked: DateTime<Utc>,
    now: DateTime<Utc>,
) -> bool {
    let last_date = checked.with_timezone(&market_zone(market)).date_naive();
    past(market, date, now)
        && date
            <= (last_date + Duration::days(7))
                .format("%Y%m%d")
                .to_string()
                .as_str()
}
fn at(s: &str) -> Result<DateTime<Utc>> {
    Ok(DateTime::parse_from_rfc3339(s)?.with_timezone(&Utc))
}
fn text<'a>(v: &'a Value, k: &str) -> &'a str {
    v[k].as_str().unwrap_or("")
}
fn valid_hash(s: &str) -> bool {
    s.len() == 64 && s.bytes().all(|b| b.is_ascii_hexdigit())
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Session {
    code: String,
    start: String,
    end: String,
    tz: String,
}

impl Session {
    // Supplemental windows stay in the hashed source row. Only overnight may cross midnight.
    fn validate_supplemental_window(&self) -> Result<()> {
        let start = calendar_contract::clock_seconds(&self.start)?;
        let end = calendar_contract::clock_seconds(&self.end)?;
        if start == 86400 || start == end || (self.code != "overnight" && start > end) {
            bail!("invalid supplemental window {}", self.code)
        }
        Ok(())
    }
}

fn session_objects<'de, D: serde::Deserializer<'de>>(
    deserializer: D,
) -> std::result::Result<Vec<Session>, D::Error> {
    use serde::de::Error;
    Vec::<Box<RawValue>>::deserialize(deserializer)?
        .into_iter()
        .map(|raw| {
            // Serde's struct deserializer also accepts positional arrays.
            if !raw.get().starts_with('{') {
                return Err(D::Error::custom("mcal expected session object"));
            }
            serde_json::from_str(raw.get()).map_err(D::Error::custom)
        })
        .collect()
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Row {
    date: String,
    venue: String,
    status: String,
    #[serde(deserialize_with = "session_objects")]
    sessions: Vec<Session>,
    #[serde(rename = "special")]
    _special: Option<String>,
    #[serde(rename = "reason")]
    _reason: Option<String>,
    #[serde(default, rename = "sources")]
    _sources: Vec<serde::de::IgnoredAny>,
    #[serde(default)]
    notes: Vec<String>,
}
impl Row {
    fn parse(raw: &str) -> Result<Self> {
        if !raw.starts_with('{') {
            bail!("mcal expected row object")
        }
        match serde_json::from_str(raw) {
            Ok(row) => Ok(row),
            Err(err) => {
                // Keep the damaged row's coordinate and raw proof so only that day fails.
                let fields: Value = serde_json::from_str(raw)?;
                let (Some(date), Some(venue)) =
                    (coordinate(&fields, "date"), coordinate(&fields, "venue"))
                else {
                    return Err(err.into());
                };
                Ok(Self {
                    date: date.into(),
                    venue: venue.into(),
                    status: "unknown".into(),
                    sessions: Vec::new(),
                    _special: None,
                    _reason: None,
                    _sources: Vec::new(),
                    notes: Vec::new(),
                })
            }
        }
    }
}

// Coordinate recovery is only used to quarantine rows that failed strict decoding.
fn coordinate<'a>(fields: &'a Value, name: &str) -> Option<&'a str> {
    let fields = fields.as_object()?;
    let value = match fields.get(name) {
        Some(value) => value,
        None => {
            let mut aliases = fields.iter().filter(|(k, _)| k.eq_ignore_ascii_case(name));
            let (_, value) = aliases.next()?;
            if aliases.next().is_some() {
                return None;
            }
            value
        }
    };
    value.as_str().filter(|value| !value.is_empty())
}
#[derive(Deserialize)]
struct ProjectionContract {
    ignored_source_sessions: BTreeMap<String, Vec<String>>,
    us_early_close_after: AfterWindow,
    krx_regular_break_note_prefix: String,
}
#[derive(Deserialize)]
struct AfterWindow {
    start: String,
    end: String,
}
impl ProjectionContract {
    fn ignores(&self, venue: &str, code: &str) -> bool {
        self.ignored_source_sessions
            .get(venue)
            .is_some_and(|codes| codes.iter().any(|c| c == code))
    }
}
struct Bundle {
    projection: ProjectionContract,
    manifest: Value,
    received: Value,
    rows: BTreeMap<(String, String), (Row, String, String)>,
    latest: Value,
}
#[derive(Default)]
pub(super) struct Reader {
    bundles: BTreeMap<String, Option<Bundle>>,
    pub files: BTreeMap<PathBuf, Option<FileState>>,
    pub expires: Option<DateTime<Utc>>,
}
impl Reader {
    fn read(&mut self, path: PathBuf) -> Result<Vec<u8>> {
        self.files.insert(path.clone(), file_state(&path).ok());
        let raw = fs::read(&path)?;
        if file_state(&path).ok() != self.files[&path] {
            bail!("mcal changed during read")
        }
        Ok(raw)
    }
    fn bundle(&mut self, root: &str, sha: &str) -> Result<Bundle> {
        if !valid_hash(sha) {
            bail!("mcal manifest hash")
        }
        let dir = Path::new(root).join("shared/market-calendar-import");
        let base = dir.join("bundles").join(sha);
        let raw = self.read(base.join("manifest.json"))?;
        if hash(&raw) != sha {
            bail!("mcal manifest hash")
        }
        let manifest: Value = serde_json::from_slice(&raw)?;
        // Integer 1 (archived v1 replay) or 2 (library/rules v2) only; floats,
        // strings, 0 and 3 are different contracts and stay rejected.
        if !matches!(manifest["schema_version"].as_u64(), Some(1 | 2))
            || text(&manifest, "generation_id").is_empty()
        {
            bail!("mcal manifest schema")
        }
        let received = serde_json::from_slice(&self.read(base.join("received.json"))?)?;
        let latest = serde_json::from_slice(&self.read(dir.join("freshness.json"))?)?;
        let mut rows = BTreeMap::new();
        for f in manifest["files"].as_array().context("mcal files")? {
            let year = f["year"].as_i64().context("mcal year")?;
            if text(f, "path") != format!("calendar-{year}.json") || !valid_hash(text(f, "sha256"))
            {
                bail!("mcal file path")
            }
            let raw = self.read(base.join(text(f, "path")))?;
            if hash(&raw) != text(f, "sha256") {
                bail!("mcal file hash")
            }
            for raw_row in serde_json::from_slice::<Vec<Box<RawValue>>>(&raw)? {
                let row = Row::parse(raw_row.get())?;
                rows.insert(
                    (row.venue.clone(), row.date.clone()),
                    (
                        row,
                        hash(raw_row.get().as_bytes()),
                        text(f, "sha256").into(),
                    ),
                );
            }
        }
        let projection: ProjectionContract =
            serde_json::from_slice(&self.read(
                calendar_contract::contract_dir().join("calendar-projection-contract.json"),
            )?)?;
        let after = &projection.us_early_close_after;
        if projection.krx_regular_break_note_prefix.is_empty()
            || calendar_contract::clock_seconds(&after.start)?
                >= calendar_contract::clock_seconds(&after.end)?
        {
            bail!("invalid calendar projection contract");
        }
        Ok(Bundle {
            projection,
            manifest,
            received,
            rows,
            latest,
        })
    }
    pub fn replay(
        &mut self,
        root: &str,
        contract: &Contract,
        row: &mut Day,
        published: &str,
        now: DateTime<Utc>,
    ) {
        // Re-evaluate today's age failure at market midnight without file changes.
        let zone = market_zone(&row.entry.market);
        let tomorrow = now.with_timezone(&zone).date_naive().succ_opt().unwrap();
        let midnight = zone
            .from_local_datetime(&tomorrow.and_hms_opt(0, 0, 0).unwrap())
            .single()
            .unwrap()
            .with_timezone(&Utc);
        if self.expires.is_none_or(|edge| midnight < edge) {
            self.expires = Some(midnight);
        }
        let key = row
            .entry
            .proof
            .import
            .as_ref()
            .map(|p| p.manifest_sha256.clone())
            .unwrap_or_default();
        if !self.bundles.contains_key(&key) {
            let bundle = self.bundle(root, &key).ok();
            self.bundles.insert(key.clone(), bundle);
        }
        let verified = self.bundles[&key]
            .as_ref()
            .context("mcal bundle")
            .and_then(|b| verify(contract, row, b, published, now));
        match verified {
            Ok(checked) => {
                for duration in [Duration::hours(48), Duration::days(7)] {
                    // Expiry is strictly greater than the threshold, including exact instants.
                    let edge = checked + duration + Duration::nanoseconds(1);
                    if !past_verified(&row.entry.market, &row.entry.date, checked, now)
                        && edge > now
                        && self.expires.is_none_or(|e| edge < e)
                    {
                        self.expires = Some(edge)
                    }
                }
                if let Some(p) = row.entry.proof.import.as_mut() {
                    p.admitted = true;
                    p.checked_at = checked.to_rfc3339();
                }
            }
            Err(_) => {
                row.status = "unknown".into();
                row.entry.state = CalendarState::Unverified;
                row.entry.basis = "unverified".into();
                row.entry.boundary_overrides = None;
            }
        }
    }
}
fn scope<'a>(b: &'a Bundle, venue: &str, year: &str) -> Result<&'a Value> {
    let year = year.parse::<i64>()?;
    b.manifest["scopes"]
        .as_array()
        .context("mcal scopes")?
        .iter()
        .find(|s| text(s, "venue") == venue && s["year"].as_i64() == Some(year))
        .context("mcal scope absent")
}
fn unpublished(s: &Value) -> bool {
    s["validity"] == "held"
        && s["unpublished"] == true
        && s["unpublished_evidence"]
            .as_array()
            .is_some_and(|evidence| !evidence.is_empty())
}
fn checked(
    b: &Bundle,
    venue: &str,
    date: &str,
    published: DateTime<Utc>,
    now: DateTime<Utc>,
) -> Result<DateTime<Utc>> {
    let year = &date[..4];
    let market = if venue == "nyse" || venue == "nasdaq" {
        "us"
    } else {
        "kr"
    };
    let is_past = past(market, date, now);
    let s = scope(b, venue, year)?;
    let clock = &b.latest["scopes"][format!("{venue}/{year}")];
    if s["included"] != true
        || s["validity"] != "valid"
        || (clock["validity"] != "valid" && !(is_past && clock.is_null()))
    {
        bail!("mcal scope unavailable")
    }
    let original = at(text(s, "last_checked_at"))?;
    let checked = if is_past && clock.is_null() {
        original
    } else {
        original.min(at(text(clock, "last_valid_checked_at"))?)
    };
    if original > published
        || (!past_verified(market, date, original, published)
            && published - original > Duration::days(7))
        || (!past_verified(market, date, checked, now) && now - checked > Duration::days(7))
    {
        bail!("mcal scope expired")
    }
    Ok(checked)
}
fn window(code: &str, start: &str, end: &str) -> BoundaryWindow {
    BoundaryWindow {
        window_code: code.into(),
        start: start.into(),
        end: end.into(),
    }
}
fn normalized(
    row: &Row,
    projection: &ProjectionContract,
) -> Result<(Vec<BoundaryWindow>, String)> {
    let mut windows = Vec::new();
    let closing = row
        .sessions
        .iter()
        .find(|s| s.code == "closing_auction")
        .map(|s| s.start.as_str());
    for s in &row.sessions {
        if s.tz == "Asia/Seoul" && projection.ignores(&row.venue, &s.code) {
            s.validate_supplemental_window()?;
            continue;
        }
        let code = if row.venue == "nxt" && s.code == "after" {
            "after_execution"
        } else {
            &s.code
        };
        let allowed = if row.venue == "krx" {
            ["opening_auction", "regular", "closing_auction"]
        } else {
            ["pre", "main", "after_execution"]
        };
        if !allowed.contains(&code) || s.tz != "Asia/Seoul" {
            bail!("mcal unknown session")
        }
        let end = if code == "regular" {
            closing.map(|c| c.min(s.end.as_str())).unwrap_or(&s.end)
        } else {
            &s.end
        };
        windows.push(window(code, &s.start, end));
    }
    windows.sort_by(|a, b| a.start.cmp(&b.start));
    let mut previous = -1;
    for w in &windows {
        let start = calendar_contract::clock_seconds(&w.start)?;
        let end = calendar_contract::clock_seconds(&w.end)?;
        if start >= end || start < previous {
            bail!("mcal session overlap")
        }
        previous = end;
    }
    // KRX 점심 휴장일은 같은 regular 코드의 창 2개로 온다. L7-D 와 같은 의미로
    // 정규장 외곽 하나와 장중 휴장 구간으로 접는다. 원천 창 밖의 보정은 하지 않는다.
    let mut regular_break = String::new();
    if row.venue == "krx"
        && windows
            .iter()
            .filter(|w| w.window_code == "regular")
            .count()
            > 1
    {
        // 새 세대 번들은 세션 배열만 쓴다. 메모와 2창이 함께 오면 그 날만 미확인.
        if row
            .notes
            .iter()
            .any(|note| note.starts_with(&projection.krx_regular_break_note_prefix))
        {
            bail!("mcal regular_break with split sessions")
        }
        let regular: Vec<BoundaryWindow> = windows
            .iter()
            .filter(|w| w.window_code == "regular")
            .cloned()
            .collect();
        if regular.len() != 2 {
            bail!("mcal split regular count")
        }
        let (first, second) = (&regular[0], &regular[1]);
        if first.end >= second.start {
            bail!("mcal split regular overlap")
        }
        windows.retain(|w| w.window_code != "regular");
        windows.push(window("regular", &first.start, &second.end));
        windows.sort_by(|a, b| a.start.cmp(&b.start));
        let mut envelope_end = -1;
        for w in &windows {
            let start = calendar_contract::clock_seconds(&w.start)?;
            let end = calendar_contract::clock_seconds(&w.end)?;
            if start >= end || start < envelope_end {
                bail!("mcal split regular envelope")
            }
            envelope_end = end;
        }
        regular_break = format!("{}/{}", first.end, second.start);
    }
    Ok((windows, regular_break))
}
fn required(venue: &str, date: &str) -> Result<Vec<BoundaryWindow>> {
    let contract: Value = serde_json::from_slice(&fs::read(
        calendar_contract::contract_dir().join("candle-slot-contract.json"),
    )?)?;
    let d: Value = serde_json::from_slice(&fs::read(
        calendar_contract::contract_dir().join(text(&contract["sources"]["kr"], "file")),
    )?)?;
    let rules = d["effective_selector"]["rules"]
        .as_array()
        .context("mcal selector")?;
    if rules.len() != 1 {
        bail!("mcal selector")
    }
    let legacy = date < text(&rules[0], "effective_from").replace('-', "").as_str();
    let clock = |name: &str| -> Result<String> {
        let old = &d["effective_selector"]["legacy_overrides"]["boundaries"][name];
        let value = if legacy && !old.is_null() {
            old
        } else {
            &d["boundaries"][name]
        };
        let sec = value.as_i64().context("mcal boundary")?;
        Ok(format!(
            "{:02}:{:02}:{:02}",
            sec / 3600,
            sec / 60 % 60,
            sec % 60
        ))
    };
    let codes = if venue == "krx" {
        ["opening_auction", "regular", "closing_auction"]
    } else {
        ["pre", "main", "after_execution"]
    };
    let mut windows = Vec::new();
    for w in d["official_windows"][venue]
        .as_array()
        .context("mcal windows")?
    {
        if codes.contains(&text(w, "code")) {
            windows.push(window(
                text(w, "code"),
                &clock(text(w, "start_boundary"))?,
                &clock(text(w, "end_boundary"))?,
            ));
        }
    }
    windows.sort_by(|a, b| a.start.cmp(&b.start));
    Ok(windows)
}
fn verify(
    contract: &Contract,
    day: &Day,
    b: &Bundle,
    published: &str,
    now: DateTime<Utc>,
) -> Result<DateTime<Utc>> {
    let e = &day.entry;
    let p = e.proof.import.as_ref().context("mcal proof")?;
    let published = at(published)?;
    if p.converter_version != "mcal-convert-v1"
        || p.generation_id != text(&b.manifest, "generation_id")
        || p.generation_id != text(&b.received, "generation_id")
        || p.manifest_sha256 != text(&b.received, "manifest_sha256")
        || p.received_at != text(&b.received, "received_at")
        || at(&p.received_at)? > published
        || published > now
        || e.date.len() != 8
        || (e.venue == "nxt" && e.date.as_str() < "20250304")
        || e.source != SOURCE
        || e.proof.kind != KIND
        || e.proof.official.is_some()
        || !e.proof.provider_record_refs.is_empty()
        || !e.proof.raw_response_refs.is_empty()
        || !e.proof.request_hashes.is_empty()
        || !e.proof.response_hashes.is_empty()
        || !e.proof.end_proofs.is_empty()
        || e.holiday_observation.is_some()
    {
        bail!("mcal proof mismatch")
    }
    let year = &e.date[..4];
    let mut venues = vec![e.venue.as_str()];
    if e.market == "us" {
        venues.clear();
        for venue in ["nyse", "nasdaq"] {
            let s = scope(b, venue, year)?;
            if unpublished(s) {
                let latest = &b.latest["scopes"][format!("{venue}/{year}")];
                if latest["unpublished"] != true
                    && !(past(&e.market, &e.date, now) && latest.is_null())
                {
                    bail!("mcal unpublished revoked")
                }
            } else {
                venues.push(venue)
            }
        }
    }
    if venues.is_empty() {
        bail!("mcal no venue")
    }
    let mut oldest = now;
    let mut refs = Vec::new();
    let mut hashes = Vec::new();
    let mut grades = BTreeMap::new();
    let mut regular_break = String::new();
    let mut view = None;
    let mut windows = Vec::new();
    let mut status = "closed";
    for venue in venues {
        oldest = oldest.min(checked(b, venue, &e.date, published, now)?);
        let grade = text(scope(b, venue, year)?, "basis");
        if !grade.is_empty() {
            grades.insert(venue.to_owned(), grade.to_owned());
        }
        let (r, sha, file_sha) = b
            .rows
            .get(&(venue.into(), e.date.clone()))
            .context("mcal row absent")?;
        if file_sha != &p.file_sha256 {
            bail!("mcal file proof mismatch")
        }
        refs.push(format!("mcal:calendar-{year}.json#{venue}/{}", e.date));
        hashes.push(sha.clone());
        let mut regular = None;
        let notes = &r.notes;
        if r.status == "closed" && r.sessions.is_empty() {
            if notes
                .iter()
                .any(|note| note.starts_with(&b.projection.krx_regular_break_note_prefix))
            {
                bail!("closed with regular_break")
            }
            status = "closed"
        } else if r.status == "open" && e.market == "kr" {
            let (normalized_windows, split_break) = normalized(r, &b.projection)?;
            windows = normalized_windows;
            if windows.is_empty() {
                bail!("mcal empty sessions")
            }
            if !split_break.is_empty() {
                regular_break = split_break;
            }
            if venue == "krx" {
                for value in notes.iter().filter_map(|note| {
                    note.strip_prefix(&b.projection.krx_regular_break_note_prefix)
                }) {
                    let (start, end) = value.split_once('/').context("regular_break format")?;
                    if !regular_break.is_empty()
                        || calendar_contract::clock_seconds(start)?
                            >= calendar_contract::clock_seconds(end)?
                        || !windows.iter().any(|w| {
                            w.window_code == "regular"
                                && w.start.as_str() < start
                                && end < w.end.as_str()
                        })
                    {
                        bail!("invalid regular_break");
                    }
                    regular_break = value.to_string();
                }
            }
            status = if regular_break.is_empty() && windows == required(venue, &e.date)? {
                windows.clear();
                "open"
            } else {
                "special_open"
            };
        } else if r.status == "open" && e.market == "us" {
            for s in &r.sessions {
                if s.tz != "America/New_York" {
                    bail!("mcal US timezone")
                }
                if b.projection.ignores(venue, &s.code) {
                    s.validate_supplemental_window()?;
                    continue;
                }
                if s.code != "regular"
                    || regular.is_some()
                    || calendar_contract::clock_seconds(&s.start)?
                        >= calendar_contract::clock_seconds(&s.end)?
                {
                    bail!("mcal US session")
                }
                regular = Some(s);
            }
            let s = regular.context("mcal US regular missing")?;
            status = "open";
            if s.start != "09:30:00" || s.end != "16:00:00" {
                status = "early_close";
                windows.clear();
                let after = &b.projection.us_early_close_after;
                if s.start == "09:30:00" && s.end == after.start {
                    windows.push(window("premarket", "04:00:00", "09:30:00"))
                }
                windows.push(window("regular", &s.start, &s.end));
                if s.end == after.start {
                    windows.push(window("after", &after.start, &after.end))
                }
            }
        } else {
            bail!("mcal unknown")
        }
        if e.market == "us" {
            let next = (
                r.status.as_str(),
                regular.map(|s| (s.start.as_str(), s.end.as_str())),
            );
            if view.as_ref().is_some_and(|old| old != &next) {
                bail!("mcal US mismatch")
            };
            view = Some(next);
        }
    }
    if p.source_grades != grades
        || p.regular_break != regular_break
        || e.proof.source_refs != refs
        || e.proof.source_row_hashes != hashes
        || day.status != status
        || e.basis != "confirmed"
        || e.state
            != if status == "closed" {
                CalendarState::ConfirmedClosed
            } else {
                CalendarState::ConfirmedOpen
            }
    {
        bail!("mcal conversion mismatch")
    }
    let expected = if windows.is_empty() {
        None
    } else {
        let mut b = BoundaryOverrides {
            timezone: if e.market == "kr" {
                "Asia/Seoul"
            } else {
                "America/New_York"
            }
            .into(),
            windows,
            candle_slot_contract_sha256: contract.sha256.clone(),
            boundary_proof_id: String::new(),
            suppressed_windows: Vec::new(),
        };
        let sources = refs.into_iter().zip(hashes).collect::<Vec<_>>();
        b.boundary_proof_id =
            calendar_contract::boundary_proof_id(&e.market, &e.venue, &e.date, &b, &sources);
        Some(b)
    };
    if e.boundary_overrides != expected {
        bail!("mcal conversion boundary mismatch")
    }
    let mut proof = e.proof.clone();
    proof.proof_id.clear();
    if hash(&serde_json::to_vec(&proof)?) != e.proof.proof_id {
        bail!("mcal proof hash")
    }
    super::validate_boundary(contract, e)?;
    Ok(oldest)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn test_projection_contract() -> ProjectionContract {
        serde_json::from_str(include_str!(
            "../../../contracts/calendar-projection-contract.json"
        ))
        .unwrap()
    }

    #[test]
    fn supplemental_domestic_sessions_are_validated_before_exclusion() {
        let projection = test_projection_contract();
        for (venue, code) in [("krx", "after_continuous"), ("nxt", "after_auction")] {
            let mut row: Row = serde_json::from_value(serde_json::json!({
                "date": "20261207", "venue": venue, "status": "open",
                "sessions": [{"code": code, "start": "18:00:00", "end": "20:00:00", "tz": "Asia/Seoul"}],
            }))
            .unwrap();
            assert!(
                normalized(&row, &projection).unwrap().0.is_empty(),
                "{venue}"
            );
            row.sessions[0].end = "18:00:00".into();
            assert!(normalized(&row, &projection).is_err(), "{venue}");
        }
    }

    #[test]
    fn krx_split_regular_sessions_collapse_to_break() {
        let projection = test_projection_contract();
        let split = |sessions: serde_json::Value, notes: serde_json::Value| -> Row {
            serde_json::from_value(serde_json::json!({
                "date": "19860106", "venue": "krx", "status": "open",
                "sessions": sessions, "notes": notes,
            }))
            .unwrap()
        };
        let two = serde_json::json!([
            {"code":"regular","start":"10:00:00","end":"12:00:00","tz":"Asia/Seoul"},
            {"code":"regular","start":"13:30:00","end":"15:30:00","tz":"Asia/Seoul"}
        ]);
        let (windows, regular_break) = normalized(&split(two.clone(), serde_json::json!([])), &projection).unwrap();
        assert_eq!(regular_break, "12:00:00/13:30:00");
        assert_eq!(windows.len(), 1);
        assert_eq!(windows[0].window_code, "regular");
        assert_eq!(windows[0].start, "10:00:00");
        assert_eq!(windows[0].end, "15:30:00");
        // 세대 혼용: 메모와 2창이 함께 오면 그 날만 미확인.
        assert!(normalized(
            &split(two, serde_json::json!(["regular_break=12:00:00/13:30:00"])),
            &projection
        )
        .is_err());
        let three = serde_json::json!([
            {"code":"regular","start":"10:00:00","end":"11:00:00","tz":"Asia/Seoul"},
            {"code":"regular","start":"12:00:00","end":"13:00:00","tz":"Asia/Seoul"},
            {"code":"regular","start":"14:00:00","end":"15:30:00","tz":"Asia/Seoul"}
        ]);
        assert!(normalized(&split(three, serde_json::json!([])), &projection).is_err());
    }

    const US_OVERNIGHT: &str =
        include_str!("../../../contracts/fixtures/market-calendar-import/us-overnight-2026.json");

    fn us_overnight_archive(raw: &str, now: DateTime<Utc>) -> crate::test_temp::TestTempDir {
        us_overnight_archive_with(raw, now, 1, None)
    }

    fn us_overnight_archive_with(
        raw: &str,
        now: DateTime<Utc>,
        schema_version: u64,
        basis: Option<&str>,
    ) -> crate::test_temp::TestTempDir {
        let temp = crate::test_temp::TestTempDir::new("wts-us-overnight");
        let shared = temp.path().join("shared");
        let archive = shared.join("market-calendar-import");
        let published = now.to_rfc3339();
        let file_hash = hash(raw.as_bytes());
        let generation = "test-us-overnight";
        let scopes: Vec<_> = ["nyse", "nasdaq"]
            .into_iter()
            .map(|venue| {
                let mut scope = serde_json::json!({
                    "venue": venue, "year": 2026, "included": true, "validity": "valid",
                    "last_checked_at": published,
                });
                if let Some(basis) = basis {
                    scope["basis"] = basis.into();
                }
                scope
            })
            .collect();
        let mut manifest_value = serde_json::json!({
            "schema_version": schema_version, "generation_id": generation, "scopes": scopes,
            "files": [{"year": 2026, "path": "calendar-2026.json", "sha256": file_hash}],
        });
        if schema_version == 2 {
            manifest_value["library_versions"] = serde_json::json!({"nyse": "2026.12"});
            manifest_value["cross_check"] = serde_json::json!({"status": "agree"});
        }
        let manifest = serde_json::to_vec(&manifest_value).unwrap();
        let manifest_hash = hash(&manifest);
        let bundle = archive.join("bundles").join(&manifest_hash);
        fs::create_dir_all(&bundle).unwrap();
        fs::write(bundle.join("manifest.json"), &manifest).unwrap();
        fs::write(bundle.join("calendar-2026.json"), raw).unwrap();
        fs::write(
            bundle.join("received.json"),
            serde_json::json!({
                "generation_id": generation, "manifest_sha256": manifest_hash, "received_at": published,
            })
            .to_string(),
        )
        .unwrap();
        let clock = serde_json::json!({"validity": "valid", "last_valid_checked_at": published});
        fs::write(
            archive.join("freshness.json"),
            serde_json::json!({"scopes": {"nyse/2026": clock, "nasdaq/2026": clock}}).to_string(),
        )
        .unwrap();

        let mut doc: Document = serde_json::from_str(include_str!(
            "../../../contracts/fixtures/market-calendar-import/shared/wts-calendar.json"
        ))
        .unwrap();
        let template = doc
            .entries
            .iter()
            .find(|d| d.entry.market == "us")
            .unwrap()
            .entry
            .clone();
        let raw_rows: Vec<Box<RawValue>> = serde_json::from_str(raw).unwrap();
        let source_hashes: BTreeMap<_, _> = raw_rows
            .iter()
            .map(|raw_row| {
                let row: Value = serde_json::from_str(raw_row.get()).unwrap();
                (
                    (
                        coordinate(&row, "venue").unwrap().to_owned(),
                        coordinate(&row, "date").unwrap().to_owned(),
                    ),
                    hash(raw_row.get().as_bytes()),
                )
            })
            .collect();
        doc.generated_at = published.clone();
        doc.entries = ["20261204", "20261207", "20261224", "20261225"]
            .into_iter()
            .map(|date| {
                let mut entry = template.clone();
                entry.date = date.into();
                let proof = &mut entry.proof;
                proof.import = Some(Evidence {
                    generation_id: generation.into(),
                    manifest_sha256: manifest_hash.clone(),
                    file_sha256: file_hash.clone(),
                    converter_version: "mcal-convert-v1".into(),
                    received_at: published.clone(),
                    source_grades: basis
                        .map(|basis| {
                            ["nyse", "nasdaq"]
                                .map(|venue| (venue.to_owned(), basis.to_owned()))
                                .into_iter()
                                .collect()
                        })
                        .unwrap_or_default(),
                    ..Evidence::default()
                });
                proof.source_refs = ["nyse", "nasdaq"]
                    .map(|venue| format!("mcal:calendar-2026.json#{venue}/{date}"))
                    .to_vec();
                proof.source_row_hashes = ["nyse", "nasdaq"]
                    .map(|venue| source_hashes[&(venue.into(), date.into())].clone())
                    .to_vec();
                proof.proof_id.clear();
                proof.proof_id = hash(&serde_json::to_vec(proof).unwrap());
                let status = match date {
                    "20261224" => {
                        let mut boundary = BoundaryOverrides {
                            timezone: "America/New_York".into(),
                            windows: vec![
                                window("premarket", "04:00:00", "09:30:00"),
                                window("regular", "09:30:00", "13:00:00"),
                                window("after", "13:00:00", "17:00:00"),
                            ],
                            candle_slot_contract_sha256: doc.contract_sha256.clone(),
                            boundary_proof_id: String::new(),
                            suppressed_windows: Vec::new(),
                        };
                        let sources = proof
                            .source_refs
                            .iter()
                            .cloned()
                            .zip(proof.source_row_hashes.iter().cloned())
                            .collect::<Vec<_>>();
                        boundary.boundary_proof_id = calendar_contract::boundary_proof_id(
                            &entry.market,
                            &entry.venue,
                            date,
                            &boundary,
                            &sources,
                        );
                        entry.boundary_overrides = Some(boundary);
                        "early_close"
                    }
                    "20261225" => {
                        entry.state = CalendarState::ConfirmedClosed;
                        "closed"
                    }
                    _ => "open",
                };
                Day {
                    status: status.into(),
                    entry,
                }
            })
            .collect();
        fs::write(
            shared.join("wts-calendar.json"),
            serde_json::to_vec(&doc).unwrap(),
        )
        .unwrap();
        temp
    }

    fn without_sources(raw: &str) -> String {
        let mut rows: Vec<Value> = serde_json::from_str(raw).unwrap();
        for row in &mut rows {
            row.as_object_mut().unwrap().remove("sources");
        }
        serde_json::to_string(&rows).unwrap()
    }

    fn archive_manifest_key(temp: &crate::test_temp::TestTempDir) -> String {
        let raw = fs::read(temp.path().join("shared/wts-calendar.json")).unwrap();
        let doc: Document = serde_json::from_slice(&raw).unwrap();
        doc.entries[0]
            .entry
            .proof
            .import
            .as_ref()
            .unwrap()
            .manifest_sha256
            .clone()
    }

    #[test]
    fn v2_bundle_without_sources_replays_and_records_library_grades() {
        let now = at("2026-12-04T09:01:00Z").unwrap();
        let raw = without_sources(US_OVERNIGHT);
        assert!(!raw.contains("\"sources\""));
        let temp = us_overnight_archive_with(&raw, now, 2, Some("library_rules"));
        let snapshot = super::super::load_at(temp.path().to_str().unwrap(), now).unwrap();
        for date in ["20261204", "20261207"] {
            let entry = snapshot.entry("us", "regular", date).unwrap();
            assert!(ordinary(&entry), "{date}: {entry:?}");
            let expected: BTreeMap<_, _> = [("nasdaq", "library_rules"), ("nyse", "library_rules")]
                .map(|(venue, basis)| (venue.to_owned(), basis.to_owned()))
                .into_iter()
                .collect();
            assert_eq!(entry.proof.import.unwrap().source_grades, expected);
        }
    }

    #[test]
    fn bundle_accepts_only_integer_schema_versions_one_and_two() {
        let now = at("2026-12-04T09:01:00Z").unwrap();
        for (version, accepted) in [(1, true), (2, true), (3, false)] {
            let temp = us_overnight_archive_with(US_OVERNIGHT, now, version, None);
            let key = archive_manifest_key(&temp);
            let mut reader = Reader::default();
            assert_eq!(
                reader.bundle(temp.path().to_str().unwrap(), &key).is_ok(),
                accepted,
                "schema {version}"
            );
        }
    }

    #[test]
    fn us_overnight_replay_rejects_only_the_damaged_date() {
        #[derive(Deserialize)]
        struct Mutation {
            name: String,
            #[serde(default)]
            original: String,
            #[serde(default)]
            replacement: String,
            field: Option<String>,
            value: Option<String>,
            #[serde(default)]
            confirmed: bool,
        }
        let mutations: Vec<Mutation> = serde_json::from_str(include_str!(
            "../../../contracts/fixtures/market-calendar-import/us-overnight-mutations.json"
        ))
        .unwrap();
        let now = at("2026-12-04T09:01:00Z").unwrap();
        if let Some(path) = std::env::var_os("CALIMP_R3_YEAR_FILE") {
            let full_year = fs::read_to_string(path).unwrap();
            assert_us_overnight_dates(
                &full_year,
                now,
                CalendarState::ConfirmedOpen,
                "normal full year",
            );
        }
        assert_us_overnight_dates(US_OVERNIGHT, now, CalendarState::ConfirmedOpen, "normal");
        for mutation in mutations {
            let modified = if let Some(field) = mutation.field {
                let mut rows: Vec<Value> = serde_json::from_str(US_OVERNIGHT).unwrap();
                let row = rows
                    .iter_mut()
                    .find(|row| row["venue"] == "nasdaq" && row["date"] == "20261207")
                    .unwrap()
                    .as_object_mut()
                    .unwrap();
                assert!(row.remove(&field).is_some(), "{field}");
                if let Some(value) = mutation.value {
                    row.insert(field, serde_json::from_str(&value).unwrap());
                }
                serde_json::to_string(&rows).unwrap()
            } else {
                US_OVERNIGHT.replacen(&mutation.original, &mutation.replacement, 1)
            };
            assert_ne!(modified, US_OVERNIGHT, "{}", mutation.name);
            let target = if mutation.confirmed {
                CalendarState::ConfirmedOpen
            } else {
                CalendarState::Unverified
            };
            assert_us_overnight_dates(&modified, now, target, &mutation.name);
        }
        let mut mismatched: Value = serde_json::from_str(US_OVERNIGHT).unwrap();
        let nasdaq = mismatched
            .as_array_mut()
            .unwrap()
            .iter_mut()
            .find(|row| row["venue"] == "nasdaq" && row["date"] == "20261207")
            .unwrap();
        nasdaq["sessions"][0]["end"] = Value::String("13:00:00".into());
        assert_us_overnight_dates(
            &mismatched.to_string(),
            now,
            CalendarState::Unverified,
            "regular mismatch",
        );
    }

    fn assert_us_overnight_dates(
        raw: &str,
        now: DateTime<Utc>,
        target: CalendarState,
        label: &str,
    ) {
        let temp = us_overnight_archive(raw, now);
        let snapshot = super::super::load_at(temp.path().to_str().unwrap(), now).unwrap();
        assert!(
            ordinary(&snapshot.entry("us", "regular", "20261204").unwrap()),
            "{label}"
        );
        let entry = snapshot.entry("us", "regular", "20261207").unwrap();
        assert_eq!(entry.state, target, "{label}");
        assert_eq!(
            ordinary(&entry),
            target == CalendarState::ConfirmedOpen,
            "{label}"
        );
        let early = snapshot.entry("us", "regular", "20261224").unwrap();
        assert_eq!(early.state, CalendarState::ConfirmedOpen, "{label}");
        assert_eq!(
            early.boundary_overrides.unwrap().windows,
            [
                window("premarket", "04:00:00", "09:30:00"),
                window("regular", "09:30:00", "13:00:00"),
                window("after", "13:00:00", "17:00:00"),
            ],
            "{label}",
        );
        assert_eq!(
            snapshot.entry("us", "regular", "20261225").unwrap().state,
            CalendarState::ConfirmedClosed,
            "{label}",
        );
    }

    #[test]
    fn us_overnight_replay_preserves_kis_order_windows() {
        use crate::order_execution_window::resolve;

        let temp = us_overnight_archive(US_OVERNIGHT, Utc::now());
        let root = temp.path().to_str().unwrap();
        let snapshot = super::super::load(root).unwrap();
        let body = serde_json::json!({"OVRS_EXCG_CD": "NASD"});
        for (date, midnight) in [
            ("20261204", "2026-12-04T00:00:00-05:00"),
            ("20261207", "2026-12-07T00:00:00-05:00"),
        ] {
            assert!(ordinary(&snapshot.entry("us", "regular", date).unwrap()));
            let midnight = at(midnight).unwrap();
            let local = |minute| midnight + Duration::minutes(minute);
            for (minute, start, end) in [
                (-210, -240, 240),
                (120, -240, 240),
                (237, -240, 240),
                (240, 240, 570),
                (570, 570, 960),
                (960, 960, 1200),
            ] {
                for (daytime, route, tr) in [
                    (false, "/uapi/overseas-stock/v1/trading/order", "TTTT1002U"),
                    (
                        true,
                        "/uapi/overseas-stock/v1/trading/daytime-order",
                        "TTTS6036U",
                    ),
                ] {
                    let actual = resolve(root, route, tr, &body, local(minute));
                    if daytime == (start < 0) {
                        let window = actual.unwrap().unwrap();
                        assert_eq!(window.start_utc, local(start).timestamp());
                        assert_eq!(window.end_utc, local(end).timestamp());
                    } else {
                        assert!(actual.is_err(), "{date} {route} {minute}: {actual:?}");
                    }
                }
            }
        }
    }

    #[test]
    fn scope_year_accepts_number_and_rejects_string() {
        let mut bundle = Bundle {
            projection: test_projection_contract(),
            manifest: serde_json::json!({"scopes": [{"venue": "krx", "year": 2026}]}),
            received: Value::Null,
            rows: BTreeMap::new(),
            latest: Value::Null,
        };
        assert!(scope(&bundle, "krx", "2026").is_ok());
        bundle.manifest["scopes"][0]["year"] = serde_json::json!("2026");
        assert!(scope(&bundle, "krx", "2026").is_err());
    }
    #[test]
    fn past_dates_age_revocation_and_market_boundary() {
        let mut b = Bundle {
            projection: test_projection_contract(),
            manifest: serde_json::json!({"scopes":[
                {"venue":"krx","year":2026,"included":true,"validity":"valid","last_checked_at":"2026-12-30T00:00:00Z"},
                {"venue":"krx","year":2027,"included":true,"validity":"valid","last_checked_at":"2026-12-30T00:00:00Z"},
                {"venue":"nyse","year":2026,"included":true,"validity":"valid","last_checked_at":"2026-12-23T05:00:00Z"}
            ]}),
            received: Value::Null,
            rows: BTreeMap::new(),
            latest: serde_json::json!({"scopes":{
                "krx/2026":{"validity":"valid","last_valid_checked_at":"2026-12-30T00:00:00Z"},
                "krx/2027":{"validity":"valid","last_valid_checked_at":"2026-12-30T00:00:00Z"},
                "nyse/2026":{"validity":"valid","last_valid_checked_at":"2026-12-23T05:00:00Z"}
            }}),
        };
        let now = at("2027-01-08T12:00:00Z").unwrap();
        assert!(checked(&b, "krx", "20261230", now, now).is_ok());
        for date in ["20270108", "20270110"] {
            assert!(
                checked(&b, "krx", date, now, now).is_err(),
                "today/future {date}"
            );
        }
        for validity in ["held", "stale"] {
            b.latest["scopes"]["krx/2026"]["validity"] = validity.into();
            assert!(checked(&b, "krx", "20261230", now, now).is_err());
        }
        b.latest["scopes"]
            .as_object_mut()
            .unwrap()
            .remove("krx/2026");
        assert!(
            checked(&b, "krx", "20261230", now, now).is_ok(),
            "missing past scope"
        );
        let before = at("2026-12-31T04:59:59Z").unwrap();
        let after = before + Duration::seconds(1);
        assert!(
            checked(&b, "nyse", "20261230", before, before).is_err(),
            "ET today"
        );
        assert!(
            checked(&b, "nyse", "20261230", after, after).is_ok(),
            "ET past"
        );
        assert!(
            checked(&b, "krx", "20261230", before, before).is_ok(),
            "KST already past"
        );
    }

    #[test]
    fn f3_past_check_horizon() {
        let checked_at = "2026-10-18T12:00:00Z";
        let now = at("2027-01-19T12:00:00Z").unwrap();
        for venue in ["krx", "nyse"] {
            let b = Bundle {
                projection: test_projection_contract(),
                manifest: serde_json::json!({"scopes":[{"venue":venue,"year":2026,"included":true,"validity":"valid","last_checked_at":checked_at}]}),
                latest: serde_json::json!({"scopes":{format!("{venue}/2026"):{"validity":"valid","last_valid_checked_at":checked_at}}}),
                received: Value::Null,
                rows: BTreeMap::new(),
            };
            // Both a fresh original publication and a later replay/republication.
            for published in [at(checked_at).unwrap(), now] {
                assert!(
                    checked(&b, venue, "20261025", published, now).is_ok(),
                    "inclusive +7 {venue}"
                );
                assert!(
                    checked(&b, venue, "20261026", published, now).is_err(),
                    "beyond +7 {venue}"
                );
            }
        }
        let check = at("2026-10-18T23:30:00Z").unwrap();
        assert!(past_verified("kr", "20261026", check, now));
        assert!(!past_verified("us", "20261026", check, now));
    }

    #[test]
    fn f3_unknown_and_isolated_producer_rows() {
        let Ok(root) = std::env::var("CALIMP_F3_EXPORT") else {
            return;
        };
        let now = at("2027-01-19T12:00:00Z").unwrap();
        let unknown_root = Path::new(&root).join("unknown");
        let loaded = super::super::load_at(unknown_root.to_str().unwrap(), now).unwrap();
        assert_eq!(
            loaded.entry("kr", "krx", "20261018").unwrap().state,
            CalendarState::Unverified
        );
        assert_eq!(
            loaded.entry("kr", "krx", "20261017").unwrap().state,
            CalendarState::ConfirmedClosed
        );
        let isolated_root = Path::new(&root).join("isolated");
        let loaded = super::super::load_at(isolated_root.to_str().unwrap(), now).unwrap();
        assert_eq!(
            loaded.entry("kr", "krx", "20261005").unwrap().state,
            CalendarState::Unverified
        );
        assert!(ordinary(&loaded.entry("kr", "nxt", "20261005").unwrap()));
        assert_eq!(
            loaded.entry("kr", "krx", "20261019").unwrap().state,
            CalendarState::ConfirmedClosed
        );
    }

    #[test]
    fn past_producer_retained_archive() {
        let Ok(root) = std::env::var("CALIMP_F2_EXPORT") else {
            return;
        };
        let loaded = super::super::load_at(&root, at("2027-01-08T12:00:00Z").unwrap()).unwrap();
        for (market, venue) in [("kr", "krx"), ("us", "regular")] {
            let entry = loaded.entry(market, venue, "20261005").unwrap();
            assert!(ordinary(&entry), "retained proof: {entry:?}");
        }
        assert!(
            loaded.entry("us", "regular", "20261127").is_err(),
            "omitted future was retained"
        );
    }

    fn replay_unpublished_scope(nasdaq: Value) -> Day {
        replay_unpublished_scope_with_schema(nasdaq, 1)
    }

    fn replay_unpublished_scope_with_schema(nasdaq: Value, schema_version: u64) -> Day {
        let root = calendar_contract::contract_dir().join("fixtures/market-calendar-import");
        let doc: Document =
            serde_json::from_slice(&fs::read(root.join("shared/wts-calendar.json")).unwrap())
                .unwrap();
        let mut day = doc
            .entries
            .into_iter()
            .find(|d| d.entry.market == "us" && d.entry.date == "20261005")
            .unwrap();
        // The Go converter's NYSE-only ordinary row: retain just its source proof.
        let proof = &mut day.entry.proof;
        proof.source_refs.truncate(1);
        proof.source_row_hashes.truncate(1);
        proof.proof_id.clear();
        proof.proof_id = hash(&serde_json::to_vec(&proof).unwrap());
        let key = proof.import.as_ref().unwrap().manifest_sha256.clone();
        let mut reader = Reader::default();
        let mut bundle = reader.bundle(root.to_str().unwrap(), &key).unwrap();
        bundle.manifest["schema_version"] = Value::from(schema_version);
        *bundle.manifest["scopes"]
            .as_array_mut()
            .unwrap()
            .iter_mut()
            .find(|s| s["venue"] == "nasdaq")
            .unwrap() = nasdaq;
        // Even a retained latest flag must not supply missing manifest evidence.
        bundle.latest["scopes"]["nasdaq/2026"]["unpublished"] = Value::Bool(true);
        reader.bundles.insert(key, Some(bundle));
        reader.replay(
            root.to_str().unwrap(),
            &Contract::load().unwrap(),
            &mut day,
            "2026-10-19T00:00:00Z",
            at("2026-10-19T00:00:00Z").unwrap(),
        );
        day
    }
    #[test]
    fn explicit_unpublished_with_multiple_reasons_uses_nyse() {
        let day = replay_unpublished_scope(serde_json::json!({
            "venue": "nasdaq", "year": 2026, "validity": "held",
            "included": true, "evidence_generation": "previous-generation",
            "reason": "nasdaq-2026-annual; another-held-source",
            "unpublished": true,
            "unpublished_evidence": [{"source_id": "nasdaq-annual", "rule": "year-not-published"}]
        }));
        assert_eq!(day.status, "open");
        assert!(ordinary(&day.entry));
        assert_eq!(
            day.entry.proof.source_refs,
            ["mcal:calendar-2026.json#nyse/20261005"]
        );
    }
    #[test]
    fn v2_us_held_without_unpublished_fields_remains_unverified() {
        let day = replay_unpublished_scope_with_schema(
            serde_json::json!({
                "venue": "nasdaq", "year": 2026, "validity": "held",
                "included": true, "last_checked_at": "2026-10-18T12:00:00Z"
            }),
            2,
        );
        assert_eq!(day.status, "unknown");
        assert_eq!(day.entry.state, CalendarState::Unverified);
    }
    #[test]
    fn missing_unpublished_fields_remains_unverified() {
        let day = replay_unpublished_scope(serde_json::json!({
            "venue": "nasdaq", "year": 2026, "validity": "held",
            "included": false, "evidence_generation": null,
            "reason": "nasdaq-2026-annual"
        }));
        assert_eq!(day.status, "unknown");
        assert_eq!(day.entry.state, CalendarState::Unverified);
    }
    fn copy_tree(from: &Path, to: &Path) {
        fs::create_dir_all(to).unwrap();
        for e in fs::read_dir(from).unwrap() {
            let e = e.unwrap();
            if e.file_type().unwrap().is_dir() {
                copy_tree(&e.path(), &to.join(e.file_name()));
            } else {
                fs::copy(e.path(), to.join(e.file_name())).unwrap();
            }
        }
    }
    #[test]
    fn historical_projection_from_go_publication() {
        let Ok(root) = std::env::var("L7_D_WTS_EXPORT") else {
            return;
        };
        let fixture: Value = serde_json::from_str(include_str!(
            "../../../contracts/fixtures/market-calendar/projection-history-test.json"
        ))
        .unwrap();
        assert_historical_projection(&root, &fixture, false);
        let mutated = Path::new(&root).join("notes-null");
        assert_historical_projection(mutated.to_str().unwrap(), &fixture, true);
    }

    fn assert_historical_projection(root: &str, fixture: &Value, notes_null: bool) {
        let snapshot = super::super::load_at(root, at(text(fixture, "now")).unwrap()).unwrap();
        for case in fixture["cases"].as_array().unwrap() {
            let e = snapshot
                .entry(
                    text(case, "market"),
                    text(case, "venue"),
                    text(case, "date"),
                )
                .unwrap();
            let expected = if notes_null && e.date == "19851226" {
                "unverified"
            } else {
                text(case, "state")
            };
            assert_eq!(serde_json::to_value(e.state).unwrap(), expected, "{case}");
            if e.state == CalendarState::Unverified {
                assert!(!e.proof.import.is_some_and(|p| p.admitted));
                continue;
            }
            if case.get("unverified_windows").is_some() {
                for session in ["premarket", "after", "daytime"] {
                    assert!(
                        super::super::unverified_us_session(&e, session),
                        "{case}: {session}"
                    );
                }
            }
            let windows = e.boundary_overrides.map(|b| b.windows).unwrap_or_default();
            assert_eq!(
                serde_json::to_value(windows).unwrap(),
                case["windows"],
                "{case}"
            );
            let p = e.proof.import.unwrap();
            assert!(p.admitted);
            assert_eq!(
                serde_json::to_value(p.source_grades).unwrap(),
                case["source_grades"]
            );
            assert_eq!(p.regular_break, text(case, "regular_break"));
        }
        println!(
            "{} Go/Rust historical cases passed (notes_null={notes_null})",
            fixture["cases"].as_array().unwrap().len(),
        );
    }

    // Exact P3 producer export, selected explicitly by the isolated migration run.
    #[test]
    fn p3_producer_generation() {
        let Ok(root) = std::env::var("CALIMP_P3_EXPORT") else {
            return;
        };
        let raw = fs::read(Path::new(&root).join("shared/wts-calendar.json")).unwrap();
        let doc: serde_json::Value = serde_json::from_slice(&raw).unwrap();
        let now = at(doc["generated_at"].as_str().unwrap()).unwrap();
        let loaded = super::super::load_at(&root, now).unwrap();
        let row = loaded.entry("kr", "krx", "20261005").unwrap();
        assert!(ordinary(&row));
        let expected = doc["entries"]
            .as_array()
            .unwrap()
            .iter()
            .find(|r| r["entry"]["venue"] == "krx" && r["entry"]["date"] == "20261005")
            .unwrap();
        let proof = row.proof.import.as_ref().unwrap();
        assert_eq!(
            proof.generation_id,
            expected["entry"]["proof"]["import"]["generation_id"]
                .as_str()
                .unwrap()
        );
        println!(
            "P3 generation={} manifest={}",
            proof.generation_id, proof.manifest_sha256
        );
        let expired = super::super::load_at(&root, now + Duration::days(8)).unwrap();
        assert_eq!(
            expired.entry("kr", "krx", "20261005").unwrap().state,
            CalendarState::ConfirmedOpen
        );
    }

    #[test]
    fn import_replay_slots_isolation_and_clock_expiry() {
        let test_temp = crate::test_temp::TestTempDir::new("calimp-p2-rust");
        let root = test_temp.path().to_path_buf();
        copy_tree(
            &calendar_contract::contract_dir().join("fixtures/market-calendar-import"),
            &root,
        );
        let now = at("2026-10-19T00:00:00Z").unwrap();
        let loaded = super::super::load_at(root.to_str().unwrap(), now).unwrap();
        for (market, venue, date) in [
            ("kr", "krx", "20261005"),
            ("kr", "nxt", "20261005"),
            ("us", "regular", "20261005"),
        ] {
            let e = loaded.entry(market, venue, date).unwrap();
            assert!(ordinary(&e), "{market}/{venue}: {e:?}");
        }
        let engine = crate::candle_expectations::ExpectationEngine::with_calendar(
            loaded.clone(),
            &calendar_contract::contract_dir(),
            60,
        )
        .unwrap();
        for (session, date) in [
            ("J", "20261005"),
            ("regular", "20261005"),
            ("J", "20260102"),
        ] {
            let result = engine
                .expected_slots(
                    session,
                    NaiveDate::parse_from_str(date, "%Y%m%d").unwrap(),
                    "1m",
                )
                .unwrap();
            assert!(
                matches!(
                    result,
                    crate::candle_expectations::SlotOutcome::Available { .. }
                ),
                "{result:?}"
            );
        }
        let early = loaded.entry("us", "regular", "20261127").unwrap();
        assert!(super::super::unverified_us_session(&early, "daytime"));
        assert!(!super::super::unverified_us_session(&early, "after"));
        // Clock crosses warning then hard expiry without changing any file.
        let stale =
            super::super::load_at(root.to_str().unwrap(), now + Duration::hours(49)).unwrap();
        assert_eq!(
            stale.entry("us", "regular", "20261127").unwrap().state,
            CalendarState::ConfirmedOpen
        );
        let exact =
            super::super::load_at(root.to_str().unwrap(), now + Duration::hours(167)).unwrap();
        assert_eq!(
            exact.entry("us", "regular", "20261127").unwrap().state,
            CalendarState::ConfirmedOpen
        );
        let just_expired = super::super::load_at(
            root.to_str().unwrap(),
            now + Duration::hours(167) + Duration::nanoseconds(1),
        )
        .unwrap();
        assert_eq!(
            just_expired
                .entry("us", "regular", "20261127")
                .unwrap()
                .state,
            CalendarState::Unverified
        );
        let expired =
            super::super::load_at(root.to_str().unwrap(), now + Duration::days(8)).unwrap();
        assert_eq!(
            expired.entry("us", "regular", "20261127").unwrap().state,
            CalendarState::Unverified
        );
        assert_ne!(loaded.generation(), expired.generation());
        // A date beyond the last valid check + 7 days stays unknown across midnight.
        let before_midnight = at("2026-11-28T04:59:59Z").unwrap();
        let today = super::super::load_at(root.to_str().unwrap(), before_midnight).unwrap();
        assert_eq!(
            today.entry("us", "regular", "20261127").unwrap().state,
            CalendarState::Unverified
        );
        let past = super::super::load_at(
            root.to_str().unwrap(),
            before_midnight + Duration::seconds(1),
        )
        .unwrap();
        assert_eq!(
            past.entry("us", "regular", "20261127").unwrap().state,
            CalendarState::Unverified
        );

        // A fresh parser must quarantine only the forged internal row.
        let path = root.join("shared/wts-calendar.json");
        let mut doc: Document = serde_json::from_slice(&fs::read(&path).unwrap()).unwrap();
        doc.entries[0].status = "closed".into();
        doc.entries[0].entry.state = CalendarState::ConfirmedClosed;
        fs::write(&path, serde_json::to_vec(&doc).unwrap()).unwrap();
        let changed = super::super::load_at(root.to_str().unwrap(), now).unwrap();
        assert_eq!(
            changed.entry("kr", "krx", "20261005").unwrap().state,
            CalendarState::Unverified
        );
        assert!(ordinary(&changed.entry("kr", "nxt", "20261005").unwrap()));
        // Cached readers observe evidence loss too, never retain permission.
        let p = doc.entries[1].entry.proof.import.as_ref().unwrap();
        fs::remove_file(
            root.join("shared/market-calendar-import/bundles")
                .join(&p.manifest_sha256)
                .join("calendar-2026.json"),
        )
        .unwrap();
        let missing = super::super::load_at(root.to_str().unwrap(), now).unwrap();
        assert_eq!(
            missing.entry("kr", "nxt", "20261005").unwrap().state,
            CalendarState::Unverified
        );
        doc.entries[0].status = "malformed".into();
        fs::write(&path, serde_json::to_vec(&doc).unwrap()).unwrap();
        assert!(super::super::load_at(root.to_str().unwrap(), now).is_err());
        doc.entries.clear();
        fs::write(&path, serde_json::to_vec(&doc).unwrap()).unwrap();
        assert!(super::super::load_at(root.to_str().unwrap(), now).is_err());
    }
}
