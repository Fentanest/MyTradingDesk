//! U11 keeps only the bounded minute reader that returns source evidence.
//! The unused Vec-only interactive wrapper was removed after caller inventory;
//! retaining it would discard termination/generation facts.
//! N7-D captures the already received chart bytes inside one writer scope. Extra
//! provider calls to reconstruct discarded evidence were rejected; transport,
//! pacing and continuation decisions remain owned by this existing client.
//! Minimal LS증권 OpenAPI REST client for historical candles (개선계획: 데이터는
//! LS로). The realtime feed already uses LS (md:*); this brings the *persistent*
//! candle store onto LS too via the **통합차트** TRs (`t8451` 일주월년 / `t8452`
//! N분), which carry an `exchgubun` field (K:KRX / N:NXT / U:통합) so both KRX and
//! NXT venues are sourced from LS — replacing the KIS chart REST. `sujung="Y"`
//! requests split/dividend-adjusted prices, so the daily store is
//! corporate-action-adjusted at the source (covers H1 수정주가/배당락).
//!
//! LS REST credentials and OAuth remain only in the central egress.  This module
//! submits allowlisted TR bodies and never chooses an upstream host/path.
//! P4b removes the two interactive full-history wrappers: only audited
//! ingestion/repair writers may walk history, while read consumers submit E1
//! store-miss requests. The one-page/current-bucket methods remain separate
//! live-leg interfaces; routing a miss through them was rejected.
//! P4d also removes the three interactive index walks (`t8409`/`t8429`/`t3518`);
//! Historical ingestion transport has been removed from the WTS engine.
//! writer. Keeping unused public wrappers was rejected because importability is
//! itself a bypass even when today's route table has no caller.
//! V1a fixes the documented `kind=S` price scale at this single parser boundary:
//! LS declares two display decimals while its JSON example encodes 13240.77 as
//! `132.4077`, so all four t3518 OHLC fields are multiplied by 100. Applying the
//! correction downstream was rejected because it would leave other ingestion
//! consumers and integrity checks in the wrong unit.
//!
//! P1 B2 keeps o3101 `gubun=""`: the checked local LS field specification calls
//! it a required reserved input but publishes no enumerated value. Guessing `0`
//! was rejected; the scheduled proxy response now carries row/exchange/product
//! diagnostics so the value can be validated without an extra broker call.
//!
//! B2 follow-up conclusion: o3101 is a `tr_cont`-paged master. A single response
//! only contained the first (HKEX) product family, so NQ/ES were falsely reported
//! unavailable. The master walk now merges every response page through the same
//! central coordinator pacing used by the existing chart walks. Returning a
//! partial master after the safety cap was rejected because it recreates the
//! false-negative contract selection failure this walk exists to prevent.
//!
//! N7-C keeps the legacy in-method retry policy for deep/interactive walks, but
//! gives the domestic incremental updater one-attempt variants. Retrying both
//! here and in the durable coordinate state machine was rejected because the
//! recorded three-attempt budget could conceal dozens of actual LS requests.
//! U11 retains conflicting same-epoch rows and bounded page progress for its
//! evidence consumer. Legacy history dedup is unchanged; erasing conflicts or
//! completed pages on timeout would invent coverage at the display boundary.
//! N14-D threads admitted ET weekend bounds only through confirmed background
//! W/M/Y legs; D/minute and forming interactive legs retain their existing path.

use anyhow::{anyhow, Context, Result};
use serde_json::Value;

use crate::candle::Candle;
use crate::ls_coordinator::Continuation as LsContinuation;

struct CoordinatedRequest<'a> {
    body: &'a Value,
    tr: &'a str,
    lane: &'a str,
    cursor: &'a str,
    work_unit: &'a str,
    continuation: LsContinuation<'a>,
    execution_window: Option<crate::ls_coordinator::ExecutionWindow>,
    max_physical_attempts: Option<u8>,
}

struct OverseasChartRequest<'a> {
    tr_cd: &'a str,
    body: &'a Value,
    first_page: bool,
    lane: &'a str,
    work_unit: &'a str,
    execution_window: Option<crate::ls_coordinator::ExecutionWindow>,
    max_physical_attempts: Option<u8>,
}

struct OverseasChartFetchOptions<'a> {
    exchcd: &'a str,
    symbol: &'a str,
    start_yyyymmdd: &'a str,
    end_yyyymmdd: &'a str,
    max_pages: u32,
    guard: Option<&'a OverseasWalkGuard>,
}

impl<'a> OverseasChartFetchOptions<'a> {
    fn new(
        exchcd: &'a str,
        symbol: &'a str,
        start_yyyymmdd: &'a str,
        end_yyyymmdd: &'a str,
        max_pages: u32,
        guard: Option<&'a OverseasWalkGuard>,
    ) -> Self {
        Self {
            exchcd,
            symbol,
            start_yyyymmdd,
            end_yyyymmdd,
            max_pages,
            guard,
        }
    }

    fn normalized(&self) -> (String, String) {
        (
            self.exchcd.trim().to_string(),
            self.symbol.trim().to_ascii_uppercase(),
        )
    }

    fn lane(&self) -> &'static str {
        if self.guard.is_some() {
            "background-repair/backfill"
        } else {
            "interactive-market-data"
        }
    }
}

struct TrPageRequest<'a> {
    tr_cd: &'a str,
    body: Value,
    continuation_key: &'a str,
    continuation: bool,
    lane: &'a str,
    validate_provider: bool,
    execution_window: Option<crate::ls_coordinator::ExecutionWindow>,
}



/// LS 차트 TR의 검증된 요청 간격. 실제 admission은 provider-wide coordinator가
/// 담당하고, 이 값은 긴 walk의 시간/호출 예산 산정에만 쓰인다.
///
/// **공개 상수인 이유**: 게이트가 완전 직렬이라 "이 walk 이 몇 초를 잡는가 = 페이지
/// 수 × 이 값"이고, 그 산술로 레그 타임아웃을 정해야 하는 호출자
/// ([`crate::us_candle_store`] 백필)가 있다. 값을 상수로 노출하지 않으면 그쪽이
/// 1.1 을 다시 손으로 적게 되고, 한쪽만 바뀌는 순간 타임아웃이 레그 비용보다
/// 작아진다 — 그 조합이 정확히 "매 런 타임아웃 + 0행 + 0진전" 사고다.
#[cfg(test)]
pub const LS_PACE_INTERVAL: std::time::Duration = std::time::Duration::from_millis(1100);

/// LS o3101 `입력구분(예비)`. The official field table has no allowed-value legend.
pub const OVERSEAS_FUTURE_MASTER_GUBUN: &str = "";

/// o3101 master walk safety cap. The coordinator owns the documented 1 req/s
/// pacing (1.1s safety interval), so the worst-case slot occupancy is 35.2s.
/// A still-continuing response at this cap is an error, never a partial master.
const OVERSEAS_FUTURE_MASTER_MAX_PAGES: u32 = 32;

/// Complete o3101 master plus the number of broker response pages merged into it.
pub struct OverseasFutureMasterFetch {
    pub payload: Value,
    pub pages: u32,
}

/// Shared exponential backoff with deterministic ±10% jitter. The coordinator
/// still decides admission; this delay prevents every caller rejected in the
/// same burst from returning to the queue on one fixed linear cadence.
fn ls_retry_delay(attempt: u32) -> std::time::Duration {
    crate::util::exponential_jitter_delay(
        attempt,
        250,
        5_000,
        90 + ((attempt as u64 * 17) % 21),
    )
}

/// 다중 페이지 walk 을 부르는 **긴 호출자**가 넘기는 제어 손잡이.
///
/// # 왜 필요한가 — "타임아웃 = 0행 + 0진전"을 없애기 위해서다
/// 백필은 walk 전체를 하나의 future 로 돌리고 그 future 를
/// `tokio::time::timeout` 로 감싼다. 타임아웃이 나면 future 가
/// **취소**되므로 (a) 그때까지 받은 봉이 통째로 사라지고, (b) 예산에도 안 잡히고,
/// (c) 재개 커서도 안 움직인다. 그러면 다음 런이 같은 지점에서 같은 시간을 다시
/// 태운다 — 국장 크롤이 그만큼 굶는데 진전은 영원히 0 이다.
///
/// 그래서 walk 스스로가 벽시계 상한을 알게 한다. `deadline` 을 넘기면 walk 은
/// **받은 만큼을 들고 정상 반환**한다(`end_signal` 을 세우지 않으므로
/// `truncated=true` 로 나가고, 호출부는 그것을 미완으로 분류해 재개 커서를 남긴다).
///
/// `calls` 는 실제로 게이트를 지난 요청 수다. **future 가 취소되거나 Err 로 끝나도
/// 남는다**(외부 카운터라서). 예산(`RunBudget`)이 "이 런이 게이트를 몇 초 잡았나"의
/// 유일한 진실이 되려면 성공 경로의 반환값만으로는 부족하다 — throttle 재시도와
/// 0행 페이지도 coordinator permit을 쓰지만 `OverseasChartFetch::pages` 에는 안 잡힌다.
#[derive(Default, Clone)]
pub struct OverseasWalkGuard {
    /// 이 시각을 넘기면 다음 페이지를 시작하지 않는다. `None` 이면 무제한.
    pub deadline: Option<std::time::Instant>,
    /// 게이트를 지난 요청 수 누적기(재시도·0행 페이지 포함).
    pub calls: Option<std::sync::Arc<std::sync::atomic::AtomicU32>>,
    /// 이 walk가 예약할 수 있는 실제 요청 수. 성공 페이지뿐 아니라 throttle 재시도도
    /// 같은 슬롯을 쓰며, `calls`가 없는데 상한만 있으면 안전하게 첫 호출부터 막는다.
    pub max_calls: Option<u32>,
}

impl OverseasWalkGuard {
    /// 벽시계 상한을 넘겼는가 — **순수 판정이라 테스트가 고정한다.**
    pub(crate) fn expired_at(&self, now: std::time::Instant) -> bool {
        self.deadline.is_some_and(|d| now >= d)
    }

    fn expired(&self) -> bool {
        self.expired_at(std::time::Instant::now())
    }

    /// 다음 실제 요청 슬롯을 원자 예약한다. 페이지 상한은 성공 응답만 세므로 throttle
    /// 재시도를 포함한 런 예산의 hard cap이 될 수 없다. 이 메서드가 `false`면 walk는
    /// 받은 부분 결과만 반환하고 호출을 더 만들지 않는다.
    fn reserve_call(&self) -> bool {
        if self.expired() {
            return false;
        }
        match (self.calls.as_ref(), self.max_calls) {
            (Some(calls), Some(limit)) => calls
                .fetch_update(
                    std::sync::atomic::Ordering::Relaxed,
                    std::sync::atomic::Ordering::Relaxed,
                    |used| (used < limit).then_some(used + 1),
                )
                .is_ok(),
            (Some(calls), None) => {
                calls.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                true
            }
            (None, Some(_)) => false,
            (None, None) => true,
        }
    }
}

/// [`OverseasWalkGuard`] 의 옵션 판을 다루는 소도구 — 호출부가 `None` 을 넘겨도
/// 분기를 두 벌 쓰지 않게 한다.
#[cfg(test)]
fn guard_expired(guard: Option<&OverseasWalkGuard>) -> bool {
    guard.is_some_and(|g| g.expired())
}

fn guard_reserve_call(guard: Option<&OverseasWalkGuard>) -> bool {
    guard.is_none_or(OverseasWalkGuard::reserve_call)
}

fn request_cursor(body: &Value) -> String {
    let Some(block) = body
        .as_object()
        .and_then(|root| root.values().find_map(Value::as_object))
    else {
        return String::new();
    };
    ["cts_date", "cts_time", "cts_info"]
        .into_iter()
        .filter_map(|key| {
            block
                .get(key)
                .and_then(Value::as_str)
                .map(str::trim)
                .filter(|value| !value.is_empty())
                .map(|value| format!("{key}={value}"))
        })
        .collect::<Vec<_>>()
        .join(",")
}


struct CoordinatedResponse {
    status: Option<reqwest::StatusCode>,
    headers: reqwest::header::HeaderMap,
    body: String,
    attempts: u32,
    network_error: Option<String>,
}

impl CoordinatedResponse {
    fn status_ok(&self) -> bool {
        self.status.is_some_and(|status| status.is_success())
    }
}

#[derive(Clone)]
pub struct LsAuth {
    /// Cross-process pre-send boundary. LS credentials without a coordinator do
    /// not construct this client, so no process-local rate fallback can split the
    /// provider-wide budget.
    coordinator: crate::ls_coordinator::Client,
    /// Narrow HMAC principal used by every background ingestion/backfill call.
    /// Missing configuration fails only that lane closed; it never falls back
    /// to the broad core-engine principal.
    ingestion: Option<crate::ls_coordinator::Client>,
}

impl LsAuth {
    #[cfg(test)]
    pub(crate) fn test_fixture_at(base: &str) -> Self {
        let client = crate::ls_coordinator::Client::test_fixture(base.into());
        Self {
            coordinator: client.clone(),
            ingestion: Some(client),
        }
    }

    /// Build only from coordinator URL/caller secret. `None` means central
    /// egress unavailable; callers fail closed and never reopen KIS fallback.
    pub fn from_env(_http: reqwest::Client) -> Option<Self> {
        let coordinator = crate::ls_coordinator::Client::from_env()?;
        let ingestion = crate::ls_coordinator::Client::from_env_for(
            Some("ingestion"),
            "LS_COORDINATOR_INGESTION_AUTH_SECRET_FILE",
            "/run/secrets/ls_coordinator_ingestion",
        );
        Some(Self {
            coordinator,
            ingestion,
        })
    }

    /// The common history executor uses the same narrow ingestion principal.
    /// Missing ingestion credentials never fall back to the broad principal.
    pub(crate) fn history_coordinator(&self) -> Option<crate::ls_coordinator::Client> {
        self.ingestion.clone()
    }

    pub(crate) async fn register_socket_boot(&self) -> Result<(),String> {
        crate::ls_socket_sessions::SocketSessions::new(self.coordinator.clone())?.ensure_boot().await
    }

    /// LS 체결통보 WebSocket용 단기 토큰도 중앙 OAuth 소유권을 벗어나지 않는다.
    pub async fn websocket_token_after_rejection(&self, rejected: Option<&str>) -> Result<String> {
        self.coordinator.ws_token_after_rejection(rejected).await
    }

    async fn send_coordinated(
        &self,
        request: CoordinatedRequest<'_>,
    ) -> Result<CoordinatedResponse> {
        let CoordinatedRequest {
            body,
            tr,
            lane,
            cursor,
            work_unit,
            continuation,
            execution_window,
            max_physical_attempts,
        } = request;
        let coordinator = if lane == "background-repair/backfill" {
            self.ingestion
                .as_ref()
                .ok_or_else(|| anyhow!("LS ingestion principal is unavailable"))?
        } else {
            &self.coordinator
        };
        let response = coordinator
            .execute(crate::ls_coordinator::ExecuteInput {
                tr,
                lane,
                cursor,
                work_unit,
                body,
                continuation,
                execution_window,
                max_physical_attempts,
            })
            .await?;
        let mut headers = reqwest::header::HeaderMap::new();
        for (key, value) in response.headers {
            if let (Ok(name), Ok(value)) = (
                reqwest::header::HeaderName::from_bytes(key.as_bytes()),
                reqwest::header::HeaderValue::from_str(&value),
            ) {
                headers.insert(name, value);
            }
        }
        Ok(CoordinatedResponse {
            status: reqwest::StatusCode::from_u16(response.status).ok(),
            headers,
            body: response.raw_payload,
            attempts: response.attempts,
            network_error: response.error,
        })
    }




















    /// 해외선물 master(o3101). NQ/ES front contract 선택의 유일한 입력이다.
    /// 응답 헤더 `tr_cont=Y` 동안 같은 body를 continuation으로 다시 보내고 모든
    /// `o3101OutBlock`을 병합한다. 요청별 1/s pace는 중앙 coordinator가 소유한다.
    pub async fn fetch_overseas_future_master(&self) -> Result<OverseasFutureMasterFetch> {
        let body = serde_json::json!({
            "o3101InBlock": { "gubun": OVERSEAS_FUTURE_MASTER_GUBUN }
        });
        let mut acc = OverseasFutureMasterAccumulator::default();
        loop {
            let continuation_key = acc.continuation_key.clone();
            let page = self
                .call_tr_page(
                    "/overseas-futureoption/market-data",
                    "o3101",
                    body.clone(),
                    &continuation_key,
                    acc.pages > 0,
                )
                .await?;
            if !acc.absorb(page)? {
                return Ok(acc.finish());
            }
        }
    }

    /// 해외선물 현재가·종목정보(o3105).
    pub async fn fetch_overseas_future_quote(&self, symbol: &str) -> Result<Value> {
        self.call_tr(
            "/overseas-futureoption/market-data",
            "o3105",
            serde_json::json!({ "o3105InBlock": { "symbol": symbol } }),
        )
        .await
    }

    /// 해외선물 5단계 현재가호가(o3106).
    pub async fn fetch_overseas_future_orderbook(&self, symbol: &str) -> Result<Value> {
        self.call_tr(
            "/overseas-futureoption/market-data",
            "o3106",
            serde_json::json!({ "o3106InBlock": { "symbol": symbol } }),
        )
        .await
    }

