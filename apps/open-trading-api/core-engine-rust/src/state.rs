//! WTS state and clients. Acquire the process state lock before opening persistence.

use std::path::Path;

use crate::candle::CandleStore;
use crate::kis_auth::AuthManager;
use crate::kis_config::KisConfig;
use crate::watch_bot::WatchBotManager;
use crate::ws::RealtimeHub;

pub struct EngineState {
    /// Per-stock historical candle cache used by strategy evaluation.
    pub candles: CandleStore,
    /// Per-symbol fundamentals cache (테마 E §1.5 Layer1), refreshed at most once
    /// per KST day from context-service for `fund.*` value/quality screens.
    pub fundamentals: crate::fundamentals::FundamentalsStore,
    /// HTTP client reused for outbound KIS REST calls.
    pub http: reqwest::Client,
    /// KIS auth manager (token cache, credentials loader).
    pub auth: Option<AuthManager>,
    /// LS OpenAPI market-data client; ordinary market data never falls back to KIS.
    pub ls_auth: Option<crate::ls_rest::LsAuth>,
    /// Core-private filesystem root mounted by docker-compose (`CORE_ENGINE_DATA_DIR` -> `/app/data`).
    pub data_root: String,
    /// Internal API gateway base URL used by background runtimes for holdings/pending lookups.
    pub gateway_internal_url: String,
    /// Context-service base URL for shared DB-backed chart/reference caches.
    pub context_service_url: String,
    /// Shared real-time subscription hub for WS fanout/dedupe.
    pub realtime_hub: RealtimeHub,
    /// Auto-trading watch-bot runtime, persistence, and task registry.
    pub watch_bot: WatchBotManager,
}

impl EngineState {
    pub fn new_with_state_owner() -> anyhow::Result<(Self, std::fs::File)> {
        let data_root = std::path::absolute(default_data_root())?
            .to_str()
            .ok_or_else(|| anyhow::anyhow!("nonUTF8 data root"))?
            .to_owned();
        let owner = acquire_state_owner(Path::new(&data_root))?;
        if let Err(err) = crate::history_cache::reserve_observation_epoch(&data_root) {
            tracing::error!(
                data_root = %data_root,
                %err,
                "failed to reserve history observation epoch at startup; history observation revisions unavailable"
            );
        }
        let http = reqwest::Client::builder()
            .timeout(std::time::Duration::from_secs(15))
            .build()
            .expect("reqwest client");

        let auth = match KisConfig::load() {
            Ok(cfg) => Some(AuthManager::new_with_cache_dir(
                cfg,
                http.clone(),
                Path::new(&data_root).join("kis-runtime-tokens"),
            )),
            Err(e) => {
                tracing::warn!("KisConfig::load failed: {e} — order endpoints will return error");
                None
            }
        };

        let ls_auth = crate::ls_rest::LsAuth::from_env(http.clone());
        if ls_auth.is_some() {
            tracing::info!("LS OpenAPI candle source enabled (t8410, adjusted)");
        }

        Ok((
            Self {
                candles: CandleStore::new(),
                fundamentals: crate::fundamentals::FundamentalsStore::new(),
                http,
                auth,
                ls_auth,
                data_root,
                gateway_internal_url: default_gateway_internal_url(),
                context_service_url: default_context_service_url(),
                realtime_hub: RealtimeHub::new(),
                watch_bot: WatchBotManager::default(),
            },
            owner,
        ))
    }
}

fn default_data_root() -> String {
    if let Ok(value) = std::env::var("DATA_ROOT") {
        if !value.trim().is_empty() {
            return value;
        }
    }

    if open_state_root(Path::new("/app/data")).is_ok() {
        return "/app/data".to_string();
    }

    // Local services share the open-trading-api state root.
    if Path::new("api-gateway-go/go.mod").exists() {
        return ".data".to_string();
    }
    if Path::new("../api-gateway-go/go.mod").exists() {
        return "../.data".to_string();
    }
    ".data".to_string()
}

fn default_gateway_internal_url() -> String {
    if let Ok(value) = std::env::var("API_GATEWAY_INTERNAL_URL") {
        if !value.trim().is_empty() {
            return value;
        }
    }
    "http://api-gateway:2997".to_string()
}

