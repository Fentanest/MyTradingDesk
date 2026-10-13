"""미국 매크로 → 국장 파급 계량 블록.

news_analyst 프롬프트가 "미장 매크로가 국장에 어떻게 반영됐는지 과거 데이터로부터
추론하라"고 지시하려면, LLM 에게 눈대중을 시킬 게 아니라 **코드가 같은 날짜축으로
정렬하고 상관·베타·민감도까지 계산해서** 넘겨야 한다. 이 어댑터가 그 계산을 맡는다.

수집 소스(각각 독립적으로 실패 가능하며, 일부만 살아도 나머지로 계속 간다):

- 미국 매크로: FRED (``us_macro_fred``) — UST10Y(DGS10), DXY(DTWEXBGS), VIX(VIXCLS),
  10y-2y 스프레드(T10Y2Y) 는 일별, 정책금리(FEDFUNDS)·CPI·Core PCE 는 월별.
- 국장 지수: 정본 index candle-store ``001``(KOSPI) / ``301``(KOSDAQ) 일별 종가.
- 원/달러·국고채 10년: 한국은행 ECOS StatisticSearch (731Y001/D/0000001,
  817Y002/D/010210000) 일별.

설계 판단 두 가지를 코드에 명시해 둔다.

1. **월별 시리즈는 상관/베타에 섞지 않는다.** CPI·Core PCE·정책금리를 일별 축에
   forward-fill 하면 대부분의 날이 변화율 0 이 되어 상관계수가 인위적으로 0 쪽으로
   눌리고 베타는 발산한다. 따라서 월별은 (4) 수준(level) 참고 섹션에만 싣고,
   상관/베타는 **일별 시리즈만** 쓴다.
2. **미국 변수는 국장 기준 1거래일 시차를 준다.** 국장 t일 세션(09:00~15:30 KST)은
   t일 미국 세션(t+1일 05:00 KST 마감) 결과를 알 수 없다. 동시점 정렬은 전달 경로를
   거꾸로 세우므로, 미국 델타를 ``us_lag_days`` 만큼 shift 해서 "국장 t일 세션이
   반영할 수 있었던 직전 미국 세션의 변화"와 맞춘다.
"""

from __future__ import annotations

import logging
import os
from collections import OrderedDict
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from datetime import datetime, timedelta
from threading import Lock
from time import monotonic
from typing import Callable, Sequence

import numpy as np
import pandas as pd
import requests

from . import us_macro_fred
from .candle_store import CandleStoreError, ContextCandleStore
from .kr_policy import BOK_ECOS_API_KEY_ENV, BOK_ECOS_BASE_URL
from .kr_web_common import fetch_json

logger = logging.getLogger(__name__)


# --- 시리즈 정의 -------------------------------------------------------------

# 일별 미국 매크로: 표시 이름 -> FRED 별칭(us_macro_fred.MACRO_SERIES 기준)
US_DAILY_SERIES: dict[str, str] = {
    "UST10Y": "10y_treasury",
    "DXY": "dollar_index",
    "VIX": "vix",
    "UST10Y2Y": "yield_curve",
}

# 월별 미국 매크로: 수준/YoY 참고용 (상관·베타 계산에는 쓰지 않는다 — 모듈 독스트링 1 참고)
US_MONTHLY_SERIES: dict[str, str] = {
    "FEDFUNDS": "fed_funds",
    "CPI": "cpi",
    "CORE_PCE": "core_pce",
}

# 국장 지수: 표시 이름 -> candle-store provider 심볼
KR_INDEX_SYMBOLS: dict[str, str] = {
    "KOSPI": "^KS11",
    "KOSDAQ": "^KQ11",
}

# ECOS StatisticSearch: 표시 이름 -> (통계표코드, 주기, 항목코드)
ECOS_DAILY_SERIES: dict[str, tuple[str, str, str]] = {
    "USDKRW": ("731Y001", "D", "0000001"),   # 원/미국달러(매매기준율)
    "KTB10Y": ("817Y002", "D", "010210000"),  # 국고채(10년)
}

# 표에 싣는 열 순서(계약된 렌더 형태).
TABLE_COLUMNS: tuple[str, ...] = (
    "KOSPI",
    "KOSDAQ",
    "USDKRW",
    "KTB10Y",
    "UST10Y",
    "DXY",
    "VIX",
)

# 일간 변화를 % 로 보는 시리즈(가격/지수/환율). 나머지 금리 시리즈는 %p 차분.
PCT_DELTA_SERIES: frozenset[str] = frozenset({"KOSPI", "KOSDAQ", "USDKRW", "DXY", "VIX"})
DIFF_DELTA_SERIES: frozenset[str] = frozenset({"UST10Y", "KTB10Y", "UST10Y2Y"})

# 국장 세션이 알 수 없는 미국 변수(모듈 독스트링 2 의 시차 대상).
US_LAGGED_SERIES: frozenset[str] = frozenset({"UST10Y", "DXY", "VIX", "UST10Y2Y"})