    // -----------------------------------------------------------------------
    // 해외주식(미장) 차트 — g3203 N분 / g3204 일주월년, `/overseas-stock/chart`
    //
    // 국장 t8451/t8452 와 **다른 함수**여야 하는 이유:
    //  1) 필드명이 다르다. `time`→`loctime`, `jdiff_vol`→`exevol`(분봉) / `volume`
    //     (일봉). `parse_ls_minute_candles` 를 재사용하면 전 행이 조용히 0 이 된다.
    //  2) 시각 기준이 다르다. LS 해외는 **현지(ET) 벽시계**를 준다.
    //     `parse_yyyymmdd_hhmmss` 는 `kst_naive_to_epoch` 전제라 그대로 쓰면
    //     13/14시간 어긋나고 오차가 DST 로 바뀐다 — 프론트 `toKstTimestamp` 버그의
    //     서버 재현이다. 변환은 `us_session::local_yyyymmdd_hhmmss_to_epoch` 하나로만.
    //  3) 축이 다르다. 국장은 `exchgubun`(K/N/U), 해외는 `exchcd`(81 뉴욕·아멕스 /
    //     82 나스닥) + `keysymbol`(예 `82TSLA`). 근거: DOC:7545-7595(g3101),
    //     ls-market-feed/universe.go:246-256 의 실사용 매핑.
    //
    // 근거 문서: docs/broker-apis/ls-sec-openapi-tr-field-spec-ko.md
    //   g3203 DOC:22233-22302 / g3204 DOC:22304-22371
    // -----------------------------------------------------------------------

    /// 해외주식 N분봉(`g3203`). `exchcd` 는 "81"/"82", `symbol` 은 티커, `ncnt` 는 분
    /// 간격이다. `[start_yyyymmdd, end_yyyymmdd]` 는 **현지(ET) 날짜**로 보낸다.
    ///
    /// `stop_before_local_date` 가 있으면 그 날짜보다 이른 행이 페이지에 나타나는
    /// 즉시 커서를 그만 따라간다(t8452 의 `since_ts` 유계 모드와 같은 규약) — 하루치
    /// 차트를 그리려고 1년 히스토리를 페이징하지 않기 위한 장치다. LS 는 계정 단위
    /// 초당 1콜(coordinator slot)이라 페이지 하나가 1.1초를 통째로 먹는다(CLAUDE.md 7).
    ///
    /// **절단은 Err 가 아니다.** 이 경로는 백필이 아니라 차트 읽기이므로 "있는 만큼"이
    /// 정답이고, 페이지 상한에 걸리면 [`OverseasChartFetch::truncated`] 로 알린다.
    /// 반대로 지속적 throttle·HTTP 오류는 반드시 `Err` 다 — 조용한 빈 배열이
    /// "이 종목엔 봉이 없다"로 읽히면 화면이 말없이 다른 세션으로 폴백한다.
    #[allow(clippy::too_many_arguments)]
    pub async fn fetch_overseas_minute_chart(
        &self,
        exchcd: &str,
        symbol: &str,
        ncnt: u32,
        start_yyyymmdd: &str,
        end_yyyymmdd: &str,
        max_pages: u32,
        stop_before_local_date: Option<&str>,
        guard: Option<&OverseasWalkGuard>,
    ) -> Result<OverseasChartFetch> {
        let options = OverseasChartFetchOptions::new(
            exchcd,
            symbol,
            start_yyyymmdd,
            end_yyyymmdd,
            max_pages,
            guard,
        );
        self.walk_overseas_minute(options, ncnt, stop_before_local_date, None)
            .await
    }

    /// UC-4 주기 점검 꼬리 조회(1분). 페이지는 최신부터 거슬러 가므로, **구간 시작이
    /// `since_ts`(직전 검증 prefix 의 API 권위 경계)보다 이른 행**이 페이지에 나타나면
    /// 그 사이가 전부 관측된 것이다 → `reached_floor=true` 로 멈춘다. 행 수로 범위를
    /// 추정하지 않는다(500행 ≠ 500분 — 무체결 분에는 행이 없다). 연속조회가 남았는데
    /// 아직 경계에 못 닿았으면 `max_pages` 까지 이어 받고, 그래도 못 닿으면 절단
    /// (`truncated`)으로 남아 호출부가 경계를 전진시키지 않는다.
    #[allow(clippy::too_many_arguments)]
    pub(crate) async fn fetch_overseas_minute_tail(
        &self,
        exchcd: &str,
        symbol: &str,
        start_yyyymmdd: &str,
        end_yyyymmdd: &str,
        since_ts: i64,
        max_pages: u32,
    ) -> Result<OverseasChartFetch> {
        let options = OverseasChartFetchOptions::new(
            exchcd,
            symbol,
            start_yyyymmdd,
            end_yyyymmdd,
            max_pages,
            None,
        );
        self.walk_overseas_minute(options, 1, None, Some(since_ts))
            .await
    }

    async fn walk_overseas_minute(
        &self,
        options: OverseasChartFetchOptions<'_>,
        ncnt: u32,
        stop_before_local_date: Option<&str>,
        stop_before_start_ts: Option<i64>,
    ) -> Result<OverseasChartFetch> {
        let (exchcd, symbol) = options.normalized();
        let start_yyyymmdd = options.start_yyyymmdd;
        let end_yyyymmdd = options.end_yyyymmdd;
        let max_pages = options.max_pages;
        let guard = options.guard;
        let lane = options.lane();
        let work_unit = format!("{exchcd}{symbol}:{ncnt}m");
        let mut acc = OverseasChartFetch::new("g3203");
        acc.request_generation = crate::us_chart_observation::next_generation();
        acc.first_page_requested_at = Some(chrono::Utc::now().timestamp());
        acc.requested_start_date = start_yyyymmdd.to_string();
        let mut cts_date = String::new();
        let mut cts_time = String::new();
        let mut throttle_retries: u32 = 0;
        let mut pages: u32 = 0;
        // 종료는 **LS 응답**(`continuation_after_page`) 또는 **요청 하한**이 결정한다.
        // `max_pages` 는 폭주 방지 최후 방어선일 뿐이다.
        while pages < max_pages {
            // 벽시계 상한([`OverseasWalkGuard`]). **받은 봉을 버리지 않는다** —
            // `end_signal` 을 세우지 않고 빠져나가므로 `truncated=true` 가 되고,
            // 호출부가 미완으로 분류해 재개 커서를 남긴다. 바깥
            // `timed_fetch` 가 future 를 취소해 버리는 것과 정반대의 결과다.
            if !guard_reserve_call(guard) {
                break;
            }
            let body = serde_json::json!({
                "g3203InBlock": {
                    // 지연구분 "R" — 기존 해외 TR 사용처와 동일(handlers/symbols.go:355 g3190,
                    // :353 g3104). DOC:7552 의 g3101 요청 예시 값도 R 이다.
                    "delaygb": "R",
                    "keysymbol": format!("{exchcd}{symbol}"),
                    "exchcd": exchcd,
                    "symbol": symbol,
                    "ncnt": ncnt,
                    // 비압축 상한 500행/페이지. OpenAPI 는 압축을 제공하지 않으므로
                    // comp_yn 은 "N" 고정이다(DOC:6600 국내 동형 TR 의 온전한 렌더).
                    "qrycnt": OVERSEAS_CHART_PAGE_ROWS,
                    "comp_yn": "N",
                    "sdate": start_yyyymmdd,
                    "edate": end_yyyymmdd,
                    "cts_date": cts_date,
                    "cts_time": cts_time,
                }
            });
            let outcome = self
                .post_overseas_chart(OverseasChartRequest {
                    tr_cd: "g3203",
                    body: &body,
                    first_page: cts_date.is_empty() && cts_time.is_empty(),
                    lane,
                    work_unit: &work_unit,
                    execution_window: None,
                    max_physical_attempts: None,
                })
                .await?;
            let page = match outcome {
                OverseasPageOutcome::NoData(_) => {
                    acc.genuine_empty = acc.candles.is_empty();
                    acc.end_signal = Some(EndSignal::NoData);
                    break;
                }
                OverseasPageOutcome::Throttled { message: msg, .. } => {
                    throttle_retries += 1;
                    if throttle_retries >= OVERSEAS_CHART_MAX_THROTTLE_RETRIES {
                        // 끝이 아니라 일시 장애 — 타입으로 실어 보낸다
                        // ([`OverseasThrottleExhausted`] 문서: HTTP 500 은 재현되지
                        // 않았고 자료 없음은 200+0행으로 온다).
                        return Err(anyhow::Error::new(OverseasThrottleExhausted {
                            tr: "g3203".to_string(),
                            target: format!("{exchcd}{symbol}/{ncnt}m"),
                            pages,
                            retries: throttle_retries,
                            last_body: msg,
                        }));
                    }
                    {
                        tokio::time::sleep(ls_retry_delay(throttle_retries)).await;
                    }
                    continue; // 같은 커서를 다시 (커서를 절대 전진시키지 않는다)
                }
                OverseasPageOutcome::Page(p) => p,
            };
            throttle_retries = 0;
            acc.absorb_header(&page.payload, "g3203OutBlock");
            let rows = parse_g3203_candles(&page.payload);
            acc.parse_errors += g3203_parse_errors(&page.payload, &rows);
            let row_len = rows.len();
            let ob = page.payload.get("g3203OutBlock");
            let next_date = block_text(ob, "cts_date");
            let next_time = block_text(ob, "cts_time");
            let verdict = continuation_after_page(
                &page.tr_cont,
                row_len,
                (&next_date, &next_time),
                (&cts_date, &cts_time),
            )
            .with_context(|| {
                format!(
                    "ls g3203 {exchcd}{symbol}/{ncnt}m invalid continuation cursor after page {}",
                    pages + 1
                )
            })?;
            // 유계 모드: 하한 이전 날짜가 섞여 나오면 요청 구간을 다 받은 것이다.
            if let Some(floor) = stop_before_local_date {
                if rows.iter().any(|c| c.local_date.as_str() < floor) {
                    acc.reached_floor = true;
                }
            }
            // UC-4 꼬리: 원문 `ts` 는 구간 끝 라벨이다(보정은 `finish_minute`). 시작 =
            // 끝 − ncnt분이 경계보다 이르면 경계까지 이어졌다.
            if let Some(since) = stop_before_start_ts {
                let span = i64::from(ncnt.max(1)) * 60;
                if rows.iter().any(|c| c.ts - span < since) {
                    acc.reached_floor = true;
                }
            }
            if row_len > 0 {
                pages += 1;
                acc.candles.extend(rows);
            }
            if let Some(sig) = verdict {
                if sig == EndSignal::NoData {
                    acc.genuine_empty = acc.candles.is_empty();
                }
                acc.end_signal = Some(sig);
                break;
            }
            if acc.reached_floor {
                break;
            }
            cts_date = next_date;
            cts_time = next_time;
        }
        acc.pages = pages;
        // 절단 = LS 도 끝을 말하지 않았고 우리 하한에도 못 닿았다. 페이지 수를 세지
        // 않는다 — 상한과 실제 행수가 우연히 같아도 응답이 끝을 알렸으면 완료다.
        acc.truncated = acc.end_signal.is_none() && !acc.reached_floor;
        // **이 함수의 출력은 구간 시작 라벨이다.** 원문 끝 라벨은 파서까지고, 경계
        // 보정은 여기 한 곳에서만 일어난다(`finish_minute` 문서 참조) — 그래야 차트
        // 라우트든 캔들 스토어 라이터든 같은 규약의 봉을 받는다.
        let mut duplicate_values = std::collections::BTreeMap::new();
        for row in &acc.candles {
            let value = [row.open, row.high, row.low, row.close, row.volume];
            if duplicate_values
                .insert(row.ts, value)
                .is_some_and(|prior| prior != value)
            {
                acc.parse_errors += 1;
            }
        }
        acc.completed_at = Some(chrono::Utc::now().timestamp());
        acc.finish_minute(ncnt);
        Ok(acc)
    }

    /// 해외주식 일·주·월·년봉(`g3204`). `sujung="Y"` 로 수정주가를 요청한다(국장
    /// t8451 과 같은 규약 — 액면분할·배당락이 소스에서 반영된 값).
    ///
    /// **`gubun` 매핑은 부분 미검증이다.** 문서가 명시한 값은 `5:년` 하나뿐이고
    /// (DOC:22315 "주기구분(5:년)"), 나머지는 국내 동형 TR `t8451`(2:일 3:주 4:월
    /// 5:년, `ls_period_gubun` 에서 실사용 검증됨)과 같은 코드표라는 **추정**이다.
    /// 추정을 코드에 숨기지 않으려고 응답에 `gubun` 을 그대로 실어 보낸다 —
    /// 프로브 1콜이면 확정된다(CLAUDE.md 19: 브로커 코드 추측 금지).
    #[allow(clippy::too_many_arguments)]
    pub async fn fetch_overseas_daily_chart(
        &self,
        exchcd: &str,
        symbol: &str,
        period: &str,
        start_yyyymmdd: &str,
        end_yyyymmdd: &str,
        max_pages: u32,
        guard: Option<&OverseasWalkGuard>,
    ) -> Result<OverseasChartFetch> {
        let options = OverseasChartFetchOptions::new(
            exchcd,
            symbol,
            start_yyyymmdd,
            end_yyyymmdd,
            max_pages,
            guard,
        );
        self.fetch_overseas_daily_chart_inner(options, period, None, None)
            .await
    }

    #[allow(clippy::too_many_arguments)]
    async fn fetch_overseas_daily_chart_inner(
        &self,
        options: OverseasChartFetchOptions<'_>,
        period: &str,
        execution_window: Option<crate::ls_coordinator::ExecutionWindow>,
        max_physical_attempts: Option<u8>,
    ) -> Result<OverseasChartFetch> {
        let (exchcd, symbol) = options.normalized();
        let start_yyyymmdd = options.start_yyyymmdd;
        let end_yyyymmdd = options.end_yyyymmdd;
        let max_pages = options.max_pages;
        let guard = options.guard;
        let gubun = ls_period_gubun(period);
        let lane = options.lane();
        let work_unit = format!("{exchcd}{symbol}:{period}");
        let mut acc = OverseasChartFetch::new("g3204");
        acc.gubun = gubun.to_string();
        let mut cts_date = String::new();
        let mut cts_info = String::new();
        let mut throttle_retries: u32 = 0;
        let mut pages: u32 = 0;
        let mut physical_remaining = max_physical_attempts;
        // 종료는 **LS 응답이 결정한다**(`continuation_after_page`). `max_pages` 는
        // 폭주 방지 최후 방어선일 뿐이고, 그 값이 걸려서 멈추면 완료가 아니라 미완이다.
        while pages < max_pages {
            if physical_remaining == Some(0) {
                return Err(anyhow::Error::new(OverseasThrottleExhausted {
                    tr: "g3204".to_string(),
                    target: format!("{exchcd}{symbol}/{period}"),
                    pages,
                    retries: throttle_retries,
                    last_body: "physical send budget exhausted".to_string(),
                }));
            }
            // 벽시계 상한 — 분봉 walk 과 같은 규약(부분 결과를 살려서 반환한다).
            if !guard_reserve_call(guard) {
                break;
            }
            let body = serde_json::json!({
                "g3204InBlock": {
                    "sujung": "Y",
                    "delaygb": "R",
                    "keysymbol": format!("{exchcd}{symbol}"),
                    "exchcd": exchcd,
                    "symbol": symbol,
                    "gubun": gubun,
                    "qrycnt": OVERSEAS_CHART_PAGE_ROWS,
                    "comp_yn": "N",
                    "sdate": start_yyyymmdd,
                    "edate": end_yyyymmdd,
                    "cts_date": cts_date,
                    "cts_info": cts_info,
                }
            });
            let outcome = self
                .post_overseas_chart(OverseasChartRequest {
                    tr_cd: "g3204",
                    body: &body,
                    first_page: cts_date.is_empty() && cts_info.is_empty(),
                    lane,
                    work_unit: &work_unit,
                    execution_window,
                    max_physical_attempts: physical_remaining,
                })
                .await?;
            let page = match outcome {
                OverseasPageOutcome::NoData(attempts) => {
                    if let Some(remaining) = physical_remaining.as_mut() {
                        *remaining =
                            remaining.saturating_sub(u8::try_from(attempts).unwrap_or(u8::MAX));
                    }
                    acc.genuine_empty = acc.candles.is_empty();
                    acc.end_signal = Some(EndSignal::NoData);
                    break;
                }
                OverseasPageOutcome::Throttled {
                    message: msg,
                    attempts,
                } => {
                    if let Some(remaining) = physical_remaining.as_mut() {
                        *remaining =
                            remaining.saturating_sub(u8::try_from(attempts).unwrap_or(u8::MAX));
                    }
                    throttle_retries += 1;
                    if max_physical_attempts.is_some()
                        || throttle_retries >= OVERSEAS_CHART_MAX_THROTTLE_RETRIES
                    {
                        // **끝이 아니라 일시 장애다.** 타입을 실어 보내야 호출부가
                        // "완료 아님 + 다음 런 재개"로 분류할 수 있다.
                        return Err(anyhow::Error::new(OverseasThrottleExhausted {
                            tr: "g3204".to_string(),
                            target: format!("{exchcd}{symbol}/{period}"),
                            pages,
                            retries: throttle_retries,
                            last_body: msg,
                        }));
                    }
                    {
                        tokio::time::sleep(ls_retry_delay(throttle_retries)).await;
                    }
                    continue;
                }
                OverseasPageOutcome::Page(p) => {
                    if let Some(remaining) = physical_remaining.as_mut() {
                        *remaining =
                            remaining.saturating_sub(u8::try_from(p.attempts).unwrap_or(u8::MAX));
                    }
                    p
                }
            };
            throttle_retries = 0;
            acc.absorb_header(&page.payload, "g3204OutBlock");
            let rows = parse_g3204_candles(&page.payload);
            let row_len = rows.len();
            let ob = page.payload.get("g3204OutBlock");
            let next_date = block_text(ob, "cts_date");
            let next_info = block_text(ob, "cts_info");
            let verdict = continuation_after_page(
                &page.tr_cont,
                row_len,
                (&next_date, &next_info),
                (&cts_date, &cts_info),
            )
            .with_context(|| {
                format!(
                    "ls g3204 {exchcd}{symbol}/{period} invalid continuation cursor after page {}",
                    pages + 1
                )
            })?;
            if row_len > 0 {
                pages += 1;
                acc.candles.extend(rows);
            }
            if let Some(sig) = verdict {
                if sig == EndSignal::NoData {
                    acc.genuine_empty = acc.candles.is_empty();
                }
                acc.end_signal = Some(sig);
                break;
            }
            cts_date = next_date;
            cts_info = next_info;
        }
        acc.pages = pages;
        // 절단 = "LS 가 끝났다고 말하지 않았다". 페이지 수를 세지 않는다 — 상한과
        // 실제 행수가 우연히 같아도 응답이 끝을 알렸으면 완료다.
        acc.truncated = acc.end_signal.is_none();
        acc.finish();
        Ok(acc)
    }

