//! Durable atomic writes and progress files for WTS persistence.

use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::atomic::Ordering;

use anyhow::{Context, Result};

/// Tmp sibling used by [`write_atomic`]: `005930.csv` → `005930.csv.tmp`
/// (matches the pre-extraction `with_extension("csv.tmp")` naming exactly).
fn tmp_path(path: &Path) -> PathBuf {
    match path.extension().and_then(|e| e.to_str()) {
        Some(ext) => path.with_extension(format!("{ext}.tmp")),
        None => path.with_extension("tmp"),
    }
}

/// Write-then-rename so a crash mid-write can never leave a truncated file
/// behind a progress entry that says the symbol is completed. Creates parent
/// directories as needed.
pub fn write_atomic(path: &Path, contents: &str) -> Result<()> {
    create_parent(path)?;
    let tmp = tmp_path(path).with_extension(format!(
        "{}-{}.tmp",
        std::process::id(),
        ATOMIC_WRITE_SEQUENCE.fetch_add(1, Ordering::Relaxed)
    ));
    let mut file =
        std::fs::File::create(&tmp).with_context(|| format!("create {}", tmp.display()))?;
    file.write_all(contents.as_bytes())
        .with_context(|| format!("write {}", tmp.display()))?;
    file.sync_all()
        .with_context(|| format!("fsync {}", tmp.display()))?;
    std::fs::rename(&tmp, path)
        .with_context(|| format!("rename {} -> {}", tmp.display(), path.display()))?;
    sync_parent(path)?;
    Ok(())
}

static ATOMIC_WRITE_SEQUENCE: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);

/// Sync each newly created ancestor before a file can depend on its existence.
pub fn create_parent(path: &Path) -> Result<()> {
    if let Some(parent) = path.parent().filter(|p| !p.as_os_str().is_empty()) {
        if !parent.exists() {
            create_parent(parent)?;
            std::fs::create_dir_all(parent)?;
            sync_parent(parent)?;
        }
    }
    Ok(())
}

/// Persist the directory entry of a newly published file.
pub fn sync_parent(path: &Path) -> Result<()> {
    let parent = path
        .parent()
        .filter(|p| !p.as_os_str().is_empty())
        .unwrap_or(Path::new("."));
    std::fs::File::open(parent)?
        .sync_all()
        .with_context(|| format!("fsync directory {}", parent.display()))
}

/// Read a `_progress.json`-style checkpoint; any missing/unparseable file falls
/// back to `Default` (both stores' historical behavior — a wiped checkpoint just
/// re-crawls, it never crashes the run).
pub fn load_progress_json<T: serde::de::DeserializeOwned + Default>(path: &Path) -> T {
    std::fs::read_to_string(path)
        .ok()
        .and_then(|t| serde_json::from_str(&t).ok())
        .unwrap_or_default()
}

/// Persist a checkpoint. Upgraded (2026-07-25) to the same write-then-rename the
/// CSV stores use: both stores previously wrote `_progress.json` with a plain
/// `fs::write`, so a crash mid-write left a torn file that `load_progress_json`
/// silently reads as `Default` — wiping every `completed` checkpoint. Errors are
/// swallowed exactly as before (progress persistence is best-effort).
pub fn save_progress_json<T: serde::Serialize>(path: &Path, value: &T) {
    if let Ok(text) = serde_json::to_string(value) {
        let _ = write_atomic(path, &text);
    }
}

/// Test-only, fixture-root scoped record of calls that try to start a worker.
/// Recording before a process-wide exclusion check also catches a bad handler
/// call when another parallel test happens to hold that exclusion flag.
#[cfg(test)]
mod worker_start_spy {
    use std::collections::{BTreeMap, HashMap};
    use std::sync::{Arc, Mutex, OnceLock};

    type Counts = Arc<Mutex<BTreeMap<&'static str, usize>>>;
    static WATCHES: OnceLock<Mutex<HashMap<String, Counts>>> = OnceLock::new();

