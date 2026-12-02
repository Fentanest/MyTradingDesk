//! LIVE4-R1: serialize one cache identity, not every provider request.
use super::*;
use std::{
    collections::BTreeSet,
    fs::{self, File, OpenOptions},
    io::Write,
    os::fd::AsRawFd,
    os::unix::fs::OpenOptionsExt,
    path::PathBuf,
    sync::{
        atomic::{AtomicU64, Ordering},
        Mutex, Weak,
    },
    time::{Duration, Instant},
};

// Available only while the existing coordinate owner permit is held.
tokio::task_local! { pub(super) static CACHE_ROOT: (String, Key); }

type Owner = tokio::sync::Mutex<()>;
static OWNERS: LazyLock<Mutex<BTreeMap<PathBuf, Weak<Owner>>>> =
    LazyLock::new(|| Mutex::new(BTreeMap::new()));

type RootEpochMap = BTreeMap<PathBuf, (u64, Arc<AtomicU64>)>;

// Process-lifetime (core_epoch, serial_counter) per canonical data_root.
// Kept outside Weak<Owner> so dropping and recreating a coordinate owner never
// resets serials within the same boot.
static ROOT_EPOCHS: LazyLock<Mutex<RootEpochMap>> =
    LazyLock::new(|| Mutex::new(BTreeMap::new()));
static EPOCH_RESERVE_LOCK: LazyLock<Mutex<()>> = LazyLock::new(|| Mutex::new(()));
static LOGGED_EPOCH_FAILURES: LazyLock<Mutex<BTreeSet<PathBuf>>> =
    LazyLock::new(|| Mutex::new(BTreeSet::new()));
static EPOCH_TMP_SEQ: AtomicU64 = AtomicU64::new(0);

pub(crate) fn log_epoch_reservation_failure_once(root: &str, context: &str, err: &anyhow::Error) -> bool {
    let path = fs::canonicalize(root).unwrap_or_else(|_| PathBuf::from(root));
    let first = LOGGED_EPOCH_FAILURES
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .insert(path);
    if first {
        tracing::error!(
            data_root = root,
            context,
            %err,
            "failed to reserve history observation epoch; history observation revisions unavailable"
        );
    }
    first
}

fn lock_file_exclusive(lock: &File) -> std::io::Result<()> {
    loop {
        // SAFETY: valid owned fd; flock holds no pointers and unlocks on file close.
        let rc = unsafe { libc::flock(lock.as_raw_fd(), libc::LOCK_EX) };
        if rc == 0 {
            return Ok(());
        }
        let err = std::io::Error::last_os_error();
        if err.kind() != std::io::ErrorKind::Interrupted {
            return Err(err);
        }
    }
}