    /// 해외 차트 TR 한 페이지 POST. 국장 t8451/t8452 walk 과 **같은 오류 분류**를
    /// 쓴다: `IGW40011`(자료 없음)은 정상 종료, 그 밖의 non-2xx/네트워크 오류/
    /// `IGW00201`은 같은 커서 재시도 대상, 토큰 거부는 즉시 Err(여기서는 재발급을
    /// 하지 않는다 — 호출자가 페이지 루프를 다시 돌면 새 토큰을 받는다).
    ///
    /// **응답 헤더 `tr_cont` 를 본문과 함께 꺼낸다** — 본문을 소비하기 전에 읽어야
    /// 한다(`resp.text()` 가 `resp` 를 가져간다). 종전 구현이 헤더를 버려서 명세가
    /// 정의한 유일한 공식 종료 신호를 못 봤다([`OverseasPage`] 문서).
    async fn post_overseas_chart(
        &self,
        request: OverseasChartRequest<'_>,
    ) -> Result<OverseasPageOutcome> {
        let OverseasChartRequest {
            tr_cd,
            body,
            first_page,
            lane,
            work_unit,
            execution_window,
            max_physical_attempts,
        } = request;
        // Keep retry ownership explicit; pacing belongs to the shared coordinator.
        let validation_cap = crate::us_chart_lane::validation().then_some(1);
        let max_physical_attempts = validation_cap.or(max_physical_attempts);
        let cursor = request_cursor(body);
        let response = self
            .send_coordinated(CoordinatedRequest {
                body,
                tr: tr_cd,
                lane,
                cursor: &cursor,
                work_unit,
                continuation: LsContinuation::new("", !first_page),
                execution_window,
                max_physical_attempts,
            })
            .await?;
        let status_ok = response.status_ok();
        let attempts = response.attempts;
        let network_err = response.network_error.is_some();
        let tr_cont = tr_cont_header(&response.headers);
        let tr_cont_key = tr_cont_key_header(&response.headers);
        let body_text = if let Some(error) = response.network_error {
            error
        } else {
            response.body
        };
        if ls_rsp_cd_is(&body_text, "IGW40011") {
            return Ok(OverseasPageOutcome::NoData(attempts));
        }
        if ls_token_invalid(&body_text) {
            return Err(anyhow!(
                "ls {tr_cd} token rejected by central egress: rsp_cd=IGW00121"
            ));
        }
        if network_err
            || !status_ok
            || ls_rsp_cd_is(&body_text, "IGW00201")
        {
            return Ok(OverseasPageOutcome::Throttled {
                message: ls_safe_error_summary(&body_text),
                attempts,
            });
        }
        let payload: Value =
            serde_json::from_str(&body_text).with_context(|| format!("ls {tr_cd} json"))?;
        let rsp_cd = payload.get("rsp_cd").and_then(Value::as_str).unwrap_or("");
        if !matches!(rsp_cd.trim(), "00000" | "00001" | "00136") {
            return Err(anyhow!(
                "ls {tr_cd} rsp_cd={rsp_cd}: {}",
                payload.get("rsp_msg").and_then(Value::as_str).unwrap_or("")
            ));
        }
        for block in [format!("{tr_cd}OutBlock"), format!("{tr_cd}OutBlock1")] {
            if payload.get(&block).is_none() {
                return Err(anyhow!("ls {tr_cd} response missing expected {block}"));
            }
        }
        Ok(OverseasPageOutcome::Page(OverseasPage {
            payload,
            tr_cont,
            tr_cont_key,
            attempts,
        }))
    }

    /// POST one LS TR body through the provider-wide coordinator
    /// budget with the candle backfill) with the same throttle discipline as the
    /// chart fetchers: any non-2xx / network error / IGW00201 body retries the
    /// SAME request with backoff (LS surfaces throttle bursts as bare 500s too);
    /// a persistent block is Err. `IGW40011`(조회할 자료 없음) resolves to
    /// `Value::Null` so parsers yield an empty result instead of an error.
    /// Single-shot — no tr_cont continuation; callers bound their own
    /// ranges/counts (스펙: 각 TR의 fromdt/todt·cnt·cts는 요청 측에서 제한).
    /// 연속조회가 필요한 TR은 `call_tr_paged`로 페이지별 tr_cont를 명시한다.
    async fn call_tr(&self, _path: &str, tr_cd: &str, body: Value) -> Result<Value> {
        self.call_tr_paged("", tr_cd, body, false).await
    }

    /// `call_tr`의 연속조회 변형 — `continuation=true`면 tr_cont 헤더를 Y로
    /// 보낸다(스펙: 연속 조회시 이전 OutBlock의 cts 값 + tr_cont Y). 나머지
    /// 재시도/IGW 처리 규약은 call_tr와 동일.
    async fn call_tr_paged(
        &self,
        _path: &str,
        tr_cd: &str,
        body: Value,
        continuation: bool,
    ) -> Result<Value> {
        Ok(self
            .call_tr_page(_path, tr_cd, body, "", continuation)
            .await?
            .payload)
    }

    /// `call_tr_paged`의 본문+응답 `tr_cont` 보존형. cursor가 본문에 없는
    /// o3101도 서버의 연속조회 세션을 이어갈 수 있게 헤더를 잃지 않는다.
    async fn call_tr_page(
        &self,
        _path: &str,
        tr_cd: &str,
        body: Value,
        continuation_key: &str,
        continuation: bool,
    ) -> Result<OverseasPage> {
        self.call_tr_page_lane(TrPageRequest {
            tr_cd,
            body,
            continuation_key,
            continuation,
            lane: "live-refresh",
            validate_provider: true,
            execution_window: None,
        })
        .await
    }

    async fn call_tr_page_lane(&self, request: TrPageRequest<'_>) -> Result<OverseasPage> {
        let TrPageRequest {
            tr_cd,
            body,
            continuation_key,
            continuation,
            lane,
            validate_provider,
            execution_window,
        } = request;
        let cursor = request_cursor(&body);
        let response = self
            .send_coordinated(CoordinatedRequest {
                body: &body,
                tr: tr_cd,
                lane,
                cursor: &cursor,
                work_unit: tr_cd,
                continuation: LsContinuation::new(continuation_key, continuation),
                execution_window,
                max_physical_attempts: None,
            })
            .await?;
        let status_ok = response.status_ok();
        let network_err = response.network_error.is_some();
        let tr_cont = tr_cont_header(&response.headers);
        let tr_cont_key = tr_cont_key_header(&response.headers);
        let body_text = response.body;
        let attempts = response.attempts;
        // Genuine "no data for this query" — never retried, empty result.
        if ls_rsp_cd_is(&body_text, "IGW40011") {
            return Ok(OverseasPage {
                payload: Value::Null,
                tr_cont,
                tr_cont_key,
                attempts,
            });
        }
        // OAuth 캐시와 재발급은 중앙 egress만 소유한다. 호출자는 토큰 거부를
        // 재전송으로 감추지 않고 명시 오류로 올린다.
        if ls_token_invalid(&body_text) {
            return Err(anyhow!(
                "ls {tr_cd} token rejected by central egress: rsp_cd=IGW00121"
            ));
        }
        let throttled = network_err
            || !status_ok
            || ls_rsp_cd_is(&body_text, "IGW00201");
        if throttled {
            return Err(anyhow!(
                "ls {tr_cd} throttled/errored after central retry policy: {}",
                ls_safe_error_summary(&body_text)
            ));
        }
        let payload: Value =
            serde_json::from_str(&body_text).with_context(|| format!("ls {tr_cd} json"))?;
        if validate_provider {
            // Provider code and expected schema are independent of transport
            // success. An OutBlock must never mask a non-success rsp_cd. The
            // ingestion caller defers this check by one layer so it can persist
            // a typed ProviderProof containing the exact raw response.
            let rsp_cd = payload.get("rsp_cd").and_then(|v| v.as_str()).unwrap_or("");
            let expected_out_block = format!("{tr_cd}OutBlock");
            if !matches!(rsp_cd.trim(), "00000" | "00001" | "00136") {
                return Err(anyhow!(
                    "ls {tr_cd} rsp_cd={rsp_cd}: {}",
                    payload
                        .get("rsp_msg")
                        .and_then(|v| v.as_str())
                        .unwrap_or("")
                ));
            }
            if payload.get(&expected_out_block).is_none() {
                // t3518 returns success + this business message, without either
                // output block, for an unavailable series (SPX/DJI minutes and
                // ticks, observed 2026-10-21). Keep it an upstream failure, not
                // an empty successful chart or a schema-change diagnosis.
                if tr_cd == "t3518"
                    && payload.get("rsp_msg").and_then(Value::as_str)
                        == Some("자료가 존재하지 않습니다.")
                {
                    return Err(anyhow!(
                        "ls t3518 no_data: rsp_cd={rsp_cd}, rsp_msg=자료가 존재하지 않습니다."
                    ));
                }
                return Err(anyhow!(
                    "ls {tr_cd} response missing expected {expected_out_block}"
                ));
            }
        }
        Ok(OverseasPage {
            payload,
            tr_cont,
            tr_cont_key,
            attempts,
        })
    }




    /// g3101 해외주식 현재가 상세. GSC 실시간 스냅샷에 없는 52주 고저·PER·EPS
    /// hero 필드를 보강하며 Gateway cache 뒤에서만 사용한다.
    pub async fn fetch_overseas_quote_detail(&self, exchcd: &str, symbol: &str) -> Result<Value> {
        let symbol = symbol.trim().to_ascii_uppercase();
        let exchcd = exchcd.trim();
        self.call_tr(
            "/overseas-stock/market-data",
            "g3101",
            serde_json::json!({
                "g3101InBlock": {
                    "delaygb": "R",
                    "keysymbol": format!("{exchcd}{symbol}"),
                    "exchcd": exchcd,
                    "symbol": symbol,
                }
            }),
        )
        .await
    }




    /// SPLIT-P3D: bounded UI t3518 walk. Keep the existing kind=S parser,
    /// provider cursor and coordinator priority; never submit a store miss.
    #[cfg(test)]
    pub(crate) async fn fetch_overseas_index_series(
        &self,
        symbol: &str,
        timeframe: &str,
        count: usize,
    ) -> Result<Value> {
        self.fetch_overseas_index_series_in(None, symbol, timeframe, count)
            .await
    }

    pub(crate) async fn fetch_overseas_index_series_in(
        &self,
        data_root: Option<&str>,
        symbol: &str,
        timeframe: &str,
        count: usize,
    ) -> Result<Value> {
        let (jgbn, nmin) = ls_overseas_index_query(timeframe)
            .ok_or_else(|| anyhow!("unsupported overseas index timeframe"))?;
        let count = count.clamp(2, 500);
        // Intraday t3518 prepends up to 16 post-close rows (16:01~16:16 ET) at the
        // head of page 1; add headroom so small UI count requests still retrieve
        // regular-session bars without exhausting the page bound.
        let wire_cnt = if jgbn == "3" {
            count.saturating_add(20).min(500)
        } else {
            count
        };
        let mut rows = std::collections::BTreeMap::new();
        // Official first-page cursor is a space, not an empty string.
        let (mut date, mut time, mut key) = (" ".to_owned(), " ".to_owned(), String::new());
        let mut seen = std::collections::HashSet::new();
        let mut pages = 0;
        let mut complete = false;
        // Retain the exact receipt time of the page that first supplied each adopted bar,
        // preserving subsecond precision so concurrent responses in the same second stay ordered.
        let mut row_received: std::collections::BTreeMap<i64, chrono::DateTime<chrono::Utc>> =
            std::collections::BTreeMap::new();
        let mut index_windows = if jgbn == "3" {
            match data_root.map(str::to_owned) {
                Some(root) => tokio::task::spawn_blocking(move || {
                    crate::wts_calendar::IndexRegularWindowLookup::load(Some(&root))
                })
                .await
                .unwrap_or_default(),
                None => crate::wts_calendar::IndexRegularWindowLookup::default(),
            }
        } else {
            crate::wts_calendar::IndexRegularWindowLookup::default()
        };
        // Same UI bound as the equity chart: finite pages plus handler timeout.
        for _ in 0..3 {
            let page = self
                .call_tr_page_lane(TrPageRequest {
                    tr_cd: "t3518",
                    body: serde_json::json!({"t3518InBlock": {
                        "kind": "S", "symbol": symbol, "cnt": wire_cnt,
                        "jgbn": jgbn, "nmin": nmin, "cts_date": date, "cts_time": time,
                    }}),
                    continuation_key: &key,
                    continuation: pages > 0,
                    lane: "interactive-market-data",
                    validate_provider: true,
                    execution_window: None,
                })
                .await?;
            let page_at = chrono::Utc::now();
            pages += 1;
            let raw_empty = page
                .payload
                .get("t3518OutBlock1")
                .and_then(Value::as_array)
                .is_none_or(Vec::is_empty);
            let candles =
                parse_t3518_candles_with_lookup(&page.payload, timeframe, &mut index_windows);
            for candle in candles {
                // Pages run newest first: retain the first observation and its page time at an overlap.
                rows.entry(candle.ts).or_insert_with(|| {
                    row_received.insert(candle.ts, page_at);
                    candle
                });
            }
            let block = page.payload.get("t3518OutBlock").unwrap_or(&Value::Null);
            let next_date = block_text(Some(block), "cts_date");
            let next_time = block_text(Some(block), "cts_time");
            if rows.len() >= count || raw_empty || page.tr_cont == "N" || next_date.is_empty() {
                complete = true;
                break;
            }
            if !seen.insert((
                next_date.clone(),
                next_time.clone(),
                page.tr_cont_key.clone(),
            )) {
                break;
            }
            date = next_date;
            time = next_time;
            key = page.tr_cont_key;
        }
        let mut candles = rows.into_values().collect::<Vec<_>>();
        if candles.len() > count {
            candles.drain(..candles.len() - count);
        }
        // Said only when the newest returned bar was itself delivered in this call;
        // preserve nanosecond precision on the wire for ordering within the same second.
        let latest_received = candles.last().and_then(|last| {
            row_received.get(&last.ts).map(|at| {
                serde_json::json!({
                    "ts": last.ts,
                    "at": at.to_rfc3339_opts(chrono::SecondsFormat::Nanos, true),
                })
            })
        });
        let mut response =
            serde_json::json!({"source":"ls-t3518", "tr":"t3518", "symbol":symbol,
            "timeframe":timeframe, "count":candles.len(), "candles":candles,
            "pages":pages, "truncated":!complete, "latest_received": latest_received});
        let period = match jgbn {
            "0" => Some("D"),
            "1" => Some("W"),
            "2" => Some("M"),
            _ => None,
        };
        if let Some(period) = period {
            let forming_bars = overseas_index_forming_bars(
                symbol,
                period,
                &candles,
                chrono::Utc::now().timestamp(),
            )?;
            response["forming_bars"] = serde_json::json!(forming_bars);
        }
        Ok(response)
    }

    /// The official local t3521 catalog defines the request but no output field
    /// schema. Preserve its provider payload instead of inventing quote scaling.
    pub(crate) async fn fetch_overseas_index_quote(&self, symbol: &str) -> Result<Value> {
        self.call_tr(
            "/stock/investinfo",
            "t3521",
            serde_json::json!({"t3521InBlock":{"kind":"S", "symbol":symbol}}),
        )
        .await
    }


}

/// LS가 "이 토큰은 무효"라고 거부한 응답인지 판별한다(`IGW00121 유효하지 않은
/// token 입니다.`).
///
/// **로컬 캐시 만료시각은 LS쪽 유효성의 근거가 못 된다.** 스펙(3.2 접근토큰
/// 발급)상 실제 수명은 "신청일로부터 **익일 07시**"라는 고정 벽시계인데, LS가
/// 주는 `expires_in` 은 발급 시각과 무관한 **상수 83099초(23h04m59s)** 다
/// (2026-08-03 실측: 08:47:02 발급분과 09:23:03 발급분이 둘 다 83099 — 고정
/// 시각까지의 카운트다운이었다면 36분 차이가 났어야 한다).
/// 그래서 `now + expires_in` 은 07시 이전에 받은 토큰의 수명을 **과대평가**하고,
/// 저녁에 발급한 토큰은 다음날 07시에 이미 죽었는데도 캐시는 그날 21시까지
/// 살아있다고 믿는다 → 그 사이 장 전체가 이 경로로 죽는다.
/// 따라서 무효 여부는 **응답으로만** 판별하고 그때 캐시를 버린다.
/// (ls-market-feed 는 07:55 KST 일일 재접속, api-gateway 는 `Reconnect` 로 이미
/// 이 수명을 보정하고 있다 — 코어엔진에만 그 보정이 없었다.)
fn ls_token_invalid(body: &str) -> bool {
    ls_rsp_cd_is(body, "IGW00121")
}

