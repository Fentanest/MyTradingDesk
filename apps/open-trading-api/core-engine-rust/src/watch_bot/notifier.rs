//! D541·D542 외부 알림 채널(HTTPS Webhook·Telegram Bot).
//!
//! 보안 계약: 비밀값(웹훅 URL·텔레그램 토큰·chat_id)은 `0600` 전용 파일에만 두고 API에는 마스킹 값만
//! 낸다. 전송은 `https://` 만, DNS로 얻은 모든 주소가 사설·예약 대역이 아닐 때만, 검증된 주소로 고정해
//! (재바인딩 차단) 보낸다. 프록시·리디렉션 없음, 오류 문구에는 URL·토큰을 싣지 않는다. 본문은 허용
//! 필드(`ExternalAlertPayload`)만 담고 사유 문구는 정화한다. 발송은 워크스페이스 커밋 뒤 bounded
//! 채널로 넘기며(`try_send`) 주문·평가 루프를 막지 않는다.

use std::collections::HashMap;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr};
use std::path::PathBuf;
use std::sync::Mutex;
use std::time::Duration;

use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use tokio::sync::mpsc;

use super::lifecycle::now_rfc3339;
use super::model::{WatchBotEvent, WatchBotWorkspaceFile};

pub(crate) const ALERT_KINDS: [&str; 7] = [
    "order_filled",
    "order_rejected",
    "protective_exit",
    "risk_trip",
    "buy_halt",
    "kill_switch",
    "system_error",
];
const TELEGRAM_BASE: &str = "https://api.telegram.org";
const QUEUE_CAPACITY: usize = 256;
const SEND_TIMEOUT: Duration = Duration::from_secs(5);
const RECENT_EVENTS: usize = 30;

fn all_kinds() -> Vec<String> {
    ALERT_KINDS.iter().map(|k| k.to_string()).collect()
}

// ─────────────────────────── 대시보드 피드 ───────────────────────────

/// 최근 알림 이벤트 30건 — 순번과 알림 분류가 모두 있는 이벤트만(정보성 이벤트가 알림을 밀어내지 않게),
/// `(seq, timestamp)` 내림차순.
pub(super) fn recent_events(workspace: &WatchBotWorkspaceFile) -> Vec<WatchBotEvent> {
    let mut rows: Vec<WatchBotEvent> = workspace
        .jobs
        .iter()
        .flat_map(|job| {
            job.events.iter().filter(|e| e.seq.is_some() && e.alert_kind.is_some()).map(move |e| {
                let mut e = e.clone();
                e.job_id = Some(job.config.id.clone());
                e.job_name = Some(job.config.name.clone());
                e
            })
        })
        .collect();
    rows.sort_by(|a, b| (b.seq, &b.timestamp).cmp(&(a.seq, &a.timestamp)));
    rows.truncate(RECENT_EVENTS);
    rows
}

