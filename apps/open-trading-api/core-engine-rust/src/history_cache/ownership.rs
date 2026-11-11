//! LIVE4-R1: serialize one cache identity, not every provider request.
use super::*;
use std::{
    path::PathBuf,
    sync::{Mutex, Weak},
    time::{Duration, Instant},
};

// Available only while the existing coordinate owner permit is held.
tokio::task_local! { pub(super) static CACHE_ROOT: (String, Key); }

type Owner = tokio::sync::Mutex<()>;
static OWNERS: LazyLock<Mutex<BTreeMap<PathBuf, Weak<Owner>>>> =
    LazyLock::new(|| Mutex::new(BTreeMap::new()));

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

pub(super) struct TimedProvider<'a, P> {
    inner: &'a mut P,
    pub elapsed: Duration,
}
impl<'a, P> TimedProvider<'a, P> {
    pub fn new(inner: &'a mut P) -> Self {
        Self {
            inner,
            elapsed: Duration::ZERO,
        }
    }
}
impl<P: provider::Provider + Send> provider::Provider for TimedProvider<'_, P> {
    async fn fetch_tail(&mut self, r: &Request, calls: &mut usize, since: i64) -> std::result::Result<provider::Batch, provider::Failure> {
        let start = Instant::now();
        let result = self.inner.fetch_tail(r, calls, since).await;
        self.elapsed += start.elapsed();
        result
    }
    fn deadline(&self) -> Option<tokio::time::Instant> {
        self.inner.deadline()
    }
    async fn fetch(
        &mut self,
        r: &Request,
        calls: &mut usize,
    ) -> std::result::Result<provider::Batch, provider::Failure> {
        let start = Instant::now();
        let result = self.inner.fetch(r, calls).await;
        self.elapsed += start.elapsed();
        result
    }
}