/// 오류 문자열용 요약: 업스트림 원문 대신 안전한 `rsp_cd`(있으면)만 담는다.
fn ls_safe_error_summary(body: &str) -> String {
    let code = serde_json::from_str::<Value>(body)
        .ok()
        .and_then(|v| v.get("rsp_cd").and_then(Value::as_str).map(str::to_owned))
        .filter(|c| {
            !c.is_empty()
                && c.len() <= 64
                && c.bytes()
                    .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-'))
        });
    match code {
        Some(c) => format!("rsp_cd={c}"),
        None => "non-success response".to_string(),
    }
}

/// 최상위 JSON `rsp_cd` 필드가 정확히 `code` 인지 판정한다. 메시지 문구나
/// 본문 부분일치만으로는 분류하지 않는다(Go `ls/client.go` 와 동일).
fn ls_rsp_cd_is(body: &str, code: &str) -> bool {
    serde_json::from_str::<Value>(body)
        .ok()
        .and_then(|v| v.get("rsp_cd").and_then(Value::as_str).map(|c| c.trim() == code))
        .unwrap_or(false)
}


fn overseas_index_forming_bars(
    symbol: &str,
    period: &str,
    candles: &[Candle],
    as_of_ts: i64,
) -> Result<Vec<Candle>> {
    let (axis, _) = symbol.split_once('@').context("invalid US index coordinate")?;
    let key = crate::history_cache::Key {
        market: "us".into(),
        axis: axis.into(),
        symbol: symbol.into(),
        timeframe: period.into(),
        adjusted: true,
        session: "regular".into(),
    };
    let mut forming_bars = Vec::new();
    for candle in candles {
        let (_, settlement_at) = crate::history_cache::bar_timing(&key, candle.ts)?;
        if settlement_at > as_of_ts {
            forming_bars.push(*candle);
        }
    }
    Ok(forming_bars)
}

/// t3518 조회구분: 0=일, 1=주, 2=월, 3=N분.
pub(crate) fn ls_overseas_index_query(timeframe: &str) -> Option<(&'static str, u32)> {
    match timeframe.trim().to_ascii_lowercase().as_str() {
        "1d" | "d" | "daily" => Some(("0", 0)),
        "1w" | "w" | "weekly" => Some(("1", 0)),
        "1mo" | "m" | "monthly" => Some(("2", 0)),
        value => value
            .strip_suffix('m')
            .and_then(|minutes| minutes.parse::<u32>().ok())
            .filter(|minutes| *minutes >= 1)
            .map(|minutes| ("3", minutes)),
    }
}

/// LS t8451 period code: 2=일 3=주 4=월 5=년 (verified live for daily).
pub(crate) fn ls_period_gubun(period: &str) -> &'static str {
    match period.to_ascii_uppercase().as_str() {
        "W" => "3",
        "M" => "4",
        "Y" => "5",
        _ => "2", // D / default
    }
}

/// YYYYMMDD → Unix-second epoch at 00:00 (UTC basis), matching the KIS candle
/// parser so LS and KIS candles share the same `ts` for a given date.
fn parse_yyyymmdd(s: &str) -> i64 {
    if s.len() != 8 {
        return 0;
    }
    let y: i32 = s[0..4].parse().unwrap_or(1970);
    let m: u32 = s[4..6].parse().unwrap_or(1);
    let d: u32 = s[6..8].parse().unwrap_or(1);
    // 일봉 ts 는 **그 날짜의 UTC 자정**이다 — 절대 시각이 아니라 "날짜" 표현이라
    // 어느 타임존에서 읽어도 날짜가 안 바뀌어야 한다. 분봉과 달리 KST 오프셋을
    // 적용하지 않는다. KST 자정으로 바꾸면 `toISOString().slice(0,10)` 로 날짜를
    // 뽑는 차트가 하루씩 밀린다(2026-05-04 -> 05-03).
    chrono::NaiveDate::from_ymd_opt(y, m, d)
        .and_then(|nd| nd.and_hms_opt(0, 0, 0))
        .map(|dt| dt.and_utc().timestamp())
        .unwrap_or(0)
}

fn num(row: &Value, key: &str) -> f64 {
    match row.get(key) {
        Some(Value::Number(n)) => n.as_f64().unwrap_or(0.0),
        Some(Value::String(s)) => s.trim().parse::<f64>().unwrap_or(0.0),
        _ => 0.0,
    }
}

/// Parse LS `t3518` overseas-index rows. Daily+ timestamps are the represented
/// market date at UTC midnight. Intraday wire timestamps are ET interval-end
/// labels (e.g. 1m `09:31..16:00`, 5m `09:35..16:00`, 60m `10:00..16:00`); they
/// are shifted to `interval_start` (matching `g3203` and `us_session.rs`) and
/// filtered to US regular-session bars so post-close rows (`16:01` and
/// `16:02~16:16` flat carry-forward `O=H=L=C, V=0`) never enter charts or cache.
pub(crate) fn parse_t3518_candles(payload: &Value, timeframe: &str) -> Vec<Candle> {
    let mut lookup = crate::wts_calendar::IndexRegularWindowLookup::default();
    parse_t3518_candles_with_lookup(payload, timeframe, &mut lookup)
}

pub(crate) fn parse_t3518_candles_with_lookup(
    payload: &Value,
    timeframe: &str,
    index_windows: &mut crate::wts_calendar::IndexRegularWindowLookup,
) -> Vec<Candle> {
    let Some(rows) = payload.get("t3518OutBlock1").and_then(Value::as_array) else {
        return Vec::new();
    };
    let intraday_minutes = ls_overseas_index_query(timeframe)
        .filter(|query| query.0 == "3")
        .map(|query| query.1);
    let mut out = rows
        .iter()
        .filter_map(|row| {
            let date = row.get("date").and_then(Value::as_str).unwrap_or_default();
            let raw_time = row.get("time").and_then(Value::as_str).unwrap_or_default();
            let time = raw_time.get(..6).unwrap_or(raw_time);
            let ts = if let Some(minutes) = intraday_minutes {
                let end_ts = crate::us_session::local_yyyymmdd_hhmmss_to_epoch(date, time);
                if end_ts <= 0 {
                    return None;
                }
                let start_ts = end_ts - i64::from(minutes) * 60;
                if start_ts <= 0
                    || !crate::us_minute::is_us_regular_index_minute_bar_with_lookup(
                        index_windows,
                        start_ts,
                        minutes,
                    )
                {
                    return None;
                }
                start_ts
            } else {
                parse_yyyymmdd(date)
            };
            (ts > 0).then(|| Candle {
                ts,
                // Official t3518 kind=S schema: the wire fields are Number(9.4),
                // but overseas-index prices have two display decimals. The
                // official 2023-06-02 NASDAQ example therefore carries
                // 132.4077 for 13,240.77. Keep volume unscaled.
                open: num(row, "open") * 100.0,
                high: num(row, "high") * 100.0,
                low: num(row, "low") * 100.0,
                close: num(row, "price") * 100.0,
                volume: num(row, "volume"),
            })
        })
        .collect::<Vec<_>>();
    out.sort_by_key(|candle| candle.ts);
    out.dedup_by_key(|candle| candle.ts);
    out
}




#[derive(Clone, Debug, serde::Serialize, serde::Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum T8451MetadataState {
    Missing,
    Blank,
    Zero,
    Valid,
    Invalid,
}

#[derive(Clone, Debug, serde::Serialize, serde::Deserialize, PartialEq, Eq)]
pub struct T8451MetadataField {
    pub state: T8451MetadataState,
    pub raw: Option<String>,
}

#[derive(Clone, Debug, serde::Serialize, serde::Deserialize, PartialEq, Eq)]
pub struct T8451SessionMetadata {
    pub header_present: bool,
    pub krx_fm_s_time: T8451MetadataField,
    pub krx_fm_e_time: T8451MetadataField,
    pub krx_fm_dshmin: T8451MetadataField,
    pub krx_am_s_time: T8451MetadataField,
    pub krx_am_e_time: T8451MetadataField,
    pub krx_am_dshmin: T8451MetadataField,
}

/// Reads only t8451's response header block. This metadata does not change the
/// candle rows and is not copied to t8452/t8453 before their wire is verified.
pub fn parse_t8451_session_metadata(payload: &Value) -> T8451SessionMetadata {
    let header = payload.get("t8451OutBlock").and_then(Value::as_object);
    let field = |name, kind| parse_t8451_metadata_field(header.and_then(|h| h.get(name)), kind);
    T8451SessionMetadata {
        header_present: header.is_some(),
        krx_fm_s_time: field("krx_fm_s_time", T8451MetadataKind::Hhmmss),
        krx_fm_e_time: field("krx_fm_e_time", T8451MetadataKind::Hhmmss),
        krx_fm_dshmin: field("krx_fm_dshmin", T8451MetadataKind::Dshmin),
        krx_am_s_time: field("krx_am_s_time", T8451MetadataKind::Hhmmss),
        krx_am_e_time: field("krx_am_e_time", T8451MetadataKind::Hhmmss),
        krx_am_dshmin: field("krx_am_dshmin", T8451MetadataKind::Dshmin),
    }
}

#[derive(Clone, Copy)]
enum T8451MetadataKind {
    Hhmmss,
    Dshmin,
}

fn parse_t8451_metadata_field(
    value: Option<&Value>,
    kind: T8451MetadataKind,
) -> T8451MetadataField {
    let Some(value) = value else {
        return T8451MetadataField {
            state: T8451MetadataState::Missing,
            raw: None,
        };
    };
    let Some(raw) = value.as_str() else {
        return T8451MetadataField {
            state: T8451MetadataState::Invalid,
            raw: Some(value.to_string()),
        };
    };
    let state = if raw.trim().is_empty() {
        T8451MetadataState::Blank
    } else {
        match kind {
            T8451MetadataKind::Hhmmss if raw == "000000" => T8451MetadataState::Zero,
            T8451MetadataKind::Dshmin if raw == "00" => T8451MetadataState::Zero,
            T8451MetadataKind::Hhmmss if valid_hhmmss(raw) => T8451MetadataState::Valid,
            T8451MetadataKind::Dshmin
                if raw.len() == 2 && raw.bytes().all(|byte| byte.is_ascii_digit()) =>
            {
                T8451MetadataState::Valid
            }
            _ => T8451MetadataState::Invalid,
        }
    };
    T8451MetadataField {
        state,
        raw: Some(raw.to_string()),
    }
}

fn valid_hhmmss(raw: &str) -> bool {
    raw.len() == 6
        && raw.bytes().all(|byte| byte.is_ascii_digit())
        && raw[0..2].parse::<u8>().is_ok_and(|hour| hour <= 23)
        && raw[2..4].parse::<u8>().is_ok_and(|minute| minute <= 59)
        && raw[4..6].parse::<u8>().is_ok_and(|second| second <= 59)
}




fn text(row: &Value, key: &str) -> String {
    match row.get(key) {
        Some(Value::String(s)) => s.trim().to_string(),
        Some(Value::Number(n)) => n.to_string(),
        _ => String::new(),
    }
}

// ---------------------------------------------------------------------------
// 해외주식(미장) 차트 타입 + 파서 — g3203 / g3204
// ---------------------------------------------------------------------------

/// 해외 차트 TR 한 페이지의 행 수. 비압축 상한이 500이고 OpenAPI 는 압축을
/// 제공하지 않는다(DOC:6600 · DOC:11131 국내 동형 TR 의 온전한 렌더; 해외 행
/// DOC:22245 는 열 폭에서 `"비압축:5"` 로 잘려 있다).
pub(crate) const OVERSEAS_CHART_PAGE_ROWS: u32 = 500;
/// 같은 커서 재시도 상한. 초과하면 Err — 조용한 부분 성공을 만들지 않는다.
const OVERSEAS_CHART_MAX_THROTTLE_RETRIES: u32 = 8;

/// LS REST 페이지 한 장 — 본문 + **응답 헤더의 `tr_cont`**.
///
/// 헤더를 따로 들고 오는 이유: `tr_cont`(연속거래여부)는 명세가 정의한 유일한
/// 공식 종료 신호인데 **본문에는 없다.** 실측(2026-08-09, g3204/t8451 4콜):
/// `body.tr_cont = null`, 응답 헤더 `tr_cont = 'Y'/'N'`. 종전 구현은
/// `resp.text()` 로 본문만 소비하고 헤더를 버려서 이 신호를 한 번도 못 봤다.
struct OverseasPage {
    payload: Value,
    /// 응답 헤더 `tr_cont` 원문. **빈 문자열은 "LS 가 말하지 않았다"** 이지
    /// "계속하라"가 아니다 — 판정은 커서 규칙으로 넘어간다.
    tr_cont: String,
    /// 다음 연속조회에 그대로 돌려보낼 응답 `tr_cont_key`.
    tr_cont_key: String,
    attempts: u32,
}

#[derive(Default)]
struct OverseasFutureMasterAccumulator {
    payload: Option<Value>,
    pages: u32,
    continuation_key: String,
}

impl OverseasFutureMasterAccumulator {
    /// 한 o3101 페이지를 병합하고 다음 페이지 필요 여부를 반환한다.
    /// o3101에는 본문 cursor가 없으므로 명세 헤더 `Y`만 continuation 근거다.
    fn absorb(&mut self, page: OverseasPage) -> Result<bool> {
        let OverseasPage {
            payload,
            tr_cont,
            tr_cont_key,
            ..
        } = page;
        merge_o3101_payload(&mut self.payload, payload)?;
        self.pages += 1;
        let continuation = match tr_cont.trim().to_ascii_uppercase().as_str() {
            "Y" => true,
            "N" | "" => false,
            other => return Err(anyhow!("ls o3101 invalid tr_cont header: {other}")),
        };
        if continuation && tr_cont_key.trim().is_empty() {
            return Err(anyhow!(
                "ls o3101 tr_cont=Y without the required tr_cont_key"
            ));
        }
        self.continuation_key = tr_cont_key;
        if continuation && self.pages >= OVERSEAS_FUTURE_MASTER_MAX_PAGES {
            return Err(anyhow!(
                "ls o3101 still continued after {} pages; refusing partial master",
                OVERSEAS_FUTURE_MASTER_MAX_PAGES
            ));
        }
        Ok(continuation)
    }

    fn finish(self) -> OverseasFutureMasterFetch {
        OverseasFutureMasterFetch {
            payload: self.payload.unwrap_or(Value::Null),
            pages: self.pages,
        }
    }
}

fn merge_o3101_payload(merged: &mut Option<Value>, page: Value) -> Result<()> {
    if page.is_null() {
        if merged.is_none() {
            *merged = Some(Value::Null);
        }
        return Ok(());
    }
    if !page.get("o3101OutBlock").is_some_and(Value::is_array) {
        return Err(anyhow!("ls o3101 response missing array o3101OutBlock"));
    }
    if merged.as_ref().is_none_or(Value::is_null) {
        *merged = Some(page);
        return Ok(());
    }
    let target = merged
        .as_mut()
        .and_then(|value| value.get_mut("o3101OutBlock"))
        .and_then(Value::as_array_mut)
        .ok_or_else(|| anyhow!("ls o3101 merged master lost o3101OutBlock"))?;
    let mut rows = page
        .get("o3101OutBlock")
        .and_then(Value::as_array)
        .cloned()
        .unwrap_or_default();
    target.append(&mut rows);
    Ok(())
}

/// 해외 차트 페이지 POST 한 번의 결과 분류.
enum OverseasPageOutcome {
    /// 정상 페이지 본문 + 응답 헤더.
    Page(OverseasPage),
    /// `IGW40011` — 그 종목/구간에 자료가 없다(정상 종료).
    NoData(u32),
    /// throttle / non-2xx / 네트워크 오류 — 같은 커서로 재시도해야 한다.
    Throttled { message: String, attempts: u32 },
}

/// 해외 차트 walk 이 "더 없다"로 끝난 **근거**. 값의 순서가 곧 신뢰도 순서다.
///
/// 이 열거형이 있어야 백필 체크포인트가 "왜 완료인가"를 검증 가능한 형태로
/// 남긴다 — 종전에는 `truncated: bool` 하나뿐이라 "데이터는 다 받았는데 라벨만
/// 절단"인 상태를 구분할 수 없었다(2026-08-09 43키 오라벨 사고).
#[derive(Debug, Clone, Copy, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum EndSignal {
    /// **1급.** 응답 헤더 `tr_cont=N`. 명세(`docs/broker-apis/`
    /// `ls-sec-openapi-tr-field-spec-ko.md` g3204 응답 "연속거래여부 Y:연속○ N:연속×")
    /// 가 정의한 유일한 공식 필드다.
    TrContN,
    /// **2급.** 커서 센티널 `99999999`/`999999` — 해외 TR(g3203/g3204) 전용.
    CursorSentinel,
    /// 구 원장 역직렬화 호환 전용. N1부터 빈 커서는 종료 증명으로 생성하지 않는다.
    CursorEmpty,
    /// 구 원장 역직렬화 호환 전용. N1부터 정체 커서는 종료 증명으로 생성하지 않는다.
    CursorStalled,
    /// 0행 응답 또는 `IGW40011`("해당 자료가 없습니다").
    NoData,
}

/// 응답 헤더에서 `tr_cont`(연속거래여부)를 꺼낸다. 없으면 빈 문자열 —
/// **"계속하라"가 아니라 "LS 가 말하지 않았다"** 이고, 판정은 커서로 넘어간다.
///
/// 순수 함수로 떼어 둔 이유: 본문이 아니라 헤더를 읽는다는 사실 자체가 이번
/// 수정의 핵심인데, 네트워크 없이는 그 경로를 테스트할 수 없기 때문이다.
pub(crate) fn tr_cont_header(headers: &reqwest::header::HeaderMap) -> String {
    headers
        .get("tr_cont")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .trim()
        .to_string()
}

