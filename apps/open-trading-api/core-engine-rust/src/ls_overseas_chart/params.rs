//! Route parameter normalization: exchange/probe memory, period and page caps,
//! minute/daily windows and the query envelope. Pure inputs of the chart route;
//! no provider call and no response assembly live here.
use super::*;

pub(crate) use crate::ls_overseas_chart_core::{normalize_exchcd, normalize_period};
#[allow(unused_imports)]
pub(super) use crate::ls_overseas_chart_core::{
    DAILY_LEGACY_DEFAULT_DAYS, DAILY_MAX_BACK_DAYS, daily_default_back, daily_windows,
    default_limit, minute_read_cap_reason, normalize_chart_session,
    official_daily_live_leg_allowed, probed_exchcd, remember_probed_exchcd, store_floor_ts,
    with_exchange_basis,
};
#[cfg(test)]
pub(super) use crate::ls_overseas_chart_core::daily_read_cap_reason;

/// `exchcd` → 표시용 거래소 약칭. 응답이 어떤 축으로 조회됐는지 화면이 그대로
/// 고지할 수 있게 한다. 81 은 뉴욕·아멕스 공용이라 `NYS` 로 표기한다.
pub(crate) fn exchange_label(exchcd: &str) -> &'static str {
    if exchcd == "81" {
        "NYS"
    } else {
        "NAS"
    }
}

/// 요청에 `exchange` 가 실려 왔는가. 공백만 있는 값은 "안 왔다"로 본다.
fn exchange_specified(raw: Option<&str>) -> bool {
    raw.map(str::trim).is_some_and(|s| !s.is_empty())
}

/// 반대 축 — 81 ↔ 82. 미장 LS 차트 TR 의 `exchcd` 는 두 값뿐이다(DOC:7545-7595).
pub(super) fn other_exchcd(exchcd: &str) -> &'static str {
    if exchcd == "81" {
        "82"
    } else {
        "81"
    }
}



/// 거래소 축 결정 — 요청값 > 프로브 기억 > 기본값(나스닥).
pub(super) fn resolve_exchcd(
    _data_root: &str,
    requested: Option<&str>,
    symbol: &str,
) -> (&'static str, &'static str) {
    if exchange_specified(requested) {
        return (normalize_exchcd(requested), exchange_basis::QUERY);
    }
    match probed_exchcd(symbol) {
        Some(exchcd) => (exchcd, exchange_basis::PROBED),
        None => (normalize_exchcd(None), exchange_basis::DEFAULT),
    }
}



/// LS 가 한 거래일에 공급하는 N분봉 **행수** 추정.
///
/// 공급 구간은 ET 20:00~18:00(주간거래 시작~애프터 공급 종료) = 22시간 = 1,320분이다
/// (`g3203OutBlock` 실측 `s_time=200000`, `e_time=180000`). 실측 유도치와도 맞는다 —
/// AAPL 3분봉 421봉/거래일 × 3분 = 1,263분.
pub(super) fn minute_rows_per_trading_day(ncnt: u32) -> u32 {
    (1320 / ncnt.max(1)).max(1)
}

/// 조회할 **현지 거래일 수**의 상한 — 주기별로 다르다.
///
/// # 왜 주기와 무관한 상한 5가 회귀였나 (실측 2026-08-07 AAPL/NAS)
/// 상한 5일은 1분봉 기준으로 잡힌 값이다. 같은 값을 굵은 주기에 그대로 쓰면
/// 240분봉이 **6봉**(실측), 120분봉이 11봉, 60분봉이 22봉으로 붕괴한다 —
/// MA20/MA60/볼린저(20)/RSI14/ATR14 가 전부 null 이 되는데 범례는 그대로 나온다.
/// 종전 KIS 경로는 `NREC=120` 이라 같은 240분봉이 100봉이었다(실측).
///
/// 굵은 주기는 **한 페이지(500행)에 수백 봉이 들어오므로 넓혀도 콜이 안 는다.**
/// 여기서는 "약 450행이 되는 거래일 수"를 상한으로 잡는다(500행 페이지 경계를
/// 넘지 않게 한 여유). 1~15분봉은 그 값이 5 이하라 종전 상한 5를 그대로 유지한다.
pub(crate) fn max_minute_days(ncnt: u32) -> u32 {
    (450 / minute_rows_per_trading_day(ncnt)).max(5)
}