// ─────────────────────────── 설정 파일 ───────────────────────────

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub(crate) struct ChannelStatus {
    #[serde(default)]
    pub last_attempt_at: Option<String>,
    #[serde(default)]
    pub last_success_at: Option<String>,
    #[serde(default)]
    pub last_error: Option<String>,
    #[serde(default)]
    pub consecutive_failures: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct NotificationFile {
    #[serde(default)]
    webhook_enabled: bool,
    #[serde(default)]
    webhook_url: String,
    #[serde(default)]
    telegram_enabled: bool,
    #[serde(default)]
    telegram_bot_token: String,
    #[serde(default)]
    telegram_chat_id: String,
    #[serde(default = "all_kinds")]
    enabled_alert_kinds: Vec<String>,
    #[serde(default)]
    last_dispatched_event_seq: u64,
    #[serde(default)]
    webhook_status: ChannelStatus,
    #[serde(default)]
    telegram_status: ChannelStatus,
}

impl Default for NotificationFile {
    fn default() -> Self {
        Self {
            webhook_enabled: false,
            webhook_url: String::new(),
            telegram_enabled: false,
            telegram_bot_token: String::new(),
            telegram_chat_id: String::new(),
            enabled_alert_kinds: all_kinds(),
            last_dispatched_event_seq: 0,
            webhook_status: ChannelStatus::default(),
            telegram_status: ChannelStatus::default(),
        }
    }
}

impl NotificationFile {
    fn webhook_active(&self) -> bool {
        self.webhook_enabled && !self.webhook_url.is_empty()
    }
    fn telegram_active(&self) -> bool {
        self.telegram_enabled && !self.telegram_bot_token.is_empty() && !self.telegram_chat_id.is_empty()
    }
    fn any_active(&self) -> bool {
        self.webhook_active() || self.telegram_active()
    }
}

static FILE_LOCK: Mutex<()> = Mutex::new(());

fn settings_path(data_root: &str) -> PathBuf {
    PathBuf::from(data_root).join("auto-trading").join("notification-settings.json")
}

/// 파일이 없으면 기본값, 있는데 읽기·해석에 실패하면 오류 — 손상된 파일을 기본값으로 덮어 비밀값을 지우지 않는다.
fn read_file_checked(data_root: &str) -> Result<NotificationFile, String> {
    match std::fs::read(settings_path(data_root)) {
        Ok(raw) => serde_json::from_slice(&raw)
            .map_err(|_| "알림 설정 파일이 손상되어 읽을 수 없습니다. 파일을 확인하세요".to_string()),
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(NotificationFile::default()),
        Err(_) => Err("알림 설정 파일을 읽지 못했습니다".to_string()),
    }
}

/// 재기동 시 이벤트 순번 시드용: 마지막으로 발송한 순번(읽을 수 없으면 0).
pub(super) fn load_dispatched_cursor(data_root: &str) -> u64 {
    let _guard = FILE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
    read_file_checked(data_root).map(|f| f.last_dispatched_event_seq).unwrap_or(0)
}

/// 임시 파일(`0600`) → fsync → 원자 교체. 비밀값 파일이므로 권한을 항상 `0600`으로 맞춘다.
fn write_file(data_root: &str, file: &NotificationFile) -> Result<(), String> {
    use std::io::Write;
    use std::os::unix::fs::{OpenOptionsExt, PermissionsExt};
    let path = settings_path(data_root);
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent).map_err(|_| "알림 설정 저장 실패".to_string())?;
    }
    let tmp = path.with_extension("json.tmp");
    let bytes = serde_json::to_vec_pretty(file).map_err(|_| "알림 설정 저장 실패".to_string())?;
    let result = (|| -> std::io::Result<()> {
        let mut handle = std::fs::OpenOptions::new()
            .write(true)
            .create(true)
            .truncate(true)
            .mode(0o600)
            .open(&tmp)?;
        handle.set_permissions(std::fs::Permissions::from_mode(0o600))?;
        handle.write_all(&bytes)?;
        handle.sync_all()?;
        std::fs::rename(&tmp, &path)?;
        Ok(())
    })();
    if result.is_err() {
        let _ = std::fs::remove_file(&tmp);
    }
    result.map_err(|_| "알림 설정 저장 실패".to_string())
}

// ─────────────────────────── 마스킹·API ───────────────────────────

/// 앞 4자 + `…` + 길이. 짧은 값은 앞부분 없이 길이만.
fn mask(value: &str) -> Option<String> {
    let len = value.chars().count();
    if len == 0 {
        return None;
    }
    if len <= 8 {
        return Some(format!("…({len})"));
    }
    let head: String = value.chars().take(4).collect();
    Some(format!("{head}…({len})"))
}

fn view(file: &NotificationFile) -> Value {
    json!({
        "webhook_enabled": file.webhook_enabled,
        "webhook_configured": !file.webhook_url.is_empty(),
        "webhook_url_masked": mask(&file.webhook_url),
        "telegram_enabled": file.telegram_enabled,
        "telegram_configured": !file.telegram_bot_token.is_empty() && !file.telegram_chat_id.is_empty(),
        "telegram_bot_token_masked": mask(&file.telegram_bot_token),
        "telegram_chat_id_masked": mask(&file.telegram_chat_id),
        "enabled_alert_kinds": file.enabled_alert_kinds,
        "available_alert_kinds": ALERT_KINDS,
        "delivery_status": {
            "webhook": file.webhook_status,
            "telegram": file.telegram_status,
            "last_dispatched_event_seq": file.last_dispatched_event_seq,
        },
    })
}

pub(crate) fn settings_view(data_root: &str) -> Result<Value, String> {
    let _guard = FILE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
    read_file_checked(data_root).map(|file| view(&file))
}

#[derive(Debug, Default, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct NotificationSettingsRequest {
    // 게이트웨이가 항상 붙이는 식별 필드: 알림 설정은 데이터 루트 단위라 값은 쓰지 않고 수락만 한다.
    #[allow(dead_code)]
    #[serde(default)]
    pub user_id: Option<String>,
    #[serde(default)]
    #[allow(dead_code)]
    pub mode: Option<String>,
    #[serde(default)]
    #[allow(dead_code)]
    pub workspace_kind: Option<String>,
    #[serde(default)]
    pub webhook_enabled: Option<bool>,
    #[serde(default)]
    pub webhook_url: Option<String>,
    #[serde(default)]
    pub clear_webhook_url: bool,
    #[serde(default)]
    pub telegram_enabled: Option<bool>,
    #[serde(default)]
    pub telegram_bot_token: Option<String>,
    #[serde(default)]
    pub telegram_chat_id: Option<String>,
    #[serde(default)]
    pub clear_telegram_token: bool,
    #[serde(default)]
    pub clear_telegram_chat_id: bool,
    #[serde(default)]
    pub enabled_alert_kinds: Option<Vec<String>>,
}

