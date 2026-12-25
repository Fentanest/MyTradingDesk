//! Small shared helpers.
//!
//! KST "today" date — consolidated from byte-identical per-module copies
//! (removed PostgreSQL candle-cache helper, main::ls_kst_today,
//! investor_flow_store::today_kst, candle_store::today_kst). KST is a fixed
//! +09:00 offset (no DST), so `Utc::now().with_timezone(+09:00).date_naive()`
//! and `(Utc::now() + 9h).date_naive()` are equivalent for every instant.
//! (UTC를 그대로 쓰면 KST 자정~09시 사이에 전일로 밀려 당일 데이터가 빠진다.)
//!
//! `kst_offset`은 이 고정 KST 존 생성만 맡는다. 미장 ET는 IANA
//! `America/New_York`와 DST가 필요한 별도 계약(`crate::us_session`)이므로 이
//! 헬퍼에 존 이름이나 임의 오프셋을 받게 합치지 않는다.

use std::io::Write;
use std::path::Path;
use std::sync::atomic::{AtomicU64, Ordering};

use chrono::{FixedOffset, NaiveDate, Utc};

/// KST fixed offset (+09:00) in seconds.
pub const KST_OFFSET_SECS: i64 = 9 * 3600;

/// KST fixed offset (+09:00).
pub fn kst_offset() -> FixedOffset {
    FixedOffset::east_opt(KST_OFFSET_SECS as i32).expect("KST fixed offset must be valid")
}

/// Today's calendar date in KST (fixed +09:00).
pub fn today_kst_date() -> NaiveDate {
    let kst = kst_offset();
    Utc::now().with_timezone(&kst).date_naive()
}

/// 지금(KST, 고정 +09:00)의 벽시계 시각. 날짜뿐 아니라 **시각**으로 판정해야 하는
/// 곳(정산 시각 경과 여부, 세션 창 안인가)이 같은 한 지점을 쓰게 한다.
pub fn now_kst_naive() -> chrono::NaiveDateTime {
    let kst = kst_offset();
    Utc::now().with_timezone(&kst).naive_local()
}

/// Today's KST date formatted as `YYYYMMDD`.
pub fn today_kst_yyyymmdd() -> String {
    today_kst_date().format("%Y%m%d").to_string()
}

/// Local wall-clock boundary on `date` at `seconds` past midnight in `tz`,
/// converted to UTC epoch seconds. Returns `None` for an invalid/ambiguous
/// local time or overflow.
pub fn local_epoch(
    date: chrono::NaiveDate,
    seconds: i64,
    tz: chrono_tz::Tz,
) -> Option<i64> {
    use chrono::TimeZone;
    let wall = date
        .and_hms_opt(0, 0, 0)?
        .checked_add_signed(chrono::Duration::seconds(seconds))?;
    tz.from_local_datetime(&wall)
        .single()
        .map(|value| value.timestamp())
}

/// UTC epoch seconds formatted as RFC3339 with second precision.
pub fn epoch_to_rfc3339(ts: i64) -> String {
    chrono::DateTime::from_timestamp(ts, 0)
        .map(|value| value.to_rfc3339_opts(chrono::SecondsFormat::Secs, false))
        .unwrap_or_default()
}

/// Parse a JSON string RFC3339 timestamp into UTC epoch seconds.
pub fn rfc3339_to_epoch(value: &serde_json::Value) -> Option<i64> {
    value
        .as_str()
        .and_then(|raw| chrono::DateTime::parse_from_rfc3339(raw).ok())
        .map(|at| at.timestamp())
}

/// Bounded exponential retry delay: `base_ms * 2^(attempt-1)` capped at
/// `max_ms`, scaled by `jitter_pct` percent.
pub fn exponential_jitter_delay(
    attempt: u32,
    base_ms: u64,
    max_ms: u64,
    jitter_pct: u64,
) -> std::time::Duration {
    let exponent = attempt.saturating_sub(1).min(5);
    let base = base_ms.saturating_mul(1u64 << exponent).min(max_ms);
    std::time::Duration::from_millis(base * jitter_pct / 100)
}

