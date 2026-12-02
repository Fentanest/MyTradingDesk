//! KIS access-token cache shared across the engine.
//!
//! Each KIS app key/sec pair issues a token valid for ~24h. We cache per-mode
//! to avoid hammering /oauth2/tokenP. Token refresh is done under a Mutex so
//! parallel order requests don't race.

use std::collections::HashMap;
use std::fs::{self, File, OpenOptions};
use std::io::Write;
use std::os::unix::fs::{OpenOptionsExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::sync::Mutex;

use anyhow::{anyhow, Context, Result};
use chrono::{DateTime, Duration, Utc};
use serde::{Deserialize, Serialize};

use crate::kis_config::KisConfig;
use crate::kis_rest::{Credentials, Mode};
use crate::observability;

#[derive(Debug, Clone)]
struct CachedToken {
    token: String,
    expires_at: DateTime<Utc>,
}

const TOKEN_CACHE_VERSION: u8 = 1;

#[derive(Debug, Serialize, Deserialize)]
struct DiskTokenCache {
    version: u8,
    app_key_fingerprint: String,
    access_token: String,
    expires_at: DateTime<Utc>,
}

pub struct AuthManager {
    cfg: KisConfig,
    http: reqwest::Client,
    cache: Mutex<HashMap<Mode, CachedToken>>,
    refresh_lock: tokio::sync::Mutex<()>,
    cache_dir: Option<PathBuf>,
}

#[derive(Deserialize)]
struct TokenResponse {
    access_token: String,
    #[serde(default)]
    expires_in: u64,
}

impl AuthManager {
    pub fn new_with_cache_dir(cfg: KisConfig, http: reqwest::Client, cache_dir: PathBuf) -> Self {
        Self::build(cfg, http, Some(cache_dir))
    }

    fn build(cfg: KisConfig, http: reqwest::Client, cache_dir: Option<PathBuf>) -> Self {
        let mut cache = HashMap::new();
        if let (Some(dir), Some((app_key, _))) = (cache_dir.as_deref(), cfg.creds_for(Mode::Prod)) {
            if let Some(token) = read_disk_token(dir, Mode::Prod, &app_key) {
                cache.insert(Mode::Prod, token);
            }
        }
        Self {
            cfg,
            http,
            cache: Mutex::new(cache),
            refresh_lock: tokio::sync::Mutex::new(()),
            cache_dir,
        }
    }

    pub fn config(&self) -> &KisConfig {
        &self.cfg
    }

    /// Return a fresh access token for the requested mode. Refreshes from KIS
    /// when the cached entry is missing or near expiry.
    pub async fn token(&self, mode: Mode, origin: &str) -> Result<String> {
        self.token_at(mode, origin, &format!("{}/oauth2/tokenP", mode.rest_host()))
            .await
    }

    async fn token_at(&self, mode: Mode, origin: &str, url: &str) -> Result<String> {
        // Validate before consulting the cache: an existing execution token
        // must not turn an automatic market-data caller into an allowed path.
        crate::kis_rest::require_kis_execution_origin(origin)?;
        // Fast path: cached token
        {
            let g = self.cache.lock().unwrap();
            if let Some(t) = g.get(&mode) {
                if Utc::now() + Duration::minutes(10) < t.expires_at {
                    return Ok(t.token.clone());
                }
            }
        }
        // Only one refresh per process. The old std::Mutex guarded the map but was
        // released before await, so parallel misses could still issue duplicate
        // tokenP calls.
        let _refresh_guard = self.refresh_lock.lock().await;
        {
            let g = self.cache.lock().unwrap();
            if let Some(t) = g.get(&mode) {
                if token_is_fresh(t, Utc::now()) {
                    return Ok(t.token.clone());
                }
            }
        }
        // Slow path: issue a new token
        let (app_key, app_sec) = self.cfg.creds_for(mode).ok_or_else(|| {
            anyhow!(
                "missing KIS app_key/app_sec in environment for mode={:?}",
                mode
            )
        })?;
        let cache_dir = self
            .cache_dir
            .as_ref()
            .ok_or_else(|| anyhow!("tokenP reservation directory unavailable"))?;
        let dir = cache_dir
            .parent()
            .ok_or_else(|| anyhow!("invalid token cache directory"))?
            .join("shared/kis-token-issuance");
        let reservation_key = app_key.clone();
        let _issuance = tokio::task::spawn_blocking(move || {
            crate::kis_issuance::Reservation::acquire(&dir, &reservation_key)
        })
        .await??;
        let started_at = std::time::Instant::now();
        let resp = self
            .http
            .post(url)
            .json(&serde_json::json!({
                "grant_type": "client_credentials",
                "appkey": app_key,
                "appsecret": app_sec,
            }))
            .send()
            .await
            .context("tokenP request")?;
        let status = resp.status();
        let text = resp.text().await?;
        observability::record_call(
            origin,
            "prod",
            "POST",
            "auth",
            "oauth2/tokenP",
            status.as_u16(),
            observability::rt_cd_from_text(&text).as_deref(),
            started_at.elapsed(),
        );
        if !status.is_success() {
            anyhow::bail!("{}", token_failure_message(status, &text));
        }
        let tr: TokenResponse = serde_json::from_str(&text).context("parse tokenP response")?;
        let expires_at = Utc::now() + Duration::seconds(tr.expires_in as i64);
        let cached = CachedToken {
            token: tr.access_token.clone(),
            expires_at,
        };
        let mut g = self.cache.lock().unwrap();
        g.insert(mode, cached.clone());
        drop(g);
        if let (Some(cache_dir), Some((app_key, _))) =
            (self.cache_dir.as_deref(), self.cfg.creds_for(mode))
        {
            if let Err(err) = write_disk_token(cache_dir, mode, &app_key, &cached) {
                tracing::warn!("KIS runtime token cache write failed: {err}");
            }
        }
        Ok(tr.access_token)
    }

    /// Build a `Credentials` struct ready for `kis_rest::submit_order` etc.
    pub async fn credentials(&self, mode: Mode, origin: &str) -> Result<Credentials> {
        let (app_key, app_sec) = self
            .cfg
            .creds_for(mode)
            .ok_or_else(|| anyhow!("missing KIS credentials in environment for mode={:?}", mode))?;
        let token = self.token(mode, origin).await?;
        Ok(Credentials {
            app_key,
            app_sec,
            access_token: token,
        })
    }

    /// Invalidate cached tokens.
    #[cfg(test)]
    pub fn invalidate(&self, mode: Option<Mode>) {
        let mut g = self.cache.lock().unwrap();
        match mode {
            Some(m) => {
                g.remove(&m);
            }
            None => g.clear(),
        }
        drop(g);
        if let Some(cache_dir) = self.cache_dir.as_deref() {
            match mode {
                Some(selected) => remove_disk_token(cache_dir, selected),
                None => remove_disk_token(cache_dir, Mode::Prod),
            }
        }
    }
}

fn token_is_fresh(token: &CachedToken, now: DateTime<Utc>) -> bool {
    now + Duration::minutes(10) < token.expires_at
}

fn app_key_fingerprint(app_key: &str) -> String {
    crate::kis_issuance::fingerprint(app_key)
}

// Only accepts the pre-MK-4 local cache on upgrade; new writes and all shared
// reservations use SHA-256. Never use this legacy identity for a reservation.
fn legacy_app_key_fingerprint(app_key: &str) -> String {
    let mut hash = 0xcbf29ce484222325_u64;
    for byte in app_key.as_bytes() {
        hash ^= u64::from(*byte);
        hash = hash.wrapping_mul(0x100000001b3);
    }
    format!("{hash:016x}")
}

fn token_cache_path(cache_dir: &Path, _mode: Mode) -> PathBuf {
    cache_dir.join("core-engine-prod.json")
}

fn read_disk_token(cache_dir: &Path, mode: Mode, app_key: &str) -> Option<CachedToken> {
    let path = token_cache_path(cache_dir, mode);
    let payload = fs::read(&path).ok()?;
    let stored: DiskTokenCache = serde_json::from_slice(&payload).ok()?;
    if stored.version != TOKEN_CACHE_VERSION
        || (stored.app_key_fingerprint != app_key_fingerprint(app_key)
            && stored.app_key_fingerprint != legacy_app_key_fingerprint(app_key))
    {
        return None;
    }
    let cached = CachedToken {
        token: stored.access_token,
        expires_at: stored.expires_at,
    };
    if !token_is_fresh(&cached, Utc::now()) {
        return None;
    }
    let _ = fs::set_permissions(&path, fs::Permissions::from_mode(0o600));
    Some(cached)
}

fn write_disk_token(
    cache_dir: &Path,
    mode: Mode,
    app_key: &str,
    token: &CachedToken,
) -> Result<()> {
    fs::create_dir_all(cache_dir)?;
    fs::set_permissions(cache_dir, fs::Permissions::from_mode(0o700))?;
    let path = token_cache_path(cache_dir, mode);
    let tmp_path = cache_dir.join(format!(
        ".core-engine-token-{}-{}.tmp",
        std::process::id(),
        Utc::now().timestamp_nanos_opt().unwrap_or_default()
    ));
    let stored = DiskTokenCache {
        version: TOKEN_CACHE_VERSION,
        app_key_fingerprint: app_key_fingerprint(app_key),
        access_token: token.token.clone(),
        expires_at: token.expires_at,
    };
    let payload = serde_json::to_vec(&stored)?;
    let mut file = OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&tmp_path)?;
    let write_result = (|| -> Result<()> {
        file.write_all(&payload)?;
        file.sync_all()?;
        fs::rename(&tmp_path, &path)?;
        if let Ok(dir) = File::open(cache_dir) {
            let _ = dir.sync_all();
        }
        Ok(())
    })();
    if write_result.is_err() {
        let _ = fs::remove_file(&tmp_path);
    }
    write_result
}

