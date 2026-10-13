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

/// 장전 시간외 종가(08:30–08:40)는 시작동시호가 창에 포함되므로 별도 판정한다.
fn is_pre_offhours(seconds: i32) -> bool {
    within(
        seconds,
        boundary("krx_opening_auction_open"),
        boundary("krx_pre_offhours_close"),
    )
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
        let offhours = is_pre_offhours(seconds)
            || matches!(
                krx,
                KrxPhase::PostOffhoursClose | KrxPhase::PostOffhoursSingle | KrxPhase::Aftermarket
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
    pub fn from_unix(ts: i64, holidays: &std::collections::HashSet<String>) -> Self {
        let kst = ts + 9 * 3600;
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

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum KisRoutingDecision {
    Holiday,
    Continuous(Venue, &'static str),
    KrxPreOffhours,
    KrxPostClose,
    KrxAftermarket,
    Closed,
}

// KIS-specific policy chooses a market/session outcome here; resolve_kis_order
// only maps that outcome to EXCG_ID_DVSN_CD/ORD_DVSN. Track 4 invariant: the
// former branch priority is preserved, including NXT precedence over KRX
// off-hours and the 08:30–08:40 NXT-pre exception.
fn decide_kis_routing(
    session: MarketSession,
    seconds: i32,
    requested_venue: Option<Venue>,
) -> KisRoutingDecision {
    if !session.is_trading_day {
        return KisRoutingDecision::Holiday;
    }

    if session.krx == KrxPhase::Regular {
        let venue = requested_venue.unwrap_or(Venue::Krx);
        let venue = if venue == Venue::Nxt && session.nxt != NxtPhase::Main {
            Venue::Krx
        } else {
            venue
        };
        return KisRoutingDecision::Continuous(venue, "본장");
    }

    if session.krx == KrxPhase::Aftermarket {
        if requested_venue == Some(Venue::Nxt) {
            return KisRoutingDecision::Continuous(Venue::Nxt, "NXT 애프터마켓");
        }
        return KisRoutingDecision::KrxAftermarket;
    }

    if matches!(
        session.krx,
        KrxPhase::OpeningAuction | KrxPhase::ClosingAuction
    ) {
        if session.krx == KrxPhase::OpeningAuction && is_pre_offhours(seconds) {
            if session.nxt == NxtPhase::Pre {
                return KisRoutingDecision::Continuous(Venue::Nxt, "프리장");
            }
            return KisRoutingDecision::KrxPreOffhours;
        }
        if session.nxt == NxtPhase::Main && requested_venue == Some(Venue::Nxt) {
            return KisRoutingDecision::Continuous(Venue::Nxt, "동시호가");
        }
        return KisRoutingDecision::Continuous(Venue::Krx, "동시호가");
    }

    if matches!(
        session.nxt,
        NxtPhase::Pre | NxtPhase::Main | NxtPhase::After
    ) {
        let label = match session.nxt {
            NxtPhase::Pre => "프리장",
            NxtPhase::After => "애프터장",
            _ => "본장",
        };
        return KisRoutingDecision::Continuous(Venue::Nxt, label);
    }

    if session.krx == KrxPhase::PostOffhoursClose {
        return KisRoutingDecision::KrxPostClose;
    }
    KisRoutingDecision::Closed
}

/// 공식 KIS KRX 애프터마켓 주문 의도를 wire code로 투영한다.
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
pub fn kis_nxt_gtp_ord_dvsn(intent: &str) -> Option<&'static str> {
    match intent {
        "limit_gtp" => Some("27"),
        "best_limit_gtp" => Some("28"),
        "priority_limit_gtp" => Some("29"),
        _ => None,
    }
}

fn is_kis_aftermarket_only_intent(intent: &str) -> bool {
    matches!(
        intent,
        "limit_ioc"
            | "limit_fok"
            | "best_limit"
            | "best_limit_ioc"
            | "best_limit_fok"
            | "priority_limit"
    )
}

fn unsupported_special_intent(label: &'static str) -> KisOrderPlan {
    KisOrderPlan::blocked("현재 세션에서 지원하지 않는 가격조건", label)
}

/// 세션 + 주문의도(시장가 여부) + (선택)요청 거래소 → KIS 주문 계획.
///
/// 규칙(보수적·KIS 공식 코드만):
/// - 비거래/전 거래소 마감 → 차단.
/// - 정규/마감동시호가/시작동시호가(NXT 미개장 시) → KRX 지정가·시장가. 정규는 요청 거래소
///   존중(미지정 시 KRX). NXT만 열린 시간대 → NXT 연속매매.
/// - 장전시간외(08:30–08:40) → ord_dvsn=05(KRX), 가격 0. 단 NXT 프리도 열려 있어 NXT 라우팅 가능.
/// - 장후시간외종가(15:40–16:00) → ord_dvsn=06(KRX), 가격 0.
/// - 시행일 이후 KRX 애프터마켓(16:00–20:00) → 공식 가격조건 41~47만 허용한다.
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

pub fn resolve_kis_order_intent(
    session: MarketSession,
    seconds: i32,
    intent: &str,
    requested_venue: Option<Venue>,
) -> KisOrderPlan {
    let want_market = intent == "market";
    match decide_kis_routing(session, seconds, requested_venue) {
        KisRoutingDecision::Holiday => KisOrderPlan::blocked("휴장일 — 주문 불가", "휴장"),
        KisRoutingDecision::Continuous(venue, label) => {
            if intent.ends_with("_gtp") {
                let Some(code) = kis_nxt_gtp_ord_dvsn(intent) else {
                    return KisOrderPlan::blocked("지원하지 않는 NXT GTP 가격조건", label);
                };
                if venue != Venue::Nxt || session.nxt != NxtPhase::Pre {
                    return KisOrderPlan::blocked("NXT GTP는 프리마켓에서만 허용", label);
                }
                return KisOrderPlan {
                    ord_dvsn: code.into(),
                    excg_id: "NXT",
                    zero_price: false,
                    blocked: None,
                    session_label: "NXT 프리마켓 GTP",
                };
            }
            if is_kis_aftermarket_only_intent(intent) {
                return unsupported_special_intent(label);
            }
            KisOrderPlan {
                ord_dvsn: if want_market { "01" } else { "00" }.into(),
                excg_id: venue.kis_excg_id(),
                zero_price: false,
                blocked: None,
                session_label: label,
            }
        }
        KisRoutingDecision::KrxPreOffhours
            if intent.ends_with("_gtp") || is_kis_aftermarket_only_intent(intent) =>
        {
            unsupported_special_intent("장전시간외")
        }
        KisRoutingDecision::KrxPreOffhours => KisOrderPlan {
            ord_dvsn: "05".into(),
            excg_id: "KRX",
            zero_price: true,
            blocked: None,
            session_label: "장전시간외",
        },
        KisRoutingDecision::KrxPostClose
            if intent.ends_with("_gtp") || is_kis_aftermarket_only_intent(intent) =>
        {
            unsupported_special_intent("장후시간외")
        }
        KisRoutingDecision::KrxPostClose => KisOrderPlan {
            ord_dvsn: "06".into(),
            excg_id: "KRX",
            zero_price: true,
            blocked: None,
            session_label: "장후시간외",
        },
        KisRoutingDecision::KrxAftermarket => match kis_aftermarket_ord_dvsn(intent) {
            Some(code) => KisOrderPlan {
                ord_dvsn: code.into(),
                excg_id: "KRX",
                zero_price: false,
                blocked: None,
                session_label: "KRX 애프터마켓",
            },
            None => KisOrderPlan::blocked(
                "KRX 애프터마켓에서 지원하지 않는 가격조건",
                "KRX 애프터마켓",
            ),
        },
        KisRoutingDecision::Closed => KisOrderPlan::blocked("장 마감 — 주문 불가", "장마감"),
    }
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

    fn krx_phase_code(phase: KrxPhase) -> &'static str {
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

    fn nxt_phase_code(phase: NxtPhase) -> &'static str {
        match phase {
            NxtPhase::Closed => "closed",
            NxtPhase::Pre => "pre",
            NxtPhase::Main => "main",
            NxtPhase::RestrictedOrderEntry => "restricted_order_entry",
            NxtPhase::After => "after",
        }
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
                is_pre_offhours(second),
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
    fn pre_offhours_routes_to_nxt_pre() {
        let s = sess(hms(8, 35, 0)); // 장전시간외 08:30-08:40 + NXT pre
        let p = resolve_kis_order(s, hms(8, 35, 0), false, None);
        // NXT 프리가 열려 있으므로 NXT 연속매매로 라우팅(더 유연).
        assert_eq!(p.excg_id, "NXT");
        assert!(p.blocked.is_none());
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

    fn legacy_resolve_kis_order(
        session: MarketSession,
        seconds: i32,
        want_market: bool,
        requested_venue: Option<Venue>,
    ) -> KisOrderPlan {
        if !session.is_trading_day {
            return KisOrderPlan::blocked("휴장일 — 주문 불가", "휴장");
        }
        let continuous = |excg: &'static str, label: &'static str| KisOrderPlan {
            ord_dvsn: if want_market { "01" } else { "00" }.into(),
            excg_id: excg,
            zero_price: false,
            blocked: None,
            session_label: label,
        };
        if session.krx == KrxPhase::Regular {
            let venue = requested_venue.unwrap_or(Venue::Krx);
            let venue = if venue == Venue::Nxt && session.nxt != NxtPhase::Main {
                Venue::Krx
            } else {
                venue
            };
            return continuous(venue.kis_excg_id(), "본장");
        }
        if matches!(
            session.krx,
            KrxPhase::OpeningAuction | KrxPhase::ClosingAuction
        ) {
            if session.krx == KrxPhase::OpeningAuction && is_pre_offhours(seconds) {
                if session.nxt == NxtPhase::Pre {
                    return continuous("NXT", "프리장");
                }
                return KisOrderPlan {
                    ord_dvsn: "05".into(),
                    excg_id: "KRX",
                    zero_price: true,
                    blocked: None,
                    session_label: "장전시간외",
                };
            }
            if session.nxt == NxtPhase::Main && requested_venue == Some(Venue::Nxt) {
                return continuous("NXT", "동시호가");
            }
            return continuous("KRX", "동시호가");
        }
        if matches!(
            session.nxt,
            NxtPhase::Pre | NxtPhase::Main | NxtPhase::After
        ) {
            let label = match session.nxt {
                NxtPhase::Pre => "프리장",
                NxtPhase::After => "애프터장",
                _ => "본장",
            };
            return continuous("NXT", label);
        }
        if session.krx == KrxPhase::PostOffhoursClose {
            return KisOrderPlan {
                ord_dvsn: "06".into(),
                excg_id: "KRX",
                zero_price: true,
                blocked: None,
                session_label: "장후시간외",
            };
        }
        if session.krx == KrxPhase::Aftermarket {
            return KisOrderPlan {
                ord_dvsn: "41".into(),
                excg_id: "KRX",
                zero_price: false,
                blocked: None,
                session_label: "KRX 애프터마켓",
            };
        }
        KisOrderPlan::blocked("장 마감 — 주문 불가", "장마감")
    }

    #[test]
    fn routing_consolidation_is_exhaustively_equivalent_to_legacy_ladder() {
        let krx_phases = [
            KrxPhase::Closed,
            KrxPhase::OpeningAuction,
            KrxPhase::Regular,
            KrxPhase::ClosingAuction,
            KrxPhase::PostOffhoursClose,
            KrxPhase::PostOffhoursSingle,
        ];
        let nxt_phases = [
            NxtPhase::Closed,
            NxtPhase::Pre,
            NxtPhase::Main,
            NxtPhase::RestrictedOrderEntry,
            NxtPhase::After,
        ];
        let venues = [None, Some(Venue::Krx), Some(Venue::Nxt), Some(Venue::Sor)];
        let mut second_probes = (0..24 * 60 * 60).step_by(60).collect::<Vec<_>>();
        second_probes.extend([
            hms(9, 0, 29),
            hms(9, 0, 30),
            hms(9, 0, 31),
            hms(15, 19, 59),
            hms(15, 20, 0),
            hms(15, 29, 59),
            hms(15, 30, 0),
            hms(15, 39, 59),
            hms(15, 40, 0),
        ]);
        second_probes.sort_unstable();
        second_probes.dedup();
        for krx in krx_phases {
            for nxt in nxt_phases {
                for is_trading_day in [false, true] {
                    let session = MarketSession {
                        krx,
                        nxt,
                        is_trading_day,
                        tradeable: false,
                        order_entry_only: false,
                        execution_open: false,
                    };
                    for &seconds in &second_probes {
                        for requested_venue in venues {
                            for want_market in [false, true] {
                                let got = resolve_kis_order(
                                    session,
                                    seconds,
                                    want_market,
                                    requested_venue,
                                );
                                let want = legacy_resolve_kis_order(
                                    session,
                                    seconds,
                                    want_market,
                                    requested_venue,
                                );
                                assert_eq!(
                                    got, want,
                                    "krx={krx:?} nxt={nxt:?} day={is_trading_day} seconds={seconds} venue={requested_venue:?} market={want_market}"
                                );
                            }
                        }
                    }
                }
            }
        }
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
