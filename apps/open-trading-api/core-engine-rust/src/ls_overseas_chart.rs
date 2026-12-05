//! 미장(해외주식) 차트 REST 핸들러 — `GET /api/ls/overseas/candles/:symbol`.
//!
//! LS `g3203`(N분) / `g3204`(일·주·월·년)을 소스로 하는 자동 차트 경로다. 기존 KIS
//! generated 차트 라우트는 API explorer의 명시 호출 호환 표면으로만 남고 이 경로의
//! 실패를 메우지 않는다.
//!
//! ## 이 경로가 KIS 대비 주는 것
//! 1. **현지(ET) 시각 원문**을 그대로 실어 보낸다 — `local_date`/`local_time`.
//!    프론트가 `toKstTimestamp()` 같은 타임존 재계산을 할 필요가 없어진다
//!    (그 함수는 KIS `xhms`(현지=ET)를 `+09:00` 으로 붙여 13/14시간 어긋난다).
//! 2. **세션 라벨이 봉마다 붙는다** — 현지 시각 직접 판정이라 프리마켓/정규장/
//!    애프터/주간거래가 섞이지 않는다(CLAUDE.md 12). 판정기는 [`crate::us_session`]
//!    하나이고, 그 시간표는 `contracts/us-session-contract.json` 계약본에 묶여
//!    게이트웨이 `ussession`·`ls-market-feed`·프론트 `us-session.ts` 와 함께 검증된다.
//! 3. 페이지당 500행. KIS 해외 분봉은 `NREC` 최대 120행이라 같은 구간에 4배 콜이 든다.
//!
//! ## 봉 라벨 규약 — LS 원문은 끝, 우리가 내보내는 건 시작
//! LS `g3203` 은 봉을 **구간 끝 시각**으로 라벨한다(실측: 정규장 개장 물량이
//! `09:31` 봉, 종가 크로스가 `16:00` 봉). 반면 이 저장소의 나머지 봉 소스는 전부
//! **구간 시작** 라벨이다 — 국장/미장 공용 피드(`ls-market-feed/candles.go`
//! `minuteTsKST` = 분 floor), 게이트웨이 N분 집계(`market_minute_candles.go`
//! `b.Ts - b.Ts%step` = epoch floor), KIS 차트. 프론트
//! `desk/live/chart-bar.ts planLiveBar` 도 시작 라벨을 전제로 "진행 중인 봉"을 고른다.
//!
//! 그래서 [`relabel_minute_bars_to_interval_start`] 가 **한 곳에서** 규약을 맞춘다.
//! 그 한 곳은 이제 **라우트가 아니라 페치 경계**다
//! ([`crate::ls_rest::OverseasChartFetch::finish_minute`], `fetch_overseas_minute_chart`
//! 안). 라우트에 두면 `fetch_overseas_minute_chart` 를 직접 부르는 다른 호출자
//! (미장 캔들 스토어 라이터 [`crate::us_candle_store`])가 LS 원문 끝 라벨을 그대로
//! 저장해, 화면이 그리는 모든 것과 정확히 한 주기 어긋난 시계열이 아무 경고 없이
//! 쌓인다. 응답은 `bar_labeling:"interval_start"` 로 그 사실을 스스로 밝히고, 봉마다
//! `ts_end`/`local_time_end`(= LS 원문 라벨)를 함께 실어 대조 가능하게 남긴다.
//!
//! ## SPLIT-P3D: LS 조회 + 표시 전용 객체
//! 저장 coverage·원장 권위·store-miss·reconcile 없이 요청 폭/페이지/시간 예산
//! 안에서 LS를 조회한다. 거래소는 요청 정규화·기존 프로브 기억으로 결정한다.
//! 달력은 WTS 산출물만 읽고, UC/형성 세션 표시와 실패·절단 고지는 유지한다.
//! store_rows=0, store_coverage=null은 기존 소비자와의 응답 호환 필드다.
//!
//! ## 현재 봉 권위와 D 전용 quote seed
//! 응답은 `current_bar_state`/`current_bar_ts`/`expected_bucket`/`state_as_of`/
//! `retry_at`을 싣는다. 날짜 없는 g3101은 정규장 안에서만 완전 OHLCV를 검증해
//! 거래일과 함께 보존하고, g3204 현재 D가 없으면 같은 날짜의 그 시드를 ET 20:00
//! 전까지 `source=quote_seed` provisional overlay로 쓴다. AFTER 신규 호출과 W/M/Y
//! 시드는 날짜·기간 누적 근거가 없어 기각했다. `missing_retryable`은 캐시하지 않고,
//! `not_expected` 캐시는 다음 정규장 경계를 넘지 않는다. D 진행 봉도 16:00 ET의
//! provisional 전환과 20:00 ET의 final 전환을 캐시가 가로지르지 않게 `retry_at`을
//! 경계에 고정한다. stale 캐시도 같은 경계에서 끊는다 — 이전 finality를 오래
//! 보여 주는 것보다 새 권위를 다시 판정하는 쪽이 맞다.
//!
//! ## 호출 비용 (CLAUDE.md 7)
//! LS 는 **계정 단위 초당 1콜**이고 그 게이트([`crate::ls_rest::LsAuth::pace`])를
//! 백필·일봉 업데이터·라이브 평가와 공유한다. 그래서 이 경로는 세 겹으로 묶는다:
//!
//! - **결과 캐시**: (거래소·종목·TR·주기·구간) 키. 분봉 45초 / 일봉 10분.
//!   세션 필터와 `limit` 은 **캐시 뒤에서** 적용하므로 세션 탭 전환은 LS 콜 0이다.
//! - **단일 비행(single-flight)**: 같은 순간 같은 종목 요청이 겹쳐도 LS 콜은 1회.
//!   전역 게이트가 어차피 직렬이라 이 잠금이 처리량을 깎지 않는다.
//! - **페이지 상한 + 예산 타임아웃**: 요청 하나가 LS 예산을 무한정 먹지 않는다.
//!
//! 워치리스트 일괄 조회는 이 경로로 하면 안 된다(25종 × 2페이지 = 55초). 배치 적재는
//! 별건이며 이번 라운드 범위 밖이다(설계서 §4 "지금은 하지 마라").
//!
//! ## 실패는 조용히 빈 배열이 되지 않는다
//! LS 실패 시 (a) 유효기간 안의 stale 캐시가 있으면 `stale:true` + `error` 로 내주고,
//! (b) 없으면 `empty_reason` 에 사유를 담는다. 빈 배열만 돌려주면 프론트가
//! "이 세션엔 봉이 없다"로 읽고 말없이 다른 세션으로 폴백한다(CLAUDE.md 11).
//!
//! ## N15 receipt-backed 표시 조립
//! 데스크의 자체 1/3/5/10/15/30분봉은 W-A1 영수증 한 스냅샷에서 정확히 한 번
//! 증명된 1분 슬롯만 세션 시작 격자로 묶는다. 현재 버킷은 신선한 writer 권위가
//! 증명한 prefix만 forming이며 저장하거나 전략 입력으로 승격하지 않는다. 60분은
//! 별도 native receipt가 없으므로 generic 1분 집계로 대체하지 않는다.

use std::{collections::BTreeMap, sync::Arc};

use axum::{
    extract::{Path, Query, State},
    http::StatusCode,
    Json,
};
use chrono::{Datelike, Timelike};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};