#[cfg(test)]
fn remove_disk_token(cache_dir: &Path, mode: Mode) {
    let path = token_cache_path(cache_dir, mode);
    if let Err(err) = fs::remove_file(path) {
        if err.kind() != std::io::ErrorKind::NotFound {
            tracing::warn!("KIS runtime token cache removal failed: {err}");
        }
    }
}

/// tokenP failure message: HTTP status plus a short safe upstream code only.
/// The upstream body is never included (it can echo credentials/account data).
fn token_failure_message(status: reqwest::StatusCode, body: &str) -> String {
    let code = serde_json::from_str::<serde_json::Value>(body)
        .ok()
        .and_then(|v| {
            ["error_code", "msg_cd", "code"].iter().find_map(|k| {
                let c = v.get(*k)?.as_str()?;
                let ok = !c.is_empty()
                    && c.len() <= 64
                    && c.bytes()
                        .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-'));
                ok.then(|| c.to_string())
            })
        });
    match code {
        Some(c) => format!("tokenP failed status={} code={}", status.as_u16(), c),
        None => format!("tokenP failed status={}", status.as_u16()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    #[test]
    fn token_failure_message_never_includes_upstream_body() {
        let body = r#"{"error_code":"EGW00133","error_description":"secret-marker-xyz appsecret access_token CANO=12345678"}"#;
        let m = token_failure_message(reqwest::StatusCode::FORBIDDEN, body);
        assert_eq!(m, "tokenP failed status=403 code=EGW00133");
        for bad in ["secret-marker-xyz", "appsecret", "access_token", "CANO"] {
            assert!(!m.contains(bad), "{m}");
        }
        let m = token_failure_message(
            reqwest::StatusCode::INTERNAL_SERVER_ERROR,
            "<html>secret-marker-xyz appsecret</html>",
        );
        assert_eq!(m, "tokenP failed status=500");
        let m = token_failure_message(
            reqwest::StatusCode::FORBIDDEN,
            r#"{"error_code":"bad code secret-marker-xyz","msg_cd":"EGW00001"}"#,
        );
        assert_eq!(m, "tokenP failed status=403 code=EGW00001");
    }

    #[tokio::test]
    #[ignore = "invoked by Go cross-process mock with isolated paths"]
    async fn mk4_process_probe() {
        let Ok(root) = std::env::var("MK4_PROBE_ROOT") else {
            return;
        };
        let cfg = KisConfig {
            my_app: "mk4-shared".into(),
            my_sec: "synthetic".into(),
            ..KisConfig::default()
        };
        let manager = AuthManager::new_with_cache_dir(
            cfg,
            reqwest::Client::new(),
            PathBuf::from(&root).join("core-tokens"),
        );
        fs::write(std::env::var("MK4_PROBE_READY").unwrap(), b"ready").unwrap();
        let start = PathBuf::from(std::env::var("MK4_PROBE_START").unwrap());
        while !start.exists() {
            tokio::time::sleep(std::time::Duration::from_millis(1)).await;
        }
        let url = format!("{}/oauth2/tokenP", std::env::var("MK4_PROBE_URL").unwrap());
        let result = manager.token_at(Mode::Prod, "execution", &url).await;
        assert!(result.is_ok() || result.as_ref().unwrap_err().to_string().contains("tokenP"));
    }

    #[test]
    fn mk4_common_identity_reservation_restart_and_failure() {
        assert_eq!(
            app_key_fingerprint("abc"),
            "ba7816bf8f01cfea414140de5dae2223"
        );
        let dir = test_cache_dir("mk4-reservation");
        let lease = crate::kis_issuance::Reservation::acquire(&dir, "abc").unwrap();
        assert!(crate::kis_issuance::Reservation::acquire(&dir, "abc").is_err());
        drop(lease); // failure/cancellation also keeps the minute reservation
        assert!(crate::kis_issuance::Reservation::acquire(&dir, "abc").is_err());
        let other = crate::kis_issuance::Reservation::acquire(&dir, "other").unwrap();
        drop(other);
        let path = dir.join(format!("{}.json", app_key_fingerprint("abc")));
        fs::write(&path, b"broken").unwrap();
        assert!(crate::kis_issuance::Reservation::acquire(&dir, "abc").is_err());
        fs::remove_dir_all(dir).unwrap();
    }

    fn test_cache_dir(label: &str) -> PathBuf {
        std::env::temp_dir().join(format!(
            "mytradingdesk-kis-token-{label}-{}-{}",
            std::process::id(),
            Utc::now().timestamp_nanos_opt().unwrap_or_default()
        ))
    }

    #[test]
    fn disk_token_cache_restores_only_matching_fresh_app_slot() {
        let cache_dir = test_cache_dir("restore");
        let cached = CachedToken {
            token: "TOKEN-PERSISTED".to_string(),
            expires_at: Utc::now() + Duration::hours(2),
        };
        write_disk_token(&cache_dir, Mode::Prod, "prod-app", &cached).unwrap();

        let cfg = KisConfig {
            my_app: "prod-app".to_string(),
            my_sec: "prod-secret".to_string(),
            ..KisConfig::default()
        };
        let manager =
            AuthManager::new_with_cache_dir(cfg, reqwest::Client::new(), cache_dir.clone());
        let restored = manager.cache.lock().unwrap();
        assert_eq!(
            restored.get(&Mode::Prod).map(|token| token.token.as_str()),
            Some("TOKEN-PERSISTED")
        );
        drop(restored);

        let path = token_cache_path(&cache_dir, Mode::Prod);
        assert_eq!(
            fs::metadata(&path).unwrap().permissions().mode() & 0o777,
            0o600
        );
        let payload = fs::read_to_string(&path).unwrap();
        assert!(!payload.contains("prod-app"));
        assert!(!payload.contains("prod-secret"));

        let mismatch_cfg = KisConfig {
            my_app: "other-app".to_string(),
            my_sec: "prod-secret".to_string(),
            ..KisConfig::default()
        };
        let mismatch = AuthManager::new_with_cache_dir(
            mismatch_cfg,
            reqwest::Client::new(),
            cache_dir.clone(),
        );
        assert!(mismatch.cache.lock().unwrap().is_empty());

        manager.invalidate(Some(Mode::Prod));
        assert!(!path.exists());
        fs::remove_dir_all(cache_dir).unwrap();
    }

    #[test]
    fn expired_disk_token_is_not_restored() {
        let cache_dir = test_cache_dir("expired");
        let expired = CachedToken {
            token: "TOKEN-OLD".to_string(),
            expires_at: Utc::now() + Duration::minutes(5),
        };
        write_disk_token(&cache_dir, Mode::Prod, "prod-app", &expired).unwrap();
        let cfg = KisConfig {
            my_app: "prod-app".to_string(),
            my_sec: "prod-secret".to_string(),
            ..KisConfig::default()
        };

        let manager =
            AuthManager::new_with_cache_dir(cfg, reqwest::Client::new(), cache_dir.clone());

        assert!(manager.cache.lock().unwrap().is_empty());
        fs::remove_dir_all(cache_dir).unwrap();
    }
}