/// Default KIS order division (`ORD_DVSN`) used by shared request schemas.
pub(crate) fn default_dvsn() -> String {
    "00".to_string()
}

/// Default watch-bot/strategy signal timeframe.
pub(crate) fn default_signal_timeframe() -> String {
    "1d".to_string()
}

static ATOMIC_WRITE_SEQUENCE: AtomicU64 = AtomicU64::new(0);

/// One-time nonce per process boot: hex PID + 16-hex-digit nanoseconds since epoch.
/// Temp names use this so a crash leftover from an older boot (or another PID)
/// is distinguishable from an active writer's temp file.
pub(crate) fn process_nonce() -> &'static str {
    static PROCESS_NONCE: std::sync::OnceLock<String> = std::sync::OnceLock::new();
    PROCESS_NONCE.get_or_init(|| {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos() as u64)
            .unwrap_or(0);
        format!("{:x}-{:016x}", std::process::id(), nanos)
    })
}

/// Durable atomic byte write: unique temp sibling, fsync, rename, parent fsync.
pub fn write_atomic_bytes(path: &Path, bytes: &[u8]) -> anyhow::Result<()> {
    write_atomic_bytes_with(path, bytes, false)
}

/// Durable atomic byte write. With `private`, the temp file is created and
/// chmodded `0600` on Unix before it can be observed under its final name.
pub fn write_atomic_bytes_with(path: &Path, bytes: &[u8], private: bool) -> anyhow::Result<()> {
    write_atomic_bytes_impl(path, bytes, private, None)
}

/// Same as [`write_atomic_bytes`] with an explicit file mtime preserved before
/// the rename and fsync (history-cache observation clock).
pub(crate) fn write_atomic_bytes_modified(
    path: &Path,
    bytes: &[u8],
    modified: Option<std::time::SystemTime>,
) -> anyhow::Result<()> {
    write_atomic_bytes_impl(path, bytes, false, modified)
}

fn write_atomic_bytes_impl(
    path: &Path,
    bytes: &[u8],
    private: bool,
    modified: Option<std::time::SystemTime>,
) -> anyhow::Result<()> {
    use anyhow::Context;

    crate::backfill_util::create_parent(path)?;
    let name = path.file_name().and_then(|n| n.to_str()).unwrap_or("atomic");
    let seq = ATOMIC_WRITE_SEQUENCE.fetch_add(1, Ordering::Relaxed);
    let tmp = path.with_file_name(format!(".{name}.tmp-{}-{seq}", process_nonce()));
    let result = (|| -> anyhow::Result<()> {
        let mut options = std::fs::OpenOptions::new();
        options.write(true).create_new(true);
        #[cfg(unix)]
        if private {
            use std::os::unix::fs::OpenOptionsExt;
            options.mode(0o600);
        }
        let mut file = options
            .open(&tmp)
            .with_context(|| format!("create {}", tmp.display()))?;
        #[cfg(unix)]
        if private {
            use std::os::unix::fs::PermissionsExt;
            file.set_permissions(std::fs::Permissions::from_mode(0o600))
                .with_context(|| format!("chmod 0600 {}", tmp.display()))?;
        }
        file.write_all(bytes)
            .with_context(|| format!("write {}", tmp.display()))?;
        if let Some(modified) = modified {
            file.set_modified(modified)
                .with_context(|| format!("set modified {}", tmp.display()))?;
        }
        file.sync_all()
            .with_context(|| format!("fsync {}", tmp.display()))?;
        drop(file);
        std::fs::rename(&tmp, path)
            .with_context(|| format!("rename {} -> {}", tmp.display(), path.display()))?;
        crate::backfill_util::sync_parent(path)?;
        Ok(())
    })();
    if result.is_err() {
        let _ = std::fs::remove_file(&tmp);
    }
    result
}