    fn watches() -> &'static Mutex<HashMap<String, Counts>> {
        WATCHES.get_or_init(|| Mutex::new(HashMap::new()))
    }

    pub(crate) struct WorkerStartSpy {
        root: String,
        counts: Counts,
    }

    impl WorkerStartSpy {
        pub(crate) fn snapshot(&self) -> BTreeMap<&'static str, usize> {
            self.counts.lock().unwrap().clone()
        }
    }

    impl Drop for WorkerStartSpy {
        fn drop(&mut self) {
            watches().lock().unwrap().remove(&self.root);
        }
    }

    pub(crate) fn watch(root: &str) -> WorkerStartSpy {
        let counts = Arc::new(Mutex::new(BTreeMap::new()));
        assert!(
            watches()
                .lock()
                .unwrap()
                .insert(root.to_owned(), counts.clone())
                .is_none(),
            "duplicate worker spy fixture root: {root}"
        );
        WorkerStartSpy {
            root: root.to_owned(),
            counts,
        }
    }

    pub(crate) fn record(root: &str, kind: &'static str) {
        if let Some(counts) = watches().lock().unwrap().get(root) {
            *counts.lock().unwrap().entry(kind).or_default() += 1;
        }
    }
}

#[cfg(test)]
pub(crate) use worker_start_spy::WorkerStartSpy;

#[cfg(test)]
pub(crate) fn test_watch_worker_starts(root: &str) -> WorkerStartSpy {
    worker_start_spy::watch(root)
}

#[cfg(test)]
pub(crate) fn test_record_worker_start(root: &str, kind: &'static str) {
    worker_start_spy::record(root, kind);
}

/// Parse "HH:MM" (KST) → (hour, minute), falling back to `default` on any
/// malformed input. Shared by the stores' daily schedulers (only the default
/// fire time differs per store).
pub fn parse_hhmm_or(s: &str, default: (u32, u32)) -> (u32, u32) {
    match s.split_once(':') {
        Some((h, m)) => match (h.trim().parse::<u32>(), m.trim().parse::<u32>()) {
            (Ok(h), Ok(m)) if h < 24 && m < 60 => (h, m),
            _ => default,
        },
        None => default,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde::{Deserialize, Serialize};

    #[derive(Default, Serialize, Deserialize, PartialEq, Debug)]
    struct DemoProgress {
        done: usize,
        completed: Vec<String>,
    }

    #[test]
    fn progress_roundtrips_and_falls_back_to_default() {
        let dir = std::env::temp_dir().join(format!("bfu-progress-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let path = dir.join("store").join("_progress.json");
        // Missing file → Default.
        assert_eq!(
            load_progress_json::<DemoProgress>(&path),
            DemoProgress::default()
        );
        // Save (creates parents) → load returns the same value.
        let p = DemoProgress {
            done: 3,
            completed: vec!["krx:005930".into()],
        };
        save_progress_json(&path, &p);
        assert_eq!(load_progress_json::<DemoProgress>(&path), p);
        // No stray tmp file remains after the rename.
        assert!(!tmp_path(&path).exists());
        // Corrupt file → Default (never a crash).
        std::fs::write(&path, "{ torn").unwrap();
        assert_eq!(
            load_progress_json::<DemoProgress>(&path),
            DemoProgress::default()
        );
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn write_atomic_creates_parents_and_replaces_content() {
        let dir = std::env::temp_dir().join(format!("bfu-atomic-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let path = dir.join("krx").join("005930.csv");
        write_atomic(&path, "1,2\n").unwrap();
        assert_eq!(std::fs::read_to_string(&path).unwrap(), "1,2\n");
        write_atomic(&path, "3,4\n").unwrap();
        assert_eq!(std::fs::read_to_string(&path).unwrap(), "3,4\n");
        // Tmp naming matches the historical "<name>.csv.tmp" shape.
        assert_eq!(
            tmp_path(&path).file_name().and_then(|n| n.to_str()),
            Some("005930.csv.tmp")
        );
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn parse_hhmm_or_uses_caller_default() {
        assert_eq!(parse_hhmm_or("20:30", (16, 10)), (20, 30));
        assert_eq!(parse_hhmm_or("bad", (16, 40)), (16, 40));
        assert_eq!(parse_hhmm_or("99:99", (16, 10)), (16, 10));
        assert_eq!(parse_hhmm_or("", (7, 5)), (7, 5));
    }
}