use crate::ls_rest::{OverseasCandle, OverseasChartFetch};
use crate::state::EngineState;
use crate::us_session;

pub(crate) mod params;
mod render;
mod native;
mod seed;
mod receipt;
pub(crate) mod desk;

use self::params::*;
use self::render::*;
use self::native::*;
use self::seed::*;
use self::receipt::*;
use self::desk::*;
pub(crate) use self::params::{
    daily_max_pages, exchange_label, minute_max_pages, normalize_exchcd, normalize_period,
    OverseasChartQuery,
};

type ChartError = (StatusCode, Json<Value>);

// --- 예산/캐시 상수 --------------------------------------------------------

/// 분봉 캐시 TTL. 상세차트 폴 주기(프론트 60초)보다 짧게 잡아 "폴마다 최대 1회"가
/// 되게 한다(국장 `series_fetch::TODAY_MINUTE_TTL` 과 같은 근거).
const MINUTE_TTL: std::time::Duration = std::time::Duration::from_secs(45);
/// 일봉 캐시 TTL. 확정봉은 하루 1회만 바뀌고 당일 봉만 움직인다.
const DAILY_TTL: std::time::Duration = std::time::Duration::from_secs(600);
/// stale 허용 한도 — LS 가 막혔을 때 이 기간 안의 값은 `stale:true` 로 내준다.
const MINUTE_STALE: std::time::Duration = std::time::Duration::from_secs(15 * 60);
const DAILY_STALE: std::time::Duration = std::time::Duration::from_secs(12 * 3600);
/// 요청 하나가 LS 예산을 먹을 수 있는 상한. 게이트웨이 타임아웃보다 짧아야
/// 게이트웨이가 stale/사유를 붙여 응답할 여지가 남는다.
const MINUTE_BUDGET: std::time::Duration = std::time::Duration::from_secs(12);
// LIVE2: two g3204 pages exceeded 8s with zero coordinator queue wait;
// observed broker-wait p50 reached 4.107s. Keep the bounded walk inside
// the gateway's 35s transport limit along with the separate 12s forming leg.
// End-to-end: two daily pages at measured p95 8s + forming up to 12s,
// with 4s for gate/slot wait and rendering; gateway 35s, browser 40s.
const REQUEST_BUDGET: std::time::Duration = std::time::Duration::from_secs(32);
const DAILY_SEED_BUDGET: std::time::Duration = std::time::Duration::from_secs(8);
const DAILY_BUDGET: std::time::Duration = std::time::Duration::from_secs(18);
/// 캐시 엔트리 수 상한(초과 시 오래된 것부터 버린다). 종목 수가 아니라 조회 구간
/// 조합 수라 상한이 필요하다.
const CACHE_MAX_ENTRIES: usize = 512;
/// 캐시가 들고 있을 수 있는 **총 봉 수** 상한.
///
/// 엔트리 수만 세면 **깊이 증가가 곧 메모리 증가**가 된다. 일봉 계열 `days` 미지정이
/// 스토어 전량을 뜻하게 되면서 엔트리 하나가 828봉에서 3,922봉(실측 AAPL D)으로
/// 커졌고, 하한 1985 까지 적재되면 약 10,300봉이 된다. `OverseasCandle` 하나가
/// 문자열 셋을 들고 있어 대략 240바이트이므로 512엔트리 × 10,300봉 = 1.3GB 다 —
/// 엔트리 상한만으로는 못 막는다.
///
/// 2,000,000봉이면 약 480MB 이고, 실사용(데스크 미장 14종 × 4주기 ≈ 6만 봉)의
/// 30배 여유다. 넘쳐서 버려도 스토어 히트 경로는 디스크에서 다시 읽을 뿐이라
/// **LS 콜은 0** 이다(규칙 7 위반이 아니다).
const CACHE_MAX_BARS: usize = 2_000_000;
/// 캐시 키에 박는 **응답 본문 세대**. 규약이나 조립 방식이 바뀌면 이 토큰을 올려
/// 구·신 본문이 한 캐시에 섞이지 않게 한다. 분봉 stale 창이 15분, 일봉이 12시간이라
/// 안 올리면 그 창 동안 두 세대가 섞인다.
/// `v1` = LS 원문 끝 라벨 / `v2start` = 구간 시작 라벨 / `v3store` = 스토어+라이브 병합.
/// `v4depth` = 일봉 계열에서 `days` 미지정이 **스토어 전량**을 뜻하게 되었고
///             (종전에는 1,200일 창이 걸려 월봉이 41봉으로 잘렸다), 응답에
///             `store_coverage.rows/period/used/window_*`, `truncated_reason`,
///             `limit`/`limit_truncated` 가 붙었다. 안 올리면 일봉 stale 창이
///             12시간이라 그 동안 잘린 구 본문과 전량 신 본문이 한 캐시에서 섞인다.
///
/// 게이트웨이에도 같은 축의 토큰(`market_overseas_chart.go overseasChartPayloadVersion`)
/// 이 있고 캐시는 서로 독립이라 **둘 다** 올려야 한다.
/// `v8n15d` = 분봉 store miss가 제한된 g3203 leg보다 먼저 502를 내던 분기를 제거하고,
///             실제 요청 거래일만 스토어 필수 범위/응답 범위로 삼는다.
/// `v9n15dfix` = 제한된 provider leg의 거래일 경계·완료일 검증을 추가하고, 범위 밖
///                응답을 시장 무자료와 분리한다.
const BAR_LABEL_CACHE_TOKEN: &str = "v11ls";


struct CacheEntry {
    fresh_expires_at: std::time::SystemTime,
    stale_expires_at: std::time::SystemTime,
    data: Arc<ChartResult>,
}

static CHART_CACHE: std::sync::LazyLock<
    std::sync::Mutex<std::collections::HashMap<String, CacheEntry>>,
> = std::sync::LazyLock::new(|| std::sync::Mutex::new(std::collections::HashMap::new()));

/// 조립된 응답 본문 + **출처 기록**. 캐시에 함께 담아 캐시 히트에서도 같은
/// `source`/`store_rows`/`live_rows` 가 나가게 한다(히트마다 출처가 달라 보이면
/// 그 자체가 오해를 만든다).
struct ChartResult {
    fetch: OverseasChartFetch,
    prov: Provenance,
}