# (y ~ x) 회귀 쌍. x 가 설명변수(미국/환율 충격), y 가 피설명변수(국장 반응).
STAT_PAIRS: tuple[tuple[str, str], ...] = (
    ("KOSPI", "UST10Y"),
    ("KOSPI", "DXY"),
    ("KOSPI", "VIX"),
    ("KOSDAQ", "UST10Y"),
    ("KOSDAQ", "DXY"),
    ("KOSDAQ", "VIX"),
    ("USDKRW", "DXY"),
    ("KOSPI", "USDKRW"),
    ("KOSDAQ", "USDKRW"),
    ("KTB10Y", "UST10Y"),
)

# 표본이 이보다 적으면 통계를 내지 않고 '표본 부족'으로 표기한다.
MIN_STAT_SAMPLES = 20

# 미국 델타를 국장 거래일 축에 붙일 때 허용하는 최대 공백(연휴 대비).
US_ALIGN_TOLERANCE_DAYS = 5

# 월별 시리즈 YoY 를 내려면 13개월 이상이 필요하므로 창을 더 넓게 잡는다.
MONTHLY_EXTRA_DAYS = 420

DEFAULT_LOOK_BACK_DAYS = 365
DEFAULT_ROLLING_WINDOW = 60
DEFAULT_MAX_TABLE_ROWS = 20
DEFAULT_TIMEOUT_SECONDS = 20.0
DEFAULT_US_LAG_DAYS = 1

UNAVAILABLE_PREFIX = "<US-KR macro linkage unavailable"


@dataclass
class SeriesBundle:
    """한 소스가 돌려주는 시계열 묶음. 실패 사유는 ``missing`` 에 문자열로 담는다."""

    daily: dict[str, list[tuple[str, float]]] = field(default_factory=dict)
    monthly: dict[str, list[tuple[str, float]]] = field(default_factory=dict)
    missing: list[str] = field(default_factory=list)


FetchFn = Callable[..., SeriesBundle]


class EcosRequestError(RuntimeError):
    """ECOS 요청 실패를 키가 포함된 URL 없이 표현한다."""


# --- 수집 --------------------------------------------------------------------


def _request_ecos_payload(
    url: str,
    *,
    series_name: str,
    timeout_seconds: float,
) -> object:
    try:
        return fetch_json(url, timeout=timeout_seconds)
    except requests.RequestException as exc:
        # ECOS 키는 URL path에 있으므로 requests 예외 원문을 상위로 전달하지 않는다.
        raise EcosRequestError(
            f"ECOS request failed for {series_name}: {type(exc).__name__}"
        ) from None


def fetch_us_macro_daily(
    *,
    analysis_date: str,
    start_date: str,
    timeout_seconds: float = DEFAULT_TIMEOUT_SECONDS,
) -> SeriesBundle:
    """FRED 일별 + 월별 매크로. 절대 raise 하지 않는다."""
    bundle = SeriesBundle()

    daily_map = us_macro_fred.fetch_fred_series_map(
        list(US_DAILY_SERIES.values()),
        observation_start=start_date,
        observation_end=analysis_date,
        timeout_seconds=timeout_seconds,
    )
    for name, alias in US_DAILY_SERIES.items():
        series = daily_map.get(alias)
        if series is not None and series.ok:
            bundle.daily[name] = list(series.points)
        else:
            reason = series.error if series is not None else "not fetched"
            bundle.missing.append(f"{name}(FRED {alias}): {reason}")

    monthly_start = _shift_date(analysis_date, -(_window_days(start_date, analysis_date) + MONTHLY_EXTRA_DAYS))
    monthly_map = us_macro_fred.fetch_fred_series_map(
        list(US_MONTHLY_SERIES.values()),
        observation_start=monthly_start,
        observation_end=analysis_date,
        timeout_seconds=timeout_seconds,
    )
    for name, alias in US_MONTHLY_SERIES.items():
        series = monthly_map.get(alias)
        if series is not None and series.ok:
            bundle.monthly[name] = list(series.points)
        else:
            reason = series.error if series is not None else "not fetched"
            bundle.missing.append(f"{name}(FRED {alias}, 월별): {reason}")

    return bundle


def fetch_kr_index_daily(
    *,
    analysis_date: str,
    start_date: str,
    timeout_seconds: float = DEFAULT_TIMEOUT_SECONDS,
) -> SeriesBundle:
    """코어 캐시에서 KOSPI/KOSDAQ 일별 종가를 읽는다. 절대 raise 하지 않는다."""
    bundle = SeriesBundle()
    store = ContextCandleStore(timeout_seconds=timeout_seconds)
    for name, symbol in KR_INDEX_SYMBOLS.items():
        try:
            history = store.read_daily(symbol, start_date, analysis_date)
        except CandleStoreError as exc:
            logger.warning("candle-store %s history failed: %s", symbol, exc)
            bundle.missing.append(f"{name}({symbol}, core history-cache): {exc}")
            continue
        points = _history_close_points(history, analysis_date=analysis_date)
        if points:
            bundle.daily[name] = points
        else:
            bundle.missing.append(f"{name}({symbol}): no rows")
    return bundle