/// Atomically reserve and persist a strictly greater monotonic boot epoch for
/// `root` once per process. Fails closed on missing root or corrupt epoch file
/// instead of reissuing from 0.
pub(crate) fn reserve_observation_epoch(root: &str) -> Result<u64> {
    let root_path = Path::new(root);
    if !root_path.is_dir() {
        bail!("observation epoch root does not exist: {root}");
    }
    let canonical = fs::canonicalize(root_path)?;
    {
        let cache = ROOT_EPOCHS.lock().unwrap_or_else(|e| e.into_inner());
        if let Some((epoch, _)) = cache.get(&canonical) {
            return Ok(*epoch);
        }
    }
    let _reserve_guard = EPOCH_RESERVE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
    {
        let cache = ROOT_EPOCHS.lock().unwrap_or_else(|e| e.into_inner());
        if let Some((epoch, _)) = cache.get(&canonical) {
            return Ok(*epoch);
        }
    }
    let lock = OpenOptions::new()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .mode(0o600)
        .open(canonical.join(".observation-epoch.lock"))?;
    lock_file_exclusive(&lock)?;

    let epoch_path = canonical.join(".observation-epoch");
    let previous = match fs::read_to_string(&epoch_path) {
        Ok(raw) => {
            let trimmed = raw.trim();
            let parsed = trimmed
                .parse::<u64>()
                .map_err(|_| anyhow::anyhow!("corrupt observation epoch record"))?;
            if parsed == 0 {
                bail!("corrupt observation epoch record: zero");
            }
            parsed
        }
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => 0,
        Err(e) => return Err(e.into()),
    };
    let next = previous
        .checked_add(1)
        .ok_or_else(|| anyhow::anyhow!("observation epoch overflow"))?;

    let seq = EPOCH_TMP_SEQ.fetch_add(1, Ordering::Relaxed);
    let tmp = canonical.join(format!(".observation-epoch.{}.{}.tmp", std::process::id(), seq));
    let write_res = (|| -> Result<()> {
        let mut f = OpenOptions::new()
            .create_new(true)
            .write(true)
            .mode(0o600)
            .open(&tmp)?;
        f.write_all(format!("{next}\n").as_bytes())?;
        f.sync_all()?;
        fs::rename(&tmp, &epoch_path)?;
        File::open(&canonical)?.sync_all()?;
        Ok(())
    })();
    if let Err(err) = write_res {
        let _ = fs::remove_file(&tmp);
        return Err(err);
    }

    let mut cache = ROOT_EPOCHS.lock().unwrap_or_else(|e| e.into_inner());
    let mut logged = LOGGED_EPOCH_FAILURES.lock().unwrap_or_else(|e| e.into_inner());
    logged.remove(root_path);
    logged.remove(&canonical);
    cache.insert(canonical, (next, Arc::new(AtomicU64::new(0))));
    Ok(next)
}

/// Issue the next monotonic adoption revision for `root`. Must be called while
/// holding the coordinate owner permit, after required persistence succeeds.
pub(super) fn next_observation_revision(root: &str) -> Result<ObservationRevision> {
    let root_path = Path::new(root);
    if !root_path.is_dir() {
        bail!("observation epoch root does not exist: {root}");
    }
    let canonical = fs::canonicalize(root_path)?;
    let (epoch, counter) = {
        let cache = ROOT_EPOCHS.lock().unwrap_or_else(|e| e.into_inner());
        cache
            .get(&canonical)
            .map(|(e, c)| (*e, Arc::clone(c)))
    }
    .map_or_else(
        || -> Result<(u64, Arc<AtomicU64>)> {
            let _ = reserve_observation_epoch(root)?;
            let cache = ROOT_EPOCHS.lock().unwrap_or_else(|e| e.into_inner());
            cache
                .get(&canonical)
                .map(|(e, c)| (*e, Arc::clone(c)))
                .ok_or_else(|| anyhow::anyhow!("observation epoch cache missing after reserve"))
        },
        Ok,
    )?;
    let serial = counter.fetch_add(1, Ordering::SeqCst) + 1;
    Ok(ObservationRevision {
        core_epoch: epoch,
        serial,
    })
}

/// Simulate a core restart on `root` in unit tests by dropping its in-process
/// epoch/serial cache so the next call reserves epoch+1 from disk and restarts
/// serial at 1.
#[cfg(test)]
pub(super) fn reset_epoch_cache_for_test(root: &str) {
    let mut cache = ROOT_EPOCHS.lock().unwrap_or_else(|e| e.into_inner());
    let mut logged = LOGGED_EPOCH_FAILURES.lock().unwrap_or_else(|e| e.into_inner());
    logged.remove(Path::new(root));
    if let Ok(canonical) = fs::canonicalize(root) {
        cache.remove(&canonical);
        logged.remove(&canonical);
    }
}

pub(super) fn owner(root: &str, key: &Key) -> Result<Arc<Owner>> {
    let path = Path::new(root).join("history-cache").join(key.file_id()?);
    let mut owners = OWNERS.lock().unwrap_or_else(|e| e.into_inner());
    owners.retain(|_, v| v.strong_count() > 0);
    if let Some(owner) = owners.get(&path).and_then(Weak::upgrade) {
        return Ok(owner);
    }
    let owner = Arc::new(Owner::new(()));
    owners.insert(path, Arc::downgrade(&owner));
    Ok(owner)
}

