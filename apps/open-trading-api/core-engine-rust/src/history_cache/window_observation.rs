//! N22: durable whole-window observations, separate from strategy/history rows.
use super::*;
use std::io::{Read, Write};

const CONTRACT: &str = "after_window_source_v1";
const LIMIT: u64 = 4 * 1024 * 1024;

#[derive(Clone, Debug, Serialize)]
pub struct Revision {
    pub contract: &'static str,
    pub lineage: String,
    pub window: String,
    pub view: String,
    pub counter: String,
    pub fingerprint: String,
}
#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub(super) struct Scope {
    pub key: Key,
    pub day: NaiveDate,
    pub lo: i64,
    pub hi: i64,
    pub until: i64,
}
#[derive(Clone, Serialize, Deserialize)]
pub(super) struct Frame {
    pub scope: Scope,
    pub rows: Vec<Candle>,
    pub covered: bool,
}
#[derive(Clone, Serialize, Deserialize, PartialEq, Eq)]
struct Dependency {
    id: Option<String>,
    rows: String,
}
pub(super) struct Material {
    pub id: Option<String>,
    pub rows: Vec<Candle>,
}
#[derive(Clone, Serialize, Deserialize)]
pub(super) struct Publication {
    schema: u8,
    lineage: String,
    counter: u64,
    pub frame: Frame,
    native: Option<Dependency>,
}
#[derive(Serialize, Deserialize)]
struct Envelope {
    record: Publication,
    checksum: String,
}
#[derive(Debug, thiserror::Error)]
#[error("window observation state unavailable: {0}")]
pub(super) struct Unavailable(String);
pub(super) fn unavailable(error: anyhow::Error) -> anyhow::Error {
    Unavailable(error.to_string()).into()
}
pub(super) fn nonce() -> Result<String> {
    let mut bytes = [0u8; 16];
    std::fs::File::open("/dev/urandom")?.read_exact(&mut bytes)?;
    Ok(hex::encode(bytes))
}
fn hash<T: Serialize>(value: &T) -> Result<String> {
    Ok(crate::calendar_contract::hash(&serde_json::to_vec(value)?))
}
pub(super) fn path(root: &str, key: &Key) -> Result<std::path::PathBuf> {
    Ok(Path::new(root)
        .join("history-cache/window-observations-v1")
        .join(format!("{}.json", key.file_id()?)))
}
pub(super) fn load(root: &str, key: &Key) -> Result<Option<Publication>> {
    let path = path(root, key)?;
    let file = match std::fs::File::open(&path) {
        Ok(file) => file,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(e) => return Err(e.into()),
    };
    anyhow::ensure!(
        file.metadata()?.len() <= LIMIT,
        "window observation byte limit"
    );
    let mut raw = Vec::new();
    file.take(LIMIT + 1).read_to_end(&mut raw)?;
    anyhow::ensure!(raw.len() as u64 <= LIMIT, "window observation byte limit");
    let envelope: Envelope = serde_json::from_slice(&raw)?;
    let record = envelope.record;
    anyhow::ensure!(
        hash(&record)? == envelope.checksum,
        "window observation checksum"
    );
    let frame = &record.frame;
    anyhow::ensure!(
        record.schema == 1
            && frame.scope.key == *key
            && record.counter > 0
            && record.lineage.len() == 32
            && record.lineage.bytes().all(|b| b.is_ascii_hexdigit())
            && frame.scope.lo < frame.scope.hi
            && frame.scope.until <= frame.scope.hi
            && frame.rows.iter().all(|c| valid_bar(c)
                && c.ts >= frame.scope.lo
                && c.ts < frame.scope.hi
                && c.ts <= frame.scope.until)
            && frame.rows.windows(2).all(|w| w[0].ts < w[1].ts)
            && (!frame.rows.is_empty() || frame.covered && frame.scope.until == frame.scope.hi),
        "invalid window observation"
    );
    Ok(Some(record))
}
fn dependency(native: &Material) -> Result<Dependency> {
    Ok(Dependency {
        id: native.id.clone(),
        rows: hash(&native.rows)?,
    })
}
impl Publication {
    pub fn revision(&self) -> Result<Revision> {
        let s = &self.frame.scope;
        Ok(Revision {
            contract: CONTRACT,
            lineage: self.lineage.clone(),
            window: hash(&(&s.key, s.day, s.lo, s.hi))?,
            view: hash(s)?,
            counter: self.counter.to_string(),
            fingerprint: hash(&self.frame)?,
        })
    }
    pub fn reusable(&self, scope: &Scope, native: &Material) -> Result<bool> {
        // This is a whole dependency/snapshot equality check, NOT max(row.n).
        // An unchanged older native dependency replays our later certified frame;
        // it never receives a new revision or supplies its older prices.
        Ok(self.frame.scope == *scope
            && (native.rows == self.frame.rows
                || self.native.as_ref() == Some(&dependency(native)?)))
    }
}
pub(super) fn publish(
    root: &str,
    frame: Frame,
    native: Option<&Material>,
    prior: Option<&Publication>,
) -> Result<Revision> {
    let counter = prior.map_or(Ok(1), |p| {
        p.counter.checked_add(1).context("window counter exhausted")
    })?;
    let record = Publication {
        schema: 1,
        lineage: match prior {
            Some(p) => p.lineage.clone(),
            None => nonce()?,
        },
        counter,
        native: native.map(dependency).transpose()?,
        frame,
    };
    let checksum = hash(&record)?;
    let revision = record.revision()?;
    let path = path(root, &record.frame.scope.key)?;
    let raw = serde_json::to_vec(&Envelope { record, checksum })?;
    anyhow::ensure!(raw.len() as u64 <= LIMIT, "window observation byte limit");
    let dir = path.parent().unwrap();
    std::fs::create_dir_all(dir)?;
    // Persist newly created directory entries as well as the observation file.
    for parent in [Path::new(root), dir.parent().unwrap(), dir] {
        std::fs::File::open(parent)?.sync_all()?;
    }
    let tmp = path.with_extension("tmp");
    let mut file = std::fs::OpenOptions::new()
        .create(true)
        .truncate(true)
        .write(true)
        .open(&tmp)?;
    file.write_all(&raw)?;
    file.sync_all()?;
    std::fs::rename(tmp, &path)?;
    std::fs::File::open(dir)?.sync_all()?;
    Ok(revision)
}
