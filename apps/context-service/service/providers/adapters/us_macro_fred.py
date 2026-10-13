"""FRED(미국 연준 경제지표) 계산용 시계열 페처.

``apps/tradingagents/tradingagents/dataflows/fred.py`` 의 **쌍둥이 복제본**이다.
두 서비스는 별도 컨테이너로 돌고 패키지를 공유하지 않으므로 ``adapters/us_symbols.py``
와 같은 의도적인 소규모 복제이며, 한쪽의 별칭 표(``MACRO_SERIES``)나 엔드포인트가
바뀌면 **양쪽을 함께 갱신**해야 한다.

다른 점은 반환값 하나다. TradingAgents 쪽은 애널리스트에게 바로 보여줄 마크다운을
만들지만, 여기서는 상관·베타를 **코드가 계산**해야 하므로 ``(날짜, 값)`` 시퀀스를
그대로 돌려준다.

호출자가 degrade 할 수 있도록 이 모듈은 **예외를 밖으로 던지지 않는다**. 키 미설정,
알 수 없는 시리즈, 네트워크 오류는 모두 ``FredSeries.error`` 에 사유 문자열로 담긴다.
"""

from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
import logging
import os
from typing import Iterable, Sequence

import requests

logger = logging.getLogger(__name__)

FRED_API_BASE = "https://api.stlouisfed.org/fred"
FRED_API_KEY_ENV = "FRED_API_KEY"

# 네트워크 타임아웃(초) — 컨텍스트 번들 빌드가 한 소스 때문에 멈추지 않도록.
DEFAULT_TIMEOUT_SECONDS = 20.0

# 여러 시리즈를 동시에 긁을 때의 동시 요청 수. FRED 는 관대하지만 굳이 더 벌릴 이유가 없다.
DEFAULT_MAX_WORKERS = 4

# 사람이 읽는 별칭 -> FRED 시리즈 ID. 표에 없는 값은 원본 시리즈 ID 로 그대로 통과시킨다.
# (tradingagents/dataflows/fred.py 의 MACRO_SERIES 와 동일하게 유지할 것.)
MACRO_SERIES = {
    # 정책금리 & 국채 금리
    "fed_funds_rate": "FEDFUNDS",
    "federal_funds_rate": "FEDFUNDS",
    "fed_funds": "FEDFUNDS",
    "2y_treasury": "DGS2",
    "10y_treasury": "DGS10",
    "30y_treasury": "DGS30",
    "10y_2y_spread": "T10Y2Y",
    "yield_curve": "T10Y2Y",
    # 물가
    "cpi": "CPIAUCSL",
    "core_cpi": "CPILFESL",
    "pce": "PCEPI",
    "core_pce": "PCEPILFE",
    "inflation_expectations": "T10YIE",
    # 성장 & 생산
    "real_gdp": "GDPC1",
    "gdp": "GDP",
    "industrial_production": "INDPRO",
    # 고용
    "unemployment_rate": "UNRATE",
    "unemployment": "UNRATE",
    "nonfarm_payrolls": "PAYEMS",
    "payrolls": "PAYEMS",
    "initial_claims": "ICSA",
    # 통화 & 시장
    "m2": "M2SL",
    "money_supply": "M2SL",
    "vix": "VIXCLS",
    "dollar_index": "DTWEXBGS",
    # 심리 & 주택
    "consumer_sentiment": "UMCSENT",
    "housing_starts": "HOUST",
    "retail_sales": "RSAFS",
}


@dataclass(frozen=True)
class FredSeries:
    """한 FRED 시리즈의 관측치. 실패해도 예외 대신 ``error`` 로 표현한다."""

    alias: str
    series_id: str
    points: tuple[tuple[str, float], ...] = ()
    error: str | None = None

    @property
    def ok(self) -> bool:
        return bool(self.points)


class FredRequestError(RuntimeError):
    """FRED 요청 실패를 비밀정보 없는 형태로 상위 계층에 전달한다."""


def _redact_api_key(value: object, api_key: str) -> str:
    message = str(value)
    return message.replace(api_key, "[REDACTED]") if api_key else message


def fred_api_key() -> str | None:
    """``FRED_API_KEY`` 를 읽어 반환. 미설정이면 예외 대신 None(호출자가 degrade)."""
    key = os.getenv(FRED_API_KEY_ENV, "").strip()
    return key or None


def resolve_series_id(indicator: str) -> str:
    """별칭을 FRED 시리즈 ID 로 바꾸거나 원본 ID 를 그대로 통과시킨다.

    별칭도 아니고 그럴듯한 시리즈 ID 도 아니면(예: 서술형 문장) ``ValueError``.
    """
    key = str(indicator or "").strip().lower().replace(" ", "_").replace("-", "_")
    if key in MACRO_SERIES:
        return MACRO_SERIES[key]
    candidate = str(indicator or "").strip().upper()
    if not candidate or len(candidate) > 30 or any(c.isspace() for c in candidate):
        raise ValueError(f"'{indicator}' is not a known macro alias or a valid FRED series ID")
    return candidate