fn tr_cont_key_header(headers: &reqwest::header::HeaderMap) -> String {
    headers
        .get("tr_cont_key")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .trim()
        .to_string()
}

/// 이 연속키가 "더 없다"를 뜻하는 **센티널**인가.
///
/// 실측(2026-08-09): g3204/g3203 은 마지막 페이지에서 `cts_date="99999999"` 를
/// 준다. t8451/t8452 는 빈 문자열이다.
///
/// # 판정은 `cts_date` 에만 적용한다 — 보조 커서는 신호가 아니다
/// 같은 실측에서 **`cts_info` 는 계속 페이지에서도 `999999`** 였다:
/// `D 1985~today page1` 은 `rows=500`, 헤더 `tr_cont='Y'`, `cts_date='20240808'`
/// 인데 `cts_info='999999'` 다. 보조 커서까지 센티널로 보면 **모든 g3204 walk 이
/// 1페이지(500행)에서 끝나** 일봉이 조용히 2년치로 잘린다. `cts_time` 도 같은
/// 이유로 신뢰하지 않는다(마지막 페이지에서 `999999` 인 것은 관측했지만 계속
/// 페이지에서 무엇인지 확인된 바 없다 — 확인 안 된 값을 종료 신호로 쓰지 않는다).
/// 추가 실측(g3203 82AAPL 1m, `sdate=20070101`): 계속 페이지의 `cts_time` 은
/// `092900` 이라 애초에 센티널 모양이 아니다.
///
/// # 이 판정이 없으면 무한 루프다
/// 센티널을 그대로 되돌려 보내면 LS 는 그것을 "처음부터"로 읽어 **요청 구간의 첫
/// 페이지를 다시 준다.** AAPL D `[19850101, 20140401]` walk 실측:
/// `500행(20120404..20140401) → 316행(20110103..20120403) → 500행 → 316행 …`
/// 이고 커서는 `20120403 ↔ 99999999` 로 **번갈아** 온다. 그래서 종전의
/// "빈 커서 / 제자리 커서" 판정에는 영원히 걸리지 않고 `max_pages` 를 전부 태운 뒤
/// `truncated=true` 로 나갔다 — 데이터는 이미 다 받았는데 라벨만 거짓인 상태다.
pub(crate) fn cursor_is_sentinel(v: &str) -> bool {
    let t = v.trim();
    // 6자리 이상 전부 '9'. 실제 값은 8자리(cts_date) / 6자리(cts_info·cts_time)다.
    !t.is_empty() && t.len() >= 6 && t.bytes().all(|b| b == b'9')
}

/// 한 페이지를 받은 뒤의 계속/종료 판정. **네 walk(t8451/t8452/g3203/g3204)가
/// 공유할 수 있는 순수 함수**라 고정 픽스처로 테스트한다.
///
/// 우선순위:
///  1. 0행 → `NoData`(커서를 볼 것도 없다).
///  2. 응답 헤더 `tr_cont=N` → LS 가 명세 필드로 끝을 알렸다.
///  3. `cts_date` 센티널 → 되돌려 보내면 리셋되므로 **반드시 여기서 끊는다.**
///  4. 빈 커서 / 제자리 커서 → 오류. 둘은 응답 불완전 또는 pagination 결함이며
///     N1 진실성 계약상 유효한 종료 증명을 만들 수 없다.
///
/// `next_cursor`/`prev_cursor` 는 `(주 커서, 보조 커서)` = `(cts_date, cts_info)`
/// 또는 `(cts_date, cts_time)` 이다. **센티널은 주 커서에서만 본다**
/// ([`cursor_is_sentinel`] 문서: 보조 커서는 계속 페이지에서도 `999999` 다).
/// 보조 커서는 "제자리" 판정에만 참여한다.
///
/// `tr_cont_header` 가 비면 2번을 **건너뛴다** — 헤더가 없다는 사실만으로
/// 계속/종료를 단정하지 않고 커서 규칙으로 폴백한다.
pub(crate) fn continuation_after_page(
    tr_cont_header: &str,
    rows_len: usize,
    next_cursor: (&str, &str),
    prev_cursor: (&str, &str),
) -> Result<Option<EndSignal>> {
    if rows_len == 0 {
        return Ok(Some(EndSignal::NoData));
    }
    if tr_cont_header.trim().eq_ignore_ascii_case("N") {
        return Ok(Some(EndSignal::TrContN));
    }
    if cursor_is_sentinel(next_cursor.0) {
        return Ok(Some(EndSignal::CursorSentinel));
    }
    if next_cursor.0.trim().is_empty() {
        return Err(anyhow!(
            "positive-row page lost its primary continuation cursor"
        ));
    }
    if next_cursor == prev_cursor {
        return Err(anyhow!(
            "positive-row page returned a stalled continuation cursor"
        ));
    }
    Ok(None)
}

/// 해외 차트 walk 이 **같은 커서 재시도를 소진**해 끝났다 — 히스토리의 끝이 아니라
/// 일시 장애다. 호출부(`us_candle_store`)가 `anyhow` 체인에서 downcast 해
/// `TransientExhausted` 로 분류하고 **완료로 찍지 않는다.**
///
/// # HTTP 500 을 "끝"으로 승격시키지 않는 이유 (실측 2026-08-09)
/// 사용자 보고로는 t8452 `[20250106,20250110]` 이 HTTP 500 이었는데, 부하 없는
/// 시각에 같은 요청을 2회 보내면 **둘 다 HTTP 200 + rsp_cd=00000 + 0행**이다.
/// 그 500 은 구간의 성질이 아니라 계정 전역 1.1초 게이트의 동시 경합이었다.
/// 500 을 끝으로 읽으면 부하 있는 시간대의 백필이 조용히 얕게 "완료"된다.
///
/// 반대로 "없는 과거를 영원히 두드린다"는 걱정은 성립하지 않는다 — 자료가 없는
/// 구간의 응답은 500 이 아니라 **200 + 0행**이기 때문이다(1930~1940 g3204,
/// 2025-01/2026-01 g3203, 2025-01 t8452 전부 200 + 0행). 종료는 언제나 200
/// 경로에서 판정되고, 500 은 순수하게 재시도 문제로 남는다.
#[derive(Debug, Clone)]
pub struct OverseasThrottleExhausted {
    pub tr: String,
    /// `82AAPL/D` 처럼 어떤 종목·주기였나.
    pub target: String,
    /// 소진 시점까지 받은 데이터 페이지 수.
    pub pages: u32,
    pub retries: u32,
    /// 마지막 응답 본문 앞부분(진단용).
    pub last_body: String,
}

impl std::fmt::Display for OverseasThrottleExhausted {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(
            f,
            "ls {} throttled/errored persistently for {} (page {}, {}회 재시도): {}",
            self.tr, self.target, self.pages, self.retries, self.last_body
        )
    }
}

impl std::error::Error for OverseasThrottleExhausted {}

/// 해외 차트 봉 한 개. **국장 [`Candle`] 과 달리 현지 벽시계 원문을 함께 들고 간다.**
///
/// 프론트가 타임존을 다시 계산하지 않게 하려는 것이다 — 지금 미장 상세차트는
/// `overseas-market.ts:383-396 toKstTimestamp()` 가 KIS `xhms`(현지=ET)를 `+09:00`
/// 으로 붙여 13/14시간 어긋난 epoch 를 만든다. 서버가 `ts`(절대 시각)와
/// `local_date`/`local_time`(현지 원문)을 **둘 다** 주면 그 계산 자체가 사라진다.
pub type SourceSession = Option<&'static str>;

#[derive(Debug, Clone, serde::Serialize, serde::Deserialize)]
pub struct OverseasCandle {
    /// 절대 epoch(초). 분봉은 현지 벽시계를 `America/New_York` 로 환산한 값,
    /// 일봉 계열은 그 날짜의 UTC 자정(국장 일봉과 같은 규약).
    pub ts: i64,
    /// LS 가 준 `date` 원문(현지 일자 YYYYMMDD).
    pub local_date: String,
    /// LS 가 준 `loctime` 원문(현지 시각 HHMMSS). 일봉 계열은 빈 문자열.
    pub local_time: String,
    /// 거래일(YYYY-MM-DD). 야간 주간거래(ET 20:00~)는 **익일 거래일**에 속하므로
    /// `local_date` 와 다를 수 있다 — 그래야 오버나이트 시계열이 자정에서 두 조각
    /// 나지 않는다(계약본 `trading_date` 규약).
    pub trading_date: String,
    /// 현지 시각으로 판정한 세션 코드
    /// (`daytime`/`premarket`/`regular`/`after`/`closed`, 계약본 값).
    /// 일봉 계열이거나 시각이 깨졌으면 `None` — **추측해서 채우지 않는다.**
    #[serde(deserialize_with="deserialize_stored_session")]
    pub session: SourceSession,
    pub open: f64,
    pub high: f64,
    pub low: f64,
    pub close: f64,
    /// 분봉 `exevol`(체결량) / 일봉 `volume`(거래량).
    pub volume: f64,
    /// 거래대금(`amount`). g3203/g3204 모두 제공.
    pub amount: f64,
}

fn deserialize_stored_session<'de,D:serde::Deserializer<'de>>(d:D)->std::result::Result<Option<&'static str>,D::Error>{
    use serde::Deserialize;
    let value=Option::<String>::deserialize(d)?;
    match value.as_deref(){None=>Ok(None),Some("daytime")=>Ok(Some("daytime")),Some("premarket")=>Ok(Some("premarket")),Some("regular")=>Ok(Some("regular")),Some("after")=>Ok(Some("after")),Some("closed")=>Ok(Some("closed")),_=>Err(serde::de::Error::custom("invalid stored source session"))}
}

/// 해외 차트 조회 1회의 결과 — 봉 + **그 종목·그 날의 장 운영 구간 헤더**.
///
/// LS 에는 미장 세션 시간표 TR 이 없다(해외 섹션 TR 전수 확인). 대신
/// `g3202/g3203/g3204` OutBlock 의 `s_time`/`e_time`(현지 HHMMSS)과 `timediff`
/// (시차)가 그 종목의 장 운영 구간을 실려 준다 — 미장 캘린더의 부분 대체재라
/// 버리지 않고 그대로 위로 올린다(조기폐장 감지 등).
#[derive(Debug, Clone, Default, serde::Serialize, serde::Deserialize)]
pub struct OverseasChartFetch {
    pub request_generation: u64,
    pub first_page_requested_at: Option<i64>,
    pub completed_at: Option<i64>,
    pub requested_start_date: String,
    pub parse_errors: usize,
    /// 사용한 TR 코드(`g3203` / `g3204`).
    pub tr: String,
    /// g3204 에 보낸 주기구분. g3203 은 빈 문자열.
    pub gubun: String,
    pub candles: Vec<OverseasCandle>,
    /// OutBlock `s_time` — 장시작시간(현지 HHMMSS).
    pub market_open_local: String,
    /// OutBlock `e_time` — 장종료시간(현지 HHMMSS).
    pub market_close_local: String,
    /// OutBlock `timediff` — 시차. 원문 그대로 올린다(해석하지 않는다).
    pub timediff: String,
    /// 실제로 받은 페이지 수(호출 비용 가시화용 — 페이지 1개 = LS 예산 1.1초).
    pub pages: u32,
    /// 페이지 상한에 걸려 더 남았을 수 있다. 화면이 "전부"라고 말하지 않게 한다.
    ///
    /// **파생 필드다** — `end_signal.is_none() && !reached_floor`. 진실은
    /// [`Self::end_signal`] 하나이고 이 bool 은 읽기 경로 호환용으로 남긴다.
    pub truncated: bool,
    /// Internal diagnostic for an interrupted provider prefix; emitted only
    /// through the chart's existing truncated_reason field.
    #[serde(skip)]
    pub(crate) failure_reason: Option<String>,
    /// **LS 가 "더 없다"고 답한 근거.** `Some` 이면 페이지 상한과 무관하게 끝난
    /// 것이므로 그 walk 은 완료다. `None` 이면 상한/예산이 끊은 것이라 미완이다.
    ///
    /// 종전 `truncated: bool` 로는 "데이터는 다 받았는데 커서 리셋 때문에 상한을
    /// 태운" 상태와 "정말 더 남은" 상태를 구분할 수 없었다.
    pub end_signal: Option<EndSignal>,
    /// 요청 하한(`stop_before_local_date`)보다 이른 봉이 실제로 왔다 — 우리가 정한
    /// 바닥에 닿은 것이므로 이것도 정상 종료다. `end_signal` 과 독립이다
    /// (LS 가 더 줄 수 있어도 우리가 그만 받은 경우).
    pub reached_floor: bool,
    /// LS 가 `IGW40011` 또는 첫 페이지 0행으로 "자료 없음"을 답했다.
    /// **실패로 인한 공백과 구분하기 위한 필드다.**
    pub genuine_empty: bool,
}

impl OverseasChartFetch {
    fn new(tr: &str) -> Self {
        Self {
            tr: tr.to_string(),
            ..Default::default()
        }
    }

    /// OutBlock 헤더(장 운영 구간·시차)를 처음 본 값으로 채운다. 연속 페이지가
    /// 같은 값을 반복해도 덮어쓰지 않는다.
    pub(crate) fn absorb_header(&mut self, payload: &Value, block: &str) {
        let ob = payload.get(block);
        if self.market_open_local.is_empty() {
            self.market_open_local = block_text(ob, "s_time");
        }
        if self.market_close_local.is_empty() {
            self.market_close_local = block_text(ob, "e_time");
        }
        if self.timediff.is_empty() {
            self.timediff = block_text(ob, "timediff");
        }
    }

    /// 오름차순 정렬 + ts 중복 제거. 연속 페이지가 겹쳐도 같은 분이 두 번 실리지
    /// 않게 한다(국장 walk 의 `sort_by_key` + `dedup_by_key` 와 같은 규약).
    fn finish(&mut self) {
        self.candles.sort_by_key(|c| c.ts);
        self.candles.dedup_by_key(|c| c.ts);
    }

    /// 분봉 전용 마무리 — **라벨 규약을 여기(페치 경계)에서 되돌린 뒤** 정렬·중복
    /// 제거한다.
    ///
    /// # 왜 파서가 아니라 여기인가
    /// [`parse_g3203_candles`] 는 LS 원문(**구간 끝** 라벨)을 무보정으로 옮기는
    /// 계층이고, 그 계약은 `ls_overseas_chart::ls_raw_g3203_labels_are_interval_end`
    /// 가 지킨다. 보정을 파서에 넣으면 이중 보정(= `-2*ncnt분`)이 열린다.
    ///
    /// # 왜 라우트가 아니라 여기인가
    /// 종전에는 라우트 핸들러(`ls_overseas_chart::ls_overseas_candles`)가 보정했다.
    /// 그러면 **`fetch_overseas_minute_chart` 를 직접 부르는 다른 호출자**(미장 캔들
    /// 스토어 라이터 `us_candle_store`, 앞으로 생길 누구든)는 LS 원문 끝 라벨을
    /// 그대로 받는다. 그 값을 스토어에 쓰면 화면이 그리는 모든 것과 정확히 한 주기
    /// 어긋난 채 아무 경고 없이 쌓인다 — 봉 **개수**는 같아서(정규장 390봉) 카운트로
    /// 드러나지 않고, 개장 물량이 프리마켓 마지막 봉으로, 종가 크로스가 애프터 첫
    /// 봉으로 간다(실측 2026-08-07 AAPL). 그래서 보정 지점을 페치 경계로 올려
    /// **모든 호출자가 자동으로 시작 라벨을 받게** 한다.
    ///
    /// 정렬 전에 보정하는 이유: 보정은 전 봉을 같은 폭만큼 미는 단조 변환이라
    /// 순서가 바뀌지 않지만, "보정된 값으로 dedup 한다"는 순서를 명시해 둔다.
    pub(crate) fn finish_minute(&mut self, ncnt: u32) {
        relabel_minute_bars_to_interval_start(&mut self.candles, ncnt);
        self.finish();
    }
}

/// OutBlock(객체) 안의 문자열 필드. 블록이 없으면 빈 문자열.
fn block_text(block: Option<&Value>, key: &str) -> String {
    block.map(|b| text(b, key)).unwrap_or_default()
}

/// `g3203OutBlock1`(해외 N분) → 봉. `date` + `loctime`(현지) 을 그대로 보존하고
/// `ts` 만 `America/New_York` 로 환산한다. 거래량 필드는 `exevol` 이다 —
/// 국장 파서의 `jdiff_vol` 을 쓰면 전 행이 0 이 된다.
pub fn parse_g3203_candles(payload: &Value) -> Vec<OverseasCandle> {
    let Some(rows) = payload.get("g3203OutBlock1").and_then(|v| v.as_array()) else {
        return Vec::new();
    };
    let mut out = Vec::with_capacity(rows.len());
    for row in rows {
        let local_date = text(row, "date");
        let local_time = text(row, "loctime");
        let ts = crate::us_session::local_yyyymmdd_hhmmss_to_epoch(&local_date, &local_time);
        if ts <= 0 {
            continue;
        }
        // 세션·거래일은 계약본 판정기 하나로만 만든다(us_session). 여기서 시각을
        // 다시 비교하면 그게 곧 다섯 번째 시간표가 된다.
        let state = crate::us_session::from_local(&local_date, &local_time);
        out.push(OverseasCandle {
            ts,
            session: state.as_ref().map(|s| s.code),
            trading_date: state
                .map(|s| s.trading_date)
                .unwrap_or_else(|| local_date.clone()),
            local_date,
            local_time,
            open: num(row, "open"),
            high: num(row, "high"),
            low: num(row, "low"),
            close: num(row, "close"),
            volume: num(row, "exevol"),
            amount: num(row, "amount"),
        });
    }
    out
}

