use super::*;
use crate::watch_bot::lifecycle::{new_event, push_event};
use crate::watch_bot::model::WatchBotPersistedJob;
use std::net::{Ipv4Addr, Ipv6Addr};
use std::os::unix::fs::PermissionsExt;
use std::sync::{Arc, Mutex as StdMutex};
use tokio::io::{AsyncReadExt, AsyncWriteExt};

const TOKEN: &str = "123456789:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw";
const WEBHOOK_SECRET_URL: &str = "https://hooks.example.com/services/T000/B000/SECRETPATHVALUE";

struct TempRoot(std::path::PathBuf);
impl TempRoot {
    fn new(tag: &str) -> Self {
        let dir = std::env::temp_dir().join(format!("mtd-notifier-{tag}-{}-{}", std::process::id(), next_unique()));
        std::fs::create_dir_all(&dir).unwrap();
        Self(dir)
    }
    fn root(&self) -> String {
        self.0.to_string_lossy().into_owned()
    }
}
impl Drop for TempRoot {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.0);
    }
}
fn next_unique() -> u64 {
    static N: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
    N.fetch_add(1, std::sync::atomic::Ordering::SeqCst)
}

fn job_with(events: Vec<WatchBotEvent>) -> WatchBotPersistedJob {
    let mut job: WatchBotPersistedJob =
        serde_json::from_value(json!({"config":{"id":"job1","name":"작업A","strategy_name":"fixture"}})).unwrap();
    job.events = events;
    job
}

fn workspace_with(jobs: Vec<WatchBotPersistedJob>) -> WatchBotWorkspaceFile {
    let mut ws: WatchBotWorkspaceFile = serde_json::from_value(json!({"user_id":"u","mode":"prod"})).unwrap();
    ws.jobs = jobs;
    ws
}

fn alert_event(kind: &str, message: &str) -> WatchBotEvent {
    let mut e = new_event("order", "info", Some("005930"), Some("삼성전자"), message.to_string(), false, None).alert(kind);
    e.price = Some(70000.0);
    e.quantity = Some(3);
    e
}

fn payload(message: &str) -> ExternalAlertPayload {
    let mut e = alert_event("order_filled", message);
    e.job_name = Some("작업A".into());
    ExternalAlertPayload::from_event(&e, "order_filled")
}

// ───────── 이벤트 ID·순번·피드 ─────────

fn commit(ws: &mut WatchBotWorkspaceFile) {
    crate::watch_bot::lifecycle::assign_pending_event_seqs(ws);
}

#[test]
fn new_events_are_pending_until_commit_then_get_unique_increasing_numeric_seq() {
    let events: Vec<_> = (0..200).map(|_| new_event("system", "info", None, None, "x".into(), false, None)).collect();
    assert!(events.iter().all(|e| e.seq.is_none() && e.needs_seq && e.id.starts_with("evt_pending_")));
    // 목록은 최신순(앞이 최신)이므로 마지막이 가장 먼저 만들어진 이벤트다.
    let mut ws = workspace_with(vec![job_with(events.into_iter().rev().collect())]);
    commit(&mut ws);
    let stored = &ws.jobs[0].events;
    let ids: std::collections::HashSet<_> = stored.iter().map(|e| e.id.clone()).collect();
    assert_eq!(ids.len(), 200);
    let seqs: Vec<u64> = stored.iter().map(|e| e.seq.unwrap()).collect();
    assert!(seqs.windows(2).all(|w| w[0] > w[1]), "최신 이벤트일수록 순번이 크다");
    assert!(stored.iter().all(|e| !e.needs_seq && e.id.starts_with(&format!("evt_{}_", e.seq.unwrap()))));
    let again = stored.clone();
    commit(&mut ws);
    assert_eq!(ws.jobs[0].events.iter().map(|e| e.seq).collect::<Vec<_>>(), again.iter().map(|e| e.seq).collect::<Vec<_>>(), "커밋은 멱등");
}

#[test]
fn legacy_event_without_seq_loads_as_none_and_is_not_serialized_with_new_keys() {
    let legacy: WatchBotEvent = serde_json::from_value(json!({
        "id":"evt_1700000000000","timestamp":"t","level":"info","kind":"system","message":"m"
    })).unwrap();
    assert_eq!(legacy.seq, None);
    assert!(!legacy.needs_seq, "디스크에서 읽은 레거시 이벤트는 순번 부여 대상이 아니다");
    let mut ws = workspace_with(vec![job_with(vec![legacy.clone()])]);
    commit(&mut ws);
    assert_eq!(ws.jobs[0].events[0].seq, None);
    let out = serde_json::to_value(&legacy).unwrap();
    for key in ["seq", "alert_kind", "job_id", "job_name", "price", "quantity"] {
        assert!(out.get(key).is_none(), "{key}");
    }
}

