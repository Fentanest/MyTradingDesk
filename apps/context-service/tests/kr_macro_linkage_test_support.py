"""US-KR macro linkage 테스트 공용 지원 — 네트워크 없이 결정적 시계열을 주입한다.

핵심 아이디어는 **완전 공선(collinear) 설계**다. 모든 시리즈를 UST10Y 일간 차분
``d`` 하나에서 파생시키면 상관은 정확히 ±1, OLS 베타는 파생 계수 그대로 나온다.
따라서 정렬/차분/회귀 어느 한 단계라도 틀리면 기대값이 바로 깨진다.
"""

from __future__ import annotations

from datetime import date, timedelta

from service.providers.adapters.kr_macro_linkage import SeriesBundle, fetch_us_kr_macro_linkage


ANALYSIS_DATE = "2026-07-27"

# d 에 곱해 각 시리즈를 만드는 계수(= 기대 베타의 재료).
KOSPI_COEF = 2.0
KOSDAQ_COEF = 3.0
DXY_COEF = 1.0
VIX_COEF = -4.0
USDKRW_COEF = 0.5
KTB10Y_COEF = 0.4
UST10Y2Y_COEF = 0.1


def business_days(count: int, *, end: str = ANALYSIS_DATE) -> list[str]:
    """``end`` 로 끝나는 평일 ``count`` 개(오름차순). 주말만 걸러도 테스트에는 충분하다."""
    days: list[str] = []
    cursor = date.fromisoformat(end)
    while len(days) < count:
        if cursor.weekday() < 5:
            days.append(cursor.isoformat())
        cursor -= timedelta(days=1)
    return list(reversed(days))


def driver_deltas(count: int) -> list[float]:
    """분산이 있고 단조롭지 않은 결정적 수열(UST10Y 일간 %p 차분)."""
    return [round(0.02 * (((index * 3) % 7) - 3), 6) for index in range(count)]


def _pct_levels(deltas: list[float], *, start: float, coef: float) -> list[float]:
    levels = [start]
    for delta in deltas:
        levels.append(levels[-1] * (1.0 + coef * delta / 100.0))
    return levels


def _diff_levels(deltas: list[float], *, start: float, coef: float) -> list[float]:
    levels = [start]
    for delta in deltas:
        levels.append(levels[-1] + coef * delta)
    return levels


def _points(days: list[str], values: list[float]) -> list[tuple[str, float]]:
    return list(zip(days, values))


def build_series(
    *,
    days_count: int = 120,
    end: str = ANALYSIS_DATE,
    lag_relation: bool = False,
) -> dict[str, list[tuple[str, float]]]:
    """모든 시리즈를 하나의 driver 로 만들어 돌려준다.

    ``lag_relation=True`` 면 국장 지수 수익률이 **전일** UST 차분을 따르도록 만든다
    (미국→국장 전달의 실제 방향). 이때는 ``us_lag_days=1`` 로 계산해야 베타가 복원된다.
    """
    days = business_days(days_count, end=end)
    deltas = driver_deltas(days_count - 1)

    if lag_relation:
        # 국장 t일 수익률 = 계수 × (t-1일 미국 세션 차분)
        index_drivers = [0.0] + deltas[:-1]
    else:
        index_drivers = deltas

    return {
        "UST10Y": _points(days, _diff_levels(deltas, start=4.2, coef=1.0)),
        "UST10Y2Y": _points(days, _diff_levels(deltas, start=0.5, coef=UST10Y2Y_COEF)),
        "DXY": _points(days, _pct_levels(deltas, start=100.0, coef=DXY_COEF)),
        "VIX": _points(days, _pct_levels(deltas, start=18.0, coef=VIX_COEF)),
        "KOSPI": _points(days, _pct_levels(index_drivers, start=2500.0, coef=KOSPI_COEF)),
        "KOSDAQ": _points(days, _pct_levels(index_drivers, start=800.0, coef=KOSDAQ_COEF)),
        "USDKRW": _points(days, _pct_levels(deltas, start=1400.0, coef=USDKRW_COEF)),
        "KTB10Y": _points(days, _diff_levels(deltas, start=3.0, coef=KTB10Y_COEF)),
    }


def monthly_points(count: int = 14, *, end: str = ANALYSIS_DATE) -> dict[str, list[tuple[str, float]]]:
    """월별 참고 시리즈(YoY 계산 경로까지 타도록 13개월 이상)."""
    anchor = date.fromisoformat(end).replace(day=1)
    months: list[str] = []
    cursor = anchor
    for _ in range(count):
        months.append(cursor.isoformat())
        cursor = (cursor - timedelta(days=1)).replace(day=1)
    months.reverse()
    return {
        "FEDFUNDS": [(day, 4.50 - 0.05 * index) for index, day in enumerate(months)],
        "CPI": [(day, 300.0 + 0.6 * index) for index, day in enumerate(months)],
    }