/// 요청 주기에서 **화면이 쓸 만한 봉 수**가 나오는 기본 거래일 수.
///
/// 상한과 같은 산식(약 450행)이되 1일 밑으로 내려가지 않는다. 1/3/5분봉은 1일,
/// 10분 3일, 15분 5일, 30분 10일, 60분 20일, 120분 40일, 240분 90일이다.
/// 어느 주기든 결과는 **약 400~450행 = 1페이지**이고, 1분봉만 1,320행 = 3페이지다.
pub(crate) fn default_minute_days(ncnt: u32) -> u32 {
    (450 / minute_rows_per_trading_day(ncnt)).max(1)
}

/// 조회할 **현지 거래일 수**. 미지정이면 [`default_minute_days`], 상한은
/// [`max_minute_days`] 다.
pub(crate) fn normalize_minute_days(raw: Option<u32>, ncnt: u32) -> u32 {
    raw.unwrap_or_else(|| default_minute_days(ncnt))
        .clamp(1, max_minute_days(ncnt))
}

/// 분봉 페이지 상한 — **주기와 거래일 수에서 실제 행수를 추정해** 잡는다.
///
/// 종전 `(days*2+1).clamp(2,5)` 는 주기를 무시했다. 그래서 (a) 1거래일이면 240분봉
/// 6봉을 받으려고도 상한 3을 잡고, (b) 스토어 히트 경로가 리터럴 `minute_max_pages(2)`
/// = 5 를 써서 **스토어가 채워질수록 LS 콜이 3 → 5 로 늘었다**(계정 전역 1.1초
/// 직렬 게이트라 그만큼 국장이 밀린다). 행수 기준으로 잡으면 1분봉만 3페이지고
/// 나머지는 전부 1페이지다.
pub(crate) fn minute_max_pages(ncnt: u32, days: u32) -> u32 {
    let rows = minute_rows_per_trading_day(ncnt) as u64 * days.max(1) as u64;
    let pages = rows.div_ceil(crate::ls_rest::OVERSEAS_CHART_PAGE_ROWS as u64);
    (pages as u32).clamp(1, 5)
}

/// A bounded provider query, not a calendar admission list. The existing scan
/// day count supplies a weekday lookback; received rows supply response dates.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct MinuteRangePlan { pub(super) from: chrono::NaiveDate, pub(super) to: chrono::NaiveDate }

#[cfg(test)]
pub(super) fn minute_range_plan(edate: &str, days: u32, include_today: bool, now_ts: i64) -> Result<MinuteRangePlan, String> {
    let requested_end = chrono::NaiveDate::parse_from_str(edate, "%Y%m%d").map_err(|e| e.to_string())?;
    let clock = us_session::at(now_ts);
    let trading_date = chrono::NaiveDate::parse_from_str(&clock.trading_date, "%Y-%m-%d").map_err(|e| e.to_string())?;
    let mut to = requested_end;
    if requested_end == trading_date {
        if include_today && clock.open { to = trading_date; }
        if !include_today {
            to = trading_date.pred_opt().ok_or("date overflow")?;
            while matches!(to.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun) {
                to = to.pred_opt().ok_or("date overflow")?;
            }
        }
    }
    let mut from=to;
    for _ in 0..days.max(1) {
        from=from.pred_opt().ok_or("date overflow")?;
        while matches!(from.weekday(),chrono::Weekday::Sat|chrono::Weekday::Sun) {from=from.pred_opt().ok_or("date overflow")?;}
    }
    Ok(MinuteRangePlan { from, to })
}

