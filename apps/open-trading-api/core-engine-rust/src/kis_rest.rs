//! KIS Open API REST request builders.
//!
//! These produce fully-formed reqwest requests that match the documented
//! transaction-ID / header / body shape for the KIS endpoints we care about.
//! The actual HTTP send is parameterized over a `Caller` trait so the same
//! code path can be unit-tested against recorded responses without contacting a
//! broker. Production is the only accepted runtime mode.
//!
//! Module-wide dead-code suppression is intentionally rejected; request builders
//! must have a production or regression-test consumer instead of a hidden shelf.
//! The required JSON `mode` fields remain as `_mode` compatibility inputs: deleting
//! them would silently loosen deserialization even though routing reads mode earlier.

use std::{collections::HashMap, sync::OnceLock};

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};

use crate::observability;

#[cfg(test)]
#[path = "n18_kis_transport_tests.rs"]
mod n18_transport_tests;
#[cfg(test)]
#[path = "restore_r6_kis_session_end_tests.rs"]
mod restore_r6_tests;

/// Trading mode — selects credentials, endpoint host, and TR-ID.
///
/// 이 프로젝트는 KIS 모의투자를 쓰지 않는다. 모의는 시세 커버리지와 체결
/// 규칙이 실전과 달라서, 모의로 검증한 결과가 실전에서 그대로 성립하지
/// 않는다. 그래서 `Vps` 변형 자체를 지웠다 — 남겨두면 `from_str` 기본값
/// 하나가 잘못돼도 요청이 조용히 모의 도메인으로 나간다.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Mode {
    Prod,
}

impl Mode {
    /// prod만 승인한다. vps/paper를 실전으로 바꾸는 호환 동작은 실계좌 오발신
    /// 위험이 있으므로 호출자가 오류를 표면화해야 한다.
    pub fn from_str(value: &str) -> Result<Self> {
        if value.trim().eq_ignore_ascii_case("prod") {
            Ok(Mode::Prod)
        } else {
            anyhow::bail!("KIS mode {value:?} is disabled; only prod is accepted")
        }
    }
    pub fn rest_host(self) -> &'static str {
        "https://openapi.koreainvestment.com:9443"
    }
    pub fn ws_host(self) -> &'static str {
        "ws://ops.koreainvestment.com:21000"
    }
}

/// Per-request credentials. `app_key`/`app_sec` come from environment variables,
/// `access_token` is issued via /oauth2/tokenP and cached server-side.
#[derive(Debug, Clone)]
pub struct Credentials {
    pub app_key: String,
    pub app_sec: String,
    pub access_token: String,
}

/// Stock order side.
#[derive(Debug, Clone, Copy, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Side {
    Buy,
    Sell,
}

/// Order request as exposed by /api/orders/execute.
#[derive(Debug, Clone, Deserialize)]
pub struct OrderRequest {
    #[serde(rename = "mode")]
    pub _mode: String, // required compatibility input; runtime validation accepts prod only
    pub account: String,      // 8-digit CANO
    pub product_code: String, // 2-digit ACNT_PRDT_CD
    pub code: String,         // 6-digit stock code (PDNO)
    pub side: Side,
    pub qty: u64,
    /// Price in KRW. 0 means market order ("01" if buy/sell market).
    pub price: u64,
    /// Order division: "00" 지정가, "01" 시장가, "05" 장전시간외, "06" 장후시간외 ...
    /// For a broker-resident stop (B2) set this to the KIS stop-limit division
    /// (see [`kis_stop_ord_dvsn`]) together with
    /// `cndt_pric`.
    #[serde(default = "default_dvsn")]
    pub ord_dvsn: String,
    /// 개선계획 B2 — KIS 스톱지정가 조건가격(`CNDT_PRIC`). When set (>0) this submits
    /// a broker-resident stop: KIS fires the order itself once the market trades
    /// through the condition price, so the protective exit survives our engine or
    /// feed going down (unlike the soft, per-bar stop). `None`/0 = normal order.
    #[serde(default)]
    pub cndt_pric: Option<u64>,
    /// 거래소ID구분코드 `EXCG_ID_DVSN_CD` — "KRX" | "NXT" | "SOR"(최선집행). KIS
    /// order-cash 필수 필드. 세션 라우팅(`session::resolve_kis_order`)이 진입 시각에
    /// 맞는 거래소를 채운다. 빈 문자열이면 KRX로 보낸다(하위호환·기본).
    #[serde(default = "default_excg_id")]
    pub excg_id: String,
}

fn default_dvsn() -> String {
    "00".to_string()
}

fn default_excg_id() -> String {
    "KRX".to_string()
}

/// Official order-cash ORD_DVSN: 22 = stop-limit (KRX/NXT).
/// Source: kis_api_collection-20261111.xlsx, 주식주문(현금), G34/G37.
/// An environment override must never turn a protective stop into a normal sell.
pub fn kis_stop_ord_dvsn() -> String {
    "22".to_string()
}