fn valid_telegram_token(token: &str) -> bool {
    let Some((id, secret)) = token.split_once(':') else { return false };
    !id.is_empty()
        && id.len() <= 20
        && id.bytes().all(|b| b.is_ascii_digit())
        && secret.len() >= 20
        && secret.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-')
}

fn valid_chat_id(chat: &str) -> bool {
    let digits = chat.strip_prefix('-').unwrap_or(chat);
    (!digits.is_empty() && digits.len() <= 20 && digits.bytes().all(|b| b.is_ascii_digit()))
        || (chat.starts_with('@') && chat.len() > 1 && chat.len() <= 64
            && chat[1..].bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_'))
}

pub(crate) fn update_settings(data_root: &str, request: NotificationSettingsRequest) -> Result<Value, String> {
    let _guard = FILE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
    let mut file = read_file_checked(data_root)?;
    let was_active = file.any_active();

    if request.clear_webhook_url {
        file.webhook_url.clear();
        file.webhook_enabled = false;
        file.webhook_status = ChannelStatus::default();
    }
    if let Some(url) = request.webhook_url.as_deref().map(str::trim).filter(|u| !u.is_empty()) {
        validate_webhook_url(url)?;
        file.webhook_url = url.to_string();
        file.webhook_status = ChannelStatus::default();
    }
    if request.clear_telegram_token {
        file.telegram_bot_token.clear();
        file.telegram_enabled = false;
        file.telegram_status = ChannelStatus::default();
    }
    if request.clear_telegram_chat_id {
        file.telegram_chat_id.clear();
        file.telegram_enabled = false;
    }
    if let Some(token) = request.telegram_bot_token.as_deref().map(str::trim).filter(|t| !t.is_empty()) {
        if !valid_telegram_token(token) {
            return Err("텔레그램 봇 토큰 형식이 올바르지 않습니다".to_string());
        }
        file.telegram_bot_token = token.to_string();
        file.telegram_status = ChannelStatus::default();
    }
    if let Some(chat) = request.telegram_chat_id.as_deref().map(str::trim).filter(|c| !c.is_empty()) {
        if !valid_chat_id(chat) {
            return Err("텔레그램 채팅 ID 형식이 올바르지 않습니다".to_string());
        }
        file.telegram_chat_id = chat.to_string();
    }
    if let Some(enabled) = request.webhook_enabled {
        if enabled && file.webhook_url.is_empty() {
            return Err("웹훅 URL을 먼저 입력하세요".to_string());
        }
        file.webhook_enabled = enabled;
    }
    if let Some(enabled) = request.telegram_enabled {
        if enabled && (file.telegram_bot_token.is_empty() || file.telegram_chat_id.is_empty()) {
            return Err("텔레그램 봇 토큰과 채팅 ID를 먼저 입력하세요".to_string());
        }
        file.telegram_enabled = enabled;
    }
    if let Some(kinds) = request.enabled_alert_kinds {
        if kinds.iter().any(|k| !ALERT_KINDS.contains(&k.as_str())) {
            return Err("알 수 없는 알림 유형이 있습니다".to_string());
        }
        let mut unique = Vec::new();
        for kind in kinds {
            if !unique.contains(&kind) {
                unique.push(kind);
            }
        }
        file.enabled_alert_kinds = unique;
    }
    // 꺼져 있던 알림을 켤 때는 그 시점 이전의 이벤트를 소급 발송하지 않는다.
    if !was_active && file.any_active() {
        file.last_dispatched_event_seq = file.last_dispatched_event_seq.max(super::lifecycle::current_event_seq());
    }
    write_file(data_root, &file)?;
    refresh_entry(data_root, &file);
    Ok(view(&file))
}

// ─────────────────────────── 네트워크 정책(SSRF) ───────────────────────────

fn in_v4(ip: Ipv4Addr, base: [u8; 4], prefix: u32) -> bool {
    let mask = if prefix == 0 { 0 } else { u32::MAX << (32 - prefix) };
    (u32::from(ip) & mask) == (u32::from(Ipv4Addr::from(base)) & mask)
}

pub(crate) fn blocked_v4(ip: Ipv4Addr) -> bool {
    const BLOCKED: [([u8; 4], u32); 15] = [
        ([0, 0, 0, 0], 8),
        ([10, 0, 0, 0], 8),
        ([100, 64, 0, 0], 10),
        ([127, 0, 0, 0], 8),
        ([169, 254, 0, 0], 16),
        ([172, 16, 0, 0], 12),
        ([192, 0, 0, 0], 24),
        ([192, 0, 2, 0], 24),
        ([192, 88, 99, 0], 24),
        ([192, 168, 0, 0], 16),
        ([198, 18, 0, 0], 15),
        ([198, 51, 100, 0], 24),
        ([203, 0, 113, 0], 24),
        ([224, 0, 0, 0], 4),
        ([240, 0, 0, 0], 4),
    ];
    BLOCKED.iter().any(|(base, prefix)| in_v4(ip, *base, *prefix))
}

pub(crate) fn blocked_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => blocked_v4(v4),
        IpAddr::V6(v6) => {
            let seg = v6.segments();
            let octets = v6.octets();
            let embedded = |bytes: [u8; 4]| blocked_v4(Ipv4Addr::from(bytes));
            if v6 == Ipv6Addr::UNSPECIFIED || v6 == Ipv6Addr::LOCALHOST {
                return true;
            }
            // ::ffff:0:0/96 (IPv4-mapped), 64:ff9b::/96 (NAT64), ::/96 (IPv4-compatible): 안의 IPv4 로 판정.
            if seg[..5] == [0, 0, 0, 0, 0] && seg[5] == 0xffff {
                return embedded([octets[12], octets[13], octets[14], octets[15]]);
            }
            // 64:ff9b:1::/48 (로컬 NAT64), 2002::/16 (6to4), 2001::/32 (Teredo): 임의 IPv4 로 넘어가는 전환 대역.
            if (seg[0] == 0x64 && seg[1] == 0xff9b && seg[2] == 1)
                || seg[0] == 0x2002
                || (seg[0] == 0x2001 && seg[1] == 0)
            {
                return true;
            }
            if seg[0] == 0x64 && seg[1] == 0xff9b && seg[2..6] == [0, 0, 0, 0] {
                return embedded([octets[12], octets[13], octets[14], octets[15]]);
            }
            if seg[..6] == [0, 0, 0, 0, 0, 0] {
                return embedded([octets[12], octets[13], octets[14], octets[15]]);
            }
            seg[..4] == [0x100, 0, 0, 0] // 100::/64
                || (seg[0] == 0x2001 && seg[1] == 0x0db8) // 2001:db8::/32
                || (seg[0] & 0xfe00) == 0xfc00 // fc00::/7
                || (seg[0] & 0xffc0) == 0xfe80 // fe80::/10
                || (seg[0] & 0xff00) == 0xff00 // ff00::/8
        }
    }
}