pub(super) const WAIT_EXPIRED: &str = "history_owner_wait_expired";
pub(super) const STORAGE_CHANGED: &str = "history_cache_changed_during_acquisition";

#[derive(Clone, Copy, PartialEq, Eq)]
pub(super) enum Phase { Processing, OwnerWait, Provider, Idle }

pub(super) struct Timing(Mutex<(Phase, Instant, [Duration; 4])>);
impl Default for Timing {
    fn default() -> Self {
        Self(Mutex::new((Phase::Processing, Instant::now(), [Duration::ZERO; 4])))
    }
}
impl Timing {
    pub(super) fn phase(&self) -> Phase { self.0.lock().unwrap().0 }

    pub(super) fn durations(&self) -> [Duration; 4] {
        let t = self.0.lock().unwrap();
        let mut durations = t.2;
        durations[t.0 as usize] += t.1.elapsed();
        durations
    }

    fn switch(&self, phase: Phase) -> Phase {
        let mut t = self.0.lock().unwrap();
        let previous = t.0;
        let now = Instant::now();
        let elapsed = now - t.1;
        t.2[previous as usize] += elapsed;
        t.0 = phase;
        t.1 = now;
        previous
    }

    pub(super) fn enter(&self, phase: Phase) -> PhaseGuard<'_> {
        PhaseGuard(self, self.switch(phase))
    }

    pub(super) fn log(&self, request: &Request, calls: usize, ok: bool) {
        let [processing, owner_wait, provider, idle] = self.durations();
        let total = processing + owner_wait + provider + idle;
        if total >= Duration::from_secs(1) {
            tracing::info!(symbol = %request.key.symbol, axis = %request.key.axis,
                timeframe = %request.key.timeframe, as_of = %request.as_of,
                owner_wait_ms = owner_wait.as_millis() as u64, provider_ms = provider.as_millis() as u64,
                idle_ms = idle.as_millis() as u64, processing_ms = processing.as_millis() as u64,
                total_ms = total.as_millis() as u64, provider_calls = calls,
                ok, "history_cache request timing");
        }
    }
}

pub(super) struct PhaseGuard<'a>(&'a Timing, Phase);
impl Drop for PhaseGuard<'_> {
    fn drop(&mut self) { self.0.switch(self.1); }
}

pub(super) struct Lease {
    owner: Arc<Owner>,
    permit: Mutex<Option<tokio::sync::OwnedMutexGuard<()>>>,
    pub timing: Arc<Timing>,
    interleaved: Mutex<Option<BTreeSet<i64>>>,
    invalid: std::sync::atomic::AtomicBool,
}

tokio::task_local! {
    pub(super) static LEASE: Arc<Lease>;
    pub(super) static DISPLAY_TIMING: Arc<Timing>;
}

impl Lease {
    pub(super) fn new(owner: Arc<Owner>, timing: Arc<Timing>) -> Self {
        Self {
            owner, timing, permit: Mutex::new(None), interleaved: Mutex::new(None),
            invalid: std::sync::atomic::AtomicBool::new(false),
        }
    }

    pub(super) async fn acquire(&self, deadline: Option<tokio::time::Instant>) -> Result<()> {
        let _wait = self.timing.enter(Phase::OwnerWait);
        let lock = self.owner.clone().lock_owned();
        let permit = match deadline {
            Some(end) => tokio::time::timeout_at(end, lock).await.context(WAIT_EXPIRED)?,
            None => lock.await,
        };
        *self.permit.lock().unwrap() = Some(permit);
        Ok(())
    }

    pub(super) fn release(&self) { self.permit.lock().unwrap().take(); }