/// Validate the actual wire body, including raw/proxy submissions, before hashkey
/// or order I/O. Normal orders retain their existing fields and behavior.
fn validate_stop_order_body(body: &serde_json::Value) -> Result<()> {
    let division = body["ORD_DVSN"].as_str().unwrap_or("");
    let condition = body.get("CNDT_PRIC");
    let supplied = condition.is_some_and(|v| !v.is_null() && v.as_str() != Some(""));
    if division != "22" && !supplied {
        return Ok(());
    }
    let positive_string = |v: &serde_json::Value| {
        v.as_str()
            .and_then(|v| v.parse::<u64>().ok())
            .is_some_and(|v| v > 0)
    };
    let venue = body["EXCG_ID_DVSN_CD"].as_str().unwrap_or("KRX");
    if division == "22"
        && condition.is_some_and(positive_string)
        && positive_string(&body["ORD_UNPR"])
        && matches!(venue, "" | "KRX" | "NXT")
    {
        return Ok(());
    }
    Err(crate::n18_order_guard::Denial {
        code: "order_stop_invalid".into(),
        policy_revision: crate::n18_order_guard::policy().revision.clone(),
        message: "한투 스톱지정가는 주문구분 22·양수 조건가격과 지정가격·KRX/NXT가 필요합니다"
            .into(),
        sent: false,
    }
    .into())
}

#[derive(Debug, Clone, Deserialize)]
pub struct CancelRequest {
    #[serde(rename = "mode")]
    pub _mode: String,
    pub account: String,
    pub product_code: String,
    pub krx_fwdg_ord_orgno: String, // 한국거래소 전송 주문 조직 번호
    pub orgn_odno: String,          // 원주문번호
    /// Verified original order venue; never derived from the current session.
    #[serde(default)]
    pub excg_id: String,
    pub ord_dvsn: String,
    pub rvse_cncl_dvsn_cd: String, // "01" 정정, "02" 취소
    /// 잔량 전체 취소면 "Y"
    #[serde(default = "default_qty_all")]
    pub qty_all_ord_yn: String,
    #[serde(default)]
    pub qty: u64,
    #[serde(default)]
    pub price: u64,
}

fn default_qty_all() -> String {
    "Y".to_string()
}

#[derive(Deserialize)]
struct DomesticOrderTR {
    real: String,
}

type DomesticOrderTRMatrix = HashMap<String, HashMap<String, DomesticOrderTR>>;

fn domestic_order_tr_matrix() -> &'static DomesticOrderTRMatrix {
    static MATRIX: OnceLock<DomesticOrderTRMatrix> = OnceLock::new();
    MATRIX.get_or_init(|| {
        serde_json::from_slice(include_bytes!("generated_kis_domestic_order_tr.json"))
            .expect("generated KIS domestic order TR matrix")
    })
}

pub(crate) fn allows_domestic_order_tr(path: &str, tr: &str) -> bool {
    domestic_order_tr_matrix()
        .get(path)
        .is_some_and(|rows| rows.values().any(|row| row.real == tr))
}

/// TR_ID lookup for domestic-stock cash orders.
pub fn order_tr_id(mode: Mode, side: Side) -> &'static str {
    let selector = match (mode, side) {
        (Mode::Prod, Side::Buy) => "buy",
        (Mode::Prod, Side::Sell) => "sell",
    };
    &domestic_order_tr_matrix()[order_path()][selector].real
}

pub fn cancel_tr_id(mode: Mode) -> &'static str {
    match mode {
        Mode::Prod => &domestic_order_tr_matrix()[cancel_path()]["default"].real,
    }
}

/// Common header set for KIS REST. The /oauth2/hashkey endpoint generates the
/// `hashkey` field for POST bodies — required by order endpoints.
pub fn common_headers(
    creds: &Credentials,
    tr_id: &str,
    hashkey: Option<&str>,
) -> HashMap<&'static str, String> {
    let mut h: HashMap<&'static str, String> = HashMap::new();
    h.insert(
        "content-type",
        "application/json; charset=utf-8".to_string(),
    );
    h.insert("authorization", format!("Bearer {}", creds.access_token));
    h.insert("appkey", creds.app_key.clone());
    h.insert("appsecret", creds.app_sec.clone());
    h.insert("tr_id", tr_id.to_string());
    h.insert("custtype", "P".to_string());
    if let Some(hk) = hashkey {
        h.insert("hashkey", hk.to_string());
    }
    h
}

/// Body for the order REST call. Adds `CNDT_PRIC` (B2 stop condition price) only
/// for a broker-resident stop, leaving normal orders byte-identical to before.
pub fn order_body(req: &OrderRequest) -> serde_json::Value {
    let mut body = serde_json::json!({
        "CANO": req.account,
        "ACNT_PRDT_CD": req.product_code,
        "PDNO": req.code,
        "ORD_DVSN": req.ord_dvsn,
        "ORD_QTY": req.qty.to_string(),
        "ORD_UNPR": req.price.to_string(),
        // 거래소ID구분(필수): 세션 라우팅 결과(KRX/NXT/SOR). 빈 값이면 KRX.
        "EXCG_ID_DVSN_CD": if req.excg_id.trim().is_empty() { "KRX" } else { req.excg_id.trim() },
    });
    if let Some(stop_price) = req.cndt_pric.filter(|value| *value > 0) {
        if let Some(map) = body.as_object_mut() {
            map.insert("CNDT_PRIC".to_string(), stop_price.to_string().into());
        }
    }
    body
}

pub(crate) fn verified_cancel_venue(value: &str) -> Result<&str> {
    match value.trim() {
        venue @ ("KRX" | "NXT" | "SOR") => Ok(venue),
        _ => anyhow::bail!("원주문 거래소 확인 실패"),
    }
}

