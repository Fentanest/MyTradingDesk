//! MK-4 tokenP reservation protocol shared with gateway auth/issuance.go.
//! SHA-256[:16], epoch milliseconds, stable flock inode, atomic/fsynced record.
//! The core participates only as the existing PROD execution-token owner.
use anyhow::{bail, Result};
use chrono::Utc;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::fs::{self, File, OpenOptions};
use std::io::Write;
use std::os::fd::AsRawFd;
use std::os::unix::fs::OpenOptionsExt;
use std::path::{Path, PathBuf};

pub(crate) fn fingerprint(key: &str) -> String {
    hex::encode(&Sha256::digest(key.as_bytes())[..16])
}

#[derive(Serialize, Deserialize)]
struct Record {
    version: u8,
    last_issue_ms: i64,
    next_allowed_ms: i64,
}

pub(crate) struct Reservation {
    _lock: File,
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
        // SAFETY: valid owned fd; flock holds no pointers and is released on drop.
        if unsafe { libc::flock(lock.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) } != 0 {
            bail!("tokenP issuance busy");
        }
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
        let tmp = self
            .path
            .with_extension(format!("{}.tmp", std::process::id()));
        let result = (|| -> Result<()> {
            let mut f = OpenOptions::new()
                .create_new(true)
                .write(true)
                .mode(0o600)
                .open(&tmp)?;
            f.write_all(&serde_json::to_vec(&self.record)?)?;
            f.sync_all()?;
            fs::rename(&tmp, &self.path)?;
            File::open(self.path.parent().unwrap())?.sync_all()?;
            Ok(())
        })();
        let _ = fs::remove_file(tmp);
        result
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
