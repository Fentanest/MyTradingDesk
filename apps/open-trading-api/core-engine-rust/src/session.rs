//! 한국 주식 세션(시간대) → 주문 라우팅 정책. 진입 시각에 따라 거래소(KRX/NXT)와
//! 주문구분(정규/동시호가/장전·장후 시간외)을 골라, **그 시간에 수용되지 않는 주문을
//! 넣어 튕기는 일을 막는다**. 순수 함수(시각만 입력) — I/O 없음, 테스트로 고정.
//!
//! 시간 숫자는 `contracts/domestic-session-contract.json`의 named boundary 한 벌이
//! 정본이고, 이 파일·ls-market-feed `sessions.go`·desk는 그 초 단위 projection이다.
//! Track A에서 공식 09:00:30 경계를 확인해 종전 backend 09:00/desk 09:00:30
//! 이중 시간표를 기각했다. `tradeable`·`order_entry_only`·`execution_open`은
//! 겹칠 수 있는 별도 능력으로 보존한다.
//! 모든 시각 KST.
//! - KRX: 장전시간외종가 08:30–08:40 / 시작동시호가 08:30–09:00 / 정규 09:00–15:20 /
//!   마감동시호가 15:20–15:30 / 장후시간외종가 15:40–16:00 / 2026-09-14부터 애프터마켓 16:00–20:00
//! - NXT(넥스트레이드): 프리 08:00–08:50 / 메인 09:00:30–15:20 /
//!   접수 제한 15:20–15:30 / 종가매매 15:30–16:00 /
//!   애프터 호가 15:30–20:00(체결 15:40부터)
//!
//! KIS ORD_DVSN(주문구분) — KIS 공식 표준 코드:
//!   00 지정가 · 01 시장가 · 05 장전시간외 · 06 장후시간외 · 41~47 KRX 애프터마켓
//! KIS EXCG_ID_DVSN_CD(거래소ID): "KRX" · "NXT" · "SOR"(최선집행, 양 거래소 자동라우팅)

use std::sync::OnceLock;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum KrxPhase {
    Closed,
    OpeningAuction,     // 장 시작 동시호가 (08:30–09:00)
    Regular,            // 정규장 연속매매 (09:00–15:20)
    ClosingAuction,     // 장 마감 동시호가 (15:20–15:30)
    PostOffhoursClose,  // 장후 시간외 종가 (15:40–16:00)
    PostOffhoursSingle, // 시행일 전 시간외 단일가 (16:00–18:00, 주문 07 생성은 금지)
    Aftermarket,        // KRX 애프터마켓 접속매매 (시행일 이후 16:00–20:00)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum NxtPhase {
    Closed,
    Pre,                  // 프리마켓 체결 (08:00–08:50)
    Main,                 // 메인마켓 체결 (09:00:30–15:20)
    RestrictedOrderEntry, // 접수 제한 (15:20–15:30)
    After,                // 애프터 호가 (15:30–20:00), 체결은 15:40부터
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct MarketSession {
    pub krx: KrxPhase,
    pub nxt: NxtPhase,
    pub is_trading_day: bool,
    pub tradeable: bool,
    pub order_entry_only: bool,
    pub execution_open: bool,
}

#[inline]
fn within(seconds: i32, start: i32, end: i32) -> bool {
    start <= seconds && seconds < end
}
#[inline]
#[cfg(test)]
fn hms(h: i32, m: i32, s: i32) -> i32 {
    h * 3600 + m * 60 + s
}

struct DomesticSessionProjection {
    effective_from: String,
    boundaries: std::collections::HashMap<String, i32>,
    legacy_boundaries: std::collections::HashMap<String, i32>,
}

fn domestic_projection() -> &'static DomesticSessionProjection {
    static PROJECTION: OnceLock<DomesticSessionProjection> = OnceLock::new();
    PROJECTION.get_or_init(|| {
        let value: serde_json::Value = serde_json::from_str(include_str!(
            "../../contracts/domestic-session-contract.json"
        ))
        .expect("domestic session contract must parse");
        let boundaries = serde_json::from_value(value["boundaries"].clone())
            .expect("domestic session boundaries must parse");
        let legacy_boundaries = serde_json::from_value(
            value["effective_selector"]["legacy_overrides"]["boundaries"].clone(),
        )
        .expect("legacy domestic session boundaries must parse");
        DomesticSessionProjection {
            effective_from: value["effective_selector"]["rules"][0]["effective_from"]
                .as_str()
                .expect("domestic effective_from")
                .to_owned(),
            boundaries,
            legacy_boundaries,
        }
    })
}

fn boundary(name: &str) -> i32 {
    *domestic_projection()
        .boundaries
        .get(name)
        .unwrap_or_else(|| panic!("missing domestic boundary {name}"))
}