pub fn cancel_body(req: &CancelRequest) -> Result<serde_json::Value> {
    let venue = verified_cancel_venue(&req.excg_id)?;
    Ok(serde_json::json!({
        "CANO": req.account,
        "ACNT_PRDT_CD": req.product_code,
        "KRX_FWDG_ORD_ORGNO": req.krx_fwdg_ord_orgno,
        "ORGN_ODNO": req.orgn_odno,
        "ORD_DVSN": req.ord_dvsn,
        "RVSE_CNCL_DVSN_CD": req.rvse_cncl_dvsn_cd,
        "ORD_QTY": req.qty.to_string(),
        "ORD_UNPR": req.price.to_string(),
        "QTY_ALL_ORD_YN": req.qty_all_ord_yn,
        "EXCG_ID_DVSN_CD": venue,
    }))
}

pub fn order_path() -> &'static str {
    "/uapi/domestic-stock/v1/trading/order-cash"
}

pub fn credit_order_path() -> &'static str {
    "/uapi/domestic-stock/v1/trading/order-credit"
}

pub fn cancel_path() -> &'static str {
    "/uapi/domestic-stock/v1/trading/order-rvsecncl"
}
pub fn hashkey_path() -> &'static str {
    "/uapi/hashkey"
}

/// Core-engine KIS is an execution-only boundary. Compatibility/manual KIS
/// routes live in the Go gateway; automatic market data must use LS/store.
pub fn require_kis_execution_origin(origin: &str) -> Result<()> {
    if origin.trim().eq_ignore_ascii_case("execution") {
        return Ok(());
    }
    anyhow::bail!(
        "core KIS outbound origin {origin:?} is denied; only explicit execution is allowed"
    )
}

/// Issue a WebSocket approval key from KIS /oauth2/Approval.
pub async fn issue_approval_key(
    client: &reqwest::Client,
    mode: Mode,
    app_key: &str,
    app_sec: &str,
    origin: &str,
) -> Result<String> {
    require_kis_execution_origin(origin)?;
    let url = format!("{}/oauth2/Approval", mode.rest_host());
    let body = serde_json::json!({
        "grant_type": "client_credentials",
        "appkey": app_key,
        "secretkey": app_sec,
    });
    let started_at = std::time::Instant::now();
    let resp = client
        .post(&url)
        .header("content-type", "application/json; charset=utf-8")
        .json(&body)
        .send()
        .await
        .context("approval request")?;
    let status = resp.status();
    let txt = resp.text().await?;
    observability::record_call(
        origin,
        "prod",
        "POST",
        "auth",
        "oauth2/Approval",
        status.as_u16(),
        observability::rt_cd_from_text(&txt).as_deref(),
        started_at.elapsed(),
    );
    if !status.is_success() {
        anyhow::bail!("approval failed: status={} body={}", status, txt);
    }
    let v: serde_json::Value = serde_json::from_str(&txt)?;
    Ok(v["approval_key"].as_str().unwrap_or_default().to_string())
}

/// Request a hashkey for a POST body. Returns the hash string ready to be put
/// into the `hashkey` header of the subsequent order call.
async fn hashkey_at(
    client: &reqwest::Client,
    base: &str,
    creds: &Credentials,
    body: &serde_json::Value,
) -> Result<String> {
    let url = format!("{}{}", base, hashkey_path());
    let started_at = std::time::Instant::now();
    let resp = client
        .post(&url)
        .header("content-type", "application/json")
        .header("appkey", &creds.app_key)
        .header("appsecret", &creds.app_sec)
        .json(body)
        .send()
        .await
        .context("hashkey request")?;
    let status = resp.status();
    let text = resp.text().await?;
    observability::record_call(
        "execution",
        "prod",
        "POST",
        "utility",
        hashkey_path(),
        status.as_u16(),
        observability::rt_cd_from_text(&text).as_deref(),
        started_at.elapsed(),
    );
    let v: serde_json::Value = serde_json::from_str(&text).context("parse hashkey response")?;
    Ok(v["HASH"].as_str().unwrap_or_default().to_string())
}

// A dedicated immutable client disables redirects only for mutation sends.
// The test constructor below is loopback-only; runtime endpoint overrides are
// deliberately unavailable. All typed/raw methods use this same send path.
pub(crate) type StopEgress<'a> = std::pin::Pin<Box<dyn std::future::Future<Output = Result<()>> + Send + 'a>>;

struct OrderAdmission<'a> {
    window: Option<crate::n18_order_guard::ExecutionWindow>,
    persist_attempt: Option<StopEgress<'a>>,
}