#[test]
fn recent_events_sorts_numerically_not_lexically_caps_30_and_skips_legacy() {
    let mut events = Vec::new();
    for seq in [9u64, 10, 100, 2] {
        let mut e = new_event("system", "info", None, None, format!("e{seq}"), false, None).alert("system_error");
        e.seq = Some(seq);
        events.push(e);
    }
    let legacy: WatchBotEvent = serde_json::from_value(json!({
        "id":"evt_1","timestamp":"t","level":"info","kind":"system","message":"old"})).unwrap();
    events.push(legacy);
    let ws = workspace_with(vec![job_with(events)]);
    let feed = recent_events(&ws);
    assert_eq!(feed.iter().map(|e| e.seq.unwrap()).collect::<Vec<_>>(), vec![100, 10, 9, 2]);
    assert_eq!(feed[0].job_name.as_deref(), Some("작업A"));
    // 정보성(알림 분류 없는) 이벤트는 피드를 채우지 않는다.
    let mut info: Vec<_> = (0..40u64).map(|n| { let mut e = new_event("system","info",None,None,"i".into(),false,None); e.seq = Some(500 + n); e }).collect();
    let mut keep = new_event("order","info",None,None,"fill".into(),false,None).alert("order_filled");
    keep.seq = Some(1);
    info.push(keep);
    let only = recent_events(&workspace_with(vec![job_with(info)]));
    assert_eq!(only.len(), 1);
    assert_eq!(only[0].alert_kind.as_deref(), Some("order_filled"));

    let many: Vec<_> = (0..45u64).map(|n| { let mut e = new_event("system","info",None,None,"x".into(),false,None).alert("system_error"); e.seq = Some(1000 + n); e }).collect();
    assert_eq!(recent_events(&workspace_with(vec![job_with(many)])).len(), 30);
}

#[test]
fn kill_switch_transition_emits_exactly_one_kill_switch_alert_and_no_alert_without_transition() {
    let mut ws = workspace_with(vec![job_with(vec![]), {
        let mut j = job_with(vec![]);
        j.config.id = "job2".into();
        j
    }]);
    crate::watch_bot::control::apply_kill_switch(&mut ws, true);
    let alerts: Vec<_> = ws.jobs.iter().flat_map(|j| j.events.iter()).filter(|e| e.alert_kind.as_deref() == Some("kill_switch")).collect();
    assert_eq!(alerts.len(), 1);
    assert!(ws.jobs.iter().all(|j| j.events.len() == 1));
    crate::watch_bot::control::apply_kill_switch(&mut ws, true);
    let count = ws.jobs.iter().flat_map(|j| j.events.iter()).filter(|e| e.alert_kind.is_some()).count();
    assert_eq!(count, 1, "같은 상태 재설정은 알림을 만들지 않는다");
    crate::watch_bot::control::apply_kill_switch(&mut ws, false);
    let count = ws.jobs.iter().flat_map(|j| j.events.iter()).filter(|e| e.alert_kind.is_some()).count();
    assert_eq!(count, 2);
}

#[test]
fn buy_halt_and_risk_trip_alert_only_on_transition() {
    let mut job = job_with(vec![]);
    crate::watch_bot::fingerprint::halt_buying_for_duplicate(&mut job);
    crate::watch_bot::fingerprint::halt_buying_for_duplicate(&mut job);
    assert_eq!(job.events.iter().filter(|e| e.alert_kind.as_deref() == Some("buy_halt")).count(), 1);

    let mut job = job_with(vec![]);
    let gate = crate::watch_bot::portfolio_risk::PortfolioRiskGate::BlockNewEntries { breaker: "daily_loss", message: "일일 손실 서킷".into() };
    crate::watch_bot::portfolio_risk::record_trip_transition(&mut job, &gate);
    crate::watch_bot::portfolio_risk::record_trip_transition(&mut job, &gate);
    assert_eq!(job.events.iter().filter(|e| e.alert_kind.as_deref() == Some("risk_trip")).count(), 1);
    crate::watch_bot::portfolio_risk::record_trip_transition(&mut job, &crate::watch_bot::portfolio_risk::PortfolioRiskGate::Allow);
    crate::watch_bot::portfolio_risk::record_trip_transition(&mut job, &gate);
    assert_eq!(job.events.iter().filter(|e| e.alert_kind.as_deref() == Some("risk_trip")).count(), 2);
}

#[test]
fn all_seven_alert_kinds_have_labels() {
    for kind in ALERT_KINDS {
        assert_ne!(kind_label(kind), "알림", "{kind}");
    }
}