// Raw shape and numeric failures must survive the permissive legacy parser.
fn g3203_parse_errors(payload: &Value, rows: &[OverseasCandle]) -> usize {
    let Some(raw) = payload["g3203OutBlock1"].as_array() else {
        return 1;
    };
    let malformed = raw
        .iter()
        .filter(|r| {
            ["open", "high", "low", "close", "exevol"].iter().any(|k| {
                let v = &r[*k];
                v.as_f64()
                    .or_else(|| v.as_str().and_then(|s| s.trim().parse::<f64>().ok()))
                    .is_none_or(|v| !v.is_finite())
            })
        })
        .count();
    raw.len().saturating_sub(rows.len())
        + malformed
        + rows
            .iter()
            .filter(|r| {
                r.open <= 0.0
                    || r.low <= 0.0
                    || r.close <= 0.0
                    || r.high < r.low
                    || r.high < r.open.max(r.close)
                    || r.low > r.open.min(r.close)
                    || r.volume < 0.0
            })
            .count()
}

/// `g3204OutBlock1`(해외 일·주·월·년) → 봉. 시각이 없으므로 `local_time` 은 빈
/// 문자열이고 `session` 은 `None` 이다(일봉에 세션 라벨을 지어내지 않는다).
pub fn parse_g3204_candles(payload: &Value) -> Vec<OverseasCandle> {
    let Some(rows) = payload.get("g3204OutBlock1").and_then(|v| v.as_array()) else {
        return Vec::new();
    };
    let mut out = Vec::with_capacity(rows.len());
    for row in rows {
        let local_date = text(row, "date");
        let ts = crate::us_session::local_yyyymmdd_hhmmss_to_epoch(&local_date, "");
        if ts <= 0 {
            continue;
        }
        // 일봉 계열의 거래일은 그 날짜 자체다(야간 이월 개념이 없다).
        let trading_date = crate::us_session::hyphenate_yyyymmdd(&local_date);
        out.push(OverseasCandle {
            ts,
            local_date,
            local_time: String::new(),
            trading_date,
            session: None,
            open: num(row, "open"),
            high: num(row, "high"),
            low: num(row, "low"),
            close: num(row, "close"),
            volume: num(row, "volume"),
            amount: num(row, "amount"),
        });
    }
    out
}