pub(crate) struct OrderTransport {
    client: reqwest::Client,
    base: String,
    now: std::sync::Arc<dyn Fn() -> chrono::DateTime<chrono::Utc> + Send + Sync>,
    policy: crate::n18_order_guard::Policy,
}
impl OrderTransport {
    pub(crate) fn production() -> &'static Self {
        static TRANSPORT: std::sync::OnceLock<OrderTransport> = std::sync::OnceLock::new();
        TRANSPORT.get_or_init(|| Self {
            client: reqwest::Client::builder()
                .redirect(reqwest::redirect::Policy::none())
                .timeout(std::time::Duration::from_secs(25))
                .build()
                .expect("N18 mutation client"),
            base: Mode::Prod.rest_host().to_owned(),
            now: std::sync::Arc::new(chrono::Utc::now),
            policy: crate::n18_order_guard::policy().clone(),
        })
    }
    fn check(
        &self,
        path: &str,
        tr: &str,
        body: &serde_json::Value,
        window: Option<crate::n18_order_guard::ExecutionWindow>,
    ) -> Result<()> {
        let now = (self.now)();
        if path == order_path() || path == credit_order_path() {
            validate_stop_order_body(body)?;
        }
        let (domestic, operation) = crate::n18_order_guard::classify(path, tr, body)?;
        self.policy.check(now, domestic, operation)?;
        crate::n18_order_guard::check_wire_window(path, tr, body, now, window)?;
        if domestic
            && body["ORD_DVSN"] == "07"
            && now
                .with_timezone(&chrono_tz::Asia::Seoul)
                .format("%Y-%m-%d")
                .to_string()
                .as_str()
                >= "2026-09-14"
        {
            return Err(crate::n18_order_guard::invalid());
        }
        Ok(())
    }
    async fn submit(
        &self,
        hash_client: &reqwest::Client,
        creds: &Credentials,
        path: &str,
        tr: &str,
        body: &serde_json::Value,
        window: Option<crate::n18_order_guard::ExecutionWindow>,
    ) -> Result<serde_json::Value> {
        self.submit_with_admission(hash_client, creds, path, tr, body, OrderAdmission {
            window,
            persist_attempt: None,
        }).await
    }

    async fn submit_with_admission(
        &self,
        hash_client: &reqwest::Client,
        creds: &Credentials,
        path: &str,
        tr: &str,
        body: &serde_json::Value,
        admission: OrderAdmission<'_>,
    ) -> Result<serde_json::Value> {
        let window = admission.window;
        self.check(path, tr, body, window)?;
        let started_at = std::time::Instant::now();
        let hk = hashkey_at(hash_client, &self.base, creds, body).await.ok();
        let mut request = self.client.post(format!("{}{}", self.base, path));
        for (k, v) in common_headers(creds, tr, hk.as_deref()) {
            request = request.header(k, v);
        }
        let request = request.json(body).build()?;
        if request.url().path() != path
            || request.url().query().is_some()
            || request.url().fragment().is_some()
        {
            return Err(crate::n18_order_guard::invalid());
        }
        self.check(path, tr, body, window)?;
        if let Some(persist_attempt) = admission.persist_attempt {
            persist_attempt.await?;
            self.check(path, tr, body, window)?;
        }
        let response = match self.client.execute(request).await {
            Ok(response) => response,
            Err(_) => {
                let decision = crate::order_response::classify("kis", path, tr, 0, &[], false);
                crate::n18_order_guard::record_response(window, (self.now)(), 0, Some(&decision));
                return Err(crate::order_response::ResponseError::new(decision, Vec::new()).into());
            }
        };
        let status = response.status();
        let text = match response.text().await {
            Ok(text) => text,
            Err(_) => {
                let decision = crate::order_response::classify("kis", path, tr, status.as_u16(), &[], false);
                crate::n18_order_guard::record_response(window, (self.now)(), status.as_u16(), Some(&decision));
                return Err(crate::order_response::ResponseError::new(decision, Vec::new()).into());
            }
        };
        let decision=crate::order_response::classify("kis",path,tr,status.as_u16(),text.as_bytes(),true);
        let timing=crate::n18_order_guard::record_response(window,(self.now)(),status.as_u16(),Some(&decision))
            .or_else(||crate::n18_order_guard::record_undefined_window(path,tr,body,(self.now)(),status.as_u16(),Some(&decision)));
        observability::record_call(
            "execution",
            "prod",
            "POST",
            observability::infer_category(path),
            tr,
            status.as_u16(),
            observability::rt_cd_from_text(&text).as_deref(),
            started_at.elapsed(),
        );
        // The sole classifier result is carried to every consumer. Never replay
        // an order after any HTTP response, including a known refusal.
        if decision.outcome!=crate::order_response::ACCEPTED {
            return Err(crate::order_response::ResponseError::new(decision,text.as_bytes().to_vec()).into());
        }
        let mut value:serde_json::Value=serde_json::from_str(&text)?;
        value["_order_response"]=serde_json::to_value(&decision)?;
        if let Some(timing) = timing {
            value["_order_session"] = timing;
        }
        Ok(value)
    }
}

// Operator preparation freezes hashkey/token headers before its digest is approved.
pub(crate) async fn prepare_n18_request(
    client: &reqwest::Client,
    creds: &Credentials,
    order: &OrderRequest,
) -> Result<reqwest::Request> {
    let body = order_body(order);
    validate_stop_order_body(&body)?;
    let hk = hashkey_at(client, Mode::Prod.rest_host(), creds, &body).await?;
    if hk.is_empty() {
        anyhow::bail!("KIS hashkey unavailable")
    }
    let mut request = client.post(format!("{}{}", Mode::Prod.rest_host(), order_path()));
    for (k, v) in common_headers(creds, order_tr_id(Mode::Prod, order.side), Some(&hk)) {
        request = request.header(k, v)
    }
    Ok(request.json(&body).build()?)
}