enum Host {
    Ip(IpAddr),
    Domain(String),
}

fn host_of(url: &reqwest::Url) -> Option<Host> {
    let raw = url.host_str()?;
    let trimmed = raw.trim_start_matches('[').trim_end_matches(']');
    if trimmed.is_empty() {
        return None;
    }
    Some(match trimmed.parse::<IpAddr>() {
        Ok(ip) => Host::Ip(ip),
        Err(_) => Host::Domain(trimmed.to_string()),
    })
}

/// 사용자 입력 URL 검사: `https` 만, userinfo·빈 호스트 거부, 리터럴 IP 는 차단 대역 거부.
pub(crate) fn validate_webhook_url(raw: &str) -> Result<reqwest::Url, String> {
    let url = reqwest::Url::parse(raw).map_err(|_| "웹훅 URL 형식이 올바르지 않습니다".to_string())?;
    if url.scheme() != "https" {
        return Err("웹훅 URL은 https:// 만 허용합니다".to_string());
    }
    if !url.username().is_empty() || url.password().is_some() {
        return Err("웹훅 URL에 사용자 정보를 넣을 수 없습니다".to_string());
    }
    match host_of(&url) {
        None => return Err("웹훅 URL에 호스트가 없습니다".to_string()),
        Some(Host::Ip(ip)) if blocked_ip(ip) => {
            return Err("내부·예약 주소로는 보낼 수 없습니다".to_string())
        }
        _ => {}
    }
    Ok(url)
}

#[derive(Clone, Copy)]
enum NetPolicy {
    Strict,
    /// 시험 전용: 로컬 모의 서버(http·루프백)를 허용한다. 그 밖의 안전 설정(no_proxy·리디렉션 금지·
    /// 타임아웃·오류 정화)은 같다.
    #[cfg(test)]
    TestLoopback,
}

impl NetPolicy {
    fn strict(self) -> bool {
        matches!(self, NetPolicy::Strict)
    }
}

