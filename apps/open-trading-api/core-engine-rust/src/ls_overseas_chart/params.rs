//! Route parameter normalization: exchange/probe memory, period and page caps,
//! minute/daily windows and the query envelope. Pure inputs of the chart route;
//! no provider call and no response assembly live here.
use super::*;

/// 요청 거래소 → LS `exchcd`. 근거: DOC:7545-7595(g3101 `81:뉴욕/아멕스, 82:나스닥`)
/// 와 실사용 매핑(ls-market-feed/universe.go:246-256, handlers/symbols.go:810-817).
/// 아멕스는 별도 코드가 없고 81 로 묶인다.
pub(crate) fn normalize_exchcd(raw: Option<&str>) -> &'static str {
    match raw
        .map(str::trim)
        .map(str::to_ascii_uppercase)
        .as_deref()
        .unwrap_or("")
    {
        "81" | "NYS" | "NYSE" | "AMS" | "AMEX" | "ARCA" | "US-NYSE" | "US-AMEX" => "81",
        // 빈 값/미상은 나스닥으로 — 피드(`overseasExchange`)와 같은 기본값이라
        // 두 경로가 같은 종목을 다른 거래소로 조회하는 일이 없다.
        _ => "82",
    }
}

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

/// 반대 축 프로브로 알아낸 심볼 → `exchcd`.
///
/// # 왜 기억해야 하는가
/// 프로브 결과를 안 남기면 같은 URL 이 번갈아 다른 답을 낸다. 첫 요청은 추측 축(82)
/// 이 비어 반대 축(81)에서 200봉을 찾아 내주는데, 그 200봉은 **81 캐시 키**에 들어가고
/// 82 키에는 빈 결과가 그대로 남는다. 다음 요청은 다시 82 로 시작해 그 빈 캐시에
/// 히트하므로 0봉이 나간다. 축을 기억하면 두 번째 요청부터는 처음부터 81 키를 쓴다.
///
/// TTL 을 두는 이유는 상장 이전·티커 변경 같은 사실이 바뀔 수 있어서다. 만료되면
/// 프로브를 한 번 더 할 뿐이다(LS 콜 1회, 그것도 추측 축이 빈 경우에만).
static PROBED_EXCHCD: std::sync::LazyLock<
    std::sync::Mutex<std::collections::HashMap<String, (std::time::Instant, &'static str)>>,
> = std::sync::LazyLock::new(|| std::sync::Mutex::new(std::collections::HashMap::new()));

const PROBED_EXCHCD_TTL: std::time::Duration = std::time::Duration::from_secs(6 * 3600);

fn probed_exchcd(symbol: &str) -> Option<&'static str> {
    let memo = PROBED_EXCHCD.lock().ok()?;
    memo.get(symbol)
        .filter(|(at, _)| at.elapsed() < PROBED_EXCHCD_TTL)
        .map(|(_, exchcd)| *exchcd)
}