fn krx_phase(seconds: i32, aftermarket_effective: bool) -> KrxPhase {
    // 우선순위: 정규/마감동시호가가 시작동시호가 창과 겹치지 않게 먼저 매칭(sessions.go와 동일 순서).
    if within(
        seconds,
        boundary("krx_regular_open"),
        boundary("nxt_close_restriction_open"),
    ) {
        KrxPhase::Regular
    } else if within(
        seconds,
        boundary("nxt_close_restriction_open"),
        boundary("nxt_after_order_open"),
    ) {
        KrxPhase::ClosingAuction
    } else if within(
        seconds,
        boundary("krx_opening_auction_open"),
        boundary("krx_regular_open"),
    ) {
        KrxPhase::OpeningAuction
    } else if aftermarket_effective
        && within(
            seconds,
            boundary("krx_after_open"),
            boundary("krx_after_close"),
        )
    {
        KrxPhase::Aftermarket
    } else if !aftermarket_effective
        && within(
            seconds,
            boundary("closing_price_end"),
            *domestic_projection()
                .legacy_boundaries
                .get("krx_offhours_end")
                .expect("legacy close"),
        )
    {
        KrxPhase::PostOffhoursSingle
    } else if within(
        seconds,
        boundary("nxt_after_execution_open"),
        boundary("closing_price_end"),
    ) {
        KrxPhase::PostOffhoursClose
    } else {
        KrxPhase::Closed
    }
}

pub fn krx_phase_code(phase: KrxPhase) -> &'static str {
    match phase {
        KrxPhase::Closed => "closed",
        KrxPhase::OpeningAuction => "opening_auction",
        KrxPhase::Regular => "regular",
        KrxPhase::ClosingAuction => "closing_auction",
        KrxPhase::PostOffhoursClose => "post_offhours_close",
        KrxPhase::PostOffhoursSingle => "post_offhours_single",
        KrxPhase::Aftermarket => "krx_aftermarket",
    }
}

pub fn nxt_phase_code(phase: NxtPhase) -> &'static str {
    match phase {
        NxtPhase::Closed => "closed",
        NxtPhase::Pre => "pre",
        NxtPhase::Main => "main",
        NxtPhase::RestrictedOrderEntry => "restricted_order_entry",
        NxtPhase::After => "after",
    }
}

fn nxt_phase(seconds: i32) -> NxtPhase {
    if within(
        seconds,
        boundary("nxt_main_open"),
        boundary("nxt_close_restriction_open"),
    ) {
        NxtPhase::Main
    } else if within(
        seconds,
        boundary("nxt_close_restriction_open"),
        boundary("nxt_after_order_open"),
    ) {
        NxtPhase::RestrictedOrderEntry
    } else if within(
        seconds,
        boundary("nxt_after_order_open"),
        boundary("nxt_after_close"),
    ) {
        NxtPhase::After
    } else if within(seconds, boundary("nxt_pre_open"), boundary("nxt_pre_close")) {
        NxtPhase::Pre
    } else {
        NxtPhase::Closed
    }
}

impl MarketSession {
    /// 초(자정 기준)와 거래일 여부로 세션을 만든다. 휴장이면 모두 Closed.
    #[cfg(test)]
    pub fn from_seconds(seconds: i32, is_trading_day: bool) -> Self {
        Self::from_seconds_on(seconds, is_trading_day, "2026-09-13")
    }

    /// 시행일 selector가 고른 거래일 시간표로 세션을 만든다.
    pub fn from_seconds_on(seconds: i32, is_trading_day: bool, trading_date: &str) -> Self {
        if !is_trading_day {
            return MarketSession {
                krx: KrxPhase::Closed,
                nxt: NxtPhase::Closed,
                is_trading_day: false,
                tradeable: false,
                order_entry_only: false,
                execution_open: false,
            };
        }
        let krx = krx_phase(
            seconds,
            trading_date >= domestic_projection().effective_from.as_str(),
        );
        let nxt = nxt_phase(seconds);
        let order_entry_only = within(
            seconds,
            boundary("nxt_pre_close"),
            boundary("krx_regular_open"),
        ) || within(
            seconds,
            boundary("nxt_close_restriction_open"),
            boundary("nxt_after_execution_open"),
        );
        let execution_open = nxt == NxtPhase::Pre
            || krx == KrxPhase::Regular
            || nxt == NxtPhase::Main
            || within(
                seconds,
                boundary("nxt_after_order_open"),
                boundary("closing_price_end"),
            )
            || within(
                seconds,
                boundary("nxt_after_execution_open"),
                boundary("nxt_after_close"),
            );
        let offhours =
            crate::order_routing_contract::krx_pre_offhours_active_for_ordinary(seconds)
                || matches!(
                    krx,
                    KrxPhase::PostOffhoursClose
                        | KrxPhase::PostOffhoursSingle
                        | KrxPhase::Aftermarket
                );
        MarketSession {
            krx,
            nxt,
            is_trading_day: true,
            tradeable: execution_open || order_entry_only || offhours,
            order_entry_only,
            execution_open,
        }
    }