/// 오류는 분류된 고정 문구만 낸다 — URL·토큰·응답 본문이 들어갈 길이 없다.
async fn post_json(url: &reqwest::Url, body: Vec<u8>, policy: NetPolicy) -> Result<(), String> {
    if policy.strict() && url.scheme() != "https" {
        return Err("https 가 아닌 주소는 보내지 않습니다".to_string());
    }
    let host = host_of(url).ok_or_else(|| "호스트가 없습니다".to_string())?;
    let port = url.port_or_known_default().ok_or_else(|| "포트를 알 수 없습니다".to_string())?;
    let (addrs, domain): (Vec<SocketAddr>, Option<String>) = match host {
        Host::Ip(ip) => (vec![SocketAddr::new(ip, port)], None),
        Host::Domain(domain) => {
            let resolved = tokio::time::timeout(SEND_TIMEOUT, tokio::net::lookup_host((domain.as_str(), port)))
                .await
                .map_err(|_| "주소 조회 시간 초과".to_string())?
                .map_err(|_| "주소 조회 실패".to_string())?;
            (resolved.collect(), Some(domain))
        }
    };
    if addrs.is_empty() {
        return Err("주소 조회 결과가 없습니다".to_string());
    }
    if policy.strict() && addrs.iter().any(|addr| blocked_ip(addr.ip())) {
        return Err("내부·예약 주소로는 보낼 수 없습니다".to_string());
    }
    let mut builder = reqwest::Client::builder()
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(SEND_TIMEOUT)
        .connect_timeout(SEND_TIMEOUT);
    if let Some(domain) = &domain {
        // 검증한 주소로 연결을 고정해 요청 시점의 재조회(DNS 재바인딩)를 막는다.
        builder = builder.resolve_to_addrs(domain, &addrs);
    }
    let client = builder.build().map_err(|_| "전송 준비 실패".to_string())?;
    let response = client
        .post(url.clone())
        .header(reqwest::header::CONTENT_TYPE, "application/json")
        .body(body)
        .send()
        .await
        .map_err(|err| {
            let err = err.without_url();
            if err.is_timeout() {
                "전송 시간 초과".to_string()
            } else if err.is_connect() {
                "연결 실패".to_string()
            } else {
                "전송 실패".to_string()
            }
        })?;
    let status = response.status();
    if status.is_success() {
        Ok(())
    } else {
        Err(format!("HTTP {}", status.as_u16()))
    }
}

async fn send_webhook(url: &str, payload: &ExternalAlertPayload, policy: NetPolicy) -> Result<(), String> {
    let parsed = if policy.strict() {
        validate_webhook_url(url)?
    } else {
        reqwest::Url::parse(url).map_err(|_| "웹훅 URL 형식이 올바르지 않습니다".to_string())?
    };
    let mut body = serde_json::to_value(payload).map_err(|_| "본문 생성 실패".to_string())?;
    body["text"] = Value::String(payload.summary());
    post_json(&parsed, serde_json::to_vec(&body).map_err(|_| "본문 생성 실패".to_string())?, policy).await
}

async fn send_telegram_to(
    base: &str,
    token: &str,
    chat_id: &str,
    payload: &ExternalAlertPayload,
    policy: NetPolicy,
) -> Result<(), String> {
    if policy.strict() && base != TELEGRAM_BASE {
        return Err("텔레그램 호스트가 고정 주소와 다릅니다".to_string());
    }
    let url = reqwest::Url::parse(&format!("{base}/bot{token}/sendMessage"))
        .map_err(|_| "텔레그램 주소 생성 실패".to_string())?;
    let body = serde_json::to_vec(&json!({"chat_id": chat_id, "text": payload.summary()}))
        .map_err(|_| "본문 생성 실패".to_string())?;
    post_json(&url, body, policy).await
}

// ─────────────────────────── 본문(D542) ───────────────────────────

/// 외부로 나가는 본문의 허용 목록. 이 구조체에 없는 값은 어떤 경로로도 나가지 않는다.
#[derive(Debug, Clone, Serialize, PartialEq)]
pub(crate) struct ExternalAlertPayload {
    pub alert_kind: String,
    pub stock_code: Option<String>,
    pub stock_name: Option<String>,
    pub job_name: Option<String>,
    pub price: Option<f64>,
    pub quantity: Option<u64>,
    pub reason: String,
    pub occurred_at: String,
    pub dry_run: bool,
}

fn kind_label(kind: &str) -> &'static str {
    match kind {
        "order_filled" => "주문 체결",
        "order_rejected" => "주문 거절·실패",
        "protective_exit" => "보호 청산",
        "risk_trip" => "리스크 서킷",
        "buy_halt" => "신규 매수 중지",
        "kill_switch" => "전체 주문 중지",
        "system_error" => "시스템 오류",
        _ => "알림",
    }
}