pub(crate) fn order_execution_window(
    root: &str,
    req: &OrderRequest,
    now: chrono::DateTime<chrono::Utc>,
) -> Result<crate::n18_order_guard::ExecutionWindow> {
    crate::order_execution_window::resolve(
        root,
        order_path(),
        order_tr_id(Mode::Prod, req.side),
        &order_body(req),
        now,
    )?
    .ok_or_else(|| crate::n18_order_guard::session_denial(false))
}

pub(crate) async fn submit_order_in_window(
    client: &reqwest::Client,
    mode: Mode,
    creds: &Credentials,
    req: &OrderRequest,
    window: crate::n18_order_guard::ExecutionWindow,
) -> Result<serde_json::Value> {
    crate::live_orders::require().map_err(anyhow::Error::msg)?;
    OrderTransport::production()
        .submit(
            client,
            creds,
            order_path(),
            order_tr_id(mode, req.side),
            &order_body(req),
            Some(window),
        )
        .await
}

impl OrderTransport {
    pub(crate) async fn submit_registered_stop_order(
        &self,
        client: &reqwest::Client,
        creds: &Credentials,
        req: &OrderRequest,
        window: crate::n18_order_guard::ExecutionWindow,
        persist_attempt: StopEgress<'_>,
    ) -> Result<serde_json::Value> {
        crate::live_orders::require().map_err(anyhow::Error::msg)?;
        self.submit_with_admission(
            client, creds, order_path(), order_tr_id(Mode::Prod, req.side),
            &order_body(req),
            OrderAdmission { window: Some(window), persist_attempt: Some(persist_attempt) },
        ).await
    }

    pub(crate) async fn submit_cancel_with_input_window(
        &self,
        client: &reqwest::Client,
        creds: &Credentials,
        req: &CancelRequest,
        until: Option<i64>,
        persist_attempt: StopEgress<'_>,
    ) -> Result<serde_json::Value> {
        crate::live_orders::require().map_err(anyhow::Error::msg)?;
        self.submit_with_admission(
            client, creds, cancel_path(), cancel_tr_id(Mode::Prod), &cancel_body(req)?,
            OrderAdmission {
                window: until.map(crate::n18_order_guard::ExecutionWindow::dependent_stop_cancel),
                persist_attempt: Some(persist_attempt),
            },
        ).await
    }
}

pub(crate) async fn submit_raw_post_in_window(
    client: &reqwest::Client,
    _mode: Mode,
    creds: &Credentials,
    api_url: &str,
    tr_id: &str,
    body: &serde_json::Value,
    window: Option<crate::n18_order_guard::ExecutionWindow>,
) -> Result<serde_json::Value> {
    crate::live_orders::require().map_err(anyhow::Error::msg)?;
    OrderTransport::production()
        .submit(client, creds, api_url, tr_id, body, window)
        .await
}

/// Typed cancellation already normalized its explicit 02 default upstream;
/// raw cancellation never inherits that default.
pub async fn submit_cancel(
    client: &reqwest::Client,
    mode: Mode,
    creds: &Credentials,
    req: &CancelRequest,
) -> Result<serde_json::Value> {
    crate::live_orders::require().map_err(anyhow::Error::msg)?;
    OrderTransport::production()
        .submit(
            client,
            creds,
            cancel_path(),
            cancel_tr_id(mode),
            &cancel_body(req)?,
            None,
        )
        .await
}

#[cfg(test)]
fn parse_text_field<'a>(row: &'a serde_json::Value, keys: &[&str]) -> Option<&'a str> {
    keys.iter()
        .find_map(|key| row.get(*key).and_then(|value| value.as_str()))
        .map(str::trim)
        .filter(|value| !value.is_empty())
}

#[cfg(test)]
fn parse_number_field(row: &serde_json::Value, keys: &[&str]) -> f64 {
    keys.iter()
        .find_map(|key| {
            row.get(*key).and_then(|value| match value {
                serde_json::Value::String(text) => text.parse::<f64>().ok(),
                serde_json::Value::Number(number) => number.as_f64(),
                _ => None,
            })
        })
        .unwrap_or(0.0)
}

#[cfg(test)]
fn parse_generic_intraday_candles(resp: &serde_json::Value) -> Vec<crate::candle::Candle> {
    let arr = match resp.get("output2").and_then(|v| v.as_array()) {
        Some(a) => a,
        None => return vec![],
    };
    let mut out = Vec::with_capacity(arr.len());
    for row in arr {
        let date = parse_text_field(row, &["stck_bsop_date", "xymd", "XYMD"]).unwrap_or("");
        let time = parse_text_field(row, &["stck_cntg_hour", "xhms", "XHMS"]).unwrap_or("");
        let ts = parse_yyyymmdd_hhmmss(date, time);
        if ts <= 0 {
            continue;
        }
        let close = {
            let current = parse_number_field(
                row,
                &[
                    "stck_prpr",
                    "bstp_nmix_prpr",
                    "ovrs_nmix_prpr",
                    "LAST",
                    "last",
                    "optn_prpr",
                ],
            );
            if current > 0.0 {
                current
            } else {
                parse_number_field(row, &["stck_clpr"])
            }
        };
        out.push(crate::candle::Candle {
            ts,
            open: parse_number_field(
                row,
                &[
                    "stck_oprc",
                    "bstp_nmix_oprc",
                    "ovrs_nmix_oprc",
                    "ovrs_prod_oprc",
                    "OPEN",
                    "open",
                    "optn_oprc",
                ],
            ),
            high: parse_number_field(
                row,
                &[
                    "stck_hgpr",
                    "bstp_nmix_hgpr",
                    "ovrs_nmix_hgpr",
                    "ovrs_prod_hgpr",
                    "HIGH",
                    "high",
                    "optn_hgpr",
                ],
            ),
            low: parse_number_field(
                row,
                &[
                    "stck_lwpr",
                    "bstp_nmix_lwpr",
                    "ovrs_nmix_lwpr",
                    "ovrs_prod_lwpr",
                    "LOW",
                    "low",
                    "optn_lwpr",
                ],
            ),
            close,
            volume: parse_number_field(row, &["cntg_vol", "acml_vol", "evol", "EVOL"]),
        });
    }
    out.sort_by_key(|c| c.ts);
    out
}

