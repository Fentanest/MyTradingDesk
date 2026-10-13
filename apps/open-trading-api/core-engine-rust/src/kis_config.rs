//! Loads production KIS credentials and account settings from environment variables.
//! Broker paper-account keys are intentionally absent; dry-run watch jobs use a
//! separate simulated portfolio contract and never select a KIS mock endpoint.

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

    fn apply_env(&mut self) {
        override_env(&mut self.my_app, &["KIS_PROD_APP"]);
        override_env(&mut self.my_sec, &["KIS_PROD_SEC"]);
        override_env(&mut self.my_htsid, &["KIS_HTS_ID"]);
        override_env(&mut self.my_acct_stock, &["KIS_PROD_ACCOUNT"]);
        override_env(&mut self.my_prod, &["KIS_PRODUCT_CODE"]);
        override_env(&mut self.my_agent, &["KIS_USER_AGENT"]);
    }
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