/// "이 응답을 무엇으로 그렸는가". 값을 지어내지 않고 그대로 노출한다.
#[derive(Clone, Default)]
struct Provenance {
    /// N16 unknown acquisition descriptor, frozen with the cached source rows.
    intraday: Option<Value>,
    api_observation: Option<(u32, OverseasChartFetch)>,
    native_bucket_observation: Option<(u32, OverseasChartFetch)>,
    /// `store+live` | `store+quote_seed` | `store` | `ls_g3203` | `ls_g3204`
    source: String,
    store_rows: usize,
    live_rows: usize,
    /// 스토어 파일이 실제로 갖고 있는 구간(현지 ET 날짜 YYYYMMDD). **스토어를
    /// 쓰지 않은 응답에서도 채운다** — "이 종목을 어디까지 팠나"는 스토어를
    /// 썼는지와 무관한 사실이고, 그걸 숨기면 얕은 적재가 LS 폴백 뒤에 가려진다.
    store_from: String,
    store_to: String,
    /// 이 응답이 스토어 파일에서 실제로 읽어 온 행수(창 적용 후, 병합 전).
    /// `store_rows`(병합 뒤 화면에 남은 스토어 봉)와 다를 수 있다.
    store_read_rows: usize,
    /// 이 타임프레임을 실제로 읽어 낸 **파일 주기**. 3m 처럼 저장되지 않는 주기는
    /// `1m` 에서 집계되므로, 커버리지가 어느 파일의 것인지 밝혀야 한다.
    store_period: String,
    /// 스토어 봉을 이 응답에 실제로 썼는가. 거짓이면 `store_from`/`store_to` 는
    /// "갖고는 있지만 안 썼다"는 뜻이다(문턱 미달 또는 적재 지연).
    store_used: bool,
    /// 스토어 읽기에 요청 창(`days`)을 걸었는가. 요청이 `days` 를 명시했을 때만
    /// 참이다 — 미지정 요청은 스토어가 가진 것을 전부 준다.
    store_window_applied: bool,
    /// 그 창의 하한(YYYYMMDD). 창을 안 걸었으면 비어 있다.
    store_window_from: String,
    /// 스토어는 있는데 current leg가 실패했거나, provider가 요청 밖 봉만 반환해
    /// 범위를 확보하지 못했을 때의 사유. 전자는 **빈 배열이 아니라 과거 봉 + 사유**,
    /// 후자는 `fetch_failed`로 나간다(CLAUDE.md 11: 조용한 폴백 금지).
    live_error: Option<String>,
    /// `truncated` 가 참인 이유. 빈 문자열이면 잘리지 않았다. 화면이 "이게 전부"와
    /// "여기서 끊었다"를 구분할 수 있어야 한다.
    truncated_reason: String,
    /// 오늘(진행 중 거래일) 봉을 붙였는가.
    include_today: bool,
    current_bar_state: String,
    current_bar_ts: Option<i64>,
    expected_bucket: String,
    state_as_of: String,
    retry_at: String,
    current_bar_source: String,
    quote_seed_ts: Option<i64>,
    /// N15-R3-5: authority outcome of the regular quote seed for this D —
    /// `applied` | `no_row` | `error` | `not_applicable` (empty for other
    /// periods). A seed failure is reported, never only logged.
    quote_seed_outcome: String,
    trading_date: String,
    expected_source_axis: String,
    live_leg_outcome: String,
    live_leg_rows: usize,
    skipped_reason: String,
    provider_error_class: String,
    provider_error_message: String,
    current_bar_finality: String,
    /// N17 proof field. Never inferred from current_bar_finality or wall clock.
    provider_finality: String,
    /// Acquisition time for the provider row/seed represented by the proof.
    provider_captured_at: String,
    /// `retry_at`이 단순 TTL이 아니라 16:00/20:00 ET 권위 전환 경계인가.
    /// 직렬화하지 않는 내부 표식이며, stale 캐시도 그 경계에서 끊는 데 쓴다.
    authority_boundary_retry: bool,
}

/// **캐시 키별** 단일 비행 잠금. 잠금을 잡은 뒤 캐시를 **다시** 확인하므로, 같은 키를
/// 기다리던 요청은 앞선 요청이 채운 값을 그대로 쓰고 LS 를 다시 때리지 않는다.
///
/// # 왜 키별인가 — 전역 잠금은 서로 무관한 요청을 줄 세운다
/// 종전에는 키 없는 프로세스 전역 `Mutex<()>` 하나를 `build_chart` 전 구간에 걸쳐
/// 잡았다. "앞선 요청이 채운 값을 그대로 쓴다"는 **같은 키일 때만** 참이고, 다른 키는
/// 아무 이득 없이 줄만 섰다. 데스크 콜드 첫 로드가 정확히 그 조합이다 — 프론트가
/// `SYM|D`(차트)와 `SYM|3m`(당일 인트라데이)을 한 `Promise.all` 로 던지는데, 실측
/// (가동 컨테이너, LS 1콜씩)에서 단독이면 각각 2.3/2.4초인 두 요청이 동시에 오면
/// D 2.9초 / 3m **6.3초**가 됐다. 두 번째 요청이 첫 번째의 전 구간을 통째로 기다린
/// 것이고, 사용자가 본 "차트 첫 로드가 매우 느리다"의 절반이 이 직렬화다.
///
/// 키별로 바꾸면 유일한 직렬점은 이미 FIFO 로 공정한 계정 전역 페이스 게이트
/// ([`crate::ls_rest::LS_PACE_INTERVAL`], 1.1초/콜)만 남는다 — 규칙 7(브로커 호출
/// 예산)은 그 게이트가 지키고, 이 잠금은 **중복 제거**만 담당한다.
///
/// 엔트리는 `Weak` 로 들고 있어 마지막 대기자가 사라지면 자동으로 죽고,
/// [`FETCH_GATE_PRUNE_AT`] 에서 한 번씩 쓸어 담는다(키는 종목 수가 아니라 조회 구간
/// 조합 수라 상한이 필요하다 — [`CACHE_MAX_ENTRIES`] 와 같은 이유).
static FETCH_GATES: std::sync::LazyLock<
    std::sync::Mutex<std::collections::HashMap<String, std::sync::Weak<tokio::sync::Mutex<()>>>>,
> = std::sync::LazyLock::new(|| std::sync::Mutex::new(std::collections::HashMap::new()));

/// 죽은 `Weak` 를 쓸어 담는 문턱(엔트리 수).
const FETCH_GATE_PRUNE_AT: usize = 256;

/// 이 캐시 키의 단일 비행 잠금을 가져온다(없으면 만든다).
fn fetch_gate(key: &str) -> Arc<tokio::sync::Mutex<()>> {
    let mut map = FETCH_GATES
        .lock()
        .unwrap_or_else(std::sync::PoisonError::into_inner);
    if let Some(alive) = map.get(key).and_then(std::sync::Weak::upgrade) {
        return alive;
    }
    if map.len() >= FETCH_GATE_PRUNE_AT {
        map.retain(|_, weak| weak.strong_count() > 0);
    }
    let gate = Arc::new(tokio::sync::Mutex::new(()));
    map.insert(key.to_string(), Arc::downgrade(&gate));
    gate
}

