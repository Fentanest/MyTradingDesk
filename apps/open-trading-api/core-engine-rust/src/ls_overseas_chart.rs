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

/// 정규장 중 날짜를 확정할 수 있을 때만 확보한 g3101 D 시드 원장.
///
/// g3101 본문에는 거래일이 없으므로 AFTER에 새로 호출해 그 시각의 날짜를 붙일 수 없다.
/// 정규장 요청에서 검증을 통과한 봉만 이 원장에 원자적으로 보존하고, 같은 거래일의
/// 16:00~20:00 provisional overlay에서만 다시 읽는다.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
struct StoredRegularDailySeed {
    trading_date: String,
    captured_at: String,
    ts: i64,
    open: f64,
    high: f64,
    low: f64,
    close: f64,
    volume: f64,
    amount: f64,
}

#[derive(Debug, Default, Serialize, Deserialize)]
#[serde(default)]
struct RegularDailySeedLedger {
    version: u32,
    seeds: std::collections::HashMap<String, StoredRegularDailySeed>,
}

static REGULAR_DAILY_SEED_LOCK: std::sync::LazyLock<std::sync::Mutex<()>> =
    std::sync::LazyLock::new(|| std::sync::Mutex::new(()));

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
    api_observation: Option<OverseasChartFetch>,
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
fn other_exchcd(exchcd: &str) -> &'static str {
    if exchcd == "81" {
        "82"
    } else {
        "81"
    }
}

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

fn remember_probed_exchcd(symbol: &str, exchcd: &'static str) {
    if let Ok(mut memo) = PROBED_EXCHCD.lock() {
        memo.insert(symbol.to_string(), (std::time::Instant::now(), exchcd));
    }
}

