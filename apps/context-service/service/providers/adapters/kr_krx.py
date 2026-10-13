from __future__ import annotations

import json
import os
import re
import time
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta
from threading import Event, Lock
from typing import Any, Dict, Iterable, List, Optional
from urllib.parse import urlencode
from urllib.request import Request, urlopen

from .kr_web_common import stock_code_from_ticker
from ._clock import kst_naive_now, kst_today_compact


KRX_API_ROOT = "https://data-dbg.krx.co.kr/svc/apis"
KRX_OPENAPI_KEY_ENV = "KRX_OPENAPI_KEY"
KRX_MIN_INTERVAL_SECONDS = 0.75
# 개별주식 선물/옵션 일별매매정보는 하루치가 통째로 내려온다(옵션 12,948행 / 선물 2,270행).
# 콜드 실측 옵션 9.9s / 선물 4.1s 로 공용 기본값 8초를 정상 응답이 넘어서고,
# 그 결과 옵션 데이터셋은 **항상** "The read operation timed out" 으로 버려지고 있었다.
# 무거운 이 두 계열에만 넉넉한 예산을 준다(다른 KRX 호출의 폭발 반경은 건드리지 않는다).
KRX_DERIVATIVES_TIMEOUT_SECONDS = float(
    os.getenv("KRX_DERIVATIVES_TIMEOUT_SECONDS", "20")
)
KRX_CACHE_TTL_SECONDS = 900
# 실패 응답을 성공과 같은 TTL 로 캐시하면 일시적 타임아웃 한 번이 15분간 굳는다
# (옵션 데이터셋이 8초 타임아웃에 걸리면 그 뒤 모든 번들이 같은 실패를 재생했다).
# 실패는 짧게만 기억해 연쇄 재요청은 막되 회복은 빠르게 한다.
KRX_FAILURE_CACHE_TTL_SECONDS = float(
    os.getenv("KRX_FAILURE_CACHE_TTL_SECONDS", "20")
)
KRX_REQUEST_TIMEOUT_SECONDS = 8
KRX_RESOLVE_CANDIDATE_LIMIT = 2
KRX_LOOKBACK_BUSINESS_DAYS = 5
_KR_NUMERIC_CODE_RE = re.compile(r"^\d{6}$")
_KR_SUFFIXES = (".KS", ".KQ")

KRX_SERVICE_GROUPS: Dict[str, Dict[str, Any]] = {
    "stocks": {
        "path_segment": "sto",
        "label": "Stocks",
        "services": [
            ("유가증권 일별매매정보", "stk_bydd_trd"),
            ("코스닥 일별매매정보", "ksq_bydd_trd"),
            ("유가증권 종목기본정보", "stk_isu_base_info"),
            ("코스닥 종목기본정보", "ksq_isu_base_info"),
        ],
    },
    # 지수 그룹. 종목 하나만 보면 시스템적 하락(지수)과 종목 고유 악재를 구분할
    # 수 없어서 애널리스트가 매번 "시장 전체 컨텍스트 없음"으로 신뢰도를 깎았다.
    "index": {
        "path_segment": "idx",
        "label": "Index",
        "services": [
            ("KRX 시리즈 일별시세정보", "krx_dd_trd"),
            ("KOSPI 시리즈 일별시세정보", "kospi_dd_trd"),
            ("KOSDAQ 시리즈 일별시세정보", "kosdaq_dd_trd"),
        ],
    },
    "derivatives": {
        "path_segment": "drv",
        "label": "Derivatives",
        "services": [
            ("선물 일별매매정보 (주식선물外)", "fut_bydd_trd"),
            ("주식선물(유가) 일별매매정보", "eqsfu_stk_bydd_trd"),
            ("주식선물(코스닥) 일별매매정보", "eqkfu_ksq_bydd_trd"),
            ("옵션 일별매매정보 (주식옵션外)", "opt_bydd_trd"),
            ("주식옵션(유가) 일별매매정보", "eqsop_bydd_trd"),
            ("주식옵션(코스닥) 일별매매정보", "eqkop_bydd_trd"),
        ],
    },
}

KRX_SERVICE_CATALOG: Dict[str, Dict[str, str]] = {}
KRX_SERVICE_NAME_INDEX: Dict[str, str] = {}
for group_key, group_meta in KRX_SERVICE_GROUPS.items():
    for service_name, api_id in group_meta["services"]:
        KRX_SERVICE_CATALOG[api_id] = {
            "api_id": api_id,
            "service_name": service_name,
            "group_key": group_key,
            "group_label": group_meta["label"],
            "path_segment": group_meta["path_segment"],
        }
        KRX_SERVICE_NAME_INDEX[" ".join(service_name.strip().lower().split())] = api_id

_REQUEST_CACHE: Dict[str, Dict[str, Any]] = {}
_INFLIGHT_REQUESTS: Dict[str, Event] = {}
_REQUEST_LOCK = Lock()
_LAST_REQUEST_TS = 0.0
_RESOLVED_TICKER_CACHE: Dict[str, str] = {}


def _is_korean_market_ticker(ticker: str) -> bool:
    upper = (ticker or "").strip().upper()
    return upper.endswith(_KR_SUFFIXES) or bool(_KR_NUMERIC_CODE_RE.fullmatch(upper))


def _get_api_key() -> Optional[str]:
    return os.getenv(KRX_OPENAPI_KEY_ENV)


def _format_date_for_krx(curr_date: Optional[str]) -> str:
    if curr_date:
        return curr_date.replace("-", "")
    # 국장 조회 일자는 **국장 벽시계** 기준이다(_clock 모듈 주석). 종전 naive
    # `datetime.now()` 는 컨테이너 TZ 를 탔고, UTC 였다면 00:00~09:00 KST 구간에
    # 전일을 조회했다(`b38f321c` 가 고쳤던 것과 같은 뿌리).
    return kst_today_compact()