// ───────── 설정 파일·마스킹 ─────────

#[test]
fn secrets_file_is_0600_and_api_view_never_contains_raw_values() {
    let tmp = TempRoot::new("perm");
    let root = tmp.root();
    let view = update_settings(&root, NotificationSettingsRequest {
        webhook_url: Some(WEBHOOK_SECRET_URL.into()),
        webhook_enabled: Some(true),
        telegram_bot_token: Some(TOKEN.into()),
        telegram_chat_id: Some("-1001234567890".into()),
        telegram_enabled: Some(true),
        ..Default::default()
    }).unwrap();
    let mode = std::fs::metadata(settings_path(&root)).unwrap().permissions().mode() & 0o777;
    assert_eq!(mode, 0o600);
    let text = view.to_string() + &settings_view(&root).unwrap().to_string();
    for secret in [WEBHOOK_SECRET_URL, "SECRETPATHVALUE", TOKEN, "AAHdqTcvCH1v", "1001234567890", "services/T000"] {
        assert!(!text.contains(secret), "leaked {secret}");
    }
    assert_eq!(view["webhook_configured"], true);
    assert_eq!(view["telegram_configured"], true);
    assert!(view["webhook_url_masked"].as_str().unwrap().starts_with("http…("));
    // 갱신(상태 저장)도 권한을 유지한다.
    let mut file = read_file_checked(&root).unwrap();
    file.last_dispatched_event_seq = 7;
    write_file(&root, &file).unwrap();
    assert_eq!(std::fs::metadata(settings_path(&root)).unwrap().permissions().mode() & 0o777, 0o600);
    // watch-jobs.json 이 있는 디렉터리에 비밀값이 새지 않는다: 이 파일 외에 쓰인 파일은 없다.
    let files: Vec<_> = std::fs::read_dir(tmp.0.join("auto-trading")).unwrap().map(|e| e.unwrap().file_name()).collect();
    assert_eq!(files.len(), 1);
}

#[test]
fn omitted_values_keep_secrets_and_clear_flags_remove_them() {
    let tmp = TempRoot::new("clear");
    let root = tmp.root();
    update_settings(&root, NotificationSettingsRequest {
        webhook_url: Some(WEBHOOK_SECRET_URL.into()),
        webhook_enabled: Some(true),
        ..Default::default()
    }).unwrap();
    update_settings(&root, NotificationSettingsRequest { webhook_url: Some("".into()), webhook_enabled: Some(true), ..Default::default() }).unwrap();
    assert_eq!(read_file_checked(&root).unwrap().webhook_url, WEBHOOK_SECRET_URL);
    let view = update_settings(&root, NotificationSettingsRequest { clear_webhook_url: true, ..Default::default() }).unwrap();
    assert_eq!(view["webhook_configured"], false);
    assert_eq!(view["webhook_enabled"], false);
    assert!(read_file_checked(&root).unwrap().webhook_url.is_empty());
}

#[test]
fn settings_reject_bad_input_and_enabling_without_values() {
    let tmp = TempRoot::new("bad");
    let root = tmp.root();
    for bad in ["http://hooks.example.com/x", "file:///etc/passwd", "ftp://a.com/x", "https://user:pw@hooks.example.com/x", "https://", "https://127.0.0.1/x", "https://[::1]/x", "not a url"] {
        let r = update_settings(&root, NotificationSettingsRequest { webhook_url: Some(bad.into()), ..Default::default() });
        assert!(r.is_err(), "{bad}");
    }
    assert!(update_settings(&root, NotificationSettingsRequest { webhook_enabled: Some(true), ..Default::default() }).is_err());
    assert!(update_settings(&root, NotificationSettingsRequest { telegram_enabled: Some(true), ..Default::default() }).is_err());
    assert!(update_settings(&root, NotificationSettingsRequest { telegram_bot_token: Some("nope".into()), ..Default::default() }).is_err());
    assert!(update_settings(&root, NotificationSettingsRequest { enabled_alert_kinds: Some(vec!["bogus".into()]), ..Default::default() }).is_err());
    let err = update_settings(&root, NotificationSettingsRequest { webhook_url: Some("https://user:pw@hooks.example.com/SECRETX".into()), ..Default::default() }).unwrap_err();
    assert!(!err.contains("SECRETX") && !err.contains("pw"));
}

// ───────── SSRF ─────────