impl ExternalAlertPayload {
    pub(crate) fn from_event(event: &WatchBotEvent, kind: &str) -> Self {
        Self {
            alert_kind: kind.to_string(),
            stock_code: event.stock_code.as_deref().map(|v| sanitize_text(v, 16)),
            stock_name: event.stock_name.as_deref().map(|v| sanitize_text(v, 60)),
            job_name: event.job_name.as_deref().map(|v| sanitize_text(v, 60)),
            price: event.price.filter(|p| p.is_finite()),
            quantity: event.quantity,
            reason: sanitize_text(&event.message, 200),
            occurred_at: event.timestamp.clone(),
            dry_run: event.dry_run,
        }
    }

    pub(crate) fn summary(&self) -> String {
        let mut parts = vec![format!(
            "{}{}",
            if self.dry_run { "[모의] " } else { "" },
            kind_label(&self.alert_kind)
        )];
        match (&self.stock_name, &self.stock_code) {
            (Some(name), Some(code)) if !name.is_empty() => parts.push(format!("{name}({code})")),
            (_, Some(code)) if !code.is_empty() => parts.push(code.clone()),
            _ => {}
        }
        if let Some(job) = self.job_name.as_deref().filter(|j| !j.is_empty()) {
            parts.push(format!("작업 {job}"));
        }
        if let Some(price) = self.price {
            parts.push(format!("가격 {price}"));
        }
        if let Some(quantity) = self.quantity {
            parts.push(format!("수량 {quantity}"));
        }
        parts.push(format!("사유 {}", self.reason));
        parts.push(self.occurred_at.clone());
        parts.join(" · ")
    }
}

const SENSITIVE_WORDS: [&str; 20] = [
    "잔고", "예수금", "총자산", "평가금", "자산 총액", "계좌", "hts", "비밀", "토큰", "token", "secret",
    "password", "appkey", "app_key", "apikey", "webhook", "account", "cano", "acnt", "acct",
];

fn is_path_start(rest: &str) -> bool {
    const ROOTS: [&str; 14] = [
        "/home/", "/app/", "/root/", "/data/", "/tmp/", "/var/", "/etc/", "/usr/", "/opt/", "/mnt/",
        "/srv/", "/Users/", "/run/", "/proc/",
    ];
    if ROOTS.iter().any(|root| rest.starts_with(root)) {
        return true;
    }
    let bytes = rest.as_bytes();
    bytes.len() >= 3 && bytes[0].is_ascii_alphabetic() && bytes[1] == b':' && (bytes[2] == b'\\' || bytes[2] == b'/')
}

/// 사유·이름 문구에서 비밀값 모양(URL·경로·토큰·긴 키·계좌번호 모양)을 지우고, 잔고·계좌·비밀을 말하는
/// 문구는 통째로 생략한다. 길이는 `max_chars` 로 자른다.
pub(crate) fn sanitize_text(input: &str, max_chars: usize) -> String {
    let lowered = input.to_lowercase();
    if SENSITIVE_WORDS.iter().any(|word| lowered.contains(word)) {
        return "민감 정보가 포함될 수 있어 사유를 생략했습니다".to_string();
    }
    let mut out = String::new();
    for token in input.split_inclusive(char::is_whitespace) {
        let word = token.trim_end();
        let tail = &token[word.len()..];
        let lower = word.to_lowercase();
        let digits_run = {
            let mut longest = 0;
            let mut current = 0;
            for b in word.bytes() {
                if b.is_ascii_digit() {
                    current += 1;
                    longest = longest.max(current);
                } else {
                    current = 0;
                }
            }
            longest
        };
        let has_acct_shape = word.split(|c: char| !c.is_ascii_digit() && c != '-').any(|part| {
            let groups: Vec<&str> = part.split('-').collect();
            groups.len() >= 2 && groups.iter().all(|g| !g.is_empty() && g.bytes().all(|b| b.is_ascii_digit()))
                && groups.iter().map(|g| g.len()).sum::<usize>() >= 8
        });
        let long_secret = word.len() >= 32
            && word.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-' | b'.' | b'/' | b'+' | b'='));
        let telegram_shape = word.split(|c: char| !(c.is_ascii_alphanumeric() || c == ':' || c == '_' || c == '-'))
            .any(|part| part.split_once(':').is_some_and(|(id, secret)| {
                id.len() >= 5 && id.bytes().all(|b| b.is_ascii_digit()) && secret.len() >= 15
            }));
        let replaced = if lower.contains("://") || lower.starts_with("www.") {
            Some("[주소 생략]")
        } else if is_path_start(word) || word.find(['/', '\\']).is_some_and(|i| is_path_start(&word[i..])) {
            Some("[경로 생략]")
        } else if telegram_shape || long_secret {
            Some("[비밀값 생략]")
        } else if has_acct_shape || digits_run >= 10 {
            Some("[번호 생략]")
        } else {
            None
        };
        out.push_str(replaced.unwrap_or(word));
        out.push_str(tail);
    }
    out.trim().chars().take(max_chars).collect()
}