pub(super) fn remember_probed_exchcd(symbol: &str, exchcd: &'static str) {
    if let Ok(mut memo) = PROBED_EXCHCD.lock() {
        memo.insert(symbol.to_string(), (std::time::Instant::now(), exchcd));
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

/// 응답 본문에 거래소 축의 근거를 싣는다. `render` 인자를 하나 더 늘리지 않고
/// 조립 후에 얹는 이유는, 캐시 히트·stale 폴백까지 **모든 반환 경로**가 같은 값을
/// 달게 하려면 여기 한 곳이 가장 짧기 때문이다.
pub(super) fn with_exchange_basis(mut body: Value, basis: &str) -> Value {
    if let Some(obj) = body.as_object_mut() {
        obj.insert("exchange_source".into(), json!(basis));
    }
    if basis == exchange_basis::DEFAULT || basis == exchange_basis::RETRY_EMPTY {
        crate::intraday_adapter::unavailable(&mut body, "invalid_producer_context");
    }
    body
}

/// 요청 주기 → (분봉 `ncnt`, 일봉 `period`). 분봉이면 `Some(ncnt)`.
/// `1m`/`15m`/`15`/`60min` 및 `D`/`W`/`M`/`Y` 를 받는다.
///
/// # `1M` 은 월봉, `1m` 은 1분봉 — 케이스가 구분자다
/// 데스크 토큰은 분봉이 소문자 `m`(`1m`..`240m`), 일봉 계열이 대문자
/// (`D`/`W`/`M`/`Y`)라 **대소문자 자체가 어휘의 일부**다. 종전 구현은 먼저
/// `to_ascii_uppercase()` 를 한 뒤 매칭해서 `1M` 이 목록에 없었고, 그대로 숫자
/// 폴스루(`trim_end_matches('M')` → `"1"`)로 떨어져 **월봉 요청이 1분봉**으로
/// 처리됐다(실측: `period=1M&limit=50` → `period:"1m"`, `tr:"g3203"`, 1분 간격 봉).
/// `1D`/`1W`/`1Y` 는 목록에 있는데 `1M` 만 빠진 비대칭이라 월봉만 조용히 어긋났다.
///
/// 그래서 `1M` 을 목록에 넣되 **원문이 실제로 대문자 `M` 으로 끝날 때만** 월봉으로
/// 본다. 소문자 `1m` 은 이 가드에 걸려 아래 숫자 경로로 내려가 1분봉이 된다.
/// `15M` 처럼 1이 아닌 수 + 대문자 M 은 종전대로 분봉이다 — 전부 대문자로 보내는
/// 기존 호출자를 깨지 않으려는 것이고, 월봉 어휘에는 배수 개념이 없다.
pub(crate) fn normalize_period(raw: Option<&str>) -> (Option<u32>, &'static str) {
    let raw = raw.unwrap_or("").trim();
    let v = raw.to_ascii_uppercase();
    match v.as_str() {
        "D" | "1D" | "DAY" | "DAILY" => return (None, "D"),
        "W" | "1W" | "WEEK" | "WEEKLY" => return (None, "W"),
        "M" | "1MO" | "MONTH" | "MONTHLY" => return (None, "M"),
        "Y" | "1Y" | "YEAR" | "YEARLY" => return (None, "Y"),
        "1M" if raw.ends_with('M') => return (None, "M"),
        _ => {}
    }
    let digits: String = v
        .trim_end_matches("MIN")
        .trim_end_matches('M')
        .trim()
        .to_string();
    match digits.parse::<u32>() {
        // 상한 240분 — 그보다 크면 일봉 계열로 봐야 한다(LS 도 의미가 없다).
        Ok(n) if (1..=240).contains(&n) => (Some(n), "1m"),
        _ => (Some(1), "1m"), // 기본 1분봉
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
pub(super) fn normalize_minute_days(raw: Option<u32>, ncnt: u32) -> u32 {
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

pub(super) fn minute_plan_contains(plan: &MinuteRangePlan, candle: &OverseasCandle) -> bool {
    chrono::NaiveDate::parse_from_str(&minute_candle_trading_date(candle), "%Y%m%d")
        .is_ok_and(|date| (plan.from..=plan.to).contains(&date))
}

fn minute_candle_trading_date(candle: &OverseasCandle) -> String {
    if candle.trading_date.is_empty() { candle.local_date.clone() } else { candle.trading_date.replace('-', "") }
}

/// 일봉 계열 요청 폭의 상한(캘린더 일). 요청 `days` 를 여기서 자르고, 아래
/// [`daily_default_back`] 도 이 값을 넘지 않는다. Y 500행 = 500년이 상한 밖이라
/// 실질 제약이 되는 것은 Y 하나뿐이다.
pub(super) const DAILY_MAX_BACK_DAYS: i64 = 20_000;

/// `days` 미지정 요청의 **종전** 폭(캘린더 일).
///
/// 이 값은 이제 딱 한 곳, [`build_chart`] 의 **스토어 사용 문턱**에만 쓰인다 —
/// "종전 화면이 보던 폭을 스토어가 덮는가"를 묻는 자리다. 문턱을 종전 값에
/// 묶어 두어야 얕은 스토어로 갈아타면서 화면이 짧아지는 회귀가 안 생긴다.
///
/// **읽기 창으로는 더 이상 쓰지 않는다. 그게 이번 회귀의 원인이었다.**
/// 1,200 / 30.44 = 39.4 개월이라, 월봉 스토어를 188행(2011-01-31~) 갖고도
/// 화면에는 41봉(2023-04~)만 나갔다(실측 2026-08-09 AAPL M — 스토어 파일
/// `candle-store/us/M/AAPL.csv` 188행, 첫 봉 ts 1296432000 = 2011-01-31).
/// 관측된 증상은 "LS 페이지 캡이 스토어를 자른다"였지만 실제 범인은 이 창이다:
/// [`daily_max_pages`] 는 스토어 미스 경로(`build_chart` 의 `if !covered` 분기)
/// 에서만 불리고, M 은 어차피 1페이지(500개월 = 41년)라 캡에 닿을 수도 없었다.
pub(super) const DAILY_LEGACY_DEFAULT_DAYS: u32 = 1_200;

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

/// 일봉 계열 **1페이지(500행)가 담을 수 있는 최대 폭**(캘린더 일).
///
/// 거래일은 캘린더의 약 0.69배다. D 는 500/0.69 ≈ 724일, W 는 500주 = 3,500일,
/// M 은 500개월 ≈ 15,200일, Y 는 요청 상한(20,000일)을 넘지 않는다.
///
/// 두 곳에서 쓴다.
/// - 라이브 레그(스토어 히트): 스토어 최신일부터 오늘까지를 **1콜로** 이을 수
///   있는지의 판정. 이보다 오래 적재가 멈췄으면 스토어를 쓰지 않는다.
/// - [`daily_default_back`]: `days` 미지정 요청이 LS 에 내려갈 하한.
pub(super) fn daily_live_max_back(period: &str) -> i64 {
    match period {
        "W" => 3_500,
        "M" => 15_200,
        "Y" => 20_000,
        _ => 724,
    }
}

/// `days` 미지정 요청이 **스토어 미스**일 때 LS 에 요청할 하한 폭(캘린더 일).
///
/// **우리가 고른 숫자가 아니다** — 이미 지불하기로 한 페이지
/// ([`daily_max_pages`]`(period, None)`)가 담을 수 있는 폭을 그대로 되돌린 값이고,
/// 요청 상한([`DAILY_MAX_BACK_DAYS`])에서 멈춘다. D 2장 = 1,448일, W 1장 = 3,500일,
/// M 1장 ≈ 15,200일(41년), Y 1장 = 상한.
///
/// Keep these historical windows stable when correcting pagination capacity.
/// Increasing the page cap must not widen the window and create another +1 edge.
pub(super) fn daily_default_back(period: &str) -> i64 {
    let pages = if period == "D" { 2 } else { 1 };
    (daily_live_max_back(period) * pages).min(DAILY_MAX_BACK_DAYS)
}

/// 일봉 계열 요청 하나가 쓰는 **세 개의 서로 다른 하한**.
///
/// 종전에는 셋이 전부 같은 값(`days.unwrap_or(1200)`)이었고, 그래서 "LS 콜을
/// 아끼려고 고른 창"이 그대로 **디스크 읽기 창**이 됐다. 그것이 이번 회귀다 —
/// 월봉 스토어 188행(2011-01-31~)을 갖고도 화면에 41봉(2023-04~)만 나갔다.
/// 셋을 갈라 두면 각각이 자기 이유를 갖는다.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct DailyWindows {
    /// 요청이 명시한 폭(clamp 후). 미지정이면 `None`.
    pub(super) explicit_days: Option<u32>,
    /// 요청이 명시한 하한 날짜. 미지정이면 `None`.
    pub(super) explicit_sdate: Option<String>,
    /// **스토어 사용 문턱.** "종전 화면이 보던 폭을 스토어가 덮는가."
    ///
    /// 미지정일 때 이 값을 [`daily_default_back`] 처럼 넓히면 안 된다 — 2011년까지
    /// 판 월봉 스토어가 "41년 전을 안 덮는다"는 이유로 매번 LS 로 떨어져 스토어가
    /// 무용지물이 된다. 반대로 좁히면 얕은 스토어로 갈아타며 화면이 짧아진다.
    /// 그래서 종전 값([`DAILY_LEGACY_DEFAULT_DAYS`])에 묶는다.
    pub(super) guard_sdate: String,
    /// **스토어 미스 시 LS 하한.** 이미 지불하기로 한 페이지가 담는 만큼
    /// ([`daily_default_back`]) — 콜 수는 종전과 같고 깊이만 는다.
    pub(super) fetch_sdate: String,
    /// **스토어 읽기 하한.** 요청이 명시했을 때만 존재한다(`None` = 전량).
    ///
    /// 스토어 읽기는 LS 콜이 0 이라 창으로 아낄 비용이 없고, 자르면 그만큼 화면이
    /// 얕아질 뿐이다. 15년치를 적재해 놓고 3년만 그리면 백필한 의미가 없다.
    pub(super) store_floor: Option<i64>,
}

pub(super) fn daily_windows(period: &str, edate: &str, days_arg: Option<u32>) -> DailyWindows {
    let explicit_days = days_arg.map(|d| d.clamp(1, DAILY_MAX_BACK_DAYS as u32));
    let explicit_sdate = explicit_days.map(|d| us_session::shift_yyyymmdd(edate, -(d as i64)));
    let guard_sdate = explicit_sdate
        .clone()
        .unwrap_or_else(|| us_session::shift_yyyymmdd(edate, -(DAILY_LEGACY_DEFAULT_DAYS as i64)));
    let fetch_sdate = explicit_sdate
        .clone()
        .unwrap_or_else(|| us_session::shift_yyyymmdd(edate, -daily_default_back(period)));
    let store_floor = explicit_sdate.as_deref().map(|s| store_floor_ts(s, false));
    DailyWindows {
        explicit_days,
        explicit_sdate,
        guard_sdate,
        fetch_sdate,
        store_floor,
    }
}

/// 스토어 미스 경로가 읽기 페이지 상한에 걸렸을 때의 사유 문장.
///
/// "그게 전부"가 아니라 "여기서 우리가 끊었다"라고 말해야 화면이 조용히
/// 완결된 척하지 않는다. 해소 방법(백필)까지 함께 적는다 — 한 번 백필되면 이
/// 종목·주기는 스토어 히트가 되어 캡 자체가 경로에서 사라진다.
#[cfg(test)]
pub(super) fn daily_read_cap_reason(max_pages: u32) -> String {
    format!(
        "읽기 페이지 상한 {max_pages}p(최대 {}행)에 걸렸다 — LS 에 더 남아 있을 수 있다. \
         이 종목·주기가 백필되면 스토어에서 전량 나가고 이 상한은 경로에서 사라진다.",
        max_pages as u64 * crate::ls_rest::OVERSEAS_CHART_PAGE_ROWS as u64
    )
}

/// 분봉이 요청 폭을 못 채웠을 때의 사유 문장.
pub(super) fn minute_read_cap_reason(max_pages: u32, days: u32) -> String {
    format!(
        "요청 폭 {days}거래일을 읽기 페이지 상한 {max_pages}p 안에서 못 채웠다 — \
         LS 에 더 남아 있을 수 있다."
    )
}

/// 응답 봉 수 상한(`limit`)의 **기본값** — 주기 계열마다 다르다.
///
/// 분봉은 종전 3,000 그대로다(이론 최대가 1분봉 5거래일 = 6,600행이고 데스크는
/// `days=1` 로 1,320행만 쓴다).
///
/// 일봉 계열만 20,000 으로 올린다. 스토어의 존재 이유가 깊이인데 기본값 3,000 이
/// 그것을 12년에서 자르기 때문이다 — 실측 `candle-store/us/D/AAPL.csv` 3,922행
/// (2011-01-03~). 20,000 은 하한 1985-01-01 까지의 미장 거래일 수(약 10,300)보다
/// 크므로 **어떤 정상 히스토리도 이 기본값에 걸리지 않는다**. 요청이 `limit` 을
/// 명시하면 그 값이 이긴다(상한 200,000 은 그대로).
pub(super) fn default_limit(ncnt: Option<u32>) -> usize {
    if ncnt.is_some() {
        3_000
    } else {
        20_000
    }
}

/// g3204 `D` 현재 봉은 정규장이 열린 뒤부터 AFTER 종료까지만
/// 조회한다. daytime/premarket에 provider가 미래 거래일 라벨을 먼저
/// 돌려주더라도 공식 정규장 D로 승격하면 안 된다. W/M/Y는 기존
/// 기간 버킷 규약을 유지한다.
pub(super) fn official_daily_live_leg_allowed(period: &str, now_ts: i64) -> bool {
    if period != "D" {
        return true;
    }
    matches!(
        us_session::at(now_ts).code,
        us_session::REGULAR | us_session::AFTER
    )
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

/// K2-5: a minute chart's `pre`/`regular`/`after` token is the retired
/// 「정규장만」 mode. The chart shows one chronological line, so the route
/// normalizes those tokens to `None` (response `session` becomes `"all"`).
/// `daytime` keeps its own filter and daily periods keep their current bytes.
pub(super) fn normalize_chart_session(
    ncnt: Option<u32>,
    token: Option<&'static str>,
) -> Option<&'static str> {
    match token {
        Some(code)
            if ncnt.is_some()
                && matches!(
                    code,
                    us_session::PREMARKET | us_session::REGULAR | us_session::AFTER
                ) =>
        {
            None
        }
        _ => token,
    }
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

/// 요청 구간 하한(현지 ET 날짜)을 스토어 ts 하한으로. 분봉은 그 날 00:00 ET 의
/// 절대 epoch, 일봉 계열은 그 날짜의 UTC 자정이다(두 계열의 ts 규약이 다르다).
pub(super) fn store_floor_ts(sdate: &str, minute: bool) -> i64 {
    if minute {
        us_session::local_yyyymmdd_hhmmss_to_epoch(sdate, "000000")
    } else {
        us_session::local_yyyymmdd_hhmmss_to_epoch(sdate, "")
    }
}