/// Exclusive advisory file lock held for the lifetime of the guard.
pub struct FileLockGuard {
    file: std::fs::File,
}

impl FileLockGuard {
    /// Blocking exclusive lock (`LOCK_EX`), retrying EINTR.
    pub fn lock_exclusive(file: std::fs::File) -> std::io::Result<Self> {
        use std::os::fd::AsRawFd;
        loop {
            // SAFETY: valid owned fd; flock holds no pointers and unlocks on close/drop.
            let rc = unsafe { libc::flock(file.as_raw_fd(), libc::LOCK_EX) };
            if rc == 0 {
                return Ok(Self { file });
            }
            let err = std::io::Error::last_os_error();
            if err.kind() != std::io::ErrorKind::Interrupted {
                return Err(err);
            }
        }
    }

    /// Non-blocking exclusive lock (`LOCK_EX | LOCK_NB`). Busy maps to `WouldBlock`.
    pub fn try_lock_exclusive(file: std::fs::File) -> std::io::Result<Self> {
        use std::os::fd::AsRawFd;
        // SAFETY: valid owned fd; flock holds no pointers and unlocks on close/drop.
        if unsafe { libc::flock(file.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) } != 0 {
            return Err(std::io::Error::last_os_error());
        }
        Ok(Self { file })
    }
}

impl Drop for FileLockGuard {
    fn drop(&mut self) {
        use std::os::fd::AsRawFd;
        // SAFETY: valid owned fd; LOCK_UN releases the advisory lock owned by this fd.
        let _ = unsafe { libc::flock(self.file.as_raw_fd(), libc::LOCK_UN) };
    }
}

/// SHA-256 digest as lowercase hex.
pub fn sha256_hex(bytes: &[u8]) -> String {
    use sha2::{Digest, Sha256};
    hex::encode(Sha256::digest(bytes))
}

/// True only for a 64-character ASCII hex SHA-256 digest.
pub fn is_valid_sha256_hex(s: &str) -> bool {
    s.len() == 64 && s.bytes().all(|b| b.is_ascii_hexdigit())
}

/// HMAC-SHA256 signature as lowercase hex.
pub fn hmac_sha256_hex(key: &[u8], msg: &[u8]) -> String {
    use hmac::{Hmac, Mac};
    use sha2::Sha256;
    let mut mac = Hmac::<Sha256>::new_from_slice(key).expect("HMAC accepts keys of any length");
    mac.update(msg);
    hex::encode(mac.finalize().into_bytes())
}

/// Constant-time HMAC-SHA256 hex signature verification.
pub fn hmac_sha256_verify_hex(key: &[u8], msg: &[u8], signature_hex: &str) -> bool {
    use hmac::{Hmac, Mac};
    use sha2::Sha256;
    let Ok(signature) = hex::decode(signature_hex) else {
        return false;
    };
    let Ok(mut mac) = Hmac::<Sha256>::new_from_slice(key) else {
        return false;
    };
    mac.update(msg);
    mac.verify_slice(&signature).is_ok()
}

/// Trimmed, non-empty environment value.
pub fn env_non_empty(name: &str) -> Option<String> {
    std::env::var(name)
        .ok()
        .map(|value| value.trim().to_string())
        .filter(|value| !value.is_empty())
}

/// Environment flag: only an explicit case-insensitive `true` enables it.
pub fn env_bool(name: &str, default: bool) -> bool {
    match std::env::var(name) {
        Ok(value) => env_bool_value(&value),
        Err(_) => default,
    }
}

/// Pure parser behind [`env_bool`] / explicit operator consent.
pub fn env_bool_value(value: &str) -> bool {
    value.trim().eq_ignore_ascii_case("true")
}

/// Parsed `u32` environment value, falling back to `default` when unset/invalid.
pub fn env_u32(name: &str, default: u32) -> u32 {
    env_u64(name, u64::from(default))
        .try_into()
        .unwrap_or(default)
}