pub(super) fn minute_range_plan_with_calendar(
    calendar_root: Option<&std::path::Path>,
    edate: &str,
    days: u32,
    include_today: bool,
    now_ts: i64,
) -> Result<MinuteRangePlan, String> {
    let requested_end =
        chrono::NaiveDate::parse_from_str(edate, "%Y%m%d").map_err(|e| e.to_string())?;
    let clock = us_session::at(now_ts);
    let trading_date = chrono::NaiveDate::parse_from_str(&clock.trading_date, "%Y-%m-%d")
        .map_err(|e| e.to_string())?;
    let mut to = requested_end;
    if requested_end == trading_date {
        if include_today && clock.open {
            to = trading_date;
        }
        if !include_today {
            to = trading_date.pred_opt().ok_or("date overflow")?;
            while matches!(to.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun) {
                to = to.pred_opt().ok_or("date overflow")?;
            }
        }
    }
    let calendar = calendar_root
        .and_then(|root| root.to_str())
        .and_then(|root| crate::wts_calendar::load(root).ok());
    let mut from = to;
    if let Some(snapshot) = calendar {
        let target_open_days = days.max(1);
        let mut open_days = 0u32;
        while open_days < target_open_days {
            from = from.pred_opt().ok_or("date overflow")?;
            if matches!(from.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun) {
                continue;
            }
            let yyyymmdd = from.format("%Y%m%d").to_string();
            let confirmed_closed = snapshot
                .entry("us", "regular", &yyyymmdd)
                .ok()
                .is_some_and(|entry| {
                    entry.state == crate::wts_calendar::types::CalendarState::ConfirmedClosed
                });
            if !confirmed_closed {
                open_days += 1;
            }
        }
    } else {
        let extra = if (requested_end == trading_date && !clock.open)
            || matches!(to.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun)
        {
            2
        } else {
            0
        };
        for _ in 0..days.max(1).saturating_add(extra) {
            from = from.pred_opt().ok_or("date overflow")?;
            while matches!(from.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun) {
                from = from.pred_opt().ok_or("date overflow")?;
            }
        }
    }
    Ok(MinuteRangePlan { from, to })
}

pub(super) fn minute_plan_contains(plan: &MinuteRangePlan, candle: &OverseasCandle) -> bool {
    chrono::NaiveDate::parse_from_str(&minute_candle_trading_date(candle), "%Y%m%d")
        .is_ok_and(|date| (plan.from..=plan.to).contains(&date))
}

fn minute_candle_trading_date(candle: &OverseasCandle) -> String {
    if candle.trading_date.is_empty() { candle.local_date.clone() } else { candle.trading_date.replace('-', "") }
}



/// 일봉 계열 **읽기** 페이지 상한 — [`build_chart`] 의 **스토어 미스 경로 전용**이다.
///
/// 스토어 히트 경로는 이 값을 쓰지 않고, 써서도 안 된다(요구 1). 디스크 읽기에는
/// LS 페이지가 개입하지 않으므로 페이지 캡이 스토어 깊이를 자를 근거가 없다.
///
/// 미스 경로에 캡을 남겨 두는 이유는 그쪽이 **사용자가 화면 앞에서 기다리는
/// 경로**이고 1페이지 = 1.1초(계정 전역 직렬 게이트)이기 때문이다. 대신 두 가지를
/// 함께 지킨다:
///   1. 캡에 걸리면 응답이 `truncated` + `truncated_reason` 으로 말한다 — 화면이
///      "이게 전부"라고 오해하지 않게(조용한 폴백 금지).
///   2. 그 종목·주기가 한 번 백필되면 그 다음부터는 스토어 히트라 이 캡 자체가
///      경로에서 사라진다. 항구적 천장이 아니라 "아직 백필 안 된 첫 조회" 한정
///      비용 상한이다.
///
/// Default windows are fixed independently from the page cap. Inclusive
/// endpoints plus the forming bucket can need a second W/M page (and third D).
/// Explicit large windows retain the existing three-page foreground ceiling.
pub(crate) fn daily_max_pages(period: &str, days: Option<u32>) -> u32 {
    let days = days.map(i64::from).unwrap_or_else(|| daily_default_back(period)).clamp(1, DAILY_MAX_BACK_DAYS);
    let rows = match period {
        "W" => days / 7 + 2, // both intersecting end buckets, including forming
        "M" => days / 28 + 2, // shortest month bounds the inclusive count
        "Y" => days / 365 + 2,
        _ => return ((((days as f64 * 0.69).ceil() as u32) / 500) + 1).clamp(1, 3),
    };
    ((rows + 499) / 500).clamp(1, 3) as u32
}