#[test]
fn private_and_reserved_addresses_are_blocked_public_allowed() {
    for v4 in ["0.0.0.1", "10.0.0.1", "100.64.0.1", "127.0.0.1", "169.254.169.254", "172.16.0.1", "172.31.255.255", "192.0.0.1", "192.0.2.1", "192.168.1.1", "198.18.0.1", "198.19.255.255", "198.51.100.1", "203.0.113.1", "192.88.99.1", "224.0.0.1", "239.1.1.1", "240.0.0.1", "255.255.255.255"] {
        assert!(blocked_ip(v4.parse().unwrap()), "{v4}");
    }
    for v6 in ["::", "::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "64:ff9b::7f00:1", "64:ff9b::a00:1", "100::1", "2001:db8::1", "fc00::1", "fd12::1", "fe80::1", "febf::1", "ff02::1", "2002:0808:0808::1", "2002:7f00:1::1", "2001::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2", "64:ff9b:1::1", "64:ff9b:1:ffff::8.8.8.8"] {
        assert!(blocked_ip(v6.parse().unwrap()), "{v6}");
    }
    for ok in ["8.8.8.8", "1.1.1.1", "172.15.0.1", "172.32.0.1", "100.63.255.255", "100.128.0.1", "198.17.0.1", "198.20.0.1", "223.255.255.255"] {
        assert!(!blocked_ip(ok.parse().unwrap()), "{ok}");
    }
    for ok in ["2606:4700:4700::1111", "::ffff:8.8.8.8", "64:ff9b::808:808", "2001:db9::1", "2003::1"] {
        assert!(!blocked_ip(ok.parse().unwrap()), "{ok}");
    }
    assert!(blocked_v4(Ipv4Addr::LOCALHOST) && blocked_ip(IpAddr::V6(Ipv6Addr::LOCALHOST)));
}

#[tokio::test]
async fn strict_send_rejects_blocked_targets_before_any_connection() {
    let p = payload("x");
    for url in [
        "http://hooks.example.com/x",
        "https://127.0.0.1/x",
        "https://169.254.169.254/latest/meta-data",
        "https://10.0.0.1/x",
        "https://100.64.0.1/x",
        "https://[::1]/x",
        "https://[::ffff:127.0.0.1]/x",
        "https://[fc00::1]/x",
        "https://[fe80::1]/x",
        "https://user:pass@hooks.example.com/x",
        "file:///etc/passwd",
    ] {
        let err = send_webhook(url, &p, NetPolicy::Strict).await.unwrap_err();
        assert!(!err.contains("pass") && !err.contains("hooks.example.com"), "{url}: {err}");
    }
}

#[tokio::test]
async fn telegram_strict_host_is_pinned() {
    let p = payload("x");
    let err = send_telegram_to("https://evil.example.com", TOKEN, "123", &p, NetPolicy::Strict).await.unwrap_err();
    assert!(!err.contains(TOKEN));
}

// ───────── 본문 허용 필드(D542) ─────────

#[test]
fn payload_never_contains_account_hts_balance_token_webhook_or_paths() {
    let nasty = [
        "계좌 12345678-01 잔고 총액 9,876,543,210원",
        "HTS ID alice1234 로그인",
        "총자산 1500000000 원",
        &format!("토큰 {TOKEN} 오류"),
        &format!("전송 실패 {WEBHOOK_SECRET_URL}"),
        "파일 /home/user/.mtd/secrets.json 읽기 실패",
        "로그 /app/data/auto-trading/x.json",
        "경로 C:\\Users\\user\\key.txt",
        "12345678-01",
        "01234567890123",
        &format!("키 {} 사용", "A".repeat(40)),
        &format!("{TOKEN}"),
        "CANO 12345678 주문",
        "account 12345678 rejected",
        "acnt_no=12345678",
        "계좌 12345678",
        "hook https://hooks.example.com/services/T000/B000/SECRETPATHVALUE",
    ];
    for message in nasty {
        let p = payload(message);
        let body = serde_json::to_string(&p).unwrap() + &p.summary();
        for pattern in ["12345678-01", "alice", "9,876,543,210", "1500000000", "AAHdqTcv", "123456789:", "SECRETPATHVALUE", "hooks.example.com", "/home/", "/app/", "C:\\", "secrets.json", "01234567890123", &"A".repeat(32)] {
            assert!(!body.contains(pattern), "{message:?} leaked {pattern}: {body}");
        }
    }
}

#[test]
fn sanitizer_keeps_stock_codes_dates_and_prices_without_account_context() {
    let p = payload("005930 20261213 매수 70,000원 12:30:45 주문 접수");
    assert!(p.reason.contains("005930") && p.reason.contains("20261213") && p.reason.contains("70,000원"), "{}", p.reason);
}