/// LS 가 **끝 시각으로 라벨한** 분봉을 이 저장소 규약(구간 **시작** 라벨)으로 되돌린다.
///
/// # 왜 필요한가 (실측 2026-08-07 AAPL, exchcd=82)
/// LS `g3203` 은 봉을 그 구간의 끝 시각으로 라벨한다. 거래량이 증명한다 —
/// 정규장 개장 물량(1분봉 56,235주)이 `09:30` 이 아니라 `09:31` 봉에 있고, 종가
/// 크로스(74,588주)가 `16:00` 봉에 있다. 즉 `09:31` 봉 = `[09:30, 09:31)` 이다.
///
/// 세션 창은 반열림 `[start, end)` ([`crate::us_session`])이라 **시작 순간**을 넣어야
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
        let (local_date, local_time) = crate::us_session::local_yyyymmdd_hhmmss_from_epoch(start);
        // 세션·거래일은 **시작 순간**으로 다시 판정한다. `from_local(원문)` 을 쓰면
        // 시작이 전날로 넘어가는 봉(라벨 00:00 → 시작 23:59)을 표현할 수 없다.
        let state = crate::us_session::at(start);
        c.ts = start;
        c.local_date = local_date;
        c.local_time = local_time;
        c.trading_date = state.trading_date;
        c.session = Some(state.code);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// UC-4 모의 coordinator: 페이지 `i`(0부터)는 `pages[i]` 의 (ET 날짜, 끝 라벨 HHMMSS)
    /// 행을 싣고, 마지막 페이지만 `tr_cont=N`. 커서는 페이지 번호를 적는다.
    async fn uc4_paged_mock(
        pages: Vec<Vec<(&'static str, &'static str)>>,
    ) -> (
        String,
        std::sync::Arc<std::sync::Mutex<Vec<Value>>>,
        tokio::task::JoinHandle<()>,
    ) {
        let seen = std::sync::Arc::new(std::sync::Mutex::new(Vec::new()));
        let captured = seen.clone();
        let pages = std::sync::Arc::new(pages);
        let app = axum::Router::new().route(
            "/v2/execute",
            axum::routing::post(move |axum::Json(v): axum::Json<Value>| {
                let captured = captured.clone();
                let pages = pages.clone();
                async move {
                    captured.lock().unwrap().push(v.clone());
                    let cursor = v["body"]["g3203InBlock"]["cts_date"].as_str().unwrap_or("").to_string();
                    let index: usize = if cursor.is_empty() { 0 } else { cursor.trim_start_matches('P').parse().unwrap() };
                    let last = index + 1 >= pages.len();
                    let rows: Vec<Value> = pages[index].iter().map(|(date, time)| json!({
                        "date": date, "loctime": time, "open": "10", "high": "11", "low": "9",
                        "close": "10.5", "exevol": "3"
                    })).collect();
                    let next = if last { "99999999".to_string() } else { format!("P{}", index + 1) };
                    axum::Json(json!({
                        "status": 200, "headers": {"tr_cont": if last {"N"} else {"Y"}},
                        "payload": {"rsp_cd": "00000",
                            "g3203OutBlock": {"cts_date": next, "cts_time": if last {"999999"} else {"000000"}},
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
        (format!("http://{address}"), seen, server)
    }

    #[tokio::test]
    async fn chart_refresh_follows_six_pages_without_private_rate_bucket() {
        let pages = vec![
            vec![("20260909", "000300")], vec![("20260909", "000200")],
            vec![("20260908", "230100")], vec![("20260908", "220100")],
            vec![("20260908", "210100")], vec![("20260908", "200100")],
        ];
        let (base, seen, server) = uc4_paged_mock(pages).await;
        let client = LsAuth::test_fixture_at(&base);
        let fetch = crate::us_chart_lane::VALIDATION.scope(true,
            client.fetch_overseas_minute_chart("82", "UC4", 1, "20260908", "20260909", 6, None, None)
        ).await.unwrap();
        assert_eq!(fetch.end_signal, Some(EndSignal::TrContN));
        assert!(!fetch.truncated);
        assert_eq!(fetch.candles.iter().map(|r| r.close).collect::<Vec<_>>(), vec![10.5; 6]);
        let calls = seen.lock().unwrap();
        assert_eq!(calls.len(), 6);
        assert!(calls.iter().all(|v| v["max_physical_attempts"] == 1));
        server.abort();
    }

    /// UC-4 tail: pages are newest-first; 500 rows are not 500 minutes, so the
    /// walk continues while the provider says more remain and stops only when a
    /// row whose INTERVAL START is before the prior boundary appears.
    #[tokio::test]
    async fn uc4_tail_follows_continuation_until_prior_boundary() {
        // Prior boundary 09:31:00 ET (start label). Page 1 ends at start 09:40;
        // page 2 carries start 09:30 (< boundary) -> connected; page 3 unused.
        let since = crate::us_session::local_yyyymmdd_hhmmss_to_epoch("20260909", "093100");
        let pages = vec![
            vec![("20260909", "094100"), ("20260909", "094200")],
            vec![("20260909", "093100"), ("20260909", "093200")],
            vec![("20260909", "092100")],
        ];
        let (base, seen, server) = uc4_paged_mock(pages.clone()).await;
        let client = LsAuth::test_fixture_at(&base);
        let tail = client
            .fetch_overseas_minute_tail("82", "UC4", "20260902", "20260909", since, 4)
            .await
            .unwrap();
        assert_eq!(
            seen.lock().unwrap().len(),
            2,
            "continued once, stopped at boundary"
        );
        assert!(tail.reached_floor && !tail.truncated && tail.end_signal.is_none());
        assert_eq!(tail.candles.iter().map(|c| c.ts).min(), Some(since - 60));
        server.abort();

        // Same listing with a one-page cap: continuation remains but the cap
        // ends the walk before the boundary -> not connected (truncated).
        let (base, seen, server) = uc4_paged_mock(pages).await;
        let client = LsAuth::test_fixture_at(&base);
        let short = client
            .fetch_overseas_minute_tail("82", "UC4", "20260902", "20260909", since, 1)
            .await
            .unwrap();
        assert_eq!(seen.lock().unwrap().len(), 1);
        assert!(!short.reached_floor && short.truncated);
        server.abort();

        // A row ending exactly at the boundary starts one minute before it.
        let edge = vec![vec![("20260909", "093100")]];
        let (base, _seen, server) = uc4_paged_mock(edge).await;
        let client = LsAuth::test_fixture_at(&base);
        let edge = client
            .fetch_overseas_minute_tail("82", "UC4", "20260902", "20260909", since, 4)
            .await
            .unwrap();
        assert!(edge.reached_floor);
        server.abort();
    }

    #[test]
    fn uc2_parser_records_bad_schema_timestamp_and_numeric_rows() {
        for payload in [
            json!({}),
            json!({"g3203OutBlock1":{}}),
            json!({"g3203OutBlock1":[{"date":"bad","loctime":"040100"}]}),
            json!({"g3203OutBlock1":[{"date":"20260909","loctime":"040100","open":"x","high":"1","low":"1","close":"1","exevol":"2"}]}),
        ] {
            assert!(g3203_parse_errors(&payload, &parse_g3203_candles(&payload)) > 0);
        }
        let good = json!({"g3203OutBlock1":[{"date":"20260909","loctime":"040100","open":"1","high":"1","low":"1","close":"1","exevol":"0"}]});
        assert_eq!(g3203_parse_errors(&good, &parse_g3203_candles(&good)), 0);
    }


    #[test]
    fn retry_delay_is_exponential_jittered_and_bounded() {
        let delays: Vec<u128> = (1..=8)
            .map(|attempt| ls_retry_delay(attempt).as_millis())
            .collect();
        assert!(delays[1] > delays[0]);
        assert!(delays[2] > delays[1]);
        assert!(delays.iter().all(|delay| *delay <= 5_500));
        assert_ne!(delays[0] * 2, delays[1]);
    }

    use serde_json::json;

    #[test]
    fn o3101_paged_fixture_merges_cme_products_after_hkex_first_page() {
        let fixture: Value =
            serde_json::from_str(include_str!("../tests/fixtures/o3101-paged-master.json"))
                .expect("valid o3101 fixture");
        let fixture_pages = fixture.as_array().expect("fixture page array");
        let first_rows = fixture_pages[0]["payload"]["o3101OutBlock"]
            .as_array()
            .expect("first-page rows");
        assert!(
            first_rows.iter().all(|row| text(row, "ExchCd") != "CME"),
            "the regression fixture must prove that a single HKEX page misses CME"
        );

        let mut acc = OverseasFutureMasterAccumulator::default();
        for (page_index, fixture_page) in fixture_pages.iter().enumerate() {
            let expected_request_key = match page_index {
                0 => "",
                1 => "o3101-page-2",
                2 => "o3101-page-3",
                _ => unreachable!("bounded fixture"),
            };
            assert_eq!(acc.continuation_key, expected_request_key);
            let page = OverseasPage {
                payload: fixture_page["payload"].clone(),
                tr_cont: fixture_page["tr_cont"]
                    .as_str()
                    .expect("tr_cont string")
                    .to_string(),
                tr_cont_key: fixture_page["tr_cont_key"]
                    .as_str()
                    .unwrap_or_default()
                    .to_string(),
                attempts: 1,
            };
            if !acc.absorb(page).expect("merge o3101 page") {
                break;
            }
        }
        let master = acc.finish();
        let rows = master.payload["o3101OutBlock"]
            .as_array()
            .expect("merged master rows");

        assert_eq!(master.pages, 3);
        assert_eq!(rows.len(), 5);
        for product in ["NQ", "ES"] {
            assert!(rows
                .iter()
                .any(|row| { text(row, "ExchCd") == "CME" && text(row, "BscGdsCd") == product }));
        }
    }

    #[test]
    fn o3101_continuation_requires_the_broker_response_key() {
        let mut acc = OverseasFutureMasterAccumulator::default();
        let error = acc
            .absorb(OverseasPage {
                payload: json!({"rsp_cd": "00000", "o3101OutBlock": []}),
                tr_cont: "Y".to_string(),
                tr_cont_key: String::new(),
                attempts: 1,
            })
            .expect_err("tr_cont=Y without a response key must fail");

        assert!(error.to_string().contains("required tr_cont_key"));
    }

    #[test]
    fn o3101_page_cap_rejects_a_continued_partial_master() {
        let mut acc = OverseasFutureMasterAccumulator::default();
        for page_index in 0..OVERSEAS_FUTURE_MASTER_MAX_PAGES {
            let result = acc.absorb(OverseasPage {
                payload: json!({
                    "rsp_cd": "00000",
                    "o3101OutBlock": [{
                        "Symbol": format!("TEST{page_index}"),
                        "BscGdsCd": "TEST",
                        "ExchCd": "TEST",
                    }],
                }),
                tr_cont: "Y".to_string(),
                tr_cont_key: format!("next-{page_index}"),
                attempts: 1,
            });
            if page_index + 1 == OVERSEAS_FUTURE_MASTER_MAX_PAGES {
                assert!(result
                    .expect_err("continued page at cap must fail")
                    .to_string()
                    .contains("refusing partial master"));
            } else {
                assert!(result.expect("page below cap"));
            }
        }
    }

    /// 레그 계량기는 **future 가 죽어도 남는 외부 카운터**여야 한다 — 그래야
    /// 호출부가 Err/취소 경로에서도 예산을 차감할 수 있다(그 차감이 빠져 있어서
    /// `max_calls` 가 런 상한 노릇을 못 했다).
    ///
    /// 되돌리기 검증: `guard_reserve_call` 의 계량/상한 중 하나를 지우면 실패한다.
    #[test]
    fn walk_guard_counts_and_hard_caps_gate_calls_outside_the_future() {
        let meter = std::sync::Arc::new(std::sync::atomic::AtomicU32::new(0));
        let g = OverseasWalkGuard {
            deadline: None,
            calls: Some(meter.clone()),
            max_calls: Some(4),
        };
        // walk 이 페이지마다 부르는 그 지점. throttle 재시도도 같은 슬롯을 쓴다.
        for _ in 0..3 {
            assert!(guard_reserve_call(Some(&g)));
        }
        assert!(guard_reserve_call(Some(&g)));
        assert_eq!(meter.load(std::sync::atomic::Ordering::Relaxed), 4);
        assert!(
            !guard_reserve_call(Some(&g)),
            "성공 페이지가 아니라 실제 요청 수 4에서 hard cap이어야 한다"
        );
        assert_eq!(meter.load(std::sync::atomic::Ordering::Relaxed), 4);
        // guard 없는 호출자(읽기 경로)는 아무 일도 하지 않는다.
        assert!(guard_reserve_call(None));
        assert!(!guard_expired(None), "상한 없는 호출자는 만료되지 않는다");
        // 이미 지난 상한은 즉시 만료 — walk 이 첫 페이지도 시작하지 않는다.
        let past = OverseasWalkGuard {
            deadline: Some(std::time::Instant::now() - std::time::Duration::from_secs(1)),
            calls: None,
            max_calls: None,
        };
        assert!(guard_expired(Some(&past)));
        assert!(!guard_reserve_call(Some(&past)));
        // 상한만 있고 계량기가 없으면 검증 불가능하므로 fail-closed한다.
        let unmetered_cap = OverseasWalkGuard {
            deadline: None,
            calls: None,
            max_calls: Some(1),
        };
        assert!(!guard_reserve_call(Some(&unmetered_cap)));
    }

    #[test]
    fn period_gubun_maps_dwmy() {
        assert_eq!(ls_period_gubun("D"), "2");
        assert_eq!(ls_period_gubun("W"), "3");
        assert_eq!(ls_period_gubun("M"), "4");
        assert_eq!(ls_period_gubun("Y"), "5");
        assert_eq!(ls_period_gubun("x"), "2");
    }


    #[test]
    fn parses_t8451_n18_a1f_session_metadata_without_changing_candles() {
        let payload = json!({
            "t8451OutBlock": {
                "krx_fm_s_time": "000000",
                "krx_fm_e_time": "  ",
                "krx_fm_dshmin": "07",
                "krx_am_s_time": "160000",
                "krx_am_e_time": "246000",
                "krx_am_dshmin": 3
            },
            "t8451OutBlock1": [{
                "date": "20260919", "open": 10, "high": 12, "low": 9,
                "close": 11, "jdiff_vol": 7
            }]
        });
        let metadata = parse_t8451_session_metadata(&payload);
        assert!(metadata.header_present);
        assert_eq!(metadata.krx_fm_s_time.state, T8451MetadataState::Zero);
        assert_eq!(metadata.krx_fm_e_time.state, T8451MetadataState::Blank);
        assert_eq!(metadata.krx_fm_dshmin.state, T8451MetadataState::Valid);
        assert_eq!(metadata.krx_am_s_time.state, T8451MetadataState::Valid);
        assert_eq!(metadata.krx_am_e_time.state, T8451MetadataState::Invalid);
        assert_eq!(metadata.krx_am_dshmin.state, T8451MetadataState::Invalid);
        assert_eq!(metadata.krx_am_dshmin.raw.as_deref(), Some("3"));
    }

    #[test]
    fn parses_t8451_n18_a1f_missing_fields_and_rejects_other_tr_headers() {
        let partial = parse_t8451_session_metadata(&json!({
            "t8451OutBlock": {"krx_am_dshmin": "00"}
        }));
        assert!(partial.header_present);
        assert_eq!(partial.krx_am_dshmin.state, T8451MetadataState::Zero);
        assert_eq!(partial.krx_am_s_time.state, T8451MetadataState::Missing);

        let other = parse_t8451_session_metadata(&json!({
            "t8452OutBlock": {"krx_am_s_time": "160000"}
        }));
        assert!(!other.header_present);
        assert_eq!(other.krx_am_s_time.state, T8451MetadataState::Missing);
    }


    #[tokio::test]
    async fn sw_p14_t3518_no_data_is_not_schema_success_or_business_error_masking() {
        // Exact no-data envelope observed for SPI@SPX / DJI@DJI via coordinator.
        let app = axum::Router::new().route("/v2/execute", axum::routing::post(
            |axum::Json(request): axum::Json<Value>| async move {
                let symbol = request["body"]["t3518InBlock"]["symbol"].as_str().unwrap();
                let payload = match symbol {
                    "SPI@SPX" => json!({"rsp_cd":"00000","rsp_msg":"자료가 존재하지 않습니다."}),
                    "DJI@DJI" => json!({"rsp_cd":"09999","rsp_msg":"자료가 존재하지 않습니다.","t3518OutBlock":{}}),
                    _ => json!({"rsp_cd":"00000","rsp_msg":"조회완료"}),
                };
                axum::Json(json!({"status":200, "headers":{"tr_cont":"N","tr_cont_key":"0"},
                    "payload":payload, "attempts":1, "result":"success", "outcome_unknown":false}))
            }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let ls = LsAuth::test_fixture_at(&format!("http://{addr}"));
        for (symbol, expected) in [
            ("SPI@SPX", "no_data: rsp_cd=00000, rsp_msg=자료가 존재하지 않습니다."),
            ("DJI@DJI", "rsp_cd=09999"),
            ("NAS@IXIC", "response missing expected t3518OutBlock"),
        ] {
            let error = ls.fetch_overseas_index_series(symbol, "15m", 2).await.unwrap_err();
            assert!(error.to_string().contains(expected), "{symbol}: {error}");
        }
        server.abort();
    }

    #[tokio::test]
    async fn split_p3d_index_walk_preserves_continuation_and_quote() {
        let calls = std::sync::Arc::new(std::sync::Mutex::new(Vec::<Value>::new()));
        let seen = calls.clone();
        let app = axum::Router::new().route("/v2/execute", axum::routing::post(
            move |axum::Json(request): axum::Json<Value>| {
                let seen = seen.clone();
                async move {
                    seen.lock().unwrap().push(request.clone());
                    let quote = request["tr"] == "t3521";
                    let second = request["body"]["t3518InBlock"]["cts_date"] == "20260601";
                    let payload = if quote {
                        json!({"rsp_cd":"00000", "t3521OutBlock":{"price":"13240.77"}})
                    } else {
                        json!({"rsp_cd":"00000",
                            "t3518OutBlock":{"cts_date":if second { "" } else { "20260601" },"cts_time":"093000"},
                            "t3518OutBlock1":[{"date":if second { "20260601" } else { "20260602" },
                                "time":"093000", "open":"132.00", "high":"133.00", "low":"131.00",
                                "price":"132.4077", "volume":"42"}]})
                    };
                    axum::Json(json!({"status":200,
                        "headers":{"tr_cont":if second || quote { "N" } else { "Y" },"tr_cont_key":"index-next"},
                        "payload":payload, "sent_at":"2026-06-02T14:00:00Z",
                        "attempts":1, "result":"success", "outcome_unknown":false, "error":null}))
                }
            }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let ls = LsAuth::test_fixture_at(&format!("http://{addr}"));
        let series = ls
            .fetch_overseas_index_series("NAS@IXIC", "1d", 2)
            .await
            .unwrap();
        assert_eq!(series["count"], 2);
        assert_eq!(series["pages"], 2);
        assert_eq!(series["truncated"], false);
        assert_eq!(series["forming_bars"], json!([]));
        let candles = series["candles"].as_array().unwrap();
        assert_eq!(candles.len(), 2);
        for (row, date) in candles.iter().zip(["20260601", "20260602"]) {
            assert_eq!(row["ts"], parse_yyyymmdd(date));
            assert_eq!(row["open"], 13200.0);
            assert_eq!(row["high"], 13300.0);
            assert_eq!(row["low"], 13100.0);
            assert!((row["close"].as_f64().unwrap() - 13240.77).abs() < 1e-8);
            assert_eq!(row["volume"], 42.0);
        }
        // The newest bar came on the first page: its receipt time is stated once with subsecond precision.
        assert_eq!(series["latest_received"]["ts"], series["candles"][1]["ts"]);
        assert!(series["latest_received"]["at"].as_str().is_some_and(|at| {
            at.ends_with('Z')
                && at.contains('.')
                && chrono::DateTime::parse_from_rfc3339(at).is_ok()
        }));
        assert_eq!(calls.lock().unwrap().len(), 2);
        let quote = ls.fetch_overseas_index_quote("USI@SOXX").await.unwrap();
        assert_eq!(quote["t3521OutBlock"]["price"], "13240.77");
        let seen = calls.lock().unwrap();
        assert_eq!(seen.len(), 3);
        assert_eq!(seen[0]["lane"], "interactive-market-data");
        assert_eq!(seen[0]["body"]["t3518InBlock"]["kind"], "S");
        assert_eq!(seen[0]["body"]["t3518InBlock"]["cts_date"], " ");
        assert_eq!(seen[0]["body"]["t3518InBlock"]["cts_time"], " ");
        assert_eq!(seen[1]["body"]["t3518InBlock"]["cts_date"], "20260601");
        assert_eq!(seen[1]["body"]["t3518InBlock"]["cts_time"], "093000");
        assert_eq!(seen[1]["continuation"], true);
        assert_eq!(seen[1]["continuation_key"], "index-next");
        assert_eq!(seen[2]["body"]["t3521InBlock"]["symbol"], "USI@SOXX");
        server.abort();
    }

    #[test]
    fn overseas_index_forming_bars_use_et_period_close() {
        for (period, date, as_of, is_forming) in [
            ("D", "20261125", "2026-11-25T15:59:00-05:00", true),
            ("D", "20261125", "2026-11-25T16:00:00-05:00", false),
            ("D", "20261127", "2026-11-27T13:30:00-05:00", true),
            ("D", "20261127", "2026-11-27T16:00:00-05:00", false),
            ("W", "20260605", "2026-06-05T17:00:00-04:00", true),
            ("W", "20260605", "2026-06-07T15:59:00-04:00", true),
            ("W", "20260605", "2026-06-07T16:00:00-04:00", false),
            ("M", "20260601", "2026-06-30T15:59:00-04:00", true),
            ("M", "20260601", "2026-06-30T16:00:00-04:00", false),
        ] {
            let previous = Candle::new(
                parse_yyyymmdd("20260501"), 13100.0, 13150.0, 13000.0, 13125.0, 20.0,
            );
            let current = Candle::new(
                parse_yyyymmdd(date), 13200.0, 13300.0, 13100.0, 13240.77, 42.0,
            );
            let as_of_ts = chrono::DateTime::parse_from_rfc3339(as_of).unwrap().timestamp();
            let expected = if is_forming { vec![current] } else { vec![] };
            assert_eq!(
                overseas_index_forming_bars("NAS@IXIC", period, &[previous, current], as_of_ts)
                    .unwrap(),
                expected,
                "{period} candle {date} at {as_of}",
            );
        }
    }

    #[test]
    fn parses_t3518_daily_and_intraday_with_explicit_et_conversion() {
        let payload = json!({
            "t3518OutBlock": { "cts_date": "20260306", "cts_time": "093100" },
            "t3518OutBlock1": [
                { "date": "20260309", "time": "09300000", "open": "99.0000",
                  "high": "99.5000", "low": "98.5000", "price": "99.2000", "volume": "0" },
                { "date": "20260309", "time": "09310000", "open": "100.0000",
                  "high": "102.0000", "low": "99.0000", "price": "101.5000", "volume": "7" },
                { "date": "20260309", "time": "16000000", "open": "101.5000",
                  "high": "103.0000", "low": "101.0000", "price": "102.2500", "volume": "0" },
                { "date": "20260309", "time": "16010000", "open": "102.2500",
                  "high": "102.3000", "low": "102.2000", "price": "102.3000", "volume": "0" },
                { "date": "20260309", "time": "16020000", "open": "102.3000",
                  "high": "102.3000", "low": "102.3000", "price": "102.3000", "volume": "0" },
                { "date": "20260309", "time": "16160000", "open": "102.3000",
                  "high": "102.3000", "low": "102.3000", "price": "102.3000", "volume": "0" }
            ]
        });
        let daily = parse_t3518_candles(&payload, "1d");
        assert_eq!(daily[0].ts, parse_yyyymmdd("20260309"));
        let minute = parse_t3518_candles(&payload, "1m");
        assert_eq!(minute.len(), 2, "premarket 09:30 and post-close 16:01~16:16 must be excluded");
        assert_eq!(
            minute[0].ts,
            crate::us_session::local_yyyymmdd_hhmmss_to_epoch("20260309", "093000")
        );
        assert_eq!(minute[0].close, 10_150.0);
        assert_eq!(minute[0].open, 10_000.0);
        assert_eq!(minute[0].volume, 7.0);
        assert_eq!(
            minute[1].ts,
            crate::us_session::local_yyyymmdd_hhmmss_to_epoch("20260309", "155900"),
            "16:00 closing bar maps to interval_start 15:59 ET"
        );
        assert_eq!(minute[1].close, 10_225.0);
    }

    #[tokio::test]
    async fn fetch_overseas_index_series_drops_post_close_flat_rows_and_continues_walk() {
        let calls = std::sync::Arc::new(std::sync::Mutex::new(Vec::<Value>::new()));
        let seen = calls.clone();
        let app = axum::Router::new().route("/v2/execute", axum::routing::post(
            move |axum::Json(request): axum::Json<Value>| {
                let seen = seen.clone();
                async move {
                    let page_idx = {
                        let mut guard = seen.lock().unwrap();
                        guard.push(request);
                        guard.len() - 1
                    };
                    let payload = if page_idx == 0 {
                        // Page 1 carries only post-close 16:01~16:16 flat carry-forward rows.
                        json!({
                            "rsp_cd": "00000",
                            "t3518OutBlock": { "cts_date": "20261214", "cts_time": "160000" },
                            "t3518OutBlock1": [
                                {"date":"20261214","time":"16160000","open":"233.0875","high":"233.0875","low":"233.0875","price":"233.0875","volume":"0"},
                                {"date":"20261214","time":"16020000","open":"233.0875","high":"233.0875","low":"233.0875","price":"233.0875","volume":"0"},
                                {"date":"20261214","time":"16010000","open":"233.0550","high":"233.0875","low":"233.0550","price":"233.0875","volume":"0"}
                            ]
                        })
                    } else {
                        json!({
                            "rsp_cd": "00000",
                            "t3518OutBlock": { "cts_date": "", "cts_time": "" },
                            "t3518OutBlock1": [
                                {"date":"20261214","time":"16000000","open":"233.3751","high":"233.5058","low":"233.0748","price":"233.0748","volume":"0"},
                                {"date":"20261214","time":"15590000","open":"233.4210","high":"233.4396","low":"233.3240","price":"233.3905","volume":"0"}
                            ]
                        })
                    };
                    axum::Json(json!({
                        "status": 200,
                        "headers": {
                            "tr_cont": if page_idx == 0 { "Y" } else { "N" },
                            "tr_cont_key": "ixic-p2"
                        },
                        "payload": payload,
                        "sent_at": "2026-12-14T21:31:00Z",
                        "attempts": 1, "result": "success", "outcome_unknown": false, "error": null
                    }))
                }
            }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let ls = LsAuth::test_fixture_at(&format!("http://{addr}"));
        let series = ls
            .fetch_overseas_index_series("NAS@IXIC", "1m", 2)
            .await
            .unwrap();
        assert_eq!(series["pages"], 2);
        assert_eq!(series["count"], 2);
        let candles = series["candles"].as_array().unwrap();
        assert_eq!(
            candles.iter().map(|c| c["ts"].as_i64().unwrap()).collect::<Vec<_>>(),
            vec![
                crate::us_session::local_yyyymmdd_hhmmss_to_epoch("20261214", "155800"),
                crate::us_session::local_yyyymmdd_hhmmss_to_epoch("20261214", "155900"),
            ]
        );
        assert_eq!(series["latest_received"]["ts"], candles[1]["ts"]);
        assert_eq!(calls.lock().unwrap()[0]["body"]["t3518InBlock"]["cnt"], 22);
        server.abort();
    }

    #[test]
    fn t3518_kind_s_official_example_restores_two_decimal_index_units() {
        // docs/broker-apis/ls-sec-openapi-tr-field-spec.json t3518 official
        // example: NASDAQ 13,240.77 is encoded on the wire as 132.4077.
        let payload = json!({
            "t3518OutBlock1": [{
                "date": "20230602", "time": "16155900",
                "open": "131.9048", "high": "132.5621",
                "low": "131.2586", "price": "132.4077",
                "volume": "000000000000"
            }]
        });
        let candle = parse_t3518_candles(&payload, "D")[0];
        assert_eq!(candle.open, 13_190.48);
        assert_eq!(candle.high, 13_256.21);
        assert_eq!(candle.low, 13_125.86);
        assert_eq!(candle.close, 13_240.77);
        assert_eq!(candle.volume, 0.0);
    }








    #[test]
    fn token_invalid_is_classified_apart_from_throttle() {
        // 2026-08-03 09:02~09:15 KST 정규장 실측 본문 — 코어엔진이 08-02 저녁에
        // 받은 토큰을 계속 쓰다가 LS가 거부했고, 이게 throttle 로 분류되는 바람에
        // t1602 폴백이 장중 내내 502(요청당 6회 재시도, 10~14초)로 죽었다.
        let rejected = r#"{"rsp_cd":"IGW00121","rsp_msg":"유효하지 않은 token 입니다."}"#;
        assert!(ls_token_invalid(rejected));

        // throttle(IGW00201)/자료없음(IGW40011)/정상은 인증 실패가 아니다 —
        // 여기서 true 가 되면 멀쩡한 토큰을 버리고 재발급을 때린다(초당1 예산 낭비).
        assert!(!ls_token_invalid(
            r#"{"rsp_cd":"IGW00201","rsp_msg":"거래건수를 초과하였습니다."}"#
        ));
        assert!(!ls_token_invalid(
            r#"{"rsp_cd":"IGW40011","rsp_msg":"조회할 자료가 없습니다."}"#
        ));
        assert!(!ls_token_invalid(
            r#"{"t1602OutBlock":{},"rsp_cd":"00000"}"#
        ));
        // 네트워크 오류로 본문이 비면 인증 실패로 오인하지 않는다(throttle 경로 유지).
        assert!(!ls_token_invalid(""));
        // message-only(rsp_cd 없음/다름)는 오분류하지 않는다.
        assert!(!ls_token_invalid(r#"{"rsp_msg":"유효하지 않은 token (IGW00121)"}"#));
        assert!(!ls_token_invalid(r#"{"rsp_cd":"X","rsp_msg":"유효하지 않은 token"}"#));
        assert!(ls_rsp_cd_is(r#"{"rsp_cd":"IGW00201"}"#, "IGW00201"));
        assert!(ls_rsp_cd_is(r#"{"rsp_cd":"IGW40011"}"#, "IGW40011"));
        assert!(!ls_rsp_cd_is(r#"{"rsp_cd":"00000","rsp_msg":"거래건수를 초과 (IGW00201)"}"#, "IGW00201"));
        assert!(!ls_rsp_cd_is(r#"{"rsp_msg":"거래건수를 초과 (IGW00201)"}"#, "IGW00201"));
        assert!(!ls_rsp_cd_is("IGW00201 plain text", "IGW00201"));
        assert_eq!(ls_safe_error_summary(r#"{"rsp_cd":"X1","a":"secret"}"#), "rsp_cd=X1");
        assert_eq!(ls_safe_error_summary("secret html"), "non-success response");
    }



    // ----- 해외(미장) 차트 g3203 / g3204 -----------------------------------

    /// g3203 분봉: 현지 `date`+`loctime` 원문이 보존되고, `ts` 는 ET → 절대 epoch
    /// 로 환산되며, 세션 라벨이 현지 시각으로 붙는다.
    #[test]
    fn parses_g3203_rows_preserving_local_wall_clock() {
        let payload = json!({
            "g3203OutBlock": { "s_time": "093000", "e_time": "160000", "timediff": "-13" },
            "g3203OutBlock1": [
                { "date": "20260807", "loctime": "061500", "open": "100.5", "high": "101",
                  "low": "100", "close": "100.8", "exevol": "1200", "amount": "120960" },
                { "date": "20260807", "loctime": "093000", "open": "101", "high": "102",
                  "low": "100.9", "close": "101.7", "exevol": "50000", "amount": "5085000" },
                { "date": "20260807", "loctime": "171500", "open": "101.7", "high": "101.9",
                  "low": "101.5", "close": "101.6", "exevol": "800", "amount": "81280" }
            ]
        });
        let rows = parse_g3203_candles(&payload);
        assert_eq!(rows.len(), 3);
        assert_eq!(rows[0].local_date, "20260807");
        assert_eq!(rows[0].local_time, "061500");
        // 세션 코드는 계약본 값이다(`pre` 가 아니라 `premarket`).
        assert_eq!(rows[0].session, Some("premarket"));
        assert_eq!(rows[1].session, Some("regular"));
        assert_eq!(rows[2].session, Some("after"));
        // 2026-08-07(금) 장중 봉이므로 거래일은 그 날 그대로다.
        assert!(rows.iter().all(|r| r.trading_date == "2026-08-07"));
        // 09:30 EDT = 13:30 UTC.
        assert_eq!(
            rows[1].ts,
            chrono::NaiveDate::from_ymd_opt(2026, 8, 7)
                .unwrap()
                .and_hms_opt(13, 30, 0)
                .unwrap()
                .and_utc()
                .timestamp()
        );
        // 거래량은 `exevol` 이다 — 국장 파서의 `jdiff_vol` 을 쓰면 전 행이 0 이 된다.
        assert_eq!(rows[1].volume, 50000.0);
        assert_eq!(rows[1].amount, 5085000.0);
        assert_eq!(rows[1].close, 101.7);
    }


    /// g3204 일봉: 시각이 없으므로 세션 라벨을 붙이지 않고, ts 는 그 날짜의 UTC
    /// 자정(국장 일봉과 같은 규약)이다.
    #[test]
    fn parses_g3204_daily_rows_without_inventing_sessions() {
        let payload = json!({
            "g3204OutBlock": { "s_time": "093000", "e_time": "160000" },
            "g3204OutBlock1": [
                { "date": "20260806", "open": "99", "high": "101", "low": "98",
                  "close": "100", "volume": "1000000", "amount": "99500000" },
                { "date": "20260807", "open": "100", "high": "103", "low": "99.5",
                  "close": "102", "volume": "1200000", "amount": "122400000" }
            ]
        });
        let rows = parse_g3204_candles(&payload);
        assert_eq!(rows.len(), 2);
        assert!(rows.iter().all(|r| r.session.is_none()));
        assert!(rows.iter().all(|r| r.local_time.is_empty()));
        assert_eq!(
            rows[1].ts,
            chrono::NaiveDate::from_ymd_opt(2026, 8, 7)
                .unwrap()
                .and_hms_opt(0, 0, 0)
                .unwrap()
                .and_utc()
                .timestamp()
        );
        assert_eq!(rows[1].volume, 1200000.0);
        assert_eq!(rows[1].local_date, "20260807");
    }

    /// 블록이 없거나 날짜가 깨진 행은 조용히 0-ts 봉으로 새어 나가지 않는다.
    #[test]
    fn overseas_parsers_drop_unusable_rows_instead_of_zero_stamping() {
        assert!(parse_g3203_candles(&json!({ "rsp_cd": "00000" })).is_empty());
        assert!(parse_g3204_candles(&Value::Null).is_empty());
        let broken = json!({
            "g3203OutBlock1": [
                { "date": "", "loctime": "093000", "close": 1 },
                { "date": "2026080", "loctime": "093000", "close": 1 },
                { "date": "20260807", "loctime": "093000", "close": 1 }
            ]
        });
        let rows = parse_g3203_candles(&broken);
        assert_eq!(rows.len(), 1);
        assert!(rows[0].ts > 0);
    }

    /// **페치 경계의 라벨 규약 계약** — 파서는 끝, `fetch_*` 출력은 시작이다.
    ///
    /// 이 두 문장을 한 테스트에 함께 못 박는 이유: 둘 중 하나만 지키면 조용한 사고가
    /// 난다. 파서까지 보정하면 이중 보정(-2주기), 페치가 보정을 안 하면
    /// `fetch_overseas_minute_chart` 를 직접 부르는 캔들 스토어 라이터가 LS 원문 끝
    /// 라벨을 저장해 화면과 한 주기 어긋난 시계열이 쌓인다. 실측 근거는
    /// 2026-08-07 AAPL — 정규장 개장 물량 56,235주가 원문에서는 `093100` 봉이고
    /// 실제로는 `[09:30, 09:31)` 이다.
    #[test]
    fn fetch_boundary_emits_interval_start_while_the_parser_stays_interval_end() {
        let payload = json!({
            "g3203OutBlock1": [
                { "date": "20260807", "loctime": "093000", "open": 311.65, "high": 311.72,
                  "low": 311.49, "close": 311.55, "exevol": 944, "amount": 0 },
                { "date": "20260807", "loctime": "093100", "open": 311.37, "high": 313.42,
                  "low": 311.135, "close": 312.7, "exevol": 56235, "amount": 0 },
                { "date": "20260807", "loctime": "160000", "open": 313.67, "high": 313.76,
                  "low": 313.33, "close": 313.37, "exevol": 74588, "amount": 0 }
            ]
        });
        // 1) 파서는 원문 그대로 — 개장 물량이 09:31, 종가 크로스가 16:00 이다.
        let raw = parse_g3203_candles(&payload);
        let raw_open = raw.iter().find(|c| c.volume == 56235.0).expect("개장 물량");
        assert_eq!(
            raw_open.local_time, "093100",
            "파서는 구간 끝 라벨을 유지한다"
        );
        let raw_close = raw
            .iter()
            .find(|c| c.volume == 74588.0)
            .expect("종가 크로스");
        assert_eq!(raw_close.local_time, "160000");
        assert_eq!(
            raw_close.session,
            Some("after"),
            "끝 라벨로는 애프터로 밀린다"
        );

        // 2) 페치 경계(`finish_minute`)를 지나면 구간 시작 라벨이다.
        let mut acc = OverseasChartFetch::new("g3203");
        acc.candles = parse_g3203_candles(&payload);
        acc.finish_minute(1);
        let open = acc.candles.iter().find(|c| c.volume == 56235.0).unwrap();
        assert_eq!(open.local_time, "093000", "개장 물량은 정규장 첫 봉이다");
        assert_eq!(open.session, Some("regular"));
        let close = acc.candles.iter().find(|c| c.volume == 74588.0).unwrap();
        assert_eq!(
            close.local_time, "155900",
            "종가 크로스는 정규장 마지막 봉이다"
        );
        assert_eq!(close.session, Some("regular"));
        // 봉 수는 그대로다 — 그래서 카운트만 보면 이 사고가 드러나지 않는다.
        assert_eq!(acc.candles.len(), raw.len());
        // ts_end 관계: 시작 라벨 + 주기 = 원문 끝 라벨.
        assert_eq!(close.ts + 60, raw_close.ts);
    }

    /// OutBlock 헤더(장 운영 구간·시차)는 첫 페이지 값으로 고정되고 이후 페이지가
    /// 덮어쓰지 않는다 — LS 에 미장 캘린더 TR 이 없어 이 값이 부분 대체재다.
    #[test]
    fn chart_fetch_absorbs_the_first_market_hours_header_only() {
        let mut acc = OverseasChartFetch::new("g3203");
        acc.absorb_header(
            &json!({ "g3203OutBlock": { "s_time": "093000", "e_time": "160000", "timediff": "-13" } }),
            "g3203OutBlock",
        );
        acc.absorb_header(
            &json!({ "g3203OutBlock": { "s_time": "040000", "e_time": "200000", "timediff": "-14" } }),
            "g3203OutBlock",
        );
        assert_eq!(acc.market_open_local, "093000");
        assert_eq!(acc.market_close_local, "160000");
        assert_eq!(acc.timediff, "-13");
    }

    /// 연속 페이지가 겹쳐도 같은 분이 두 번 실리지 않고 오름차순으로 정렬된다.
    #[test]
    fn chart_fetch_finish_sorts_and_dedupes_by_ts() {
        let mut acc = OverseasChartFetch::new("g3203");
        let page = json!({
            "g3203OutBlock1": [
                { "date": "20260807", "loctime": "093100", "close": 2, "exevol": 1 },
                { "date": "20260807", "loctime": "093000", "close": 1, "exevol": 1 },
                { "date": "20260807", "loctime": "093000", "close": 1, "exevol": 1 }
            ]
        });
        acc.candles.extend(parse_g3203_candles(&page));
        acc.finish();
        assert_eq!(acc.candles.len(), 2);
        assert!(acc.candles[0].ts < acc.candles[1].ts);
    }

    // ---- 응답 기반 종료 판정 (2026-08-09 실측 고정) --------------------------

    /// 커서 센티널은 **`99999999`/`999999` 처럼 전부 9** 인 값이다.
    ///
    /// 되돌리면(항상 false 를 반환하게 하면) 아래
    /// `overseas_cursor_reset_loop_terminates_on_the_sentinel` 가 무한 순환을
    /// 감지해 실패한다.
    #[test]
    fn sentinel_cursor_is_all_nines_and_nothing_else() {
        assert!(
            cursor_is_sentinel("99999999"),
            "g3204 cts_date 마지막 페이지"
        );
        assert!(cursor_is_sentinel(" 99999999 "), "공백은 무시한다");
        // 실제 날짜/시각 커서는 센티널이 아니다.
        assert!(!cursor_is_sentinel("20120403"));
        assert!(!cursor_is_sentinel("20990909"));
        assert!(
            !cursor_is_sentinel(""),
            "빈 커서는 센티널이 아니라 불완전 pagination 오류다"
        );
        // 9 가 6자리 미만이면 커서 형식 자체가 아니다 — 오탐을 막는다.
        assert!(!cursor_is_sentinel("999"));
    }

    /// **종료 신호는 본문이 아니라 응답 헤더에 있다.**
    ///
    /// 실측(2026-08-09, g3204/t8451 4콜): `body.tr_cont = null`, 응답 헤더
    /// `tr_cont = 'Y'`(더 있음) / `'N'`(끝). 종전 구현은 `resp.text()` 로 본문만
    /// 소비하고 헤더를 버려서 명세가 정의한 유일한 공식 신호를 못 봤다.
    ///
    /// 되돌리기 검증: `post_overseas_chart` 가 헤더 대신 `String::new()` 를 쓰게
    /// 하면 1급 신호가 영영 안 들어오므로 walk 이 커서 규칙에만 의존하게 된다 —
    /// 그 회귀는 이 테스트가 아니라 위 우선순위 테스트가 잡지 못하므로, 헤더를
    /// 실제로 읽는 함수 자체를 여기서 고정한다.
    #[test]
    fn tr_cont_comes_from_the_response_header_not_the_body() {
        use reqwest::header::{HeaderMap, HeaderValue};
        let mut h = HeaderMap::new();
        assert_eq!(tr_cont_header(&h), "", "헤더 부재 = 말하지 않았다");
        h.insert("tr_cont", HeaderValue::from_static("Y"));
        assert_eq!(tr_cont_header(&h), "Y");
        h.insert("tr_cont", HeaderValue::from_static(" N "));
        assert_eq!(tr_cont_header(&h), "N", "공백을 다듬는다");
        h.insert("tr_cont_key", HeaderValue::from_static(" page-2 "));
        assert_eq!(tr_cont_key_header(&h), "page-2");
        // 헤더가 없으면 종료를 단정하지 않는다 — 커서 규칙으로 폴백해야 한다.
        let bare = HeaderMap::new();
        assert_eq!(
            continuation_after_page(
                &tr_cont_header(&bare),
                500,
                ("20240808", "999999"),
                ("", "")
            )
            .unwrap(),
            None
        );
    }

    /// 종료 신호 다섯 가지가 **우선순위대로** 판정된다.
    ///
    /// 되돌리기 검증: `continuation_after_page` 에서 `tr_cont` 분기를 지우면 1급
    /// 케이스가 `None`(계속)으로 떨어져 실패하고, 센티널 분기를 지우면 2급 케이스가
    /// `None` 이 되어 실패한다.
    #[test]
    fn response_signals_decide_the_end_in_priority_order() {
        // 0행이면 커서를 볼 것도 없다.
        assert_eq!(
            continuation_after_page("Y", 0, ("20240808", "999999"), ("", "")).unwrap(),
            Some(EndSignal::NoData),
            "0행 + tr_cont=Y 여도 더 받을 것이 없다"
        );
        // 1급: 명세 필드. 실측 — g3204 AAPL Y 전량 1페이지(16행) 응답 헤더가 'N'.
        assert_eq!(
            continuation_after_page("N", 16, ("99999999", "999999"), ("", "")).unwrap(),
            Some(EndSignal::TrContN)
        );
        assert_eq!(
            continuation_after_page("n", 500, ("20240808", "999999"), ("", "")).unwrap(),
            Some(EndSignal::TrContN),
            "대소문자를 가리지 않는다"
        );
        // 2급: 헤더가 없거나 계속이라고 해도 `cts_date` 센티널이면 끊는다.
        assert_eq!(
            continuation_after_page("", 316, ("99999999", "999999"), ("20120403", "999999"))
                .unwrap(),
            Some(EndSignal::CursorSentinel)
        );
        assert_eq!(
            continuation_after_page("Y", 316, ("99999999", "999999"), ("20120403", "999999"))
                .unwrap(),
            Some(EndSignal::CursorSentinel),
            "헤더가 Y 라고 우겨도 센티널을 되돌려 보내면 첫 페이지로 리셋된다"
        );
        // **보조 커서는 신호가 아니다.** 실측 g3204 D page1 은 rows=500, 헤더 Y,
        // cts_date=20240808 인데 cts_info 는 이미 999999 다. 여기서 끊으면 모든
        // 일봉 walk 이 1페이지(500행 ≈ 2년)로 조용히 잘린다.
        assert_eq!(
            continuation_after_page("", 500, ("20240808", "999999"), ("", "")).unwrap(),
            None,
            "cts_info=999999 는 계속 페이지에서도 나온다 — 종료 신호가 아니다"
        );
        // 빈/정체 커서는 종료 근거가 아니다. 행이 있는 페이지에서는 즉시 실패한다.
        assert!(continuation_after_page("", 42, ("", ""), ("", "")).is_err());
        assert!(continuation_after_page("", 500, ("20240716", ""), ("20240716", "")).is_err());
        // 계속: 실측 g3204 AAPL D page1 — 헤더 Y, 커서가 전진한다.
        assert_eq!(
            continuation_after_page("Y", 500, ("20240808", "999999"), ("", "")).unwrap(),
            None
        );
        // 헤더 부재는 "계속하라"가 아니라 "말하지 않았다" — 커서로 판정한다.
        assert_eq!(
            continuation_after_page("", 500, ("20240808", "999999"), ("", "")).unwrap(),
            None
        );
    }

    /// **무한 순환 회귀 테스트** — g3204 커서는 바닥에서 "끝"이 아니라 "처음"으로
    /// 돌아간다(AAPL D `[19850101, 20140401]` 실측):
    ///
    /// ```text
    /// page1 rows=500 보낸('','')                 받은('20120403','999999')
    /// page2 rows=316 보낸('20120403','999999')   받은('99999999','999999')  ← 바닥
    /// page3 rows=500 보낸('99999999','999999')   받은('20120403','999999')  ← 리셋!
    /// ```
    ///
    /// 종전 판정(`빈 커서 || 제자리`)은 커서가 `20120403 ↔ 99999999` 로 번갈아
    /// 오므로 절대 걸리지 않고 `max_pages` 를 전부 태웠다 — 그것이 실측 "43키
    /// truncated"(데이터는 이미 완전, 라벨만 거짓)의 정체다.
    ///
    /// 되돌리기 검증: `continuation_after_page` 의 센티널 분기를 지우면 이 walk 이
    /// 40페이지 상한까지 돌아 `pages == CAP` 로 실패한다(직접 확인함).
    #[test]
    fn overseas_cursor_reset_loop_terminates_on_the_sentinel() {
        // 실측 응답 시퀀스를 커서 → (행수, 다음 커서)로 고정한다. tr_cont 헤더는
        // **일부러 비워** 커서 판정만으로 끝나는지를 본다.
        let respond = |cur: (&str, &str)| -> (usize, (String, String)) {
            match cur {
                ("", "") => (500, ("20120403".into(), "999999".into())),
                ("20120403", "999999") => (316, ("99999999".into(), "999999".into())),
                // 센티널을 되돌려 보내면 LS 는 첫 페이지를 다시 준다.
                ("99999999", "999999") => (500, ("20120403".into(), "999999".into())),
                other => panic!("실측에 없는 커서 {other:?}"),
            }
        };
        const CAP: u32 = 40;
        let mut cur = (String::new(), String::new());
        let mut pages: u32 = 0;
        let mut rows_total = 0usize;
        let mut end: Option<EndSignal> = None;
        while pages < CAP {
            let (rows, next) = respond((cur.0.as_str(), cur.1.as_str()));
            let verdict = continuation_after_page(
                "",
                rows,
                (next.0.as_str(), next.1.as_str()),
                (cur.0.as_str(), cur.1.as_str()),
            )
            .unwrap();
            pages += 1;
            rows_total += rows;
            if let Some(sig) = verdict {
                end = Some(sig);
                break;
            }
            cur = next;
        }
        assert_eq!(
            end,
            Some(EndSignal::CursorSentinel),
            "센티널에서 끝나야 한다"
        );
        assert_eq!(pages, 2, "실측대로 2페이지에 바닥이다 (종전 구현은 40)");
        assert_eq!(rows_total, 816, "500 + 316 — 데이터는 종전과 같다");
    }

    /// 재시도 소진 오류는 **타입으로** 구분된다 — 호출부가 문장 매칭이 아니라
    /// downcast 로 "끝이 아니라 일시 장애"를 판정할 수 있어야 한다.
    ///
    /// 되돌리기 검증: 이 오류를 `anyhow!("...")` 문자열로 되돌리면 downcast 가
    /// `None` 이 되어 실패한다.
    #[test]
    fn throttle_exhaustion_is_a_typed_error_not_a_string() {
        let err = anyhow::Error::new(OverseasThrottleExhausted {
            tr: "g3204".into(),
            target: "82AAPL/D".into(),
            pages: 3,
            retries: 8,
            last_body: "HTTP 500".into(),
        })
        // 호출부는 `with_context` 로 감싼 뒤에도 알아볼 수 있어야 한다.
        .context("ls g3204 AAPL/D");
        let found = err
            .downcast_ref::<OverseasThrottleExhausted>()
            .expect("context 체인을 통과해 downcast 돼야 한다");
        assert_eq!(found.pages, 3);
        assert_eq!(found.retries, 8);
    }
}




// Uses the actual walker; scenarios alter only loopback-equivalent responses.
