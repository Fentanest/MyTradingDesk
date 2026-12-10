//! Loads production KIS credentials and account settings from environment variables.
//! CREDENTIAL-OWNER: the five KIS values `kis-prod-app`, `kis-prod-sec`,
//! `kis-hts-id`, `kis-prod-account` and `kis-user-agent` come from owner files
//! under `CORE_ENGINE_CREDENTIALS_DIR` (Compose no longer injects `.env` wholesale).
//! A missing file keeps the env value, so an absent key behaves as before; a file
//! that is a symlink, non-regular, world-readable or empty fails closed.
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
            ("kis-hts-id", &mut self.my_htsid),
            ("kis-prod-account", &mut self.my_acct_stock),
            ("kis-user-agent", &mut self.my_agent),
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

/// Reads one owner credential file from `CORE_ENGINE_CREDENTIALS_DIR`.
///
/// An unset/blank directory means no owner file (`Ok(None)`). File errors
/// (symlink, wrong mode, non-regular, empty) propagate so callers fail closed
/// instead of silently falling back to an environment value.
pub(crate) fn read_core_owner_credential(filename: &str) -> Result<Option<String>> {
    let dir = std::env::var("CORE_ENGINE_CREDENTIALS_DIR").ok();
    read_core_owner_credential_in(dir.as_deref(), filename)
}

fn read_core_owner_credential_in(dir: Option<&str>, filename: &str) -> Result<Option<String>> {
    match dir.map(str::trim).filter(|dir| !dir.is_empty()) {
        Some(dir) => read_owner_credential_file(&Path::new(dir).join(filename)),
        None => Ok(None),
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
        let test_temp = crate::test_temp::TestTempDir::new("wts-key-files");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(&root).unwrap();

        let mut cfg = KisConfig {
            my_app: "env-app".into(),
            my_sec: "env-sec".into(),
            my_htsid: "env-hts".into(),
            my_acct_stock: "env-account".into(),
            my_agent: "env-agent".into(),
            ..KisConfig::default()
        };
        write(&root, "kis-prod-app", "file-app\n", 0o600);
        write(&root, "kis-prod-sec", "file-sec\n", 0o600);
        write(&root, "kis-hts-id", "file-hts\n", 0o600);
        write(&root, "kis-prod-account", "file-account\n", 0o640);
        write(&root, "kis-user-agent", "file-agent\n", 0o600);
        cfg.apply_credential_files(&root).unwrap();
        assert_eq!(
            cfg.creds_for(Mode::Prod),
            Some(("file-app".into(), "file-sec".into()))
        );
        assert_eq!(cfg.my_htsid, "file-hts");
        assert_eq!(cfg.my_acct_stock, "file-account");
        assert_eq!(cfg.my_agent, "file-agent");

        // Missing files: nothing configured stays nothing configured (orders disabled).
        let empty = root.join("empty");
        std::fs::create_dir_all(&empty).unwrap();
        let mut unset = KisConfig::default();
        unset.apply_credential_files(&empty).unwrap();
        assert_eq!(unset.creds_for(Mode::Prod), None);

        // A world-readable identity/account file fails closed too.
        write(&root, "kis-prod-account", "file-account", 0o644);
        assert!(KisConfig::default().apply_credential_files(&root).is_err());

        // A world-readable app secret file fails closed.
        write(&root, "kis-prod-account", "file-account", 0o600);
        write(&root, "kis-prod-sec", "file-sec", 0o644);
        assert!(KisConfig::default().apply_credential_files(&root).is_err());
    }

    #[test]
    fn credential_owner_helper_reads_only_the_named_file_from_the_directory() {
        let test_temp = crate::test_temp::TestTempDir::new("core-owner-helper");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(&root).unwrap();
        write(&root, "ls-prod-account", "account-from-file\n", 0o600);
        let dir = root.to_str().unwrap();

        assert_eq!(
            read_core_owner_credential_in(Some(dir), "ls-prod-account")
                .unwrap()
                .as_deref(),
            Some("account-from-file")
        );
        // Missing file, unset dir and blank dir all mean "no owner file".
        assert_eq!(
            read_core_owner_credential_in(Some(dir), "kiwoom-prod-account").unwrap(),
            None
        );
        assert_eq!(
            read_core_owner_credential_in(None, "ls-prod-account").unwrap(),
            None
        );
        assert_eq!(
            read_core_owner_credential_in(Some("  "), "ls-prod-account").unwrap(),
            None
        );
    }

    #[test]
    fn credential_owner_helper_fails_closed_on_symlink_and_empty_file() {
        let test_temp = crate::test_temp::TestTempDir::new("core-owner-helper-bad");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(root.join("dir")).unwrap();
        write(&root, "outside", "linked", 0o600);
        std::os::unix::fs::symlink(root.join("outside"), root.join("dir/ls-prod-account")).unwrap();
        let dir = root.join("dir");
        let err = read_core_owner_credential_in(dir.to_str(), "ls-prod-account").unwrap_err();
        assert!(err.to_string().contains("open credential file"), "{err}");

        std::fs::remove_file(dir.join("ls-prod-account")).unwrap();
        write(&dir, "kiwoom-prod-app-key", "", 0o600);
        let err = read_core_owner_credential_in(dir.to_str(), "kiwoom-prod-app-key").unwrap_err();
        assert!(err.to_string().contains("empty"), "{err}");
    }

    #[test]
    fn wts_key_files_symlink_and_empty_owner_files_fail_closed() {
        let test_temp = crate::test_temp::TestTempDir::new("wts-key-files-link");
        let root = test_temp.path().to_path_buf();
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
    }

    #[test]
    fn wts_key_files_unreadable_owner_file_disables_orders() {
        if unsafe { libc::geteuid() } == 0 {
            eprintln!("skipped: root ignores file permissions");
            return;
        }
        let test_temp = crate::test_temp::TestTempDir::new("wts-key-files-perm");
        let root = test_temp.path().to_path_buf();
        std::fs::create_dir_all(&root).unwrap();
        write(&root, "kis-prod-app", "unreadable-app", 0o000);
        let err = KisConfig::default()
            .apply_credential_files(&root)
            .unwrap_err();
        assert!(err.to_string().contains("open credential file"), "{err}");
    }
}