    pub(super) fn validate_resume(
        &self, root: &str, r: &Request, batch: &provider::Batch, durable: bool, before: StorageVersion,
    ) -> Result<()> {
        // Fail publication until the previously checkpointed span is accounted for.
        self.invalid.store(true, Ordering::Relaxed);
        if storage_version(root, &r.key)? == before {
            self.invalid.store(false, Ordering::Relaxed);
            return Ok(());
        }
        anyhow::ensure!(durable && r.key.timeframe == "1m", STORAGE_CHANGED);
        let stored = segments::load_window(root, &r.key, r.from, r.to, false)?.context(STORAGE_CHANGED)?;
        anyhow::ensure!(stored.missing.is_empty(), STORAGE_CHANGED);
        let mut interleaved = self.interleaved.lock().unwrap();
        let protected = interleaved.get_or_insert_with(BTreeSet::new);
        for (&ts, row) in &batch.bars {
            if !provider::in_minute_window(r, ts) { continue; }
            let i = stored.saved.bars.binary_search_by_key(&ts, |c| c.ts)
                .map_err(|_| anyhow::anyhow!(STORAGE_CHANGED))?;
            if stored.saved.bars[i] != *row || stored.saved.received_at.get(&ts) > batch.row_received.get(&ts) {
                protected.insert(ts);
            }
        }
        self.invalid.store(false, Ordering::Relaxed);
        Ok(())
    }
}

type StorageVersion = (Option<String>, Option<(u64, i64, i64)>);

pub(super) fn storage_version(root: &str, key: &Key) -> Result<StorageVersion> {
    use std::os::unix::fs::MetadataExt;
    let native = if key.timeframe == "1m" { segments::observation_id(root, key)? } else { None };
    let path = Path::new(root).join("history-cache").join(format!("{}.json", key.file_id()?));
    let legacy = match std::fs::metadata(path) {
        Ok(m) => Some((m.ino(), m.ctime(), m.ctime_nsec())),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => None,
        Err(e) => return Err(e.into()),
    };
    Ok((native, legacy))
}

pub(super) fn check_publication(replacing: bool) -> Result<()> {
    LEASE.try_with(|lease| {
        anyhow::ensure!(lease.permit.lock().unwrap().is_some(), WAIT_EXPIRED);
        anyhow::ensure!(!lease.invalid.load(Ordering::Relaxed)
            && (!replacing || lease.interleaved.lock().unwrap().is_none()), STORAGE_CHANGED);
        Ok(())
    }).unwrap_or(Ok(()))
}

pub(super) fn protect_interleaved(write: &mut provider::Batch) {
    let _ = LEASE.try_with(|lease| {
        if let Some(protected) = lease.interleaved.lock().unwrap().as_ref() {
            write.bars.retain(|ts, _| !protected.contains(ts));
            write.row_received.retain(|ts, _| !protected.contains(ts));
        }
    });
}

pub(super) struct TimedProvider<'a, P> {
    inner: &'a mut P,
    timing: &'a Timing,
}
impl<'a, P> TimedProvider<'a, P> {
    pub fn new(inner: &'a mut P, timing: &'a Timing) -> Self { Self { inner, timing } }
}
impl<P: provider::Provider + Send> provider::Provider for TimedProvider<'_, P> {
    async fn fetch_tail(&mut self, r: &Request, calls: &mut usize, since: i64) -> std::result::Result<provider::Batch, provider::Failure> {
        let _provider = self.timing.enter(Phase::Provider);
        self.inner.fetch_tail(r, calls, since).await
    }
    fn deadline(&self) -> Option<tokio::time::Instant> {
        self.inner.deadline()
    }
    async fn fetch(
        &mut self,
        r: &Request,
        calls: &mut usize,
    ) -> std::result::Result<provider::Batch, provider::Failure> {
        let _provider = self.timing.enter(Phase::Provider);
        self.inner.fetch(r, calls).await
    }
}