fn default_context_service_url() -> String {
    if let Ok(value) = std::env::var("CONTEXT_SERVICE_URL") {
        if !value.trim().is_empty() {
            return value;
        }
    }
    "http://context-service:8003".to_string()
}

// Preserve no-follow traversal of every DATA_ROOT component, including parents.
// The lock belongs to WTS state only and is never replaced or unlinked.
fn open_state_root(path: &Path) -> std::io::Result<std::fs::File> {
    use std::os::fd::{AsRawFd, FromRawFd};
    use std::path::Component;
    if !path.is_absolute() {
        return Err(std::io::Error::other("data root must be absolute"));
    }
    let mut dir = std::fs::File::open("/")?;
    for component in path.components() {
        let name = match component {
            Component::RootDir => continue,
            Component::ParentDir => "..",
            Component::Normal(name) => name
                .to_str()
                .ok_or_else(|| std::io::Error::other("nonUTF8 root"))?,
            _ => return Err(std::io::Error::other("non-normal root")),
        };
        let name = std::ffi::CString::new(name)?;
        if unsafe { libc::mkdirat(dir.as_raw_fd(), name.as_ptr(), 0o700) } < 0 {
            let error = std::io::Error::last_os_error();
            if error.kind() != std::io::ErrorKind::AlreadyExists {
                return Err(error);
            }
        }
        let fd = unsafe {
            libc::openat(
                dir.as_raw_fd(),
                name.as_ptr(),
                libc::O_RDONLY | libc::O_DIRECTORY | libc::O_NOFOLLOW | libc::O_CLOEXEC,
            )
        };
        if fd < 0 {
            return Err(std::io::Error::last_os_error());
        }
        dir = unsafe { std::fs::File::from_raw_fd(fd) };
    }
    Ok(dir)
}

fn acquire_state_owner(path: &Path) -> std::io::Result<std::fs::File> {
    use std::os::{
        fd::{AsRawFd, FromRawFd},
        unix::fs::MetadataExt,
    };
    let root = open_state_root(path)?;
    let fd = unsafe {
        libc::openat(
            root.as_raw_fd(),
            c"WTS-STATE.lock".as_ptr(),
            libc::O_RDWR | libc::O_CREAT | libc::O_NOFOLLOW | libc::O_NONBLOCK | libc::O_CLOEXEC,
            0o600,
        )
    };
    if fd < 0 {
        return Err(std::io::Error::last_os_error());
    }
    let lock = unsafe { std::fs::File::from_raw_fd(fd) };
    let metadata = lock.metadata()?;
    if !metadata.is_file() || metadata.uid() != unsafe { libc::geteuid() } || metadata.nlink() != 1
    {
        return Err(std::io::Error::other(
            "WTS lock requires regular file/effective uid/nlink=1",
        ));
    }
    if unsafe { libc::flock(lock.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) } < 0 {
        return Err(std::io::Error::last_os_error());
    }
    Ok(lock)
}

// Tests construct isolated clients without credentials or persistent startup.
#[cfg(test)]
impl Default for EngineState {
    fn default() -> Self {
        Self {
            candles: CandleStore::new(),
            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: None,
            data_root: String::new(),
            gateway_internal_url: default_gateway_internal_url(),
            context_service_url: default_context_service_url(),
            realtime_hub: RealtimeHub::new(),
            watch_bot: WatchBotManager::default(),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn state_owner_excludes_second_open_and_rejects_links() {
        let root = std::env::temp_dir().join(format!("p4b-owner-{}", std::process::id()));
        std::fs::create_dir_all(&root).unwrap();
        let state = root.join("state");
        let first = acquire_state_owner(&state).unwrap();
        assert!(acquire_state_owner(&state).is_err());
        drop(first);
        drop(acquire_state_owner(&state).unwrap());
        std::os::unix::fs::symlink(&state, root.join("alias")).unwrap();
        assert!(acquire_state_owner(&root.join("alias/../other")).is_err());
        let other = root.join("other");
        std::fs::create_dir_all(&other).unwrap();
        std::fs::hard_link(state.join("WTS-STATE.lock"), other.join("WTS-STATE.lock")).unwrap();
        assert!(acquire_state_owner(&other).is_err());
        std::fs::remove_dir_all(root).unwrap();
    }
}