/// **동시에 LS 로 나갈 수 있는 서로 다른 차트 조회 수.**
///
/// # 왜 무제한이 아닌가 — 예산 타임아웃이 대기 시간을 먹는다
/// 키별 잠금만 두고 동시성을 열어 두면, 모든 요청이 곧바로 `build_chart` 에 들어가
/// **자기 예산 타임아웃**([`DAILY_BUDGET`] 18초 / [`MINUTE_BUDGET`] 12초)을 켠 채 계정
/// 전역 페이스 게이트([`crate::ls_rest::LS_PACE_INTERVAL`], 1.1초/콜) 뒤에 줄을 선다.
/// 즉 **대기 시간이 자기 예산에서 나간다** — 동시 요청이 늘면 뒤쪽은 "느리지만 성공"
/// 에서 **"빠르게 실패"** 로 바뀐다. 전역 잠금이 (엉뚱한 방식으로나마) 막아 주던 것이
/// 이것이라, 슬롯 대기는 개별 페이지 예산 밖에 둔다. 다만 single-flight·슬롯·
/// 시드·형성 단계 모두 핸들러 전체 REQUEST_BUDGET(32초) 안에서 취소된다.
///
/// # 값의 근거 — 최악 페이지 수로 역산한다
/// 동시 `N` 개가 각각 `P` 페이지를 도는 최악에서 한 요청의 완료는 대략 `N × P × 1.1초`
/// 다. 읽기 경로의 페이지 상한은 [`minute_max_pages`] 최대 5, [`daily_max_pages`]
/// 최대 3이므로(테스트 `page_caps_stay_inside_the_ls_budget` 이 고정한다):
///
/// | 축 | N × P × 1.1 | 예산 |
/// |---|---|---|
/// | 분봉 | 2 × 5 × 1.1 = 11.0초 | 12초 |
/// | 일봉 | 2 × 3 × 1.1 = 6.6초 | 18초 |
///
/// 이는 호출 간격만의 하한이며 공급 응답 지연은 별도다(LIVE2 실측).
/// **2 가 분봉 페이스 예산을 지키는 최대값**이다(3이면 분봉 16.5초 > 12초로
/// 타임아웃이 새 회귀가 된다). 이 산술은 `inflight_limit_stays_inside_the_request_budget`
/// 이 지킨다 — 페이지 상한이나 이 값이 바뀌면 테스트가 먼저 깨진다.
///
/// 종전 대비 처리량은 2배이고, 사용자가 보고한 케이스는 정확히 키 2개
/// (`SYM|D` + `SYM|3m`)라 **이 상한에 걸리지 않고 완전히 병렬**로 나간다.
/// 3개 이상이 몰리면 초과분은 여기서 기다린다. 전체 32초가 지나면
/// 요청을 취소하며, 대기를 이유로 게이트웨이·브라우저 상한을 넘기지 않는다.
const FETCH_MAX_INFLIGHT: usize = 2;

/// 하한은 **컴파일 타임**에 막는다 — 1로 되돌리면 데스크 첫 로드가 던지는 키 2개
/// (`SYM|D` + `SYM|3m`)가 다시 직렬이 되고, 이번 라운드가 고친 회귀가 그대로 돌아온다.
const _: () = assert!(FETCH_MAX_INFLIGHT >= 2);

static FETCH_SLOTS: std::sync::LazyLock<tokio::sync::Semaphore> =
    std::sync::LazyLock::new(|| tokio::sync::Semaphore::new(FETCH_MAX_INFLIGHT));

// --- 파라미터 정규화 -------------------------------------------------------


/// 이 응답이 **어느 근거로** 그 거래소 축을 골랐는가. 응답에 그대로 실린다.
///
/// # 왜 필요한가 (실측 근거)
/// `normalize_exchcd` 의 기본값이 나스닥(82)이라, `exchange` 없이 부른 NYSE 종목은
/// **사유 없는 0봉**이 됐다 — 실측 `candles/IBM?period=1d&limit=200` 0봉(exchcd=82),
/// 같은 요청 `&exchange=NYS` 200봉(exchcd=81). GE·KO 도 같다. 워치리스트 미장 14종
/// 중 3종이 NYS 다. 조용한 빈 배열을 남기지 않으려면 화면이 "무슨 축으로 봤는지"를
/// 알아야 한다.
mod exchange_basis {
    /// 요청이 `exchange` 를 명시했다. 데스크 경로는 항상 이쪽이다.
    pub const QUERY: &str = "query";
    /// 요청도 매니페스트도 답이 없어 종전 기본값(나스닥 82)으로 갔다.
    pub const DEFAULT: &str = "default_nasdaq";
    /// 기본값 축이 "자료 없음"으로 비어 반대 축을 1회 더 조회해 **찾았다**.
    pub const RETRY_HIT: &str = "cross_axis_retry";
    /// 두 축 모두 비었다. 이 종목은 LS 미장 차트에 없다는 뜻이다.
    pub const RETRY_EMPTY: &str = "cross_axis_retry_empty";
    /// 앞선 요청의 반대 축 프로브가 알아낸 축을 **기억해서** 곧장 그리로 갔다.
    pub const PROBED: &str = "cross_axis_probed";
}


// --- 핸들러 ----------------------------------------------------------------


/// Attach the per-request F block after every cache/stale decision. The F is
/// never part of `CHART_CACHE`; each response reads the clock once here.
async fn with_session_forming(
    mut body: Value,
    state: &EngineState,
    request: Option<&crate::us_forming_response::FormingRequest>,
    stale: bool,
) -> Value {
    let Some(request) = request else {
        return body;
    };
    let as_of = chrono::Utc::now().timestamp();
    crate::us_forming_response::attach(
        &mut body,
        &state.data_root,
        state.ls_auth.as_ref(),
        &FETCH_SLOTS,
        request,
        stale,
        as_of,
    )
    .await;
    body
}

/// UC-4: a periodic request that did not take the tail path is a full
/// re-completion (validation lane). A budget refusal there is a skip.
fn annotate_periodic_full(mut body: Value) -> Value {
    let Some(desk) = body.get("desk_chart").and_then(Value::as_object) else {
        return body;
    };
    if desk.contains_key("periodic_check") {
        return body;
    }
    let observation = body
        .get("chart_observation")
        .filter(|o| o.is_object())
        .cloned();
    let budget = ["live_error", "error", "truncated_reason"]
        .iter()
        .filter_map(|k| body.get(*k).and_then(Value::as_str))
        .any(|text| text.contains("chart_validation_budget_exhausted"));
    let check = crate::history_cache::revalidation::Check::full_recompletion(
        budget,
        observation.as_ref().and_then(|o| o["request_generation"].as_u64()),
        observation.as_ref().and_then(|o| o["api_authority_before"].as_i64()),
        0,
    );
    body["desk_chart"]["periodic_check"] = json!(check);
    body
}




/// GET /api/ls/overseas/candles/:symbol — LS 해외주식 차트(분/일주월년).
pub(crate) async fn ls_overseas_candles(
    state: State<Arc<EngineState>>,
    symbol: Path<String>,
    query: Query<OverseasChartQuery>,
) -> Result<Json<Value>, ChartError> {
    let validation = query
        .validation
        .as_deref()
        .is_some_and(|v| matches!(v, "reconnect" | "session_transition" | "periodic"));
    let periodic = query.validation.as_deref().map(str::trim) == Some("periodic");
    let identity = crate::us_ticker_identity::annotation(&symbol.0.trim().to_ascii_uppercase());
    let answer = crate::us_chart_lane::VALIDATION
        .scope(validation, tokio::time::timeout(REQUEST_BUDGET, ls_overseas_candles_inner(state, symbol, query)))
        .await
        .unwrap_or_else(|_| Err((StatusCode::GATEWAY_TIMEOUT, Json(json!({
            "error": "LS chart request budget exceeded", "provider_error_class": "timeout"
        })))));
    match answer {
        Ok(Json(body)) => {
            let mut body = if periodic {
                annotate_periodic_full(body)
            } else {
                body
            };
            body["ticker_identity"] = identity;
            Ok(Json(body))
        }
        Err((status, Json(mut body))) => {
            body["ticker_identity"] = identity;
            Err((status, Json(body)))
        }
    }
}