def fetch_kr_rates_daily(
    *,
    analysis_date: str,
    start_date: str,
    timeout_seconds: float = DEFAULT_TIMEOUT_SECONDS,
) -> SeriesBundle:
    """ECOS StatisticSearch 로 원/달러·국고채 10년 일별. 절대 raise 하지 않는다."""
    bundle = SeriesBundle()
    api_key = os.getenv(BOK_ECOS_API_KEY_ENV, "").strip()
    if not api_key:
        for name in ECOS_DAILY_SERIES:
            bundle.missing.append(f"{name}(ECOS): {BOK_ECOS_API_KEY_ENV} not set")
        return bundle

    start_compact = start_date.replace("-", "")
    end_compact = analysis_date.replace("-", "")
    # 일별 시리즈라 창 길이보다 조금 넉넉히 요청한다(ECOS 는 행 수를 URL 로 받는다).
    row_count = max(10, min(_window_days(start_date, analysis_date) + 30, 5000))

    for name, (stat_code, cycle, item_code) in ECOS_DAILY_SERIES.items():
        url = (
            f"{BOK_ECOS_BASE_URL}/StatisticSearch/{api_key}/json/kr/1/{row_count}/"
            f"{stat_code}/{cycle}/{start_compact}/{end_compact}/{item_code}"
        )
        try:
            payload = _request_ecos_payload(
                url,
                series_name=name,
                timeout_seconds=timeout_seconds,
            )
        except Exception as exc:  # noqa: BLE001
            logger.warning("ECOS %s fetch failed: %s", name, exc)
            bundle.missing.append(f"{name}(ECOS {stat_code}): {type(exc).__name__}")
            continue
        points, error = _parse_ecos_rows(payload, analysis_date=analysis_date)
        if points:
            bundle.daily[name] = points
        else:
            bundle.missing.append(f"{name}(ECOS {stat_code}): {error}")
    return bundle


def _parse_ecos_rows(payload: object, *, analysis_date: str) -> tuple[list[tuple[str, float]], str]:
    if not isinstance(payload, dict):
        return [], "unexpected payload"
    result = payload.get("RESULT")
    if isinstance(result, dict) and result.get("CODE"):
        return [], f"{result.get('CODE')} {result.get('MESSAGE', '')}".strip()
    rows = (payload.get("StatisticSearch") or {}).get("row") or []
    points: list[tuple[str, float]] = []
    for row in rows:
        raw_time = str((row or {}).get("TIME") or "").strip()
        raw_value = (row or {}).get("DATA_VALUE")
        if len(raw_time) != 8 or not raw_time.isdigit():
            continue
        try:
            value = float(raw_value)
        except (TypeError, ValueError):
            continue
        observation_date = f"{raw_time[:4]}-{raw_time[4:6]}-{raw_time[6:]}"
        # 룩어헤드 2차 방어.
        if observation_date > analysis_date:
            continue
        points.append((observation_date, value))
    if not points:
        return [], "no rows"
    points.sort(key=lambda item: item[0])
    return points, ""


def _history_close_points(history: object, *, analysis_date: str) -> list[tuple[str, float]]:
    if not isinstance(history, pd.DataFrame) or history.empty or "Close" not in history.columns:
        return []
    closes = history["Close"].dropna()
    index = pd.to_datetime(closes.index)
    try:
        if getattr(index, "tz", None) is not None:
            index = index.tz_localize(None)
    except (AttributeError, TypeError):  # pragma: no cover — 방어적
        pass
    closes = pd.Series(closes.to_numpy(dtype="float64"), index=pd.DatetimeIndex(index).normalize())
    closes = closes[~closes.index.duplicated(keep="last")].sort_index()
    limit = pd.Timestamp(analysis_date)
    closes = closes[closes.index <= limit]
    return [(stamp.strftime("%Y-%m-%d"), float(value)) for stamp, value in closes.items()]


# --- 정렬 --------------------------------------------------------------------


def _to_pandas_series(points: Sequence[tuple[str, float]]) -> pd.Series:
    if not points:
        return pd.Series(dtype="float64", index=pd.DatetimeIndex([]))
    index = pd.DatetimeIndex(pd.to_datetime([str(day) for day, _ in points])).normalize()
    series = pd.Series([float(value) for _, value in points], index=index, dtype="float64")
    series = series[~series.index.duplicated(keep="last")].sort_index()
    return series.dropna()


def _clip_window(series: pd.Series, *, start: pd.Timestamp, end: pd.Timestamp) -> pd.Series:
    if series.empty:
        return series
    return series[(series.index >= start) & (series.index <= end)]


def _reference_axis(series_map: dict[str, pd.Series]) -> pd.DatetimeIndex:
    """국장 거래일 축. KOSPI > KOSDAQ > USDKRW > 전체 합집합 순으로 고른다."""
    for name in ("KOSPI", "KOSDAQ", "USDKRW"):
        series = series_map.get(name)
        if series is not None and not series.empty:
            return pd.DatetimeIndex(series.index)
    union = pd.DatetimeIndex([])
    for series in series_map.values():
        if not series.empty:
            union = union.union(series.index)
    return pd.DatetimeIndex(union)