// ─────────────────────────── 발송 큐 ───────────────────────────

#[derive(Debug, Clone)]
pub(crate) struct DispatchItem {
    data_root: String,
    seq: u64,
    payload: ExternalAlertPayload,
}

#[derive(Default)]
struct Entry {
    queued_seq: u64,
    any_active: bool,
    kinds: Vec<String>,
}

#[cfg(test)]
thread_local! {
    /// 시험 전용: 이 스레드의 커밋 훅이 실제 발송 작업 대신 시험 큐로 항목을 넘긴다.
    static TEST_SENDER: std::cell::RefCell<Option<mpsc::Sender<DispatchItem>>> = const { std::cell::RefCell::new(None) };
}

static ENTRIES: Mutex<Option<HashMap<String, Entry>>> = Mutex::new(None);
static SENDER: Mutex<Option<mpsc::Sender<DispatchItem>>> = Mutex::new(None);

fn refresh_entry(data_root: &str, file: &NotificationFile) {
    let mut guard = ENTRIES.lock().unwrap_or_else(|e| e.into_inner());
    let entry = guard.get_or_insert_with(HashMap::new).entry(data_root.to_string()).or_insert_with(|| Entry {
        queued_seq: file.last_dispatched_event_seq,
        ..Entry::default()
    });
    entry.any_active = file.any_active();
    entry.kinds = file.enabled_alert_kinds.clone();
    entry.queued_seq = entry.queued_seq.max(file.last_dispatched_event_seq);
}

/// 커밋된 워크스페이스에서 아직 큐에 넣지 않은 알림 이벤트를 순번 오름차순으로 모은다. 순수 계산(시험 대상).
fn collect_pending(data_root: &str, workspace: &WatchBotWorkspaceFile) -> Vec<DispatchItem> {
    // 잠금 순서: FILE_LOCK 은 ENTRIES 안에서 잡지 않는다(update_settings 는 FILE_LOCK → ENTRIES 순서).
    let known = ENTRIES.lock().unwrap_or_else(|e| e.into_inner()).get_or_insert_with(HashMap::new).contains_key(data_root);
    let loaded = if known {
        None
    } else {
        let _lock = FILE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
        match read_file_checked(data_root) {
            Ok(file) => Some(file),
            Err(_) => return Vec::new(), // 손상된 설정은 발송하지 않고 다음 커밋에서 다시 읽는다.
        }
    };
    let mut guard = ENTRIES.lock().unwrap_or_else(|e| e.into_inner());
    let map = guard.get_or_insert_with(HashMap::new);
    if let Some(file) = loaded {
        map.entry(data_root.to_string()).or_insert(Entry {
            queued_seq: file.last_dispatched_event_seq,
            any_active: file.any_active(),
            kinds: file.enabled_alert_kinds,
        });
    }
    let entry = map.get_mut(data_root).expect("entry inserted above");
    let max_seq = workspace.jobs.iter().flat_map(|j| j.events.iter()).filter_map(|e| e.seq).max().unwrap_or(0);
    if !entry.any_active {
        // 꺼져 있는 동안의 이벤트는 켜도 소급하지 않는다(켤 때 커서가 현재 순번으로 올라간다).
        entry.queued_seq = entry.queued_seq.max(max_seq);
        return Vec::new();
    }
    if max_seq <= entry.queued_seq {
        return Vec::new();
    }
    let mut pending: Vec<(u64, &str, DispatchItem)> = Vec::new();
    for job in &workspace.jobs {
        for event in &job.events {
            let (Some(seq), Some(kind)) = (event.seq, event.alert_kind.as_deref()) else { continue };
            if seq <= entry.queued_seq || !entry.kinds.iter().any(|k| k == kind) {
                continue;
            }
            let mut event = event.clone();
            event.job_id = Some(job.config.id.clone());
            event.job_name = Some(job.config.name.clone());
            pending.push((
                seq,
                kind,
                DispatchItem { data_root: data_root.to_string(), seq, payload: ExternalAlertPayload::from_event(&event, kind) },
            ));
        }
    }
    pending.sort_by_key(|(seq, _, _)| *seq);
    pending.into_iter().map(|(_, _, item)| item).collect()
}