    /// 현재 KST 시각(unix seconds)으로 세션 판정. 주말은 비거래일, 공휴일 집합은 선택.
    #[cfg(test)]
    pub fn from_unix(ts: i64, holidays: &std::collections::HashSet<String>) -> Self {
        let kst = ts + crate::util::KST_OFFSET_SECS;
        let secs_of_day = kst.rem_euclid(86_400);
        // 1970-01-01(목)부터의 일수로 요일/날짜 계산.
        let days = kst.div_euclid(86_400);
        let weekday = ((days % 7) + 4).rem_euclid(7); // 0=일..6=토 (1970-01-01=목=4)
        let is_weekend = weekday == 0 || weekday == 6;
        let date = civil_from_days(days);
        let is_trading_day = !is_weekend && !holidays.contains(&date);
        Self::from_seconds_on(secs_of_day as i32, is_trading_day, &date)
    }
}

/// unix-day(1970 기준) → "YYYY-MM-DD"(KST 달력일). Howard Hinnant 알고리즘.
#[cfg(test)]
fn civil_from_days(z: i64) -> String {
    let z = z + 719_468;
    let era = if z >= 0 { z } else { z - 146_096 } / 146_097;
    let doe = z - era * 146_097;
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let y = yoe + era * 400;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let d = doy - (153 * mp + 2) / 5 + 1;
    let m = if mp < 10 { mp + 3 } else { mp - 9 };
    let y = if m <= 2 { y + 1 } else { y };
    format!("{:04}-{:02}-{:02}", y, m, d)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Venue {
    Krx,
    Nxt,
    /// 최선집행(Smart Order Routing) — 브로커가 KRX/NXT 중 최선 거래소로 라우팅.
    Sor,
}

impl Venue {
    pub fn kis_excg_id(self) -> &'static str {
        match self {
            Venue::Krx => "KRX",
            Venue::Nxt => "NXT",
            Venue::Sor => "SOR",
        }
    }
    pub fn parse(raw: &str) -> Option<Venue> {
        match raw.trim().to_uppercase().as_str() {
            "KRX" | "J" => Some(Venue::Krx),
            "NXT" | "NX" => Some(Venue::Nxt),
            "SOR" | "UN" | "UNIFIED" => Some(Venue::Sor),
            _ => None,
        }
    }
}

/// 세션 라우팅 결정. `blocked`가 Some이면 그 사유로 주문을 막아야 한다(튕김 방지).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct KisOrderPlan {
    pub ord_dvsn: String,
    pub excg_id: &'static str,
    /// true면 ORD_UNPR=0으로 보내야 함(장전·장후 시간외 종가는 종가 체결, 가격 0).
    pub zero_price: bool,
    pub blocked: Option<String>,
    /// 사람이 읽는 세션 라벨(로그/이벤트용).
    pub session_label: &'static str,
}

impl KisOrderPlan {
    fn blocked(reason: impl Into<String>, label: &'static str) -> Self {
        KisOrderPlan {
            ord_dvsn: "00".into(),
            excg_id: "KRX",
            zero_price: false,
            blocked: Some(reason.into()),
            session_label: label,
        }
    }
}

/// 공식 KIS KRX 애프터마켓 주문 의도를 wire code로 투영한다.
#[allow(dead_code)]
pub fn kis_aftermarket_ord_dvsn(intent: &str) -> Option<&'static str> {
    match intent {
        "limit" => Some("41"),
        "limit_ioc" => Some("42"),
        "limit_fok" => Some("43"),
        "best_limit" => Some("44"),
        "best_limit_ioc" => Some("45"),
        "best_limit_fok" => Some("46"),
        "priority_limit" => Some("47"),
        _ => None,
    }
}

/// NXT 프리마켓에서만 쓸 수 있는 공식 GTP 주문 의도를 wire code로 투영한다.
#[allow(dead_code)]
pub fn kis_nxt_gtp_ord_dvsn(intent: &str) -> Option<&'static str> {
    match intent {
        "limit_gtp" => Some("27"),
        "best_limit_gtp" => Some("28"),
        "priority_limit_gtp" => Some("29"),
        _ => None,
    }
}

fn kis_session_label(decision: &str, krx_phase: &str, nxt_phase: &str) -> &'static str {
    match decision {
        "krx_pre_offhours" => "장전시간외",
        "krx_post_close" => "장후시간외",
        "krx_aftermarket" => "KRX 애프터마켓",
        "nxt_gtp" => "NXT 프리마켓 GTP",
        "sor_continuous" => "본장",
        "krx_continuous" => match krx_phase {
            "opening_auction" | "closing_auction" => "동시호가",
            _ => "본장",
        },
        "nxt_continuous" => match nxt_phase {
            "pre" => "프리장",
            "after" => {
                if krx_phase == "krx_aftermarket" {
                    "NXT 애프터마켓"
                } else {
                    "애프터장"
                }
            }
            _ => "본장",
        },
        _ => "장마감",
    }
}

fn kis_excg_static(venue: &str) -> &'static str {
    match venue {
        "KRX" => "KRX",
        "NXT" => "NXT",
        "SOR" => "SOR",
        _ => "KRX",
    }
}