#[test]
fn payload_keeps_allowed_fields_and_has_no_others() {
    let p = payload("RSI 과매도 진입");
    let v = serde_json::to_value(&p).unwrap();
    let mut keys: Vec<_> = v.as_object().unwrap().keys().cloned().collect();
    keys.sort();
    assert_eq!(keys, vec!["alert_kind", "dry_run", "job_name", "occurred_at", "price", "quantity", "reason", "stock_code", "stock_name"]);
    let s = p.summary();
    for part in ["삼성전자", "005930", "작업A", "70000", "수량 3", "RSI 과매도 진입"] {
        assert!(s.contains(part), "{part}: {s}");
    }
}

// ───────── 모의 서버 전송 ─────────

struct Mock {
    base: String,
    seen: Arc<StdMutex<Vec<(String, String)>>>,
}

/// 요청줄·본문을 기록하고 고정 응답을 돌려주는 최소 HTTP 서버(시험 전용, 루프백).
async fn mock_server(status_line: &'static str, extra_headers: &'static str) -> Mock {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let seen = Arc::new(StdMutex::new(Vec::new()));
    let seen_task = seen.clone();
    tokio::spawn(async move {
        loop {
            let Ok((mut stream, _)) = listener.accept().await else { return };
            let seen = seen_task.clone();
            tokio::spawn(async move {
                let mut buf = Vec::new();
                let mut chunk = [0u8; 4096];
                loop {
                    let n = stream.read(&mut chunk).await.unwrap_or(0);
                    if n == 0 { break; }
                    buf.extend_from_slice(&chunk[..n]);
                    let text = String::from_utf8_lossy(&buf).to_string();
                    if let Some(idx) = text.find("\r\n\r\n") {
                        let len = text[..idx].lines()
                            .find_map(|l| l.to_ascii_lowercase().strip_prefix("content-length:").map(|v| v.trim().parse::<usize>().unwrap_or(0)))
                            .unwrap_or(0);
                        if buf.len() >= idx + 4 + len { break; }
                    }
                }
                let text = String::from_utf8_lossy(&buf).to_string();
                let line = text.lines().next().unwrap_or("").to_string();
                let body = text.split("\r\n\r\n").nth(1).unwrap_or("").to_string();
                seen.lock().unwrap().push((line, body));
                let response = format!("HTTP/1.1 {status_line}\r\n{extra_headers}Content-Length: 0\r\nConnection: close\r\n\r\n");
                let _ = stream.write_all(response.as_bytes()).await;
                let _ = stream.shutdown().await;
            });
        }
    });
    Mock { base, seen }
}

#[tokio::test]
async fn webhook_success_posts_allowlisted_json() {
    let mock = mock_server("200 OK", "").await;
    send_webhook(&format!("{}/hook", mock.base), &payload("체결"), NetPolicy::TestLoopback).await.unwrap();
    let seen = mock.seen.lock().unwrap();
    assert!(seen[0].0.starts_with("POST /hook "));
    let body: Value = serde_json::from_str(&seen[0].1).unwrap();
    assert_eq!(body["alert_kind"], "order_filled");
    assert!(body["text"].as_str().unwrap().contains("삼성전자"));
    assert!(body.get("account").is_none());
}

#[tokio::test]
async fn webhook_failure_and_redirect_are_errors_without_url_leak() {
    let fail = mock_server("500 Internal Server Error", "").await;
    let err = send_webhook(&format!("{}/SECRETHOOK", fail.base), &payload("x"), NetPolicy::TestLoopback).await.unwrap_err();
    assert_eq!(err, "HTTP 500");
    let redirect = mock_server("302 Found", "Location: http://127.0.0.1:9/internal\r\n").await;
    let err = send_webhook(&format!("{}/SECRETHOOK", redirect.base), &payload("x"), NetPolicy::TestLoopback).await.unwrap_err();
    assert_eq!(err, "HTTP 302");
    assert_eq!(redirect.seen.lock().unwrap().len(), 1, "리디렉션을 따라가지 않는다");
    let err = send_webhook("http://127.0.0.1:1/SECRETHOOK", &payload("x"), NetPolicy::TestLoopback).await.unwrap_err();
    assert!(!err.contains("SECRETHOOK") && !err.contains("127.0.0.1"), "{err}");
}