def _normalize_service_lookup_key(value: str) -> str:
    return " ".join((value or "").strip().lower().split())


def _resolve_service(api_id_or_name: str) -> Optional[Dict[str, str]]:
    candidate = (api_id_or_name or "").strip()
    if not candidate:
        return None
    if candidate in KRX_SERVICE_CATALOG:
        return KRX_SERVICE_CATALOG[candidate]
    lower_candidate = candidate.lower()
    if lower_candidate in KRX_SERVICE_CATALOG:
        return KRX_SERVICE_CATALOG[lower_candidate]
    alias = KRX_SERVICE_NAME_INDEX.get(_normalize_service_lookup_key(candidate))
    if alias:
        return KRX_SERVICE_CATALOG.get(alias)
    return None


def _build_service_url(service: Dict[str, str], params: Optional[Dict[str, str]] = None) -> str:
    query = f"?{urlencode(params)}" if params else ""
    return f"{KRX_API_ROOT}/{service['path_segment']}/{service['api_id']}{query}"


def _throttle_krx_requests() -> None:
    """공유 캐시 락을 오래 점유하지 않도록 요청 간격 대기는 락 밖에서 한다.

    여기서는 `_REQUEST_LOCK` 이 캐시/in-flight 맵도 함께 지키므로, 락을 쥔 채 자면
    **캐시 조회까지 막힌다** — 이미 캐시에 있는 응답을 받으려던 스레드가 남의 스로틀
    대기 때문에 멈춘다. 슬롯만 예약하고 락을 놓는다.
    """
    global _LAST_REQUEST_TS
    with _REQUEST_LOCK:
        now = time.monotonic()
        start_at = max(now, _LAST_REQUEST_TS + KRX_MIN_INTERVAL_SECONDS)
        _LAST_REQUEST_TS = start_at

    delay = start_at - time.monotonic()
    if delay > 0:
        time.sleep(delay)


def _request_krx(
    api_id_or_name: str,
    params: Optional[Dict[str, str]] = None,
    *,
    timeout_seconds: float = KRX_REQUEST_TIMEOUT_SECONDS,
) -> Dict[str, Any]:
    api_key = _get_api_key()
    if not api_key:
        return {
            "ok": False,
            "error": f"{KRX_OPENAPI_KEY_ENV} is not configured.",
            "status": None,
            "payload": None,
            "service": None,
            "url": None,
        }

    service = _resolve_service(api_id_or_name)
    if not service:
        return {
            "ok": False,
            "error": f"Unknown KRX service: {api_id_or_name}",
            "status": None,
            "payload": None,
            "service": None,
            "url": None,
        }

    normalized_params = {
        str(key): str(value)
        for key, value in (params or {}).items()
        if value not in (None, "")
    }
    url = _build_service_url(service, normalized_params or None)
    cache_key = f"{service['api_id']}::{json.dumps(normalized_params, ensure_ascii=False, sort_keys=True)}"

    waiter: Event | None = None
    with _REQUEST_LOCK:
        now = time.time()
        cached = _REQUEST_CACHE.get(cache_key)
        if cached and cached["expires_at"] > now:
            return cached["response"]
        waiter = _INFLIGHT_REQUESTS.get(cache_key)
        if waiter is None:
            waiter = Event()
            _INFLIGHT_REQUESTS[cache_key] = waiter
            owner = True
        else:
            owner = False

    if not owner:
        waiter.wait(timeout=timeout_seconds + 2)
        with _REQUEST_LOCK:
            cached = _REQUEST_CACHE.get(cache_key)
            now = time.time()
            if cached and cached["expires_at"] > now:
                return cached["response"]
        return {
            "ok": False,
            "error": f"Timed out waiting for shared KRX response: {service['api_id']}",
            "status": None,
            "payload": None,
            "service": service,
            "url": url,
        }

    _throttle_krx_requests()
    request = Request(
        url,
        headers={
            "AUTH_KEY": api_key,
            "User-Agent": "mytradingdesk-context-service/0.1",
            "Accept": "application/json",
        },
    )
    try:
        with urlopen(request, timeout=timeout_seconds) as response:
            payload = json.loads(response.read().decode("utf-8"))
            result = {
                "ok": True,
                "error": None,
                "status": getattr(response, "status", None),
                "payload": payload,
                "service": service,
                "url": url,
            }
    except Exception as exc:
        result = {
            "ok": False,
            "error": str(exc),
            "status": None,
            "payload": None,
            "service": service,
            "url": url,
        }

    with _REQUEST_LOCK:
        now = time.time()
        _REQUEST_CACHE[cache_key] = {
            "expires_at": now
            + (KRX_CACHE_TTL_SECONDS if result["ok"] else KRX_FAILURE_CACHE_TTL_SECONDS),
            "response": result,
        }
        inflight = _INFLIGHT_REQUESTS.pop(cache_key, None)
        if inflight is not None:
            inflight.set()
    return result


def _stock_code_from_ticker(ticker: str) -> str:
    base = stock_code_from_ticker(ticker)
    return base or (ticker or "").strip().upper()


def _candidate_dates(curr_date: Optional[str]) -> List[str]:
    base = datetime.strptime(_format_date_for_krx(curr_date), "%Y%m%d")
    today = kst_naive_now().replace(hour=0, minute=0, second=0, microsecond=0)
    if base > today:
        base = today
    while base.weekday() >= 5:
        base = base - timedelta(days=1)
    candidates: List[str] = []
    cursor = base
    while len(candidates) < KRX_LOOKBACK_BUSINESS_DAYS:
        if cursor.weekday() < 5:
            candidates.append(cursor.strftime("%Y%m%d"))
        cursor = cursor - timedelta(days=1)
    return candidates