#[cfg(test)]
pub fn parse_intraday_daily_candles(resp: &serde_json::Value) -> Vec<crate::candle::Candle> {
    parse_generic_intraday_candles(resp)
}

#[cfg(test)]
fn parse_yyyymmdd_hhmmss(date: &str, time: &str) -> i64 {
    if date.len() != 8 || time.is_empty() {
        return 0;
    }
    let time = format!("{time:0>6}");
    // KIS 가 주는 날짜·시각은 KST 벽시계다 — 절대 시각으로 바꿔 저장한다.
    chrono::NaiveDateTime::parse_from_str(&format!("{date}{time}"), "%Y%m%d%H%M%S")
        .map(crate::candle::kst_naive_to_epoch)
        .unwrap_or(0)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn swp4f1_cancel_body_requires_original_venue() {
        let mut req: CancelRequest = serde_json::from_value(serde_json::json!({
            "mode":"prod", "account":"fixture", "product_code":"01",
            "krx_fwdg_ord_orgno":"org", "orgn_odno":"123", "ord_dvsn":"00",
            "rvse_cncl_dvsn_cd":"02"
        }))
        .unwrap();
        assert_eq!(
            cancel_body(&req).unwrap_err().to_string(),
            "원주문 거래소 확인 실패"
        );
        for venue in ["KRX", "NXT", "SOR"] {
            req.excg_id = venue.into();
            let body = cancel_body(&req).unwrap();
            assert_eq!(body["EXCG_ID_DVSN_CD"], venue);
            assert_eq!(body["ORGN_ODNO"], "123");
        }
        req.rvse_cncl_dvsn_cd = "01".into();
        assert_eq!(cancel_body(&req).unwrap()["EXCG_ID_DVSN_CD"], "SOR");
        req.excg_id = " ".into();
        assert!(cancel_body(&req).is_err());
    }

    #[test]
    fn tr_ids_match_docs() {
        assert_eq!(order_tr_id(Mode::Prod, Side::Buy), "TTTC0012U");
        assert_eq!(order_tr_id(Mode::Prod, Side::Sell), "TTTC0011U");
        assert_eq!(cancel_tr_id(Mode::Prod), "TTTC0013U");
    }

    /// 모의 입력은 실전으로 변환하지 않고 명시적으로 거부한다.
    #[test]
    fn mode_from_str_is_fail_closed() {
        assert_eq!(Mode::from_str("prod").unwrap(), Mode::Prod);
        assert_eq!(Mode::from_str(" PROD ").unwrap(), Mode::Prod);
        for input in ["vps", "paper", "VPS", "", "모의"] {
            assert!(Mode::from_str(input).is_err(), "input={input}");
        }
        assert_eq!(
            Mode::Prod.rest_host(),
            "https://openapi.koreainvestment.com:9443"
        );
    }

    #[test]
    fn request_mode_remains_a_required_compatibility_input() {
        let payload = serde_json::json!({
            "account": "12345678",
            "product_code": "01",
            "code": "005930",
            "side": "buy",
            "qty": 1,
            "price": 70000
        });
        assert!(serde_json::from_value::<OrderRequest>(payload.clone()).is_err());

        let mut with_mode = payload;
        with_mode["mode"] = serde_json::Value::String("prod".to_string());
        let request = serde_json::from_value::<OrderRequest>(with_mode).expect("required mode");
        assert_eq!(request._mode, "prod");

        let cancel = serde_json::json!({
            "account": "12345678",
            "product_code": "01",
            "krx_fwdg_ord_orgno": "001",
            "orgn_odno": "123",
            "ord_dvsn": "00",
            "rvse_cncl_dvsn_cd": "02"
        });
        assert!(serde_json::from_value::<CancelRequest>(cancel.clone()).is_err());
        let mut cancel_with_mode = cancel;
        cancel_with_mode["mode"] = serde_json::Value::String("prod".to_string());
        let request =
            serde_json::from_value::<CancelRequest>(cancel_with_mode).expect("required mode");
        assert_eq!(request._mode, "prod");
    }

    #[test]
    fn order_body_shape() {
        let req = OrderRequest {
            _mode: "prod".into(),
            account: "12345678".into(),
            product_code: "01".into(),
            code: "005930".into(),
            side: Side::Buy,
            qty: 10,
            price: 70000,
            ord_dvsn: "00".into(),
            cndt_pric: None,
            excg_id: "KRX".into(),
        };
        let body = order_body(&req);
        assert_eq!(body["PDNO"], "005930");
        assert_eq!(body["ORD_QTY"], "10");
        assert_eq!(body["ORD_UNPR"], "70000");
        assert_eq!(body["ORD_DVSN"], "00");
        assert_eq!(body["EXCG_ID_DVSN_CD"], "KRX");
        // A normal order carries no stop condition price.
        assert!(body.get("CNDT_PRIC").is_none());
    }

    #[test]
    fn stop_order_body_includes_condition_price() {
        // B2: a broker-resident stop adds CNDT_PRIC; normal fields unchanged.
        let req = OrderRequest {
            _mode: "prod".into(),
            account: "12345678".into(),
            product_code: "01".into(),
            code: "005930".into(),
            side: Side::Sell,
            qty: 5,
            price: 68_000,
            ord_dvsn: kis_stop_ord_dvsn(),
            cndt_pric: Some(69_000),
            excg_id: "KRX".into(),
        };
        let body = order_body(&req);
        assert_eq!(body["ORD_DVSN"], "22");
        assert_eq!(body["CNDT_PRIC"], "69000");
        validate_stop_order_body(&body).unwrap();
        assert_eq!(body["ORD_UNPR"], "68000");
        // A zero/None stop price must not emit the field (no accidental stop).
        let plain = OrderRequest {
            cndt_pric: Some(0),
            ord_dvsn: "00".into(),
            ..req
        };
        assert!(order_body(&plain).get("CNDT_PRIC").is_none());
    }

    #[tokio::test]
    async fn stop_division_is_verified_before_hashkey_and_physical_order() {
        use std::sync::{Arc, Mutex};
        let received = Arc::new(Mutex::new(Vec::<serde_json::Value>::new()));
        let calls = Arc::new(Mutex::new(Vec::<String>::new()));
        let (bodies, paths) = (received.clone(), calls.clone());
        let app = axum::Router::new().fallback(move |request: axum::extract::Request| {
            let (bodies, paths) = (bodies.clone(), paths.clone());
            async move {
                let path = request.uri().path().to_string();
                paths.lock().unwrap().push(path.clone());
                if path == "/uapi/hashkey" {
                    return axum::Json(serde_json::json!({"HASH":"fixture"}));
                }
                assert_eq!(path, order_path());
                let raw = axum::body::to_bytes(request.into_body(), 8192)
                    .await
                    .unwrap();
                bodies
                    .lock()
                    .unwrap()
                    .push(serde_json::from_slice(&raw).unwrap());
                axum::Json(serde_json::json!({"rt_cd":"0","output":{"ODNO":"0000000001"}}))
            }
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let now = chrono::DateTime::parse_from_rfc3339("2026-11-12T10:06:00+09:00")
            .unwrap()
            .with_timezone(&chrono::Utc);
        let clock: Arc<dyn Fn() -> chrono::DateTime<chrono::Utc> + Send + Sync> =
            Arc::new(move || now);
        let client = reqwest::Client::builder()
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .timeout(std::time::Duration::from_secs(2))
            .build()
            .unwrap();
        let transport = OrderTransport {
            client: client.clone(),
            base: base.clone(),
            now: clock,
            policy: crate::n18_order_guard::Policy::parse(include_bytes!(
                "../../contracts/temporary-order-policy.json"
            )),
        };
        let creds = Credentials {
            app_key: "fixture-key".into(),
            app_sec: "fixture-secret".into(),
            access_token: "fixture-token".into(),
        };
        let valid = OrderRequest {
            _mode: "prod".into(),
            account: "12345678".into(),
            product_code: "01".into(),
            code: "005930".into(),
            side: Side::Sell,
            qty: 5,
            price: 68000,
            ord_dvsn: kis_stop_ord_dvsn(),
            cndt_pric: Some(69000),
            excg_id: "KRX".into(),
        };
        assert_eq!(valid.ord_dvsn, "22");
        for invalid in [
            OrderRequest {
                ord_dvsn: "00".into(),
                ..valid.clone()
            },
            OrderRequest {
                cndt_pric: None,
                ..valid.clone()
            },
            OrderRequest {
                cndt_pric: Some(0),
                ..valid.clone()
            },
            OrderRequest {
                price: 0,
                ..valid.clone()
            },
            OrderRequest {
                excg_id: "SOR".into(),
                ..valid.clone()
            },
        ] {
            let error = transport
                .submit(
                    &client,
                    &creds,
                    order_path(),
                    order_tr_id(Mode::Prod, invalid.side),
                    &order_body(&invalid),
                    Some(crate::n18_order_guard::ExecutionWindow::new(now.timestamp()-3600, now.timestamp()+3600)),
                )
                .await
                .unwrap_err();
            let denial = error
                .downcast_ref::<crate::n18_order_guard::Denial>()
                .unwrap();
            assert_eq!(denial.code, "order_stop_invalid");
            assert!(!denial.sent);
            assert!(
                calls.lock().unwrap().is_empty(),
                "invalid stops must not even request hashkey"
            );
        }
        for venue in ["KRX", "NXT"] {
            let request = OrderRequest {
                excg_id: venue.into(),
                ..valid.clone()
            };
            let response = transport
                .submit(
                    &client,
                    &creds,
                    order_path(),
                    order_tr_id(Mode::Prod, request.side),
                    &order_body(&request),
                    Some(crate::n18_order_guard::ExecutionWindow::new(now.timestamp()-3600, now.timestamp()+3600)),
                )
                .await
                .unwrap();
            assert_eq!(response["output"]["ODNO"], "0000000001");
        }
        let bodies = received.lock().unwrap();
        assert_eq!(bodies.len(), 2);
        for (body, venue) in bodies.iter().zip(["KRX", "NXT"]) {
            assert_eq!(body["ORD_DVSN"], "22");
            assert_eq!(body["CNDT_PRIC"], "69000");
            assert_eq!(body["ORD_UNPR"], "68000");
            assert_eq!(body["ORD_QTY"], "5");
            assert_eq!(body["EXCG_ID_DVSN_CD"], venue);
        }
        assert_eq!(calls.lock().unwrap().len(), 4);
        drop(bodies);
        server.abort();
        let _ = server.await;
    }

    #[test]
    fn headers_include_appkey() {
        let creds = Credentials {
            app_key: "AK".into(),
            app_sec: "AS".into(),
            access_token: "TOK".into(),
        };
        let h = common_headers(&creds, "TTTC0012U", Some("hash123"));
        assert_eq!(h["authorization"], "Bearer TOK");
        assert_eq!(h["appkey"], "AK");
        assert_eq!(h["hashkey"], "hash123");
    }

    #[test]
    fn core_kis_origin_gate_is_execution_only() {
        assert!(require_kis_execution_origin("execution").is_ok());
        for denied in [
            "",
            "unclassified",
            "market_data",
            "manual",
            "portfolio_read",
        ] {
            assert!(
                require_kis_execution_origin(denied).is_err(),
                "core origin unexpectedly allowed: {denied}"
            );
        }
    }

    #[test]
    fn parse_intraday_rows_returns_sorted_candles() {
        let resp = serde_json::json!({
            "output2": [
                {
                    "stck_bsop_date": "20240514",
                    "stck_cntg_hour": "090100",
                    "stck_prpr": "70500",
                    "stck_oprc": "70400",
                    "stck_hgpr": "70600",
                    "stck_lwpr": "70300",
                    "cntg_vol": "120"
                },
                {
                    "stck_bsop_date": "20240514",
                    "stck_cntg_hour": "090000",
                    "stck_prpr": "70400",
                    "stck_oprc": "70300",
                    "stck_hgpr": "70500",
                    "stck_lwpr": "70200",
                    "cntg_vol": "100"
                }
            ]
        });

        let candles = parse_intraday_daily_candles(&resp);

        assert_eq!(candles.len(), 2);
        assert!(candles[0].ts < candles[1].ts);
        assert_eq!(candles[0].close, 70400.0);
        assert_eq!(candles[1].volume, 120.0);
    }
}

#[cfg(test)]
#[path = "order_reservation_tests.rs"]
mod order_reservation_tests;

// Test-only factory: no credentials are loaded and only IP-literal loopback HTTP is allowed.
#[cfg(test)]
pub(crate) fn loopback_order_transport(
    base: &str,
    now: std::sync::Arc<dyn Fn() -> chrono::DateTime<chrono::Utc> + Send + Sync>,
) -> Result<(OrderTransport, reqwest::Client, Credentials)> {
    let url = reqwest::Url::parse(base)?;
    let ip: std::net::IpAddr = url.host_str().context("fixture host")?.parse()?;
    anyhow::ensure!(
        url.scheme() == "http"
            && ip.is_loopback()
            && url.username().is_empty()
            && url.password().is_none()
            && url.query().is_none()
            && url.fragment().is_none()
            && url.path() == "/",
        "loopback fixture only"
    );
    let client = reqwest::Client::builder()
        .no_proxy()
        .timeout(std::time::Duration::from_secs(2))
        .redirect(reqwest::redirect::Policy::none())
        .build()?;
    let transport = OrderTransport {
        client: client.clone(),
        base: base.trim_end_matches('/').into(),
        now,
        policy: crate::n18_order_guard::Policy::parse(include_bytes!(
            "../../contracts/temporary-order-policy.json"
        )),
    };
    let creds = Credentials {
        app_key: "fixture-key".into(),
        app_sec: "fixture-secret".into(),
        access_token: "fixture-token".into(),
    };
    Ok((transport, client, creds))
}
#[cfg(test)]
pub(crate) async fn submit_order_in_window_at_loopback(
    base: &str,
    now: std::sync::Arc<dyn Fn() -> chrono::DateTime<chrono::Utc> + Send + Sync>,
    req: &OrderRequest,
    window: crate::n18_order_guard::ExecutionWindow,
) -> Result<serde_json::Value> {
    let (transport, client, creds) = loopback_order_transport(base, now)?;
    transport
        .submit(
            &client,
            &creds,
            order_path(),
            order_tr_id(Mode::Prod, req.side),
            &order_body(req),
            Some(window),
        )
        .await
}
#[cfg(test)]
pub(crate) async fn submit_raw_post_in_window_at_loopback(
    base: &str,
    now: std::sync::Arc<dyn Fn() -> chrono::DateTime<chrono::Utc> + Send + Sync>,
    path: &str,
    tr: &str,
    body: &serde_json::Value,
    window: Option<crate::n18_order_guard::ExecutionWindow>,
) -> Result<serde_json::Value> {
    let (transport, client, creds) = loopback_order_transport(base, now)?;
    transport
        .submit(&client, &creds, path, tr, body, window)
        .await
}

#[cfg(test)]
#[path = "order_input_roundtrip_tests.rs"]
mod order_input_roundtrip_tests;