/// 달력 축별 3상태(KnownOpen/KnownClosed/Unknown)와 phase로 공용 계약(D515~D518, N2/N3/N6)을
/// 평가해 KIS 주문 계획을 반환한다.
pub fn resolve_kis_order_from_axes(
    krx_state: &str,
    krx_phase: &str,
    nxt_state: &str,
    nxt_phase: &str,
    krx_pre_offhours_active: bool,
    intent: &str,
    requested_venue: &str,
) -> KisOrderPlan {
    let input = crate::order_routing_contract::DomesticRoutingInput {
        broker: "kis".to_string(),
        krx_state: krx_state.to_string(),
        krx_phase: krx_phase.to_string(),
        nxt_state: nxt_state.to_string(),
        nxt_phase: nxt_phase.to_string(),
        krx_pre_offhours_active,
        requested_venue: requested_venue.to_string(),
        intent: intent.to_string(),
    };
    let out = crate::order_routing_contract::evaluate_domestic_routing(&input);
    if out.allowed {
        return KisOrderPlan {
            ord_dvsn: out.order_type_code,
            excg_id: kis_excg_static(&out.resolved_venue),
            zero_price: out.zero_price,
            blocked: None,
            session_label: kis_session_label(&out.decision, krx_phase, nxt_phase),
        };
    }
    match out.block_reason_code.as_str() {
        "calendar_unverified" => KisOrderPlan::blocked("calendar_unverified", "세션 확인 불가"),
        "market_closed" => KisOrderPlan::blocked("휴장일 — 주문 불가", "휴장"),
        "venue_closed" | "session_closed" => KisOrderPlan::blocked("장 마감 — 주문 불가", "장마감"),
        "unsupported_order_intent" => {
            if krx_phase == "krx_aftermarket"
                && (requested_venue.is_empty() || requested_venue == "KRX")
            {
                KisOrderPlan::blocked(
                    "KRX 애프터마켓에서 지원하지 않는 가격조건",
                    "KRX 애프터마켓",
                )
            } else if intent.ends_with("_gtp") {
                KisOrderPlan::blocked("NXT GTP는 프리마켓에서만 허용", "동시호가")
            } else if krx_phase == "post_offhours_close"
                && (requested_venue == "KRX" || requested_venue.is_empty())
            {
                KisOrderPlan::blocked("현재 세션에서 지원하지 않는 가격조건", "장후시간외")
            } else {
                KisOrderPlan::blocked("현재 세션에서 지원하지 않는 가격조건", "본장")
            }
        }
        other => KisOrderPlan::blocked(other, "주문 불가"),
    }
}

/// 세션 + 주문의도(시장가 여부) + (선택)요청 거래소 → KIS 주문 계획.
///
/// 공용 계약 `order-session-routing-contract.json` (`D515`~`D518`, `N2`/`N3`/`N6`)에 위임한다.
#[cfg(test)]
pub fn resolve_kis_order(
    session: MarketSession,
    seconds: i32,
    want_market: bool,
    requested_venue: Option<Venue>,
) -> KisOrderPlan {
    resolve_kis_order_intent(
        session,
        seconds,
        if want_market { "market" } else { "limit" },
        requested_venue,
    )
}