async fn ls_overseas_candles_inner(
    State(state): State<Arc<EngineState>>,
    Path(symbol): Path<String>,
    Query(q): Query<OverseasChartQuery>,
) -> Result<Json<Value>, ChartError> {
    if q.view.as_deref() == Some("desk_all_sessions_v1") {
        let (native_minutes, period) = normalize_period(q.period.as_deref());
        if q.session.as_deref() != Some("all") || !period.ends_with('m') {
            return Err((StatusCode::BAD_REQUEST, Json(json!({"error":"invalid desk view"}))));
        }
        let now = chrono::Utc::now();
        let input = crate::history_cache::control::HttpRequest {
            retained_snapshot: None,
            key: crate::history_cache::Key { market:"us".into(), axis:q.exchange.clone().unwrap_or_default(),
                symbol:symbol.trim().to_ascii_uppercase(), timeframe:native_minutes.map(|n|format!("{n}m")).unwrap_or_else(||period.into()), adjusted:false, session:"all".into() },
            from:now.date_naive(), to:now.date_naive(), as_of:now, min_bars:1, control:None, display_acquisition:None,
            desk:Some(DeskHistoryRequest { days:q.days, to:q.to, limit:q.limit.unwrap_or_else(|| default_limit(Some(1))),
                include_today:parse_include_today(q.include_today.as_deref()), validation:q.validation }),
        };
        let Json(out) = crate::history_cache::api(State(state), Json(input)).await?;
        return Ok(Json(out.desk_chart_response.unwrap_or_else(|| {
            let reason = out.reason.as_deref();
            json!({"candles":out.bars.iter().map(|b| json!({"ts":b.candle.ts,"open":b.candle.open,
                "high":b.candle.high,"low":b.candle.low,"close":b.candle.close,"volume":b.candle.volume})).collect::<Vec<_>>(),
                "error":"", "empty_kind":if reason == Some("history_backfill_in_progress") {"history_backfill"} else {"query_failed"},
                "empty_reason":match reason {
                    Some("history_consumer_expired") => "조회 시간이 지나 일부 자료만 받았습니다",
                    Some("history_call_budget_exhausted") => "일부 자료를 받았습니다. 다시 조회해 주세요",
                    Some("history_backfill_in_progress") => "과거 봉 채우는 중",
                    _ => "조회 실패",
                }})
        })));

    }
    let symbol = symbol.trim().to_ascii_uppercase();
    if symbol.is_empty() || symbol.len() > 16 {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "symbol required (1~16자)" })),
        ));
    }
    let desk_view = match q.view.as_deref().map(str::trim).filter(|v| !v.is_empty()) {
        None => false,
        Some("desk_all_sessions_v1") => true,
        Some(_) => {
            return Err((
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": "unsupported chart view" })),
            ))
        }
    };
    // 요청 정규화와 기존 프로브 기억만 사용한다.
    let (exchcd, mut exchange_basis) =
        resolve_exchcd(&state.data_root, q.exchange.as_deref(), &symbol);
    let (ncnt, period) = normalize_period(q.period.as_deref());
    if desk_view && ncnt.is_none() {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "desk_all_sessions_v1 is minute-only", "message": "전체 세션 차트는 분봉에서만 조회할 수 있습니다." })),
        ));
    }
    let desk_exchange = q
        .exchange
        .as_deref()
        .map(str::trim)
        .map(str::to_ascii_uppercase);
    if desk_view
        && !desk_exchange
            .as_deref()
            .is_some_and(|value| matches!(value, "NAS" | "NYS" | "AMS"))
    {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "desk chart requires actual NAS/NYS/AMS exchange", "message": "나스닥·뉴욕·아멕스 중 거래소를 선택해 주세요." })),
        ));
    }
    if desk_view && q.session.as_deref().map(str::trim) != Some("all") {
        return Err((
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "desk chart requires session=all", "message": "전체 세션을 선택해 차트를 다시 조회해 주세요." })),
        ));
    }
    // 세션 토큰 해석은 계약본 판정기에 위임한다(데스크 탭 id `pre` 와 버스 코드
    // `premarket` 을 모두 받는다). 미상/`all` 은 None = 시간순 분봉.
    let session_filter = us_session::parse_session_token(q.session.as_deref());
    let daytime_minutes = ncnt.is_some() && session_filter == Some(us_session::DAYTIME);
    // 기본 상한은 주기 계열마다 다르다(`default_limit`) — 일봉 계열에서 종전 3,000
    // 은 15년치를 적재해 놓고 12년만 내보내는 값이었다.
    let limit = q
        .limit
        .unwrap_or_else(|| default_limit(ncnt))
        .clamp(1, 200_000);
    // Default upper bound is the shared ET trading date, including 20:00 rollover.
    let edate =
        q.to.as_deref()
            .map(str::trim)
            .filter(|s| s.len() == 8 && s.bytes().all(|b| b.is_ascii_digit()))
            .map(str::to_string)
            .unwrap_or_else(|| us_session::trading_date_yyyymmdd(chrono::Utc::now().timestamp()));

    let include_today = parse_include_today(q.include_today.as_deref());
    let forming_request =
        forming_route_request(&q, &symbol, exchcd, period, ncnt, desk_view, include_today);
    let base_include_today = include_today
        && !(forming_request.is_some()
            && matches!(
                us_session::at(chrono::Utc::now().timestamp()).code,
                us_session::DAYTIME | us_session::PREMARKET
            ));
    let desk_request = desk_view.then(|| DeskChartRequest {
        exchange: desk_exchange.expect("validated desk exchange"),
        period: ncnt.map(|n| format!("{n}m")).unwrap_or_default(),
        days: q
            .days
            .map(|days| normalize_minute_days(Some(days), ncnt.expect("minute desk view"))),
        to: q
            .to
            .as_deref()
            .map(str::trim)
            .filter(|value| value.len() == 8 && value.bytes().all(|byte| byte.is_ascii_digit()))
            .map(str::to_string),
        limit,
        include_today,
    });
    // `include_today` 도 캐시 키에 들어간다 — 안 넣으면 옵트아웃 요청이 오늘 봉이
    // 들어 있는 캐시를 그대로 받아 "확정만"이라는 계약이 거짓말이 된다.
    let today_token = if base_include_today { "t1" } else { "t0" };
    // 캐시 키는 **거래소 축의 함수**다. 반대 축 재조회(아래 4단계)가 자기 키에
    // 따로 캐시돼야 재조회가 TTL 안에서 한 번만 나간다(규칙 7: 계정 전역 1.1초 게이트).
    let key_for = |exchcd: &str| -> String {
        let chart_namespace = desk_request
            .as_ref()
            .map(|request| format!("desk_all_sessions_v1:{}", request.exchange))
            .unwrap_or_else(|| if daytime_minutes { "daytime" } else { "legacy" }.into());
        match ncnt {
            Some(n) => {
                let days = normalize_minute_days(q.days, n);
                format!(
                    "{exchcd}{symbol}|g3203|{n}|{days}|{edate}|{today_token}|{}|{BAR_LABEL_CACHE_TOKEN}",
                    chart_namespace
                )
            }
            None => {
                // **미지정은 `auto` 라는 자기 이름을 갖는다.** 종전처럼 `1200` 으로
                // 접어 넣으면 "폭을 지정하지 않았다"(= 스토어 전량)와 "1,200일을
                // 요청했다"(= 창 적용)가 같은 엔트리를 공유해, 한쪽의 잘린 본문이
                // 다른 쪽으로 새어 나간다.
                let days = q
                    .days
                    .map(|d| d.clamp(1, DAILY_MAX_BACK_DAYS as u32).to_string())
                    .unwrap_or_else(|| "auto".to_string());
                format!(
                    "{exchcd}{symbol}|g3204|{period}|{days}|{edate}|{today_token}|{}|{BAR_LABEL_CACHE_TOKEN}",
                    chart_namespace
                )
            }
        }
    };
    let (ttl, stale_ttl, budget) = match ncnt {
        Some(_) => (MINUTE_TTL, MINUTE_STALE, MINUTE_BUDGET),
        None => (DAILY_TTL, DAILY_STALE, DAILY_BUDGET),
    };
    let cache_key = key_for(exchcd);
    let periodic = q.validation.as_deref().map(str::trim) == Some("periodic");
    // UC-4: a periodic D/W/M/Y check re-completes only the D forming leg under
    // the UC budget; the official base keeps its cache (no extra g3204 walk).
    let bypass_cache = crate::us_chart_lane::validation() && !(periodic && ncnt.is_none());

    // 1) 신선한 캐시. 주간 분봉은 자체 캐시를 사용하고 표시 필터와 limit은 나중에 적용한다.
    //    스토어 읽기(디스크 파싱)도 이 캐시가 흡수한다.
    if let Some(hit) = load_cache(&cache_key, false).filter(|_| !bypass_cache) {
        return Ok(Json(with_exchange_basis(
            with_session_forming(
                with_desk_chart(
                    render(
                        &symbol,
                        exchcd,
                        period,
                        ncnt,
                        session_filter,
                        limit,
                        &hit,
                        false,
                        None,
                    ),
                    &state,
                    &symbol,
                    desk_request.as_ref(),
                    false,
                    &hit.prov,
                )
                .await,
                &state,
                forming_request.as_ref(),
                false,
            )
            .await,
            exchange_basis,
        )));
    }

    // 2) **이 캐시 키의** 단일 비행. 잠금을 잡은 뒤 캐시를 다시 확인한다 — 앞선
    //    요청이 채웠으면 끝. 다른 키는 여기서 기다리지 않는다([`FETCH_GATES`]).
    let gate = fetch_gate(&cache_key);
    let _flight = gate.lock().await;
    if let Some(hit) = load_cache(&cache_key, false).filter(|_| !bypass_cache) {
        return Ok(Json(with_exchange_basis(
            with_session_forming(
                with_desk_chart(
                    render(
                        &symbol,
                        exchcd,
                        period,
                        ncnt,
                        session_filter,
                        limit,
                        &hit,
                        false,
                        None,
                    ),
                    &state,
                    &symbol,
                    desk_request.as_ref(),
                    false,
                    &hit.prov,
                )
                .await,
                &state,
                forming_request.as_ref(),
                false,
            )
            .await,
            exchange_basis,
        )));
    }

    // 2-b) 동시 비행 수 제한. 페이지 예산은 슬롯 확보 뒤 시작하지만,
    //      슬롯·single-flight 대기도 핸들러 전체 REQUEST_BUDGET 안에 둔다.
    //      캐시 히트는 여기까지 오지 않으므로 슬롯을 쓰지 않는다.
    // The F leg may take its own permit later, so this base permit is released
    // before rendering (never nested: two waiters holding one each would
    // deadlock the two-slot limiter).
    let slot = FETCH_SLOTS.acquire().await.ok();
    // UC-3: 이 조회가 저장본을 읽기 전의 교정 세대. 조회 도중 재수집이 저장본을 바꾸면
    // 이 결과는 캐시에 게시하지 않는다(교정 전 값이 교정 뒤 fresh 로 되살아나지 않게).
    let read_epoch = symbol_cache_epoch(&symbol);

    // 3) 스토어(과거) + LS(오늘) 조립. 스토어가 비면 종전 경로 그대로다.
    let fetched = build_chart(
        &state,
        state.ls_auth.as_ref(),
        &symbol,
        exchcd,
        period,
        ncnt,
        &edate,
        q.days,
        base_include_today,
        budget,
        daytime_minutes.then_some(MinuteChartInput::Daytime),
    )
    .await;

    match fetched {
        Ok(data) => {
            let mut data = Arc::new(data);
            store_cache_at_epoch(
                &symbol,
                read_epoch,
                &cache_key,
                data.clone(),
                ttl,
                stale_ttl,
            );
            let mut exchcd = exchcd;
            // 4) **반대 축 1회 재조회.** 축을 우리가 추측했고(요청도 매니페스트도
            //    답이 없었다) LS 가 "자료 없음"으로 답했을 때만 돈다. 이 조건이
            //    아니면 LS 콜은 종전과 정확히 같다 — 계정 전역 1.1초 직렬 게이트를
            //    쓰는 백필·일봉 업데이터·수급과 같은 예산이라 조건을 좁게 잡았다.
            //    결과는 두 축 모두 자기 키에 캐시되므로 TTL 안에서 한 번만 나간다.
            if exchange_basis == exchange_basis::DEFAULT && is_genuine_empty(&data) {
                let alt = other_exchcd(exchcd);
                let alt_key = key_for(alt);
                let alt_data = match load_cache(&alt_key, false) {
                    Some(hit) => Some(hit),
                    None => build_chart(
                        &state,
                        state.ls_auth.as_ref(),
                        &symbol,
                        alt,
                        period,
                        ncnt,
                        &edate,
                        q.days,
                        base_include_today,
                        budget,
                        daytime_minutes.then_some(MinuteChartInput::Daytime),
                    )
                    .await
                    .map(|d| {
                        let d = Arc::new(d);
                        store_cache_at_epoch(
                            &symbol,
                            read_epoch,
                            &alt_key,
                            d.clone(),
                            ttl,
                            stale_ttl,
                        );
                        d
                    })
                    .map_err(|reason| {
                        // 재조회 실패는 원 응답을 덮지 않는다 — 원 축의 "자료 없음"이
                        // 여전히 우리가 아는 사실이다.
                        tracing::debug!(
                            "ls overseas chart {alt_key}: 반대 축 재조회 실패({reason})"
                        );
                    })
                    .ok(),
                };
                match alt_data {
                    Some(alt_data) if !alt_data.fetch.candles.is_empty() => {
                        // 알아낸 축을 **기억한다.** 안 그러면 다음 요청이 다시 82 로
                        // 시작해 여기서 남긴 빈 캐시에 히트하고 0봉을 돌려준다.
                        remember_probed_exchcd(&symbol, alt);
                        exchcd = alt;
                        exchange_basis = exchange_basis::RETRY_HIT;
                        data = alt_data;
                    }
                    // 두 축 모두 비었다 = 이 종목은 LS 미장 차트에 없다. 기억할
                    // 것이 없으므로 남기지 않는다(다음에 다시 확인한다).
                    Some(_) => exchange_basis = exchange_basis::RETRY_EMPTY,
                    None => {}
                }
            }
            drop(slot);
            Ok(Json(with_exchange_basis(
                with_session_forming(
                    with_desk_chart(
                        render(
                            &symbol,
                            exchcd,
                            period,
                            ncnt,
                            session_filter,
                            limit,
                            &data,
                            false,
                            None,
                        ),
                        &state,
                        &symbol,
                        desk_request.as_ref(),
                        false,
                        &data.prov,
                    )
                    .await,
                    &state,
                    forming_request.as_ref(),
                    false,
                )
                .await,
                exchange_basis,
            )))
        }
        Err(reason) => {
            drop(slot);
            // stale 폴백 — 있으면 사유와 함께 내준다. 빈 배열로 위장하지 않는다.
            if let Some(hit) = load_cache(&cache_key, true) {
                tracing::debug!("ls overseas chart {cache_key}: stale 응답({reason})");
                return Ok(Json(with_exchange_basis(
                    with_session_forming(
                        with_desk_chart(
                            render(
                                &symbol,
                                exchcd,
                                period,
                                ncnt,
                                session_filter,
                                limit,
                                &hit,
                                true,
                                Some(&reason),
                            ),
                            &state,
                            &symbol,
                            desk_request.as_ref(),
                            true,
                            &hit.prov,
                        )
                        .await,
                        &state,
                        forming_request.as_ref(),
                        true,
                    )
                    .await,
                    exchange_basis,
                )));
            }
            tracing::debug!("ls overseas chart {cache_key}: {reason}");
            if forming_request.is_some() {
                // UC-2 still transports today's display state when official
                // history is unavailable. UC-3 owns reconciliation of that history.
                let body = json!({"symbol":symbol,"exchange":exchange_label(exchcd),"exchcd":exchcd,
                    "period":period,"candles":[],"count":0,"include_today":include_today,
                    "error":reason,"empty_reason":reason,"empty_kind":"fetch_failed",
                    "current_bar_state":"missing_retryable","live_leg_outcome":"error",
                    "state_as_of":chrono::Utc::now().to_rfc3339()});
                return Ok(Json(
                    with_session_forming(body, &state, forming_request.as_ref(), false).await,
                ));
            }

            Err((
                StatusCode::BAD_GATEWAY,
                Json(json!({
                    "error": reason,
                    "symbol": symbol,
                    "exchange": exchange_label(exchcd),
                    "exchcd": exchcd,
                    "exchange_source": exchange_basis,
                    "period": ncnt.map(|n| format!("{n}m")).unwrap_or_else(|| period.to_string()),
                })),
            ))
        }
    }
}


