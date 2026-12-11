//! N18 supervised KIS sender. The gateway alone owns operator approval; this
//! receiver freezes the actual KIS request, consumes the issuer's live grant
//! online, and fsyncs restricted evidence before one non-redirecting send.
//! Restored intent is never executable. Generic raw/body flags are rejected.
//! Recovery requires bounded private wire/response bytes and their command,
//! marker and result bindings. A self-reported terminal status cannot establish
//! that evidence survived; missing/corrupt legacy evidence keeps HALT closed.
use crate::{kis_rest, n18_order_guard as guard, state::EngineState};
use anyhow::{bail, Context, Result};
use axum::{
    body::Bytes,
    extract::State,
    http::{HeaderMap, StatusCode},
    response::{IntoResponse, Response},
};
use chrono::{DateTime, Utc};
use hmac::{Hmac, Mac};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use std::{
    collections::{HashMap, HashSet},
    fs::{self, OpenOptions},
    io::{Read, Write},
    os::unix::fs::{DirBuilderExt, MetadataExt, OpenOptionsExt, PermissionsExt},
    path::{Path, PathBuf},
    sync::{Arc, Mutex, OnceLock},
    time::{Duration, Instant},
};
const MAX_BODY: usize = 65536;
const MAX_RESPONSE: usize = 8 << 20;

#[cfg(test)]
#[path = "n18_supervised_tests.rs"]
mod tests;