def _extract_rows(payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    rows: List[Dict[str, Any]] = []
    if not isinstance(payload, dict):
        return rows
    for key, value in payload.items():
        if not key.startswith("OutBlock"):
            continue
        if isinstance(value, list):
            rows.extend(item for item in value if isinstance(item, dict))
        elif isinstance(value, dict):
            rows.append(value)
    return rows


def _match_row(row: Dict[str, Any], stock_code: str) -> bool:
    candidate_fields = (
        "ISU_CD",
        "ISU_SRT_CD",
        "STD_ISU_SRT_CD",
        "STK_CD",
        "ISU_NM",
        "ISU_ABBRV",
    )
    for field in candidate_fields:
        value = row.get(field)
        if not value:
            continue
        normalized = str(value).upper()
        if normalized == stock_code or normalized.endswith(stock_code):
            return True
    return False


def _first_non_empty(row: Dict[str, Any], keys: Iterable[str]) -> Optional[str]:
    for key in keys:
        value = row.get(key)
        if value in (None, ""):
            continue
        text = str(value).strip()
        if text:
            return text
    return None


_DERIVATIVE_PRODUCT_SUFFIXES = ("선물", "옵션")


def underlying_name_from_product(product_name: Any) -> str:
    """`'SK하이닉스 선물'` -> `'SK하이닉스'`.

    KRX 개별주식 선물/옵션 데이터셋은 기초자산을 `PROD_NM` 에 이름으로만 싣는다.
    상품 종류 접미사만 떼고 나머지를 기초자산 이름으로 본다.
    """
    text = str(product_name or "").strip()
    for suffix in _DERIVATIVE_PRODUCT_SUFFIXES:
        if text.endswith(suffix):
            return text[: -len(suffix)].strip()
    return text


def _match_derivative_row(
    row: Dict[str, Any],
    stock_code: str,
    underlying_name: Optional[str] = None,
) -> bool:
    """개별주식 파생 행이 이 종목의 것인지 판정한다.

    KRX 개별주식 선물(`eqsfu_stk_bydd_trd`)·옵션(`eqsop_bydd_trd`) 데이터셋의 필드는
    `BAS_DD/PROD_NM/MKT_NM/ISU_CD/ISU_NM/...` 뿐이고 **기초자산 종목코드 필드가 없다**.
    `ISU_CD` 는 파생상품 자신의 표준코드(`A5068000`)라 기초주식 코드(`000660`)와 무관하다.
    그래서 종전처럼 `STK_CD`/`ULY_STK_CD` 같은 필드에서 코드를 찾으면 **어떤 국장 종목도
    영원히 0건**이 되고, 호출부는 후보 날짜 5개를 전부 헛돌아 60초를 태운 뒤
    "unavailable" 을 반환했다(실측: 000660.KS 60.1초 → 188자 placeholder).

    기초자산은 `PROD_NM`(`'SK하이닉스 선물'`) 으로만 식별되므로 이름으로 맞춘다.
    **접두 일치는 쓰지 않는다** — 실측 210종 중 42쌍이 접두 충돌이라
    (`SK` ⊂ `SK하이닉스`, `CJ` ⊂ `CJ대한통운`) `startswith` 는 `SK` 종목에
    `SK하이닉스`·`SK이노베이션` 등 10종을 전부 끌고 온다. 정확 일치만 인정한다.
    """
    expected_name = (underlying_name or "").strip()
    if expected_name and underlying_name_from_product(row.get("PROD_NM")) == expected_name:
        return True

    # 코드가 실린 다른 데이터셋을 위한 폴백. 위 이름 매칭이 주 경로다.
    candidate_fields = (
        "STK_CD",
        "BSE_STK_CD",
        "BSE_ISU_SRT_CD",
        "ULY_STK_CD",
        "ULY_ISU_SRT_CD",
    )
    upper_stock_code = (stock_code or "").strip().upper()
    if not upper_stock_code:
        return False
    for field in candidate_fields:
        value = row.get(field)
        if value in (None, ""):
            continue
        normalized = str(value).upper().replace(" ", "")
        if normalized == upper_stock_code or normalized.endswith(upper_stock_code):
            return True
    return False


def _find_derivative_rows_for_ticker(
    api_id: str,
    stock_code: str,
    curr_date: Optional[str],
    *,
    candidate_limit: Optional[int] = None,
    request_timeout_seconds: float = KRX_REQUEST_TIMEOUT_SECONDS,
    underlying_name: Optional[str] = None,
) -> tuple[List[Dict[str, Any]], Optional[str], Optional[str]]:
    last_error = None
    candidate_dates = _candidate_dates(curr_date)
    if candidate_limit is not None:
        candidate_dates = candidate_dates[: max(candidate_limit, 1)]
    for date_yyyymmdd in candidate_dates:
        response = _request_krx(
            api_id,
            {"basDd": date_yyyymmdd},
            timeout_seconds=request_timeout_seconds,
        )
        if not response["ok"]:
            # 전송 실패는 "그 날짜에 데이터가 없다"가 아니라 "API 를 못 쓴다"는 뜻이다.
            # 다음 날짜로 넘어가 봐야 같은 곳에 같은 방식으로 또 걸리므로 즉시 포기한다.
            # 종전에는 여기서 continue 해서 8초 타임아웃 x 5후보 x 2API = 최악 80초를 태웠다.
            return [], None, response["error"]

        payload = response["payload"] or {}
        if payload.get("respCode") == "401":
            return [], None, "The configured KRX OpenAPI key is not authorized for this service."

        rows = _extract_rows(payload)
        if not rows:
            # 데이터셋 자체가 비었다 = 아직 게시 전인 날짜(당일 장중/휴장일). 이건 다음 날짜로 넘어간다.
            last_error = f"No rows published for {date_yyyymmdd}."
            continue

        matched_rows = [
            row for row in rows if _match_derivative_row(row, stock_code, underlying_name)
        ]
        if matched_rows:
            return matched_rows, date_yyyymmdd, None

        # 데이터셋은 게시됐는데 이 종목이 없다 = 상장 파생이 없는 종목이다.
        # 더 과거 날짜를 뒤져도 결과가 달라지지 않으므로 여기서 끝낸다.
        return [], None, f"No listed stock derivatives for this underlying as of {date_yyyymmdd}."

    return [], None, last_error


def fetch_krx_index_rows(
    api_id: str,
    curr_date: Optional[str] = None,
    *,
    candidate_limit: Optional[int] = None,
    request_timeout_seconds: float = KRX_REQUEST_TIMEOUT_SECONDS,
) -> tuple[List[Dict[str, Any]], Optional[str], Optional[str]]:
    """지수 데이터셋 한 건을 최근 영업일 기준으로 가져온다.

    지수는 종목 매칭이 없어 `_find_derivative_rows_for_ticker` 처럼 걸러낼 게
    없다. 게시 전 날짜(당일 장중/휴장일)만 건너뛰면 된다.
    """
    last_error = None
    candidate_dates = _candidate_dates(curr_date)
    if candidate_limit is not None:
        candidate_dates = candidate_dates[: max(candidate_limit, 1)]
    for date_yyyymmdd in candidate_dates:
        response = _request_krx(
            api_id,
            {"basDd": date_yyyymmdd},
            timeout_seconds=request_timeout_seconds,
        )
        if not response["ok"]:
            # 전송 실패는 날짜 문제가 아니라 API 를 못 쓴다는 뜻이다. 다음 날짜로
            # 넘어가도 같은 곳에 또 걸리므로 즉시 포기한다.
            return [], None, response["error"]
        rows = _extract_rows(response["payload"] or {})
        if rows:
            return rows, date_yyyymmdd, None
        last_error = f"No index rows published for {date_yyyymmdd}."
    return [], None, last_error


def _format_error_block(title: str, details: str) -> str:
    return f"## {title}\nStatus: unavailable\nDetails: {details}\n"


def _format_mapping_block(title: str, fields: Iterable[tuple[str, Any]]) -> str:
    lines = [f"## {title}"]
    for label, value in fields:
        if value in (None, "", [], {}):
            continue
        lines.append(f"- {label}: {value}")
    if len(lines) == 1:
        lines.append("- No official exchange fields were returned.")
    return "\n".join(lines) + "\n"


def _format_derivative_section(
    title: str,
    service_name: str,
    rows: List[Dict[str, Any]],
    trade_date: Optional[str],
    *,
    max_rows: int = 3,
) -> str:
    lines = [f"### {title}"]
    if not rows:
        lines.append("- Status: no official matched rows on recent business dates.")
        return "\n".join(lines)

    lines.append(f"- Source service: {service_name}")
    lines.append(f"- Trade date: {_first_non_empty(rows[0], ('BAS_DD', 'TRD_DD')) or trade_date or '-'}")
    lines.append(f"- Matched rows: {len(rows)}")
    for index, row in enumerate(rows[:max_rows], start=1):
        name = _first_non_empty(
            row,
            (
                "ISU_NM",
                "ISU_ABBRV",
                "ISU_ENG_NM",
                "ULY_NM",
            ),
        ) or f"row {index}"
        close = _first_non_empty(row, ("TDD_CLSPRC", "CLSPRC", "CLS_PRC"))
        change = _first_non_empty(row, ("CMPPREVDD_PRC", "CMP_PREVDD_PRC", "PRDY_VRSS"))
        rate = _first_non_empty(row, ("FLUC_RT", "PRDY_CTRT"))
        volume = _first_non_empty(row, ("ACC_TRDVOL", "TRDVOL", "ACC_VOL"))
        # 실제 `eqsfu_stk_bydd_trd` / `eqsop_bydd_trd` 는 미결제약정을
        # `ACC_OPNINT_QTY` 로 싣는다. `ACC_` 접두를 빠뜨려 오랫동안 `-` 만 찍혔다.
        open_interest = _first_non_empty(
            row, ("ACC_OPNINT_QTY", "OPNINT_QTY", "OPENINT_QTY", "OPNINT")
        )
        contract_month = _first_non_empty(
            row,
            ("MTRT_CNT", "MTRT_CNTN", "MTRT_MM", "EXPY_MM", "expr_date", "EXPR_DATE"),
        )
        strike = _first_non_empty(row, ("ACPR", "acpr", "XPRS_PRC", "XPRC"))
        # 선물 데이터셋은 현물가를 같이 싣는다. 베이시스를 눈대중으로 추정하지
        # 않도록 그대로 넘긴다.
        spot = _first_non_empty(row, ("SPOT_PRC", "SPOT_PRICE"))
        underlying = _first_non_empty(
            row,
            ("BSE_STK_CD", "BSE_ISU_SRT_CD", "ULY_STK_CD", "ULY_ISU_SRT_CD"),
        )
        lines.append(
            f"- #{index} {name}: close={close or '-'}, change={change or '-'}, rate={rate or '-'}, "
            f"volume={volume or '-'}, open_interest={open_interest or '-'}, "
            f"contract_month={contract_month or '-'}, strike={strike or '-'}, "
            f"spot={spot or '-'}, underlying={underlying or '-'}"
        )
    if len(rows) > max_rows:
        lines.append(f"- (…{len(rows) - max_rows} more series not printed)")
    return "\n".join(lines)


# `ISU_NM` 두 형태를 모두 받는다:
#   "SK하이닉스 C 202608 1,200,000(  10)"  (실제 응답, 쉼표 + 거래승수 꼬리표)
#   "삼성전자C 202606 75000"                (공백 없는 축약형)
_OPTION_SERIES_RE = re.compile(r"([CP])\s+(\d{6})\s+([\d,]+)")


def _to_float(value: Any) -> Optional[float]:
    if value in (None, "", "-"):
        return None
    try:
        return float(str(value).replace(",", "").strip())
    except (TypeError, ValueError):
        return None


def _parse_option_series(row: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    """옵션 한 종목(행)을 권리/만기/행사가 + 체결 지표로 정규화한다."""
    name = _first_non_empty(row, ("ISU_NM", "ISU_ABBRV", "ISU_ENG_NM")) or ""
    match = _OPTION_SERIES_RE.search(name)

    right_raw = (_first_non_empty(row, ("RGHT_TP_NM",)) or "").strip().upper()
    if right_raw.startswith("C"):
        right = "call"
    elif right_raw.startswith("P"):
        right = "put"
    elif match:
        right = "call" if match.group(1) == "C" else "put"
    else:
        return None

    expiry = match.group(2) if match else (_first_non_empty(row, ("MTRT_MM", "EXPY_MM")) or "")
    strike = _to_float(match.group(3)) if match else _to_float(
        _first_non_empty(row, ("ACPR", "XPRS_PRC", "XPRC"))
    )
    if strike is None:
        return None

    return {
        "right": right,
        "expiry": expiry,
        "strike": strike,
        "close": _to_float(_first_non_empty(row, ("TDD_CLSPRC", "CLSPRC", "CLS_PRC"))),
        "volume": _to_float(_first_non_empty(row, ("ACC_TRDVOL", "TRDVOL", "ACC_VOL"))) or 0.0,
        "open_interest": _to_float(
            _first_non_empty(row, ("ACC_OPNINT_QTY", "OPNINT_QTY", "OPENINT_QTY", "OPNINT"))
        )
        or 0.0,
        # 내재변동성은 이 데이터셋이 이미 계산해 싣는다. 종전에는 후보 키에
        # 아예 없어서 통째로 버려졌고, 애널리스트는 "IV 부재"로 신뢰도를 깎았다.
        "iv": _to_float(_first_non_empty(row, ("IMP_VOLT", "IMPL_VOLT", "IV"))),
    }


def _format_option_chain_section(
    title: str,
    service_name: str,
    rows: List[Dict[str, Any]],
    trade_date: Optional[str],
    *,
    spot_price: Optional[float] = None,
    atm_strike_count: int = 7,
) -> str:
    """옵션 체인을 **집계해서** 싣는다.

    종전에는 `rows[:3]` 으로 앞 3행만 찍었다. KRX 가 콜을 먼저 주므로 실측
    420행(콜 210 / 풋 210)에서 풋이 통째로 사라졌고, 애널리스트는 풋/콜 비율도
    리스크 리버설도 산출할 수 없다고 정확히 보고했다. 체인은 개별 종목을
    나열할 게 아니라 포지셔닝 지표로 압축해야 프롬프트 예산 안에서 쓸모가 있다.
    """
    lines = [f"### {title}"]
    if not rows:
        lines.append("- Status: no official matched rows on recent business dates.")
        return "\n".join(lines)

    lines.append(f"- Source service: {service_name}")
    lines.append(f"- Trade date: {_first_non_empty(rows[0], ('BAS_DD', 'TRD_DD')) or trade_date or '-'}")

    series = [parsed for parsed in (_parse_option_series(row) for row in rows) if parsed]
    if not series:
        lines.append(f"- Matched rows: {len(rows)}")
        lines.append("- Status: rows matched but none carried a parsable right/strike.")
        return "\n".join(lines)

    calls = [s for s in series if s["right"] == "call"]
    puts = [s for s in series if s["right"] == "put"]
    expiries = sorted({s["expiry"] for s in series if s["expiry"]})
    lines.append(
        f"- Chain coverage: {len(series)} series (calls {len(calls)} / puts {len(puts)})"
        + (f", expiries {', '.join(expiries)}" if expiries else "")
    )

    call_volume = sum(s["volume"] for s in calls)
    put_volume = sum(s["volume"] for s in puts)
    call_oi = sum(s["open_interest"] for s in calls)
    put_oi = sum(s["open_interest"] for s in puts)

    def _ratio(numerator: float, denominator: float) -> str:
        # 0.000166 을 "0.00" 으로 찍으면 "데이터 없음" 처럼 읽힌다. 극단적으로
        # 한쪽에 쏠린 상태야말로 이 지표가 말하려는 것이므로 구분해서 적는다.
        if denominator <= 0:
            return "n/a"
        value = numerator / denominator
        if 0 < value < 0.01:
            return "<0.01"
        return f"{value:.2f}"

    lines.append("")
    lines.append("#### Positioning ratios (whole chain)")
    lines.append(
        f"- Put/call volume ratio: {_ratio(put_volume, call_volume)} "
        f"(call {call_volume:,.0f} / put {put_volume:,.0f})"
    )
    lines.append(
        f"- Put/call open-interest ratio: {_ratio(put_oi, call_oi)} "
        f"(call {call_oi:,.0f} / put {put_oi:,.0f})"
    )
    lines.append(
        f"- Traded series today: calls {sum(1 for s in calls if s['volume'] > 0)} / "
        f"puts {sum(1 for s in puts if s['volume'] > 0)} "
        "(untraded series still carry OI and IV)"
    )

    # ATM 기준점. 선물 데이터셋의 현물가를 우선 쓰고, 없으면 거래대금이 가장
    # 큰 행사가로 대신한다 — 눈대중 추정을 남기지 않기 위해 근거를 함께 적는다.
    atm_basis = "spot price from the futures dataset"
    reference = spot_price
    if reference is None:
        busiest = max(series, key=lambda s: s["volume"], default=None)
        if busiest and busiest["volume"] > 0:
            reference = busiest["strike"]
            atm_basis = "most-traded strike (no spot price in the derivatives payload)"

    if reference is not None:
        strikes = sorted({s["strike"] for s in series})
        nearest = sorted(strikes, key=lambda k: abs(k - reference))[:atm_strike_count]
        window = sorted(nearest)
        by_key = {(s["right"], s["strike"], s["expiry"]): s for s in series}
        front = expiries[0] if expiries else ""

        lines.append("")
        lines.append(
            f"#### Near-the-money strikes (expiry {front or 'n/a'}; "
            f"reference {reference:,.0f} — {atm_basis})"
        )
        lines.append("| Strike | Call close | Call vol | Call OI | Call IV | Put close | Put vol | Put OI | Put IV |")
        lines.append("| --- | --- | --- | --- | --- | --- | --- | --- | --- |")

        def _cell(value: Optional[float], fmt: str = ",.0f") -> str:
            return format(value, fmt) if value is not None else "-"

        for strike in window:
            call = by_key.get(("call", strike, front))
            put = by_key.get(("put", strike, front))
            lines.append(
                f"| {strike:,.0f} "
                f"| {_cell(call['close']) if call else '-'} "
                f"| {_cell(call['volume']) if call else '-'} "
                f"| {_cell(call['open_interest']) if call else '-'} "
                f"| {_cell(call['iv'], '.2f') if call else '-'} "
                f"| {_cell(put['close']) if put else '-'} "
                f"| {_cell(put['volume']) if put else '-'} "
                f"| {_cell(put['open_interest']) if put else '-'} "
                f"| {_cell(put['iv'], '.2f') if put else '-'} |"
            )

        atm_call = by_key.get(("call", nearest[0], front))
        atm_put = by_key.get(("put", nearest[0], front))
        if atm_call and atm_put and atm_call["iv"] is not None and atm_put["iv"] is not None:
            skew = atm_put["iv"] - atm_call["iv"]
            lines.append("")
            lines.append(
                f"- ATM implied vol (strike {nearest[0]:,.0f}): call {atm_call['iv']:.2f} / "
                f"put {atm_put['iv']:.2f}, put-minus-call skew {skew:+.2f}pp "
                "(positive = downside protection bid richer than upside)"
            )

    ivs = [s["iv"] for s in series if s["iv"] is not None]
    if ivs:
        lines.append(
            f"- Implied vol across the chain: min {min(ivs):.2f} / max {max(ivs):.2f} "
            f"(n={len(ivs)} series)"
        )
    return "\n".join(lines)


def _resolve_market_api_group(ticker: str, curr_date: Optional[str] = None) -> Optional[Dict[str, str]]:
    upper = resolve_korean_ticker_symbol(ticker, curr_date)
    if upper.endswith(".KS"):
        return {
            "listing_api": "stk_isu_base_info",
            "snapshot_api": "stk_bydd_trd",
            "market_name": "KOSPI",
        }
    if upper.endswith(".KQ"):
        return {
            "listing_api": "ksq_isu_base_info",
            "snapshot_api": "ksq_bydd_trd",
            "market_name": "KOSDAQ",
        }
    return None


def resolve_korean_ticker_symbol(ticker: str, curr_date: Optional[str] = None) -> str:
    upper = (ticker or "").strip().upper()
    if upper.endswith(_KR_SUFFIXES):
        return upper
    if not _KR_NUMERIC_CODE_RE.fullmatch(upper):
        return upper

    cached = _RESOLVED_TICKER_CACHE.get(upper)
    if cached:
        return cached

    candidate_dates = _candidate_dates(curr_date)[:KRX_RESOLVE_CANDIDATE_LIMIT]

    market_candidates = (
        (
            ".KS",
            {
                "listing_api": "stk_isu_base_info",
                "snapshot_api": "stk_bydd_trd",
            },
        ),
        (
            ".KQ",
            {
                "listing_api": "ksq_isu_base_info",
                "snapshot_api": "ksq_bydd_trd",
            },
        ),
    )

    for suffix, group in market_candidates:
        for date_yyyymmdd in candidate_dates:
            response = _request_krx(group["listing_api"], {"basDd": date_yyyymmdd})
            if not response["ok"]:
                continue
            payload = response["payload"] or {}
            if payload.get("respCode") == "401":
                continue
            rows = _extract_rows(payload)
            matched = next((row for row in rows if _match_row(row, upper)), None)
            if matched:
                resolved = f"{upper}{suffix}"
                _RESOLVED_TICKER_CACHE[upper] = resolved
                return resolved

    for suffix, group in market_candidates:
        for date_yyyymmdd in candidate_dates:
            response = _request_krx(group["snapshot_api"], {"basDd": date_yyyymmdd})
            if not response["ok"]:
                continue
            payload = response["payload"] or {}
            if payload.get("respCode") == "401":
                continue
            rows = _extract_rows(payload)
            matched = next((row for row in rows if _match_row(row, upper)), None)
            if matched:
                resolved = f"{upper}{suffix}"
                _RESOLVED_TICKER_CACHE[upper] = resolved
                return resolved

    return upper


def _find_snapshot_row_for_ticker(
    ticker: str,
    curr_date: Optional[str],
    *,
    candidate_limit: Optional[int] = None,
    request_timeout_seconds: float = KRX_REQUEST_TIMEOUT_SECONDS,
) -> tuple[Optional[Dict[str, Any]], Optional[str], Optional[Dict[str, str]], Optional[str]]:
    resolved_ticker = resolve_korean_ticker_symbol(ticker, curr_date)
    market_group = _resolve_market_api_group(resolved_ticker, curr_date)
    if not market_group:
        return None, None, None, "Unsupported market."

    stock_code = _stock_code_from_ticker(resolved_ticker)
    last_error = None
    candidate_dates = _candidate_dates(curr_date)
    if candidate_limit is not None:
        candidate_dates = candidate_dates[: max(candidate_limit, 1)]
    for date_yyyymmdd in candidate_dates:
        response = _request_krx(
            market_group["snapshot_api"],
            {"basDd": date_yyyymmdd},
            timeout_seconds=request_timeout_seconds,
        )
        if not response["ok"]:
            last_error = response["error"]
            continue

        payload = response["payload"] or {}
        if payload.get("respCode") == "401":
            return None, None, market_group, "The configured KRX OpenAPI key is not authorized for this service."

        rows = _extract_rows(payload)
        matched = next((row for row in rows if _match_row(row, stock_code)), None)
        if matched:
            return matched, date_yyyymmdd, market_group, None

    return None, None, market_group, last_error


def get_listing_info_krx(ticker: str, curr_date: Optional[str] = None) -> str:
    resolved_ticker = resolve_korean_ticker_symbol(ticker, curr_date)
    if not _is_korean_market_ticker(resolved_ticker):
        return _format_error_block(
            "KRX Listing Info",
            f"{ticker} is not a Korea-listed ticker with `.KS` or `.KQ` suffix.",
        )

    market_group = _resolve_market_api_group(resolved_ticker, curr_date)
    if not market_group:
        return _format_error_block("KRX Listing Info", f"Unsupported market for {ticker}.")

    stock_code = _stock_code_from_ticker(resolved_ticker)
    matched = None
    last_error = None
    matched_date = None
    for date_yyyymmdd in _candidate_dates(curr_date):
        response = _request_krx(market_group["listing_api"], {"basDd": date_yyyymmdd})
        if not response["ok"]:
            last_error = response["error"]
            continue

        payload = response["payload"] or {}
        if payload.get("respCode") == "401":
            return _format_error_block(
                "KRX Listing Info",
                "The configured KRX OpenAPI key is not authorized for this service.",
            )

        rows = _extract_rows(payload)
        matched = next((row for row in rows if _match_row(row, stock_code)), None)
        if matched:
            matched_date = date_yyyymmdd
            break

    if not matched:
        snapshot_row, snapshot_date, _, snapshot_error = _find_snapshot_row_for_ticker(resolved_ticker, curr_date)
        if snapshot_row:
            return _format_mapping_block(
                f"KRX Listing Info ({market_group['market_name']}, fallback via daily trading snapshot)",
                [
                    ("Ticker", resolved_ticker),
                    ("Stock code", stock_code),
                    ("Issue code", snapshot_row.get("ISU_CD")),
                    ("Korean name", snapshot_row.get("ISU_NM") or snapshot_row.get("ISU_ABBRV")),
                    ("Market", snapshot_row.get("MKT_NM") or market_group["market_name"]),
                    ("Snapshot trade date", snapshot_row.get("BAS_DD") or snapshot_date),
                    ("Market cap", snapshot_row.get("MKTCAP")),
                    ("Listed shares", snapshot_row.get("LIST_SHRS")),
                    ("Source note", "Base listing API returned no rows; using official daily trading snapshot fields."),
                ],
            )
        return _format_error_block(
            "KRX Listing Info",
            f"No exchange listing row was found for {ticker}. Last listing error: {last_error or 'none'}. Snapshot fallback error: {snapshot_error or 'none'}",
        )

    return _format_mapping_block(
        f"KRX Listing Info ({market_group['market_name']})",
        [
            ("Ticker", resolved_ticker),
            ("Stock code", stock_code),
            ("Listing snapshot date", matched_date),
            ("Issue code", matched.get("ISU_CD")),
            ("Short code", matched.get("ISU_SRT_CD") or matched.get("STD_ISU_SRT_CD")),
            ("Korean name", matched.get("ISU_ABBRV")),
            ("English name", matched.get("ISU_ENG_NM")),
            ("Market", matched.get("MKT_NM") or matched.get("MKT_TP_NM") or market_group["market_name"]),
            ("Listing date", matched.get("LIST_DD")),
            ("Par value", matched.get("PARVAL")),
            ("Listed shares", matched.get("LIST_SHRS")),
            ("Product type", matched.get("PROD_TP_NM") or matched.get("SECUGRP_NM")),
            ("Security type", matched.get("KIND_STKCERT_TP_NM")),
            ("Section", matched.get("SECT_TP_NM")),
            ("Industry", matched.get("INDTP_NM")),
        ],
    )


def get_market_snapshot_krx(
    ticker: str,
    curr_date: Optional[str],
    *,
    candidate_limit: Optional[int] = None,
    request_timeout_seconds: float = KRX_REQUEST_TIMEOUT_SECONDS,
) -> str:
    resolved_ticker = resolve_korean_ticker_symbol(ticker, curr_date)
    if not _is_korean_market_ticker(resolved_ticker):
        return _format_error_block(
            "KRX Daily Trading Snapshot",
            f"{ticker} is not a Korea-listed ticker with `.KS` or `.KQ` suffix.",
        )

    market_group = _resolve_market_api_group(resolved_ticker, curr_date)
    if not market_group:
        return _format_error_block("KRX Daily Trading Snapshot", f"Unsupported market for {ticker}.")

    stock_code = _stock_code_from_ticker(resolved_ticker)
    matched, date_yyyymmdd, _, last_error = _find_snapshot_row_for_ticker(
        resolved_ticker,
        curr_date,
        candidate_limit=candidate_limit,
        request_timeout_seconds=request_timeout_seconds,
    )
    if matched:
        return _format_mapping_block(
            f"KRX Daily Trading Snapshot ({market_group['market_name']})",
            [
                ("Ticker", resolved_ticker),
                ("Trade date", matched.get("BAS_DD") or matched.get("TRD_DD") or date_yyyymmdd),
                ("Stock code", stock_code),
                ("Issue code", matched.get("ISU_CD")),
                ("Name", matched.get("ISU_NM") or matched.get("ISU_ABBRV")),
                ("Close", matched.get("TDD_CLSPRC")),
                ("Change", matched.get("CMPPREVDD_PRC")),
                ("Rate", matched.get("FLUC_RT")),
                ("Open", matched.get("TDD_OPNPRC")),
                ("High", matched.get("TDD_HGPRC")),
                ("Low", matched.get("TDD_LWPRC")),
                ("Volume", matched.get("ACC_TRDVOL")),
                ("Value", matched.get("ACC_TRDVAL")),
                ("Market cap", matched.get("MKTCAP")),
                ("Listed shares", matched.get("LIST_SHRS")),
            ],
        )

    return _format_error_block(
        "KRX Daily Trading Snapshot",
        f"No exchange snapshot row was found for {ticker}. Last error: {last_error or 'none'}",
    )


def get_derivatives_daily_snapshot_krx(
    ticker: str,
    curr_date: Optional[str] = None,
    *,
    candidate_limit: Optional[int] = None,
    request_timeout_seconds: float = KRX_DERIVATIVES_TIMEOUT_SECONDS,
) -> str:
    resolved_ticker = resolve_korean_ticker_symbol(ticker, curr_date)
    if not _is_korean_market_ticker(resolved_ticker):
        return _format_error_block(
            "KRX Derivatives Daily Snapshot",
            f"{ticker} is not a Korea-listed ticker with `.KS` or `.KQ` suffix.",
        )

    stock_code = _stock_code_from_ticker(resolved_ticker)
    upper = resolved_ticker.upper()
    if upper.endswith(".KS"):
        futures_api = "eqsfu_stk_bydd_trd"
        options_api = "eqsop_bydd_trd"
        market_name = "KOSPI"
    elif upper.endswith(".KQ"):
        futures_api = "eqkfu_ksq_bydd_trd"
        options_api = "eqkop_bydd_trd"
        market_name = "KOSDAQ"
    else:
        return _format_error_block("KRX Derivatives Daily Snapshot", f"Unsupported market for {ticker}.")

    # 파생 데이터셋은 기초자산을 이름으로만 싣는다(_match_derivative_row 참고).
    # 일별 주식시세 스냅샷이 코드→이름을 이미 들고 있으므로 그걸로 한 번만 해석한다.
    underlying_name = None
    snapshot_row, _snap_date, _snap_group, _snap_err = _find_snapshot_row_for_ticker(
        resolved_ticker,
        curr_date,
        candidate_limit=candidate_limit,
        request_timeout_seconds=request_timeout_seconds,
    )
    if snapshot_row:
        underlying_name = _first_non_empty(snapshot_row, ("ISU_NM", "ISU_ABBRV"))

    # 선물/옵션은 서로 독립인 별개 데이터셋이라 순차로 돌 이유가 없다.
    # 종전에는 순차라서 느린 쪽(옵션 ~9s)이 빠른 쪽(선물 ~3s) 위에 그대로 얹혔다.
    with ThreadPoolExecutor(max_workers=2) as executor:
        futures_job = executor.submit(
            _find_derivative_rows_for_ticker,
            futures_api,
            stock_code,
            curr_date,
            candidate_limit=candidate_limit,
            request_timeout_seconds=request_timeout_seconds,
            underlying_name=underlying_name,
        )
        options_job = executor.submit(
            _find_derivative_rows_for_ticker,
            options_api,
            stock_code,
            curr_date,
            candidate_limit=candidate_limit,
            request_timeout_seconds=request_timeout_seconds,
            underlying_name=underlying_name,
        )
        futures_rows, futures_date, futures_error = futures_job.result()
        option_rows, options_date, options_error = options_job.result()

    if not futures_rows and not option_rows:
        return _format_error_block(
            "KRX Derivatives Daily Snapshot",
            f"No stock-linked derivatives rows were found for {ticker}. "
            f"Futures error: {futures_error or 'none'}. Options error: {options_error or 'none'}.",
        )

    futures_service = _resolve_service(futures_api) or {"service_name": futures_api}
    options_service = _resolve_service(options_api) or {"service_name": options_api}

    lines = [f"## KRX derivatives daily trading snapshot for {resolved_ticker}", ""]
    lines.append("- Source: KRX OpenAPI stock-linked derivatives daily trading services")
    lines.append(f"- Market: {market_name}")
    lines.append(f"- Underlying stock code: {stock_code}")
    lines.append(
        f"- Trade date window: {futures_date or options_date or _format_date_for_krx(curr_date)}"
    )
    lines.append("")
    lines.append(
        _format_derivative_section(
            "Stock futures",
            futures_service["service_name"],
            futures_rows,
            futures_date,
        )
    )
    lines.append("")
    # 옵션 ATM 기준은 선물 데이터셋이 싣는 현물가를 쓴다(같은 거래일·같은 출처).
    spot_price = None
    for row in futures_rows:
        spot_price = _to_float(_first_non_empty(row, ("SPOT_PRC", "SPOT_PRICE")))
        if spot_price is not None:
            break
    lines.append(
        _format_option_chain_section(
            "Stock options",
            options_service["service_name"],
            option_rows,
            options_date,
            spot_price=spot_price,
        )
    )
    return "\n".join(lines).strip()


__all__ = [
    "fetch_krx_index_rows",
    "get_derivatives_daily_snapshot_krx",
    "get_listing_info_krx",
    "get_market_snapshot_krx",
    "resolve_korean_ticker_symbol",
]