// --- 스토어(과거) + LS(오늘) 조립 -------------------------------------------


// The ET minute grid lives in `crate::us_minute` (lowest layer). These
// re-exports keep every existing caller and test path unchanged.
pub(crate) use crate::us_minute::{
    chronological_minute_end, expected_minute_bucket, is_us_chronological_minute_bar,
    next_et_minute_bucket,
};

/// 현재 봉 없음 진단 로그로 이미 남긴 상태 집합(주기·세션·기대 칸·마지막 봉·조회 결과). 종목이
/// 섞여 번갈아 와도 같은 상태는 다시 찍지 않는다. 집합이 커지면 비운다(진단용, 상한 512).
static MISSING_LOGGED: std::sync::LazyLock<std::sync::Mutex<std::collections::HashSet<String>>> =
    std::sync::LazyLock::new(|| std::sync::Mutex::new(std::collections::HashSet::new()));


// --- 캐시 ------------------------------------------------------------------

fn load_cache(key: &str, allow_stale: bool) -> Option<Arc<ChartResult>> {
    let cache = CHART_CACHE.lock().ok()?;
    let entry = cache.get(key)?;
    let expires_at = if allow_stale {
        entry.stale_expires_at
    } else {
        entry.fresh_expires_at
    };
    (entry.data.fetch.failure_reason.is_none() && std::time::SystemTime::now() < expires_at)
        .then(|| entry.data.clone())
}

