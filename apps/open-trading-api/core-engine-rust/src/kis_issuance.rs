//! MK-4 tokenP reservation protocol shared with gateway auth/issuance.go.
//! SHA-256[:16], epoch milliseconds, stable flock inode, atomic/fsynced record.
//! The core participates only as the existing PROD execution-token owner.
use anyhow::{bail, Result};
use chrono::Utc;
use serde::{Deserialize, Serialize};
use std::fs::{self, OpenOptions};
use std::os::unix::fs::OpenOptionsExt;
use std::path::{Path, PathBuf};

pub(crate) fn fingerprint(key: &str) -> String {
    crate::util::sha256_hex(key.as_bytes())[..32].to_string()
}

#[derive(Serialize, Deserialize)]
struct Record {
    version: u8,
    last_issue_ms: i64,
    next_allowed_ms: i64,
}

pub(crate) struct Reservation {
    _lock: crate::util::FileLockGuard,
    path: PathBuf,
    record: Record,
}

impl Reservation {
    pub(crate) fn acquire(dir: &Path, key: &str) -> Result<Self> {
        fs::create_dir_all(dir)?;
        let id = fingerprint(key);
        let lock = OpenOptions::new()
            .create(true)
            .truncate(false)
            .read(true)
            .write(true)
            .mode(0o600)
            .open(dir.join(format!("{id}.lock")))?;
        let lock = crate::util::FileLockGuard::try_lock_exclusive(lock)
            .map_err(|_| anyhow::anyhow!("tokenP issuance busy"))?;
        let path = dir.join(format!("{id}.json"));
        let now = Utc::now().timestamp_millis();
        match fs::read(&path) {
            Ok(bytes) => {
                let r: Record = serde_json::from_slice(&bytes)?;
                if r.version != 1
                    || r.last_issue_ms <= 0
                    || r.next_allowed_ms.saturating_sub(r.last_issue_ms) < 60000
                {
                    bail!("invalid tokenP reservation");
                }
                if now < r.next_allowed_ms {
                    bail!("tokenP issuance cooldown");
                }
            }
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
            Err(e) => return Err(e.into()),
        }
        let reservation = Self {
            _lock: lock,
            path,
            record: Record {
                version: 1,
                last_issue_ms: now,
                next_allowed_ms: now + 60000,
            },
        };
        reservation.persist()?;
        Ok(reservation)
    }

    fn persist(&self) -> Result<()> {
        crate::util::write_atomic_bytes_with(
            &self.path,
            &serde_json::to_vec(&self.record)?,
            true,
        )
    }
}

impl Drop for Reservation {
    fn drop(&mut self) {
        self.record.next_allowed_ms = self
            .record
            .next_allowed_ms
            .max(Utc::now().timestamp_millis() + 60000);
        if let Err(err) = self.persist() {
            tracing::warn!("tokenP completion reservation failed: {err}");
        }
        // File close releases flock only after the durable completion record.
    }
}