#[cfg(test)]
pub fn resolve_kis_order_intent(
    session: MarketSession,
    seconds: i32,
    intent: &str,
    requested_venue: Option<Venue>,
) -> KisOrderPlan {
    let axis_state = if session.is_trading_day {
        "KnownOpen"
    } else {
        "KnownClosed"
    };
    let krx_pre_offhours_active = session.is_trading_day
        && session.krx == KrxPhase::OpeningAuction
        && crate::order_routing_contract::krx_pre_offhours_active_for_ordinary(seconds);
    let requested = requested_venue.map(Venue::kis_excg_id).unwrap_or("");
    resolve_kis_order_from_axes(
        axis_state,
        krx_phase_code(session.krx),
        axis_state,
        nxt_phase_code(session.nxt),
        krx_pre_offhours_active,
        intent,
        requested,
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    const DOMESTIC_SESSION_CONTRACT_PATH: &str = "../contracts/domestic-session-contract.json";

    #[derive(serde::Deserialize)]
    struct ContractPhaseWindow {
        phase: String,
        start_boundary: String,
        end_boundary: String,
    }

    #[derive(serde::Deserialize)]
    struct ContractVenueWindows {
        krx: Vec<ContractPhaseWindow>,
        nxt: Vec<ContractPhaseWindow>,
    }

    #[derive(serde::Deserialize)]
    struct ContractPreOffhoursWindow {
        start_boundary: String,
        end_boundary: String,
    }

    #[derive(serde::Deserialize)]
    struct ContractDeskWindow {
        start_boundary: String,
        end_boundary: String,
        regular_open: bool,
        tradeable: bool,
        order_entry_only: bool,
        execution_open: bool,
    }

    #[derive(serde::Deserialize)]
    struct ContractProjections {
        venue_phase_windows: ContractVenueWindows,
        krx_pre_offhours_window: ContractPreOffhoursWindow,
        desk_windows: Vec<ContractDeskWindow>,
    }

    #[derive(serde::Deserialize)]
    struct ContractOfficialWindows {
        krx: Vec<serde_json::Value>,
        nxt: Vec<serde_json::Value>,
    }

    #[derive(serde::Deserialize)]
    struct ContractSelectorRule {
        effective_from: String,
    }

    #[derive(serde::Deserialize)]
    struct ContractLegacyOverrides {
        boundaries: std::collections::HashMap<String, i32>,
        krx_phase: ContractPhaseWindow,
    }

    #[derive(serde::Deserialize)]
    struct ContractEffectiveSelector {
        rules: Vec<ContractSelectorRule>,
        legacy_overrides: ContractLegacyOverrides,
    }

    #[derive(serde::Deserialize)]
    struct DomesticSessionContract {
        version: u32,
        timezone: String,
        boundaries: std::collections::HashMap<String, i32>,
        effective_selector: ContractEffectiveSelector,
        official_windows: ContractOfficialWindows,
        projections: ContractProjections,
        required_boundary_probes: Vec<String>,
    }

    fn load_domestic_session_contract() -> DomesticSessionContract {
        let raw = std::fs::read_to_string(DOMESTIC_SESSION_CONTRACT_PATH).unwrap_or_else(|error| {
            panic!("국장 계약본을 읽을 수 없다 ({DOMESTIC_SESSION_CONTRACT_PATH}): {error}")
        });
        let contract: DomesticSessionContract =
            serde_json::from_str(&raw).expect("국장 계약본 JSON 파싱 실패");
        assert_eq!(contract.version, 3);
        assert!(!contract.boundaries.is_empty());
        assert!(!contract.official_windows.krx.is_empty());
        assert!(!contract.official_windows.nxt.is_empty());
        assert!(!contract.projections.venue_phase_windows.krx.is_empty());
        assert!(!contract.projections.venue_phase_windows.nxt.is_empty());
        assert!(!contract.projections.desk_windows.is_empty());
        assert!(!contract.required_boundary_probes.is_empty());
        contract
    }

    fn contract_boundary(contract: &DomesticSessionContract, name: &str) -> i32 {
        *contract
            .boundaries
            .get(name)
            .unwrap_or_else(|| panic!("계약 경계 {name:?}가 없다"))
    }

    fn contract_boundary_on(contract: &DomesticSessionContract, name: &str, legacy: bool) -> i32 {
        if legacy {
            if let Some(value) = contract
                .effective_selector
                .legacy_overrides
                .boundaries
                .get(name)
            {
                return *value;
            }
        }
        contract_boundary(contract, name)
    }

    fn phase_from_contract<'a>(
        second: i32,
        contract: &DomesticSessionContract,
        windows: &'a [ContractPhaseWindow],
    ) -> &'a str {
        windows
            .iter()
            .find(|window| {
                contract_boundary(contract, &window.start_boundary) <= second
                    && second < contract_boundary(contract, &window.end_boundary)
            })
            .map(|window| window.phase.as_str())
            .unwrap_or("closed")
    }

    fn phase_from_contract_on<'a>(
        second: i32,
        contract: &'a DomesticSessionContract,
        windows: &'a [ContractPhaseWindow],
        legacy_krx: bool,
    ) -> &'a str {
        if legacy_krx {
            let legacy = &contract.effective_selector.legacy_overrides.krx_phase;
            if contract_boundary_on(contract, &legacy.start_boundary, true) <= second
                && second < contract_boundary_on(contract, &legacy.end_boundary, true)
            {
                return legacy.phase.as_str();
            }
        }
        windows
            .iter()
            .filter(|window| !(legacy_krx && window.phase == "krx_aftermarket"))
            .find(|window| {
                contract_boundary_on(contract, &window.start_boundary, legacy_krx) <= second
                    && second < contract_boundary_on(contract, &window.end_boundary, legacy_krx)
            })
            .map(|window| window.phase.as_str())
            .unwrap_or("closed")
    }

    fn desk_from_contract(second: i32, contract: &DomesticSessionContract) -> &ContractDeskWindow {
        contract
            .projections
            .desk_windows
            .iter()
            .find(|window| {
                contract_boundary(contract, &window.start_boundary) <= second
                    && second < contract_boundary(contract, &window.end_boundary)
            })
            .unwrap_or_else(|| panic!("desk projection이 {second}초를 덮지 않는다"))
    }

    fn sess(seconds: i32) -> MarketSession {
        MarketSession::from_seconds(seconds, true)
    }

    fn assert_second_matches_contract(second: i32, contract: &DomesticSessionContract) {
        let got = MarketSession::from_seconds_on(second, true, "2026-09-14");
        let desk = desk_from_contract(second, contract);
        assert_eq!(
            krx_phase_code(got.krx),
            phase_from_contract(
                second,
                contract,
                &contract.projections.venue_phase_windows.krx
            ),
            "KRX second={second}"
        );
        assert_eq!(
            nxt_phase_code(got.nxt),
            phase_from_contract(
                second,
                contract,
                &contract.projections.venue_phase_windows.nxt
            ),
            "NXT second={second}"
        );
        assert_eq!(
            got.krx == KrxPhase::Regular || got.nxt == NxtPhase::Main,
            desk.regular_open,
            "regular_open second={second}"
        );
        assert_eq!(got.tradeable, desk.tradeable, "tradeable second={second}");
        assert_eq!(
            got.order_entry_only, desk.order_entry_only,
            "order_entry_only second={second}"
        );
        assert_eq!(
            got.execution_open, desk.execution_open,
            "execution_open second={second}"
        );
    }

    #[test]
    fn domestic_second_projections_match_contract() {
        let contract = load_domestic_session_contract();
        assert_eq!(contract.timezone, "Asia/Seoul");
        let pre = &contract.projections.krx_pre_offhours_window;
        let pre_start = contract_boundary(&contract, &pre.start_boundary);
        let pre_end = contract_boundary(&contract, &pre.end_boundary);
        for second in 0..24 * 60 * 60 {
            assert_second_matches_contract(second, &contract);
            assert_eq!(
                crate::order_routing_contract::krx_pre_offhours_active_for_ordinary(second),
                pre_start <= second && second < pre_end,
                "KRX pre-offhours second={second}"
            );
        }
    }

    #[test]
    fn domestic_required_boundaries_plus_minus_one_second() {
        let contract = load_domestic_session_contract();
        for name in &contract.required_boundary_probes {
            let boundary = contract_boundary(&contract, name);
            for offset in [-1, 0, 1] {
                assert_second_matches_contract(boundary + offset, &contract);
            }
        }
    }

    #[test]
    fn n18_effective_selector_preserves_legacy_and_switches_at_effective_date() {
        assert_eq!(
            MarketSession::from_seconds_on(hms(17, 59, 59), true, "2026-09-13").krx,
            KrxPhase::PostOffhoursSingle
        );
        assert_eq!(
            MarketSession::from_seconds_on(hms(18, 0, 0), true, "2026-09-13").krx,
            KrxPhase::Closed
        );
        assert_eq!(
            MarketSession::from_seconds_on(hms(16, 0, 0), true, "2026-09-14").krx,
            KrxPhase::Aftermarket
        );
        assert_eq!(
            MarketSession::from_seconds_on(hms(19, 59, 59), true, "2026-09-14").krx,
            KrxPhase::Aftermarket
        );
        assert_eq!(
            MarketSession::from_seconds_on(hms(20, 0, 0), true, "2026-09-14").krx,
            KrxPhase::Closed
        );
    }

    #[test]
    fn n18_six_times_two_dates_cover_krx_nxt_and_unified_contract_axes() {
        let contract = load_domestic_session_contract();
        let effective_from = &contract.effective_selector.rules[0].effective_from;
        let seconds = [
            hms(15, 59, 59),
            hms(16, 0, 0),
            hms(17, 59, 59),
            hms(18, 0, 0),
            hms(19, 59, 59),
            hms(20, 0, 0),
        ];
        for date in ["2026-09-11", "2026-09-14"] {
            let legacy = date < effective_from.as_str();
            for second in seconds {
                let got = MarketSession::from_seconds_on(second, true, date);
                assert_eq!(
                    krx_phase_code(got.krx),
                    phase_from_contract_on(
                        second,
                        &contract,
                        &contract.projections.venue_phase_windows.krx,
                        legacy,
                    ),
                    "KRX {date}@{second}",
                );
                assert_eq!(
                    nxt_phase_code(got.nxt),
                    phase_from_contract_on(
                        second,
                        &contract,
                        &contract.projections.venue_phase_windows.nxt,
                        false,
                    ),
                    "NXT {date}@{second}",
                );
                let desk = desk_from_contract(second, &contract);
                assert_eq!(got.tradeable, desk.tradeable, "UN {date}@{second}");
            }
        }
    }

    #[test]
    fn regular_hours_limit_and_market() {
        let s = sess(hms(10, 0, 0));
        assert_eq!(s.krx, KrxPhase::Regular);
        let p = resolve_kis_order(s, hms(10, 0, 0), false, None);
        assert_eq!(p.ord_dvsn, "00");
        assert_eq!(p.excg_id, "KRX");
        assert!(p.blocked.is_none());
        let m = resolve_kis_order(s, hms(10, 0, 0), true, None);
        assert_eq!(m.ord_dvsn, "01");
    }

    #[test]
    fn regular_hours_nxt_requested() {
        let s = sess(hms(11, 0, 0));
        let p = resolve_kis_order(s, hms(11, 0, 0), false, Some(Venue::Nxt));
        assert_eq!(p.excg_id, "NXT");
        let p2 = resolve_kis_order(s, hms(11, 0, 0), false, Some(Venue::Sor));
        assert_eq!(p2.excg_id, "SOR");
    }

    #[test]
    fn opening_auction_limit_to_krx() {
        let s = sess(hms(8, 45, 0)); // 동시호가 + (NXT pre 08:00-08:50 열림이지만 시간외종가창 아님)
        assert_eq!(s.krx, KrxPhase::OpeningAuction);
        let p = resolve_kis_order(s, hms(8, 45, 0), false, None);
        // 08:45는 장전시간외(08:30-08:40)가 아니므로 동시호가 — NXT pre 열림이지만 동시호가는 KRX 지정가.
        assert!(p.blocked.is_none());
        assert_eq!(p.ord_dvsn, "00");
    }

    #[test]
    fn pre_offhours_auto_routes_to_krx_auction_and_honors_explicit_intents_d515() {
        let s = sess(hms(8, 35, 0)); // 장전시간외 08:30-08:40 + 시작동시호가 + NXT pre
        // D515 P1-Auto-KRX + P1-K1: 미지정 limit는 KRX 동시호가(00, 가격 보존).
        let auto = resolve_kis_order(s, hms(8, 35, 0), false, None);
        assert_eq!(auto.excg_id, "KRX");
        assert_eq!(auto.ord_dvsn, "00");
        assert!(!auto.zero_price);
        assert!(auto.blocked.is_none());
        // D515 P1-K1: 명시 pre_offhours_close만 장전시간외종가(05, 0원).
        let pre_close =
            resolve_kis_order_intent(s, hms(8, 35, 0), "pre_offhours_close", Some(Venue::Krx));
        assert_eq!(pre_close.excg_id, "KRX");
        assert_eq!(pre_close.ord_dvsn, "05");
        assert!(pre_close.zero_price);
        assert!(pre_close.blocked.is_none());
        // D515: 08:30~08:50 명시 NXT + GTP 모두 허용.
        let nxt = resolve_kis_order(s, hms(8, 35, 0), false, Some(Venue::Nxt));
        assert_eq!(nxt.excg_id, "NXT");
        assert_eq!(nxt.ord_dvsn, "00");
        assert!(nxt.blocked.is_none());
        let nxt_gtp = resolve_kis_order_intent(s, hms(8, 45, 0), "limit_gtp", Some(Venue::Nxt));
        assert_eq!(nxt_gtp.excg_id, "NXT");
        assert_eq!(nxt_gtp.ord_dvsn, "27");
        assert!(nxt_gtp.blocked.is_none());
    }

    #[test]
    fn nxt_after_hours_routes_to_nxt() {
        let s = sess(hms(19, 0, 0)); // KRX 닫힘, NXT after 15:30-20:00
        assert_eq!(s.krx, KrxPhase::Closed);
        assert_eq!(s.nxt, NxtPhase::After);
        let p = resolve_kis_order(s, hms(19, 0, 0), false, None);
        assert_eq!(p.excg_id, "NXT");
        assert_eq!(p.session_label, "애프터장");
    }

    #[test]
    fn fully_closed_blocks() {
        let s = sess(hms(7, 0, 0)); // 전 거래소 마감
        let p = resolve_kis_order(s, hms(7, 0, 0), false, None);
        assert!(p.blocked.is_some());
        // 휴장일도 차단.
        let h = MarketSession::from_seconds(hms(10, 0, 0), false);
        assert!(resolve_kis_order(h, hms(10, 0, 0), false, None)
            .blocked
            .is_some());
    }

    #[test]
    fn n18_aftermarket_maps_official_kis_codes_and_rejects_market() {
        let s = MarketSession {
            krx: KrxPhase::Aftermarket,
            nxt: NxtPhase::After,
            is_trading_day: true,
            tradeable: true,
            order_entry_only: false,
            execution_open: true,
        };
        for (intent, code) in [
            ("limit", "41"),
            ("limit_ioc", "42"),
            ("limit_fok", "43"),
            ("best_limit", "44"),
            ("best_limit_ioc", "45"),
            ("best_limit_fok", "46"),
            ("priority_limit", "47"),
        ] {
            let p = resolve_kis_order_intent(s, hms(17, 0, 0), intent, Some(Venue::Krx));
            assert_eq!(p.ord_dvsn, code);
            assert_eq!(p.excg_id, "KRX");
        }
        assert!(resolve_kis_order(s, hms(17, 0, 0), true, Some(Venue::Krx))
            .blocked
            .is_some());
    }

    #[test]
    fn n18_nxt_gtp_codes_require_explicit_premarket_nxt_route() {
        let pre = MarketSession::from_seconds_on(hms(8, 10, 0), true, "2026-09-14");
        for (intent, code) in [
            ("limit_gtp", "27"),
            ("best_limit_gtp", "28"),
            ("priority_limit_gtp", "29"),
        ] {
            let plan = resolve_kis_order_intent(pre, hms(8, 10, 0), intent, Some(Venue::Nxt));
            assert_eq!(plan.ord_dvsn, code);
            assert_eq!(plan.excg_id, "NXT");
        }
        let main = MarketSession::from_seconds_on(hms(10, 0, 0), true, "2026-09-14");
        assert!(
            resolve_kis_order_intent(main, hms(10, 0, 0), "limit_gtp", Some(Venue::Nxt))
                .blocked
                .is_some()
        );
    }

    #[test]
    fn n18_special_intents_do_not_degrade_to_legacy_codes_outside_their_session() {
        let main = MarketSession::from_seconds_on(hms(10, 0, 0), true, "2026-09-14");
        for intent in [
            "limit_ioc",
            "limit_fok",
            "best_limit",
            "best_limit_ioc",
            "best_limit_fok",
            "priority_limit",
        ] {
            let plan = resolve_kis_order_intent(main, hms(10, 0, 0), intent, None);
            assert!(
                plan.blocked.is_some(),
                "{intent} degraded to {}",
                plan.ord_dvsn
            );
        }

        let post_close = MarketSession::from_seconds_on(hms(15, 50, 0), true, "2026-09-14");
        let plan =
            resolve_kis_order_intent(post_close, hms(15, 50, 0), "limit_gtp", Some(Venue::Krx));
        assert!(plan.blocked.is_some());
    }

    #[test]
    fn routing_delegates_to_shared_contract_d515_to_d518() {
        // D517 P3-FailClosed: 09:00:15 명시 NXT·SOR 차단(무음 폴백 금지).
        let lead = MarketSession::from_seconds_on(hms(9, 0, 15), true, "2026-09-14");
        assert!(resolve_kis_order(lead, hms(9, 0, 15), false, Some(Venue::Nxt))
            .blocked
            .is_some());
        assert!(resolve_kis_order(lead, hms(9, 0, 15), false, Some(Venue::Sor))
            .blocked
            .is_some());
        // D517 P3-FailClosed: 08:10 명시 KRX 차단, 15:25 명시 NXT 차단.
        let pre = MarketSession::from_seconds_on(hms(8, 10, 0), true, "2026-09-14");
        assert!(resolve_kis_order(pre, hms(8, 10, 0), false, Some(Venue::Krx))
            .blocked
            .is_some());
        let closing = MarketSession::from_seconds_on(hms(15, 25, 0), true, "2026-09-14");
        assert!(resolve_kis_order(closing, hms(15, 25, 0), false, Some(Venue::Nxt))
            .blocked
            .is_some());
        // D517 P3-PostClose-A: 15:45 명시 KRX limit -> 06(0원), market -> 차단.
        let post_close = MarketSession::from_seconds_on(hms(15, 45, 0), true, "2026-09-14");
        let pc_limit = resolve_kis_order(post_close, hms(15, 45, 0), false, Some(Venue::Krx));
        assert_eq!(pc_limit.excg_id, "KRX");
        assert_eq!(pc_limit.ord_dvsn, "06");
        assert!(pc_limit.zero_price);
        assert!(pc_limit.blocked.is_none());
        assert!(resolve_kis_order(post_close, hms(15, 45, 0), true, Some(Venue::Krx))
            .blocked
            .is_some());
        // D516 + N3: 17:00 명시 NXT limit/market 모두 허용, NXT 닫힌 날은 차단.
        let after = MarketSession::from_seconds_on(hms(17, 0, 0), true, "2026-09-14");
        let nxt_mkt = resolve_kis_order(after, hms(17, 0, 0), true, Some(Venue::Nxt));
        assert_eq!(nxt_mkt.excg_id, "NXT");
        assert_eq!(nxt_mkt.ord_dvsn, "01");
        assert!(nxt_mkt.blocked.is_none());
        let mut nxt_closed_after = after;
        nxt_closed_after.nxt = NxtPhase::Closed;
        assert!(resolve_kis_order(nxt_closed_after, hms(17, 0, 0), false, Some(Venue::Nxt))
            .blocked
            .is_some());
        // D518: 시행 전 post_offhours_single KRX는 KIS 차단.
        let legacy = MarketSession::from_seconds_on(hms(17, 0, 0), true, "2026-09-11");
        assert_eq!(legacy.krx, KrxPhase::PostOffhoursSingle);
        assert!(resolve_kis_order(legacy, hms(17, 0, 0), false, Some(Venue::Krx))
            .blocked
            .is_some());
        // N2/N6: 축별 Unknown 독립 처리.
        let krx_only = resolve_kis_order_from_axes(
            "KnownOpen", "regular", "Unknown", "unknown", false, "limit", "",
        );
        assert!(krx_only.blocked.is_none());
        assert_eq!(krx_only.excg_id, "KRX");
        let n2_blocked = resolve_kis_order_from_axes(
            "Unknown", "unknown", "KnownOpen", "pre", false, "limit", "",
        );
        assert_eq!(n2_blocked.blocked.as_deref(), Some("calendar_unverified"));
        let n6_nxt = resolve_kis_order_from_axes(
            "Unknown", "unknown", "KnownOpen", "pre", false, "limit", "NXT",
        );
        assert!(n6_nxt.blocked.is_none());
        assert_eq!(n6_nxt.excg_id, "NXT");
    }

    #[test]
    fn civil_date_matches_known() {
        // 2026-06-30(화) 10:00 KST = 2026-06-30 01:00 UTC = unix 1782781200.
        let ts = 1_782_781_200;
        assert_eq!(civil_from_days((ts + 9 * 3600) / 86_400), "2026-06-30");
        let s = MarketSession::from_unix(ts, &std::collections::HashSet::new());
        assert!(s.is_trading_day); // 화요일
        assert_eq!(s.krx, KrxPhase::Regular); // 10:00 → 정규장

        // 주말은 비거래일: 2026-06-27(토) 10:00 KST.
        let sat = 1_782_781_200 - 3 * 86_400;
        let ws = MarketSession::from_unix(sat, &std::collections::HashSet::new());
        assert!(!ws.is_trading_day);
        assert!(resolve_kis_order(ws, hms(10, 0, 0), false, None)
            .blocked
            .is_some());
    }
}