/// 캐시가 지금 들고 있는 총 봉 수.
fn cached_bars(cache: &std::collections::HashMap<String, CacheEntry>) -> usize {
    cache.values().map(|e| e.data.fetch.candles.len()).sum()
}

/// 교정 세대 확인 없이 게시한다 — 테스트 픽스처 전용. 라우트는 [`store_cache_at_epoch`].
#[cfg(test)]
fn store_cache(
    key: &str,
    data: Arc<ChartResult>,
    fresh_ttl: std::time::Duration,
    stale_ttl: std::time::Duration,
) {
    // 장중 결손은 다음 요청이 즉시 회복할 수 있어야 하므로 전혀 저장하지 않는다.
    if data.fetch.failure_reason.is_some() || data.prov.current_bar_state == "missing_retryable" {
        return;
    }
    let Ok(mut cache) = CHART_CACHE.lock() else {
        return;
    };
    insert_cache(&mut cache, key, data, fresh_ttl, stale_ttl);
}

fn insert_cache(
    cache: &mut std::collections::HashMap<String, CacheEntry>,
    key: &str,
    data: Arc<ChartResult>,
    fresh_ttl: std::time::Duration,
    stale_ttl: std::time::Duration,
) {
    // 장중 결손은 다음 요청이 즉시 회복할 수 있어야 하므로 전혀 저장하지 않는다.
    if data.fetch.failure_reason.is_some() || data.prov.current_bar_state == "missing_retryable" {
        return;
    }
    let now = std::time::SystemTime::now();
    let mut fresh_expires_at = now + fresh_ttl;
    let mut stale_expires_at = now + stale_ttl;
    if data.prov.current_bar_state == "not_expected" || data.prov.authority_boundary_retry {
        if let Ok(retry) = chrono::DateTime::parse_from_rfc3339(&data.prov.retry_at) {
            let retry = std::time::UNIX_EPOCH
                + std::time::Duration::from_secs(retry.timestamp().max(0) as u64);
            fresh_expires_at = fresh_expires_at.min(retry);
            stale_expires_at = stale_expires_at.min(retry);
        }
    }
    let over = |c: &std::collections::HashMap<String, CacheEntry>| {
        c.len() >= CACHE_MAX_ENTRIES || cached_bars(c) >= CACHE_MAX_BARS
    };
    if over(cache) {
        // 먼저 만료된 것부터 걷어 낸다(정확한 LRU 가 필요할 규모가 아니다).
        cache.retain(|_, e| now < e.stale_expires_at);
    }
    // 그래도 넘치면 오래된 것부터 하나씩 버린다. 엔트리 하나가 혼자 봉 상한을
    // 넘으면 캐시가 비고 루프가 끝난다(무한 루프 없음).
    while over(cache) {
        let Some(oldest) = cache
            .iter()
            .min_by_key(|(_, e)| e.stale_expires_at)
            .map(|(k, _)| k.clone())
        else {
            break;
        };
        cache.remove(&oldest);
    }
    cache.insert(
        key.to_string(),
        CacheEntry {
            fresh_expires_at,
            stale_expires_at,
            data,
        },
    );
}

/// UC-3 종목별 교정 세대. [`invalidate_symbol_cache`] 가 올리고, 조회는 읽기 전 값을
/// 잡아 두었다가 게시 때 비교한다. 잠금 순서는 항상 `CHART_CACHE` → `CACHE_EPOCHS`.
static CACHE_EPOCHS: std::sync::LazyLock<std::sync::Mutex<std::collections::HashMap<String, u64>>> =
    std::sync::LazyLock::new(|| std::sync::Mutex::new(std::collections::HashMap::new()));

pub(crate) fn symbol_cache_epoch(symbol: &str) -> u64 {
    let _cache = CHART_CACHE.lock();
    CACHE_EPOCHS
        .lock()
        .unwrap_or_else(std::sync::PoisonError::into_inner)
        .get(&symbol.trim().to_ascii_uppercase())
        .copied()
        .unwrap_or(0)
}