def _delta_series(series: pd.Series, name: str) -> pd.Series:
    """일간 변화. 지수/환율은 %, 금리는 %p."""
    if series.empty or len(series) < 2:
        return pd.Series(dtype="float64", index=pd.DatetimeIndex([]))
    if name in PCT_DELTA_SERIES:
        return (series.pct_change(fill_method=None) * 100.0).dropna()
    return series.diff().dropna()


def _build_delta_frame(
    series_map: dict[str, pd.Series],
    *,
    axis: pd.DatetimeIndex,
    us_lag_days: int,
) -> pd.DataFrame:
    """국장 거래일 축 위의 델타 프레임.

    미국 시리즈는 ``us_lag_days`` 만큼 shift 한 뒤 tolerance 있는 ffill 로 붙인다.
    (국장 t일이 참조할 수 있는 '직전 미국 세션'의 변화만 들어가도록.)
    국내 시리즈는 정확 일치로만 붙여 없는 날의 변화를 만들어내지 않는다.
    """
    if len(axis) == 0:
        return pd.DataFrame(index=pd.DatetimeIndex([]))
    columns: dict[str, pd.Series] = {}
    tolerance = pd.Timedelta(days=US_ALIGN_TOLERANCE_DAYS)
    for name, series in series_map.items():
        delta = _delta_series(series, name)
        if delta.empty:
            continue
        if name in US_LAGGED_SERIES and us_lag_days > 0:
            delta = delta.shift(us_lag_days).dropna()
        if delta.empty:
            continue
        if name in US_LAGGED_SERIES:
            aligned = delta.reindex(axis, method="ffill", tolerance=tolerance)
        else:
            aligned = delta.reindex(axis)
        columns[name] = aligned
    if not columns:
        return pd.DataFrame(index=axis)
    return pd.DataFrame(columns, index=axis)


# --- 통계 --------------------------------------------------------------------


def _ols_beta(x: np.ndarray, y: np.ndarray) -> float:
    """y = a + b·x 의 기울기 b. 분산이 0 이거나 표본이 부족하면 NaN."""
    if x.size < 2 or y.size != x.size:
        return float("nan")
    variance = float(np.var(x, ddof=1))
    if not np.isfinite(variance) or variance <= 0.0:
        return float("nan")
    covariance = float(np.cov(x, y, ddof=1)[0, 1])
    if not np.isfinite(covariance):
        return float("nan")
    return covariance / variance


@dataclass
class PairStat:
    y: str
    x: str
    n_full: int = 0
    n_recent: int = 0
    corr_full: float = float("nan")
    corr_recent: float = float("nan")
    beta_full: float = float("nan")
    beta_recent: float = float("nan")
    rolling_min: float = float("nan")
    rolling_max: float = float("nan")
    insufficient: bool = True


def compute_pair_stat(
    frame: pd.DataFrame,
    *,
    y: str,
    x: str,
    rolling_window: int,
    min_samples: int = MIN_STAT_SAMPLES,
) -> PairStat:
    """한 쌍의 상관·베타. 결측은 쌍별(pairwise) 제외."""
    stat = PairStat(y=y, x=x)
    if y not in frame.columns or x not in frame.columns:
        return stat
    joined = frame[[y, x]].replace([np.inf, -np.inf], np.nan).dropna()
    stat.n_full = int(len(joined))
    if stat.n_full < min_samples:
        # 통계는 내지 않지만 확보된 표본 수는 그대로 보여준다. 0 으로 남기면
        # 프롬프트가 "관측이 아예 없다"로 읽는다.
        stat.n_recent = int(min(len(joined), max(2, int(rolling_window))))
        return stat

    stat.insufficient = False
    y_full = joined[y].to_numpy(dtype="float64")
    x_full = joined[x].to_numpy(dtype="float64")
    stat.corr_full = float(joined[y].corr(joined[x]))
    stat.beta_full = _ols_beta(x_full, y_full)

    window = max(2, int(rolling_window))
    recent = joined.tail(window)
    stat.n_recent = int(len(recent))
    if stat.n_recent >= min_samples:
        stat.corr_recent = float(recent[y].corr(recent[x]))
        stat.beta_recent = _ols_beta(
            recent[x].to_numpy(dtype="float64"),
            recent[y].to_numpy(dtype="float64"),
        )

    # 창 자체가 최소 표본에 못 미치면 롤링 범위도 내지 않는다. 숨긴 통계와 같은
    # 창으로 계산한 범위를 찍으면 헤더의 "n < 20 이면 통계 없음" 진술과 어긋난다.
    if window >= min_samples:
        rolling = (
            joined[y].rolling(window).corr(joined[x]).replace([np.inf, -np.inf], np.nan).dropna()
        )
        if not rolling.empty:
            stat.rolling_min = float(rolling.min())
            stat.rolling_max = float(rolling.max())
    return stat