#[tokio::test]
async fn telegram_posts_to_bot_path_and_errors_hide_token() {
    let ok = mock_server("200 OK", "").await;
    send_telegram_to(&ok.base, TOKEN, "-100123", &payload("체결"), NetPolicy::TestLoopback).await.unwrap();
    {
        let seen = ok.seen.lock().unwrap();
        assert_eq!(seen[0].0, format!("POST /bot{TOKEN}/sendMessage HTTP/1.1"));
        let body: Value = serde_json::from_str(&seen[0].1).unwrap();
        assert_eq!(body["chat_id"], "-100123");
        assert!(body["text"].as_str().unwrap().contains("삼성전자"));
    }
    let bad = mock_server("401 Unauthorized", "").await;
    let err = send_telegram_to(&bad.base, TOKEN, "-100123", &payload("x"), NetPolicy::TestLoopback).await.unwrap_err();
    assert!(!err.contains(TOKEN) && !err.contains("AAH"), "{err}");
    let err = send_telegram_to("http://127.0.0.1:1", TOKEN, "-100123", &payload("x"), NetPolicy::TestLoopback).await.unwrap_err();
    assert!(!err.contains(TOKEN) && !err.contains("AAH"), "{err}");
}

fn dispatch_item(root: &str, seq: u64, kind: &str) -> DispatchItem {
    let mut p = payload("체결");
    p.alert_kind = kind.to_string();
    DispatchItem { data_root: root.to_string(), seq, payload: p }
}

fn raw_config(root: &str, webhook: &str, telegram_token: &str) {
    let file = NotificationFile {
        webhook_enabled: !webhook.is_empty(),
        webhook_url: webhook.to_string(),
        telegram_enabled: !telegram_token.is_empty(),
        telegram_bot_token: telegram_token.to_string(),
        telegram_chat_id: if telegram_token.is_empty() { String::new() } else { "-100123".into() },
        ..NotificationFile::default()
    };
    write_file(root, &file).unwrap();
}

#[tokio::test]
async fn process_item_records_success_failure_and_advances_cursor() {
    let tmp = TempRoot::new("deliver");
    let root = tmp.root();
    let good = mock_server("200 OK", "").await;
    let bad = mock_server("500 Internal Server Error", "").await;
    raw_config(&root, &format!("{}/hook", good.base), TOKEN);
    process_item(&dispatch_item(&root, 5, "order_filled"), NetPolicy::TestLoopback, &bad.base).await;
    let file = read_file_checked(&root).unwrap();
    assert_eq!(file.last_dispatched_event_seq, 5);
    assert!(file.webhook_status.last_success_at.is_some() && file.webhook_status.consecutive_failures == 0);
    assert_eq!(file.telegram_status.last_error.as_deref(), Some("HTTP 500"));
    assert_eq!(file.telegram_status.consecutive_failures, 1);
    process_item(&dispatch_item(&root, 6, "order_filled"), NetPolicy::TestLoopback, &bad.base).await;
    assert_eq!(read_file_checked(&root).unwrap().telegram_status.consecutive_failures, 2);
    let view = settings_view(&root).unwrap().to_string();
    assert!(!view.contains(TOKEN) && !view.contains(&good.base));
    assert_eq!(settings_view(&root).unwrap()["delivery_status"]["telegram"]["consecutive_failures"], 2);
    // 커서 이하(재기동 뒤 중복) 항목은 다시 보내지 않는다.
    let before = good.seen.lock().unwrap().len();
    process_item(&dispatch_item(&root, 6, "order_filled"), NetPolicy::TestLoopback, &bad.base).await;
    assert_eq!(good.seen.lock().unwrap().len(), before);
}

#[tokio::test]
async fn process_item_skips_kinds_not_enabled_but_still_advances_cursor() {
    let tmp = TempRoot::new("kinds");
    let root = tmp.root();
    let good = mock_server("200 OK", "").await;
    let mut file = NotificationFile { webhook_enabled: true, webhook_url: format!("{}/h", good.base), ..NotificationFile::default() };
    file.enabled_alert_kinds = vec!["kill_switch".into()];
    write_file(&root, &file).unwrap();
    process_item(&dispatch_item(&root, 3, "order_filled"), NetPolicy::TestLoopback, TELEGRAM_BASE).await;
    assert!(good.seen.lock().unwrap().is_empty());
    assert_eq!(read_file_checked(&root).unwrap().last_dispatched_event_seq, 3);
}

// ───────── 수집·큐 ─────────