def extend_beyond(points: list[tuple[str, float]], *, days_after: int, start_from: str = ANALYSIS_DATE) -> list[tuple[str, float]]:
    """기준일 **이후** 관측치를 덧붙인다(룩어헤드 차단 검증용)."""
    extended = list(points)
    cursor = date.fromisoformat(start_from)
    added = 0
    last_value = points[-1][1] if points else 1.0
    while added < days_after:
        cursor += timedelta(days=1)
        if cursor.weekday() >= 5:
            continue
        added += 1
        last_value *= 1.05
        extended.append((cursor.isoformat(), last_value))
    return extended


def bundle_fetcher(bundle: SeriesBundle):
    """주입용 페처. 시그니처는 실제 페처와 동일한 키워드 전용 형태."""

    def _fetch(*, analysis_date: str, start_date: str, timeout_seconds: float) -> SeriesBundle:
        del analysis_date, start_date, timeout_seconds
        return bundle

    return _fetch


def raising_fetcher(exc: Exception):
    def _fetch(*, analysis_date: str, start_date: str, timeout_seconds: float) -> SeriesBundle:
        del analysis_date, start_date, timeout_seconds
        raise exc

    return _fetch


def split_bundles(
    series: dict[str, list[tuple[str, float]]],
    *,
    monthly: dict[str, list[tuple[str, float]]] | None = None,
    drop_us: bool = False,
    drop_index: bool = False,
    drop_rates: bool = False,
) -> tuple[SeriesBundle, SeriesBundle, SeriesBundle]:
    """시리즈를 실제 소스 경계(FRED / yfinance / ECOS)대로 세 묶음으로 쪼갠다."""
    us_names = ("UST10Y", "UST10Y2Y", "DXY", "VIX")
    index_names = ("KOSPI", "KOSDAQ")
    rate_names = ("USDKRW", "KTB10Y")

    us = SeriesBundle(
        daily={} if drop_us else {name: series[name] for name in us_names if name in series},
        monthly={} if drop_us else dict(monthly or {}),
        missing=[f"{name}(FRED): HTTPError" for name in us_names] if drop_us else [],
    )
    index = SeriesBundle(
        daily={} if drop_index else {name: series[name] for name in index_names if name in series},
        missing=[f"{name}(yfinance): YFRateLimitError" for name in index_names] if drop_index else [],
    )
    rates = SeriesBundle(
        daily={} if drop_rates else {name: series[name] for name in rate_names if name in series},
        missing=[f"{name}(ECOS): Timeout" for name in rate_names] if drop_rates else [],
    )
    return us, index, rates


def render_linkage(
    *,
    series: dict[str, list[tuple[str, float]]] | None = None,
    monthly: dict[str, list[tuple[str, float]]] | None = None,
    drop_us: bool = False,
    drop_index: bool = False,
    drop_rates: bool = False,
    analysis_date: str = ANALYSIS_DATE,
    rolling_window: int = 60,
    max_table_rows: int = 20,
    us_lag_days: int = 0,
) -> str:
    us, index, rates = split_bundles(
        series if series is not None else build_series(),
        monthly=monthly,
        drop_us=drop_us,
        drop_index=drop_index,
        drop_rates=drop_rates,
    )
    return fetch_us_kr_macro_linkage(
        analysis_date=analysis_date,
        rolling_window=rolling_window,
        max_table_rows=max_table_rows,
        us_lag_days=us_lag_days,
        fetch_us_macro_fn=bundle_fetcher(us),
        fetch_kr_index_fn=bundle_fetcher(index),
        fetch_kr_rates_fn=bundle_fetcher(rates),
    )


def markdown_rows(block: str) -> list[list[str]]:
    rows: list[list[str]] = []
    for line in block.splitlines():
        stripped = line.strip()
        if not stripped.startswith("|"):
            continue
        rows.append([cell.strip() for cell in stripped.strip("|").split("|")])
    return rows


def stat_rows(block: str) -> dict[str, list[str]]:
    """민감도 통계표 행을 ``{"ΔKOSPI ~ ΔUST10Y": [셀...]}`` 로."""
    return {row[0]: row for row in markdown_rows(block) if row and row[0].startswith("Δ")}


def table_header(block: str) -> list[str]:
    """정렬된 시계열 표의 열 이름(날짜 제외)."""
    for row in markdown_rows(block):
        if row and row[0] == "날짜":
            return row[1:]
    return []


def table_dates(block: str) -> list[str]:
    """정렬된 시계열 표에 실린 날짜들."""
    dates: list[str] = []
    for row in markdown_rows(block):
        head = row[0] if row else ""
        if len(head) == 10 and head[4] == "-" and head[7] == "-":
            dates.append(head)
    return dates