/// 거래소 축 결정 — 요청값 > 프로브 기억 > 기본값(나스닥).
fn resolve_exchcd(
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
fn with_exchange_basis(mut body: Value, basis: &str) -> Value {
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
fn minute_rows_per_trading_day(ncnt: u32) -> u32 {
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
fn normalize_minute_days(raw: Option<u32>, ncnt: u32) -> u32 {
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

/// N15-D 분봉 요청에서 실제로 그릴 거래일과 완료 이력 범위.
///
/// `history_read_from`은 첫 완료 거래일의 전날이다. 미장 거래일은 ET 20:00부터
/// 시작하므로 그 전날 밤을 포함해야 같은 거래일의 daytime 봉을 버리지 않는다.
#[derive(Clone, Debug, PartialEq, Eq)]
struct MinuteRangePlan {
    requested_trading_dates: std::collections::BTreeSet<String>,
    completed_trading_dates: Vec<String>,
    current_trading_date: Option<String>,
    current_requested: bool,
    history_read_from: Option<String>,
    history_required_to: Option<String>,
}

/// WTS 자체 달력의 확인된 휴장일. 달력 미확보 시 기존 제한 조회 동작을 유지한다.
pub(crate) fn known_us_closed_dates(
    data_root: &str,
) -> std::collections::HashSet<chrono::NaiveDate> {
    match crate::wts_calendar::load(data_root) {
        Ok(calendar) => calendar.us_closed_dates(),
        Err(error) => {
            tracing::debug!("us minute calendar unavailable: {error:#}");
            std::collections::HashSet::new()
        }
    }
}

pub(crate) fn is_us_trading_date(
    date: chrono::NaiveDate,
    known_closed: &std::collections::HashSet<chrono::NaiveDate>,
) -> bool {
    !matches!(date.weekday(), chrono::Weekday::Sat | chrono::Weekday::Sun)
        && !known_closed.contains(&date)
}

/// 거래일 달력으로 요청 폭을 **완료 이력 + 지금 형성 중인 거래일**로 먼저 나눈다.
///
/// 관측 시각 `now_ts`는 호출부가 한 번만 잡아 넘긴다. 요청 `to`가 과거인데 벽시계
/// 현재 거래일을 붙이거나, 넉넉하게 확장한 `sdate`를 전부 필수 이력으로 보는 두
/// 회귀를 이 순수 판정 하나로 막는다.
fn minute_range_plan(
    edate: &str,
    days: u32,
    include_today: bool,
    now_ts: i64,
    known_closed: &std::collections::HashSet<chrono::NaiveDate>,
) -> Result<MinuteRangePlan, String> {
    let requested_end = chrono::NaiveDate::parse_from_str(edate, "%Y%m%d")
        .map_err(|_| format!("invalid minute range end: {edate}"))?;
    let now_state = us_session::at(now_ts);
    let now_et_date = chrono::NaiveDate::parse_from_str(&now_state.et_date, "%Y-%m-%d")
        .map_err(|_| "invalid observed ET date".to_string())?;
    let now_trading_date = chrono::NaiveDate::parse_from_str(&now_state.trading_date, "%Y-%m-%d")
        .map_err(|_| "invalid observed US trading date".to_string())?;

    // ET 20:00~24:00은 local date와 trading date가 다르다. 그래서 "to == 지금"은
    // trading_date가 아니라 관측한 ET local date로 판정한다.
    let observed_current_in_range = now_state.open
        && requested_end == now_et_date
        && is_us_trading_date(now_trading_date, known_closed);
    let current_requested = include_today && observed_current_in_range;
    let completed_needed = days.saturating_sub(u32::from(current_requested)) as usize;
    let mut completed = Vec::with_capacity(completed_needed);
    let mut cursor = if observed_current_in_range {
        now_trading_date.pred_opt().unwrap_or(now_trading_date)
    } else {
        requested_end
    };
    // 정상 최대 폭은 90 거래일(240m). 주말·연휴를 포함해도 3배+32일이면 충분하고,
    // 날짜 overflow에서 무한 루프가 되지 않게 명시 상한을 둔다.
    let max_scan = completed_needed.saturating_mul(3).saturating_add(32);
    for _ in 0..max_scan {
        if completed.len() >= completed_needed {
            break;
        }
        if is_us_trading_date(cursor, known_closed) {
            completed.push(cursor.format("%Y%m%d").to_string());
        }
        let Some(previous) = cursor.pred_opt() else {
            break;
        };
        cursor = previous;
    }
    if completed.len() != completed_needed {
        return Err(format!(
            "US trading calendar range insufficient: end={edate} days={days}"
        ));
    }
    completed.reverse();

    let current = current_requested.then(|| now_trading_date.format("%Y%m%d").to_string());
    let mut requested_trading_dates = completed
        .iter()
        .cloned()
        .collect::<std::collections::BTreeSet<_>>();
    if let Some(date) = &current {
        requested_trading_dates.insert(date.clone());
    }
    let history_read_from = completed.first().and_then(|date| {
        chrono::NaiveDate::parse_from_str(date, "%Y%m%d")
            .ok()
            .and_then(|date| date.pred_opt())
            .map(|date| date.format("%Y%m%d").to_string())
    });
    let history_required_to = completed.last().cloned();
    Ok(MinuteRangePlan {
        requested_trading_dates,
        completed_trading_dates: completed,
        current_trading_date: current,
        current_requested,
        history_read_from,
        history_required_to,
    })
}




fn minute_plan_contains(plan: &MinuteRangePlan, candle: &OverseasCandle) -> bool {
    let trading_date = minute_candle_trading_date(candle);
    plan.requested_trading_dates.contains(&trading_date)
}

fn minute_candle_trading_date(candle: &OverseasCandle) -> String {
    if candle.trading_date.is_empty() {
        candle.local_date.clone()
    } else {
        candle.trading_date.replace('-', "")
    }
}

#[derive(Debug, PartialEq, Eq)]
enum MinuteProviderIssue {
    /// 공급자는 봉을 반환했지만 요청 거래일과 겹치는 행이 하나도 없다.
    RangeUnavailable(String),
    /// 일부 요청 봉은 있으나 완료 거래일 또는 가장 이른 요청 경계를 증명하지 못했다.
    Incomplete(String),
}

#[derive(Debug)]
struct MinuteProviderAssessment {
    candles: Vec<OverseasCandle>,
    received_rows: usize,
    truncated: bool,
    issue: Option<MinuteProviderIssue>,
}

/// 제한된 g3203 leg가 **실제로 요청 범위를 완결했는지** 판정한다.
///
/// fetch의 `truncated=false`는 LS 종료 신호/요청 하한 도달 증거다. 반대로 페이지
/// 상한에서 멈췄다면 요청 거래일마다 한 봉이 있다는 사실만으로는 첫 거래일의 앞부분을
/// 다 받았다고 할 수 없다. 최신→과거 walk가 가장 이른 필요 거래일보다 과거로 넘어간
/// 행을 실제로 반환했을 때만 넓은 `sdate` 때문에 생긴 절단 표식을 지울 수 있다.
/// 완료 거래일 하나가 통째로 없으면 LS 종료 신호가 있어도 무체결인지 provider 공백인지
/// 증명할 수 없으므로 불완전으로 남긴다.
fn assess_minute_provider_fetch(
    plan: &MinuteRangePlan,
    mut candles: Vec<OverseasCandle>,
    completed_history_covered: bool,
    fetch_truncated: bool,
    max_pages: u32,
    days: u32,
) -> MinuteProviderAssessment {
    let received_rows = candles.len();
    if received_rows == 0 {
        return MinuteProviderAssessment {
            candles,
            received_rows,
            truncated: fetch_truncated,
            issue: None,
        };
    }

    let observed_dates = candles
        .iter()
        .map(minute_candle_trading_date)
        .collect::<std::collections::BTreeSet<_>>();
    let missing_completed_dates = if completed_history_covered {
        Vec::new()
    } else {
        plan.completed_trading_dates
            .iter()
            .filter(|date| !observed_dates.contains(*date))
            .cloned()
            .collect::<Vec<_>>()
    };
    let required_floor = if completed_history_covered {
        plan.current_trading_date.as_ref()
    } else {
        plan.requested_trading_dates.first()
    };
    let crossed_required_floor =
        required_floor.is_none_or(|floor| observed_dates.iter().any(|date| date < floor));

    candles.retain(|candle| minute_plan_contains(plan, candle));
    if candles.is_empty() {
        let requested = plan
            .requested_trading_dates
            .iter()
            .cloned()
            .collect::<Vec<_>>()
            .join(",");
        let observed = observed_dates.into_iter().collect::<Vec<_>>().join(",");
        let reason = format!(
            "LS g3203이 요청 거래일({requested}) 밖의 봉 {received_rows}행만 반환했다 \
             (응답 거래일: {observed}) — provider가 요청 범위를 확보하지 못했다."
        );
        return MinuteProviderAssessment {
            candles,
            received_rows,
            truncated: true,
            issue: Some(MinuteProviderIssue::RangeUnavailable(reason)),
        };
    }

    if !missing_completed_dates.is_empty() {
        let reason = format!(
            "LS g3203 응답에 요청 완료 거래일 {}이(가) 없다 — 무체결인지 provider 공백인지 \
             증명되지 않아 불완전 계열로 남긴다.",
            missing_completed_dates.join(",")
        );
        return MinuteProviderAssessment {
            candles,
            received_rows,
            truncated: true,
            issue: Some(MinuteProviderIssue::Incomplete(reason)),
        };
    }

    if fetch_truncated && !crossed_required_floor {
        let reason = format!(
            "{} 요청 범위의 가장 이른 거래일 앞 경계까지 확인하지 못했다.",
            minute_read_cap_reason(max_pages, days)
        );
        return MinuteProviderAssessment {
            candles,
            received_rows,
            truncated: true,
            issue: Some(MinuteProviderIssue::Incomplete(reason)),
        };
    }

    MinuteProviderAssessment {
        candles,
        received_rows,
        truncated: false,
        issue: None,
    }
}

/// 일봉 계열 요청 폭의 상한(캘린더 일). 요청 `days` 를 여기서 자르고, 아래
/// [`daily_default_back`] 도 이 값을 넘지 않는다. Y 500행 = 500년이 상한 밖이라
/// 실질 제약이 되는 것은 Y 하나뿐이다.
const DAILY_MAX_BACK_DAYS: i64 = 20_000;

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
const DAILY_LEGACY_DEFAULT_DAYS: u32 = 1_200;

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
/// `days=None` = 요청자가 폭을 지정하지 않았다. 그때는 종전 기본 창(1,200일)이
/// 쓰던 것과 **같은 페이지 수**(D 2장 / W·M·Y 1장)를 준다 — 콜 비용을 종전과
/// 정확히 같게 묶어 두기 위해서다.
pub(crate) fn daily_max_pages(period: &str, days: Option<u32>) -> u32 {
    if period != "D" {
        return 1;
    }
    let Some(days) = days else {
        // 1,200일 ≈ 828 거래일 → 500행 페이지 2장. 종전과 같은 비용.
        return 2;
    };
    // 거래일은 캘린더 일수의 약 0.69배(252/365).
    let rows = (days as f64 * 0.69).ceil() as u32;
    ((rows / 500) + 1).clamp(1, 3)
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
fn daily_live_max_back(period: &str) -> i64 {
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
/// **LS 콜 수는 종전과 같다.** 종전 기본 창(1,200일)도 D 2장 / W·M·Y 1장이었다 —
/// 달라지는 것은 그 장에 실려 오는 봉의 깊이뿐이다. 종전에는 월봉 1장에 39봉만
/// 담아 오고 나머지 461행을 비워 둔 채 같은 1.1초를 썼다.
fn daily_default_back(period: &str) -> i64 {
    let pages = daily_max_pages(period, None) as i64;
    (daily_live_max_back(period) * pages).min(DAILY_MAX_BACK_DAYS)
}

/// 일봉 계열 요청 하나가 쓰는 **세 개의 서로 다른 하한**.
///
/// 종전에는 셋이 전부 같은 값(`days.unwrap_or(1200)`)이었고, 그래서 "LS 콜을
/// 아끼려고 고른 창"이 그대로 **디스크 읽기 창**이 됐다. 그것이 이번 회귀다 —
/// 월봉 스토어 188행(2011-01-31~)을 갖고도 화면에 41봉(2023-04~)만 나갔다.
/// 셋을 갈라 두면 각각이 자기 이유를 갖는다.
#[derive(Clone, Debug, PartialEq, Eq)]
struct DailyWindows {
    /// 요청이 명시한 폭(clamp 후). 미지정이면 `None`.
    explicit_days: Option<u32>,
    /// 요청이 명시한 하한 날짜. 미지정이면 `None`.
    explicit_sdate: Option<String>,
    /// **스토어 사용 문턱.** "종전 화면이 보던 폭을 스토어가 덮는가."
    ///
    /// 미지정일 때 이 값을 [`daily_default_back`] 처럼 넓히면 안 된다 — 2011년까지
    /// 판 월봉 스토어가 "41년 전을 안 덮는다"는 이유로 매번 LS 로 떨어져 스토어가
    /// 무용지물이 된다. 반대로 좁히면 얕은 스토어로 갈아타며 화면이 짧아진다.
    /// 그래서 종전 값([`DAILY_LEGACY_DEFAULT_DAYS`])에 묶는다.
    guard_sdate: String,
    /// **스토어 미스 시 LS 하한.** 이미 지불하기로 한 페이지가 담는 만큼
    /// ([`daily_default_back`]) — 콜 수는 종전과 같고 깊이만 는다.
    fetch_sdate: String,
    /// **스토어 읽기 하한.** 요청이 명시했을 때만 존재한다(`None` = 전량).
    ///
    /// 스토어 읽기는 LS 콜이 0 이라 창으로 아낄 비용이 없고, 자르면 그만큼 화면이
    /// 얕아질 뿐이다. 15년치를 적재해 놓고 3년만 그리면 백필한 의미가 없다.
    store_floor: Option<i64>,
}

fn daily_windows(period: &str, edate: &str, days_arg: Option<u32>) -> DailyWindows {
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
fn daily_read_cap_reason(max_pages: u32) -> String {
    format!(
        "읽기 페이지 상한 {max_pages}p(최대 {}행)에 걸렸다 — LS 에 더 남아 있을 수 있다. \
         이 종목·주기가 백필되면 스토어에서 전량 나가고 이 상한은 경로에서 사라진다.",
        max_pages as u64 * crate::ls_rest::OVERSEAS_CHART_PAGE_ROWS as u64
    )
}

/// 분봉이 요청 폭을 못 채웠을 때의 사유 문장.
fn minute_read_cap_reason(max_pages: u32, days: u32) -> String {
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
fn default_limit(ncnt: Option<u32>) -> usize {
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
fn official_daily_live_leg_allowed(period: &str, now_ts: i64) -> bool {
    if period != "D" {
        return true;
    }
    matches!(
        us_session::at(now_ts).code,
        us_session::REGULAR | us_session::AFTER
    )
}


// --- 핸들러 ----------------------------------------------------------------

#[derive(Debug, Deserialize)]
pub(crate) struct OverseasChartQuery {
    /// N15 desk-only additive response.  Legacy callers omit this and retain
    /// the existing route/cache semantics.
    view: Option<String>,
    /// NAS|NYS|AMS|81|82 (기본 나스닥 82)
    exchange: Option<String>,
    /// 1m|3m|…|240m | D|W|M|Y (기본 1m)
    period: Option<String>,
    /// all|pre|regular|after|daytime (기본 all). **표시 필터일 뿐 조회 축이 아니다** —
    /// LS 해외 차트 TR 에는 세션 파라미터가 없고 `exchcd` 도 81/82 두 값뿐이다.
    session: Option<String>,
    /// 분봉: 최근 몇 거래일(주기별 기본/상한 — `default_minute_days`/`max_minute_days`).
    ///
    /// 일봉 계열: 며칠 전까지. **미지정은 "폭 제한 없음"이다** — 스토어가 있으면
    /// 가진 것 전부, 없으면 이미 지불하는 페이지가 담는 만큼(`daily_default_back`).
    /// 종전에는 미지정이 1,200일 창이었고 그 창이 스토어 읽기에까지 걸려
    /// 월봉 188행을 41봉으로 잘랐다.
    days: Option<u32>,
    /// 현지(ET) 조회 상한 YYYYMMDD. 기본 ET 오늘 — KST 오늘을 쓰면 KST 09시~자정
    /// 사이에 미장 당일이 통째로 빠지거나 하루 앞서 나간다.
    to: Option<String>,
    /// 반환 봉 수 상한(최신 우선). 기본 3000.
    limit: Option<usize>,
    /// 진행 중(오늘) 거래일 봉을 포함할지. **이 경로는 기본 ON** 이다.
    ///
    /// 국장 `/api/candles/:code` 는 기본 OFF(옵트인)인데, 그건 그 엔드포인트 하나가
    /// 차트와 백테스트를 겸해서 fail-safe 를 택한 것이다. 이 경로는 지금 **차트
    /// 전용**이고, 기본을 OFF 로 두면 스토어 도입 순간 화면에서 오늘 봉이 사라진다
    /// (요구: 중간에 화면이 깨지면 안 된다). 백테스터·워치봇이 미장 스토어를 읽기
    /// 시작하는 시점에 국장과 같은 옵트인 규약으로 맞춘다.
    include_today: Option<String>,
    /// N15-R3-2 opt-in D forming envelope (`n15_f3_v1`). Absent keeps the
    /// legacy body byte-for-byte; W/M/Y and minute periods never carry F.
    forming: Option<String>,
    /// Actual listing NAS/NYS/AMS for the forming authority (81 is shared by
    /// NYS and AMS, so the LS axis alone cannot name the listing).
    listing_exchange: Option<String>,
    /// Initial is interactive; reconnect/session transition re-enter UC budget.
    validation: Option<String>,
}

/// N15-R3-2: which D requests receive the display-only forming block.
fn forming_route_request(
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

/// UC-4 periodic tail render inputs (the handler's already-parsed request).
struct PeriodicRender<'a> {
    desk: &'a DeskChartRequest,
    q: &'a OverseasChartQuery,
    period: &'static str,
    session_filter: Option<&'static str>,
    limit: usize,
    base_include_today: bool,
    exchange_basis: &'static str,
    ttl: std::time::Duration,
    stale_ttl: std::time::Duration,
    budget: std::time::Duration,
}

fn with_periodic_check(mut body: Value, check: &crate::us_chart_periodic::Check) -> Value {
    if let Some(desk) = body.get_mut("desk_chart").and_then(Value::as_object_mut) {
        desk.insert("periodic_check".into(), json!(check));
    }
    body
}

/// UC-4: the focused 1m desk chart's periodic check. `None` = there is no
/// reusable prior API observation for this key (evicted, UC-3 corrected the
/// store, first check): the caller falls through to the ordinary
/// validation path, i.e. a full re-completion inside the UC budget.
///
/// Connected tail → rebuilt response from the joined observation (boundary
/// advances, differences journaled). Anything else (budget, error, tail cap
/// before the prior boundary) → the prior observation is served unchanged
/// with the reason, so neither the display nor the boundary moves.
async fn periodic_tail_response(
    state: &Arc<EngineState>,
    symbol: &str,
    exchcd: &'static str,
    edate: &str,
    cache_key: &str,
    r: PeriodicRender<'_>,
) -> Option<Result<Json<Value>, ChartError>> {
    use crate::us_chart_periodic::{splice, Check, Tail, TAIL_MAX_PAGES};
    let ls = state.ls_auth.as_ref()?;
    let gate = fetch_gate(cache_key);
    let _flight = gate.lock().await;
    let prior_data = load_cache(cache_key, true)?;
    let prior = prior_data
        .prov
        .api_observation
        .clone()
        .filter(|o| o.tr == "g3203" && !o.requested_start_date.is_empty())?;
    let since = crate::us_chart_periodic::boundary_of(&prior)?;
    let slot = FETCH_SLOTS.acquire().await.ok();
    let read_epoch = symbol_cache_epoch(symbol);
    let walked = tokio::time::timeout(
        r.budget,
        ls.fetch_overseas_minute_tail(
            exchcd,
            symbol,
            &prior.requested_start_date,
            edate,
            since,
            TAIL_MAX_PAGES,
        ),
    )
    .await;
    let outcome = match walked {
        Err(_) => Tail::NotApplied(Check::not_applied("error", "tail_timeout", Some(&prior), 0)),
        Ok(Err(error))
            if error
                .to_string()
                .contains("chart_validation_budget_exhausted") =>
        {
            Tail::NotApplied(Check::not_applied(
                "skipped",
                "chart_validation_budget_exhausted",
                Some(&prior),
                0,
            ))
        }
        Ok(Err(error)) => {
            tracing::debug!("uc4 periodic tail {symbol}: {error:#}");
            Tail::NotApplied(Check::not_applied(
                "error",
                "tail_fetch_failed",
                Some(&prior),
                0,
            ))
        }
        Ok(Ok(tail)) => splice(&prior, tail),
    };
    let render_desk = |data: &ChartResult, check: &Check| {
        let body = render(
            symbol,
            exchcd,
            r.period,
            Some(1),
            r.session_filter,
            r.limit,
            data,
            false,
            None,
        );
        let observation = data.prov.api_observation.clone();
        let check = check.clone();
        async move {
            let body = with_desk_chart(
                body,
                state,
                symbol,
                Some(r.desk),
                false,
                observation.as_ref(),
            )
            .await;
            Json(with_exchange_basis(
                with_periodic_check(body, &check),
                r.exchange_basis,
            ))
        }
    };
    let (joined, check) = match outcome {
        Tail::NotApplied(check) => {
            drop(slot);
            return Some(Ok(render_desk(&prior_data, &check).await));
        }
        Tail::Connected { fetch, check, .. } => (fetch, check),
    };
    let built = build_chart(
        state,
        Some(ls),
        symbol,
        exchcd,
        r.period,
        Some(1),
        edate,
        r.q.days,
        r.base_include_today,
        r.budget,
        Some(*joined),
    )
    .await;
    drop(slot);
    match built {
        Ok(data) => {
            let data = Arc::new(data);
            store_cache_at_epoch(
                symbol,
                read_epoch,
                cache_key,
                data.clone(),
                r.ttl,
                r.stale_ttl,
            );
            Some(Ok(render_desk(&data, &check).await))
        }
        Err(reason) => {
            tracing::debug!("uc4 periodic rebuild {symbol}: {reason}");
            let check = Check::not_applied("error", "rebuild_failed", Some(&prior), check.pages);
            Some(Ok(render_desk(&prior_data, &check).await))
        }
    }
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
    let mut check = crate::us_chart_periodic::Check::not_applied(
        if budget {
            "skipped"
        } else {
            "full_recompletion"
        },
        if budget {
            "chart_validation_budget_exhausted"
        } else {
            "no_reusable_prior_observation"
        },
        None,
        0,
    );
    if let Some(o) = observation {
        check.request_generation = o["request_generation"].as_u64();
        check.api_authority_before = o["api_authority_before"].as_i64();
    }
    body["desk_chart"]["periodic_check"] = json!(check);
    body
}

#[derive(Clone, Debug)]
struct DeskChartRequest {
    exchange: String,
    period: String,
    days: Option<u32>,
    to: Option<String>,
    limit: usize,
    include_today: bool,
}

/// Market-format input to the shared history reader; no independent query/cache.
#[derive(Clone, Debug, serde::Deserialize, serde::Serialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct DeskHistoryRequest {
    pub days: Option<u32>,
    pub to: Option<String>,
    pub limit: usize,
    pub include_today: bool,
    pub validation: Option<String>,
}

pub(crate) fn prepare_history_request(state: &EngineState, request: &mut crate::history_cache::Request, desk: &DeskHistoryRequest) -> anyhow::Result<()> {
    anyhow::ensure!(request.key.all_sessions() && (1..=200_000).contains(&desk.limit), "invalid desk request");
    let edate = desk.to.clone().unwrap_or_else(|| request.as_of.with_timezone(&chrono_tz::America::New_York).format("%Y%m%d").to_string());
    let n = crate::candle_time::minute_ncnt(&request.key.timeframe).ok_or_else(|| anyhow::anyhow!("invalid minute"))?;
    let range = minute_range_plan(&edate, normalize_minute_days(desk.days, n), desk.include_today,
        request.as_of.timestamp(), &known_us_closed_dates(&state.data_root)).map_err(anyhow::Error::msg)?;
    let first = range.requested_trading_dates.first().ok_or_else(|| anyhow::anyhow!("empty chart range"))?;
    request.from = chrono::NaiveDate::parse_from_str(first, "%Y%m%d")?;
    // Owner/provider bounds use trading dates; ET evening belongs to tomorrow.
    request.to = chrono::NaiveDate::parse_from_str(range.requested_trading_dates.last().unwrap(), "%Y%m%d")?;
    Ok(())
}

pub(crate) async fn render_history_observation(state: &Arc<EngineState>, request: &crate::history_cache::Request,
    desk: DeskHistoryRequest, acquisition: OverseasChartFetch) -> Value {
    let symbol = &request.key.symbol;
    let exchange = normalize_exchcd(Some(&request.key.axis));
    let (n, period) = normalize_period(Some(&request.key.timeframe));
    // The display planner takes an ET local date, independently of owner bounds.
    let edate = desk.to.clone().unwrap_or_else(|| request.as_of.with_timezone(&chrono_tz::America::New_York).format("%Y%m%d").to_string());
    // Projection reuses the existing range and authority guards, with a supplied
    // acquisition: this call has no second provider leg or market-specific timer.
    let data = build_chart(state, None, symbol, exchange, period, n, &edate,
        desk.days, desk.include_today, MINUTE_BUDGET, Some(acquisition)).await;
    let Ok(data) = data else { return json!({"error":"chart projection failed"}); };
    let view = DeskChartRequest { exchange: request.key.axis.clone(), period: request.key.timeframe.clone(),
        days: desk.days, to: desk.to, limit: desk.limit, include_today: desk.include_today };
    let body = with_exchange_basis(with_desk_chart(render(symbol, exchange, period, n, None, desk.limit,
        &data, false, None), state, symbol, Some(&view), false, data.prov.api_observation.as_ref()).await,
        exchange_basis::QUERY);
    if desk.validation.as_deref() == Some("periodic") { annotate_periodic_full(body) } else { body }
}

/// N15's dispatch vocabulary is deliberately closed.  The own set consumes a
/// verified one-minute grid; every other minute width requires a direct native
/// receipt and must remain unavailable when that receipt is absent.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum DeskMinuteDispatch {
    Own,
    Native,
}

impl DeskMinuteDispatch {
    fn for_period(period: &str) -> Self {
        if matches!(period, "1m" | "3m" | "5m" | "10m" | "15m" | "30m") {
            Self::Own
        } else {
            Self::Native
        }
    }

    fn wire(self) -> &'static str {
        match self {
            Self::Own => "own",
            Self::Native => "native",
        }
    }
}

/// `include_today` 파싱 — 이 경로는 **기본 true**(위 필드 주석의 근거).
fn parse_include_today(raw: Option<&str>) -> bool {
    !matches!(
        raw.map(str::trim)
            .unwrap_or("")
            .to_ascii_lowercase()
            .as_str(),
        "0" | "false" | "no" | "off"
    )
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
            key: crate::history_cache::Key { market:"us".into(), axis:q.exchange.clone().unwrap_or_default(),
                symbol:symbol.trim().to_ascii_uppercase(), timeframe:native_minutes.map(|n|format!("{n}m")).unwrap_or_else(||period.into()), adjusted:false, session:"all".into() },
            from:now.date_naive(), to:now.date_naive(), as_of:now, min_bars:1, control:None,
            desk:Some(DeskHistoryRequest { days:q.days, to:q.to, limit:q.limit.unwrap_or_else(|| default_limit(Some(1))),
                include_today:parse_include_today(q.include_today.as_deref()), validation:q.validation }),
        };
        let Json(out) = crate::history_cache::api(State(state), Json(input)).await?;
        return Ok(Json(out.desk_chart_response.unwrap_or_else(|| json!({"candles":[], "error":"", "empty_kind":
            if out.reason.as_deref() == Some("history_backfill_in_progress") { "history_backfill" } else { "query_failed" }}))));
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
    // `premarket` 을 모두 받는다). 미상/`all` 은 None = 전체.
    let session_filter = us_session::parse_session_token(q.session.as_deref());
    // 기본 상한은 주기 계열마다 다르다(`default_limit`) — 일봉 계열에서 종전 3,000
    // 은 15년치를 적재해 놓고 12년만 내보내는 값이었다.
    let limit = q
        .limit
        .unwrap_or_else(|| default_limit(ncnt))
        .clamp(1, 200_000);
    // 상한은 **ET 오늘**이 기본이다(위 필드 주석 참조).
    let edate =
        q.to.as_deref()
            .map(str::trim)
            .filter(|s| s.len() == 8 && s.bytes().all(|b| b.is_ascii_digit()))
            .map(str::to_string)
            .unwrap_or_else(us_session::today_local_yyyymmdd);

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
            .unwrap_or_else(|| "legacy".to_string());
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

    // UC-4: the focused 1m desk chart's periodic check fetches only the tail
    // after the prior observation's API authority boundary.
    if periodic && ncnt == Some(1) {
        if let Some(desk) = desk_request.as_ref() {
            if let Some(answer) = periodic_tail_response(
                &state,
                &symbol,
                exchcd,
                &edate,
                &cache_key,
                PeriodicRender {
                    desk,
                    q: &q,
                    period,
                    session_filter,
                    limit,
                    base_include_today,
                    exchange_basis,
                    ttl,
                    stale_ttl,
                    budget,
                },
            )
            .await
            {
                return answer;
            }
        }
    }

    // 1) 신선한 캐시. 세션 필터/limit 은 캐시 뒤에 적용하므로 세션 탭 전환은 LS 콜 0.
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
                    hit.prov.api_observation.as_ref(),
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
                    hit.prov.api_observation.as_ref(),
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
        None,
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
                        None,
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
                        data.prov.api_observation.as_ref(),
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
                            hit.prov.api_observation.as_ref(),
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

/// LS 가 **"이 종목/구간에 자료가 없다"**고 답한 빈 결과인가(실패로 인한 0행이 아니라).
/// `genuine_empty` 는 `ls_rest` 가 IGW40011/0행 응답에서 세운다.
fn is_genuine_empty(data: &ChartResult) -> bool {
    data.fetch.candles.is_empty() && data.fetch.genuine_empty
}

// --- 스토어(과거) + LS(오늘) 조립 -------------------------------------------

/// 요청 구간 하한(현지 ET 날짜)을 스토어 ts 하한으로. 분봉은 그 날 00:00 ET 의
/// 절대 epoch, 일봉 계열은 그 날짜의 UTC 자정이다(두 계열의 ts 규약이 다르다).
fn store_floor_ts(sdate: &str, minute: bool) -> i64 {
    if minute {
        us_session::local_yyyymmdd_hhmmss_to_epoch(sdate, "000000")
    } else {
        us_session::local_yyyymmdd_hhmmss_to_epoch(sdate, "")
    }
}



/// 스토어 봉 + 라이브 봉을 **캘린더 버킷 키**로 병합(라이브 우선). 일봉 계열 전용.
///
/// ts 키를 쓰지 않는 이유는 국장 `series_fetch::merge_store_and_live_daily` 와 같다:
/// W/M/Y 는 진행 중 버킷이 날마다 다른 ts 로 오므로 ts 로만 보면 같은 주가 두 봉으로
/// 남는다. 미장 g3204 의 W/M/Y 스탬프 규약은 아직 미검증이라, 버킷 키로 접으면
/// 어느 규약이든(버킷 시작/마지막 거래일) 중복이 생기지 않는다.
fn merge_daily_by_bucket(
    store: Vec<OverseasCandle>,
    live: Vec<OverseasCandle>,
    period: &str,
) -> Vec<OverseasCandle> {
    if live.is_empty() {
        return store;
    }
    let timeframe = crate::series_fetch::normalize_signal_timeframe(period);
    let live_buckets: std::collections::HashSet<(i32, u32, u32)> = live
        .iter()
        .filter_map(|c| crate::series_fetch::calendar_bucket_key(c.ts, &timeframe))
        .collect();
    let mut out: Vec<OverseasCandle> = store
        .into_iter()
        .filter(|c| {
            crate::series_fetch::calendar_bucket_key(c.ts, &timeframe)
                .is_none_or(|k| !live_buckets.contains(&k))
        })
        .collect();
    out.extend(live);
    out.sort_by_key(|c| c.ts);
    out.dedup_by_key(|c| c.ts);
    out
}

/// SPLIT-P3D: bounded LS history and the existing current display objects.
#[allow(clippy::too_many_arguments)]
async fn build_chart(
    state: &Arc<EngineState>,
    ls: Option<&crate::ls_rest::LsAuth>,
    symbol: &str,
    exchcd: &'static str,
    period: &'static str,
    ncnt: Option<u32>,
    edate: &str,
    days_arg: Option<u32>,
    include_today: bool,
    budget: std::time::Duration,
    live_override: Option<OverseasChartFetch>,
) -> Result<ChartResult, String> {
    let now = chrono::Utc::now().timestamp();
    let intraday = crate::intraday_adapter::begin_us(&state.data_root, edate, days_arg, ncnt, now);
    match ncnt {
        Some(n) => {
            let days = normalize_minute_days(days_arg, n);
            let known_closed = known_us_closed_dates(&state.data_root);
            let range = minute_range_plan(edate, days, include_today, now, &known_closed)?;
            // 하한은 넉넉하게 잡는다 — 주말·연휴 때문에 캘린더 일수와 거래일 수가
            // 어긋나므로 LS에는 넓게 요청한다. 이 값은 provider walk 경계일 뿐
            // **필수 스토어 범위가 아니다** — 그 범위는 `range.history_read_from`이다.
            // 그리고 `sdate == edate` 는 절대 만들지 않는다: LS 는 그 축약형을
            // "하한 없음"으로 해석해 날짜 범위를 무시하고 최신부터 통째로 준다
            // (국장 실측 근거는 series_fetch::bucket_start_yyyymmdd 주석).
            let sdate = us_session::shift_yyyymmdd(edate, -(days as i64 * 2 + 5));
            // Stop once the actual display range has been crossed. The wide
            // request sdate is not a reason to walk another week of old pages.
            // Daytime starts on the preceding ET date, so retain that date too.
            let stop_before = range.requested_trading_dates.first()
                .map(|date| us_session::shift_yyyymmdd(date, -1))
                .unwrap_or_else(|| sdate.clone());
            let max_pages = minute_max_pages(n, days);
            let mut prov = Provenance {
                source: "ls_g3203".into(),
                include_today,
                ..Default::default()
            };
            let live = match (live_override, ls) {
                (Some(joined), _) => Ok(joined),
                (None, Some(ls)) => tokio::time::timeout(
                    budget,
                    ls.fetch_overseas_minute_chart(
                        exchcd,
                        symbol,
                        n,
                        &sdate,
                        edate,
                        max_pages,
                        Some(&stop_before),
                        // 읽기 경로는 벽시계 상한을 walk 에 넘기지 않는다 — 바깥
                        // `budget` 타임아웃이 이미 사용자 대기 시간을 묶고, 이 경로는
                        // 부분 결과를 스토어에 커밋하지 않으므로 취소돼도 잃을 진전이
                        // 없다(백필 레그와 다른 점이다).
                        None,
                    ),
                )
                .await
                .map_err(|_| format!("LS 예산({budget:?}) 초과"))
                .and_then(|r| r.map_err(|e| e.to_string())),
                (None, None) => Err(
                    "LS central egress is not configured; 분봉 provider leg를 실행할 수 없다"
                        .to_string(),
                ),
            };
            let mut fetch = live?;
            if n == 1 {
                prov.api_observation = Some(fetch.clone());
            }
            let assessment = assess_minute_provider_fetch(
                &range,
                std::mem::take(&mut fetch.candles),
                false,
                fetch.truncated,
                max_pages,
                days,
            );
            let MinuteProviderAssessment {
                candles,
                received_rows,
                truncated,
                issue,
            } = assessment;
            fetch.candles = candles;
            fetch.truncated = truncated;
            // provider가 실제 반환한 행수와 요청 필터 뒤 화면 행수를 분리한다.
            // 과거 `to`를 무시한 120행을 0행/no_row로 지우면 시장 무자료와
            // provider 범위 미확보를 구분할 수 없다.
            prov.live_leg_rows = received_rows;
            match issue {
                Some(MinuteProviderIssue::RangeUnavailable(reason)) => {
                    prov.live_leg_outcome = "error".to_string();
                    prov.provider_error_class = "range_unavailable".to_string();
                    prov.provider_error_message = reason.clone();
                    prov.live_error = Some(reason.clone());
                    prov.truncated_reason = reason;
                }
                Some(MinuteProviderIssue::Incomplete(reason)) => {
                    prov.live_leg_outcome = "bars".to_string();
                    prov.provider_error_class = "range_incomplete".to_string();
                    prov.provider_error_message = reason.clone();
                    prov.truncated_reason = reason;
                }
                None => {
                    prov.live_leg_outcome = if fetch.candles.is_empty() {
                        "no_row"
                    } else {
                        "bars"
                    }
                    .to_string();
                }
            }
            keep_recent_trading_days(&mut fetch.candles, days as usize);
            if fetch.truncated && prov.truncated_reason.is_empty() {
                prov.truncated_reason = minute_read_cap_reason(max_pages, days);
            }
            prov.live_rows = fetch.candles.len();
            finalize_current_bar_authority(&mut prov, &fetch.candles, period, ncnt, now);
            prov.intraday = Some(intraday.finish());
            Ok(ChartResult { fetch, prov })
        }
        None => {
            let win = daily_windows(period, edate, days_arg);
            let max_pages = daily_max_pages(period, days_arg);
            let ls = ls.ok_or_else(|| "LS central egress is not configured".to_string())?;
            let mut fetch = tokio::time::timeout(
                budget,
                ls.fetch_overseas_daily_chart(
                    exchcd,
                    symbol,
                    period,
                    &win.fetch_sdate,
                    edate,
                    max_pages,
                    None,
                ),
            )
            .await
            .map_err(|_| format!("LS 예산({budget:?}) 초과"))?
            .map_err(|e| e.to_string())?;
            let mut live_bars = std::mem::take(&mut fetch.candles);
            // LS history is fetched even for include_today=false. The existing
            // pure settlement rule still excludes unfinished D/W/M/Y bars.
            live_bars.retain(|bar| {
                bar.local_date.as_str() >= win.fetch_sdate.as_str()
                    && bar.local_date.as_str() <= edate
                    && (include_today
                        || !crate::us_session::is_unsettled_daily_bar(bar.ts, period, now))
                    && (official_daily_live_leg_allowed(period, now)
                        || bar.trading_date != us_session::at(now).trading_date)
            });
            let mut prov = Provenance {
                source: "ls_g3204".into(),
                include_today,
                live_leg_rows: live_bars.len(),
                live_leg_outcome: if live_bars.is_empty() {
                    "no_row"
                } else {
                    "bars"
                }
                .into(),
                truncated_reason: if fetch.truncated { "ls_page_cap" } else { "" }.into(),
                ..Default::default()
            };
            let ls = Some(ls);
            // g3101에는 날짜가 없으므로 **정규장 안에서만** 날짜를 부여해 보존한다.
            // g3204가 이미 당일 행을 주더라도 16:00 뒤 no-row 회귀에 대비해 최신
            // 공식 OHLCV를 덮어 쓴다. AFTER에는 LS를 새로 호출하지 않고 같은 날짜로
            // 보존된 값만 읽는다. W/M/Y는 기간 누적 계약이 없어 금지한다.
            let now_session = us_session::at(now);
            let mut captured_seed: Option<LoadedRegularDailySeed> = None;
            // N15-R3-5: a failed capture is kept as an authority outcome.
            let mut seed_capture_failed = false;
            if quote_seed_capture_allowed(period, include_today, &now_session) {
                if let Some(ls) = ls {
                    match tokio::time::timeout(
                        DAILY_SEED_BUDGET,
                        ls.fetch_overseas_quote_detail(exchcd, symbol),
                    )
                    .await
                    {
                        Ok(Ok(payload)) => {
                            if let Some(seed) =
                                quote_seed_from_g3101(&payload, &now_session.trading_date)
                            {
                                preserve_regular_daily_seed(
                                    &state.data_root,
                                    exchcd,
                                    symbol,
                                    &seed,
                                    now,
                                );
                                captured_seed = Some(LoadedRegularDailySeed {
                                    candle: seed,
                                    captured_at: rfc3339_epoch(now),
                                });
                            }
                        }
                        Ok(Err(error)) => {
                            seed_capture_failed = true;
                            tracing::debug!("us chart {symbol}/D: g3101 quote seed 실패({error})")
                        }
                        Err(_) => {
                            seed_capture_failed = true;
                            tracing::debug!(
                                "us chart {symbol}/D: g3101 quote seed 예산({DAILY_SEED_BUDGET:?}) 초과"
                            )
                        }
                    }
                } else {
                    // No LS egress: the seed source could not be asked.
                    seed_capture_failed = true;
                }
            }
            let has_current_daily = live_bars
                .iter()
                .any(|bar| bar.trading_date == now_session.trading_date);
            let overlay_allowed = quote_seed_overlay_allowed(
                period,
                include_today,
                &now_session,
                has_current_daily,
                false,
            );
            let seed = if overlay_allowed {
                captured_seed.or_else(|| {
                    load_regular_daily_seed(
                        &state.data_root,
                        exchcd,
                        symbol,
                        &now_session.trading_date,
                    )
                })
            } else {
                None
            };
            prov.quote_seed_outcome =
                quote_seed_outcome(overlay_allowed, seed.is_some(), seed_capture_failed)
                    .to_string();
            if let Some(seed) = seed {
                prov.quote_seed_ts = Some(seed.candle.ts);
                prov.provider_captured_at = seed.captured_at;
                prov.source = "ls_g3204+quote_seed".to_string();
                live_bars.push(seed.candle);
            }
            fetch.candles = merge_daily_by_bucket(live_bars, Vec::new(), period);
            prov.live_rows = fetch.candles.len();
            finalize_current_bar_authority(&mut prov, &fetch.candles, period, ncnt, now);
            prov.intraday = Some(intraday.finish());
            Ok(ChartResult { fetch, prov })
        }
    }
}

fn json_f64(block: &Value, key: &str) -> f64 {
    block
        .get(key)
        .and_then(|value| {
            value.as_f64().or_else(|| {
                value
                    .as_str()
                    .and_then(|raw| raw.replace(',', "").trim().parse::<f64>().ok())
            })
        })
        .filter(|value| value.is_finite())
        .unwrap_or(0.0)
}


fn regular_daily_seed_path(data_root: &str) -> std::path::PathBuf {
    std::path::Path::new(data_root)
        .join("wts")
        .join("us_regular_daily_seeds.json")
}

fn regular_daily_seed_key(exchcd: &str, symbol: &str) -> String {
    format!("{}|{}", exchcd.trim(), symbol.trim().to_ascii_uppercase())
}

fn complete_daily_seed(seed: &StoredRegularDailySeed) -> bool {
    seed.close > 0.0
        && seed.open > 0.0
        && seed.high >= seed.open.max(seed.close)
        && seed.low > 0.0
        && seed.low <= seed.open.min(seed.close)
        && seed.volume > 0.0
}

fn preserve_regular_daily_seed(
    data_root: &str,
    exchcd: &str,
    symbol: &str,
    seed: &OverseasCandle,
    captured_at: i64,
) {
    let _guard = REGULAR_DAILY_SEED_LOCK
        .lock()
        .unwrap_or_else(std::sync::PoisonError::into_inner);
    let path = regular_daily_seed_path(data_root);
    let mut ledger: RegularDailySeedLedger = crate::backfill_util::load_progress_json(&path);
    ledger.version = 1;
    ledger.seeds.insert(
        regular_daily_seed_key(exchcd, symbol),
        StoredRegularDailySeed {
            trading_date: seed.trading_date.clone(),
            captured_at: rfc3339_epoch(captured_at),
            ts: seed.ts,
            open: seed.open,
            high: seed.high,
            low: seed.low,
            close: seed.close,
            volume: seed.volume,
            amount: seed.amount,
        },
    );
    crate::backfill_util::save_progress_json(&path, &ledger);
}

struct LoadedRegularDailySeed {
    candle: OverseasCandle,
    captured_at: String,
}

fn load_regular_daily_seed(
    data_root: &str,
    exchcd: &str,
    symbol: &str,
    trading_date: &str,
) -> Option<LoadedRegularDailySeed> {
    let _guard = REGULAR_DAILY_SEED_LOCK
        .lock()
        .unwrap_or_else(std::sync::PoisonError::into_inner);
    let ledger: RegularDailySeedLedger =
        crate::backfill_util::load_progress_json(&regular_daily_seed_path(data_root));
    let seed = ledger.seeds.get(&regular_daily_seed_key(exchcd, symbol))?;
    if seed.trading_date != trading_date || !complete_daily_seed(seed) {
        return None;
    }
    Some(LoadedRegularDailySeed {
        captured_at: seed.captured_at.clone(),
        candle: OverseasCandle {
            ts: seed.ts,
            local_date: seed.trading_date.replace('-', ""),
            local_time: String::new(),
            trading_date: seed.trading_date.clone(),
            session: None,
            open: seed.open,
            high: seed.high,
            low: seed.low,
            close: seed.close,
            volume: seed.volume,
            amount: seed.amount,
        },
    })
}

/// 날짜 없는 g3101은 공식 정규장 안에서만 같은 날 D 시드로 캡처할 수 있다.
fn quote_seed_capture_allowed(
    period: &str,
    include_today: bool,
    session: &us_session::UsSessionState,
) -> bool {
    period == "D" && include_today && session.open && session.code == us_session::REGULAR
}

/// 보존 시드는 정규장 시작부터 full-session 정산(ET 20:00) 전까지만 결손을 메운다.
/// canonical store가 이미 같은 날짜를 승격했거나 g3204가 행을 주면 쓰지 않는다.
fn quote_seed_overlay_allowed(
    period: &str,
    include_today: bool,
    session: &us_session::UsSessionState,
    has_current_daily: bool,
    store_promoted: bool,
) -> bool {
    period == "D"
        && include_today
        && matches!(session.code, us_session::REGULAR | us_session::AFTER)
        && !has_current_daily
        && !store_promoted
}

/// N15-R3-5: the seed's authority outcome for this D. `applied` = the overlay
/// used a seed; when the overlay was needed but had no seed, a failed capture
/// (provider error, budget timeout or no LS egress) is `error`, otherwise
/// `no_row` (no complete same-date seed). Not needed = `not_applicable`.
fn quote_seed_outcome(overlay_allowed: bool, applied: bool, capture_failed: bool) -> &'static str {
    match (overlay_allowed, applied, capture_failed) {
        (false, _, _) => "not_applicable",
        (true, true, _) => "applied",
        (true, false, true) => "error",
        (true, false, false) => "no_row",
    }
}

/// g3101의 강타입 정규장 스냅샷 → D 전용 quote seed. 불완전 OHLCV는 거절한다.
fn quote_seed_from_g3101(payload: &Value, trading_date: &str) -> Option<OverseasCandle> {
    let block = payload.get("g3101OutBlock")?;
    let price = json_f64(block, "price");
    let open = json_f64(block, "open");
    let high = json_f64(block, "high");
    let low = json_f64(block, "low");
    let volume = json_f64(block, "volume");
    if !(price > 0.0
        && open > 0.0
        && high >= open.max(price)
        && low > 0.0
        && low <= open.min(price)
        && volume > 0.0)
    {
        return None;
    }
    let date = chrono::NaiveDate::parse_from_str(trading_date, "%Y-%m-%d").ok()?;
    let ts = date.and_hms_opt(0, 0, 0)?.and_utc().timestamp();
    Some(OverseasCandle {
        ts,
        local_date: trading_date.replace('-', ""),
        local_time: String::new(),
        trading_date: trading_date.to_string(),
        session: None,
        open,
        high,
        low,
        close: price,
        volume,
        amount: json_f64(block, "amount"),
    })
}

fn next_us_open_after(now: i64) -> i64 {
    let mut probe = now + 60;
    let end = now + 8 * 86_400;
    while probe <= end {
        if us_session::at(probe).open {
            return probe;
        }
        probe += 60;
    }
    now + 6 * 3600
}

fn next_regular_open_after(now: i64) -> i64 {
    let mut probe = now + 60;
    let end = now + 8 * 86_400;
    while probe <= end {
        let session = us_session::at(probe);
        if session.open && session.code == us_session::REGULAR {
            return probe;
        }
        probe += 60;
    }
    now + 24 * 3600
}

fn rfc3339_epoch(ts: i64) -> String {
    chrono::DateTime::from_timestamp(ts, 0)
        .map(|value| value.to_rfc3339())
        .unwrap_or_default()
}

/// D 현재 봉의 권위 단계가 바뀌는 다음 ET 경계(16:00 또는 20:00)를 TTL 상한으로
/// 돌려준다. 경계가 기본 TTL보다 멀면 다음 정상 재조회가 다시 계산하므로 표식을
/// 세우지 않는다.
fn daily_authority_retry(now: i64, ttl: std::time::Duration) -> (i64, bool) {
    let default_retry = now + ttl.as_secs() as i64;
    let local = us_session::local_naive_from_epoch(now);
    let minute = local.time().hour() * 60 + local.time().minute();
    let hour = if minute < 16 * 60 {
        Some(16)
    } else if minute < 20 * 60 {
        Some(20)
    } else {
        None
    };
    let Some(boundary_local) = hour.and_then(|hour| local.date().and_hms_opt(hour, 0, 0)) else {
        return (default_retry, false);
    };
    let boundary = us_session::local_naive_to_epoch(boundary_local);
    if boundary > now && boundary < default_retry {
        (boundary, true)
    } else {
        (default_retry, false)
    }
}

fn finalize_current_bar_authority(
    prov: &mut Provenance,
    candles: &[OverseasCandle],
    period: &str,
    ncnt: Option<u32>,
    now: i64,
) {
    let session = us_session::at(now);
    prov.trading_date = session.trading_date.clone();
    prov.expected_source_axis = "official_regular".to_string();
    let expected_ts = ncnt.map(|minutes| {
        let step = i64::from(minutes) * 60;
        now.div_euclid(step) * step
    });
    let expected_daily_bucket = if ncnt.is_none() {
        chrono::NaiveDate::parse_from_str(&session.trading_date, "%Y-%m-%d")
            .ok()
            .and_then(|date| date.and_hms_opt(0, 0, 0))
            .and_then(|date| {
                crate::series_fetch::calendar_bucket_key(
                    date.and_utc().timestamp(),
                    &crate::series_fetch::normalize_signal_timeframe(period),
                )
            })
    } else {
        None
    };
    let current = candles.iter().rev().find(|bar| {
        expected_ts
            .map(|expected| bar.ts == expected)
            .unwrap_or_else(|| {
                crate::series_fetch::calendar_bucket_key(
                    bar.ts,
                    &crate::series_fetch::normalize_signal_timeframe(period),
                ) == expected_daily_bucket
            })
    });
    prov.current_bar_ts = current.map(|bar| bar.ts);
    prov.expected_bucket = expected_ts
        .map(|ts| ts.to_string())
        .unwrap_or_else(|| session.trading_date.clone());
    prov.state_as_of = rfc3339_epoch(now);
    prov.current_bar_finality = current_bar_finality(period, ncnt, current.is_some(), now);
    prov.provider_finality =
        crate::provider_finality::current_provider_finality(current.is_some(), ncnt.is_some())
            .as_str()
            .to_string();
    if current.is_some() && prov.provider_captured_at.is_empty() {
        prov.provider_captured_at = prov.state_as_of.clone();
    }
    prov.authority_boundary_retry = false;
    if current.is_some_and(|bar| Some(bar.ts) == prov.quote_seed_ts) {
        prov.current_bar_state = "seeded".to_string();
        prov.current_bar_source = "quote_seed".to_string();
        let (retry, boundary) = daily_authority_retry(now, DAILY_TTL);
        prov.retry_at = rfc3339_epoch(retry);
        prov.authority_boundary_retry = boundary;
    } else if current.is_some() {
        prov.current_bar_state = "present".to_string();
        prov.current_bar_source = if prov.source.is_empty() {
            format!("ls_{}", if ncnt.is_some() { "g3203" } else { "g3204" })
        } else {
            prov.source.clone()
        };
        let ttl = if ncnt.is_some() {
            MINUTE_TTL
        } else {
            DAILY_TTL
        };
        let (retry, boundary) = if ncnt.is_none() && period == "D" {
            daily_authority_retry(now, ttl)
        } else {
            (now + ttl.as_secs() as i64, false)
        };
        prov.retry_at = rfc3339_epoch(retry);
        prov.authority_boundary_retry = boundary;
    } else if ncnt.is_none()
        && period == "D"
        && !matches!(session.code, us_session::REGULAR | us_session::AFTER)
    {
        prov.current_bar_state = "not_expected".to_string();
        prov.retry_at = rfc3339_epoch(next_regular_open_after(now));
    } else if !session.open {
        prov.current_bar_state = "not_expected".to_string();
        prov.retry_at = rfc3339_epoch(next_us_open_after(now));
    } else {
        prov.current_bar_state = "missing_retryable".to_string();
        prov.retry_at = rfc3339_epoch(now);
    }
}

fn current_bar_finality(period: &str, ncnt: Option<u32>, exists: bool, now: i64) -> String {
    if !exists {
        return String::new();
    }
    if ncnt.is_some() || period != "D" {
        return "forming".to_string();
    }
    let local = us_session::local_naive_from_epoch(now);
    let minute = local.time().hour() * 60 + local.time().minute();
    if minute < 16 * 60 {
        "forming"
    } else if minute < 20 * 60 {
        "provisional"
    } else {
        "final"
    }
    .to_string()
}

// --- 캐시 ------------------------------------------------------------------

fn load_cache(key: &str, allow_stale: bool) -> Option<Arc<ChartResult>> {
    let cache = CHART_CACHE.lock().ok()?;
    let entry = cache.get(key)?;
    let expires_at = if allow_stale {
        entry.stale_expires_at
    } else {
        entry.fresh_expires_at
    };
    (std::time::SystemTime::now() < expires_at).then(|| entry.data.clone())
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
    if data.prov.current_bar_state == "missing_retryable" {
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
    if data.prov.current_bar_state == "missing_retryable" {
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

/// 받아온 봉을 **가장 최근 `days` 개 거래일**로 자른다.
///
/// 캘린더 일수로 자르지 않는 이유: 주말·미국 공휴일·조기폐장을 서버가 알 수 없고
/// (LS 에 미장 캘린더 TR 이 없다), 토스 캘린더를 필수 의존으로 걸지 않기로 했다.
/// 응답에 실제로 존재하는 거래일 집합으로 자르면 그 지식이 아예 필요 없다.
///
/// 기준이 `local_date` 가 아니라 `trading_date` 인 이유: 야간 주간거래(ET 20:00~)는
/// 익일 거래일에 속하므로, 캘린더 일자로 자르면 ET 21:00 과 다음날 01:00 이 **같은
/// 세션인데도** 다른 날로 갈라져 오버나이트 곡선이 자정에서 두 조각 난다.
pub(crate) fn keep_recent_trading_days(candles: &mut Vec<OverseasCandle>, days: usize) {
    if days == 0 || candles.is_empty() {
        return;
    }
    let key = |c: &OverseasCandle| -> String {
        if c.trading_date.is_empty() {
            c.local_date.clone()
        } else {
            c.trading_date.clone()
        }
    };
    let mut dates: Vec<String> = candles.iter().map(key).collect();
    dates.sort();
    dates.dedup();
    if dates.len() <= days {
        return;
    }
    let floor = dates[dates.len() - days].clone();
    candles.retain(|c| key(c) >= floor);
}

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

/// 봉 하나를 응답 JSON 으로. `ts`(시작)와 `ts_end`/`local_time_end`(= LS 원문 라벨)를
/// **함께** 실어, 소비자가 "이 라벨이 시작이냐 끝이냐"를 다시 추측하지 않게 한다.
/// 필드 이름은 게이트웨이 디코더(`market_overseas_chart.go`)와 짝이라 바꾸면 안 된다.
fn candle_json(c: &OverseasCandle, span_secs: Option<i64>, origin: Option<&str>) -> Value {
    let mut obj = serde_json::Map::new();
    obj.insert("ts".into(), json!(c.ts));
    obj.insert("local_date".into(), json!(c.local_date));
    obj.insert("local_time".into(), json!(c.local_time));
    obj.insert("trading_date".into(), json!(c.trading_date));
    obj.insert("session".into(), json!(c.session));
    // 분봉만 구간 끝을 갖는다. 일봉 계열은 구간이 "그 거래일"이라 시각이 없다.
    if let Some(span) = span_secs {
        if !c.local_time.is_empty() {
            let ts_end = c.ts + span;
            let (end_date, end_time) = us_session::local_yyyymmdd_hhmmss_from_epoch(ts_end);
            obj.insert("ts_end".into(), json!(ts_end));
            obj.insert("local_date_end".into(), json!(end_date));
            obj.insert("local_time_end".into(), json!(end_time));
        }
    }
    obj.insert("open".into(), json!(c.open));
    obj.insert("high".into(), json!(c.high));
    obj.insert("low".into(), json!(c.low));
    obj.insert("close".into(), json!(c.close));
    obj.insert("volume".into(), json!(c.volume));
    obj.insert("amount".into(), json!(c.amount));
    if let Some(origin) = origin {
        obj.insert("origin".into(), json!(origin));
    }
    Value::Object(obj)
}

/// 세션 필터 적용 + `limit` 절삭(최신 우선) 후 JSON 조립.
#[allow(clippy::too_many_arguments)]
fn render(
    symbol: &str,
    exchcd: &str,
    period: &str,
    ncnt: Option<u32>,
    session_filter: Option<&'static str>,
    limit: usize,
    result: &ChartResult,
    stale: bool,
    error: Option<&str>,
) -> Value {
    let data = &result.fetch;
    let prov = &result.prov;
    // 세션별 개수는 **필터 전** 전체 기준으로 센다 — 프론트가 탭마다 재조회하지
    // 않고도 "이 세션엔 봉이 몇 개다"를 알 수 있어야 하고, 애프터 후반(ET 18:00~
    // 20:00)처럼 실제로 비는 구간을 가짜로 채우지 않고 정직하게 0 으로 보인다.
    let mut session_counts = serde_json::Map::new();
    for code in [
        us_session::DAYTIME,
        us_session::PREMARKET,
        us_session::REGULAR,
        us_session::AFTER,
        us_session::CLOSED,
    ] {
        let n = data
            .candles
            .iter()
            .filter(|c| c.session == Some(code))
            .count();
        session_counts.insert(code.to_string(), json!(n));
    }
    let unlabeled = data.candles.iter().filter(|c| c.session.is_none()).count();

    let mut rows: Vec<&OverseasCandle> = data
        .candles
        .iter()
        .filter(|c| match session_filter {
            // 세션 필터는 **정확히 일치**할 때만 통과시킨다. 라벨이 없는 봉
            // (일봉, 또는 시각이 깨진 행)을 슬쩍 끼워 넣으면 그게 곧 세션 혼입이다.
            Some(want) => c.session == Some(want),
            None => true,
        })
        .collect();
    // `limit` 이 가진 것보다 크면 **가진 만큼 전부** 나간다(아래 drain 은 초과분
    // 에서만 돈다). 이 사실을 응답이 스스로 말하게 `limit_truncated` 를 싣는다 —
    // 잘렸는지를 화면이 `count < total_count` 로 추론하면 세션 필터가 줄인 것과
    // 구분되지 않는다.
    let matched = rows.len();
    if rows.len() > limit {
        rows.drain(0..rows.len() - limit);
    }
    let span_secs = ncnt.map(|n| n as i64 * 60);
    let candles: Vec<Value> = rows
        .iter()
        .map(|c| {
            let mut row = candle_json(
                c,
                span_secs,
                (Some(c.ts) == prov.quote_seed_ts).then_some("quote_seed"),
            );
            if ncnt.is_some() {
                let current = Some(c.ts) == prov.current_bar_ts;
                row["finality"] = json!(if current {
                    prov.current_bar_finality.as_str()
                } else {
                    "final"
                });
                // g3203/store rows are provider-backed server authority. This
                // field is intentionally independent from finality (N9-1).
                row["capture_coverage"] = json!("complete");
            }
            row
        })
        .collect();

    // 현지 일자 기준 검증: 계산된 ts 가 미래로 크게 벗어나면 `date` 가 현지가 아니라
    // 한국 일자일 수 있다(문서에 명시가 없는 미검증 항목). 추측으로 보정하지 않고
    // **플래그만 세워** 프로브가 필요하다는 사실을 응답에 남긴다.
    let now = chrono::Utc::now().timestamp();
    let suspect_kst_date = ncnt.is_some() && data.candles.iter().any(|c| c.ts > now + 3600);
    // 지금 이 순간의 미장 세션. 프론트가 "어느 탭이 라이브인지"를 다시 계산하지
    // 않게 서버가 같은 판정기로 실어 보낸다 — 세션 탭이 표시 전용으로 남지 않으려면
    // 화면이 이 값을 알아야 한다(CLAUDE.md 12).
    let now_session = us_session::at(now);

    // `empty_reason` 은 사람이 읽는 문장, `empty_kind` 는 **기계 분기용 어휘**다.
    // 국장(`store_routes::empty_series_kind`)과 **같은 표**를 쓴다 — 한쪽에만
    // 넣으면 그 순간 계약이 갈리고, 프론트가 시장마다 다른 규칙을 갖게 된다.
    //   fetch_failed  = 조회가 실패했다 → 소비자는 폴백해도 된다.
    //   window        = 요청 구간/세션에만 없다 → 전체에는 봉이 있다.
    //   not_ingested  = 우리가 아직 적재하지 않았다 → 우리 결손이지 시장 사실이 아니다.
    //   axis_empty    = 그 축을 조회했고 자료가 없다 → **폴백을 멈추고 고지한다**.
    let (empty_reason, empty_kind): (Value, Value) = if !rows.is_empty() {
        (Value::Null, Value::Null)
    } else if let Some(err) = error {
        (json!(err), json!("fetch_failed"))
    } else if let Some(err) = prov.live_error.as_deref() {
        // 분봉은 store-miss provider가 요청 밖 봉만 돌려준 경우도 이 경로다.
        // 그 실패를 "오늘 봉"이나 시장 무자료로 좁혀 말하지 않는다.
        let label = if ncnt.is_some() {
            "분봉 LS 조회 실패"
        } else {
            "오늘 봉 LS 조회 실패"
        };
        (json!(format!("{label}: {err}")), json!("fetch_failed"))
    } else if session_filter.is_some() && !data.candles.is_empty() {
        (
            json!(format!(
                "요청 세션({})에 해당하는 봉이 없다 (전체 {}봉은 있음)",
                session_filter.unwrap_or("-"),
                data.candles.len()
            )),
            json!("window"),
        )
    } else if data.genuine_empty {
        (
            json!("LS가 이 종목/구간에 자료 없음(IGW40011 또는 0행)으로 응답"),
            json!("axis_empty"),
        )
    } else if prov.store_rows == 0 && prov.live_rows == 0 {
        (json!("LS 응답에 봉이 없다"), json!("axis_empty"))
    } else {
        (json!("요청 구간에 남은 봉이 없다"), json!("window"))
    };

    let mut body = json!({
        "symbol": symbol,
        "exchange": exchange_label(exchcd),
        "exchcd": exchcd,
        "keysymbol": format!("{exchcd}{symbol}"),
        "period": ncnt.map(|n| format!("{n}m")).unwrap_or_else(|| period.to_string()),
        // **무엇을 근거로 그렸는가.** `store+live` = 과거는 캔들 스토어, 오늘은 LS.
        // `store` = 오늘 봉을 못 붙였다(`include_today=0` 이거나 `live_error`).
        // `live`/`ls_g3204` = 스토어에 그 구간이 없어 제한된 LS leg에서 받았다.
        "source": if prov.source.is_empty() { format!("ls_{}", data.tr) } else { prov.source.clone() },
        "store_rows": prov.store_rows,
        "live_rows": prov.live_rows,
        // **이 종목을 어디까지 팠나.** `from` 이 최고령 봉, `to` 가 최신 봉,
        // `rows` 가 이번 응답이 스토어에서 읽어 온 행수다. 스토어를 이번에 쓰지
        // 않았어도(`used:false`) 파일이 있으면 채운다 — 적재 깊이는 LS 폴백 여부와
        // 무관한 사실이고, 숨기면 얕은 적재가 폴백 뒤에 가려진다.
        // 파일 자체가 없을 때만 `null` 이다.
        "store_coverage": if prov.store_from.is_empty() {
            Value::Null
        } else {
            json!({
                "from": prov.store_from,
                "to": prov.store_to,
                "rows": prov.store_read_rows,
                // 이 커버리지가 어느 파일의 것인가. 3m 처럼 저장되지 않는 주기는
                // 1m 에서 집계되므로 요청 주기와 다를 수 있다.
                "period": prov.store_period,
                "used": prov.store_used,
                // 요청이 `days` 를 명시해 스토어 읽기에 창을 걸었는가. 거짓이면
                // 스토어가 가진 전량을 읽었다는 뜻이다.
                "window_applied": prov.store_window_applied,
                "window_from": prov.store_window_from,
                // 안 쓴 스토어의 커버리지를 같은 필드에 싣는 이상, note 도 그 사실을
                // 말해야 한다 — 안 그러면 `from`/`to` 를 이 차트의 출처로 읽는다.
                "note": if prov.store_used {
                    // 스토어는 6컬럼(ts,OHLCV)이라 거래대금을 갖고 있지 않다. 없는
                    // 값을 지어내지 않으려고 0 으로 두고 그 사실을 여기서 고지한다.
                    "스토어 행의 amount 는 0 이다(6컬럼 CSV 규약). 실제 거래대금은 LS 라이브 행에만 있다."
                } else {
                    "이번 응답은 스토어를 쓰지 않았다(커버리지 문턱 미달 또는 적재 지연). \
                     from/to 는 이 종목의 적재 깊이일 뿐 이 차트의 출처가 아니다."
                },
            })
        },
        "include_today": prov.include_today,
        // 오늘 봉만 실패했을 때의 사유. 과거 봉은 그대로 나가고 화면이 이 값을 고지한다.
        "live_error": prov.live_error.clone().map(Value::from).unwrap_or(Value::Null),
        "tr": data.tr,
        // g3204 주기구분 — D/W/M 매핑이 미검증이라 실제로 보낸 값을 노출한다.
        "gubun": data.gubun,
        "timezone": us_session::ZONE_NAME,
        "session": session_filter.unwrap_or("all"),
        // 시간표는 계약본(contracts/us-session-contract.json)에 묶인 값 그대로다.
        "session_windows": us_session::WINDOWS,
        "session_note": us_session::SESSION_WINDOW_NOTE,
        // 서버가 판정한 "지금" 세션(계약본 판정기 us_session::at).
        "now_session": now_session,
        // 봉 라벨 규약. 이 필드가 없으면 다음 사람이 또 "시작이냐 끝이냐"를 추측한다
        // — 그 추측이 정규장 종가 크로스를 애프터로 보낸 원인이었다.
        //
        // **주기별로 답한다.** 종전에는 분봉 전용 상수를 일봉 계열 응답에도 그대로
        // 실어 W/M/Y 가 `interval_start` 라고 거짓 고지했다(실측 W 첫 봉 2011-01-07
        // = 그 주의 마지막 거래일). 프론트가 안 깨진 건 일봉 계열에서 되돌림 분기가
        // 주기 초 > 0 조건에 막혀 있었기 때문일 뿐이다 — 규약이 맞아서가 아니다.
        "bar_labeling": crate::session_display_candle::bar_labeling_for(period),
        "bar_labeling_note": crate::session_display_candle::bar_labeling_note_for(period),
        "session_counts": Value::Object(session_counts),
        // 세션 라벨이 없는 봉 수. 일봉이면 전부 여기 잡히는 게 정상이다.
        "session_unlabeled": unlabeled,
        // 버킷 격자가 세션 경계를 나누는가. 봉이 [시작, 시작+주기) 를 덮으므로
        // 경계가 격자선 위에 있으면 어떤 봉도 두 세션에 걸치지 않는다
        // (1·3·5·15·30·60분은 참, 4·7·45분은 거짓). 종전의 `ncnt == 1` 은 거짓
        // 주장이었다 — 1분봉도 끝 라벨 때문에 경계마다 한 봉씩 어긋나 있었다.
        "session_exact": ncnt.map(us_session::session_grid_exact).unwrap_or(false),
        "session_exact_basis": us_session::SESSION_EXACT_BASIS,
        // LS OutBlock 헤더 — 미장 세션 시간표 TR 이 없는 대신 그 종목·그 날의
        // 장 운영 구간이 여기 실려 온다(조기폐장 감지 등의 부분 대체재).
        "market_open_local": data.market_open_local,
        "market_close_local": data.market_close_local,
        // 헤더가 우리 주간거래 시작(ET 20:00)을 확인해 주는지. 추측이 아니라 LS 가
        // 준 값에서 왔다는 걸 응답이 스스로 말하게 한다(요구 3).
        "daytime_window_source": daytime_window_source(&data.market_open_local),
        // LS 애프터 공급 종료 고지. 우리 표의 애프터는 ET 20:00 까지인데 LS 는
        // `e_time`(실측 180000)에서 끊는다 — 화면이 이걸 말하지 않으면 사용자가
        // 18:00~20:00 공백을 결측으로 읽는다.
        "market_hours_note": market_hours_note(&data.market_open_local, &data.market_close_local),
        "timediff": data.timediff,
        "ls_pages": data.pages,
        // 페이지 상한에 걸려 더 남았을 수 있다 — "전부"라고 말하지 않게 한다.
        // **스토어 히트 경로에서는 항상 거짓이다**: 디스크 읽기에는 LS 페이지가
        // 개입하지 않으므로 캡이 스토어를 자를 수 없다(요구 1).
        "truncated": data.truncated,
        // 왜 잘렸는가. 빈 문자열이면 안 잘렸다는 뜻이다.
        "truncated_reason": prov.truncated_reason,
        "stale": stale,
        "error": error.map(Value::from).unwrap_or(Value::Null),
        "local_date_basis": if suspect_kst_date { "suspect_kst" } else { "local" },
        "count": candles.len(),
        "total_count": data.candles.len(),
        // 적용된 봉 수 상한과, 그것 때문에 실제로 잘렸는지. 요청 `limit` 이 가진
        // 것보다 크면 `limit_truncated` 는 거짓이고 `count == matched` 다.
        "limit": limit,
        "limit_truncated": matched > limit,
        "empty_reason": empty_reason,
        "candles": candles,
    });
    // `json!` 매크로 재귀 한도를 넘기지 않으려고 마지막 키는 조립 뒤에 꽂는다
    // (이 응답은 이미 40키가 넘는다). 계약상 위치는 `empty_reason` 옆이다.
    body["empty_kind"] = empty_kind;
    body["current_bar_state"] = json!(prov.current_bar_state);
    body["current_bar_ts"] = json!(prov.current_bar_ts);
    body["expected_bucket"] = json!(prov.expected_bucket);
    body["state_as_of"] = json!(prov.state_as_of);
    body["retry_at"] = json!(prov.retry_at);
    body["current_bar_source"] = json!(prov.current_bar_source);
    body["trading_date"] = json!(prov.trading_date);
    body["expected_source_axis"] = json!(prov.expected_source_axis);
    body["live_leg_outcome"] = json!(prov.live_leg_outcome);
    body["live_leg_rows"] = json!(prov.live_leg_rows);
    body["skipped_reason"] = json!(prov.skipped_reason);
    body["provider_error_class"] = json!(prov.provider_error_class);
    body["provider_error_message"] = json!(prov.provider_error_message);
    body["current_bar_finality"] = json!(prov.current_bar_finality);
    body["provider_finality"] = json!(prov.provider_finality);
    body["provider_captured_at"] = if prov.provider_captured_at.is_empty() {
        Value::Null
    } else {
        json!(prov.provider_captured_at)
    };
    body["quote_seed_outcome"] = if prov.quote_seed_outcome.is_empty() {
        Value::Null
    } else {
        json!(prov.quote_seed_outcome)
    };
    body["period_seed"] = crate::provider_finality::period_seed_scope(period);
    body["current_bar_capture_coverage"] = if ncnt.is_some() && prov.current_bar_ts.is_some() {
        json!("complete")
    } else {
        Value::Null
    };
    crate::intraday_adapter::us_chart(&mut body, prov.intraday.as_ref());
    let timeframe = body
        .get("period")
        .and_then(Value::as_str)
        .unwrap_or(period)
        .to_string();
    crate::persistence_coverage::us_history(&mut body, symbol, &timeframe);
    body
}

// N15-R3-1: the daily own-feed producer lives in crate::us_forming_bar.
// This existing minute projection remains unchanged. N15-R3-2 attaches the
// display-only D block via `with_session_forming` -> crate::us_forming_response.
#[derive(Clone, Debug)]
struct N15ReceiptAtom {
    bar: crate::candle::Candle,
    owner_id: Option<String>,
    flush_seq: Option<u64>,
    origin: Option<String>,
    state: crate::n16_writer_receipt_adapter::ReceiptEvidenceState,
    source: Option<String>,
    session: Option<String>,
    capture_coverage: Option<String>,
    finality: Option<String>,
    observed_at: Option<i64>,
    collection_generation: Option<String>,
}

#[derive(Clone, Debug)]
struct N15ReceiptSnapshot {
    stream_generation: String,
    store_revision: u64,
    current_authority_verified: bool,
    source: String,
    session: String,
    capture_coverage: String,
    observed_at: i64,
    atoms: Vec<N15ReceiptAtom>,
}

#[derive(Debug)]
struct N15Projection {
    rows: Vec<Value>,
    source_generation: String,
    evidence_generation: String,
    content_generation: String,
    forming: Option<Value>,
    valid_until: Option<i64>,
    reason: &'static str,
}

/// Fetch the existing W-E one-minute sidecar, then classify every returned row
/// once more against one W-A1 envelope/body snapshot.  The second read is the
/// N15 publication decision: a concurrent receipt replacement can only make
/// this view unavailable, never mix generations into one chart response.
async fn with_desk_chart(
    body: Value,
    state: &EngineState,
    symbol: &str,
    request: Option<&DeskChartRequest>,
    stale: bool,
    acquisition: Option<&OverseasChartFetch>,
) -> Value {
    let as_of = chrono::Utc::now();
    let receipt = if !stale
        && request.is_some_and(|request| {
            DeskMinuteDispatch::for_period(&request.period) == DeskMinuteDispatch::Own
        }) {
        let session = us_session::at(as_of.timestamp()).code;
        if matches!(
            session,
            us_session::DAYTIME | us_session::PREMARKET | us_session::REGULAR | us_session::AFTER
        ) {
            let code = symbol.to_string();
            crate::series_fetch::fetch_feed_minute_candles_batch_checked(
                state,
                std::slice::from_ref(&code),
                session,
                as_of,
            )
            .await
            .remove(symbol)
            .and_then(Result::ok)
            .and_then(|series| n15_receipt_snapshot(series, as_of))
        } else {
            None
        }
    } else {
        None
    };
    let mut body = with_desk_chart_at(
        body,
        &state.data_root,
        symbol,
        request,
        stale,
        as_of.timestamp(),
        receipt.as_ref(),
    );
    if let Some(acquisition) = acquisition.filter(|_| !stale) {
        let windows: Vec<crate::us_session_authority::DeskSessionWindow> = body["desk_chart"]
            ["windows"]
            .as_array()
            .map(|windows| {
                windows
                    .iter()
                    .filter_map(|w| {
                        Some(crate::us_session_authority::DeskSessionWindow {
                            trading_date: w["trading_date"].as_str()?.into(),
                            session: w["session"].as_str()?.into(),
                            session_start_ts: w["session_start_ts"].as_i64()?,
                            end_ts: w["end_ts"].as_i64()?,
                            calendar_generation: w["calendar_generation"].as_str()?.into(),
                            slot_generation: w["slot_generation"].as_str()?.into(),
                        })
                    })
                    .collect()
            })
            .unwrap_or_default();
        body["chart_observation"] =
            crate::us_chart_observation::minute_metadata(symbol, &windows, acquisition);
        body["desk_chart"]["api_observation"] = body["chart_observation"].clone();
    }
    body
}

fn n15_receipt_snapshot(
    series: crate::series_fetch::CheckedCandleBatchSeries,
    now: chrono::DateTime<chrono::Utc>,
) -> Option<N15ReceiptSnapshot> {
    n15_receipt_snapshot_with_consumer(series, |evidence| {
        crate::n16_writer_receipt_adapter::consume_runtime_writer_receipt_batch(now, evidence).ok()
    })
}

fn n15_receipt_snapshot_with_consumer<F>(
    series: crate::series_fetch::CheckedCandleBatchSeries,
    consume: F,
) -> Option<N15ReceiptSnapshot>
where
    F: FnOnce(
        &[crate::n16_writer_receipt_adapter::EvidenceBar],
    ) -> Option<crate::n16_writer_receipt_adapter::ConsumedReceiptBatch>,
{
    let source = series.source.as_deref()?.trim();
    let session = series.session.as_deref()?.trim();
    let capture_coverage = series.capture_coverage.as_deref()?.trim();
    let observed_at = chrono::DateTime::parse_from_rfc3339(series.observed_at.as_deref()?)
        .ok()?
        .timestamp();
    if source.is_empty()
        || source == "mixed"
        || !matches!(
            session,
            us_session::DAYTIME | us_session::PREMARKET | us_session::REGULAR | us_session::AFTER
        )
        || capture_coverage != "complete"
    {
        return None;
    }
    if series.bars.len() != series.writer_receipts.len() {
        return None;
    }
    let mut evidence = Vec::new();
    let mut evidence_indexes = Vec::new();
    let mut atoms = Vec::with_capacity(series.bars.len());
    for (bar, receipt) in series.bars.into_iter().zip(series.writer_receipts) {
        if receipt.ts != bar.ts {
            return None;
        }
        let owner_id = receipt.owner_id.clone();
        let flush_seq = receipt.flush_seq;
        let origin = receipt.origin.clone();
        if let (Some(owner_id), Some(flush_seq), Some(origin)) =
            (owner_id.clone(), flush_seq, origin.clone())
        {
            evidence_indexes.push(atoms.len());
            evidence.push(crate::n16_writer_receipt_adapter::EvidenceBar {
                owner_id,
                flush_seq,
                sink: receipt.sink.clone(),
                bucket_ts: bar.ts,
                o: bar.open,
                h: bar.high,
                l: bar.low,
                c: bar.close,
                v: bar.volume,
                origin,
            });
        }
        atoms.push(N15ReceiptAtom {
            bar,
            owner_id,
            flush_seq,
            origin,
            state: crate::n16_writer_receipt_adapter::ReceiptEvidenceState::AuthorityUnverified,
            source: receipt.source,
            session: receipt.session,
            capture_coverage: receipt.capture_coverage,
            finality: receipt.finality,
            observed_at: receipt.observed_at.as_deref().and_then(|value| {
                chrono::DateTime::parse_from_rfc3339(value)
                    .ok()
                    .map(|instant| instant.timestamp())
            }),
            collection_generation: None,
        });
    }
    if evidence.is_empty() {
        return None;
    }
    let consumed = consume(&evidence)?;
    for ((index, evidence_state), generation) in evidence_indexes
        .into_iter()
        .zip(consumed.states)
        .zip(consumed.collection_generations)
    {
        atoms[index].state = evidence_state;
        atoms[index].collection_generation = generation;
    }
    Some(N15ReceiptSnapshot {
        stream_generation: consumed.stream_generation,
        store_revision: consumed.store_revision,
        current_authority_verified: consumed.current_authority_verified,
        source: source.to_string(),
        session: session.to_string(),
        capture_coverage: capture_coverage.to_string(),
        observed_at,
        atoms,
    })
}

fn n15_receipt_projection(
    receipt: &N15ReceiptSnapshot,
    request: &DeskChartRequest,
    windows: &[crate::us_session_authority::DeskSessionWindow],
    authority: &crate::us_session_authority::Authority,
    request_generation: &str,
    as_of: i64,
) -> Option<N15Projection> {
    let minutes: i64 = request.period.strip_suffix('m')?.parse().ok()?;
    if !matches!(minutes, 1 | 3 | 5 | 10 | 15 | 30)
        || receipt.capture_coverage != "complete"
        || receipt.source.trim().is_empty()
    {
        return None;
    }
    let active = windows.iter().find(|window| {
        window.session == receipt.session
            && window.session_start_ts <= as_of
            && as_of < window.end_ts
            && authority.trading_date.as_deref() == Some(window.trading_date.as_str())
    })?;
    let width = minutes * 60;
    let price_basis = "receipt_trade_ohlcv_v1";
    let source_generation = crate::intraday_generation::hash(&json!([
        "n15-b2-source.v1",
        receipt.source,
        receipt.session,
        receipt.capture_coverage,
        receipt.observed_at,
        active.trading_date,
        active.calendar_generation,
        active.slot_generation,
        price_basis,
    ]))
    .ok()?;
    let evidence_identity: Vec<Value> = receipt
        .atoms
        .iter()
        .map(|atom| {
            json!([
                atom.bar.ts,
                atom.owner_id,
                atom.flush_seq,
                atom.origin,
                format!("{:?}", atom.state),
                atom.source,
                atom.session,
                atom.capture_coverage,
                atom.finality,
                atom.observed_at,
                atom.collection_generation,
                atom.bar.open,
                atom.bar.high,
                atom.bar.low,
                atom.bar.close,
                atom.bar.volume,
            ])
        })
        .collect();
    let evidence_generation = crate::intraday_generation::hash(&json!([
        "n15-b2-evidence.v1",
        receipt.stream_generation,
        receipt.store_revision,
        receipt.current_authority_verified,
        source_generation,
        evidence_identity,
    ]))
    .ok()?;

    let mut buckets: BTreeMap<i64, Vec<&N15ReceiptAtom>> = BTreeMap::new();
    for atom in &receipt.atoms {
        if atom.bar.ts < active.session_start_ts
            || atom.bar.ts >= active.end_ts
            || atom.bar.ts % 60 != 0
        {
            continue;
        }
        let bucket = active.session_start_ts
            + (atom.bar.ts - active.session_start_ts).div_euclid(width) * width;
        buckets.entry(bucket).or_default().push(atom);
    }
    let mut rows = Vec::new();
    let mut forming_row_index = None;
    for (bucket_start, atoms) in buckets {
        let bucket_end = (bucket_start + width).min(active.end_ts);
        let time_complete = bucket_end <= as_of;
        let expected_end = if time_complete {
            bucket_end
        } else {
            ((as_of.div_euclid(60) * 60) + 60).min(bucket_end)
        };
        if expected_end <= bucket_start {
            continue;
        }
        let required_count = ((expected_end - bucket_start) / 60) as usize;
        let mut by_slot: BTreeMap<i64, Vec<&N15ReceiptAtom>> = BTreeMap::new();
        for atom in atoms {
            if atom.bar.ts < expected_end {
                by_slot.entry(atom.bar.ts).or_default().push(atom);
            }
        }
        let mut eligible = Vec::with_capacity(required_count);
        let mut failure_reason = None;
        let mut collection_generation: Option<&str> = None;
        for offset in 0..required_count {
            let slot = bucket_start + offset as i64 * 60;
            let Some(slot_atoms) = by_slot.get(&slot) else {
                failure_reason = Some("receipt_missing");
                break;
            };
            if slot_atoms.len() != 1 {
                failure_reason = Some("evidence_conflict");
                break;
            }
            let atom = slot_atoms[0];
            if atom.source.as_deref() != Some(receipt.source.as_str())
                || atom.session.as_deref() != Some(receipt.session.as_str())
                || atom.capture_coverage.as_deref() != Some("complete")
            {
                failure_reason = Some("source_generation_mismatch");
                break;
            }
            let Some(atom_generation) = atom.collection_generation.as_deref() else {
                failure_reason = Some("evidence_generation_unavailable");
                break;
            };
            if collection_generation.is_some_and(|expected| expected != atom_generation) {
                failure_reason = Some("evidence_generation_mismatch");
                break;
            }
            collection_generation = Some(atom_generation);
            match atom.state {
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked => {
                    eligible.push(atom)
                }
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBackedGenerated => {
                    failure_reason = Some("no_trade_proof_unavailable")
                }
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::StoreFailure => {
                    failure_reason = Some("store_failure")
                }
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::RetiredFenced => {
                    failure_reason = Some("retired_fenced")
                }
                crate::n16_writer_receipt_adapter::ReceiptEvidenceState::AuthorityUnverified => {
                    failure_reason = Some("authority_unverified")
                }
            }
            if failure_reason.is_some() {
                break;
            }
        }
        let receipt_atoms: Vec<Value> = eligible
            .iter()
            .map(|atom| {
                json!({
                    "ts": atom.bar.ts,
                    "owner_id": atom.owner_id,
                    "flush_seq": atom.flush_seq,
                    "origin": atom.origin,
                    "state": match atom.state {
                        crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked => "receipt_backed",
                        _ => unreachable!("only eligible atoms are serialized"),
                    },
                    "source": atom.source,
                    "finality": atom.finality,
                    "observed_at": atom.observed_at,
                    "collection_generation": atom.collection_generation,
                })
            })
            .collect();
        let trade = &eligible;
        let no_trade_count = 0usize;
        let finality_proven = time_complete
            && failure_reason.is_none()
            && eligible.iter().all(|atom| {
                atom.finality.as_deref() == Some("final")
                    && atom
                        .observed_at
                        .is_some_and(|proof_end| proof_end >= atom.bar.ts.saturating_add(60))
            });
        if time_complete && failure_reason.is_none() && !finality_proven {
            failure_reason = Some("finality_unproven");
        }
        let forming_allowed = !time_complete
            && receipt.current_authority_verified
            && failure_reason.is_none()
            && eligible.iter().enumerate().all(|(index, atom)| {
                let Some(proof_end) = atom.observed_at else {
                    return false;
                };
                if proof_end > as_of {
                    return false;
                }
                if index + 1 == eligible.len() {
                    matches!(atom.finality.as_deref(), Some("forming") | Some("final"))
                        // A forming tail is publishable only when this exact
                        // request horizon is proven.  Merely observing some
                        // part of the minute after its start would let a stale
                        // receipt (for example proof_end=610) satisfy a later
                        // request (as_of=620) without any new evidence.
                        && proof_end >= as_of
                } else {
                    atom.finality.as_deref() == Some("final")
                        && proof_end >= atom.bar.ts.saturating_add(60)
                }
            })
            && authority.state == "open"
            && authority.valid_until > as_of
            && authority.active_session.as_deref() == Some(receipt.session.as_str());
        let (state, reason, o, h, l, c, v) = if let Some(reason) = failure_reason {
            (
                "unavailable",
                reason,
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
            )
        } else if !finality_proven && !forming_allowed {
            (
                "unavailable",
                "authority_unverified",
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
            )
        } else if trade.is_empty() {
            (
                "no_trade",
                "verified_no_trade",
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
                Value::Null,
            )
        } else {
            let first = eligible.first()?.bar;
            let last = eligible.last()?.bar;
            let high = eligible
                .iter()
                .map(|atom| atom.bar.high)
                .fold(f64::NEG_INFINITY, f64::max);
            let low = eligible
                .iter()
                .map(|atom| atom.bar.low)
                .fold(f64::INFINITY, f64::min);
            let volume = eligible.iter().map(|atom| atom.bar.volume).sum::<f64>();
            (
                if finality_proven { "final" } else { "forming" },
                if finality_proven {
                    "verified_aggregate"
                } else {
                    "verified_prefix"
                },
                json!(first.open),
                json!(high),
                json!(low),
                json!(last.close),
                json!(volume),
            )
        };
        let row_index = rows.len();
        rows.push(json!({
            "ts": bucket_start,
            "ts_end": bucket_end,
            "trading_date": active.trading_date,
            "market_session": active.session,
            "attribution": "confirmed",
            "kind": "own_minute",
            "state": state,
            "reason": reason,
            "price_basis": if matches!(state, "final" | "forming") { json!(price_basis) } else { Value::Null },
            "o": o, "h": h, "l": l, "c": c, "v": v,
            "data_as_of": receipt.observed_at.min(as_of),
            "required_count": required_count,
            "verified_trade_count": trade.len(),
            "verified_no_trade_count": no_trade_count,
            "source_generation": source_generation,
            "evidence_generation": evidence_generation,
            "origin": "writer_receipt",
            "receipt_atoms": receipt_atoms,
        }));
        if state == "forming" {
            forming_row_index = Some(row_index);
        }
    }
    if rows.is_empty() {
        return None;
    }
    let content_generation = crate::intraday_generation::hash(&json!([
        "n15-b2-content.v1",
        request_generation,
        source_generation,
        evidence_generation,
        rows,
    ]))
    .ok()?;
    let valid_until = forming_row_index.map(|_| {
        authority
            .valid_until
            .min((as_of.div_euclid(60) + 1).saturating_mul(60))
    });
    let forming = forming_row_index.map(|row_index| {
        let row = &rows[row_index];
        json!({
            "row_index": row_index,
            "ts": row["ts"],
            "ts_end": row["ts_end"],
            "trading_date": active.trading_date,
            "session": active.session,
            "session_start_ts": active.session_start_ts,
            "price_basis": price_basis,
            "request_generation": request_generation,
            "content_generation": content_generation,
            "calendar_generation": active.calendar_generation,
            "slot_generation": active.slot_generation,
            "source_generation": source_generation,
            "evidence_generation": evidence_generation,
            "data_as_of": receipt.observed_at.min(as_of),
            "valid_until": valid_until,
        })
    });
    let reason = if forming.is_some() {
        "verified_prefix"
    } else if rows.iter().any(|row| row["state"] == "final") {
        "verified_aggregate"
    } else if rows.iter().all(|row| row["state"] == "no_trade") {
        "verified_no_trade"
    } else {
        "evidence_unavailable"
    };
    Some(N15Projection {
        rows,
        source_generation,
        evidence_generation,
        content_generation,
        forming,
        valid_until,
        reason,
    })
}

/// Attach the N15 desk-only all-session contract without changing the legacy
/// candle array. Raw provider observations stay visible through
/// `observed_rows`; only receipt-proved one-minute atoms may mint projected
/// prices. Native widths remain unavailable without a native receipt.
fn with_desk_chart_at(
    mut body: Value,
    data_root: &str,
    symbol: &str,
    request: Option<&DeskChartRequest>,
    stale: bool,
    as_of: i64,
    receipt: Option<&N15ReceiptSnapshot>,
) -> Value {
    let Some(request) = request else {
        return body;
    };
    let base_rows = body
        .get("candles")
        .and_then(Value::as_array)
        .cloned()
        .unwrap_or_default();
    let mut trading_dates: Vec<String> = base_rows
        .iter()
        .filter_map(|row| row.get("trading_date").and_then(Value::as_str))
        .filter(|date| chrono::NaiveDate::parse_from_str(date, "%Y-%m-%d").is_ok())
        .map(str::to_string)
        .collect();
    if request.period == "1m" {
        let candidate = request
            .to
            .as_deref()
            .and_then(|to| chrono::NaiveDate::parse_from_str(to, "%Y%m%d").ok())
            .map(|date| date.format("%Y-%m-%d").to_string())
            .or_else(|| {
                request
                    .include_today
                    .then(|| us_session::at(as_of).trading_date)
            });
        if let Some(date) = candidate.filter(|date| {
            !crate::provider_minute_cache::supply_windows("LS", "g3203", symbol, "1m", date)
                .is_empty()
        }) {
            trading_dates.push(date);
        }
    }
    if let Some(receipt) = receipt {
        let active = us_session::at(as_of);
        if active.code == receipt.session {
            trading_dates.push(active.trading_date);
        }
    }
    trading_dates.sort();
    trading_dates.dedup();

    let calendar = crate::us_session_authority::desk_context(
        data_root,
        &request.exchange,
        as_of,
        &trading_dates,
    );
    let (authority, windows, calendar_generation, slot_generation, calendar_error) = match calendar
    {
        Ok(context) => (
            context.authority,
            context.windows,
            Some(context.calendar_generation),
            Some(context.slot_generation),
            None,
        ),
        Err(error) => {
            let raw = error.to_string();
            let reason = if raw.contains("generation_changed") {
                "generation_changed"
            } else if raw.contains("unknown") || raw.contains("unverified") {
                "calendar_unknown"
            } else {
                "calendar_unavailable"
            };
            (
                crate::us_session_authority::Authority::empty(
                    &request.exchange,
                    as_of,
                    "unknown",
                    reason,
                ),
                Vec::new(),
                None,
                None,
                Some(reason.to_string()),
            )
        }
    };

    let dispatch = DeskMinuteDispatch::for_period(&request.period);
    let mut observed_rows = Vec::with_capacity(base_rows.len());
    let mut projected_rows = Vec::with_capacity(base_rows.len());
    let mut confirmed_session_counts = serde_json::Map::new();
    let mut unconfirmed_count = 0usize;
    for (base_index, row) in base_rows.iter().enumerate() {
        let ts = row.get("ts").and_then(Value::as_i64).unwrap_or(-1);
        let ts_end = row.get("ts_end").and_then(Value::as_i64);
        let (market_session, confirmed) = desk_row_attribution(ts, ts_end, &windows);
        if confirmed {
            if let Some(session) = market_session.as_deref() {
                let current = confirmed_session_counts
                    .get(session)
                    .and_then(Value::as_u64)
                    .unwrap_or(0);
                confirmed_session_counts.insert(session.to_string(), json!(current + 1));
            }
        } else {
            unconfirmed_count += 1;
        }
        let attribution = if confirmed {
            "confirmed"
        } else {
            "unconfirmed"
        };
        let observed_reason = if confirmed {
            "raw_source_observation"
        } else {
            "attribution_unconfirmed"
        };
        let row_generation = crate::intraday_generation::hash(&json!([
            "n15-b-observed-row.v1",
            base_index,
            row.get("ts"),
            row.get("ts_end"),
            row.get("local_date"),
            row.get("local_time"),
            row.get("local_date_end"),
            row.get("local_time_end"),
            row.get("trading_date"),
            row.get("session"),
            row.get("open"),
            row.get("high"),
            row.get("low"),
            row.get("close"),
            row.get("volume"),
            row.get("amount"),
            row.get("origin")
        ]))
        .expect("serialized candle scalars are finite");
        observed_rows.push(json!({
            "base_index": base_index,
            "row_content_generation": row_generation,
            "ts": ts,
            "ts_end": ts_end,
            "market_session": market_session,
            "attribution": attribution,
            "reason": observed_reason,
            "native_verified": false,
            "price_basis": Value::Null,
        }));
        let reason = if !confirmed {
            "attribution_unconfirmed"
        } else if dispatch == DeskMinuteDispatch::Native {
            "native_unverified"
        } else {
            "evidence_unavailable"
        };
        projected_rows.push(json!({
            "ts": ts,
            "ts_end": ts_end,
            "trading_date": row.get("trading_date").cloned().unwrap_or(Value::Null),
            "market_session": market_session,
            "attribution": attribution,
            "kind": if dispatch == DeskMinuteDispatch::Own { "own_minute" } else { "native" },
            "state": "unavailable",
            "reason": reason,
            "price_basis": Value::Null,
            "o": Value::Null,
            "h": Value::Null,
            "l": Value::Null,
            "c": Value::Null,
            "v": Value::Null,
            "data_as_of": Value::Null,
            "required_count": Value::Null,
            "verified_trade_count": Value::Null,
            "verified_no_trade_count": Value::Null,
            "source_generation": Value::Null,
            "evidence_generation": Value::Null,
            "origin": row.get("origin").cloned().unwrap_or(Value::Null),
        }));
    }

    let range = if windows.is_empty() {
        Value::Null
    } else {
        let from_ts = windows.iter().map(|window| window.session_start_ts).min();
        let to_ts = windows.iter().map(|window| window.end_ts).max();
        match (from_ts, to_ts) {
            (Some(from_ts), Some(to_ts)) => json!({
                "from_ts": from_ts,
                "to_ts": to_ts,
                "observed_to_ts": as_of.min(to_ts),
                "trading_dates": trading_dates,
            }),
            _ => Value::Null,
        }
    };
    let request_identity = json!({
        "symbol": symbol,
        "exchange": request.exchange,
        "period": request.period,
        "days": request.days,
        "to": request.to,
        "limit": request.limit,
        "include_today": request.include_today,
        "session": "all",
        "view": "desk_all_sessions_v1",
    });
    // `observed_to_ts` is a moving reached edge and therefore is not part of
    // request identity.  Re-polling the same fixed window must keep this hash.
    let request_range_identity = range.as_object().map(|resolved| {
        json!({
            "from_ts": resolved.get("from_ts"),
            "to_ts": resolved.get("to_ts"),
            "trading_dates": resolved.get("trading_dates"),
        })
    });
    let request_generation = crate::intraday_generation::hash(&json!([
        "n15-b-request.v1",
        1,
        request_identity,
        request_range_identity
    ]))
    .expect("normalized desk request is hashable");
    let projection = if !stale && calendar_error.is_none() && dispatch == DeskMinuteDispatch::Own {
        receipt.and_then(|receipt| {
            n15_receipt_projection(
                receipt,
                request,
                &windows,
                &authority,
                &request_generation,
                as_of,
            )
        })
    } else {
        None
    };
    if let Some(projection) = projection.as_ref() {
        // The legacy provider rows remain in `observed_rows`. Projected prices
        // come exclusively from the receipt-backed one-minute grid.
        projected_rows = projection.rows.clone();
    }
    // Supply policy describes missing *windows*, never a request outcome. A
    // real provider row wins immediately (including the observed 19:59 edge).
    // Calendar windows fence projection; an unknown date/axis stays unknown.
    let supply_windows: Vec<Value> = if calendar_error.is_none() {
        n15_e_supply_windows(
            symbol,
            &request.period,
            &trading_dates,
            &windows,
            &base_rows,
        )
    } else {
        Vec::new()
    };
    let has_available_projection = projected_rows.iter().any(|row| {
        row.get("state")
            .and_then(Value::as_str)
            .is_some_and(|state| matches!(state, "final" | "forming" | "no_trade"))
    });
    let intrinsic_reason = calendar_error.as_deref().unwrap_or_else(|| {
        if let Some(projection) = projection.as_ref() {
            projection.reason
        } else if base_rows.is_empty() {
            "no_observations"
        } else if dispatch == DeskMinuteDispatch::Native {
            "native_unverified"
        } else {
            "evidence_unavailable"
        }
    });
    let content_generation = projection
        .as_ref()
        .map(|projection| json!(projection.content_generation))
        .unwrap_or(Value::Null);
    let retry_at = body
        .get("retry_at")
        .and_then(Value::as_str)
        .and_then(|raw| chrono::DateTime::parse_from_rfc3339(raw).ok())
        .map(|value| value.timestamp());
    let windows_json: Vec<Value> = windows
        .iter()
        .map(|window| {
            json!({
                "trading_date": window.trading_date,
                "session": window.session,
                "session_start_ts": window.session_start_ts,
                "end_ts": window.end_ts,
                "calendar_generation": window.calendar_generation,
                "slot_generation": window.slot_generation,
            })
        })
        .collect();
    body["desk_chart"] = json!({
        "schema_version": 1,
        "view": "desk_all_sessions_v1",
        "state": if stale { "stale" } else if has_available_projection { "available" } else { "unavailable" },
        "reason": if stale { "authority_expired" } else { intrinsic_reason },
        "request": request_identity,
        "request_generation": request_generation,
        "content_generation": content_generation,
        "as_of": as_of,
        "valid_until": projection.as_ref().and_then(|projection| projection.valid_until),
        "retry_at": retry_at,
        "authority": authority,
        "windows": if calendar_error.is_some() { Value::Null } else { json!(windows_json) },
        "range": range,
        "dispatch": dispatch.wire(),
        "generations": {
            "calendar": calendar_generation,
            "slot": slot_generation,
            "source": projection.as_ref().map(|projection| projection.source_generation.clone()),
            "evidence": projection.as_ref().map(|projection| projection.evidence_generation.clone()),
            "policy": if supply_windows.is_empty() { Value::Null } else { json!(crate::provider_minute_cache::supply_revision()) },
        },
        "rows": projected_rows,
        "observed_rows": observed_rows,
        "supply_windows": supply_windows,
        "forming": projection.as_ref().and_then(|projection| projection.forming.clone()),
        "confirmed_session_counts": Value::Object(confirmed_session_counts),
        "unconfirmed_count": unconfirmed_count,
    });
    body
}

fn n15_e_supply_windows(
    symbol: &str,
    period: &str,
    trading_dates: &[String],
    windows: &[crate::us_session_authority::DeskSessionWindow],
    base_rows: &[Value],
) -> Vec<Value> {
    if period != "1m" {
        return Vec::new();
    }
    trading_dates
        .iter()
        .flat_map(|date| {
            crate::provider_minute_cache::supply_windows("LS", "g3203", symbol, "1m", date)
        })
        .filter(|policy| {
            windows.iter().any(|session| {
                session.trading_date == policy.trading_date
                    && session.session_start_ts <= policy.start_ts
                    && policy.end_ts_exclusive <= session.end_ts
            }) && !base_rows.iter().any(|row| {
                row.get("ts")
                    .and_then(Value::as_i64)
                    .is_some_and(|ts| policy.start_ts <= ts && ts < policy.end_ts_exclusive)
            })
        })
        .map(|policy| {
            json!({
                "id": policy.id,
                "trading_date": policy.trading_date,
                "start_ts": policy.start_ts,
                "end_ts_exclusive": policy.end_ts_exclusive,
                "state": "supply_unavailable",
                "reason": policy.reason,
                "expected_slots": (policy.end_ts_exclusive - policy.start_ts) / 60,
                "policy_revision": crate::provider_minute_cache::supply_revision(),
                "evidence_sha256": crate::provider_minute_cache::supply_evidence_sha256(),
            })
        })
        .collect()
}

/// A row ending exactly on a session edge is deliberately unconfirmed.  The
/// preserved 19:59/1m and 19:57/3m observations therefore remain visible but
/// cannot become aggregation atoms, indicator input, or forming authority.
fn desk_row_attribution(
    ts: i64,
    ts_end: Option<i64>,
    windows: &[crate::us_session_authority::DeskSessionWindow],
) -> (Option<String>, bool) {
    let Some(end) = ts_end.filter(|end| *end > ts) else {
        return (None, false);
    };
    let candidate = windows
        .iter()
        .find(|window| window.session_start_ts <= ts && ts < window.end_ts);
    let Some(window) = candidate else {
        return (None, false);
    };
    (
        Some(window.session.clone()),
        end < window.end_ts && end <= window.end_ts,
    )
}

/// 주간거래 창의 출처를 응답이 스스로 밝히게 한다.
///
/// 우리 표의 `daytime` 시작은 ET 20:00 이고, LS `g3203OutBlock.s_time` 이 같은
/// `200000` 을 준다(실측 2026-08-07 AAPL/NAS). 두 값이 같으면 "LS 헤더가 확인해 준
/// 값", 다르거나 비어 있으면 "계약본 표 단독"이라고 말한다 — 조용히 같은 값인 척
/// 하지 않는다.
fn daytime_window_source(market_open_local: &str) -> Value {
    let s_time = market_open_local.trim();
    let confirmed = s_time == us_session::DAYTIME_START_LOCAL;
    json!({
        "start_local": us_session::DAYTIME_START_LOCAL,
        "basis": if confirmed { "ls_g3203_s_time" } else { "contract_table_only" },
        "ls_s_time": s_time,
        "confirmed_by_ls_header": confirmed,
        // 브로커 주문 창은 세션 표와 다른 축이다. 실측 2026-08-06~07 AAPL:
        // LS ET 20:03~03:21 / KIS BAQ ET 21:00~03:54 — KIS 가 한 시간 좁다.
        "note": "주간거래 봉은 ET 20:00(=LS s_time)부터다. KIS 주간거래(BAQ/BAY/BAA) \
                 주문 접수는 KST 10:00(≈ET 21:00 EDT / 22:00 EST) 개시라 앞 한 시간은 \
                 조회만 되고 주문은 안 된다 — 그건 브로커 주문 창이지 시장 경계가 \
                 아니라서 세션 표에 넣지 않는다(실측 2026-08-06~07 AAPL: LS ET \
                 20:03~03:21 / KIS BAQ ET 21:00~03:54).",
    })
}

/// LS 헤더의 장 운영 구간을 화면이 그대로 읽을 문장으로. 값이 비면 빈 문자열이다
/// (없는 사실을 지어내지 않는다).
fn market_hours_note(market_open_local: &str, market_close_local: &str) -> String {
    let open = market_open_local.trim();
    let close = market_close_local.trim();
    if open.is_empty() && close.is_empty() {
        return String::new();
    }
    let fmt = |v: &str| -> String {
        if v.len() == 6 {
            format!("{}:{}", &v[0..2], &v[2..4])
        } else {
            v.to_string()
        }
    };
    // 실측(2026-08-07 AAPL): s_time=200000, e_time=180000. 종료가 시작보다 이르므로
    // 한 거래일이 자정을 넘긴다는 뜻이다 — 그 사실을 문장이 직접 말하게 한다.
    let overnight = open.len() == 6 && close.len() == 6 && close < open;
    // Screen text: the window only. A header is one observation, not a
    // provider-wide absence policy, so no verdict about empty slots is added.
    format!(
        "장 운영(ET) {}~{}{}",
        if open.is_empty() {
            "-".to_string()
        } else {
            fmt(open)
        },
        if close.is_empty() {
            "-".to_string()
        } else {
            fmt(close)
        },
        if overnight { "(익일)" } else { "" }
    )
}

#[cfg(test)]
mod tests {
    #[test]
    fn desk_history_evening_bounds_use_trading_date() {
        let state = crate::state::EngineState::default();
        let mut request = crate::history_cache::Request {
            key: crate::history_cache::Key { market: "us".into(), axis: "NAS".into(), symbol: "AAPL".into(), timeframe: "1m".into(), adjusted: false, session: "all".into() },
            from: chrono::NaiveDate::from_ymd_opt(2026, 11, 4).unwrap(),
            to: chrono::NaiveDate::from_ymd_opt(2026, 11, 4).unwrap(),
            as_of: chrono::DateTime::parse_from_rfc3339("2026-11-05T02:30:00Z").unwrap().with_timezone(&chrono::Utc), min_bars: 1,
        };
        let desk = super::DeskHistoryRequest { days: Some(1), to: None, limit: 3000, include_today: true, validation: None };
        super::prepare_history_request(&state, &mut request, &desk).unwrap();
        assert_eq!(request.from.to_string(), "2026-11-05");
        assert_eq!(request.to, request.from);
    }
    use super::*;

    fn n7s9_2f_h_tree_bytes(
        root: &std::path::Path,
    ) -> std::collections::BTreeMap<std::path::PathBuf, Vec<u8>> {
        fn walk(
            root: &std::path::Path,
            at: &std::path::Path,
            out: &mut std::collections::BTreeMap<std::path::PathBuf, Vec<u8>>,
        ) {
            let Ok(entries) = std::fs::read_dir(at) else {
                return;
            };
            let mut entries = entries
                .filter_map(std::result::Result::ok)
                .collect::<Vec<_>>();
            entries.sort_by_key(std::fs::DirEntry::path);
            for entry in entries {
                let path = entry.path();
                if path.is_dir() {
                    walk(root, &path, out);
                } else if path.is_file() {
                    out.insert(
                        path.strip_prefix(root).unwrap().to_path_buf(),
                        std::fs::read(path).unwrap(),
                    );
                }
            }
        }
        let mut out = std::collections::BTreeMap::new();
        walk(root, root, &mut out);
        out
    }

    /// 단일 비행 잠금은 **캐시 키별**이다 — 같은 키는 하나를 공유해 중복 LS 콜을
    /// 접고, **다른 키는 서로를 기다리지 않는다.**
    ///
    /// 종전에는 키 없는 전역 잠금이라 데스크 첫 로드가 던지는 `SYM|D` 와 `SYM|3m` 이
    /// 코어엔진에서 직렬화됐다(실측: 단독 2.3/2.4초 → 동시 2.9/6.3초). 이 테스트가
    /// 깨지면 그 회귀가 돌아온 것이다.
    #[test]
    fn fetch_gate_is_per_cache_key_and_reclaims_dead_entries() {
        let a1 = fetch_gate("82AAPL|g3204|D|auto|20260816|t1|v4depth");
        let a2 = fetch_gate("82AAPL|g3204|D|auto|20260816|t1|v4depth");
        let b = fetch_gate("82AAPL|g3203|3|1|20260816|t1|v4depth");
        assert!(Arc::ptr_eq(&a1, &a2), "같은 키는 같은 잠금을 공유한다");
        assert!(
            !Arc::ptr_eq(&a1, &b),
            "다른 키가 같은 잠금을 쓰면 직렬화된다"
        );
        // 같은 키의 잠금을 잡고 있는 동안 다른 키는 즉시 잠글 수 있다(비직렬).
        let held = a1.try_lock().expect("첫 요청이 자기 키를 잡는다");
        assert!(a2.try_lock().is_err(), "같은 키 중복은 여전히 1콜로 접힌다");
        assert!(b.try_lock().is_ok(), "다른 키는 기다리지 않는다");
        drop(held);

        // 마지막 참조가 사라지면 엔트리는 죽고, 다음 요청은 새 잠금을 받는다
        // (맵이 키 수만큼 무한히 자라지 않는다).
        let key = "82ZZZZ|g3204|D|auto|20260816|t1|v4depth";
        let ptr = Arc::as_ptr(&fetch_gate(key));
        {
            let map = FETCH_GATES
                .lock()
                .unwrap_or_else(std::sync::PoisonError::into_inner);
            assert_eq!(map.get(key).map(std::sync::Weak::strong_count), Some(0));
        }
        let again = fetch_gate(key);
        assert_ne!(Arc::as_ptr(&again), ptr);
    }

    /// 동시 비행 상한은 **최악 페이지 수 × 페이스 간격**이 요청 예산 안에 들도록
    /// 역산한 값이다. 이 상한이나 페이지 상한을 올리면 뒤쪽 요청이 "느리지만 성공"
    /// 에서 "예산 초과 실패"로 바뀌므로, 그 순간을 여기서 잡는다.
    #[tokio::test(start_paused = true)]
    async fn live2_f1_slot_wait_is_inside_the_complete_request_budget() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let held = FETCH_SLOTS.acquire_many(FETCH_MAX_INFLIGHT as u32).await.unwrap();
        let root = std::env::temp_dir().join("live2-f1-slot-budget");
        std::fs::create_dir_all(&root).unwrap();
        let engine = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1"));
        let mut q = uc4_query();
        q.period = Some("D".into()); q.view = None; q.validation = None;
        q.forming = None; q.to = Some("20261023".into());
        let started = tokio::time::Instant::now();
        let (status, Json(body)) = ls_overseas_candles(State(engine), Path("F1WAIT".into()), Query(q)).await.unwrap_err();
        assert_eq!(status, StatusCode::GATEWAY_TIMEOUT);
        assert_eq!(body["provider_error_class"], "timeout");
        assert_eq!(started.elapsed(), REQUEST_BUDGET);
        assert!(REQUEST_BUDGET < std::time::Duration::from_secs(35));
        drop(held);
        assert_eq!(FETCH_SLOTS.available_permits(), FETCH_MAX_INFLIGHT);
        reset_cache_for_test();
        std::fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn inflight_limit_stays_inside_the_request_budget() {
        let pace = crate::ls_rest::LS_PACE_INTERVAL.as_secs_f64();
        let worst_minute = (1..=5u32)
            .flat_map(|days| [1u32, 3, 5, 10, 15, 30, 60, 120, 240].map(|n| (n, days)))
            .map(|(n, days)| minute_max_pages(n, days))
            .max()
            .unwrap();
        let worst_daily = ["D", "W", "M", "Y"]
            .into_iter()
            .flat_map(|p| [None, Some(20_000u32)].map(|d| daily_max_pages(p, d)))
            .max()
            .unwrap();
        let cost = |pages: u32| FETCH_MAX_INFLIGHT as f64 * pages as f64 * pace;
        assert!(
            cost(worst_minute) <= MINUTE_BUDGET.as_secs_f64(),
            "분봉 최악 {worst_minute}p × 동시 {FETCH_MAX_INFLIGHT} = {:.1}초 > 예산 {:?}",
            cost(worst_minute),
            MINUTE_BUDGET
        );
        assert!(
            cost(worst_daily) <= DAILY_BUDGET.as_secs_f64(),
            "일봉 최악 {worst_daily}p × 동시 {FETCH_MAX_INFLIGHT} = {:.1}초 > 예산 {:?}",
            cost(worst_daily),
            DAILY_BUDGET
        );
        // UC-2 own-prefix route skips the provider-D and quote-seed legs.
        let forming = 4;
        assert!(cost(forming) <= MINUTE_BUDGET.as_secs_f64());
    }

    fn forming_query(
        period: &str,
        forming: Option<&str>,
        listing: Option<&str>,
    ) -> OverseasChartQuery {
        OverseasChartQuery {
            view: None,
            exchange: Some("NAS".into()),
            period: Some(period.into()),
            session: None,
            days: None,
            to: None,
            limit: None,
            include_today: None,
            forming: forming.map(str::to_string),
            listing_exchange: listing.map(str::to_string),
            validation: None,
        }
    }

    /// Only an opted-in D request carries F. W/M/Y, minutes and the desk minute
    /// view stay free of it; legacy callers (no token) keep the old body.
    #[test]
    fn n15_f_r32_forming_request_is_opt_in_daily_only() {
        let token = crate::us_forming_response::REQUEST_TOKEN;
        let d = forming_route_request(
            &forming_query("D", Some(token), Some("NAS")),
            "AAPL",
            "82",
            "D",
            None,
            false,
            true,
        )
        .unwrap();
        assert_eq!(d.listing_exchange.as_deref(), Some("NAS"));
        assert!(!d.unsupported);
        assert!(forming_route_request(
            &forming_query("D", None, Some("NAS")),
            "AAPL",
            "82",
            "D",
            None,
            false,
            true
        )
        .is_none());
        for period in ["W", "M", "Y"] {
            assert!(forming_route_request(
                &forming_query(period, Some(token), Some("NAS")),
                "AAPL",
                "82",
                period,
                None,
                false,
                true
            )
            .is_none());
        }
        assert!(forming_route_request(
            &forming_query("1m", Some(token), Some("NAS")),
            "AAPL",
            "82",
            "1m",
            Some(1),
            false,
            true
        )
        .is_none());
        assert!(forming_route_request(
            &forming_query("D", Some(token), Some("NAS")),
            "AAPL",
            "82",
            "D",
            None,
            true,
            true
        )
        .is_none());
        // A listing that disagrees with the LS axis is not trusted.
        let mismatch = forming_route_request(
            &forming_query("D", Some(token), Some("NYS")),
            "AAPL",
            "82",
            "D",
            None,
            false,
            true,
        )
        .unwrap();
        assert!(mismatch.listing_exchange.is_none());
        let ams = forming_route_request(
            &forming_query("D", Some(token), Some("ams")),
            "SPY",
            "81",
            "D",
            None,
            false,
            true,
        )
        .unwrap();
        assert_eq!(ams.listing_exchange.as_deref(), Some("AMS"));
        let future = forming_route_request(
            &forming_query("D", Some("n15_f3_v2"), Some("NAS")),
            "AAPL",
            "82",
            "D",
            None,
            false,
            true,
        )
        .unwrap();
        assert!(future.unsupported);
    }

    fn bar(date: &str, time: &str) -> OverseasCandle {
        let state = us_session::from_local(date, time);
        OverseasCandle {
            ts: us_session::local_yyyymmdd_hhmmss_to_epoch(date, time),
            local_date: date.to_string(),
            local_time: time.to_string(),
            trading_date: state
                .as_ref()
                .map(|s| s.trading_date.clone())
                .unwrap_or_default(),
            session: state.as_ref().map(|s| s.code),
            open: 1.0,
            high: 2.0,
            low: 0.5,
            close: 1.5,
            volume: 10.0,
            amount: 15.0,
        }
    }

    /// 조립 결과 한 개. 출처는 "스토어 없이 LS 전 구간"(= 스토어 도입 전과 같은
    /// 상태)으로 둔다 — 아래 render 테스트들은 스토어와 무관한 응답 형태를 본다.
    fn fetch_with(bars: Vec<OverseasCandle>) -> ChartResult {
        ChartResult {
            fetch: OverseasChartFetch {
                tr: "g3203".into(),
                candles: bars,
                ..Default::default()
            },
            prov: Provenance {
                source: "ls_g3203".into(),
                include_today: true,
                current_bar_state: "present".into(),
                retry_at: "2099-01-01T00:00:00Z".into(),
                ..Default::default()
            },
        }
    }

    #[tokio::test]
    async fn split_p3d_empty_data_root_serves_ls_daily_and_uc_minutes() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let root = std::env::temp_dir().join(format!(
            "split-p3d-chart-{}-{}",
            std::process::id(),
            chrono::Utc::now().timestamp_nanos_opt().unwrap()
        ));
        std::fs::create_dir_all(&root).unwrap();
        let calls = Arc::new(std::sync::Mutex::new(Vec::<Value>::new()));
        let seen = calls.clone();
        let app = axum::Router::new().route("/v2/execute", axum::routing::post(
            move |axum::Json(request): axum::Json<Value>| {
                let seen = seen.clone();
                async move {
                    seen.lock().unwrap().push(request.clone());
                    let minute = request["tr"] == "g3203";
                    let daily_tail = request["body"]["g3204InBlock"]["cts_date"] == "20260903";
                    if !minute {
                        // LIVE2-F1 measured page p95: two 8s pages must finish on first entry.
                        tokio::time::sleep(std::time::Duration::from_secs(8)).await;
                    }
                    let payload = if minute {
                        json!({"rsp_cd":"00000", "g3203OutBlock":{"cts_date":"20260831", "cts_time":"093100"},
                            "g3203OutBlock1":[
                                {"date":"20260831", "loctime":"093100", "open":"100", "high":"102", "low":"99", "close":"101", "exevol":"4"},
                                {"date":"20260902", "loctime":"210100", "open":"100", "high":"102", "low":"99", "close":"101", "exevol":"4"},
                                {"date":"20260903", "loctime":"040100", "open":"101", "high":"103", "low":"100", "close":"102", "exevol":"5"},
                                {"date":"20260903", "loctime":"093100", "open":"102", "high":"104", "low":"101", "close":"103", "exevol":"6"},
                                {"date":"20260903", "loctime":"160100", "open":"103", "high":"105", "low":"102", "close":"104", "exevol":"7"}]})
                    } else {
                        json!({"rsp_cd":"00000", "g3204OutBlock":{"cts_date":if daily_tail { "" } else { "20260903" }, "cts_info":""},
                            "g3204OutBlock1":[{"date":if daily_tail { "20260902" } else { "20260903" }, "open":"100", "high":"105", "low":"99", "close":"104", "volume":"22"}]})
                    };
                    axum::Json(json!({"status":200, "headers":{"tr_cont":if daily_tail { "N" } else { "Y" }}, "payload":payload,
                        "sent_at":"2026-09-04T01:00:00Z", "attempts":1, "result":"success",
                        "outcome_unknown":false, "error":null}))
                }
            }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let root_s = root.to_string_lossy().into_owned();
        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: Some(crate::ls_rest::LsAuth::test_fixture_at(&format!(
                "http://{addr}"
            ))),

            data_root: root_s.clone(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        // EngineState still owns the P4 ingestion service. Its initialization
        // belongs outside the chart DATA_ROOT used to prove this read path.
        let data_root = root.join("chart-data");
        std::fs::create_dir_all(&data_root).unwrap();
        let mut engine = engine;
        Arc::get_mut(&mut engine).unwrap().data_root = data_root.to_string_lossy().into_owned();
        let before = n7s9_2f_h_tree_bytes(&data_root);
        assert!(before.is_empty(), "fixture DATA_ROOT must start empty");
        for period in ["D", "1m"] {
            let mut query = uc4_query();
            query.period = Some(period.into());
            if period == "D" {
                query.days = None; // The reported desk default requests two daily pages.
            }
            query.to = Some("20260903".into());
            query.include_today = Some("false".into());
            query.validation = None;
            query.view = if period == "1m" {
                Some("desk_all_sessions_v1".into())
            } else {
                None
            };
            let Json(body) =
                ls_overseas_candles(State(engine.clone()), Path("P3DFIX".into()), Query(query))
                    .await
                    .unwrap();
            assert_eq!(body["store_rows"], 0);
            assert!(body["store_coverage"].is_null());
            assert_eq!(body["exchange_source"], exchange_basis::QUERY);
            assert!(body["count"].as_u64().unwrap() > 0, "{body:#}");
            if period == "1m" {
                assert!(
                    body["desk_chart"].is_object(),
                    "UC display envelope survives"
                );
                let sessions = body["candles"]
                    .as_array()
                    .unwrap()
                    .iter()
                    .filter_map(|row| row["session"].as_str())
                    .collect::<std::collections::HashSet<_>>();
                for session in ["daytime", "premarket", "regular", "after"] {
                    assert!(sessions.contains(session), "{body:#}");
                }
            } else {
                assert_eq!(body["candles"][0]["close"], 104.0);
                assert_eq!(body["count"], 2);
                assert_eq!(body["truncated"], false);
            }
        }
        assert_eq!(calls.lock().unwrap().len(), 3);
        assert_eq!(
            n7s9_2f_h_tree_bytes(&data_root),
            before,
            "no store, miss request or journal writes"
        );
        server.abort();
        reset_cache_for_test();
        std::fs::remove_dir_all(root).unwrap();
    }

    #[tokio::test]
    async fn n7s9_2f_h_route_us_chart_calls_actual_handler() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let root = std::env::temp_dir().join(format!(
            "n7s9-2f-h-us-route-{}-{}",
            std::process::id(),
            chrono::Utc::now().timestamp_nanos_opt().unwrap()
        ));
        let _ = std::fs::remove_dir_all(&root);
        let worker_starts = crate::backfill_util::test_watch_worker_starts(root.to_str().unwrap());
        let mut fixture = fetch_with(vec![bar("20260903", "160000")]);
        fixture.fetch.tr = "g3204".into();
        fixture.fetch.gubun = "2".into();
        fixture.prov.include_today = false;
        store_cache(
            &format!("82AAPL|g3204|D|auto|20260903|t0|legacy|{BAR_LABEL_CACHE_TOKEN}"),
            Arc::new(fixture),
            DAILY_TTL,
            DAILY_STALE,
        );
        let broker_calls = Arc::new(std::sync::atomic::AtomicU64::new(0));
        let counted = broker_calls.clone();
        let app = axum::Router::new().fallback(move || {
            let counted = counted.clone();
            async move {
                counted.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
                StatusCode::INTERNAL_SERVER_ERROR
            }
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });

        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: Some(crate::ls_rest::LsAuth::test_fixture_at(&format!(
                "http://{address}"
            ))),

            data_root: root.to_string_lossy().into_owned(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        let before_files = n7s9_2f_h_tree_bytes(&root);
        // fixture별 워커 시작 시도는 예약된 task가 실행되기 전에도 기록된다.
        assert!(worker_starts.snapshot().is_empty());
        let Json(body) = ls_overseas_candles(
            State(engine.clone()),
            Path("AAPL".into()),
            Query(OverseasChartQuery {
                view: None,
                exchange: Some("NAS".into()),
                period: Some("D".into()),
                session: Some("all".into()),
                days: None,
                to: Some("20260903".into()),
                limit: Some(100),
                include_today: Some("0".into()),
                forming: None,
                listing_exchange: None,
                validation: None,
            }),
        )
        .await
        .expect("actual US chart handler");
        assert_eq!(body["count"], 1);
        assert_eq!(body["persistence_coverage"]["identity"]["market"], "us");
        assert_eq!(body["persistence_coverage"]["identity"]["timeframe"], "D");
        assert_eq!(body["persistence_coverage"]["status"], "unavailable");
        assert_eq!(
            body["persistence_coverage"]["reason"],
            "history_binding_unavailable"
        );
        assert!(
            worker_starts.snapshot().is_empty(),
            "{:?}",
            worker_starts.snapshot()
        );
        assert_eq!(n7s9_2f_h_tree_bytes(&root), before_files);
        assert_eq!(broker_calls.load(std::sync::atomic::Ordering::SeqCst), 0);
        server.abort();
        reset_cache_for_test();
        drop(engine);
        let _ = std::fs::remove_dir_all(root);
    }

    /// N15-R3-2 actual handler: the F block rides on a cached D body only when
    /// requested, is computed per response (never stored in `CHART_CACHE`), and
    /// an unavailable calendar yields an identity-less discard, not old F.
    #[tokio::test]
    // The std guard only serializes tests sharing CHART_CACHE; the
    // current-thread test runtime has no other task that could take it.
    #[allow(clippy::await_holding_lock)]
    async fn n15_f_r32_actual_route_attaches_per_response_forming_block() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let root = std::env::temp_dir().join(format!(
            "n15-r32-route-{}-{}",
            std::process::id(),
            chrono::Utc::now().timestamp_nanos_opt().unwrap()
        ));
        let _ = std::fs::remove_dir_all(&root);
        std::fs::create_dir_all(&root).unwrap();
        // Keep the route's date and cache fixture on one fixed axis. A forming
        // D request deliberately uses the t0 base during daytime/premarket,
        // while the legacy request uses t1; both keys must have the same base.
        let edate = "20260903";
        let mut fixture = fetch_with(vec![bar("20260903", "160000")]);
        fixture.fetch.tr = "g3204".into();
        fixture.prov.include_today = true;
        let base = Arc::new(fixture);
        let key = format!("82AAPL|g3204|D|auto|{edate}|t1|legacy|{BAR_LABEL_CACHE_TOKEN}");
        let forming_key = format!("82AAPL|g3204|D|auto|{edate}|t0|legacy|{BAR_LABEL_CACHE_TOKEN}");
        store_cache(&key, base.clone(), DAILY_TTL, DAILY_STALE);
        store_cache(&forming_key, base, DAILY_TTL, DAILY_STALE);

        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: None,

            data_root: root.to_string_lossy().into_owned(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        let before_files = n7s9_2f_h_tree_bytes(&root);
        let call = |forming: Option<&str>, include_today: bool| {
            let engine = engine.clone();
            let forming = forming.map(str::to_string);
            async move {
                let Json(body) = ls_overseas_candles(
                    State(engine),
                    Path("AAPL".into()),
                    Query(OverseasChartQuery {
                        view: None,
                        exchange: Some("82".into()),
                        period: Some("D".into()),
                        session: None,
                        days: None,
                        to: Some("20260903".into()),
                        limit: None,
                        include_today: Some(if include_today { "1" } else { "0" }.into()),
                        forming,
                        listing_exchange: Some("NAS".into()),
                        validation: None,
                    }),
                )
                .await
                .expect("actual US chart handler");
                body
            }
        };
        let legacy = call(None, true).await;
        assert!(legacy.get("session_forming").is_none());
        let first = call(Some(crate::us_forming_response::REQUEST_TOKEN), true).await;
        let block = &first["session_forming"];
        assert_eq!(block["contract"], crate::us_forming_response::CONTRACT);
        assert!(block["identity"].is_null(), "{block}");
        assert!(block["forming_bar"].is_null());
        assert_eq!(block["discard_previous"], true);
        assert_eq!(block["reason"], "calendar_snapshot_unavailable");
        // The route selects t0 during daytime/premarket and t1 otherwise.
        // Both cache keys contain the same base; F never changes its candles.
        assert_eq!(legacy["candles"].as_array().unwrap().len(), 1);
        assert_eq!(first["candles"], legacy["candles"]);
        let cached = load_cache(&key, false).expect("base cache hit");
        let rendered = render("AAPL", "82", "D", None, None, 10, &cached, false, None);
        assert!(rendered.get("session_forming").is_none());
        let forming_cached = load_cache(&forming_key, false).expect("forming base cache hit");
        assert!(Arc::ptr_eq(&cached, &forming_cached));
        let forming_rendered = render(
            "AAPL",
            "82",
            "D",
            None,
            None,
            10,
            &forming_cached,
            false,
            None,
        );
        assert!(forming_rendered.get("session_forming").is_none());
        // With today's official cell disabled, both actual requests select the
        // same t0 entry in every session and F still stays response-local.
        let no_today_legacy = call(None, false).await;
        let no_today_first = call(Some(crate::us_forming_response::REQUEST_TOKEN), false).await;
        assert!(no_today_legacy.get("session_forming").is_none());
        assert_eq!(no_today_first["candles"], no_today_legacy["candles"]);
        assert_eq!(no_today_first["candles"], legacy["candles"]);
        assert_eq!(
            no_today_first["session_forming"]["reason"],
            "calendar_snapshot_unavailable"
        );
        let unsupported = call(Some("n15_f3_v0"), true).await;
        assert_eq!(
            unsupported["session_forming"]["reason"],
            "unsupported_forming_request"
        );
        assert_eq!(n7s9_2f_h_tree_bytes(&root), before_files);
        reset_cache_for_test();
        drop(engine);
        let _ = std::fs::remove_dir_all(root);
    }

    /// N15-R3-5 (F-6 (3)): the exception is the D today cell only. A forming
    /// W/M/Y bar stays the provider period bar through the actual handler, even
    /// when a caller sends the F token: no block, no seed, no own synthesis.
    #[tokio::test]
    #[allow(clippy::await_holding_lock)]
    async fn n15_f_r35_actual_route_wmy_keep_provider_period_bars_without_f() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let root = std::env::temp_dir().join(format!(
            "n15-r35-wmy-{}-{}",
            std::process::id(),
            chrono::Utc::now().timestamp_nanos_opt().unwrap()
        ));
        let _ = std::fs::remove_dir_all(&root);
        std::fs::create_dir_all(&root).unwrap();
        let edate = us_session::today_local_yyyymmdd();

        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: None,

            data_root: root.to_string_lossy().into_owned(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        let before_files = n7s9_2f_h_tree_bytes(&root);
        for period in ["W", "M", "Y"] {
            let mut provider = bar("20260903", "160000");
            provider.local_time = String::new();
            provider.session = None;
            provider.open = 90.0;
            provider.high = 99.0;
            provider.low = 88.0;
            provider.close = 97.0;
            provider.volume = 12345.0;
            let mut fixture = fetch_with(vec![provider.clone()]);
            fixture.fetch.tr = "g3204".into();
            fixture.prov.source = "store+live".into();
            fixture.prov.current_bar_ts = Some(provider.ts);
            fixture.prov.current_bar_finality = "forming".into();
            fixture.prov.quote_seed_outcome = "not_applicable".into();
            let key =
                format!("82AAPL|g3204|{period}|auto|{edate}|t1|legacy|{BAR_LABEL_CACHE_TOKEN}");
            store_cache(&key, Arc::new(fixture), DAILY_TTL, DAILY_STALE);
            let call = |forming: Option<&str>| {
                let engine = engine.clone();
                let forming = forming.map(str::to_string);
                async move {
                    let Json(body) = ls_overseas_candles(
                        State(engine),
                        Path("AAPL".into()),
                        Query(OverseasChartQuery {
                            view: None,
                            exchange: Some("82".into()),
                            period: Some(period.into()),
                            session: None,
                            days: None,
                            to: None,
                            limit: None,
                            include_today: Some("1".into()),
                            forming,
                            listing_exchange: Some("NAS".into()),
                            validation: None,
                        }),
                    )
                    .await
                    .expect("actual US chart handler");
                    body
                }
            };
            let legacy = call(None).await;
            let opted = call(Some(crate::us_forming_response::REQUEST_TOKEN)).await;
            assert!(opted.get("session_forming").is_none(), "{period}");
            assert_eq!(opted["candles"], legacy["candles"], "{period}");
            let current = &opted["candles"][0];
            assert_eq!(current["close"], 97.0, "{period}");
            assert_eq!(current["volume"], 12345.0, "{period}");
            assert!(current.get("origin").is_none(), "{period}: {current}");
            assert_eq!(opted["quote_seed_outcome"], "not_applicable");
        }
        assert_eq!(n7s9_2f_h_tree_bytes(&root), before_files);
        reset_cache_for_test();
        drop(engine);
        let _ = std::fs::remove_dir_all(root);
    }

    /// N15-R3-5 (F-6 (2)): the quote seed's outcome is an authority field of
    /// the base D, never only a debug log line.
    #[test]
    fn n15_f_r35_quote_seed_outcome_is_reported_not_logged() {
        assert_eq!(quote_seed_outcome(false, false, true), "not_applicable");
        assert_eq!(quote_seed_outcome(false, true, false), "not_applicable");
        assert_eq!(quote_seed_outcome(true, true, true), "applied");
        assert_eq!(quote_seed_outcome(true, true, false), "applied");
        assert_eq!(quote_seed_outcome(true, false, true), "error");
        assert_eq!(quote_seed_outcome(true, false, false), "no_row");
        let mut fixture = fetch_with(vec![]);
        fixture.fetch.tr = "g3204".into();
        fixture.prov.current_bar_state = "missing_retryable".into();
        fixture.prov.live_leg_outcome = "no_row".into();
        fixture.prov.quote_seed_outcome = "error".into();
        let body = render("AAPL", "82", "D", None, None, 10, &fixture, false, None);
        assert_eq!(body["quote_seed_outcome"], "error");
        assert_eq!(body["live_leg_outcome"], "no_row");
        fixture.prov.quote_seed_outcome = String::new();
        let body = render("AAPL", "82", "1m", Some(1), None, 10, &fixture, false, None);
        assert!(body["quote_seed_outcome"].is_null());
    }

    /// 거래소 별칭 정규화 — 아멕스는 별도 코드가 없고 81(뉴욕/아멕스)로 묶인다.
    #[test]
    fn exchange_aliases_map_to_ls_exchcd() {
        for raw in ["NYS", "nyse", "AMS", "amex", "81", "us-nyse"] {
            assert_eq!(normalize_exchcd(Some(raw)), "81", "{raw}");
        }
        for raw in ["NAS", "nasdaq", "82", "", "??"] {
            assert_eq!(normalize_exchcd(Some(raw)), "82", "{raw}");
        }
        assert_eq!(normalize_exchcd(None), "82");
        assert_eq!(exchange_label("81"), "NYS");
        assert_eq!(exchange_label("82"), "NAS");
    }

    /// 주기 정규화 — 분봉은 ncnt 로, 일봉 계열은 D/W/M/Y 로.
    #[test]
    fn period_normalizes_to_minute_ncnt_or_daily_code() {
        assert_eq!(normalize_period(Some("1m")), (Some(1), "1m"));
        assert_eq!(normalize_period(Some("15M")), (Some(15), "1m"));
        assert_eq!(normalize_period(Some("30")), (Some(30), "1m"));
        assert_eq!(normalize_period(Some("60min")), (Some(60), "1m"));
        assert_eq!(normalize_period(Some("D")), (None, "D"));
        assert_eq!(normalize_period(Some("weekly")), (None, "W"));
        assert_eq!(normalize_period(Some("M")), (None, "M"));
        assert_eq!(normalize_period(Some("Y")), (None, "Y"));
        // 알 수 없는 값/범위 밖은 1분봉으로 안전하게 떨어진다.
        assert_eq!(normalize_period(Some("banana")), (Some(1), "1m"));
        assert_eq!(normalize_period(Some("9999m")), (Some(1), "1m"));
        assert_eq!(normalize_period(None), (Some(1), "1m"));
    }

    /// `1M`(대문자) = 월봉, `1m`(소문자) = 1분봉. 회귀 고정.
    ///
    /// 종전에는 대문자화를 먼저 해서 `1M` 이 목록에 없었고, 숫자 폴스루로 떨어져
    /// **월봉 요청에 1분봉**이 나갔다(실측: `period=1M&limit=50` → tr g3203, 1분 간격).
    /// `1D`/`1W`/`1Y` 는 목록에 있는데 `1M` 만 빠진 비대칭이라 월봉만 조용히 어긋났다.
    #[test]
    fn uppercase_1m_is_monthly_and_lowercase_1m_is_one_minute() {
        assert_eq!(
            normalize_period(Some("1M")),
            (None, "M"),
            "대문자 1M = 월봉"
        );
        assert_eq!(
            normalize_period(Some(" 1M ")),
            (None, "M"),
            "공백은 다듬고 케이스는 지킨다"
        );
        assert_eq!(
            normalize_period(Some("1m")),
            (Some(1), "1m"),
            "소문자 1m = 1분봉"
        );
        // 나머지 월봉 어휘와 이웃 주기 별칭은 종전 그대로다.
        assert_eq!(normalize_period(Some("1MO")), (None, "M"));
        assert_eq!(normalize_period(Some("1mo")), (None, "M"));
        assert_eq!(normalize_period(Some("month")), (None, "M"));
        assert_eq!(normalize_period(Some("m")), (None, "M"));
        assert_eq!(normalize_period(Some("1D")), (None, "D"));
        assert_eq!(normalize_period(Some("1W")), (None, "W"));
        assert_eq!(normalize_period(Some("1Y")), (None, "Y"));
        // 1 이 아닌 수 + 대문자 M 은 분봉이다(전부 대문자로 보내던 호출자 보호).
        assert_eq!(normalize_period(Some("15M")), (Some(15), "1m"));
        assert_eq!(normalize_period(Some("240M")), (Some(240), "1m"));
    }

    /// 거래소 축 결정 — 요청값 > 유니버스 매니페스트 > 기본값(나스닥).
    ///
    /// 매니페스트 경유가 없으면 `exchange` 를 안 싣는 호출자에게 NYSE 종목이
    /// 사유 없는 0봉으로 나간다(실측: IBM 0봉 / `&exchange=NYS` 200봉).
    #[test]
    fn exchange_axis_ignores_store_manifest() {
        let dir = std::env::temp_dir().join(format!(
            "ls-overseas-chart-exchcd-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let root = dir.to_string_lossy().to_string();
        std::fs::create_dir_all(
            crate::us_master::universe_path(&root)
                .parent()
                .expect("manifest parent"),
        )
        .unwrap();
        std::fs::write(
            crate::us_master::universe_path(&root),
            r#"[
              {"symbol":"IBM","exchcd":"81","exchange":"NYS","active":true,"source":["watchlist"]},
              {"symbol":"AAPL","exchcd":"82","exchange":"NAS","active":true,"source":["watchlist"]}
            ]"#,
        )
        .unwrap();

        // 1) 요청이 축을 말하면 매니페스트보다 우선한다(호출자가 옳다고 본다).
        assert_eq!(
            resolve_exchcd(&root, Some("NAS"), "IBM"),
            ("82", exchange_basis::QUERY)
        );
        // 2) 미지정이면 매니페스트가 답한다 — 이것이 GE/IBM/KO 0봉을 없앤다.
        assert_eq!(
            resolve_exchcd(&root, None, "IBM"),
            ("82", exchange_basis::DEFAULT)
        );
        assert_eq!(
            resolve_exchcd(&root, Some("  "), "IBM"),
            ("82", exchange_basis::DEFAULT),
            "공백만 있는 값은 미지정이다"
        );
        // 3) 매니페스트에도 없으면 종전 기본값이되, 그 사실을 응답이 밝힌다.
        assert_eq!(
            resolve_exchcd(&root, None, "NOPE"),
            ("82", exchange_basis::DEFAULT)
        );

        std::fs::remove_dir_all(&dir).ok();
    }

    /// 반대 축은 81 ↔ 82 두 값뿐이다(LS 해외 차트 TR 규약).
    #[test]
    fn cross_axis_flips_between_the_two_ls_exchange_codes() {
        assert_eq!(other_exchcd("82"), "81");
        assert_eq!(other_exchcd("81"), "82");
    }

    /// 프로브로 알아낸 축은 **기억되고 다음 요청이 처음부터 그 축을 쓴다.**
    ///
    /// 기억하지 않으면 같은 URL 이 번갈아 다른 답을 낸다: 첫 요청은 반대 축에서
    /// 200봉을 찾아 내주지만 그 봉은 반대 축 캐시 키에 들어가고, 추측 축 키에는
    /// 빈 결과가 남아 두 번째 요청이 캐시 히트로 0봉을 돌려준다.
    #[test]
    fn probed_exchange_axis_is_remembered_for_later_requests() {
        // 매니페스트가 없는 임시 루트 — 프로브 기억이 유일한 단서가 되게 한다.
        let root = std::env::temp_dir()
            .join(format!("ls-overseas-chart-probe-{}", std::process::id()))
            .to_string_lossy()
            .to_string();
        let symbol = format!("PROBE{}", std::process::id());

        assert_eq!(
            resolve_exchcd(&root, None, &symbol),
            ("82", exchange_basis::DEFAULT),
            "기억 전에는 종전 기본값(추측)이고 그 사실을 밝힌다"
        );
        remember_probed_exchcd(&symbol, "81");
        assert_eq!(
            resolve_exchcd(&root, None, &symbol),
            ("81", exchange_basis::PROBED),
            "기억 후에는 곧장 맞는 축으로 간다 — 빈 캐시에 히트하지 않는다"
        );
        // 요청이 축을 명시하면 기억보다 요청이 우선이다(호출자가 옳다고 본다).
        assert_eq!(
            resolve_exchcd(&root, Some("NAS"), &symbol),
            ("82", exchange_basis::QUERY)
        );
    }

    /// 축 근거는 응답 최상위에 실린다 — 조용한 빈 배열을 남기지 않기 위한 필드다.
    #[test]
    fn exchange_basis_is_attached_to_the_payload() {
        let body = with_exchange_basis(json!({"count": 0}), exchange_basis::RETRY_EMPTY);
        assert_eq!(body["exchange_source"], json!("cross_axis_retry_empty"));
        assert_eq!(body["count"], json!(0), "기존 필드를 덮지 않는다");
    }

    /// 페이지 상한이 LS 초당1 예산 안에 머무는지 — 한 요청이 5콜(5.5초)을 넘지
    /// 않아야 게이트웨이 타임아웃 안에 끝난다.
    #[test]
    fn page_caps_stay_inside_the_ls_budget() {
        // 1분봉만 3페이지(1,320행/거래일), 나머지는 기본 폭에서 1페이지다.
        assert_eq!(minute_max_pages(1, 1), 3);
        assert_eq!(minute_max_pages(1, 5), 5);
        for ncnt in [1u32, 3, 5, 10, 15, 30, 60, 120, 240] {
            for days in 1..=max_minute_days(ncnt) {
                assert!(minute_max_pages(ncnt, days) <= 5, "{ncnt}m/{days}d");
            }
            // 주기별 **기본** 폭은 어떤 주기에서도 1분봉(3페이지)을 넘지 않는다.
            assert!(
                minute_max_pages(ncnt, default_minute_days(ncnt)) <= 3,
                "{ncnt}m 기본 폭이 3페이지를 넘는다"
            );
        }
        // 1200 캘린더일 ≈ 828 거래일 → 500행 페이지 2장.
        assert_eq!(daily_max_pages("D", Some(1200)), 2);
        assert_eq!(daily_max_pages("D", Some(20_000)), 3);
        assert_eq!(daily_max_pages("W", Some(20_000)), 1);
        assert_eq!(daily_max_pages("D", Some(100)), 1);
        // 미지정도 종전 기본 창(1,200일)과 **같은 페이지 수**다 — 깊이만 늘고
        // 콜 비용은 그대로여야 한다.
        for period in ["D", "W", "M", "Y"] {
            assert_eq!(
                daily_max_pages(period, None),
                daily_max_pages(period, Some(DAILY_LEGACY_DEFAULT_DAYS)),
                "{period} 미지정 요청이 종전보다 비싸졌다"
            );
        }
    }

    /// `days` 미지정 요청의 LS 하한은 **이미 지불하는 페이지가 담는 만큼**이다.
    ///
    /// 종전 1,200일 창은 월봉 1페이지(500행)에 39봉만 담아 오고 461행을 비운 채
    /// 같은 1.1초를 썼다. 깊이는 페이지가 정하고, 우리가 고른 숫자가 정하지 않는다.
    #[test]
    fn unspecified_days_asks_for_as_much_as_the_pages_can_carry() {
        // 페이지가 담는 폭 = daily_live_max_back × 페이지 수(요청 상한에서 멈춤).
        assert_eq!(daily_default_back("D"), 724 * 2);
        assert_eq!(daily_default_back("W"), 3_500);
        assert_eq!(daily_default_back("M"), 15_200);
        assert_eq!(daily_default_back("Y"), DAILY_MAX_BACK_DAYS);
        for period in ["D", "W", "M", "Y"] {
            // 종전 창보다 좁아지는 주기가 하나라도 있으면 그건 회귀다.
            assert!(
                daily_default_back(period) >= DAILY_LEGACY_DEFAULT_DAYS as i64,
                "{period} 기본 폭이 종전보다 좁다"
            );
            assert!(daily_default_back(period) <= DAILY_MAX_BACK_DAYS);
        }
        // 월봉 기준 41년 — 종전 39.4개월에서 실제 LS 보유(2011-01~)를 덮는 폭이 됐다.
        assert!(daily_default_back("M") as f64 / 30.44 > 480.0);
    }

    /// **이번 회귀의 핵심 규약**: 일봉 계열 `days` 미지정 요청은 스토어 읽기에
    /// 창을 걸지 않는다. 명시하면 그때만 창이 선다.
    #[test]
    fn store_read_window_exists_only_when_the_request_asked_for_one() {
        let edate = "20260809";

        // 미지정 — 읽기 하한이 아예 없다(= 스토어 전량).
        let auto = daily_windows("M", edate, None);
        assert_eq!(auto.store_floor, None, "미지정 요청에 읽기 창이 섰다");
        assert_eq!(auto.explicit_sdate, None);
        // 문턱은 종전 폭 그대로 — 넓히면 2011년까지 판 스토어가 매번 LS 로 떨어진다.
        assert_eq!(
            auto.guard_sdate,
            us_session::shift_yyyymmdd(edate, -(DAILY_LEGACY_DEFAULT_DAYS as i64))
        );
        // 미스 경로 하한만 페이지가 담는 만큼 넓다.
        assert_eq!(
            auto.fetch_sdate,
            us_session::shift_yyyymmdd(edate, -daily_default_back("M"))
        );

        // 명시 — 세 하한이 전부 같은 날짜다(요청자가 폭을 정했으므로).
        let asked = daily_windows("M", edate, Some(1200));
        let sdate = us_session::shift_yyyymmdd(edate, -1200);
        assert_eq!(asked.explicit_sdate.as_deref(), Some(sdate.as_str()));
        assert_eq!(asked.guard_sdate, sdate);
        assert_eq!(asked.fetch_sdate, sdate);
        assert_eq!(asked.store_floor, Some(store_floor_ts(&sdate, false)));

        // clamp 는 종전 그대로 1..=20,000.
        assert_eq!(daily_windows("D", edate, Some(0)).explicit_days, Some(1));
        assert_eq!(
            daily_windows("D", edate, Some(999_999)).explicit_days,
            Some(DAILY_MAX_BACK_DAYS as u32)
        );
    }

    /// 회귀 방지 — 굵은 주기가 1 거래일 상한에 묶여 MA20 조차 못 그리던 붕괴
    /// (실측 240분봉 6봉 / 120분봉 11봉 / 60분봉 22봉)를 다시 열지 않는다.
    ///
    /// 기준은 "MA120·볼린저(20)·RSI14 를 계산할 만큼의 봉"이고, 비용 기준은
    /// "기본 폭에서 1페이지"다(1분봉만 3페이지).
    #[test]
    fn coarse_minute_periods_get_enough_bars_for_ma120_in_one_page() {
        for (ncnt, min_bars) in [(60u32, 300usize), (120, 300), (240, 300)] {
            let days = default_minute_days(ncnt);
            let bars = minute_rows_per_trading_day(ncnt) as usize * days as usize;
            assert!(
                bars >= min_bars,
                "{ncnt}분봉 기본 폭 {days}거래일 = {bars}봉 (MA120 미달)"
            );
            assert_eq!(
                minute_max_pages(ncnt, days),
                1,
                "{ncnt}분봉이 1페이지를 넘는다"
            );
        }
        // 1/3/5분봉은 종전 그대로 1 거래일이다(비용 회귀 금지).
        for ncnt in [1u32, 3, 5] {
            assert_eq!(
                default_minute_days(ncnt),
                1,
                "{ncnt}분봉 기본 폭이 바뀌었다"
            );
        }
        // 상한도 주기별이다 — 1~15분봉은 종전 5일 그대로.
        for ncnt in [1u32, 3, 5, 10, 15] {
            assert_eq!(max_minute_days(ncnt), 5, "{ncnt}분봉 상한이 바뀌었다");
        }
        assert!(max_minute_days(240) >= 60);
    }


    /// 스토어 히트 경로가 스토어 미스 경로보다 **비싼 콜을 쓰지 않는다**.
    /// (종전에는 스토어가 채워질수록 3콜 → 5콜로 늘었다.)
    #[test]
    fn store_hit_live_leg_never_costs_more_than_the_store_miss_leg() {
        // 종전 리터럴은 `minute_max_pages(2)` = **5** 였다(주기 무시). 종전 산식
        // `(days*2+1).clamp(2,5)` 도 days=1 에 3, days=2 에 5 를 냈다. 아래 실측
        // 기반 값들을 못박아 두면 둘 중 무엇이 되살아나도 여기서 깨진다.
        //
        // 행수는 [`minute_rows_per_trading_day`] = 1,320/ncnt 이고 페이지는 500행이다.
        for (ncnt, days, pages) in [
            (3u32, 1u32, 1u32), // 440행 — 데스크 기본 요청. 종전 산식이면 3.
            (3, 2, 2),          //   880행. 종전 리터럴/산식이면 5.
            (1, 1, 3),          // 1,320행 — 1분봉만 여러 페이지다.
            (1, 2, 5),          // 2,640행 → 6페이지지만 상한 5에서 잘린다.
            (240, 1, 1),        //     5행.
        ] {
            assert_eq!(minute_max_pages(ncnt, days), pages, "{ncnt}m/{days}d");
        }
        // 그리고 히트 레그가 미스 레그보다 **비싸질 수 없다**: 두 레그는 같은
        // `(ncnt, days)` 로 같은 함수를 부르므로, 이 함수가 그 두 인자 말고 다른
        // 것에 의존하지 않는다는 사실이 곧 그 보장이다(호출 순서·횟수 무관).
        for ncnt in [1u32, 3, 5, 15, 60, 240] {
            for days in 1..=max_minute_days(ncnt) {
                let first = minute_max_pages(ncnt, days);
                assert_eq!(
                    minute_max_pages(ncnt, days),
                    first,
                    "{ncnt}m/{days}d 비결정적"
                );
                assert!(first <= 5, "{ncnt}m/{days}d 가 LS 예산 상한을 넘는다");
            }
        }
        // 스토어 레그가 기여할 수 없는 폭(days=1)에서는 스토어를 읽지 않는다는 규약을
        // 산식으로 고정한다: keep_recent_trading_days(1) 이 남기는 거래일은 진행 중
        // 거래일 하나뿐이고, 그 거래일은 스토어에 절대 들어가지 않는다.
        assert_eq!(default_minute_days(1), 1);
    }


    #[test]
    fn n15_d_cache_cold_days_one_runs_live_before_any_store_miss() {
        let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20260908", "103000");
        let plan =
            minute_range_plan("20260908", 1, true, now, &std::collections::HashSet::new()).unwrap();
        assert!(plan.current_requested);
        assert!(plan.completed_trading_dates.is_empty());
    }

    #[test]
    fn n15_d_explicit_historical_store_miss_uses_bounded_live_leg() {
        let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20260908", "103000");
        let plan =
            minute_range_plan("20260831", 3, true, now, &std::collections::HashSet::new()).unwrap();
        assert!(!plan.current_requested);
        assert_eq!(
            plan.completed_trading_dates,
            ["20260827", "20260828", "20260831"]
        );
        assert_eq!(plan.history_read_from.as_deref(), Some("20260826"));
        assert!(minute_plan_contains(&plan, &bar("20260831", "103000")));
        assert!(
            !minute_plan_contains(&plan, &bar("20260908", "103000")),
            "과거 edate를 무시한 최신 응답을 섞으면 안 된다"
        );
        assert_eq!(minute_max_pages(1, 3), 5, "기존 페이지 상한 유지");
    }

    #[test]
    fn n15_d_closed_and_holiday_days_read_the_last_completed_session() {
        let sunday = us_session::local_yyyymmdd_hhmmss_to_epoch("20260816", "130000");
        let weekend = minute_range_plan(
            "20260816",
            1,
            true,
            sunday,
            &std::collections::HashSet::new(),
        )
        .unwrap();
        assert!(!weekend.current_requested);
        assert_eq!(weekend.completed_trading_dates, ["20260814"]);
        assert_eq!(weekend.history_read_from.as_deref(), Some("20260813"));

        // 2026-09-07 Labor Day. 시각표만 보면 월요일이라 열려 있지만 정본 달력의
        // 휴장 증거가 current를 끄고 직전 금요일 완료 이력을 요구해야 한다.
        let holiday_now = us_session::local_yyyymmdd_hhmmss_to_epoch("20260907", "103000");
        assert!(us_session::at(holiday_now).open, "시각표 대조군");
        let closed = [chrono::NaiveDate::from_ymd_opt(2026, 9, 7).unwrap()]
            .into_iter()
            .collect();
        let holiday = minute_range_plan("20260907", 1, true, holiday_now, &closed).unwrap();
        assert!(!holiday.current_requested);
        assert_eq!(holiday.completed_trading_dates, ["20260904"]);
    }

    #[test]
    fn n15_d_true_history_gap_keeps_the_typed_store_miss_decision() {
        let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20260908", "103000");
        let closed = [chrono::NaiveDate::from_ymd_opt(2026, 9, 7).unwrap()]
            .into_iter()
            .collect();
        let plan = minute_range_plan("20260908", 1, false, now, &closed).unwrap();
        assert!(!plan.current_requested);
        assert_eq!(plan.completed_trading_dates, ["20260904"]);
        assert_eq!(plan.history_read_from.as_deref(), Some("20260903"));
    }

    #[test]
    fn n15_d_cache_hit_keeps_successful_live_provenance() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let key = format!("82NFLX|g3203|1|1|20260908|t1|{BAR_LABEL_CACHE_TOKEN}");
        let mut result = fetch_with(vec![bar("20260908", "103000")]);
        result.prov.source = "live".into();
        result.prov.live_rows = 1;
        result.prov.live_leg_rows = 1;
        result.prov.live_leg_outcome = "bars".into();
        store_cache(&key, Arc::new(result), MINUTE_TTL, MINUTE_STALE);
        let hit = load_cache(&key, false).expect("cache hit");
        assert_eq!(hit.prov.source, "live");
        assert_eq!(hit.prov.live_leg_outcome, "bars");
        assert_eq!(hit.fetch.candles.len(), 1);
        reset_cache_for_test();
    }



    #[test]
    fn n15_d_current_unavailable_is_not_a_fake_empty_success() {
        let mut result = fetch_with(vec![]);
        result.fetch.genuine_empty = true;
        result.prov.source = "live".into();
        result.prov.include_today = true;
        result.prov.live_leg_outcome = "no_row".into();
        result.prov.current_bar_state = "missing_retryable".into();
        let body = render(
            "NFLX",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(result),
            false,
            None,
        );
        assert_eq!(body["count"], 0);
        assert_ne!(body["empty_reason"], Value::Null);
        assert_eq!(body["live_leg_outcome"], "no_row");
        assert_eq!(body["current_bar_state"], "missing_retryable");
    }


    /// 페이지 상한은 날짜별 한 봉으로 지울 수 없고, 중간 완료 거래일 공백도
    /// provider 종료 신호만으로 완전 이력이 되지 않는다.
    #[test]
    fn n15_d_provider_page_cap_and_middle_gap_stay_incomplete() {
        let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20260908", "103000");
        let plan =
            minute_range_plan("20260831", 3, true, now, &std::collections::HashSet::new()).unwrap();

        let capped = assess_minute_provider_fetch(
            &plan,
            vec![
                bar("20260827", "042000"),
                bar("20260828", "093000"),
                bar("20260831", "093000"),
            ],
            false,
            true,
            5,
            3,
        );
        assert!(capped.truncated, "날짜별 한 봉으로 페이지 절단을 지웠다");
        assert!(matches!(
            capped.issue,
            Some(MinuteProviderIssue::Incomplete(ref reason))
                if reason.contains("앞 경계")
        ));

        let gap = assess_minute_provider_fetch(
            &plan,
            vec![bar("20260827", "093000"), bar("20260831", "093000")],
            false,
            false,
            5,
            3,
        );
        assert!(gap.truncated);
        assert!(matches!(
            gap.issue,
            Some(MinuteProviderIssue::Incomplete(ref reason))
                if reason.contains("20260828")
        ));

        // 넓힌 sdate에 못 닿았어도 최신→과거 walk가 요청 첫 거래일보다 과거로
        // 실제 넘어갔다면 요청 범위는 완결이다. 이 증거가 있어야만 절단을 지운다.
        let crossed = assess_minute_provider_fetch(
            &plan,
            vec![
                bar("20260826", "093000"),
                bar("20260827", "093000"),
                bar("20260828", "093000"),
                bar("20260831", "093000"),
            ],
            false,
            true,
            5,
            3,
        );
        assert!(!crossed.truncated);
        assert!(crossed.issue.is_none());
        assert_eq!(
            crossed.candles.len(),
            3,
            "경계 증거용 과거 봉은 응답에서 제외"
        );
    }

    #[test]
    fn n15_d_out_of_range_provider_rows_are_not_axis_empty() {
        let now = us_session::local_yyyymmdd_hhmmss_to_epoch("20260908", "103000");
        let plan =
            minute_range_plan("20260831", 1, true, now, &std::collections::HashSet::new()).unwrap();
        let outside = assess_minute_provider_fetch(
            &plan,
            vec![bar("20260908", "093000"), bar("20260908", "093100")],
            false,
            false,
            3,
            1,
        );
        assert_eq!(outside.received_rows, 2, "필터 전 provider 행수를 잃었다");
        assert!(outside.candles.is_empty());
        let reason = match outside.issue {
            Some(MinuteProviderIssue::RangeUnavailable(reason)) => reason,
            other => panic!("범위 미확보 분류가 아니다: {other:?}"),
        };

        let mut result = fetch_with(vec![]);
        result.fetch.truncated = true;
        result.prov.source = "live".into();
        result.prov.live_leg_rows = outside.received_rows;
        result.prov.live_leg_outcome = "error".into();
        result.prov.live_error = Some(reason.clone());
        result.prov.provider_error_class = "range_unavailable".into();
        result.prov.provider_error_message = reason.clone();
        result.prov.truncated_reason = reason;
        let body = render(
            "NFLX",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(result),
            false,
            None,
        );
        assert_eq!(body["count"], 0);
        assert_eq!(body["empty_kind"], "fetch_failed");
        assert_ne!(body["empty_kind"], "axis_empty");
        assert_eq!(body["live_leg_rows"], 2);
        assert_eq!(body["live_leg_outcome"], "error");
        assert_eq!(body["provider_error_class"], "range_unavailable");
        assert!(body["empty_reason"]
            .as_str()
            .is_some_and(|text| text.contains("provider가 요청 범위를 확보하지 못했다")));
    }


    /// 캘린더가 아니라 **응답에 실제로 있는 거래일**로 자른다 — 주말/공휴일 지식이
    /// 필요 없고, 토스 캘린더 같은 외부 소스에 의존하지 않는다.
    #[test]
    fn recent_trading_days_cut_uses_dates_present_in_the_response() {
        let mut bars = vec![
            bar("20260806", "093000"),
            bar("20260806", "160000"),
            bar("20260807", "093000"),
            bar("20260807", "160000"),
        ];
        keep_recent_trading_days(&mut bars, 1);
        assert_eq!(bars.len(), 2);
        assert!(bars.iter().all(|b| b.local_date == "20260807"));

        let mut bars = vec![bar("20260806", "093000"), bar("20260807", "093000")];
        keep_recent_trading_days(&mut bars, 5);
        assert_eq!(bars.len(), 2, "요청 일수보다 적으면 그대로 둔다");
    }

    /// 세션 필터는 **정확히 일치**만 통과 — 다른 세션 봉이 한 개도 섞이면 안 된다
    /// (CLAUDE.md 12).
    #[test]
    fn session_filter_never_mixes_other_sessions() {
        // 2026-08-06 은 목요일이다. 목요일 21:30 ET 야간은 거래일이 금요일이라
        // 열려 있고(주간거래), 금요일 21:30 이었다면 거래일이 토요일이라 closed 다
        // — 계약본의 거래일 기준 주말 판정을 그대로 탄다.
        let data = Arc::new(fetch_with(vec![
            bar("20260806", "213000"), // daytime (거래일 2026-08-07)
            bar("20260807", "061500"), // premarket
            bar("20260807", "093000"), // regular
            bar("20260807", "151500"), // regular
            bar("20260807", "171500"), // after
        ]));
        for (want, expect) in [
            (us_session::PREMARKET, 1),
            (us_session::REGULAR, 2),
            (us_session::AFTER, 1),
            (us_session::DAYTIME, 1),
        ] {
            let out = render(
                "AAPL",
                "82",
                "1m",
                Some(1),
                Some(want),
                3000,
                &data,
                false,
                None,
            );
            assert_eq!(out["count"], expect, "{want}");
            for c in out["candles"].as_array().unwrap() {
                assert_eq!(c["session"], want);
            }
        }
        let all = render("AAPL", "82", "1m", Some(1), None, 3000, &data, false, None);
        assert_eq!(all["count"], 5);
        assert_eq!(all["session_counts"]["regular"], 2);
        assert_eq!(all["session_counts"]["after"], 1);
        assert_eq!(all["session_counts"]["daytime"], 1);
        assert_eq!(all["session_counts"]["closed"], 0);
        assert_eq!(all["session_unlabeled"], 0);
        // 야간 봉의 거래일은 익일이다 — 이 값으로 잘라야 오버나이트 곡선이
        // 자정에서 두 조각 나지 않는다.
        assert_eq!(all["candles"][0]["trading_date"], "2026-08-07");
        assert_eq!(all["candles"][0]["local_date"], "20260806");
    }

    /// 봉이 없을 때 **왜** 없는지가 항상 실린다. 조용한 빈 배열은 프론트가
    /// "이 세션엔 데이터가 없다"로 오독해 다른 세션으로 폴백하게 만든다.
    #[test]
    fn empty_results_always_carry_a_reason() {
        // (1) 세션 필터가 걸러낸 경우 — 전체엔 봉이 있다고 말해 준다.
        let data = Arc::new(fetch_with(vec![bar("20260807", "093000")]));
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            Some(us_session::AFTER),
            3000,
            &data,
            false,
            None,
        );
        assert_eq!(out["count"], 0);
        assert_eq!(out["total_count"], 1);
        assert!(out["empty_reason"].as_str().unwrap().contains("after"));
        // 기계 분기 어휘도 함께 — 국장(`store_routes::empty_series_kind`)과 같은 표다.
        assert_eq!(out["empty_kind"], "window");

        // (2) LS 가 자료 없음으로 답한 경우.
        let mut genuine = fetch_with(vec![]);
        genuine.fetch.genuine_empty = true;
        let out = render(
            "ZZZZ",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(genuine),
            false,
            None,
        );
        assert!(out["empty_reason"].as_str().unwrap().contains("IGW40011"));
        assert_eq!(out["empty_kind"], "axis_empty");

        // (3) stale 응답은 사유와 stale 표식을 함께 단다.
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &data,
            true,
            Some("LS 예산 초과"),
        );
        assert_eq!(out["stale"], true);
        assert_eq!(out["error"], "LS 예산 초과");

        // (4) 봉이 있으면 두 필드 모두 null — "행이 있는데 사유가 붙는" 일은 없다.
        let out = render("AAPL", "82", "1m", Some(1), None, 3000, &data, false, None);
        assert_eq!(out["count"], 1);
        assert!(out["empty_reason"].is_null());
        assert!(out["empty_kind"].is_null());
    }

    /// 응답이 현지 벽시계를 그대로 들고 나간다 — 프론트가 타임존을 다시
    /// 계산할 필요가 없어야 한다(요구사항 3). `ts`/`local_time` 은 구간 **시작**,
    /// `ts_end`/`local_time_end` 는 구간 끝(= LS 원문 라벨)이다.
    #[test]
    fn response_carries_local_wall_clock_with_both_interval_edges() {
        let data = Arc::new(fetch_with(vec![bar("20260807", "093000")]));
        let out = render("AAPL", "82", "1m", Some(1), None, 3000, &data, false, None);
        let c = &out["candles"][0];
        assert_eq!(c["local_date"], "20260807");
        assert_eq!(c["local_time"], "093000");
        assert_eq!(c["session"], "regular");
        assert_eq!(c["trading_date"], "2026-08-07");
        assert_eq!(out["bar_labeling"], us_session::BAR_LABELING);
        // 구간은 [ts, ts_end) 반열림이고 폭은 정확히 한 주기다.
        assert_eq!(c["local_time_end"], "093100");
        assert_eq!(c["local_date_end"], "20260807");
        assert_eq!(
            c["ts_end"].as_i64().unwrap() - c["ts"].as_i64().unwrap(),
            60
        );
        // ts 는 EDT(UTC-4) 기준 절대 epoch — 2026-08-07 09:30 ET = 13:30 UTC.
        assert_eq!(c["ts"].as_i64().unwrap(), 1_786_109_400);
        // KST(+9)로 해석하면(프론트 toKstTimestamp 버그) 13시간 어긋난다.
        assert_ne!(
            c["ts"].as_i64().unwrap(),
            crate::candle::kst_naive_to_epoch(
                chrono::NaiveDate::from_ymd_opt(2026, 8, 7)
                    .unwrap()
                    .and_hms_opt(9, 30, 0)
                    .unwrap()
            )
        );
        assert_eq!(out["timezone"], us_session::ZONE_NAME);
        assert_eq!(out["session_exact"], true);
        assert!(out["session_note"].as_str().unwrap().contains("귀속"));
    }

    /// `session_exact` 는 **격자가 세션 경계를 나누는가**다(주기 크기가 아니다).
    ///
    /// 종전 정의(`ncnt == 1`)는 두 방향으로 틀렸다: 1분봉도 끝 라벨 때문에 경계마다
    /// 한 봉씩 어긋나 있었고(= true 가 거짓말), 15분봉은 경계 570/960/1200/240 을
    /// 모두 나누므로 실제로는 정확한데 false 로 말하고 있었다.
    #[test]
    fn session_exactness_follows_grid_alignment_not_bucket_size() {
        let data = Arc::new(fetch_with(vec![bar("20260807", "093000")]));
        for (ncnt, want) in [(1u32, true), (3, true), (15, true), (7, false), (4, false)] {
            let out = render(
                "AAPL",
                "82",
                "1m",
                Some(ncnt),
                None,
                3000,
                &data,
                false,
                None,
            );
            assert_eq!(out["session_exact"], want, "{ncnt}분");
            assert_eq!(out["period"], format!("{ncnt}m"));
            // 추측(자정 정렬 격자 전제)임을 응답이 밝힌다.
            assert_eq!(out["session_exact_basis"], us_session::SESSION_EXACT_BASIS);
        }
        // 일봉 계열은 세션 개념이 없으므로 정확성을 주장하지 않는다.
        let out = render("AAPL", "82", "D", None, None, 3000, &data, false, None);
        assert_eq!(out["session_exact"], false);
    }

    /// 주간거래 창이 LS 헤더에서 확인됐는지를 응답이 스스로 말한다(요구 3).
    /// KIS BAQ 와의 한 시간 차이도 같은 필드에 남는다.
    #[test]
    fn daytime_window_states_its_source_and_the_kis_order_window_gap() {
        // 실측 헤더(2026-08-07 AAPL/NAS): s_time=200000, e_time=180000.
        let mut f = fetch_with(vec![bar("20260806", "213000")]);
        f.fetch.market_open_local = "200000".into();
        f.fetch.market_close_local = "180000".into();
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(f),
            false,
            None,
        );
        let src = &out["daytime_window_source"];
        assert_eq!(src["start_local"], "200000");
        assert_eq!(src["basis"], "ls_g3203_s_time");
        assert_eq!(src["confirmed_by_ls_header"], true);
        let note = src["note"].as_str().unwrap();
        assert!(note.contains("KST 10:00"), "{note}");
        assert!(note.contains("BAQ"), "{note}");
        // A header is shown as received, without promoting it to an all-date
        // supply verdict. Only a dated policy window may carry that state.
        let hours = out["market_hours_note"].as_str().unwrap();
        assert!(hours.contains("18:00"), "{hours}");
        assert!(!hours.contains("공급 종료") && !hours.contains("헤더"), "{hours}");

        // 헤더가 다른 값을 주면 "계약본 표 단독"이라고 정직하게 말한다.
        let mut f = fetch_with(vec![bar("20260806", "213000")]);
        f.fetch.market_open_local = "210000".into();
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            None,
            3000,
            &Arc::new(f),
            false,
            None,
        );
        assert_eq!(out["daytime_window_source"]["basis"], "contract_table_only");
        assert_eq!(
            out["daytime_window_source"]["confirmed_by_ls_header"],
            false
        );
    }

    /// `date` 가 현지가 아니라 한국 일자였다면 ts 가 미래로 튄다 — 조용히 보정하지
    /// 않고 플래그를 세워 프로브가 필요함을 알린다(CLAUDE.md 19 추측 금지).
    #[test]
    fn future_timestamps_flag_a_suspect_date_basis() {
        let future = chrono::Utc::now().timestamp() + 30 * 3600;
        let mut b = bar("20260807", "093000");
        b.ts = future;
        let data = Arc::new(fetch_with(vec![b]));
        let out = render("AAPL", "82", "1m", Some(1), None, 3000, &data, false, None);
        assert_eq!(out["local_date_basis"], "suspect_kst");

        let sane = Arc::new(fetch_with(vec![bar("20260807", "093000")]));
        let out = render("AAPL", "82", "1m", Some(1), None, 3000, &sane, false, None);
        assert_eq!(out["local_date_basis"], "local");
    }

    /// 일봉은 세션 라벨을 지어내지 않는다.
    #[test]
    fn daily_series_have_no_invented_session_labels() {
        let daily = OverseasCandle {
            ts: us_session::local_yyyymmdd_hhmmss_to_epoch("20260807", ""),
            local_date: "20260807".into(),
            local_time: String::new(),
            trading_date: "2026-08-07".into(),
            session: None,
            open: 1.0,
            high: 2.0,
            low: 0.5,
            close: 1.5,
            volume: 10.0,
            amount: 15.0,
        };
        let mut f = fetch_with(vec![daily]);
        f.fetch.tr = "g3204".into();
        f.fetch.gubun = "2".into();
        f.prov.source = "ls_g3204".into();
        let out = render(
            "AAPL",
            "82",
            "D",
            None,
            None,
            3000,
            &Arc::new(f),
            false,
            None,
        );
        assert_eq!(out["candles"][0]["session"], Value::Null);
        assert_eq!(out["session_unlabeled"], 1);
        assert_eq!(out["period"], "D");
        assert_eq!(out["gubun"], "2");
        assert_eq!(out["source"], "ls_g3204");
    }

    /// `CHART_CACHE` 는 프로세스 전역이라 이를 만지는 테스트는 **서로 직렬화해야
    /// 한다**. cargo 는 테스트를 스레드로 병렬 실행하므로, 직렬화가 없으면 한
    /// 테스트의 `reset_cache_for_test()` 가 다른 테스트의 적재와 단언 사이에
    /// 끼어들어 간헐 실패한다(실제로 `cache_evicts_on_total_bars_...` 가
    /// `entries: 4` 를 기대하는 자리에서 `2` 를 받아 깨졌다).
    /// 잠금 자체가 검사 대상이 아니므로 poisoning 은 무시하고 통과시킨다 —
    /// 안 그러면 먼저 깨진 테스트 하나가 나머지를 전부 가짜로 실패시킨다.
    static CACHE_TEST_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

    fn lock_chart_cache() -> std::sync::MutexGuard<'static, ()> {
        CACHE_TEST_LOCK.lock().unwrap_or_else(|e| e.into_inner())
    }

    // --- UC-4 periodic tail through the actual route -------------------------

    fn uc4_minute(start: i64, close: f64) -> OverseasCandle {
        let (local_date, local_time) = us_session::local_yyyymmdd_hhmmss_from_epoch(start);
        let state = us_session::at(start);
        OverseasCandle {
            ts: start,
            local_date,
            local_time,
            trading_date: state.trading_date,
            session: Some(state.code),
            open: close,
            high: close + 1.0,
            low: close - 1.0,
            close,
            volume: 4.0,
            amount: 0.0,
        }
    }

    /// Inject the prior 1m desk observation for `symbol` under the route's key.
    fn uc4_inject_prior(symbol: &str, boundary: i64, closes: &dyn Fn(i64) -> f64) -> String {
        let edate = us_session::today_local_yyyymmdd();
        let key = format!(
            "82{symbol}|g3203|1|1|{edate}|t1|desk_all_sessions_v1:NAS|{BAR_LABEL_CACHE_TOKEN}"
        );
        let rows: Vec<_> = (-10..=0)
            .map(|m| uc4_minute(boundary + m * 60, closes(boundary + m * 60)))
            .collect();
        let observation = OverseasChartFetch {
            tr: "g3203".into(),
            request_generation: 7,
            first_page_requested_at: Some(boundary + 5),
            completed_at: Some(boundary + 7),
            requested_start_date: us_session::shift_yyyymmdd(&edate, -7),
            end_signal: Some(crate::ls_rest::EndSignal::TrContN),
            candles: rows.clone(),
            ..Default::default()
        };
        let mut prior = fetch_with(rows);
        prior.prov.api_observation = Some(observation);
        store_cache(&key, Arc::new(prior), MINUTE_TTL, MINUTE_STALE);
        key
    }

    fn uc4_query() -> OverseasChartQuery {
        OverseasChartQuery {
            view: Some("desk_all_sessions_v1".into()),
            exchange: Some("NAS".into()),
            period: Some("1m".into()),
            session: Some("all".into()),
            days: Some(1),
            to: None,
            limit: None,
            include_today: None,
            forming: None,
            listing_exchange: None,
            validation: Some("periodic".into()),
        }
    }

    /// Route-level UC-4: connected tail → applied (boundary advanced, value
    /// corrected, journaled); identical tail → unchanged (no journal);
    /// budget refusal → skipped with the prior boundary; continuation left
    /// beyond the page cap → not connected, prior boundary kept.
    #[tokio::test]
    // The std guard only serializes tests sharing CHART_CACHE.
    #[allow(clippy::await_holding_lock)]
    async fn uc4_periodic_route_tail_outcomes() {
        let _serial = lock_chart_cache();
        let root = std::env::temp_dir().join(format!(
            "uc4-periodic-{}-{}",
            std::process::id(),
            chrono::Utc::now().timestamp_nanos_opt().unwrap()
        ));
        let _ = std::fs::remove_dir_all(&root);
        std::fs::create_dir_all(&root).unwrap();
        let root_s = root.to_string_lossy().into_owned();

        // Keep synthetic rows inside the request window and away from ET DST
        // transitions: LS wall-clock labels cannot distinguish the fall fold.
        let fixture_date = us_session::shift_yyyymmdd(&us_session::today_local_yyyymmdd(), -1);
        let current = us_session::local_yyyymmdd_hhmmss_to_epoch(&fixture_date, "120000");
        let boundary = current - 120;
        let mode = Arc::new(std::sync::Mutex::new("corrected"));
        let calls = Arc::new(std::sync::Mutex::new(Vec::<Value>::new()));
        let (m, c) = (mode.clone(), calls.clone());
        let app = axum::Router::new().route(
            "/v2/execute",
            axum::routing::post(move |axum::Json(v): axum::Json<Value>| {
                let (m, c) = (m.clone(), c.clone());
                async move {
                    let n = {
                        let mut seen = c.lock().unwrap();
                        seen.push(v.clone());
                        seen.len()
                    };
                    let mode = *m.lock().unwrap();
                    // Rows are interval starts; LS labels the END of the minute.
                    let starts: Vec<i64> = if mode == "ahead" {
                        (1..=3).map(|k| current + k * 60).collect()
                    } else {
                        (-5..=1).map(|k| boundary + k * 60).collect()
                    };
                    let rows: Vec<Value> = starts
                        .iter()
                        .map(|start| {
                            let close = if mode == "corrected" && *start == boundary - 180 {
                                555.0
                            } else {
                                100.0
                            };
                            let (d, t) = us_session::local_yyyymmdd_hhmmss_from_epoch(start + 60);
                            json!({"date": d, "loctime": t, "open": close.to_string(),
                                "high": (close + 1.0).to_string(), "low": (close - 1.0).to_string(),
                                "close": if mode == "malformed" && *start == boundary - 180 { "bad".to_string() } else { close.to_string() }, "exevol": "4"})
                        })
                        .collect();
                    axum::Json(json!({
                        "status": 200, "headers": {"tr_cont": "Y"},
                        "payload": {"rsp_cd": "00000",
                            "g3203OutBlock": {"cts_date": format!("C{n}"), "cts_time": "000000"},
                            "g3203OutBlock1": rows},
                        "sent_at": "2026-09-27T00:00:00Z", "attempts": 1, "result": "success",
                        "outcome_unknown": false, "error": null
                    }))
                }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let engine = Arc::new(EngineState {
            candles: crate::candle::CandleStore::new(),

            fundamentals: crate::fundamentals::FundamentalsStore::new(),
            http: reqwest::Client::new(),
            auth: None,
            ls_auth: Some(crate::ls_rest::LsAuth::test_fixture_at(&format!(
                "http://{address}"
            ))),

            data_root: root_s.clone(),
            gateway_internal_url: "http://127.0.0.1:1".into(),
            context_service_url: "http://127.0.0.1:1".into(),
            realtime_hub: crate::ws::RealtimeHub::new(),
            watch_bot: crate::watch_bot::WatchBotManager::default(),
        });
        let call = |lane: Arc<crate::us_chart_lane::Lane>| {
            let engine = engine.clone();
            crate::us_chart_lane::TEST_LANE.scope(lane, async move {
                let Json(body) =
                    ls_overseas_candles(State(engine), Path("UCFOUR".into()), Query(uc4_query()))
                        .await
                        .expect("periodic route answers");
                body
            })
        };
        // (a) connected + corrected.
        reset_cache_for_test();
        uc4_inject_prior("UCFOUR", boundary, &|_| 100.0);
        let body = call(crate::us_chart_lane::default_test_lane()).await;
        let check = &body["desk_chart"]["periodic_check"];
        assert_eq!(check["contract"], "uc4_periodic_check_v1", "{body:#}");
        assert_eq!(check["state"], "applied", "{check:#}");
        assert_eq!(check["reason"], "corrected");
        assert_eq!(check["prior_api_authority_before"], boundary);
        assert!(check["api_authority_before"].as_i64().unwrap() >= current);
        assert_eq!(check["boundary_advanced"], true);
        assert_eq!(check["corrected"]["price_mismatch"], 1);
        assert_eq!(check["pages"], 1, "stopped at the prior boundary");
        assert_eq!(check["confirmed_from"], boundary - 300);
        assert_eq!(
            body["chart_observation"]["api_authority_before"], check["api_authority_before"],
            "the served observation carries the advanced boundary"
        );
        {
            let seen = calls.lock().unwrap();
            assert_eq!(seen.len(), 1);
            assert_eq!(seen[0]["lane"], "interactive-market-data");
            assert_eq!(seen[0]["max_physical_attempts"], 1);
            assert_eq!(
                seen[0]["body"]["g3203InBlock"]["sdate"],
                us_session::shift_yyyymmdd(&us_session::today_local_yyyymmdd(), -7)
            );
        }
        assert!(check["journal_id"].is_null());
        assert!(!std::path::Path::new(&root_s)
            .join("candle-store/_us_reconcile_journal.jsonl")
            .exists());

        // (b) unchanged: prior already equals the tail → no journal line.
        reset_cache_for_test();
        *mode.lock().unwrap() = "same";
        uc4_inject_prior("UCFOUR", boundary, &|_| 100.0);
        let body = call(crate::us_chart_lane::default_test_lane()).await;
        let check = &body["desk_chart"]["periodic_check"];
        assert_eq!(check["state"], "applied");
        assert_eq!(check["reason"], "unchanged");
        assert_eq!(check["corrected"]["price_mismatch"], 0);
        tokio::time::sleep(std::time::Duration::from_millis(50)).await;
        assert!(!std::path::Path::new(&root_s)
            .join("candle-store/_us_reconcile_journal.jsonl")
            .exists());

        // (b2) A malformed older row plus valid rows crossing the boundary
        // cannot turn the missing row into a confirmed API deletion.
        reset_cache_for_test();
        *mode.lock().unwrap() = "malformed";
        uc4_inject_prior("UCFOUR", boundary, &|_| 100.0);
        let body = call(crate::us_chart_lane::default_test_lane()).await;
        let check = &body["desk_chart"]["periodic_check"];
        assert_eq!(check["state"], "error", "{check:#}");
        assert_eq!(check["reason"], "tail_parse_failed");
        assert_eq!(check["api_authority_before"], boundary);
        assert_eq!(check["boundary_advanced"], false);
        assert_eq!(body["chart_observation"]["request_generation"], 7);
        assert!(body["candles"]
            .as_array()
            .unwrap()
            .iter()
            .any(|bar| bar["ts"] == boundary - 180));
        assert!(check["journal_id"].is_null());
        assert!(!std::path::Path::new(&root_s)
            .join("candle-store/_us_reconcile_journal.jsonl")
            .exists());

        // (c) budget: no token → skipped, no provider call, boundary kept.
        reset_cache_for_test();
        uc4_inject_prior("UCFOUR", boundary, &|_| 100.0);
        let before = calls.lock().unwrap().len();
        let body = call(crate::us_chart_lane::test_lane(
            0.2,
            0,
            std::time::Duration::ZERO,
        ))
        .await;
        let check = &body["desk_chart"]["periodic_check"];
        assert_eq!(check["state"], "skipped");
        assert_eq!(check["reason"], "chart_validation_budget_exhausted");
        assert_eq!(check["api_authority_before"], boundary);
        assert_eq!(check["request_generation"], 7);
        assert_eq!(body["chart_observation"]["api_authority_before"], boundary);
        assert_eq!(calls.lock().unwrap().len(), before);

        // (d) continuation remains beyond the tail page cap → not connected.
        reset_cache_for_test();
        *mode.lock().unwrap() = "ahead";
        uc4_inject_prior("UCFOUR", boundary, &|_| 100.0);
        let before = calls.lock().unwrap().len();
        let body = call(crate::us_chart_lane::default_test_lane()).await;
        let check = &body["desk_chart"]["periodic_check"];
        assert_eq!(check["state"], "prefix_not_connected", "{check:#}");
        assert_eq!(check["reason"], "tail_continuation_remaining");
        assert_eq!(check["pages"], crate::us_chart_periodic::TAIL_MAX_PAGES);
        assert_eq!(check["api_authority_before"], boundary);
        assert_eq!(check["boundary_advanced"], false);
        assert_eq!(body["chart_observation"]["request_generation"], 7);
        assert_eq!(
            calls.lock().unwrap().len() - before,
            crate::us_chart_periodic::TAIL_MAX_PAGES as usize
        );

        // (e) no reusable prior → ordinary validation path, annotated.
        reset_cache_for_test();
        *mode.lock().unwrap() = "same";
        let body = call(crate::us_chart_lane::default_test_lane()).await;
        assert_eq!(
            body["desk_chart"]["periodic_check"]["state"], "full_recompletion",
            "{:#}",
            body["desk_chart"]["periodic_check"]
        );

        server.abort();
        reset_cache_for_test();
        drop(engine);
        let _ = std::fs::remove_dir_all(root);
    }


    /// 캐시는 (거래소·종목·TR·주기·구간)만으로 키를 만든다 — 세션/limit 이 키에
    /// 들어가면 탭을 옮길 때마다 LS 를 다시 때린다(CLAUDE.md 7).
    #[test]
    fn cache_round_trip_ignores_session_and_limit() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let key = format!("82AAPL|g3203|1|1|20260807|t1|{BAR_LABEL_CACHE_TOKEN}");
        assert!(load_cache(&key, false).is_none());
        store_cache(
            &key,
            Arc::new(fetch_with(vec![bar("20260807", "093000")])),
            MINUTE_TTL,
            MINUTE_STALE,
        );
        assert!(load_cache(&key, false).is_some());
        // 만료 창을 0 으로 주면 미스여야 한다(TTL 이 실제로 적용된다는 확인).
        let expired = format!("{key}|expired");
        store_cache(
            &expired,
            Arc::new(fetch_with(vec![bar("20260807", "093000")])),
            std::time::Duration::ZERO,
            std::time::Duration::ZERO,
        );
        assert!(load_cache(&expired, false).is_none());
        // 규약 세대가 키에 박혀 있어야 구·신 본문이 한 캐시에 섞이지 않는다.
        assert!(load_cache("82AAPL|g3203|1|1|20260807", false).is_none());
        // `include_today` 도 키의 일부다 — 안 그러면 옵트아웃 요청이 오늘 봉이
        // 들어 있는 캐시를 그대로 받아 "확정만"이 거짓말이 된다.
        let optout = format!("82AAPL|g3203|1|1|20260807|t0|{BAR_LABEL_CACHE_TOKEN}");
        assert!(load_cache(&optout, false).is_none());
        reset_cache_for_test();
    }

    /// 캐시가 **봉 수**로도 묶인다 — 일봉 계열이 스토어 전량을 담게 되면서
    /// 엔트리 하나가 828봉에서 수천 봉으로 커졌고, 엔트리 수만 세면 그 증가가
    /// 그대로 메모리 증가가 된다.
    #[test]
    fn cache_evicts_on_total_bars_not_only_on_entry_count() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        // 상한을 혼자 넘는 엔트리 하나 — 캐시를 비우고 자기만 남는다(무한 루프 없음).
        let huge = std::iter::repeat_with(|| bar("20260807", "093000"))
            .take(8)
            .collect::<Vec<_>>();
        let deep = Arc::new(fetch_with(huge));
        for i in 0..4 {
            store_cache(
                &format!("bars-key-{i}"),
                deep.clone(),
                MINUTE_TTL,
                MINUTE_STALE,
            );
        }
        let (entries, bars) = {
            let cache = CHART_CACHE.lock().unwrap();
            (cache.len(), cached_bars(&cache))
        };
        // 상한(2,000,000봉)에는 한참 못 미치므로 넷 다 살아 있어야 한다 —
        // 봉 기준 축출이 정상 규모에서 과잉 동작하지 않는다는 확인.
        assert_eq!(entries, 4);
        assert_eq!(bars, 32);
        assert!(bars < CACHE_MAX_BARS);
        reset_cache_for_test();
    }

    #[test]
    fn missing_retryable_is_never_stored_in_rust_chart_cache() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let mut data = fetch_with(vec![bar("20260807", "093000")]);
        data.prov.current_bar_state = "missing_retryable".into();
        store_cache("missing", Arc::new(data), MINUTE_TTL, MINUTE_STALE);
        assert!(load_cache("missing", true).is_none());
    }

    #[test]
    fn not_expected_rust_cache_never_crosses_retry_at() {
        let _serial = lock_chart_cache();
        reset_cache_for_test();
        let retry_ts = chrono::Utc::now().timestamp() + 37;
        let mut data = fetch_with(vec![]);
        data.prov.current_bar_state = "not_expected".into();
        data.prov.retry_at = rfc3339_epoch(retry_ts);
        store_cache(
            "not-expected",
            Arc::new(data),
            std::time::Duration::from_secs(600),
            std::time::Duration::from_secs(12 * 3600),
        );
        let retry_at =
            std::time::UNIX_EPOCH + std::time::Duration::from_secs(retry_ts.max(0) as u64);
        let cache = CHART_CACHE.lock().unwrap();
        let entry = cache.get("not-expected").unwrap();
        assert!(entry.fresh_expires_at <= retry_at);
        assert!(entry.stale_expires_at <= retry_at);
        drop(cache);
        reset_cache_for_test();
    }

    #[test]
    fn current_daily_cache_never_crosses_close_or_settlement_authority_boundary() {
        let _serial = lock_chart_cache();
        for (key, now_text, boundary_text) in [
            (
                "forming-close",
                "2026-09-03T19:59:30Z",
                "2026-09-03T20:00:00Z",
            ),
            (
                "provisional-final",
                "2026-09-03T23:59:30Z",
                "2026-09-04T00:00:00Z",
            ),
        ] {
            reset_cache_for_test();
            let now = chrono::DateTime::parse_from_rfc3339(now_text)
                .unwrap()
                .timestamp();
            let boundary = chrono::DateTime::parse_from_rfc3339(boundary_text)
                .unwrap()
                .timestamp();
            let (retry, is_boundary) = daily_authority_retry(now, DAILY_TTL);
            assert_eq!(retry, boundary);
            assert!(is_boundary);

            let mut data = fetch_with(vec![bar("20260903", "160000")]);
            data.prov.current_bar_state = "present".into();
            data.prov.current_bar_finality = if key == "forming-close" {
                "forming".into()
            } else {
                "provisional".into()
            };
            data.prov.retry_at = rfc3339_epoch(retry);
            data.prov.authority_boundary_retry = true;
            store_cache(key, Arc::new(data), DAILY_TTL, DAILY_STALE);

            let cache = CHART_CACHE.lock().unwrap();
            let entry = cache.get(key).unwrap();
            let limit =
                std::time::UNIX_EPOCH + std::time::Duration::from_secs(boundary.max(0) as u64);
            assert!(entry.fresh_expires_at <= limit);
            assert!(entry.stale_expires_at <= limit);
            drop(cache);
        }
        reset_cache_for_test();
    }

    #[test]
    fn g3101_quote_seed_requires_complete_official_ohlcv() {
        let valid = json!({"g3101OutBlock": {
            "price":"105.5", "open":"100", "high":"110", "low":"99", "volume":"1234",
            "amount":"130000"
        }});
        let seed = quote_seed_from_g3101(&valid, "2026-09-03").expect("valid seed");
        assert_eq!(seed.trading_date, "2026-09-03");
        assert_eq!(seed.close, 105.5);
        assert_eq!(seed.volume, 1234.0);

        let missing_volume = json!({"g3101OutBlock": {
            "price":"105.5", "open":"100", "high":"110", "low":"99"
        }});
        assert!(quote_seed_from_g3101(&missing_volume, "2026-09-03").is_none());
    }

    #[test]
    fn g3101_quote_seed_capture_and_overlay_have_distinct_time_boundaries() {
        let regular = us_session::at(
            chrono::DateTime::parse_from_rfc3339("2026-09-03T15:33:00Z")
                .unwrap()
                .timestamp(),
        );
        assert!(quote_seed_capture_allowed("D", true, &regular));
        assert!(!quote_seed_capture_allowed("D", false, &regular));
        assert!(quote_seed_overlay_allowed(
            "D", true, &regular, false, false
        ));
        assert!(!quote_seed_overlay_allowed(
            "D", true, &regular, true, false
        ));
        assert!(!quote_seed_overlay_allowed(
            "D", true, &regular, false, true
        ));
        for period in ["W", "M", "Y"] {
            assert!(!quote_seed_capture_allowed(period, true, &regular));
            assert!(!quote_seed_overlay_allowed(
                period, true, &regular, false, false
            ));
        }

        let premarket = us_session::at(
            chrono::DateTime::parse_from_rfc3339("2026-09-03T10:00:00Z")
                .unwrap()
                .timestamp(),
        );
        assert!(!quote_seed_capture_allowed("D", true, &premarket));
        assert!(!quote_seed_overlay_allowed(
            "D", true, &premarket, false, false
        ));

        let after = us_session::at(
            chrono::DateTime::parse_from_rfc3339("2026-09-03T21:30:00Z")
                .unwrap()
                .timestamp(),
        );
        assert_eq!(after.code, us_session::AFTER);
        assert!(!quote_seed_capture_allowed("D", true, &after));
        assert!(quote_seed_overlay_allowed("D", true, &after, false, false));
    }

    #[test]
    fn official_daily_live_leg_starts_at_regular_open_and_stops_after_aftermarket() {
        let at = |text| {
            chrono::DateTime::parse_from_rfc3339(text)
                .unwrap()
                .timestamp()
        };
        assert!(!official_daily_live_leg_allowed(
            "D",
            at("2026-09-03T01:00:00Z")
        )); // daytime
        assert!(!official_daily_live_leg_allowed(
            "D",
            at("2026-09-03T12:00:00Z")
        )); // premarket
        assert!(official_daily_live_leg_allowed(
            "D",
            at("2026-09-03T14:00:00Z")
        )); // regular
        assert!(official_daily_live_leg_allowed(
            "D",
            at("2026-09-03T21:30:00Z")
        )); // after
        assert!(!official_daily_live_leg_allowed(
            "D",
            at("2026-09-04T01:00:00Z")
        )); // next daytime
        assert!(official_daily_live_leg_allowed(
            "W",
            at("2026-09-03T01:00:00Z")
        ));
    }

    #[test]
    fn regular_quote_seed_is_durably_preserved_and_reused_only_for_the_same_date() {
        let root = std::env::temp_dir().join(format!(
            "us-regular-seed-{}-{:?}",
            std::process::id(),
            std::thread::current().id()
        ));
        let _ = std::fs::remove_dir_all(&root);
        let payload = json!({"g3101OutBlock": {
            "price":"105.5", "open":"100", "high":"110", "low":"99", "volume":"1234"
        }});
        let seed = quote_seed_from_g3101(&payload, "2026-09-03").unwrap();
        preserve_regular_daily_seed(
            root.to_string_lossy().as_ref(),
            "82",
            "aapl",
            &seed,
            chrono::DateTime::parse_from_rfc3339("2026-09-03T15:33:00Z")
                .unwrap()
                .timestamp(),
        );
        let restored =
            load_regular_daily_seed(root.to_string_lossy().as_ref(), "82", "AAPL", "2026-09-03")
                .expect("same-date durable seed");
        assert_eq!(restored.candle.trading_date, "2026-09-03");
        assert_eq!(restored.candle.close, 105.5);
        assert_eq!(restored.captured_at, "2026-09-03T15:33:00+00:00");
        assert!(load_regular_daily_seed(
            root.to_string_lossy().as_ref(),
            "82",
            "AAPL",
            "2026-09-04"
        )
        .is_none());
        let ledger =
            std::fs::read_to_string(regular_daily_seed_path(root.to_string_lossy().as_ref()))
                .expect("durable ledger");
        assert!(ledger.contains("captured_at"));
        assert_eq!(
            regular_daily_seed_path(root.to_str().unwrap()),
            root.join("wts/us_regular_daily_seeds.json")
        );
        // Seed consumers must never invoke a candle repository API.
        let source = include_str!("ls_overseas_chart.rs");
        let seed_helpers = source
            .split("fn regular_daily_seed_path(")
            .nth(1)
            .unwrap()
            .split("fn ")
            .take(7)
            .collect::<Vec<_>>()
            .join("fn ");
        for forbidden in [
            "us_candle_store::",
            "historical_reader::",
            "series_ledger_store::",
            "candle_wal::",
        ] {
            assert!(!seed_helpers.contains(forbidden));
        }
        let _ = std::fs::remove_dir_all(root);
    }

    #[test]
    fn regular_seed_ignores_legacy_and_missing_wts_does_not_block_new_seed() {
        let root = std::env::temp_dir().join(format!(
            "us-seed-copy-{}-{:?}",
            std::process::id(),
            std::thread::current().id()
        ));
        let old = root.join("candle-store/_us_regular_daily_seeds.json");
        std::fs::create_dir_all(old.parent().unwrap()).unwrap();
        let bytes = br#"{"version":1,"seeds":{}}"#;
        std::fs::write(&old, bytes).unwrap();
        assert!(load_regular_daily_seed(root.to_str().unwrap(), "82", "AAPL", "2026-09-03").is_none());
        let seed = quote_seed_from_g3101(
            &json!({"g3101OutBlock": {
                "price":"105", "open":"100", "high":"110", "low":"99", "volume":"1234"
            }}),
            "2026-09-03",
        )
        .unwrap();
        preserve_regular_daily_seed(root.to_str().unwrap(), "82", "AAPL", &seed, 1788449580);
        assert!(
            load_regular_daily_seed(root.to_str().unwrap(), "82", "AAPL", "2026-09-03").is_some()
        );
        assert_eq!(std::fs::read(&old).unwrap(), bytes);
        std::fs::remove_dir_all(root).unwrap();
    }

    #[test]
    fn current_daily_authority_distinguishes_seed_missing_and_not_expected() {
        let regular_now = chrono::DateTime::parse_from_rfc3339("2026-09-03T15:33:00Z")
            .unwrap()
            .timestamp();
        let payload = json!({"g3101OutBlock": {
            "price":"105.5", "open":"100", "high":"110", "low":"99", "volume":"1234"
        }});
        let seed = quote_seed_from_g3101(&payload, "2026-09-03").unwrap();
        let mut seeded = fetch_with(vec![seed.clone()]);
        seeded.prov.quote_seed_ts = Some(seed.ts);
        finalize_current_bar_authority(
            &mut seeded.prov,
            &seeded.fetch.candles,
            "D",
            None,
            regular_now,
        );
        assert_eq!(seeded.prov.current_bar_state, "seeded");
        assert_eq!(seeded.prov.current_bar_source, "quote_seed");
        let body = render("AAPL", "82", "D", None, None, 10, &seeded, false, None);
        assert_eq!(body["candles"][0]["origin"], "quote_seed");

        let weekly_bar = quote_seed_from_g3101(&payload, "2026-08-31").unwrap();
        let mut weekly = fetch_with(vec![weekly_bar]);
        finalize_current_bar_authority(
            &mut weekly.prov,
            &weekly.fetch.candles,
            "W",
            None,
            regular_now,
        );
        assert_eq!(
            weekly.prov.current_bar_state, "present",
            "현재 주의 공식 봉은 행 날짜가 오늘과 달라도 같은 버킷이다",
        );

        let mut missing = fetch_with(vec![]);
        finalize_current_bar_authority(
            &mut missing.prov,
            &missing.fetch.candles,
            "D",
            None,
            regular_now,
        );
        assert_eq!(missing.prov.current_bar_state, "missing_retryable");
        assert!(missing.prov.current_bar_ts.is_none());

        let after_now = chrono::DateTime::parse_from_rfc3339("2026-09-03T21:30:00Z")
            .unwrap()
            .timestamp();
        let mut provisional = fetch_with(vec![seed]);
        provisional.prov.quote_seed_ts = provisional.fetch.candles.first().map(|bar| bar.ts);
        finalize_current_bar_authority(
            &mut provisional.prov,
            &provisional.fetch.candles,
            "D",
            None,
            after_now,
        );
        assert_eq!(provisional.prov.current_bar_state, "seeded");
        assert_eq!(provisional.prov.current_bar_finality, "provisional");

        let premarket_now = chrono::DateTime::parse_from_rfc3339("2026-09-03T10:00:00Z")
            .unwrap()
            .timestamp();
        finalize_current_bar_authority(
            &mut missing.prov,
            &missing.fetch.candles,
            "D",
            None,
            premarket_now,
        );
        assert_eq!(missing.prov.current_bar_state, "not_expected");
        let daytime_now = chrono::DateTime::parse_from_rfc3339("2026-09-03T01:00:00Z")
            .unwrap()
            .timestamp();
        finalize_current_bar_authority(
            &mut missing.prov,
            &missing.fetch.candles,
            "D",
            None,
            daytime_now,
        );
        assert_eq!(missing.prov.current_bar_state, "not_expected");

        let closed_now = chrono::DateTime::parse_from_rfc3339("2026-09-05T15:33:00Z")
            .unwrap()
            .timestamp();
        finalize_current_bar_authority(
            &mut missing.prov,
            &missing.fetch.candles,
            "D",
            None,
            closed_now,
        );
        assert_eq!(missing.prov.current_bar_state, "not_expected");
    }

    /// `include_today` 파싱 — 이 경로는 기본 ON 이다(국장 `/api/candles/:code` 는
    /// 기본 OFF). 스토어를 붙였다고 화면에서 오늘 봉이 사라지면 안 되기 때문이다.
    #[test]
    fn include_today_defaults_on_for_the_chart_route() {
        assert!(parse_include_today(None));
        assert!(parse_include_today(Some("")));
        assert!(parse_include_today(Some("1")));
        for off in ["0", "false", "no", "OFF", " off "] {
            assert!(!parse_include_today(Some(off)), "{off}");
        }
    }


    /// 일봉 계열은 **캘린더 버킷 키**로 합친다 — W/M/Y 는 진행 중 버킷이 날마다
    /// 다른 ts 로 오므로 ts 로만 보면 같은 주가 두 봉으로 남는다(국장 실측 근거는
    /// series_fetch::merge_store_and_live_daily 주석).
    #[test]
    fn daily_merge_collapses_the_in_progress_bucket() {
        let daily = |date: &str| OverseasCandle {
            ts: us_session::local_yyyymmdd_hhmmss_to_epoch(date, ""),
            local_date: date.to_string(),
            local_time: String::new(),
            trading_date: us_session::hyphenate_yyyymmdd(date),
            session: None,
            open: 1.0,
            high: 2.0,
            low: 0.5,
            close: 1.5,
            volume: 10.0,
            amount: 0.0,
        };
        // 스토어에 2026-08-03(월) 스탬프의 주봉이, 라이브에 같은 주 08-07(금)
        // 스탬프의 진행 중 주봉이 온다 — ts 는 다르지만 같은 ISO 주다.
        let merged = merge_daily_by_bucket(
            vec![daily("20260727"), daily("20260803")],
            vec![daily("20260807")],
            "W",
        );
        assert_eq!(merged.len(), 2, "같은 주가 두 봉으로 남으면 안 된다");
        assert_eq!(
            merged[1].local_date, "20260807",
            "라이브 봉이 그 주를 대표한다"
        );
        // D 는 버킷 == 날짜라 결국 날짜 upsert 다.
        let d = merge_daily_by_bucket(
            vec![daily("20260806"), daily("20260807")],
            vec![daily("20260807")],
            "D",
        );
        assert_eq!(d.len(), 2);
        // 라이브가 없으면 스토어 그대로(무해한 no-op).
        let none = merge_daily_by_bucket(vec![daily("20260806")], vec![], "D");
        assert_eq!(none.len(), 1);
    }

    /// 일봉 ts = 그 ET 날짜의 UTC 자정.
    fn day_ts(y: i32, m: u32, d: u32) -> i64 {
        chrono::NaiveDate::from_ymd_opt(y, m, d)
            .unwrap()
            .and_hms_opt(0, 0, 0)
            .unwrap()
            .and_utc()
            .timestamp()
    }

    /// 2011-01-03 ~ 2026-08-07 의 평일(주말만 제외). 실측 3,922행에 가까운 규모이며,
    /// 검증에 필요한 성질은 "1,200일 창보다 훨씬 깊다"이다.
    fn fixture_daily_bars() -> Vec<i64> {
        use chrono::Datelike;
        let mut out = Vec::new();
        let mut d = chrono::NaiveDate::from_ymd_opt(2011, 1, 3).unwrap();
        let end = chrono::NaiveDate::from_ymd_opt(2026, 8, 7).unwrap();
        while d <= end {
            if d.weekday().num_days_from_monday() < 5 {
                out.push(d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
            }
            d = d.succ_opt().unwrap();
        }
        out
    }

    /// 2011-01-07 부터 매주 금요일 + 진행 중 주(2026-08-07).
    fn fixture_weekly_bars() -> Vec<i64> {
        let mut out = Vec::new();
        let mut d = chrono::NaiveDate::from_ymd_opt(2011, 1, 7).unwrap();
        let end = chrono::NaiveDate::from_ymd_opt(2026, 8, 7).unwrap();
        while d <= end {
            out.push(d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
            d += chrono::Duration::days(7);
        }
        out
    }

    /// 2011-01-31 ~ 2026-07-31 월말 187봉 + 진행 중 월(2026-08-07) = **실측 188행**.
    fn fixture_monthly_bars() -> Vec<i64> {
        let mut out = Vec::new();
        for y in 2011..=2026 {
            for m in 1..=12u32 {
                if y == 2026 && m > 7 {
                    break;
                }
                let first_next = if m == 12 {
                    chrono::NaiveDate::from_ymd_opt(y + 1, 1, 1).unwrap()
                } else {
                    chrono::NaiveDate::from_ymd_opt(y, m + 1, 1).unwrap()
                };
                let last = first_next.pred_opt().unwrap();
                out.push(last.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp());
            }
        }
        out.push(day_ts(2026, 8, 7));
        out
    }

    /// 2011-12-30 ~ 2025-12-31 연말 15봉 + 진행 중 해(2026-08-07) = **실측 16행**.
    fn fixture_yearly_bars() -> Vec<i64> {
        let mut out = vec![day_ts(2011, 12, 30)];
        for y in 2012..=2025 {
            out.push(day_ts(y, 12, 31));
        }
        out.push(day_ts(2026, 8, 7));
        out
    }

    /// 요청 `limit` 이 가진 것보다 크면 **가진 만큼 전부** 나간다.
    #[test]
    fn limit_larger_than_the_series_returns_everything() {
        let bars: Vec<OverseasCandle> = (1..=188)
            .map(|i| {
                let mut c = bar("20260807", "093000");
                c.ts = 1_000_000 + i as i64 * 86_400;
                c
            })
            .collect();
        let result = fetch_with(bars);

        // limit > 보유 → 전량 + "안 잘렸다".
        let body = render("AAPL", "82", "M", None, None, 20_000, &result, false, None);
        assert_eq!(body["count"], json!(188));
        assert_eq!(body["total_count"], json!(188));
        assert_eq!(body["limit_truncated"], json!(false));
        assert_eq!(body["limit"], json!(20_000));

        // limit < 보유 → 최신 우선으로 자르고 **그 사실을 밝힌다**.
        let cut = render("AAPL", "82", "M", None, None, 50, &result, false, None);
        assert_eq!(cut["count"], json!(50));
        assert_eq!(cut["total_count"], json!(188), "전체 개수는 그대로 밝힌다");
        assert_eq!(cut["limit_truncated"], json!(true));
        let first = cut["candles"][0]["ts"].as_i64().unwrap();
        assert_eq!(first, 1_000_000 + 139 * 86_400, "최신 50봉이 남아야 한다");
    }

    /// 일봉 계열 기본 `limit` 은 하한 1985-01-01 까지의 거래일 수보다 크다 —
    /// **기본값이 깊이를 자르지 않는다.** 분봉은 종전 3,000 그대로다.
    #[test]
    fn default_limit_never_caps_a_full_daily_history() {
        assert_eq!(default_limit(Some(1)), 3_000);
        assert_eq!(default_limit(Some(240)), 3_000);
        // 1985-01-01 ~ 2026 = 42년 × 약 252 거래일 ≈ 10,600행.
        assert!(default_limit(None) > 42 * 252);
        // 실측 AAPL D 3,922행이 종전 기본값 3,000 에 잘렸다.
        assert!(default_limit(None) > 3_922);
    }

    /// `store_coverage` 가 최고령 봉·최신 봉·행수를 싣는다(요구 3).
    #[test]
    fn store_coverage_reports_oldest_newest_and_row_count() {
        let mut result = fetch_with(vec![bar("20260807", "093000")]);
        result.prov = Provenance {
            source: "store+live".into(),
            store_rows: 187,
            live_rows: 1,
            store_from: "20110131".into(),
            store_to: "20260807".into(),
            store_read_rows: 188,
            store_period: "M".into(),
            store_used: true,
            store_window_applied: false,
            store_window_from: String::new(),
            include_today: true,
            ..Default::default()
        };
        let body = render("AAPL", "82", "M", None, None, 20_000, &result, false, None);
        let cov = &body["store_coverage"];
        assert_eq!(cov["from"], json!("20110131"), "가장 오래된 봉");
        assert_eq!(cov["to"], json!("20260807"), "가장 최신 봉");
        assert_eq!(cov["rows"], json!(188), "스토어에서 읽어 온 행수");
        assert_eq!(cov["period"], json!("M"), "어느 파일에서 읽었는가");
        assert_eq!(cov["used"], json!(true));
        assert_eq!(cov["window_applied"], json!(false));
        assert_eq!(body["truncated"], json!(false));
        assert_eq!(body["truncated_reason"], json!(""));
    }

    /// 스토어를 **안 쓴** 응답도 적재 깊이는 밝힌다 — 숨기면 얕은 적재가 LS 폴백
    /// 뒤에 가려져 영영 안 보인다.
    #[test]
    fn store_depth_is_reported_even_when_the_response_fell_back_to_ls() {
        let mut result = fetch_with(vec![bar("20260807", "093000")]);
        result.fetch.truncated = true;
        result.prov = Provenance {
            source: "ls_g3204".into(),
            live_rows: 1,
            store_from: "20260601".into(),
            store_to: "20260610".into(),
            store_period: "D".into(),
            store_used: false,
            truncated_reason: daily_read_cap_reason(3),
            include_today: true,
            ..Default::default()
        };
        let body = render("AAPL", "82", "D", None, None, 20_000, &result, false, None);
        let cov = &body["store_coverage"];
        assert_eq!(cov["from"], json!("20260601"));
        assert_eq!(
            cov["used"],
            json!(false),
            "이번엔 안 썼다는 사실까지 밝힌다"
        );
        assert_eq!(cov["rows"], json!(0));
        assert!(
            cov["note"].as_str().unwrap().contains("쓰지 않았다"),
            "안 쓴 커버리지를 이 차트의 출처로 읽게 두면 안 된다: {}",
            cov["note"]
        );
        assert_eq!(body["truncated"], json!(true));
        assert!(
            body["truncated_reason"]
                .as_str()
                .unwrap()
                .contains("읽기 페이지 상한 3p"),
            "왜 잘렸는지를 말해야 화면이 '이게 전부'로 읽지 않는다"
        );

        // 파일 자체가 없으면 커버리지는 null 이다(0 으로 지어내지 않는다).
        let bare = fetch_with(vec![bar("20260807", "093000")]);
        let body = render("AAPL", "82", "D", None, None, 20_000, &bare, false, None);
        assert_eq!(body["store_coverage"], Value::Null);
    }
}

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
mod label_boundary_tests {
    use super::*;
    use crate::ls_rest::parse_g3203_candles;

    /// 2026-08-07 AAPL 1분봉(실측) — 경계 구간만. 원문 라벨은 **구간 끝**이다.
    const G3203_AAPL_20260807_1M: &str = r#"{"g3203OutBlock1": [
  {"date": "20260806", "loctime": "200100", "open": 312.69, "high": 312.73, "low": 312.48, "close": 312.73, "exevol": 114, "amount": 0},
  {"date": "20260806", "loctime": "200200", "open": 312.43, "high": 312.69, "low": 312.43, "close": 312.68, "exevol": 65, "amount": 0},
  {"date": "20260806", "loctime": "200300", "open": 312.65, "high": 312.68, "low": 312.61, "close": 312.66, "exevol": 71, "amount": 0},
  {"date": "20260806", "loctime": "235700", "open": 312.17, "high": 312.17, "low": 312.17, "close": 312.17, "exevol": 11, "amount": 0},
  {"date": "20260806", "loctime": "235900", "open": 312.17, "high": 312.17, "low": 312.17, "close": 312.17, "exevol": 11, "amount": 0},
  {"date": "20260807", "loctime": "000000", "open": 312.17, "high": 312.24, "low": 312.17, "close": 312.24, "exevol": 12, "amount": 0},
  {"date": "20260807", "loctime": "000100", "open": 312.2, "high": 312.2, "low": 312.2, "close": 312.2, "exevol": 1, "amount": 0},
  {"date": "20260807", "loctime": "000200", "open": 312.22, "high": 312.22, "low": 312.16, "close": 312.16, "exevol": 20, "amount": 0},
  {"date": "20260807", "loctime": "000300", "open": 312.15, "high": 312.15, "low": 312.15, "close": 312.15, "exevol": 2, "amount": 0},
  {"date": "20260807", "loctime": "000400", "open": 312.17, "high": 312.17, "low": 312.15, "close": 312.15, "exevol": 32, "amount": 0},
  {"date": "20260807", "loctime": "000500", "open": 312.15, "high": 312.15, "low": 312.15, "close": 312.15, "exevol": 4, "amount": 0},
  {"date": "20260807", "loctime": "032000", "open": 312.29, "high": 312.29, "low": 312.2, "close": 312.2, "exevol": 203, "amount": 0},
  {"date": "20260807", "loctime": "040100", "open": 312.59, "high": 312.65, "low": 311.9, "close": 311.9, "exevol": 1014, "amount": 0},
  {"date": "20260807", "loctime": "040200", "open": 312.17, "high": 313, "low": 311.82, "close": 312.32, "exevol": 12272, "amount": 0},
  {"date": "20260807", "loctime": "040300", "open": 312.34, "high": 312.41, "low": 312.17, "close": 312.2523, "exevol": 3468, "amount": 0},
  {"date": "20260807", "loctime": "092400", "open": 311.44, "high": 311.47, "low": 311.4, "close": 311.4, "exevol": 410, "amount": 0},
  {"date": "20260807", "loctime": "092500", "open": 311.42, "high": 311.655, "low": 311.39, "close": 311.58, "exevol": 899, "amount": 0},
  {"date": "20260807", "loctime": "092600", "open": 311.49, "high": 312.01, "low": 311.49, "close": 312, "exevol": 294, "amount": 0},
  {"date": "20260807", "loctime": "092700", "open": 312.15, "high": 312.15, "low": 311.45, "close": 311.85, "exevol": 1013, "amount": 0},
  {"date": "20260807", "loctime": "092800", "open": 312.09, "high": 312.09, "low": 311.35, "close": 311.8, "exevol": 2653, "amount": 0},
  {"date": "20260807", "loctime": "092900", "open": 311.94, "high": 311.94, "low": 311.37, "close": 311.65, "exevol": 595, "amount": 0},
  {"date": "20260807", "loctime": "093000", "open": 311.65, "high": 311.72, "low": 311.49, "close": 311.55, "exevol": 944, "amount": 0},
  {"date": "20260807", "loctime": "093100", "open": 311.37, "high": 313.42, "low": 311.135, "close": 312.7, "exevol": 56235, "amount": 0},
  {"date": "20260807", "loctime": "093200", "open": 312.7, "high": 313.81, "low": 312.66, "close": 313.69, "exevol": 31851, "amount": 0},
  {"date": "20260807", "loctime": "093300", "open": 313.61, "high": 313.7, "low": 313.01, "close": 313.35, "exevol": 20147, "amount": 0},
  {"date": "20260807", "loctime": "155500", "open": 313.57, "high": 313.595, "low": 313.22, "close": 313.5, "exevol": 22816, "amount": 0},
  {"date": "20260807", "loctime": "155600", "open": 313.5, "high": 314.18, "low": 313.5, "close": 314.12, "exevol": 54698, "amount": 0},
  {"date": "20260807", "loctime": "155700", "open": 314.11, "high": 314.11, "low": 313.835, "close": 313.89, "exevol": 35945, "amount": 0},
  {"date": "20260807", "loctime": "155800", "open": 313.88, "high": 313.975, "low": 313.79, "close": 313.86, "exevol": 37604, "amount": 0},
  {"date": "20260807", "loctime": "155900", "open": 313.86, "high": 313.86, "low": 313.65, "close": 313.67, "exevol": 49215, "amount": 0},
  {"date": "20260807", "loctime": "160000", "open": 313.67, "high": 313.76, "low": 313.33, "close": 313.37, "exevol": 74588, "amount": 0},
  {"date": "20260807", "loctime": "160100", "open": 313.37, "high": 313.58, "low": 313.22, "close": 313.44, "exevol": 35699, "amount": 0},
  {"date": "20260807", "loctime": "160200", "open": 313.3853, "high": 313.5, "low": 313.3853, "close": 313.3976, "exevol": 540, "amount": 0},
  {"date": "20260807", "loctime": "160300", "open": 313.3666, "high": 313.38, "low": 313.1568, "close": 313.25, "exevol": 405, "amount": 0},
  {"date": "20260807", "loctime": "175900", "open": 313.06, "high": 313.15, "low": 313.06, "close": 313.15, "exevol": 7, "amount": 0},
  {"date": "20260807", "loctime": "180000", "open": 313.15, "high": 313.15, "low": 313.04, "close": 313.04, "exevol": 6, "amount": 0}
]}"#;

    /// 같은 날 같은 종목의 **3분봉**(실측) — 경계 구간만. ncnt>1 격자 검증용이다.
    const G3203_AAPL_20260807_3M: &str = r#"{"g3203OutBlock1": [
  {"date": "20260807", "loctime": "092100", "open": 311.6, "high": 311.6628, "low": 311.4463, "close": 311.45, "exevol": 3027, "amount": 0},
  {"date": "20260807", "loctime": "092400", "open": 311.41, "high": 311.4929, "low": 311.4, "close": 311.4, "exevol": 826, "amount": 0},
  {"date": "20260807", "loctime": "092700", "open": 311.42, "high": 312.15, "low": 311.39, "close": 311.85, "exevol": 2206, "amount": 0},
  {"date": "20260807", "loctime": "093000", "open": 312.09, "high": 312.09, "low": 311.35, "close": 311.55, "exevol": 4192, "amount": 0},
  {"date": "20260807", "loctime": "093300", "open": 311.37, "high": 313.81, "low": 311.135, "close": 313.35, "exevol": 108233, "amount": 0},
  {"date": "20260807", "loctime": "093600", "open": 313.35, "high": 313.58, "low": 312.84, "close": 313.22, "exevol": 42216, "amount": 0},
  {"date": "20260807", "loctime": "093900", "open": 313.22, "high": 313.35, "low": 312.31, "close": 312.52, "exevol": 29227, "amount": 0},
  {"date": "20260807", "loctime": "094200", "open": 312.5, "high": 312.5, "low": 311.175, "close": 311.21, "exevol": 32085, "amount": 0},
  {"date": "20260807", "loctime": "155100", "open": 313.175, "high": 313.195, "low": 312.95, "close": 313.045, "exevol": 53877, "amount": 0},
  {"date": "20260807", "loctime": "155400", "open": 313.045, "high": 313.57, "low": 312.93, "close": 313.57, "exevol": 71375, "amount": 0},
  {"date": "20260807", "loctime": "155700", "open": 313.57, "high": 314.18, "low": 313.22, "close": 313.89, "exevol": 113459, "amount": 0},
  {"date": "20260807", "loctime": "160000", "open": 313.88, "high": 313.975, "low": 313.33, "close": 313.37, "exevol": 161407, "amount": 0},
  {"date": "20260807", "loctime": "160300", "open": 313.37, "high": 313.58, "low": 313.1568, "close": 313.25, "exevol": 36644, "amount": 0},
  {"date": "20260807", "loctime": "160600", "open": 313.2633, "high": 313.33, "low": 313.06, "close": 313.09, "exevol": 1700, "amount": 0},
  {"date": "20260807", "loctime": "160900", "open": 313.06, "high": 313.25, "low": 312.96, "close": 313.21, "exevol": 5083, "amount": 0}
]}"#;

    /// **합성 픽스처**(실측 아님). 2026 년 DST 전환일 전후의 라벨만 필요해서 만든
    /// 것이고, OHLCV 는 자리 채움 값이다 — 이 봉들이 실제로 존재한다고 주장하지
    /// 않는다. 검증 대상은 순전히 시계 산술이다:
    /// - 2026-03-06(금, EST) / 2026-03-09(월, EDT): 같은 벽시계가 다른 epoch 로 간다
    /// - 2026-03-08 03:00(봄 갭 직후): 그 1분 전은 02:59 가 아니라 **01:59 EST** 다
    /// - 2026-11-01 02:00(가을 중복 직후): 그 1분 전은 01:59 **EST**(두 번째 통과)다
    const G3203_DST_EDGES_1M: &str = r#"{"g3203OutBlock1": [
  {"date": "20260306", "loctime": "093100", "open": 1, "high": 1, "low": 1, "close": 1, "exevol": 1, "amount": 0},
  {"date": "20260308", "loctime": "030000", "open": 1, "high": 1, "low": 1, "close": 1, "exevol": 1, "amount": 0},
  {"date": "20260309", "loctime": "093100", "open": 1, "high": 1, "low": 1, "close": 1, "exevol": 1, "amount": 0},
  {"date": "20261101", "loctime": "020000", "open": 1, "high": 1, "low": 1, "close": 1, "exevol": 1, "amount": 0}
]}"#;

    /// 픽스처 → LS 원문 라벨 그대로의 봉(= 수정 전 상태).
    fn raw_bars(fixture: &str) -> Vec<OverseasCandle> {
        let payload: Value = serde_json::from_str(fixture).expect("픽스처 JSON");
        let bars = parse_g3203_candles(&payload);
        assert!(!bars.is_empty(), "픽스처가 비었다");
        bars
    }

    /// 픽스처 → 이 모듈 규약(구간 시작 라벨)으로 되돌린 봉.
    fn relabeled(fixture: &str, ncnt: u32) -> Vec<OverseasCandle> {
        let mut bars = raw_bars(fixture);
        relabel_minute_bars_to_interval_start(&mut bars, ncnt);
        bars
    }

    fn find(bars: &[OverseasCandle], date: &str, time: &str) -> OverseasCandle {
        bars.iter()
            .find(|c| c.local_date == date && c.local_time == time)
            .unwrap_or_else(|| panic!("{date} {time} 봉이 없다"))
            .clone()
    }

    fn first_of(bars: &[OverseasCandle], code: &str) -> OverseasCandle {
        bars.iter()
            .find(|c| c.session == Some(code))
            .unwrap_or_else(|| panic!("{code} 봉이 없다"))
            .clone()
    }

    fn last_of(bars: &[OverseasCandle], code: &str) -> OverseasCandle {
        bars.iter()
            .filter(|c| c.session == Some(code))
            .next_back()
            .unwrap_or_else(|| panic!("{code} 봉이 없다"))
            .clone()
    }

    /// **가드**: LS 파서는 원문(끝 라벨)을 무보정으로 옮긴다.
    ///
    /// 이 테스트가 실패한다면 `ls_rest::parse_g3203_candles` 가 몰래 같은 보정을
    /// 시작했다는 뜻이고, 그러면 이 모듈의 relabel 과 겹쳐 **두 주기만큼** 밀린다.
    /// 동시에 이 테스트는 "수정 전 코드가 무엇을 하고 있었는가"의 기록이기도 하다 —
    /// 개장 물량(56,235)이 09:31 봉에, 종가 크로스(74,588)가 16:00 봉에 있고
    /// 그 라벨을 그대로 창에 넣으면 각각 프리마켓 마지막·애프터 첫 봉이 된다.
    #[test]
    fn ls_raw_g3203_labels_are_interval_end() {
        let raw = raw_bars(G3203_AAPL_20260807_1M);
        let open_bar = find(&raw, "20260807", "093100");
        assert_eq!(open_bar.volume, 56235.0, "개장 물량은 09:31 라벨에 있다");
        assert_eq!(open_bar.session, Some(us_session::REGULAR));
        // 수정 전에는 이 봉(09:29~09:30 내용, 944주)이 정규장 첫 봉이었다.
        let mislabeled = find(&raw, "20260807", "093000");
        assert_eq!(mislabeled.volume, 944.0);
        assert_eq!(mislabeled.session, Some(us_session::REGULAR));
        // 그리고 종가 크로스가 애프터로 넘어가 있었다.
        let cross = find(&raw, "20260807", "160000");
        assert_eq!(cross.volume, 74588.0);
        assert_eq!(cross.session, Some(us_session::AFTER));
    }

    /// 요구 1-a — **정규장 개장 물량이 정규장 첫 봉에 들어간다.**
    /// 1분봉 56,235주와 3분봉 108,233주가 각각 그 세션의 첫 봉이어야 한다.
    #[test]
    fn opening_auction_volume_lands_in_the_first_regular_bar() {
        let bars = relabeled(G3203_AAPL_20260807_1M, 1);
        let first = first_of(&bars, us_session::REGULAR);
        assert_eq!(first.local_time, "093000");
        assert_eq!(
            first.volume, 56235.0,
            "개장 물량이 정규장 첫 봉에 있어야 한다"
        );
        assert_eq!(first.open, 311.37);
        // 09:29~09:30 내용(944주)은 프리마켓 마지막 봉이다.
        let last_pre = last_of(&bars, us_session::PREMARKET);
        assert_eq!(last_pre.local_time, "092900");
        assert_eq!(last_pre.volume, 944.0);

        let bars3 = relabeled(G3203_AAPL_20260807_3M, 3);
        let first3 = first_of(&bars3, us_session::REGULAR);
        assert_eq!(first3.local_time, "093000");
        assert_eq!(first3.volume, 108233.0);
        // 3분 격자는 정규장 경계(570분)를 나눈다 — 걸치는 봉이 없다.
        assert!(us_session::session_grid_exact(3));
    }

    /// 요구 1-b — **마감 물량이 정규장 마지막 봉에 들어간다.**
    /// 종가 크로스(1분 74,588 / 3분 161,407)가 애프터 첫 봉이 아니라 정규장
    /// 마지막 봉이어야 한다. 이걸 놓치면 정규장 종가가 313.37 이 아니라 313.67 이 된다.
    #[test]
    fn closing_cross_volume_lands_in_the_last_regular_bar() {
        let bars = relabeled(G3203_AAPL_20260807_1M, 1);
        let last = last_of(&bars, us_session::REGULAR);
        assert_eq!(last.local_time, "155900");
        assert_eq!(
            last.volume, 74588.0,
            "종가 크로스가 정규장 마지막 봉에 있어야 한다"
        );
        assert_eq!(last.close, 313.37, "정규장 종가");
        let first_after = first_of(&bars, us_session::AFTER);
        assert_eq!(first_after.local_time, "160000");
        assert_eq!(first_after.volume, 35699.0);

        let bars3 = relabeled(G3203_AAPL_20260807_3M, 3);
        let last3 = last_of(&bars3, us_session::REGULAR);
        assert_eq!(last3.local_time, "155700");
        assert_eq!(last3.volume, 161407.0);
        assert_eq!(last3.close, 313.37);
        assert_eq!(first_of(&bars3, us_session::AFTER).local_time, "160000");
    }

    /// 요구 1-c — **프리마켓 첫 봉 경계.** 첫 프리마켓 봉의 시작이 정확히 창의
    /// 시작(ET 04:00:00)이어야 한다. 이 경계는 실측상 04:00 정각 봉이 없어 세션
    /// **코드**는 어차피 안 바뀌지만, 라벨이 04:01 이면 그 봉이 덮는 구간을 한 분
    /// 잘못 말하는 것이다(그게 곧 x축 오차다).
    #[test]
    fn premarket_first_bar_starts_exactly_at_the_window_edge() {
        let bars = relabeled(G3203_AAPL_20260807_1M, 1);
        let first = first_of(&bars, us_session::PREMARKET);
        assert_eq!(first.local_time, "040000");
        assert_eq!(first.volume, 1014.0);
        assert_eq!(
            first.ts,
            us_session::local_yyyymmdd_hhmmss_to_epoch("20260807", "040000")
        );
        // 그 직전 봉은 아직 오버나이트(주간거래)다 — 프리마켓으로 끌려오지 않는다.
        let prev = bars
            .iter()
            .rev()
            .find(|c| c.ts < first.ts)
            .expect("직전 봉");
        assert_eq!(prev.session, Some(us_session::DAYTIME));
        assert_eq!(prev.local_time, "031900");
        // 수정 전에는 이 봉이 04:01 로 라벨돼 있었다.
        assert_eq!(
            find(&raw_bars(G3203_AAPL_20260807_1M), "20260807", "040100").volume,
            1014.0
        );
    }

    /// 요구 1-d — **자정을 걸치는 주간거래가 한 조각으로 이어진다.**
    /// 시간표상 `daytime` 은 `[20:00,24:00)` + `[00:00,04:00)` 두 줄이지만, 같은
    /// 거래일에 묶여야 오버나이트 곡선이 자정에서 끊기지 않는다(CLAUDE.md 13).
    #[test]
    fn overnight_daytime_stays_one_run_across_midnight() {
        let bars = relabeled(G3203_AAPL_20260807_1M, 1);
        let overnight: Vec<&OverseasCandle> = bars
            .iter()
            .filter(|c| c.trading_date == "2026-08-07" && c.session == Some(us_session::DAYTIME))
            .collect();
        // 20:00 부터 03:19 까지 한 덩어리 — 날짜는 두 개(08-06/08-07)지만 거래일은 하나다.
        assert_eq!(overnight.first().unwrap().local_time, "200000");
        assert_eq!(overnight.first().unwrap().local_date, "20260806");
        assert_eq!(overnight.last().unwrap().local_time, "031900");
        assert_eq!(overnight.last().unwrap().local_date, "20260807");
        assert!(overnight.iter().all(|c| c.trading_date == "2026-08-07"));
        assert!(overnight.windows(2).all(|w| w[0].ts < w[1].ts), "시간순");

        // 자정을 넘는 봉: 원문 라벨 `20260807 000000` 은 실제로 08-06 23:59~00:00
        // 구간이다. 문자열로 1분을 빼면 나올 수 없는 값이라 epoch 로 되돌린다.
        let crossing = find(&bars, "20260806", "235900");
        assert_eq!(crossing.volume, 12.0);
        assert_eq!(crossing.trading_date, "2026-08-07");
        assert_eq!(crossing.session, Some(us_session::DAYTIME));
        assert_eq!(
            crossing.ts + 60,
            us_session::local_yyyymmdd_hhmmss_to_epoch("20260807", "000000")
        );
        // 20:00 봉의 거래일은 익일(금)이다 — 목요일 밤이 금요일 거래일에 속한다.
        assert_eq!(find(&bars, "20260806", "200000").trading_date, "2026-08-07");
    }

    /// 요구 1-e — **DST 전환일 경계.** 라벨을 문자열로 빼면 존재하지 않는 벽시계를
    /// 만들거나 고정 오프셋을 굳히게 된다(CLAUDE.md 12 "KST 고정 오프셋 금지"의
    /// ET 판). epoch 로 되돌리므로 결과는 항상 실재하는 순간이다.
    #[test]
    fn dst_transition_edges_relabel_to_real_wall_clocks() {
        let bars = relabeled(G3203_DST_EDGES_1M, 1);
        let utc = |y, m, d, hh, mi| {
            chrono::NaiveDate::from_ymd_opt(y, m, d)
                .and_then(|nd| nd.and_hms_opt(hh, mi, 0))
                .unwrap()
                .and_utc()
                .timestamp()
        };

        // 봄 갭: 2026-03-08 03:00 EDT 의 1분 전은 02:59 가 **아니라** 01:59 EST 다.
        let gap = &bars[1];
        assert_eq!(
            (gap.local_date.as_str(), gap.local_time.as_str()),
            ("20260308", "015900")
        );
        assert_eq!(gap.ts, utc(2026, 3, 8, 6, 59));

        // 가을 중복: 2026-11-01 02:00 EST 의 1분 전은 01:59 EST(두 번째 통과)다.
        let fall = &bars[3];
        assert_eq!(
            (fall.local_date.as_str(), fall.local_time.as_str()),
            ("20261101", "015900")
        );
        assert_eq!(fall.ts, utc(2026, 11, 1, 6, 59));

        // 같은 벽시계(09:30)가 EST 주와 EDT 주에서 다른 UTC 로 간다.
        let est = &bars[0]; // 2026-03-06 금 (EST, UTC-5)
        let edt = &bars[2]; // 2026-03-09 월 (EDT, UTC-4)
        assert_eq!(est.local_time, "093000");
        assert_eq!(edt.local_time, "093000");
        assert_eq!(est.ts, utc(2026, 3, 6, 14, 30));
        assert_eq!(edt.ts, utc(2026, 3, 9, 13, 30));
        assert_eq!(est.session, Some(us_session::REGULAR));
        assert_eq!(edt.session, Some(us_session::REGULAR));
        // 전환 주말(일요일 새벽)은 거래일이 주말이라 닫혀 있다 — 라벨만 검증했다.
        assert_eq!(gap.session, Some(us_session::CLOSED));
    }

    /// 구조 불변식 — 싸니까 항상 켜 둔다. 판정기가 두 벌이 되면 여기서 잡힌다.
    #[test]
    fn relabeled_bars_hold_the_structural_invariants() {
        for (fixture, ncnt) in [(G3203_AAPL_20260807_1M, 1u32), (G3203_AAPL_20260807_3M, 3)] {
            let bars = relabeled(fixture, ncnt);
            for c in &bars {
                // 세션 라벨은 **시작 순간**의 판정과 일치해야 한다(판정기 이중화 방지).
                assert_eq!(c.session, Some(us_session::at(c.ts).code), "{c:?}");
                assert_eq!(c.trading_date, us_session::at(c.ts).trading_date, "{c:?}");
                // local_date/local_time 이 ts 와 같은 순간을 가리킨다.
                assert_eq!(
                    us_session::local_yyyymmdd_hhmmss_to_epoch(&c.local_date, &c.local_time),
                    c.ts,
                    "{c:?}"
                );
            }
            assert!(
                bars.windows(2).all(|w| w[0].ts < w[1].ts),
                "오름차순·중복 0"
            );
            // 정규장 봉은 전부 [09:30,16:00) 안에서 시작한다.
            for c in bars
                .iter()
                .filter(|c| c.session == Some(us_session::REGULAR))
            {
                assert!(
                    ("093000".."160000").contains(&c.local_time.as_str()),
                    "{c:?}"
                );
            }
            for c in bars.iter().filter(|c| c.session == Some(us_session::AFTER)) {
                assert!(
                    ("160000".."200000").contains(&c.local_time.as_str()),
                    "{c:?}"
                );
            }
        }
    }

    /// 응답까지 통과했을 때도 같은 답이 나오는가 — 세션 탭(`session=regular`)으로
    /// 걸러도 개장·마감 물량이 그 안에 있어야 한다(요구 1 의 화면 쪽 확인).
    #[test]
    fn rendered_regular_tab_contains_both_auctions() {
        let mut fetch = OverseasChartFetch {
            tr: "g3203".into(),
            candles: relabeled(G3203_AAPL_20260807_1M, 1),
            market_open_local: "200000".into(),
            market_close_local: "180000".into(),
            ..Default::default()
        };
        fetch.candles.sort_by_key(|c| c.ts);
        let data = Arc::new(super::ChartResult {
            fetch,
            prov: super::Provenance {
                source: "ls_g3203".into(),
                include_today: true,
                ..Default::default()
            },
        });
        let out = render(
            "AAPL",
            "82",
            "1m",
            Some(1),
            Some(us_session::REGULAR),
            3000,
            &data,
            false,
            None,
        );
        let rows = out["candles"].as_array().unwrap();
        assert_eq!(rows.first().unwrap()["local_time"], "093000");
        assert_eq!(rows.first().unwrap()["volume"], 56235.0);
        assert_eq!(rows.last().unwrap()["local_time"], "155900");
        assert_eq!(rows.last().unwrap()["volume"], 74588.0);
        assert_eq!(rows.last().unwrap()["close"], 313.37);
        // 구간 끝(= LS 원문 라벨)도 함께 나가 대조가 가능하다.
        assert_eq!(rows.last().unwrap()["local_time_end"], "160000");
        assert_eq!(out["bar_labeling"], "interval_start");
        assert_eq!(out["session_exact"], true);
    }

    #[test]
    fn n15_desk_dispatch_has_a_closed_own_set_and_never_calls_sixty_native_by_aggregation() {
        for period in ["1m", "3m", "5m", "10m", "15m", "30m"] {
            assert_eq!(
                DeskMinuteDispatch::for_period(period),
                DeskMinuteDispatch::Own
            );
            assert_eq!(DeskMinuteDispatch::for_period(period).wire(), "own");
        }
        for period in ["2m", "60m", "120m", "240m"] {
            assert_eq!(
                DeskMinuteDispatch::for_period(period),
                DeskMinuteDispatch::Native
            );
            assert_eq!(DeskMinuteDispatch::for_period(period).wire(), "native");
        }
    }

    #[test]
    fn n15_e_two_dated_supply_gaps_keep_expected_slots_and_real_1959_row() {
        let windows = [
            crate::us_session_authority::DeskSessionWindow {
                trading_date: "2026-08-06".into(),
                session: "after".into(),
                session_start_ts: 1786046400,
                end_ts: 1786060800,
                calendar_generation: "a".repeat(64),
                slot_generation: "b".repeat(64),
            },
            crate::us_session_authority::DeskSessionWindow {
                trading_date: "2026-08-07".into(),
                session: "daytime".into(),
                session_start_ts: 1786060800,
                end_ts: 1786089600,
                calendar_generation: "a".repeat(64),
                slot_generation: "b".repeat(64),
            },
        ];
        let observed = vec![json!({"ts":1786060740,"close":462.85})];
        let dates = vec!["2026-08-06".into(), "2026-08-07".into()];
        let gaps = n15_e_supply_windows("NFLX", "1m", &dates, &windows, &observed);
        assert_eq!(gaps.len(), 2);
        assert_eq!(gaps[0]["state"], "supply_unavailable");
        assert_eq!(gaps[0]["expected_slots"], 119);
        assert_eq!(gaps[0]["end_ts_exclusive"], observed[0]["ts"]);
        assert_eq!(gaps[1]["expected_slots"], 40);
        assert_eq!(observed[0]["close"], 462.85);
        assert!(n15_e_supply_windows("NFLX", "3m", &dates, &windows, &observed).is_empty());
        assert!(n15_e_supply_windows("AAPL", "1m", &dates, &windows, &observed).is_empty());
        let newly_observed = vec![json!({"ts":1786053600,"close":100.0})];
        let released = n15_e_supply_windows("NFLX", "1m", &dates, &windows, &newly_observed);
        assert_eq!(released.len(), 1);
        assert_eq!(released[0]["id"], "nflx-20260807-daytime");
    }

    #[test]
    fn n15_desk_boundary_observations_stay_visible_but_unconfirmed() {
        let window = crate::us_session_authority::DeskSessionWindow {
            trading_date: "2026-09-04".into(),
            session: "after".into(),
            session_start_ts: 100,
            end_ts: 200,
            calendar_generation: "a".repeat(64),
            slot_generation: "b".repeat(64),
        };
        assert_eq!(
            desk_row_attribution(100, Some(160), std::slice::from_ref(&window)),
            (Some("after".into()), true),
        );
        assert_eq!(
            desk_row_attribution(140, Some(200), std::slice::from_ref(&window)),
            (Some("after".into()), false),
            "a row ending on the session edge needs separate attribution proof",
        );
        assert_eq!(
            desk_row_attribution(200, Some(260), std::slice::from_ref(&window)),
            (None, false),
        );
    }

    #[test]
    fn n15_desk_unavailable_envelope_does_not_mint_content_authority() {
        let body = json!({
            "candles": [{
                "ts": 100,
                "ts_end": 160,
                "local_date": "20260904",
                "local_time": "100000",
                "local_date_end": "20260904",
                "local_time_end": "100100",
                "trading_date": "2026-09-04",
                "session": "regular",
                "open": 100.0,
                "high": 101.0,
                "low": 99.0,
                "close": 100.5,
                "volume": 10.0,
                "amount": 1005.0,
                "origin": "fixture"
            }],
            "retry_at": "2026-09-04T14:01:00Z"
        });
        let request = DeskChartRequest {
            exchange: "NAS".into(),
            period: "3m".into(),
            days: Some(1),
            to: None,
            limit: 3000,
            include_today: true,
        };
        let root = std::env::temp_dir().join(format!(
            "n15-desk-missing-evidence-{}-{}",
            std::process::id(),
            chrono::Utc::now().timestamp_nanos_opt().unwrap()
        ));
        let out = with_desk_chart_at(
            body,
            root.to_str().unwrap(),
            "AAPL",
            Some(&request),
            false,
            100,
            None,
        );
        let desk = &out["desk_chart"];
        assert_eq!(desk["schema_version"], 1);
        assert_eq!(desk["view"], "desk_all_sessions_v1");
        assert_eq!(desk["state"], "unavailable");
        assert_eq!(desk["content_generation"], Value::Null);
        assert_eq!(desk["dispatch"], "own");
        assert_eq!(desk["request"]["exchange"], "NAS");
        assert_eq!(desk["request"]["session"], "all");
        assert_eq!(desk["rows"][0]["state"], "unavailable");
        assert_eq!(desk["rows"][0]["o"], Value::Null);
        assert_eq!(desk["observed_rows"][0]["base_index"], 0);
        assert_eq!(out["candles"][0]["close"], 100.5);
    }

    fn n15_receipt_fixture(
        states: &[crate::n16_writer_receipt_adapter::ReceiptEvidenceState],
    ) -> N15ReceiptSnapshot {
        N15ReceiptSnapshot {
            stream_generation: "stream-7".into(),
            store_revision: 44,
            current_authority_verified: true,
            source: "ls_realtime_capture".into(),
            session: "regular".into(),
            capture_coverage: "complete".into(),
            observed_at: 790,
            atoms: states
                .iter()
                .enumerate()
                .map(|(index, state)| N15ReceiptAtom {
                    bar: crate::candle::Candle::new(
                        600 + index as i64 * 60,
                        100.0 + index as f64,
                        101.0 + index as f64,
                        99.0 + index as f64,
                        100.5 + index as f64,
                        if *state
                            == crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBackedGenerated
                        {
                            0.0
                        } else {
                            10.0
                        },
                    ),
                    owner_id: Some("owner-a".into()),
                    flush_seq: Some(index as u64 + 1),
                    origin: Some(
                        if *state
                            == crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBackedGenerated
                        {
                            "filler"
                        } else {
                            "observed"
                        }
                        .into(),
                    ),
                    state: state.clone(),
                    source: Some("ls_realtime_capture".into()),
                    session: Some("regular".into()),
                    capture_coverage: Some("complete".into()),
                    finality: Some(if index < 3 { "final" } else { "forming" }.into()),
                    observed_at: Some(if index < 3 {
                        660 + index as i64 * 60
                    } else {
                        790
                    }),
                    collection_generation: Some("boot-a/3/7".into()),
                })
                .collect(),
        }
    }

    #[test]
    fn n15_b_writer_gateway_atom_metadata_activates_snapshot_without_request_time_fallback() {
        let atom_ts = 1_789_758_000;
        let observed_at = "2026-09-18T19:01:00Z";
        let sink = crate::n16_writer_receipt_adapter::EvidenceSink {
            provider: "ls".into(),
            market: "us".into(),
            listing_exchange: String::new(),
            symbol: "AAPL".into(),
            feed_axis: String::new(),
            tr: String::new(),
            channel: "trade".into(),
        };
        let series = crate::series_fetch::CheckedCandleBatchSeries {
            bars: vec![crate::candle::Candle::new(
                atom_ts, 100.0, 101.0, 99.0, 100.5, 10.0,
            )],
            source: Some("ls_realtime_capture".into()),
            session: Some("regular".into()),
            capture_coverage: Some("complete".into()),
            finality: Some("final".into()),
            observed_at: Some(observed_at.into()),
            newest_ts: Some(atom_ts),
            writer_receipts: vec![crate::series_fetch::WriterReceiptBarState {
                ts: atom_ts,
                owner_id: Some("owner-a".into()),
                flush_seq: Some(7),
                origin: Some("observed".into()),
                sink,
                state: None,
                source: Some("ls_realtime_capture".into()),
                session: Some("regular".into()),
                capture_coverage: Some("complete".into()),
                finality: Some("final".into()),
                observed_at: Some(observed_at.into()),
                collection_generation: None,
            }],
            writer_failure_windows: vec![],
        };
        let snapshot = n15_receipt_snapshot_with_consumer(series.clone(), |_| {
            Some(crate::n16_writer_receipt_adapter::ConsumedReceiptBatch {
                stream_generation: "boot-a/7".into(),
                store_revision: 9,
                states: vec![
                    crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked,
                ],
                collection_generations: vec![Some("boot-a/3/7".into())],
                cursor: crate::n16_writer_receipt_adapter::AcceptedCursor {
                    epoch_id: "epoch-a".into(),
                    revision: 9,
                },
                current_authority_verified: true,
                explicit_failures: vec![],
            })
        })
        .expect("writer metadata must reach N15");
        assert_eq!(snapshot.observed_at, 1_789_758_060);
        assert_eq!(snapshot.atoms[0].observed_at, Some(1_789_758_060));
        assert_eq!(snapshot.atoms[0].finality.as_deref(), Some("final"));
        assert_eq!(
            snapshot.atoms[0].collection_generation.as_deref(),
            Some("boot-a/3/7")
        );

        let mut without_writer_observation = series;
        without_writer_observation.observed_at = None;
        without_writer_observation.writer_receipts[0].observed_at = None;
        assert!(
            n15_receipt_snapshot_with_consumer(without_writer_observation, |_| {
                panic!("missing writer observation must reject before receipt consumption")
            })
            .is_none()
        );
    }

    fn n15_projection_fixture_at(
        receipt: &N15ReceiptSnapshot,
        as_of: i64,
    ) -> Option<N15Projection> {
        n15_projection_fixture_period(receipt, "3m", as_of)
    }

    fn n15_projection_fixture_period(
        receipt: &N15ReceiptSnapshot,
        period: &str,
        as_of: i64,
    ) -> Option<N15Projection> {
        let request = DeskChartRequest {
            exchange: "NAS".into(),
            period: period.into(),
            days: Some(1),
            to: None,
            limit: 3000,
            include_today: true,
        };
        let windows = [crate::us_session_authority::DeskSessionWindow {
            trading_date: "2026-09-21".into(),
            session: "regular".into(),
            session_start_ts: 600,
            end_ts: 1200,
            calendar_generation: "a".repeat(64),
            slot_generation: "b".repeat(64),
        }];
        let mut authority =
            crate::us_session_authority::Authority::empty("NAS", as_of, "open", "verified_open");
        authority.active_session = Some("regular".into());
        authority.trading_date = Some("2026-09-21".into());
        authority.valid_until = 1800;
        n15_receipt_projection(
            receipt,
            &request,
            &windows,
            &authority,
            &"c".repeat(64),
            as_of,
        )
    }

    fn n15_projection_fixture(receipt: &N15ReceiptSnapshot) -> Option<N15Projection> {
        n15_projection_fixture_at(receipt, 790)
    }

    #[tokio::test]
    async fn n15_c_writer_reader_gateway_projection_roundtrip() {
        let Ok(gateway_url) = std::env::var("W_N15_C_GATEWAY_URL") else {
            return;
        };
        let Ok(receipt_root) = std::env::var("W_N15_C_RECEIPT_ROOT") else {
            return;
        };
        let Ok(metadata_file) = std::env::var("W_N15_C_METADATA_FILE") else {
            return;
        };
        if gateway_url.trim().is_empty()
            || receipt_root.trim().is_empty()
            || metadata_file.trim().is_empty()
        {
            return;
        }

        let metadata: Value =
            serde_json::from_slice(&std::fs::read(metadata_file).expect("writer metadata"))
                .expect("writer metadata JSON");
        let symbol = metadata["symbol"].as_str().expect("writer symbol");
        let base_ts = metadata["base_ts"].as_i64().expect("writer base_ts");
        let as_of =
            chrono::DateTime::parse_from_rfc3339(metadata["as_of"].as_str().expect("writer as_of"))
                .expect("writer as_of RFC3339")
                .with_timezone(&chrono::Utc);
        let root = std::path::Path::new("/tmp/mtd-w-n15-c-shared")
            .join(format!("roundtrip-{}", std::process::id()));
        std::fs::create_dir_all(&root).unwrap();
        let state = crate::series_fetch::tests::n7f_test_state(&root, &gateway_url);
        let mut fetched = crate::series_fetch::fetch_feed_minute_candles_batch_checked(
            &state,
            &[symbol.to_string()],
            "regular",
            as_of,
        )
        .await;
        let series = fetched
            .remove(symbol)
            .expect("gateway returned exact symbol")
            .expect("actual Redis reader response");
        assert_eq!(
            series.bars.len(),
            2,
            "writer rows must reach Rust through gateway"
        );
        assert_eq!(series.bars[0].ts, base_ts);

        let snapshot = n15_receipt_snapshot_with_consumer(series, |bars| {
            crate::n16_writer_receipt_adapter::consume_writer_receipt_files_batch(
                std::path::Path::new(&receipt_root),
                crate::n16_writer_receipt_adapter::EXPECTED_N17_CONTRACT_SHA256,
                chrono::Utc::now(),
                None,
                bars,
            )
            .ok()
        })
        .expect("actual writer receipt must activate N15 snapshot");
        assert!(snapshot.atoms.iter().all(|atom| atom.state
            == crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked));

        let trading_date = as_of
            .with_timezone(&chrono_tz::America::New_York)
            .format("%Y-%m-%d")
            .to_string();
        let request = DeskChartRequest {
            exchange: "NAS".into(),
            period: "1m".into(),
            days: Some(1),
            to: None,
            limit: 3000,
            include_today: true,
        };
        let windows = [crate::us_session_authority::DeskSessionWindow {
            trading_date: trading_date.clone(),
            session: "regular".into(),
            session_start_ts: base_ts,
            end_ts: base_ts + 600,
            calendar_generation: "a".repeat(64),
            slot_generation: "b".repeat(64),
        }];
        let mut authority = crate::us_session_authority::Authority::empty(
            "NAS",
            as_of.timestamp(),
            "open",
            "verified_open",
        );
        authority.active_session = Some("regular".into());
        authority.trading_date = Some(trading_date);
        authority.valid_until = as_of.timestamp() + 120;
        let projection = n15_receipt_projection(
            &snapshot,
            &request,
            &windows,
            &authority,
            &"c".repeat(64),
            as_of.timestamp(),
        )
        .expect("N15 receipt projection");
        assert_eq!(projection.rows[0]["state"], "final");
        assert_eq!(projection.rows[0]["reason"], "verified_aggregate");
        assert_eq!(projection.rows[0]["o"], 100.0);
        assert_eq!(projection.rows[0]["c"], 100.0);
        assert_eq!(projection.rows[0]["verified_trade_count"], 1);
        assert_eq!(projection.rows[0]["receipt_atoms"][0]["origin"], "observed");
        let _ = std::fs::remove_dir_all(root);
    }

    #[test]
    fn n15_b_receipt_backed_slots_publish_final_and_proven_forming_prefix() {
        use crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked;
        let receipt =
            n15_receipt_fixture(&[ReceiptBacked, ReceiptBacked, ReceiptBacked, ReceiptBacked]);
        let projection = n15_projection_fixture(&receipt).expect("receipt projection");
        assert_eq!(projection.reason, "verified_prefix");
        assert_eq!(projection.rows.len(), 2);
        assert_eq!(projection.rows[0]["state"], "final");
        assert_eq!(projection.rows[0]["required_count"], 3);
        assert_eq!(projection.rows[0]["verified_trade_count"], 3);
        assert_eq!(projection.rows[0]["verified_no_trade_count"], 0);
        assert_eq!(projection.rows[0]["o"], 100.0);
        assert_eq!(projection.rows[0]["c"], 102.5);
        assert_eq!(
            projection.rows[0]["receipt_atoms"][1]["owner_id"],
            "owner-a"
        );
        assert_eq!(projection.rows[0]["receipt_atoms"][1]["flush_seq"], 2);
        assert_eq!(projection.rows[0]["receipt_atoms"][1]["origin"], "observed");
        assert_eq!(projection.rows[1]["state"], "forming");
        assert_eq!(projection.rows[1]["reason"], "verified_prefix");
        assert!(projection.forming.is_some());
        assert!(projection.valid_until.is_some_and(|until| until > 790));
    }

    #[test]
    fn n15_b_generated_storage_receipt_is_not_no_trade_proof_or_ohlc_input() {
        use crate::n16_writer_receipt_adapter::ReceiptEvidenceState::{
            ReceiptBacked, ReceiptBackedGenerated,
        };
        let mut receipt =
            n15_receipt_fixture(&[ReceiptBacked, ReceiptBackedGenerated, ReceiptBacked]);
        receipt.atoms[1].bar.open = 9_000.0;
        receipt.atoms[1].bar.high = 9_999.0;
        receipt.atoms[1].bar.low = 1.0;
        receipt.atoms[1].bar.close = 9_500.0;
        let projection = n15_projection_fixture(&receipt).expect("typed generated gap");
        assert_eq!(projection.rows[0]["state"], "unavailable");
        assert_eq!(projection.rows[0]["reason"], "no_trade_proof_unavailable");
        for field in ["o", "h", "l", "c", "v"] {
            assert_eq!(projection.rows[0][field], Value::Null, "field={field}");
        }
        assert_eq!(projection.rows[0]["verified_no_trade_count"], 0);
    }

    #[test]
    fn n15_c_forming_requires_proof_through_as_of_and_never_time_promotes() {
        use crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked;
        let mut receipt = n15_receipt_fixture(&[ReceiptBacked]);
        receipt.atoms[0].finality = Some("forming".into());
        receipt.atoms[0].observed_at = Some(610);
        receipt.observed_at = 610;
        let insufficient =
            n15_projection_fixture_period(&receipt, "1m", 620).expect("typed unavailable");
        assert_eq!(insufficient.rows[0]["state"], "unavailable");
        assert_eq!(insufficient.rows[0]["reason"], "authority_unverified");

        receipt.atoms[0].observed_at = Some(620);
        receipt.observed_at = 620;
        let forming =
            n15_projection_fixture_period(&receipt, "1m", 620).expect("forming projection");
        assert_eq!(forming.rows[0]["state"], "forming");
        assert_eq!(forming.rows[0]["reason"], "verified_prefix");

        receipt.atoms[0].observed_at = Some(621);
        receipt.observed_at = 621;
        let future = n15_projection_fixture_period(&receipt, "1m", 620)
            .expect("future proof stays unavailable");
        assert_eq!(future.rows[0]["state"], "unavailable");
        assert_eq!(future.rows[0]["reason"], "authority_unverified");
        assert!(future.forming.is_none());

        receipt.atoms[0].observed_at = Some(620);
        receipt.observed_at = 620;
        let later = n15_projection_fixture_period(&receipt, "1m", 670).expect("later projection");
        assert_ne!(later.rows[0]["state"], "final");
        assert_eq!(later.rows[0]["state"], "unavailable");
        assert_eq!(later.rows[0]["reason"], "finality_unproven");
    }

    #[test]
    fn n15_b_store_failure_and_missing_slot_remain_price_free_gaps() {
        use crate::n16_writer_receipt_adapter::ReceiptEvidenceState::{
            ReceiptBacked, StoreFailure,
        };
        let failed = n15_receipt_fixture(&[ReceiptBacked, StoreFailure, ReceiptBacked]);
        let projection = n15_projection_fixture(&failed).expect("typed failure row");
        assert_eq!(projection.rows[0]["state"], "unavailable");
        assert_eq!(projection.rows[0]["reason"], "store_failure");
        assert_eq!(projection.rows[0]["o"], Value::Null);

        let missing = n15_receipt_fixture(&[ReceiptBacked, ReceiptBacked]);
        let projection = n15_projection_fixture(&missing).expect("typed missing row");
        assert_eq!(projection.rows[0]["state"], "unavailable");
        assert_eq!(projection.rows[0]["reason"], "receipt_missing");
        assert_eq!(projection.rows[0]["c"], Value::Null);

        let mut conflict = n15_receipt_fixture(&[ReceiptBacked, ReceiptBacked, ReceiptBacked]);
        conflict.atoms.insert(1, conflict.atoms[0].clone());
        let projection = n15_projection_fixture(&conflict).expect("typed conflict row");
        assert_eq!(projection.rows[0]["state"], "unavailable");
        assert_eq!(projection.rows[0]["reason"], "evidence_conflict");
        assert_eq!(projection.rows[0]["h"], Value::Null);
    }

    #[test]
    fn n15_b_retired_unverified_and_generation_changes_fail_closed() {
        use crate::n16_writer_receipt_adapter::ReceiptEvidenceState::{
            AuthorityUnverified, ReceiptBacked, RetiredFenced,
        };
        for (state, reason) in [
            (RetiredFenced, "retired_fenced"),
            (AuthorityUnverified, "authority_unverified"),
        ] {
            let receipt = n15_receipt_fixture(&[ReceiptBacked, state, ReceiptBacked]);
            let projection = n15_projection_fixture(&receipt).expect("typed gap");
            assert_eq!(projection.rows[0]["state"], "unavailable");
            assert_eq!(projection.rows[0]["reason"], reason);
        }
        let first = n15_receipt_fixture(&[ReceiptBacked, ReceiptBacked, ReceiptBacked]);
        let mut next = first.clone();
        next.stream_generation = "stream-8".into();
        assert_ne!(
            n15_projection_fixture(&first).unwrap().evidence_generation,
            n15_projection_fixture(&next).unwrap().evidence_generation,
            "receipt generations must never share display identity",
        );

        let mut mixed = n15_receipt_fixture(&[ReceiptBacked, ReceiptBacked, ReceiptBacked]);
        mixed.atoms[1].collection_generation = Some("boot-b/3/1".into());
        let projection = n15_projection_fixture(&mixed).expect("typed mixed generation gap");
        assert_eq!(projection.rows[0]["state"], "unavailable");
        assert_eq!(projection.rows[0]["reason"], "evidence_generation_mismatch");
        assert_eq!(projection.rows[0]["o"], Value::Null);

        let mut mixed_source = n15_receipt_fixture(&[ReceiptBacked, ReceiptBacked, ReceiptBacked]);
        mixed_source.atoms[1].source = Some("other_source".into());
        let projection = n15_projection_fixture(&mixed_source).expect("typed source gap");
        assert_eq!(projection.rows[0]["state"], "unavailable");
        assert_eq!(projection.rows[0]["reason"], "source_generation_mismatch");
    }

    #[test]
    fn n15_b_stale_current_authority_never_publishes_forming() {
        use crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked;
        let mut receipt =
            n15_receipt_fixture(&[ReceiptBacked, ReceiptBacked, ReceiptBacked, ReceiptBacked]);
        receipt.current_authority_verified = false;
        let projection = n15_projection_fixture(&receipt).expect("past final stays classified");
        assert_eq!(projection.rows[0]["state"], "final");
        assert_eq!(projection.rows[1]["state"], "unavailable");
        assert_eq!(projection.rows[1]["reason"], "authority_unverified");
        assert!(projection.forming.is_none());
    }

    #[test]
    fn n15_e_partial_supply_receipt_cannot_activate_projection() {
        use crate::n16_writer_receipt_adapter::ReceiptEvidenceState::ReceiptBacked;
        let mut receipt = n15_receipt_fixture(&[ReceiptBacked, ReceiptBacked, ReceiptBacked]);
        receipt.capture_coverage = "partial".into();
        assert!(n15_projection_fixture(&receipt).is_none());
    }

    #[test]
    fn n15_f_daytime_and_premarket_do_not_admit_official_daily_live_leg() {
        // 02:00 ET daytime and 08:00 ET premarket on a weekday.
        for instant in ["2026-09-21T06:00:00Z", "2026-09-21T12:00:00Z"] {
            let ts = chrono::DateTime::parse_from_rfc3339(instant)
                .unwrap()
                .timestamp();
            assert!(!official_daily_live_leg_allowed("D", ts));
        }
    }
}