@dataclass
class WindowChange:
    name: str
    first_date: str
    last_date: str
    first_value: float
    last_value: float
    change: float
    change_pct: float
    count: int


def compute_window_change(name: str, series: pd.Series) -> WindowChange | None:
    if series.empty:
        return None
    first_stamp, last_stamp = series.index[0], series.index[-1]
    first_value, last_value = float(series.iloc[0]), float(series.iloc[-1])
    change = last_value - first_value
    change_pct = (change / first_value * 100.0) if first_value else float("nan")
    return WindowChange(
        name=name,
        first_date=first_stamp.strftime("%Y-%m-%d"),
        last_date=last_stamp.strftime("%Y-%m-%d"),
        first_value=first_value,
        last_value=last_value,
        change=change,
        change_pct=change_pct,
        count=int(len(series)),
    )


# --- 렌더 --------------------------------------------------------------------


def _delta_unit(name: str) -> str:
    return "%" if name in PCT_DELTA_SERIES else "%p"


def _coerce(value: float, digits: int) -> float | None:
    """표시 가능한 실수로 정규화. 반올림하면 0 이 되는 값은 부호를 떼어 '-0.00' 을 막는다."""
    if value is None:
        return None
    try:
        number = float(value)
    except (TypeError, ValueError):
        return None
    if not np.isfinite(number):
        return None
    return 0.0 if abs(number) < 0.5 * (10.0**-digits) else number


def _fmt(value: float, digits: int = 2) -> str:
    number = _coerce(value, digits)
    return "-" if number is None else f"{number:,.{digits}f}"


def _fmt_signed(value: float, digits: int = 2) -> str:
    number = _coerce(value, digits)
    return "-" if number is None else f"{number:+,.{digits}f}"


def _level_digits(name: str) -> int:
    return 3 if name in DIFF_DELTA_SERIES else 2


def _render_table_section(
    series_map: dict[str, pd.Series],
    *,
    axis: pd.DatetimeIndex,
    max_table_rows: int,
) -> list[str]:
    present = [name for name in TABLE_COLUMNS if name in series_map and not series_map[name].empty]
    if not present or len(axis) == 0:
        return ["### 1. 정렬된 시계열", "", "표본이 없어 시계열 표를 생략한다.", ""]

    combined = pd.DataFrame({name: series_map[name] for name in present}).sort_index()
    # 축에만 있는 날짜(다른 시리즈의 거래일)도 직전값으로 채운 뒤 축으로 자른다.
    combined = combined.reindex(combined.index.union(axis)).ffill().reindex(axis)
    shown = combined.tail(max(1, int(max_table_rows)))

    lines = [
        f"### 1. 정렬된 시계열 (국장 거래일 축, 최근 {len(shown)}행 / 창 내 {len(combined)}행)",
        "",
        "_해당 날짜에 관측이 없는 시리즈(미 휴장 등)는 직전 관측값으로 채운 수준(level)이다. "
        "상관·베타는 이 채움값이 아니라 원본 관측 기준 변화량으로 계산한다._",
        "",
        "| 날짜 | " + " | ".join(present) + " |",
        "| --- | " + " | ".join("---" for _ in present) + " |",
    ]
    for stamp, row in shown.iterrows():
        cells = [_fmt(row[name], _level_digits(name)) for name in present]
        lines.append(f"| {stamp.strftime('%Y-%m-%d')} | " + " | ".join(cells) + " |")
    lines.append("")
    return lines


def _render_stats_section(stats: Sequence[PairStat], *, rolling_window: int) -> list[str]:
    lines = [
        f"### 2. 민감도 통계 (y ~ x OLS, 롤링 창 {rolling_window} 거래일)",
        "",
        f"_베타는 x 가 1단위 움직일 때 y 의 변화. 금리(%p) 베타는 **+1.00%p(=100bp)** 기준이므로 "
        f"통상적인 하루 변동 10bp 로 환산하려면 10 으로 나눈다. 표본 n < {MIN_STAT_SAMPLES} 이면 통계를 내지 않는다._",
        "",
        "| 쌍 (y ~ x) | 롤링상관(최근) | 롤링상관 범위 | 전체상관 | 베타(최근) | 베타(전체) | 베타 단위 | n(최근/전체) |",
        "| --- | --- | --- | --- | --- | --- | --- | --- |",
    ]
    rendered = 0
    for stat in stats:
        label = f"Δ{stat.y} ~ Δ{stat.x}"
        unit = f"{_delta_unit(stat.y)}/{_delta_unit(stat.x)}"
        if stat.insufficient:
            lines.append(
                f"| {label} | 표본 부족 | - | - | - | - | {unit} | {stat.n_recent}/{stat.n_full} |"
            )
            rendered += 1
            continue
        if np.isfinite(stat.rolling_min) and np.isfinite(stat.rolling_max):
            rolling_range = f"{_fmt_signed(stat.rolling_min, 3)} ~ {_fmt_signed(stat.rolling_max, 3)}"
        else:
            rolling_range = "-"
        lines.append(
            f"| {label} | {_fmt_signed(stat.corr_recent, 3)} | {rolling_range} | "
            f"{_fmt_signed(stat.corr_full, 3)} | {_fmt_signed(stat.beta_recent, 3)} | "
            f"{_fmt_signed(stat.beta_full, 3)} | {unit} | {stat.n_recent}/{stat.n_full} |"
        )
        rendered += 1
    if not rendered:
        lines.append("| (계산 가능한 쌍 없음) | - | - | - | - | - | - | 0/0 |")
    lines.append("")
    return lines