/// 조회를 시작할 때의 교정 세대가 그대로일 때만 게시한다. 교정이 끼어들었으면 이 결과는
/// 응답으로만 쓰고 캐시에 남기지 않는다. 게시했으면 참.
fn store_cache_at_epoch(
    symbol: &str,
    read_epoch: u64,
    key: &str,
    data: Arc<ChartResult>,
    fresh_ttl: std::time::Duration,
    stale_ttl: std::time::Duration,
) -> bool {
    if data.fetch.failure_reason.is_some() { return false; }
    let Ok(mut cache) = CHART_CACHE.lock() else {
        return false;
    };
    let current = CACHE_EPOCHS
        .lock()
        .unwrap_or_else(std::sync::PoisonError::into_inner)
        .get(&symbol.trim().to_ascii_uppercase())
        .copied()
        .unwrap_or(0);
    if current != read_epoch {
        return false;
    }
    insert_cache(&mut cache, key, data, fresh_ttl, stale_ttl);
    true
}


#[cfg(test)]
pub(crate) fn reset_cache_for_test() {
    if let Ok(mut cache) = CHART_CACHE.lock() {
        cache.clear();
    }
}

// --- 응답 조립 --------------------------------------------------------------


/// LS 가 **끝 시각으로 라벨한** 분봉을 이 저장소 규약(구간 **시작** 라벨)으로 되돌린다.
///
/// # 왜 필요한가 (실측 2026-08-07 AAPL, exchcd=82)
/// LS `g3203` 은 봉을 그 구간의 끝 시각으로 라벨한다. 거래량이 증명한다 —
/// 정규장 개장 물량(1분봉 56,235주)이 `09:30` 이 아니라 `09:31` 봉에 있고, 종가
/// 크로스(74,588주)가 `16:00` 봉에 있다. 즉 `09:31` 봉 = `[09:30, 09:31)` 이다.
///
/// 세션 창은 반열림 `[start, end)` ([`us_session`])이라 **시작 순간**을 넣어야
/// 맞는다. 끝 라벨을 그대로 넣으면 경계마다 정확히 한 봉씩 밀려서
/// 개장 물량이 프리마켓 마지막 봉으로, 종가 크로스가 애프터 첫 봉으로 간다.
/// 봉 개수는 양쪽 다 같으므로(정규장 390봉) 카운트로는 드러나지 않는다.
///
/// # 왜 페치 경계에서 한 번만 부르는가
/// [`crate::ls_rest::parse_g3203_candles`] 는 LS 원문을 **무보정으로** 옮기는
/// 계층이다. 규약 변환을 파서에도 넣으면 두 번 밀리는(= `-2*ncnt분`) 사고가 열린다.
/// 그래서 유일한 호출 지점은 [`crate::ls_rest::OverseasChartFetch::finish_minute`]
/// (= `fetch_overseas_minute_chart` 안)이고, 이 함수는 그 한 곳에서만 불린다.
///
/// 종전에는 라우트 핸들러가 불렀다. 그 위치의 문제는 `fetch_overseas_minute_chart`
/// 를 직접 부르는 **다른 호출자**(미장 캔들 스토어 라이터)가 원문 끝 라벨을 받는다는
/// 것이다 — 그 값을 저장하면 화면과 한 주기 어긋난 시계열이 조용히 쌓인다.
///
/// 가드 둘: 아래 `ls_raw_g3203_labels_are_interval_end` 가 파서 쪽 이중 보정을 막고,
/// `ls_rest` 의 `fetch_boundary_emits_interval_start_while_the_parser_stays_interval_end`
/// 가 페치 경계에서 보정이 사라지는 것을 막는다.
///
/// # 국장은 손대지 않는다
/// 국장 LS 분봉(`t8452`, `parse_ls_minute_candles`)의 라벨 규약은 **미검증**이다
/// (스펙에 시작/끝 명시 없음, 공식 예시가 연속 구간이라 판별 불가, DB 적재분은
/// 전부 KIS 출처라 대조 불가). 같은 벤더의 같은 계열 TR 이라 끝 라벨일 가능성이
/// 높다는 것은 추측이므로, 프로브 1콜(`t8452` 005930 1분 — 연속매매 마지막 봉이
/// `151900`이면 시작 라벨, `152000`이면 끝 라벨)로 확정하기 전에는 건드리지 않는다.
pub(crate) fn relabel_minute_bars_to_interval_start(candles: &mut [OverseasCandle], ncnt: u32) {
    if ncnt == 0 {
        return;
    }
    let span = ncnt as i64 * 60;
    for c in candles.iter_mut() {
        // 일봉 계열(시각 없음)과 파싱 실패분은 손대지 않는다 — 라벨 규약이 다르다.
        if c.ts <= 0 || c.local_time.is_empty() {
            continue;
        }
        let start = c.ts - span;
        // 문자열이 아니라 epoch 에서 되돌린다. 자정 넘김(00:00 → 전날 23:5x)과
        // DST 갭(03:00 EDT 의 1분 전은 02:59 가 아니라 01:59 EST)을 문자열 뺄셈으로
        // 하면 없는 벽시계를 만들어 낸다.
        let (local_date, local_time) = us_session::local_yyyymmdd_hhmmss_from_epoch(start);
        // 세션·거래일은 **시작 순간**으로 다시 판정한다. `from_local(원문)` 을 쓰면
        // 시작이 전날로 넘어가는 봉(라벨 00:00 → 시작 23:59)을 표현할 수 없다.
        let state = us_session::at(start);
        c.ts = start;
        c.local_date = local_date;
        c.local_time = local_time;
        c.trading_date = state.trading_date;
        c.session = Some(state.code);
    }
}


// N15-R3-1: the daily own-feed producer lives in crate::us_forming_bar.
// This existing minute projection remains unchanged. N15-R3-2 attaches the
// display-only D block via `with_session_forming` -> crate::us_forming_response.


#[cfg(test)]
#[path = "ls_overseas_chart/tests/chart.rs"]
mod tests;

/// 봉 라벨 규약과 세션 경계 — **실측 고정 픽스처**로만 검증한다(실 API 의존 0).
///
/// # 픽스처 출처
/// 아래 두 상수는 2026-08-09 에 실제로 받은 `GET /api/markets/overseas/candles/AAPL`
/// (`exchcd=82`, 거래일 2026-08-07) 응답의 봉을 LS `g3203OutBlock1` 원문 스키마
/// (`date`/`loctime`/`open`/`high`/`low`/`close`/`exevol`/`amount`)로 되돌린 것이다.
/// 필드가 1:1 이라 변환에 판단이 들어가지 않았고, 경계 구간만 잘라 냈다.
/// 값은 지어내지 않았다 — 지어낸 유일한 픽스처는 DST 용이고 거기 따로 명시했다.
///
/// # 이 테스트들이 잡는 것
/// [`relabel_minute_bars_to_interval_start`] 호출을 지우면(= 수정 전 코드) 아래
/// 개장/마감/프리마켓/자정/DST 테스트가 전부 실패한다. 반대로 파서
/// (`ls_rest::parse_g3203_candles`)가 몰래 같은 보정을 시작하면
/// `ls_raw_g3203_labels_are_interval_end` 가 실패해 **이중 보정**을 막는다.
#[cfg(test)]
#[path = "ls_overseas_chart/tests/label_boundary.rs"]
mod label_boundary_tests;