/// Parsed `u64` environment value, falling back to `default` when unset/invalid.
pub fn env_u64(name: &str, default: u64) -> u64 {
    std::env::var(name)
        .ok()
        .and_then(|value| value.trim().parse().ok())
        .unwrap_or(default)
}

/// Parsed `usize` environment value, falling back to `default` when unset/invalid.
#[allow(dead_code)]
pub fn env_usize(name: &str, default: usize) -> usize {
    std::env::var(name)
        .ok()
        .and_then(|value| value.trim().parse().ok())
        .unwrap_or(default)
}

/// JSON value as `f64` (numbers, numeric strings, and booleans as 1/0).
pub fn value_as_f64(value: &serde_json::Value) -> Option<f64> {
    match value {
        serde_json::Value::Number(number) => number.as_f64(),
        serde_json::Value::String(text) => text.parse::<f64>().ok(),
        serde_json::Value::Bool(flag) => Some(if *flag { 1.0 } else { 0.0 }),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn write_atomic_bytes_replaces_content_and_leaves_no_temp() {
        let test_temp = crate::test_temp::TestTempDir::new("util-atomic");
        let dir = test_temp.path().join("nested").join("deeper");
        let path = dir.join("state.json");
        write_atomic_bytes(&path, b"first").unwrap();
        assert_eq!(std::fs::read(&path).unwrap(), b"first");
        write_atomic_bytes(&path, b"second").unwrap();
        assert_eq!(std::fs::read(&path).unwrap(), b"second");
        let names: Vec<String> = std::fs::read_dir(&dir)
            .unwrap()
            .map(|entry| entry.unwrap().file_name().to_string_lossy().into_owned())
            .collect();
        assert!(
            names.iter().all(|name| !name.contains(".tmp")),
            "stray temp files: {names:?}"
        );
    }

    #[cfg(unix)]
    #[test]
    fn write_atomic_bytes_with_private_sets_0600() {
        use std::os::unix::fs::PermissionsExt;
        let test_temp = crate::test_temp::TestTempDir::new("util-atomic-private");
        let path = test_temp.path().join("secret.json");
        write_atomic_bytes_with(&path, b"{\"secret\":true}", true).unwrap();
        assert_eq!(std::fs::read(&path).unwrap(), b"{\"secret\":true}");
        let mode = std::fs::metadata(&path).unwrap().permissions().mode() & 0o777;
        assert_eq!(mode, 0o600);
        let names: Vec<String> = std::fs::read_dir(test_temp.path())
            .unwrap()
            .map(|entry| entry.unwrap().file_name().to_string_lossy().into_owned())
            .collect();
        assert!(
            names.iter().all(|name| !name.contains(".tmp")),
            "stray temp files: {names:?}"
        );
    }

    #[test]
    fn shared_parsers_keep_expected_contracts() {
        assert_eq!(value_as_f64(&serde_json::json!("12.5")), Some(12.5));
        assert_eq!(value_as_f64(&serde_json::json!(true)), Some(1.0));
        assert_eq!(value_as_f64(&serde_json::json!([1])), None);
        assert!(is_valid_sha256_hex(&"a".repeat(64)));
        assert!(is_valid_sha256_hex(&"A".repeat(64)));
        assert!(!is_valid_sha256_hex(&"a".repeat(63)));
        assert_eq!(
            hmac_sha256_hex(b"key", b"msg"),
            "2d93cbc1be167bcb1637a4a23cbff01a7878f0c50ee833954ea5221bb1b8c628"
        );
        assert!(hmac_sha256_verify_hex(
            b"key",
            b"msg",
            "2d93cbc1be167bcb1637a4a23cbff01a7878f0c50ee833954ea5221bb1b8c628"
        ));
        assert!(!hmac_sha256_verify_hex(b"key", b"other", "not-hex"));
    }
}
