//! Loads production KIS credentials and account settings from environment variables.
//! WTS-KEY-FILES: the app key/secret come from owner files `kis-prod-app` /
//! `kis-prod-sec` under `CORE_ENGINE_CREDENTIALS_DIR` (Compose masks the env
//! names). A missing file keeps the env value, so an absent key behaves as before.
//! Broker paper-account keys are intentionally absent; dry-run watch jobs use a
//! separate simulated portfolio contract and never select a KIS mock endpoint.

use std::path::Path;

use anyhow::Result;
use serde::{Deserialize, Serialize};

use crate::kis_rest::Mode;

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct KisConfig {
    #[serde(default)]
    pub my_app: String,
    #[serde(default)]
    pub my_sec: String,
    #[serde(default)]
    pub my_htsid: String,
    #[serde(default)]
    pub my_acct_stock: String,
    #[serde(default)]
    pub my_prod: String,
    #[serde(default)]
    pub my_agent: String,
}

impl KisConfig {
    /// Load from environment variables. Local `.env` files are loaded when present.
    pub fn load() -> Result<Self> {
        load_dotenv();

        let mut cfg = KisConfig::default();
        cfg.apply_env();
        if let Ok(dir) = std::env::var("CORE_ENGINE_CREDENTIALS_DIR") {
            if !dir.trim().is_empty() {
                cfg.apply_credential_files(Path::new(dir.trim()))?;
            }
        }
        if cfg.my_app.is_empty() && cfg.my_acct_stock.is_empty() {
            anyhow::bail!("no KIS credentials/account configured via environment variables (.env)");
        }
        Ok(cfg)
    }

    pub fn creds_for(&self, mode: Mode) -> Option<(String, String)> {
        match mode {
            Mode::Prod => {
                if self.my_app.is_empty() || self.my_sec.is_empty() {
                    None
                } else {
                    Some((self.my_app.clone(), self.my_sec.clone()))
                }
            }
        }
    }

    pub fn account_for(&self, mode: Mode) -> (String, String) {
        let prod = if self.my_prod.is_empty() {
            "01".to_string()
        } else {
            self.my_prod.clone()
        };
        match mode {
            Mode::Prod => (self.my_acct_stock.clone(), prod),
        }
    }

    /// Owner files override env values; a missing file leaves the field as is.
    /// Symlinks, non-regular files, modes other than 0600/0640 and empty files
    /// fail closed (the caller then disables order endpoints).
    fn apply_credential_files(&mut self, dir: &Path) -> Result<()> {
        for (name, dst) in [
            ("kis-prod-app", &mut self.my_app),
            ("kis-prod-sec", &mut self.my_sec),
        ] {
            if let Some(value) = read_owner_credential_file(&dir.join(name))? {
                *dst = value;
            }
        }
        Ok(())
    }

    fn apply_env(&mut self) {
        override_env(&mut self.my_app, &["KIS_PROD_APP"]);
        override_env(&mut self.my_sec, &["KIS_PROD_SEC"]);
        override_env(&mut self.my_htsid, &["KIS_HTS_ID"]);
        override_env(&mut self.my_acct_stock, &["KIS_PROD_ACCOUNT"]);
        override_env(&mut self.my_prod, &["KIS_PRODUCT_CODE"]);
        override_env(&mut self.my_agent, &["KIS_USER_AGENT"]);
    }
}

fn read_owner_credential_file(path: &Path) -> Result<Option<String>> {
    use std::io::Read;
    use std::os::unix::fs::{OpenOptionsExt, PermissionsExt};

    let name = path
        .file_name()
        .and_then(|n| n.to_str())
        .unwrap_or("credential");
    let mut file = match std::fs::OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_CLOEXEC)
        .open(path)
    {
        Ok(file) => file,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(e) => anyhow::bail!("open credential file safely {name}: {e}"),
    };
    let meta = file.metadata()?;
    if !meta.is_file() {
        anyhow::bail!("credential file is not regular: {name}");
    }
    let mode = meta.permissions().mode() & 0o777;
    if mode != 0o600 && mode != 0o640 {
        anyhow::bail!("credential file mode must be 0600 or 0640: {name}");
    }
    let mut payload = String::new();
    (&mut file).take(65_537).read_to_string(&mut payload)?;
    if payload.len() > 65_536 {
        anyhow::bail!("credential file is too large: {name}");
    }
    let value = payload.trim();
    if value.is_empty() {
        anyhow::bail!("credential file is empty: {name}");
    }
    Ok(Some(value.to_string()))
}