def request_observations(
    series_id: str,
    *,
    observation_start: str,
    observation_end: str,
    api_key: str,
    timeout_seconds: float = DEFAULT_TIMEOUT_SECONDS,
) -> list[dict]:
    """``/series/observations`` 원본 응답의 observations 리스트.

    ``observation_end`` 를 분석 기준일로 고정해 룩어헤드를 API 단에서 차단한다
    (tradingagents fred.py 와 동일한 방어).
    """
    endpoint = "/series/observations"
    try:
        response = requests.get(
            f"{FRED_API_BASE}{endpoint}",
            params={
                "series_id": series_id,
                "observation_start": observation_start,
                "observation_end": observation_end,
                "sort_order": "asc",
                "api_key": api_key,
                "file_type": "json",
            },
            timeout=timeout_seconds,
        )
    except requests.RequestException as exc:
        # requests 예외에는 query string 전체가 들어갈 수 있으므로 원문을 넘기지 않는다.
        raise FredRequestError(
            f"FRED request failed at {endpoint}: {type(exc).__name__}"
        ) from None
    # FRED 는 알 수 없는 시리즈/잘못된 파라미터에 400 + JSON error_message 를 준다.
    if response.status_code == 400:
        try:
            message = response.json().get("error_message", response.text)
        except ValueError:
            message = response.text
        raise ValueError(f"FRED request failed: {_redact_api_key(message, api_key)}")
    try:
        response.raise_for_status()
        return (response.json() or {}).get("observations") or []
    except requests.RequestException as exc:
        raise FredRequestError(
            f"FRED response decode failed at {endpoint}: {type(exc).__name__}"
        ) from None


def fetch_fred_series(
    indicator: str,
    *,
    observation_start: str,
    observation_end: str,
    timeout_seconds: float = DEFAULT_TIMEOUT_SECONDS,
    api_key: str | None = None,
) -> FredSeries:
    """한 시리즈를 ``(yyyy-mm-dd, float)`` 오름차순 시퀀스로 가져온다. 절대 raise 하지 않는다."""
    try:
        series_id = resolve_series_id(indicator)
    except ValueError as exc:
        return FredSeries(alias=str(indicator), series_id=str(indicator), error=str(exc))

    key = api_key or fred_api_key()
    if not key:
        return FredSeries(
            alias=str(indicator),
            series_id=series_id,
            error=f"{FRED_API_KEY_ENV} not set",
        )

    try:
        observations = request_observations(
            series_id,
            observation_start=observation_start,
            observation_end=observation_end,
            api_key=key,
            timeout_seconds=timeout_seconds,
        )
    except Exception as exc:  # noqa: BLE001 — 소스 하나가 죽어도 나머지로 계속 간다
        logger.warning("FRED %s fetch failed: %s", series_id, exc)
        return FredSeries(
            alias=str(indicator),
            series_id=series_id,
            error=f"{type(exc).__name__}",
        )

    points: list[tuple[str, float]] = []
    for observation in observations:
        raw_value = observation.get("value")
        # FRED 는 결측을 "." 으로 표기한다.
        if raw_value in (".", None, ""):
            continue
        try:
            value = float(raw_value)
        except (TypeError, ValueError):
            continue
        observation_date = str(observation.get("date") or "").strip()
        if not observation_date:
            continue
        # 룩어헤드 2차 방어: 응답이 기준일을 넘어가면(캐시/프록시 이상) 여기서 잘라낸다.
        if observation_end and observation_date > observation_end:
            continue
        points.append((observation_date, value))

    if not points:
        return FredSeries(
            alias=str(indicator),
            series_id=series_id,
            error="no observations in window",
        )
    points.sort(key=lambda item: item[0])
    return FredSeries(alias=str(indicator), series_id=series_id, points=tuple(points))


def fetch_fred_series_map(
    indicators: Sequence[str] | Iterable[str],
    *,
    observation_start: str,
    observation_end: str,
    timeout_seconds: float = DEFAULT_TIMEOUT_SECONDS,
    max_workers: int = DEFAULT_MAX_WORKERS,
    api_key: str | None = None,
) -> dict[str, FredSeries]:
    """여러 별칭을 동시에 가져와 ``{별칭: FredSeries}`` 로 돌려준다. 절대 raise 하지 않는다."""
    aliases = [str(name) for name in indicators]
    if not aliases:
        return {}

    key = api_key or fred_api_key()
    if not key:
        # 키가 없으면 요청 자체가 무의미하므로 스레드도 띄우지 않는다.
        return {
            alias: FredSeries(
                alias=alias,
                series_id=_safe_series_id(alias),
                error=f"{FRED_API_KEY_ENV} not set",
            )
            for alias in aliases
        }

    workers = max(1, min(max_workers, len(aliases)))
    with ThreadPoolExecutor(max_workers=workers) as executor:
        futures = {
            alias: executor.submit(
                fetch_fred_series,
                alias,
                observation_start=observation_start,
                observation_end=observation_end,
                timeout_seconds=timeout_seconds,
                api_key=key,
            )
            for alias in aliases
        }
        results: dict[str, FredSeries] = {}
        for alias, future in futures.items():
            try:
                results[alias] = future.result()
            except Exception as exc:  # noqa: BLE001 — 방어적: fetch_fred_series 는 이미 삼킨다
                results[alias] = FredSeries(
                    alias=alias,
                    series_id=_safe_series_id(alias),
                    error=f"{type(exc).__name__}",
                )
    return results


def _safe_series_id(indicator: str) -> str:
    try:
        return resolve_series_id(indicator)
    except ValueError:
        return str(indicator)