#[test]
fn collect_pending_skips_legacy_old_cursor_and_disabled_and_sorts_by_number() {
    let tmp = TempRoot::new("collect");
    let root = tmp.root();
    let legacy: WatchBotEvent = serde_json::from_value(json!({
        "id":"evt_1","timestamp":"t","level":"info","kind":"order","message":"old","alert_kind":"order_filled"})).unwrap();
    let old = alert_event("order_filled", "과거");
    let mut ws_old = workspace_with(vec![job_with(vec![old, legacy.clone()])]);
    commit(&mut ws_old);
    let old = ws_old.jobs[0].events[0].clone();
    // 꺼져 있을 때: 아무것도 모으지 않고 커서만 올린다.
    assert!(collect_pending(&root, &ws_old).is_empty());
    update_settings(&root, NotificationSettingsRequest { webhook_url: Some(WEBHOOK_SECRET_URL.into()), webhook_enabled: Some(true), ..Default::default() }).unwrap();
    assert!(collect_pending(&root, &ws_old).is_empty(), "켜기 전 이벤트는 소급 발송하지 않는다");
    let mut e10 = alert_event("risk_trip", "새");
    let mut e9 = alert_event("order_filled", "새");
    let mut other = new_event("system", "info", None, None, "알림 아님".into(), false, None);
    e10.seq = Some(current_event_seq_plus(10));
    e9.seq = Some(current_event_seq_plus(9));
    other.seq = Some(current_event_seq_plus(11));
    let ws = workspace_with(vec![job_with(vec![e10.clone(), e9.clone(), other, old, legacy])]);
    let items = collect_pending(&root, &ws);
    assert_eq!(items.iter().map(|i| i.seq).collect::<Vec<_>>(), vec![e9.seq.unwrap(), e10.seq.unwrap()]);
    assert_eq!(items[0].payload.job_name.as_deref(), Some("작업A"));
}

fn current_event_seq_plus(n: u64) -> u64 {
    crate::watch_bot::lifecycle::current_event_seq() + n
}

#[test]
fn enqueue_is_non_blocking_when_full_and_cursor_stops_at_last_enqueued() {
    let tmp = TempRoot::new("full");
    let root = tmp.root();
    update_settings(&root, NotificationSettingsRequest { webhook_url: Some(WEBHOOK_SECRET_URL.into()), webhook_enabled: Some(true), ..Default::default() }).unwrap();
    let base = crate::watch_bot::lifecycle::current_event_seq();
    let mk = |n: u64| {
        let mut e = alert_event("order_filled", "x");
        e.seq = Some(base + n);
        e
    };
    let ws = workspace_with(vec![job_with(vec![mk(1), mk(2), mk(3)])]);
    let items = collect_pending(&root, &ws);
    assert_eq!(items.len(), 3);
    let (tx, _rx) = mpsc::channel::<DispatchItem>(1);
    let started = std::time::Instant::now();
    assert_eq!(enqueue(items, &tx, &root, base + 3), 1);
    assert!(started.elapsed() < Duration::from_millis(200));
    // 포화로 못 넣은 항목은 다음 커밋에서 다시 모인다.
    let again = collect_pending(&root, &ws);
    assert_eq!(again.iter().map(|i| i.seq).collect::<Vec<_>>(), vec![base + 2, base + 3]);
}

#[test]
fn after_commit_without_runtime_or_config_never_panics() {
    let tmp = TempRoot::new("nort");
    let ws = workspace_with(vec![job_with(vec![alert_event("order_filled", "x")])]);
    after_commit(&tmp.root(), &ws);
    update_settings(&tmp.root(), NotificationSettingsRequest { webhook_url: Some(WEBHOOK_SECRET_URL.into()), webhook_enabled: Some(true), ..Default::default() }).unwrap();
    after_commit(&tmp.root(), &ws);
    let _ = push_event;
}

// ───────── r2: 커밋 시점 순번 · 재기동 시드 · 손상 파일 ─────────

fn commit_to_disk(root: &str, kind: &str, events: Vec<WatchBotEvent>) -> WatchBotWorkspaceFile {
    let mut ws = workspace_with(vec![job_with(events)]);
    ws.workspace_kind = kind.to_string();
    let durable = ws.clone();
    crate::watch_bot::persistence::save_workspace_file_or_restore(root, &mut ws, durable).unwrap();
    ws
}

#[tokio::test]
async fn event_created_first_but_committed_last_still_gets_the_larger_seq_and_both_alerts_are_sent() {
    let tmp = TempRoot::new("order");
    let root = tmp.root();
    let mock = mock_server("200 OK", "").await;
    raw_config(&root, &format!("{}/hook", mock.base), "");
    let (tx, mut rx) = mpsc::channel::<DispatchItem>(16);
    TEST_SENDER.with(|cell| *cell.borrow_mut() = Some(tx));

    // 작업 A 가 이벤트를 먼저 만들고, 작업 B 가 나중에 만들어 먼저 저장한다.
    let event_a = alert_event("order_filled", "A 체결");
    let event_b = alert_event("order_rejected", "B 거절");
    let ws_b = commit_to_disk(&root, "live-order", vec![event_b]);
    let ws_a = commit_to_disk(&root, "dry-run", vec![event_a]);
    let seq_b = ws_b.jobs[0].events[0].seq.unwrap();
    let seq_a = ws_a.jobs[0].events[0].seq.unwrap();
    assert!(seq_a > seq_b, "나중에 저장된 A 의 순번이 더 크다: a={seq_a} b={seq_b}");

    let mut delivered = Vec::new();
    while let Ok(item) = rx.try_recv() {
        process_item(&item, NetPolicy::TestLoopback, TELEGRAM_BASE).await;
        delivered.push(item.payload.reason.clone());
    }
    TEST_SENDER.with(|cell| *cell.borrow_mut() = None);
    assert_eq!(delivered, vec!["B 거절".to_string(), "A 체결".to_string()]);
    let bodies: Vec<String> = mock.seen.lock().unwrap().iter().map(|(_, b)| b.clone()).collect();
    assert_eq!(bodies.len(), 2, "두 알림 모두 누락 없이 발송");
    assert!(bodies.iter().any(|b| b.contains("A 체결")) && bodies.iter().any(|b| b.contains("B 거절")));
    assert_eq!(read_file_checked(&root).unwrap().last_dispatched_event_seq, seq_a);
}