#[derive(Clone, Deserialize)]
#[serde(deny_unknown_fields)]
struct Draft {
    provider: String,
    profile: String,
    venue: String,
    phase: String,
    symbol: String,
    side: String,
    operation: String,
    #[serde(default)]
    original_order: String,
    quantity: u64,
    price: u64,
    order_type: String,
}
#[derive(Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Command {
    id: String,
    provider: String,
    profile: String,
    account: String,
    market: String,
    venue: String,
    phase: String,
    symbol: String,
    side: String,
    operation: String,
    original_order: String,
    quantity: String,
    price: String,
    order_type: String,
    path: String,
    tr: String,
    body_digest: String,
    credential_digest: String,
    policy_revision: String,
    expires_at: String,
    issuer_boot: String,
    egress: String,
    egress_boot: String,
    named_exemption: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    execution_window: Option<guard::ExecutionWindow>,
}
impl Command {
    fn digest(&self) -> String {
        digest(&serde_json::to_vec(self).expect("command JSON"))
    }
    fn wire_fields(&self) -> String {
        let mut c = self.clone();
        c.id.clear();
        c.issuer_boot.clear();
        c.policy_revision.clear();
        c.expires_at.clear();
        c.digest()
    }
}
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Prepared {
    handle: String,
    command: Command,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Submission {
    handle: String,
    command: Command,
}
struct Wire {
    command: Command,
    request: reqwest::Request,
    deadline: Instant,
}
struct Supervisor {
    key: Vec<u8>,
    scope_key: Vec<u8>,
    boot: String,
    root: PathBuf,
    client: reqwest::Client,
    issuer: String,
    wires: Mutex<HashMap<String, Wire>>,
    halted: Mutex<bool>,
    /// D2: complete `outcome_unknown` evidence stops only this
    /// `(provider, profile, account_ref, market, symbol)` scope. A damaged
    /// evidence store still uses the global `halted` flag.
    locks: Mutex<HashSet<String>>,
}

/// D2 symbol-lock record. One file per normalized scope key under `locks/`.
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct SymbolLock {
    scope_key: String,
    provider: String,
    profile: String,
    account_ref: String,
    market: String,
    symbol: String,
    order_id: String,
    locked_at: String,
    reason: String,
}
#[derive(Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
struct Observed {
    #[serde(default,skip_serializing_if="Option::is_none")]
    order_response:Option<crate::order_response::Decision>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    phase: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    code: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    message: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    session: Option<Value>,
    request_id: String,
    sent: bool,
    outcome: String,
    http_status: u16,
    request_sha256: String,
    response_sha256: String,
    sent_at: String,
    completed_at: String,
    /// D2: true only after the response bytes, result.json and (for an unknown
    /// outcome) the symbol lock are all durably written. Never stored in
    /// result.json itself; the gateway reads it from the returned result.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    evidence_persisted: bool,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct AttemptMarker {
    #[serde(default)]
    phase: String,
    request_id: String,
    digest: String,
    issuer_boot: String,
    egress_boot: String,
    attempt_at: DateTime<Utc>,
}

fn digest(raw: &[u8]) -> String {
    hex::encode(Sha256::digest(raw))
}
pub(crate) fn random_id() -> Result<String> {
    let mut bytes = [0u8; 32];
    fs::File::open("/dev/urandom")?.read_exact(&mut bytes)?;
    Ok(hex::encode(bytes))
}
fn sign(key: &[u8], purpose: &str, body: &[u8]) -> String {
    let mut m = Hmac::<Sha256>::new_from_slice(key).expect("HMAC accepts byte keys");
    m.update(format!("mytradingdesk:n18:v1:{purpose}\0").as_bytes());
    m.update(body);
    hex::encode(m.finalize().into_bytes())
}
fn verify(key: &[u8], purpose: &str, body: &[u8], signature: &str) -> bool {
    if key.len() < 32 {
        return false;
    };
    let Ok(bytes) = hex::decode(signature) else {
        return false;
    };
    let mut m = Hmac::<Sha256>::new_from_slice(key).expect("HMAC key");
    m.update(format!("mytradingdesk:n18:v1:{purpose}\0").as_bytes());
    m.update(body);
    m.verify_slice(&bytes).is_ok()
}
fn sync_dir(path: &Path) -> Result<()> {
    fs::File::open(path)?.sync_all()?;
    Ok(())
}
pub(crate) fn private_dir(path: &Path) -> Result<()> {
    if !path.exists() {
        fs::DirBuilder::new()
            .recursive(true)
            .mode(0o700)
            .create(path)?
    };
    let m = fs::symlink_metadata(path)?;
    if !m.is_dir() || m.permissions().mode() & 0o777 != 0o700 {
        bail!("n18 evidence permissions")
    };
    if let Some(parent) = path.parent() {
        sync_dir(parent)?
    };
    Ok(())
}
pub(crate) fn exclusive(path: &Path, raw: &[u8]) -> Result<()> {
    let mut f = OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(path)?;
    f.write_all(raw)?;
    f.sync_all()?;
    sync_dir(path.parent().context("evidence parent")?)?;
    Ok(())
}
fn evidence_halted(root: &Path) -> Result<bool> {
    let mut halted = false;
    for entry in fs::read_dir(root)? {
        let path = entry?.path();
        if path.file_name().is_some_and(|name| name == "HALTED")
            || !fs::symlink_metadata(&path)?.is_dir()
        {
            halted = true;
            continue;
        }
        if path.file_name().is_some_and(|name| name == "locks") {
            let key = path.join(ACCOUNT_SCOPE_KEY_FILE);
            if fs::symlink_metadata(&key).is_ok()
                && private_read(&key, 32).map_or(true, |raw| raw.len() != 32)
            {
                halted = true;
            }
            continue;
        }
        // An orphan response/result also implies an unresolved transmission.
        if ["attempt.json", "response.private.bin", "result.json"]
            .iter()
            .any(|name| match fs::symlink_metadata(path.join(name)) {
                Ok(_) => true,
                Err(e) => e.kind() != std::io::ErrorKind::NotFound,
            })
            && complete_evidence(&path).is_err()
        {
            halted = true;
        }
    }
    Ok(halted)
}

pub(crate) fn private_read(path: &Path, limit: usize) -> Result<Vec<u8>> {
    let before = fs::symlink_metadata(path)?;
    if !before.is_file()
        || before.permissions().mode() & 0o777 != 0o600
        || before.len() > limit as u64
    {
        bail!("n18 evidence invalid")
    }
    let file = fs::File::open(path)?;
    let after = file.metadata()?;
    if before.dev() != after.dev()
        || before.ino() != after.ino()
        || after.permissions().mode() & 0o777 != 0o600
    {
        bail!("n18 evidence invalid")
    }
    let mut raw = Vec::new();
    file.take(limit as u64 + 1).read_to_end(&mut raw)?;
    if raw.len() > limit {
        bail!("n18 evidence invalid")
    }
    Ok(raw)
}
fn evidence_json<T: serde::de::DeserializeOwned>(path: &Path) -> Result<T> {
    let raw = private_read(path, MAX_BODY)?;
    Ok(serde_json::from_value(guard::strict_json(&raw)?)?)
}
fn complete_evidence(dir: &Path) -> Result<()> {
    let metadata = fs::symlink_metadata(dir)?;
    if !metadata.is_dir() || metadata.permissions().mode() & 0o777 != 0o700 {
        bail!("n18 evidence invalid")
    }
    let command: Command = evidence_json(&dir.join("command.private.json"))?;
    let marker: AttemptMarker = evidence_json(&dir.join("attempt.json"))?;
    let observed: Observed = evidence_json(&dir.join("result.json"))?;
    let request = private_read(&dir.join("request.private.json"), MAX_BODY)?;
    let binding = private_read(&dir.join("binding.private.json"), MAX_BODY)?;
    let response = private_read(&dir.join("response.private.bin"), MAX_RESPONSE)?;
    guard::strict_json(&request)?;
    if observed.outcome == "not_sent" {
        let completed = DateTime::parse_from_rfc3339(&observed.completed_at)?.with_timezone(&Utc);
        let window = command.execution_window.context("missing no-send window")?;
        anyhow::ensure!(
            marker.phase == "pre_send"
                && observed.phase == "pre_send_rejected"
                && !observed.sent
                && observed.sent_at.is_empty()
                && observed.http_status == 0
                && (observed.code == "order_session_ended"
                    || observed.code == "order_input_expired")
                && command.id.len() == 64
                && command
                    .id
                    .bytes()
                    .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
                && Some(command.id.as_str()) == dir.file_name().and_then(|s| s.to_str())
                && !command.issuer_boot.is_empty()
                && !command.egress_boot.is_empty()
                && !command.policy_revision.is_empty()
                && marker.request_id == command.id
                && marker.digest == command.digest()
                && marker.issuer_boot == command.issuer_boot
                && marker.egress_boot == command.egress_boot
                && completed >= marker.attempt_at
                && window.start_utc > 0
                && window.end_utc > window.start_utc
                && window.expiry_code(completed) == Some(observed.code.as_str())
                && observed.request_id == command.id
                && observed.request_sha256 == command.body_digest
                && digest(&request) == command.body_digest
                && digest(&binding) == command.credential_digest
                && response.is_empty()
                && observed.response_sha256 == digest(&[]),
            "invalid no-send evidence"
        );
        return Ok(());
    }
    let sent = DateTime::parse_from_rfc3339(&observed.sent_at)?;
    let completed = DateTime::parse_from_rfc3339(&observed.completed_at)?;
    let expires = DateTime::parse_from_rfc3339(&command.expires_at)?;
    let valid_status = if observed.outcome == "outcome_unknown" {
        (observed.http_status == 0 && response.is_empty())
            || (100..=599).contains(&observed.http_status)
    } else {
        (100..=599).contains(&observed.http_status)
    };
    if command.id.len() != 64
        || !command
            .id
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
        || Some(command.id.as_str()) != dir.file_name().and_then(|s| s.to_str())
        || command.issuer_boot.is_empty()
        || command.egress_boot.is_empty()
        || command.policy_revision.is_empty()
        || marker.request_id != command.id
        || marker.digest != command.digest()
        || marker.issuer_boot != command.issuer_boot
        || marker.egress_boot != command.egress_boot
        || sent < marker.attempt_at
        || completed < sent
        || sent >= expires
        || expires.signed_duration_since(marker.attempt_at) > chrono::Duration::seconds(60)
        || observed.request_id != command.id
        || !observed.sent
        || (observed.outcome != "observed" && observed.outcome != "rejected" && observed.outcome != "outcome_unknown")
        || !valid_status
        || observed.request_sha256 != command.body_digest
        || digest(&request) != command.body_digest
        || digest(&binding) != command.credential_digest
        || observed.response_sha256 != digest(&response)
    {
        bail!("n18 evidence invalid")
    }
    let decision=crate::order_response::classify(&command.provider,&command.path,&command.tr,observed.http_status,&response,true);
    // D2: a completely persisted `outcome_unknown` response is structurally
    // valid evidence. It becomes a symbol lock, not a global HALT. A legacy
    // row that claimed `observed` without an acceptance/rejection proof is a
    // contradiction and still fails.
    if observed.outcome == "outcome_unknown" {
        return Ok(());
    }
    anyhow::ensure!(decision.outcome!=crate::order_response::UNKNOWN,"n18 response unproven");
    if observed.outcome=="rejected" {anyhow::ensure!(decision.outcome==crate::order_response::REJECTED,"n18 response mismatch");}
    if let Some(saved)=observed.order_response {anyhow::ensure!(saved==decision,"n18 response decision mismatch");}
    Ok(())
}

// D2 — symbol scope and durable lock helpers. `account_ref` is the shared
// non-secret account identifier from the wire contract; the raw account never
// leaves this module.
const ACCOUNT_REF_DOMAIN: &str = "mytradingdesk:order-reconcile:account-ref:v1\0";
const ACCOUNT_SCOPE_KEY_FILE: &str = "account-scope.key";
/// Keyed (HMAC-SHA256) account scope; byte-identical to the Go order-guard.
/// A short key yields "" and never falls back to an unkeyed hash.
pub(crate) fn account_ref_with_key(key: &[u8], provider: &str, profile: &str, account: &str) -> String {
    if key.len() < 32 {
        return String::new();
    }
    let mut mac = <Hmac<Sha256> as Mac>::new_from_slice(key).expect("hmac key");
    mac.update(format!("{ACCOUNT_REF_DOMAIN}{provider}\0{profile}\0{account}").as_bytes());
    hex::encode(mac.finalize().into_bytes())[..16].to_string()
}
/// Loads (or atomically creates, 0600, 32 random bytes) the account scope key.
fn load_or_create_account_scope_key(path: &Path) -> Result<Vec<u8>> {
    private_dir(path.parent().context("scope key parent")?)?;
    if let Err(e) = fs::symlink_metadata(path) {
        if e.kind() != std::io::ErrorKind::NotFound {
            return Err(e.into());
        }
        let mut bytes = [0u8; 32];
        fs::File::open("/dev/urandom")?.read_exact(&mut bytes)?;
        if let Err(e) = exclusive(path, &bytes) {
            let raced = e
                .downcast_ref::<std::io::Error>()
                .is_some_and(|io| io.kind() == std::io::ErrorKind::AlreadyExists);
            if !raced {
                return Err(e);
            }
        }
    }
    let raw = private_read(path, 32)?;
    anyhow::ensure!(raw.len() == 32, "n18 account scope key invalid");
    Ok(raw)
}
fn symbol_scope_key(scope_key: &[u8], provider: &str, profile: &str, account: &str, market: &str, symbol: &str) -> String {
    format!(
        "{provider}|{profile}|{}|{market}|{}",
        account_ref_with_key(scope_key, provider, profile, account),
        symbol.trim().to_ascii_uppercase()
    )
}
fn command_scope(scope_key: &[u8], c: &Command) -> String {
    symbol_scope_key(scope_key, &c.provider, &c.profile, &c.account, &c.market, &c.symbol)
}
fn lock_path(root: &Path, scope: &str) -> PathBuf {
    root.join("locks")
        .join(format!("{}.json", digest(scope.as_bytes())))
}
fn write_symbol_lock(root: &Path, scope_key: &[u8], scope: &str, c: &Command) -> Result<()> {
    let dir = root.join("locks");
    private_dir(&dir)?;
    let record = SymbolLock {
        scope_key: scope.into(),
        provider: c.provider.clone(),
        profile: c.profile.clone(),
        account_ref: account_ref_with_key(scope_key, &c.provider, &c.profile, &c.account),
        market: c.market.clone(),
        symbol: c.symbol.trim().to_ascii_uppercase(),
        order_id: c.id.clone(),
        locked_at: Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Nanos, true),
        reason: "outcome_unknown".into(),
    };
    let path = lock_path(root, scope);
    if path.exists() {
        let raw = private_read(&path, MAX_BODY)?;
        let existing: SymbolLock = serde_json::from_slice(&raw)?;
        anyhow::ensure!(existing.scope_key == scope, "n18 symbol lock mismatch");
        return Ok(());
    }
    exclusive(&path, &serde_json::to_vec(&record)?)
}
fn load_symbol_locks(root: &Path) -> Result<HashSet<String>> {
    let dir = root.join("locks");
    let mut set = HashSet::new();
    if !dir.exists() {
        return Ok(set);
    }
    let metadata = fs::symlink_metadata(&dir)?;
    anyhow::ensure!(
        metadata.is_dir() && metadata.permissions().mode() & 0o777 == 0o700,
        "n18 symbol lock permissions"
    );
    for entry in fs::read_dir(&dir)? {
        let path = entry?.path();
        if path.extension().is_none_or(|e| e != "json") {
            continue;
        }
        let raw = private_read(&path, MAX_BODY)?;
        let lock: SymbolLock = serde_json::from_slice(&raw)?;
        let expected = format!(
            "{}|{}|{}|{}|{}",
            lock.provider,
            lock.profile,
            lock.account_ref,
            lock.market,
            lock.symbol.to_ascii_uppercase()
        );
        anyhow::ensure!(
            lock.scope_key == expected
                && lock.account_ref.len() == 16
                && lock.account_ref.bytes().all(|b| b.is_ascii_hexdigit()),
            "n18 symbol lock invalid"
        );
        set.insert(lock.scope_key);
    }
    Ok(set)
}
/// Restart restores locks from `locks/*.json` and, if a crash happened between
/// the fsync of complete `outcome_unknown` evidence and the lock write, from
/// that complete evidence. Damaged evidence never becomes a symbol-only lock.
fn restore_symbol_locks(root: &Path, scope_key: &[u8]) -> Result<HashSet<String>> {
    let mut set = load_symbol_locks(root)?;
    for entry in fs::read_dir(root)? {
        let path = entry?.path();
        if path
            .file_name()
            .is_some_and(|name| name == "HALTED" || name == "locks")
        {
            continue;
        }
        if !fs::symlink_metadata(&path)?.is_dir() || complete_evidence(&path).is_err() {
            continue;
        }
        let observed: Observed = evidence_json(&path.join("result.json"))?;
        if observed.outcome != "outcome_unknown" {
            continue;
        }
        let command: Command = evidence_json(&path.join("command.private.json"))?;
        let scope = command_scope(scope_key, &command);
        write_symbol_lock(root, scope_key, &scope, &command)?;
        set.insert(scope);
    }
    Ok(set)
}
impl Supervisor {
    fn load() -> Result<Self> {
        let path = std::env::var("N18_INTERNAL_AUTH_SECRET_FILE")
            .unwrap_or_else(|_| "/run/secrets/ls_coordinator_api_gateway".into());
        let key = fs::read(path)?;
        let key = key.trim_ascii().to_vec();
        if key.len() < 32 {
            bail!("n18 internal key unavailable")
        }
        let root = PathBuf::from(std::env::var("DATA_ROOT").unwrap_or_else(|_| "/app/data".into()))
            .join("n18-supervised-evidence");
        private_dir(&root)?;
        // A missing/damaged scope key fails closed: HALT, no restored locks.
        let (scope_key, key_ok) =
            match load_or_create_account_scope_key(&root.join("locks").join(ACCOUNT_SCOPE_KEY_FILE)) {
                Ok(k) => (k, true),
                Err(_) => (Vec::new(), false),
            };
        let halted = evidence_halted(&root)? || !key_ok;
        let locks = if key_ok { restore_symbol_locks(&root, &scope_key)? } else { HashSet::new() };
        Ok(Self {
            key,
            scope_key,
            boot: random_id()?,
            root,
            client: crate::net_egress::ipv4_client_builder()
                .redirect(reqwest::redirect::Policy::none())
                .timeout(Duration::from_secs(25))
                .build()?,
            issuer: std::env::var("N18_ISSUER_URL")
                .unwrap_or_else(|_| "http://api-gateway:2997".into()),
            wires: Mutex::new(HashMap::new()),
            halted: Mutex::new(halted),
            locks: Mutex::new(locks),
        })
    }
    fn halt(&self) {
        *self.halted.lock().expect("halt mutex") = true;
        let _ = exclusive(
            &self.root.join("HALTED"),
            b"reconcile incomplete supervised evidence\n",
        );
    }
    /// D2: a complete outcome-unknown only freezes the exact symbol scope.
    /// Independent cancels and other symbols stay allowed.
    fn symbol_locked(&self, c: &Command) -> bool {
        c.operation != "cancel" && self.locks.lock().expect("lock mutex").contains(&command_scope(&self.scope_key, c))
    }
    fn scope_locked(&self, provider: &str, profile: &str, account: &str, market: &str, symbol: &str) -> bool {
        self.locks
            .lock()
            .expect("lock mutex")
            .contains(&symbol_scope_key(&self.scope_key, provider, profile, account, market, symbol))
    }
    fn check_deadline(&self, c: &Command, deadline: Instant) -> Result<()> {
        guard::check_window(Utc::now(), guard::Operation::New, c.execution_window)?;
        if *self.halted.lock().expect("halt mutex")
            || Instant::now() >= deadline
            || Utc::now() >= DateTime::parse_from_rfc3339(&c.expires_at)?.with_timezone(&Utc)
            || c.egress_boot != self.boot
            || c.policy_revision != guard::policy().revision
            || !guard::policy().supported
        {
            bail!("n18 grant expired or unavailable")
        };
        Ok(())
    }
    async fn prepare(&self, state: &EngineState, d: Draft) -> Result<Prepared> {
        if d.provider != "kis"
            || d.profile != "prod"
            || d.operation != "new"
            || !d.original_order.is_empty()
            || d.symbol.len() != 6
            || !d.symbol.bytes().all(|c| c.is_ascii_digit())
            || d.quantity == 0
            || d.quantity > 2147483647
            || d.price > 2147483647
            || !["BUY", "SELL"].contains(&d.side.as_str())
            || !["KRX", "NXT", "SOR"].contains(&d.venue.as_str())
            || !["regular", "after"].contains(&d.phase.as_str())
            || !["00", "01", "05", "06"].contains(&d.order_type.as_str())
        {
            return Err(guard::invalid());
        }
        if (d.order_type == "00" && d.price == 0)
            || (["01", "05", "06"].contains(&d.order_type.as_str()) && d.price != 0)
        {
            return Err(guard::invalid());
        }
        if *self.halted.lock().expect("halt mutex") {
            bail!("n18 supervised halted")
        };
        let auth = state.auth.as_ref().context("KIS environment unavailable")?;
        let mode = kis_rest::Mode::Prod;
        let creds = auth.credentials(mode, "execution").await?;
        let (account, product) = auth.config().account_for(mode);
        if account.is_empty() || product.is_empty() {
            bail!("KIS account unavailable")
        }
        if d.operation != "cancel"
            && self.scope_locked(
                &d.provider,
                &d.profile,
                &format!("{account}|{product}"),
                "kr",
                &d.symbol,
            )
        {
            bail!("n18_symbol_reconcile_locked")
        }
        let side = if d.side == "BUY" {
            kis_rest::Side::Buy
        } else {
            kis_rest::Side::Sell
        };
        let order = kis_rest::OrderRequest {
            _mode: d.profile.clone(),
            account: account.clone(),
            product_code: product.clone(),
            code: d.symbol.clone(),
            side,
            qty: d.quantity,
            price: d.price,
            ord_dvsn: d.order_type.clone(),
            cndt_pric: None,
            excg_id: d.venue.clone(),
        };
        let window = kis_rest::order_execution_window(&state.data_root, &order, Utc::now())?;
        let request = kis_rest::prepare_n18_request(&self.client, &creds, &order)?;
        let raw = request
            .body()
            .and_then(|b| b.as_bytes())
            .context("prepared byte body")?;
        if raw.len() > MAX_BODY {
            bail!("prepared body limit")
        };
        let command = Command {
            id: String::new(),
            provider: d.provider,
            profile: d.profile,
            account: format!("{account}|{product}"),
            market: "kr".into(),
            venue: d.venue,
            phase: d.phase,
            symbol: d.symbol,
            side: d.side,
            operation: d.operation,
            original_order: d.original_order,
            quantity: d.quantity.to_string(),
            price: d.price.to_string(),
            order_type: d.order_type,
            path: kis_rest::order_path().into(),
            tr: kis_rest::order_tr_id(mode, side).into(),
            body_digest: digest(raw),
            credential_digest: wire_binding(&request),
            policy_revision: String::new(),
            expires_at: "0001-01-01T00:00:00Z".into(),
            issuer_boot: String::new(),
            egress: "core-engine".into(),
            egress_boot: self.boot.clone(),
            named_exemption: "n18_supervised_legacy_phase_only".into(),
            execution_window: Some(window),
        };
        let handle = random_id()?;
        let mut wires = self.wires.lock().expect("prepared mutex");
        wires.retain(|_, v| v.deadline > Instant::now());
        if wires.len() >= 128 {
            bail!("n18 prepared capacity")
        };
        wires.insert(
            handle.clone(),
            Wire {
                command: command.clone(),
                request,
                deadline: Instant::now() + Duration::from_secs(60),
            },
        );
        Ok(Prepared { handle, command })
    }
    async fn consume(&self, c: &Command) -> Result<()> {
        let claim = json!({"id":c.id,"digest":c.digest(),"issuer_boot":c.issuer_boot,"egress":c.egress,"egress_boot":c.egress_boot});
        let raw = serde_json::to_vec(&claim)?;
        let response = self
            .client
            .post(format!(
                "{}/internal/n18/consume",
                self.issuer.trim_end_matches('/')
            ))
            .timeout(Duration::from_secs(10))
            .header("Content-Type", "application/json")
            .header("X-N18-Signature", sign(&self.key, "consume", &raw))
            .body(raw.clone())
            .send()
            .await?;
        let status = response.status();
        let signature = response
            .headers()
            .get("X-N18-Signature")
            .and_then(|h| h.to_str().ok())
            .unwrap_or("")
            .to_owned();
        let body = limited_response(response, MAX_BODY).await?;
        if !status.is_success() || !verify(&self.key, "consume:response", &body, &signature) {
            bail!("n18 issuer response authentication failed")
        };
        let v = guard::strict_json(&body)?;
        if v["request_digest"] != digest(&raw) {
            bail!("n18 issuer denied grant");
        }
        if v["ok"] != true {
            if let Ok(d) = serde_json::from_value::<guard::Denial>(v["denial"].clone()) {
                if !d.sent {
                    return Err(d.into());
                }
            }
            bail!("n18 issuer denied grant");
        };
        Ok(())
    }
    fn finish_session_not_sent(&self, c: &Command, dir: &Path, entered: bool) -> Result<Observed> {
        let now = Utc::now();
        let window = c.execution_window.context("no-send window missing")?;
        let code = window.expiry_code(now);
        if entered || code.is_none() {
            self.halt();
            bail!("n18 no-send phase invalid");
        }
        let result = Observed {
            order_response:None,
            phase: "pre_send_rejected".into(),
            code: code.unwrap().into(),
            message: if code == Some("order_input_expired") {
                "전송 안 됨(판정 입력 만료)"
            } else {
                "전송 안 됨(세션 종료)"
            }
            .into(),
            session: None,
            request_id: c.id.clone(),
            sent: false,
            outcome: "not_sent".into(),
            http_status: 0,
            request_sha256: c.body_digest.clone(),
            response_sha256: digest(&[]),
            sent_at: String::new(),
            completed_at: now.to_rfc3339_opts(chrono::SecondsFormat::Nanos, true),
            evidence_persisted: false,
        };
        if let Err(e) = exclusive(&dir.join("response.private.bin"), &[])
            .and_then(|_| exclusive(&dir.join("result.json"), &serde_json::to_vec(&result)?))
        {
            self.halt();
            return Err(e);
        }
        Ok(result)
    }
    async fn submit(&self, s: Submission) -> Result<Observed> {
        let wire = self
            .wires
            .lock()
            .expect("prepared mutex")
            .remove(&s.handle)
            .context("n18 prepared wire unavailable")?;
        let c = s.command;
        if wire.command.wire_fields() != c.wire_fields()
            || c.id.len() != 64
            || !c.id.bytes().all(|b| b.is_ascii_hexdigit())
            || c.issuer_boot.is_empty()
        {
            return Err(guard::invalid());
        };
        self.check_deadline(&c, wire.deadline)?;
        if self.symbol_locked(&c) {
            bail!("n18_symbol_reconcile_locked")
        }
        let raw = wire
            .request
            .body()
            .and_then(|b| b.as_bytes())
            .context("prepared body")?;
        if digest(raw) != c.body_digest
            || wire_binding(&wire.request) != c.credential_digest
            || wire.request.url().path() != c.path
        {
            return Err(guard::invalid());
        };
        let command_bytes = serde_json::to_vec(&c)?;
        let binding = wire_binding_bytes(&wire.request);
        if command_bytes.len() > MAX_BODY || binding.len() > MAX_BODY {
            bail!("n18 evidence command/binding limit")
        }
        let dir = self.root.join(&c.id);
        fs::DirBuilder::new().mode(0o700).create(&dir)?;
        sync_dir(&self.root)?;
        exclusive(&dir.join("command.private.json"), &command_bytes)?;
        exclusive(&dir.join("request.private.json"), raw)?;
        exclusive(&dir.join("binding.private.json"), &binding)?;
        exclusive(
            &dir.join("attempt.json"),
            &serde_json::to_vec(
                &json!({"request_id":c.id,"digest":c.digest(),"issuer_boot":c.issuer_boot,"egress_boot":c.egress_boot,"phase":"pre_send","attempt_at":Utc::now().to_rfc3339()}),
            )?,
        )?;
        if let Err(e) = self.consume(&c).await {
            if session_rejected(&e) {
                return self.finish_session_not_sent(&c, &dir, false);
            }
            self.halt();
            return Err(e);
        };
        if let Err(e) = self.check_deadline(&c, wire.deadline) {
            if session_rejected(&e) {
                return self.finish_session_not_sent(&c, &dir, false);
            }
            self.halt();
            return Err(e);
        };
        let sent_at = Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Nanos, true);
        let response = self.client.execute(wire.request).await;
        let mut status = 0u16;
        let mut unknown = false;
        let mut raw = Vec::new();
        match response {
            Ok(response) => {
                status = response.status().as_u16();
                match limited_response(response, MAX_RESPONSE).await {
                    Ok(v) => raw = v,
                    Err(_) => unknown = true,
                }
            }
            Err(_) => unknown = true,
        }
        let decision=crate::order_response::classify(&c.provider,&c.path,&c.tr,status,&raw,!unknown);
        unknown=decision.outcome==crate::order_response::UNKNOWN;
        let scope = command_scope(&self.scope_key, &c);
        let lock_command = c.clone();
        let mut result = Observed {
            order_response:Some(decision.clone()),
            phase: "send_entered".into(),
            code: decision.code.clone(),
            message: decision.message.clone(),
            session: guard::record_response(
                c.execution_window,
                Utc::now(),
                status,
                Some(&decision),
            ),
            request_id: c.id.clone(),
            sent: true,
            outcome: if unknown {
                "outcome_unknown"
            } else if decision.outcome==crate::order_response::REJECTED {
                "rejected"
            } else {
                "observed"
            }
            .into(),
            http_status: status,
            request_sha256: c.body_digest,
            response_sha256: digest(&raw),
            sent_at,
            completed_at: Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Nanos, true),
            evidence_persisted: false,
        };
        if exclusive(&dir.join("response.private.bin"), &raw).is_err() {
            self.halt();
            result.outcome = "outcome_unknown".into();
            let mut unproven=decision.unproven();unproven.evidence_unavailable=true;
            result.order_response=Some(unproven);
            return Ok(result);
        };
        if exclusive(&dir.join("result.json"), &serde_json::to_vec(&result)?).is_err() {
            self.halt();
            result.outcome = "outcome_unknown".into();
            result.order_response=Some(decision.unproven());
            return Ok(result);
        };
        if unknown {
            // D2: complete evidence freezes only this exact symbol scope. A
            // failure to persist the lock is store damage and still HALTs.
            if let Err(error) = write_symbol_lock(&self.root, &self.scope_key, &scope, &lock_command) {
                self.halt();
                return Err(error);
            }
            self.locks
                .lock()
                .expect("lock mutex")
                .insert(scope);
        };
        result.evidence_persisted = true;
        Ok(result)
    }
}
fn wire_binding(request: &reqwest::Request) -> String {
    digest(&wire_binding_bytes(request))
}
fn wire_binding_bytes(request: &reqwest::Request) -> Vec<u8> {
    let mut headers = std::collections::BTreeMap::<String, Vec<String>>::new();
    for (k, v) in request.headers() {
        headers
            .entry(k.to_string())
            .or_default()
            .push(v.to_str().unwrap_or("").to_owned());
    }
    serde_json::to_vec(&json!({"url":request.url().as_str(),"headers":headers})).expect("wire JSON")
}
async fn limited_response(mut response: reqwest::Response, limit: usize) -> Result<Vec<u8>> {
    let mut raw = Vec::new();
    while let Some(chunk) = response.chunk().await? {
        if raw.len() + chunk.len() > limit {
            bail!("n18 response body limit")
        };
        raw.extend_from_slice(&chunk)
    }
    Ok(raw)
}
fn supervisor() -> Option<&'static Supervisor> {
    static VALUE: OnceLock<Option<Supervisor>> = OnceLock::new();
    VALUE.get_or_init(|| Supervisor::load().ok()).as_ref()
}
pub(crate) fn readiness() -> Value {
    json!({"available":supervisor().is_some_and(|s|! *s.halted.lock().expect("halt mutex"))})
}
fn authorized<'a>(headers: &HeaderMap, body: &[u8], purpose: &str) -> Option<&'a Supervisor> {
    let s = supervisor()?;
    let signature = headers.get("X-N18-Signature")?.to_str().ok()?;
    if body.len() > MAX_BODY || !verify(&s.key, purpose, body, signature) {
        return None;
    };
    Some(s)
}
fn session_rejected(e: &anyhow::Error) -> bool {
    e.downcast_ref::<guard::Denial>().is_some_and(|d| {
        !d.sent && (d.code == "order_session_ended" || d.code == "order_input_expired")
    })
}
fn signed_denial_response(
    s: &Supervisor,
    purpose: &str,
    request: &[u8],
    denial: &guard::Denial,
) -> Response {
    let raw = serde_json::to_vec(&json!({"request_digest":digest(request),"ok":false,"error":"n18_internal_request_denied","denial":denial})).expect("denial JSON");
    let sig = sign(&s.key, &format!("{purpose}:response"), &raw);
    (
        StatusCode::OK,
        [
            ("Content-Type", "application/json".to_string()),
            ("X-N18-Signature", sig),
        ],
        raw,
    )
        .into_response()
}
fn response(s: &Supervisor, purpose: &str, request: &[u8], result: Result<Value>) -> Response {
    let value = match result {
        Ok(v) => json!({"request_digest":digest(request),"ok":true,"payload":v}),
        Err(e) => {
            if let Some(denial) = e.downcast_ref::<guard::Denial>() {
                return signed_denial_response(s, purpose, request, denial);
            }
            json!({"request_digest":digest(request),"ok":false,"error":"n18_internal_request_denied"})
        }
    };
    let raw = serde_json::to_vec(&value).expect("RPC JSON");
    let sig = sign(&s.key, &format!("{purpose}:response"), &raw);
    (
        StatusCode::OK,
        [
            ("Content-Type", "application/json".to_owned()),
            ("X-N18-Signature", sig),
        ],
        raw,
    )
        .into_response()
}
pub(crate) async fn prepare(
    State(state): State<Arc<EngineState>>,
    headers: HeaderMap,
    body: Bytes,
) -> Response {
    let Some(s) = authorized(&headers, &body, "prepare") else {
        return StatusCode::FORBIDDEN.into_response();
    };
    let result = async {
        let draft = serde_json::from_value(guard::strict_json(&body)?)?;
        Ok(serde_json::to_value(s.prepare(&state, draft).await?)?)
    }
    .await;
    response(s, "prepare", &body, result)
}
pub(crate) async fn submit(headers: HeaderMap, body: Bytes) -> Response {
    if !crate::live_orders::enabled() {
        return (
            StatusCode::FORBIDDEN,
            axum::Json(crate::live_orders::error_json()),
        )
            .into_response();
    }
    let Some(s) = authorized(&headers, &body, "submit") else {
        return StatusCode::FORBIDDEN.into_response();
    };
    let result = async {
        let submission = serde_json::from_value(guard::strict_json(&body)?)?;
        let result=s.submit(submission).await?;
        let mut public=serde_json::to_value(&result)?;
        if let Some(decision)=&result.order_response {
            let mut projected=decision.public_projection();if !projected.evidence_unavailable { projected.evidence_ref=format!("n18:{}",result.request_id); }
            public["code"]=projected.code.clone().into();
            public["order_response"]=serde_json::to_value(projected)?;
        }
        Ok(public)
    }
    .await;
    response(s, "submit", &body, result)
}