def _render_change_section(changes: Sequence[WindowChange]) -> list[str]:
    lines = [
        "### 3. 창 전체 변화 요약",
        "",
        "| 시리즈 | 시작 | 최근 | 변화 | 변화율 | 관측수 |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    if not changes:
        lines.append("| (없음) | - | - | - | - | 0 |")
    for change in changes:
        digits = _level_digits(change.name)
        unit = "%p" if change.name in DIFF_DELTA_SERIES else ""
        lines.append(
            f"| {change.name} | {_fmt(change.first_value, digits)} ({change.first_date}) | "
            f"{_fmt(change.last_value, digits)} ({change.last_date}) | "
            f"{_fmt_signed(change.change, digits)}{unit} | {_fmt_signed(change.change_pct, 2)}% | "
            f"{change.count} |"
        )
    lines.append("")
    return lines


def _stale_notes(
    series_map: dict[str, pd.Series],
    *,
    available: Sequence[str],
    axis: pd.DatetimeIndex,
) -> list[str]:
    """축 마지막 날짜보다 뒤처진 시리즈를 '이름 마지막관측일(-N일)' 로 나열한다."""
    if len(axis) == 0:
        return []
    axis_end = axis[-1]
    notes: list[str] = []
    for name in available:
        series = series_map.get(name)
        if series is None or series.empty:
            continue
        last_stamp = series.index[-1]
        if last_stamp < axis_end:
            notes.append(f"{name} {last_stamp.strftime('%Y-%m-%d')}(-{(axis_end - last_stamp).days}일)")
    return notes


def _render_monthly_section(monthly: dict[str, list[tuple[str, float]]]) -> list[str]:
    lines = [
        "### 4. 월별 미국 매크로 (수준 참고 — 일별 상관/베타 계산에는 쓰지 않음)",
        "",
    ]
    rendered = 0
    for name in US_MONTHLY_SERIES:
        points = monthly.get(name) or []
        if not points:
            continue
        last_date, last_value = points[-1]
        parts = [f"- {name}: {_fmt(last_value, 3)} ({last_date})"]
        if len(points) >= 13:
            year_ago = points[-13][1]
            if year_ago:
                parts.append(f"YoY {_fmt_signed((last_value / year_ago - 1.0) * 100.0, 2)}%")
        first_date, first_value = points[0]
        parts.append(f"창 시작 {_fmt(first_value, 3)} ({first_date}), 변화 {_fmt_signed(last_value - first_value, 3)}")
        lines.append(" | ".join(parts))
        rendered += 1
    if not rendered:
        lines.append("- (월별 시리즈 없음)")
    lines.append("")
    return lines


# --- 진입점 ------------------------------------------------------------------


# 이 블록은 **종목 무관(market-wide)** 이다. 같은 (기준일, 창 파라미터) 면 어떤 티커를
# 빌드하든 결과가 같은데, 번들은 티커 단위로 빌드되므로 메모가 없으면 종목마다 FRED 6 +
# yfinance 2 + ECOS 2 = 10 요청이 반복된다. 유니버스 스캔(@ALL/@KR 수천 종목)에서는 그대로
# 레이트리밋에 걸린다. 결과 문자열만 캐시하고, 실패 결과는 캐시하지 않는다(다음 빌드에서 재시도).
_MEMO_TTL_SECONDS = 900.0
_MEMO_MAX_ENTRIES = 8
_MEMO: "OrderedDict[tuple, tuple[float, str]]" = OrderedDict()
_MEMO_LOCK = Lock()


def _memo_get(key: tuple) -> str | None:
    with _MEMO_LOCK:
        hit = _MEMO.get(key)
        if hit is None:
            return None
        stored_at, value = hit
        if (monotonic() - stored_at) > _MEMO_TTL_SECONDS:
            _MEMO.pop(key, None)
            return None
        _MEMO.move_to_end(key)
        return value


def _memo_put(key: tuple, value: str) -> None:
    if value.startswith(UNAVAILABLE_PREFIX):
        return
    with _MEMO_LOCK:
        _MEMO[key] = (monotonic(), value)
        _MEMO.move_to_end(key)
        while len(_MEMO) > _MEMO_MAX_ENTRIES:
            _MEMO.popitem(last=False)


def clear_macro_linkage_memo() -> None:
    """테스트/강제 재수집용."""
    with _MEMO_LOCK:
        _MEMO.clear()


def fetch_us_kr_macro_linkage(
    *,
    analysis_date: str,
    look_back_days: int = DEFAULT_LOOK_BACK_DAYS,
    rolling_window: int = DEFAULT_ROLLING_WINDOW,
    max_table_rows: int = DEFAULT_MAX_TABLE_ROWS,
    timeout_seconds: float = DEFAULT_TIMEOUT_SECONDS,
    us_lag_days: int = DEFAULT_US_LAG_DAYS,
    fetch_us_macro_fn: FetchFn | None = None,
    fetch_kr_index_fn: FetchFn | None = None,
    fetch_kr_rates_fn: FetchFn | None = None,
) -> str:
    """미국 매크로와 국장 지표를 같은 날짜축에 정렬해 상관·베타까지 계산한 마크다운 블록.

    Args:
        analysis_date: 기준일 ``yyyy-mm-dd``. 이 날짜 **이후** 관측치는 표에도 통계에도
            들어가지 않는다(룩어헤드 차단).
        look_back_days: 소급 창 길이(달력일).
        rolling_window: 롤링 상관/베타에 쓰는 최근 거래일 수.
        max_table_rows: 시계열 표에 싣는 최대 행 수.
        timeout_seconds: 소스별 네트워크 타임아웃.
        us_lag_days: 미국 변수에 줄 거래일 시차(기본 1 = 전일 미국 세션).
        fetch_*_fn: 테스트/대체 구현 주입용. 기본값은 모듈 레벨 페처.

    Returns:
        마크다운 블록. 어떤 실패에도 예외를 던지지 않으며, 전부 실패하면
        ``<US-KR macro linkage unavailable: ...>`` 한 줄.
    """
    injected = fetch_us_macro_fn or fetch_kr_index_fn or fetch_kr_rates_fn
    memo_key = (
        analysis_date,
        look_back_days,
        rolling_window,
        max_table_rows,
        us_lag_days,
    )
    if injected is None:
        cached = _memo_get(memo_key)
        if cached is not None:
            return cached

    try:
        rendered = _render_linkage(
            analysis_date=analysis_date,
            look_back_days=look_back_days,
            rolling_window=rolling_window,
            max_table_rows=max_table_rows,
            timeout_seconds=timeout_seconds,
            us_lag_days=us_lag_days,
            fetch_us_macro_fn=fetch_us_macro_fn or fetch_us_macro_daily,
            fetch_kr_index_fn=fetch_kr_index_fn or fetch_kr_index_daily,
            fetch_kr_rates_fn=fetch_kr_rates_fn or fetch_kr_rates_daily,
        )
        if injected is None:
            _memo_put(memo_key, rendered)
        return rendered
    except Exception as exc:  # noqa: BLE001 — 번들 빌드를 막지 않는다
        logger.warning("us_kr_macro_linkage failed: %s", exc, exc_info=True)
        return f"{UNAVAILABLE_PREFIX}: {type(exc).__name__}>"


def _render_linkage(
    *,
    analysis_date: str,
    look_back_days: int,
    rolling_window: int,
    max_table_rows: int,
    timeout_seconds: float,
    us_lag_days: int,
    fetch_us_macro_fn: FetchFn,
    fetch_kr_index_fn: FetchFn,
    fetch_kr_rates_fn: FetchFn,
) -> str:
    try:
        end_stamp = datetime.strptime(str(analysis_date).strip(), "%Y-%m-%d")
    except (TypeError, ValueError):
        return f"{UNAVAILABLE_PREFIX}: invalid analysis_date '{analysis_date}'>"

    look_back = max(30, int(look_back_days))
    window = max(5, int(rolling_window))
    rows = max(1, min(int(max_table_rows), 200))
    end_date = end_stamp.strftime("%Y-%m-%d")
    start_date = (end_stamp - timedelta(days=look_back)).strftime("%Y-%m-%d")

    # 세 소스를 동시에 — 하나가 느려도 전체 지연이 최댓값으로 수렴한다.
    source_specs: tuple[tuple[str, FetchFn], ...] = (
        ("US macro (FRED)", fetch_us_macro_fn),
        ("KR index (yfinance)", fetch_kr_index_fn),
        ("KR rates/FX (ECOS)", fetch_kr_rates_fn),
    )
    bundles: list[SeriesBundle] = []
    missing: list[str] = []
    with ThreadPoolExecutor(max_workers=len(source_specs)) as executor:
        futures = {
            label: executor.submit(
                fetcher,
                analysis_date=end_date,
                start_date=start_date,
                timeout_seconds=timeout_seconds,
            )
            for label, fetcher in source_specs
        }
        for label, future in futures.items():
            try:
                bundle = future.result()
            except Exception as exc:  # noqa: BLE001 — 소스 하나의 실패로 멈추지 않는다
                logger.warning("%s source failed: %s", label, exc)
                missing.append(f"{label}: {type(exc).__name__}")
                continue
            if not isinstance(bundle, SeriesBundle):
                missing.append(f"{label}: unexpected result")
                continue
            bundles.append(bundle)
            missing.extend(bundle.missing)

    raw_daily: dict[str, list[tuple[str, float]]] = {}
    monthly: dict[str, list[tuple[str, float]]] = {}
    for bundle in bundles:
        raw_daily.update(bundle.daily)
        # 월별도 기준일 이후는 잘라낸다 — 소스가 무엇이든 룩어헤드는 여기서 한 번 더 막는다.
        for name, points in bundle.monthly.items():
            monthly[name] = [
                (day, value) for day, value in sorted(points, key=lambda item: item[0]) if day <= end_date
            ]

    start_stamp = pd.Timestamp(start_date)
    end_limit = pd.Timestamp(end_date)
    series_map: dict[str, pd.Series] = {}
    for name, points in raw_daily.items():
        # 시리즈 하나의 날짜 문자열이 깨져도 정상 수집된 나머지는 살린다.
        # 여기서 예외가 나가면 "하나가 죽어도 나머지로 계속" 계약이 이 단계에서만 깨진다.
        try:
            series = _clip_window(_to_pandas_series(points), start=start_stamp, end=end_limit)
        except Exception as exc:  # noqa: BLE001
            logger.warning("macro linkage: could not parse series %s: %s", name, exc)
            missing.append(f"{name}: unparsable ({type(exc).__name__})")
            continue
        if not series.empty:
            series_map[name] = series
        else:
            missing.append(f"{name}: no observations in window")

    if not series_map:
        reason = "; ".join(missing[:6]) if missing else "no sources returned data"
        return f"{UNAVAILABLE_PREFIX}: {reason}>"

    axis = _reference_axis(series_map)
    delta_frame = _build_delta_frame(series_map, axis=axis, us_lag_days=max(0, int(us_lag_days)))
    stats = [
        compute_pair_stat(delta_frame, y=y, x=x, rolling_window=window)
        for y, x in STAT_PAIRS
        if y in series_map and x in series_map
    ]
    changes = [
        change
        for change in (compute_window_change(name, series_map[name]) for name in TABLE_COLUMNS if name in series_map)
        if change is not None
    ]
    extra_changes = [
        change
        for change in (
            compute_window_change(name, series_map[name])
            for name in series_map
            if name not in TABLE_COLUMNS
        )
        if change is not None
    ]

    available = [name for name in TABLE_COLUMNS if name in series_map]
    available += sorted(name for name in series_map if name not in TABLE_COLUMNS)
    lag_note = (
        f"미국 변수({', '.join(sorted(US_LAGGED_SERIES))})는 {us_lag_days} 거래일 시차 적용 — "
        "국장 t일 세션은 t-1일 미국 세션 결과만 반영할 수 있다."
        if us_lag_days > 0
        else "미국 변수 시차 없음(동시점 정렬)."
    )

    lines: list[str] = [
        "## 미국 매크로 → 국장 파급 (US-KR macro linkage)",
        "",
        f"- 기준일: {end_date} (이 날짜 이후 관측치는 표·통계 어디에도 포함하지 않는다)",
        f"- 창: {start_date} ~ {end_date} (look_back_days={look_back}), 롤링 창 {window} 거래일",
        f"- 정렬: 국장 거래일 축 {len(axis)}일. {lag_note}",
        "- 일간 변화 단위: KOSPI/KOSDAQ/USDKRW/DXY/VIX = %, UST10Y/KTB10Y/UST10Y2Y = %p",
        "- 상관/베타는 일별 시리즈만 사용(월별 CPI·PCE·정책금리를 일별로 채우면 통계가 왜곡되므로 수준 참고로만 둔다).",
        f"- 결측 처리: 쌍별(pairwise) 제외. 표본 n < {MIN_STAT_SAMPLES} 이면 '표본 부족'.",
        f"- 확보 시리즈: {', '.join(available)}",
        f"- 누락 시리즈: {'; '.join(missing) if missing else '없음'}",
    ]
    # 발표 지연이 있는 시리즈(예: FRED DTWEXBGS)는 표에서 직전값으로 채워져 '횡보'처럼 보인다.
    # 그 착시를 프롬프트가 사실로 오해하지 않도록 지연 사실을 명시한다.
    stale = _stale_notes(series_map, available=available, axis=axis)
    if stale:
        lines.append(f"- 최신 관측 지연(표에서는 직전값으로 채움): {', '.join(stale)}")
    lines.append("")
    lines += _render_table_section(series_map, axis=axis, max_table_rows=rows)
    lines += _render_stats_section(stats, rolling_window=window)
    lines += _render_change_section(changes + extra_changes)
    lines += _render_monthly_section(monthly)
    return "\n".join(lines).strip()


# --- 소소한 날짜 유틸 --------------------------------------------------------


def _shift_date(day: str, days: int) -> str:
    return (datetime.strptime(str(day).strip(), "%Y-%m-%d") + timedelta(days=days)).strftime("%Y-%m-%d")


def _window_days(start_date: str, end_date: str) -> int:
    try:
        start = datetime.strptime(str(start_date).strip(), "%Y-%m-%d")
        end = datetime.strptime(str(end_date).strip(), "%Y-%m-%d")
    except (TypeError, ValueError):
        return DEFAULT_LOOK_BACK_DAYS
    return max(1, (end - start).days)