#[test]
fn local_copy_of_an_already_committed_event_adopts_its_seq_instead_of_getting_a_new_one() {
    let mut stored = workspace_with(vec![job_with(vec![alert_event("order_filled", "체결")])]);
    let mut local_events = stored.jobs[0].events.clone(); // 평가가 들고 있는 로컬 사본(아직 미확정)
    commit(&mut stored);
    let committed = stored.jobs[0].events[0].clone();
    local_events.insert(0, alert_event("order_rejected", "새 이벤트"));
    crate::watch_bot::lifecycle::adopt_assigned_event_seqs(&stored.jobs[0].events, &mut local_events);
    assert_eq!(local_events[1].seq, committed.seq);
    assert_eq!(local_events[1].id, committed.id);
    assert!(!local_events[1].needs_seq);
    assert!(local_events[0].needs_seq && local_events[0].seq.is_none());
    let job = job_with(local_events);
    let mut ws = workspace_with(vec![job]);
    commit(&mut ws);
    assert_eq!(ws.jobs[0].events[1].seq, committed.seq, "재저장해도 같은 순번 — 알림 중복 없음");
    assert!(ws.jobs[0].events[0].seq > committed.seq);
}

#[test]
fn restart_seed_honors_notification_cursor_even_when_stored_events_are_gone() {
    let tmp = TempRoot::new("seed");
    let root = tmp.root();
    let cursor = crate::watch_bot::lifecycle::current_event_seq() + 10_000;
    let mut file = NotificationFile { webhook_enabled: true, webhook_url: "https://hooks.example.com/x".into(), ..NotificationFile::default() };
    file.last_dispatched_event_seq = cursor;
    write_file(&root, &file).unwrap();
    // 저장된 작업 이벤트가 0건인 재기동.
    let report = crate::watch_bot::persistence::load_all_workspaces(&root);
    assert!(report.workspaces.is_empty());
    assert!(crate::watch_bot::lifecycle::current_event_seq() >= cursor);
    let (tx, mut rx) = mpsc::channel::<DispatchItem>(4);
    TEST_SENDER.with(|cell| *cell.borrow_mut() = Some(tx));
    let ws = commit_to_disk(&root, "dry-run", vec![alert_event("order_filled", "재기동 뒤 체결")]);
    TEST_SENDER.with(|cell| *cell.borrow_mut() = None);
    let seq = ws.jobs[0].events[0].seq.unwrap();
    assert!(seq > cursor, "seq={seq} cursor={cursor}");
    let item = rx.try_recv().expect("커서보다 큰 순번이라 큐에 올라간다");
    assert_eq!(item.seq, seq);
}

#[test]
fn corrupt_settings_file_is_reported_and_never_overwritten() {
    let tmp = TempRoot::new("corrupt");
    let root = tmp.root();
    update_settings(&root, NotificationSettingsRequest { webhook_url: Some(WEBHOOK_SECRET_URL.into()), webhook_enabled: Some(true), ..Default::default() }).unwrap();
    let path = settings_path(&root);
    std::fs::write(&path, b"{ not json").unwrap();
    assert!(settings_view(&root).is_err());
    let err = update_settings(&root, NotificationSettingsRequest { clear_webhook_url: true, ..Default::default() }).unwrap_err();
    assert!(err.contains("손상"), "{err}");
    assert_eq!(std::fs::read(&path).unwrap(), b"{ not json", "손상된 파일을 덮어쓰지 않는다");
    assert_eq!(load_dispatched_cursor(&root), 0);
    // 파일이 아예 없으면 정상(기본값).
    std::fs::remove_file(&path).unwrap();
    assert!(settings_view(&root).is_ok());
}