/// 큐에 비차단으로 넣고, 넣은 마지막 순번까지만 커서를 올린다(포화 시 나머지는 다음 커밋에서 재시도).
fn enqueue(items: Vec<DispatchItem>, tx: &mpsc::Sender<DispatchItem>, data_root: &str, max_seq_if_all: u64) -> usize {
    let mut sent = 0;
    let mut last = None;
    let total = items.len();
    for item in items {
        let seq = item.seq;
        if tx.try_send(item).is_err() {
            break;
        }
        sent += 1;
        last = Some(seq);
    }
    let mut guard = ENTRIES.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(entry) = guard.get_or_insert_with(HashMap::new).get_mut(data_root) {
        if sent == total {
            entry.queued_seq = entry.queued_seq.max(max_seq_if_all);
        } else if let Some(seq) = last {
            entry.queued_seq = entry.queued_seq.max(seq);
        }
    }
    sent
}

fn sender() -> Option<mpsc::Sender<DispatchItem>> {
    #[cfg(test)]
    if let Some(tx) = TEST_SENDER.with(|cell| cell.borrow().clone()) {
        return Some(tx);
    }
    let mut guard = SENDER.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(tx) = guard.as_ref() {
        if !tx.is_closed() {
            return Some(tx.clone());
        }
    }
    let handle = tokio::runtime::Handle::try_current().ok()?;
    let (tx, mut rx) = mpsc::channel::<DispatchItem>(QUEUE_CAPACITY);
    handle.spawn(async move {
        while let Some(item) = rx.recv().await {
            process_item(&item, NetPolicy::Strict, TELEGRAM_BASE).await;
        }
    });
    *guard = Some(tx.clone());
    Some(tx)
}

/// 커밋 계층 훅: 새 알림 이벤트를 발송 큐로 넘긴다. 어떤 실패도 호출자(저장)에 전파하지 않는다.
pub(super) fn after_commit(data_root: &str, workspace: &WatchBotWorkspaceFile) {
    let items = collect_pending(data_root, workspace);
    if items.is_empty() {
        return;
    }
    let max_seq = items.iter().map(|i| i.seq).max().unwrap_or(0);
    let Some(tx) = sender() else { return };
    enqueue(items, &tx, data_root, max_seq);
}

fn failure_status(status: &mut ChannelStatus, now: &str, error: String) {
    status.last_attempt_at = Some(now.to_string());
    status.last_error = Some(error);
    status.consecutive_failures = status.consecutive_failures.saturating_add(1);
}

fn success_status(status: &mut ChannelStatus, now: &str) {
    status.last_attempt_at = Some(now.to_string());
    status.last_success_at = Some(now.to_string());
    status.last_error = None;
    status.consecutive_failures = 0;
}

/// 한 건을 활성 채널로 보내고 채널별 상태·커서를 저장한다. 실패는 삼키지 않고 상태에 남긴다.
async fn process_item(item: &DispatchItem, policy: NetPolicy, telegram_base: &str) {
    let config = {
        let _lock = FILE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
        match read_file_checked(&item.data_root) {
            Ok(file) => file,
            Err(_) => {
                tracing::warn!("notification settings unreadable; alert not sent");
                return;
            }
        }
    };
    if item.seq <= config.last_dispatched_event_seq {
        return;
    }
    let mut webhook_result = None;
    let mut telegram_result = None;
    if config.enabled_alert_kinds.contains(&item.payload.alert_kind) {
        if config.webhook_active() {
            webhook_result = Some(send_webhook(&config.webhook_url, &item.payload, policy).await);
        }
        if config.telegram_active() {
            telegram_result = Some(
                send_telegram_to(telegram_base, &config.telegram_bot_token, &config.telegram_chat_id, &item.payload, policy)
                    .await,
            );
        }
    }
    let _lock = FILE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
    let Ok(mut file) = read_file_checked(&item.data_root) else {
        tracing::warn!("notification settings unreadable; status not saved");
        return;
    };
    let now = now_rfc3339();
    match webhook_result {
        Some(Ok(())) => success_status(&mut file.webhook_status, &now),
        Some(Err(error)) => failure_status(&mut file.webhook_status, &now, error),
        None => {}
    }
    match telegram_result {
        Some(Ok(())) => success_status(&mut file.telegram_status, &now),
        Some(Err(error)) => failure_status(&mut file.telegram_status, &now, error),
        None => {}
    }
    file.last_dispatched_event_seq = file.last_dispatched_event_seq.max(item.seq);
    if write_file(&item.data_root, &file).is_err() {
        tracing::warn!("notification status save failed");
    }
}

#[cfg(test)]
mod tests;