#[derive(Debug, Deserialize)]
pub(crate) struct OverseasChartQuery {
    /// N15 desk-only additive response.  Legacy callers omit this and retain
    /// the existing route/cache semantics.
    pub(super) view: Option<String>,
    /// NAS|NYS|AMS|81|82 (기본 나스닥 82)
    pub(super) exchange: Option<String>,
    /// 1m|3m|…|240m | D|W|M|Y (기본 1m)
    pub(super) period: Option<String>,
    /// all|pre|regular|after|daytime (기본 all). 주간 분봉 표시는 시간순과
    /// 코어 조회를 분리한다. LS 해외 차트 TR에는 세션 파라미터가 없다.
    pub(super) session: Option<String>,
    /// 분봉: 최근 몇 거래일(주기별 기본/상한 — `default_minute_days`/`max_minute_days`).
    ///
    /// 일봉 계열: 며칠 전까지. **미지정은 "폭 제한 없음"이다** — 스토어가 있으면
    /// 가진 것 전부, 없으면 이미 지불하는 페이지가 담는 만큼(`daily_default_back`).
    /// 종전에는 미지정이 1,200일 창이었고 그 창이 스토어 읽기에까지 걸려
    /// 월봉 188행을 41봉으로 잘랐다.
    pub(super) days: Option<u32>,
    /// Provider upper trading date YYYYMMDD. Defaults to the shared session
    /// trading date (next date after ET 20:00); explicit historical bounds remain exact.
    pub(super) to: Option<String>,
    /// 반환 봉 수 상한(최신 우선). 기본 3000.
    pub(super) limit: Option<usize>,
    /// 진행 중(오늘) 거래일 봉을 포함할지. **이 경로는 기본 ON** 이다.
    ///
    /// 국장 `/api/candles/:code` 는 기본 OFF(옵트인)인데, 그건 그 엔드포인트 하나가
    /// 차트와 백테스트를 겸해서 fail-safe 를 택한 것이다. 이 경로는 지금 **차트
    /// 전용**이고, 기본을 OFF 로 두면 스토어 도입 순간 화면에서 오늘 봉이 사라진다
    /// (요구: 중간에 화면이 깨지면 안 된다). 백테스터·워치봇이 미장 스토어를 읽기
    /// 시작하는 시점에 국장과 같은 옵트인 규약으로 맞춘다.
    pub(super) include_today: Option<String>,
    /// N15-R3-2 opt-in D forming envelope (`n15_f3_v1`). Absent keeps the
    /// legacy body byte-for-byte; W/M/Y and minute periods never carry F.
    pub(super) forming: Option<String>,
    /// Actual listing NAS/NYS/AMS for the forming authority (81 is shared by
    /// NYS and AMS, so the LS axis alone cannot name the listing).
    pub(super) listing_exchange: Option<String>,
    /// Initial is interactive; reconnect/session transition re-enter UC budget.
    pub(super) validation: Option<String>,
}

/// N15-R3-2: which D requests receive the display-only forming block.
pub(super) fn forming_route_request(
    q: &OverseasChartQuery,
    symbol: &str,
    exchcd: &str,
    period: &str,
    ncnt: Option<u32>,
    desk_view: bool,
    include_today: bool,
) -> Option<crate::us_forming_response::FormingRequest> {
    let token = q
        .forming
        .as_deref()
        .map(str::trim)
        .filter(|v| !v.is_empty())?;
    if desk_view || ncnt.is_some() || period != "D" {
        return None;
    }
    let explicit_to =
        q.to.as_deref()
            .map(str::trim)
            .filter(|value| value.len() == 8 && value.bytes().all(|byte| byte.is_ascii_digit()))
            .and_then(|value| chrono::NaiveDate::parse_from_str(value, "%Y%m%d").ok());
    let listing_exchange = q
        .listing_exchange
        .as_deref()
        .map(|value| value.trim().to_ascii_uppercase())
        .filter(|value| matches!(value.as_str(), "NAS" | "NYS" | "AMS"))
        .filter(|value| normalize_exchcd(Some(value)) == exchcd);
    Some(crate::us_forming_response::FormingRequest {
        symbol: symbol.to_string(),
        listing_exchange,
        exchcd: exchcd.to_string(),
        include_today,
        explicit_to,
        unsupported: token != crate::us_forming_response::REQUEST_TOKEN
            && token != crate::us_forming_response::RENEW_TOKEN,
        renew: token == crate::us_forming_response::RENEW_TOKEN,
    })
}



/// `include_today` 파싱 — 이 경로는 **기본 true**(위 필드 주석의 근거).
pub(super) fn parse_include_today(raw: Option<&str>) -> bool {
    !matches!(
        raw.map(str::trim)
            .unwrap_or("")
            .to_ascii_lowercase()
            .as_str(),
        "0" | "false" | "no" | "off"
    )
}