fn load_dotenv() {
    for path in [".env", "../.env", "../../.env"] {
        let _ = dotenvy::from_filename(path);
    }
}

fn override_env(dst: &mut String, keys: &[&str]) {
    for key in keys {
        if let Ok(value) = std::env::var(key) {
            let trimmed = value.trim();
            if !trimmed.is_empty() {
                *dst = trimmed.to_string();
                return;
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    fn write(dir: &Path, name: &str, value: &str, mode: u32) {
        let path = dir.join(name);
        std::fs::write(&path, value).unwrap();
        std::fs::set_permissions(&path, std::fs::Permissions::from_mode(mode)).unwrap();
    }

    #[test]
    fn wts_key_files_owner_files_override_env_and_missing_files_keep_previous_behavior() {
        let root = std::env::temp_dir().join(format!("wts-key-files-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&root);
        std::fs::create_dir_all(&root).unwrap();

        let mut cfg = KisConfig {
            my_app: "env-app".into(),
            my_sec: "env-sec".into(),
            ..KisConfig::default()
        };
        write(&root, "kis-prod-app", "file-app\n", 0o600);
        write(&root, "kis-prod-sec", "file-sec\n", 0o600);
        cfg.apply_credential_files(&root).unwrap();
        assert_eq!(
            cfg.creds_for(Mode::Prod),
            Some(("file-app".into(), "file-sec".into()))
        );

        // Missing files: nothing configured stays nothing configured (orders disabled).
        let empty = root.join("empty");
        std::fs::create_dir_all(&empty).unwrap();
        let mut unset = KisConfig::default();
        unset.apply_credential_files(&empty).unwrap();
        assert_eq!(unset.creds_for(Mode::Prod), None);

        // A world-readable key file fails closed.
        write(&root, "kis-prod-sec", "file-sec", 0o644);
        assert!(KisConfig::default().apply_credential_files(&root).is_err());
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn wts_key_files_symlink_and_empty_owner_files_fail_closed() {
        let root = std::env::temp_dir().join(format!("wts-key-files-link-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&root);
        std::fs::create_dir_all(root.join("dir")).unwrap();
        write(&root, "outside-app", "linked-app", 0o600);
        std::os::unix::fs::symlink(root.join("outside-app"), root.join("dir/kis-prod-app"))
            .unwrap();
        assert!(KisConfig::default()
            .apply_credential_files(&root.join("dir"))
            .is_err());

        std::fs::remove_file(root.join("dir/kis-prod-app")).unwrap();
        write(&root.join("dir"), "kis-prod-sec", "", 0o600);
        let err = KisConfig::default()
            .apply_credential_files(&root.join("dir"))
            .unwrap_err();
        assert!(err.to_string().contains("empty"), "{err}");
        let _ = std::fs::remove_dir_all(&root);
    }

    #[test]
    fn wts_key_files_unreadable_owner_file_disables_orders() {
        if unsafe { libc::geteuid() } == 0 {
            eprintln!("skipped: root ignores file permissions");
            return;
        }
        let root = std::env::temp_dir().join(format!("wts-key-files-perm-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&root);
        std::fs::create_dir_all(&root).unwrap();
        write(&root, "kis-prod-app", "unreadable-app", 0o000);
        let err = KisConfig::default()
            .apply_credential_files(&root)
            .unwrap_err();
        assert!(err.to_string().contains("open credential file"), "{err}");
        let _ = std::fs::remove_dir_all(&root);
    }
}
