from __future__ import annotations

import re
from typing import Any, Callable

import pandas as pd
import yfinance as yf

from ._clock import et_now, kst_now
from .common_yfinance import yf_retry
from .disclosure_ratios import calculate_disclosure_ratios
from .kr_official import OpenDartIncompleteReportList, is_source_outage
from .statement_history_kr_dart import get_kr_dart_dataframes
from .statement_history_us_sec import get_us_sec_dataframes

MetricResolver = Callable[[pd.DataFrame], pd.Series | None]

_SCALE_DIVISOR = 1_000_000.0
_MAX_ANNUAL_PERIODS = 5
_MAX_SEMIANNUAL_PERIODS = 10
_MAX_QUARTERLY_PERIODS = 20
_MAX_PERIODS_BY_GRANULARITY = {
    "annual": _MAX_ANNUAL_PERIODS,
    "semiannual": _MAX_SEMIANNUAL_PERIODS,
    "quarterly": _MAX_QUARTERLY_PERIODS,
}

# 성장률의 비교 대상까지 거슬러 가는 칸 수. 분기는 전년동기(4칸 전), 반기는 2칸 전,
# 연간은 1칸 전이다.
_GROWTH_LAG_BY_GRANULARITY = {"quarterly": 4, "semiannual": 2, "annual": 1}

# **계산용으로 더 읽고, 표시할 때 잘라낸다.**
#
# 종전에는 표시 개수(연 5·분기 20)만큼만 읽어서, 계열 맨 앞 구간의 성장률이 비교
# 대상을 못 찾아 통째로 비었다(실측 000660: 연간 2021 결측, 분기 2021Q3~2022Q2 4칸
# 결측). 같은 화면의 수익성 추이는 그 구간이 그려지는데 성장성만 비니, 사용자에게는
# **자료가 없는 것처럼** 보인다. 실제로는 DART 에서 7개 사업연도를 이미 받아 오고
# (statement_history_kr_dart.get_kr_dart_dataframes) 우리가 먼저 자른 것이었다.
#
# 이 파일에는 같은 종류의 선례가 이미 있다 — 반기 합성이 "분기 20개 컷 이전의 원본"을
# 써야 한다는 주석(_build_semiannual_frame 호출부). 컷을 언제 하느냐가 결과를 바꾼다.
def _fetch_periods_for(granularity: str) -> int:
    return _MAX_PERIODS_BY_GRANULARITY[granularity] + _GROWTH_LAG_BY_GRANULARITY.get(
        granularity, 1
    )


def _trim_group_to_display(group: dict[str, Any], granularity: str) -> dict[str, Any]:
    """계산용 앞 구간을 잘라 **표시 개수**로 맞춘다.

    `periods` 와 모든 계열(`rows`/`series`)을 같은 길이로 자른다 — 축과 값이 어긋나면
    그래프가 조용히 밀린다.
    """
    keep = _MAX_PERIODS_BY_GRANULARITY[granularity]
    periods = group.get("periods") or []
    if len(periods) <= keep:
        return group
    group = dict(group)
    group["periods"] = periods[-keep:]
    for key in ("rows", "series"):
        items = group.get(key)
        if not isinstance(items, list):
            continue
        trimmed = []
        for item in items:
            if isinstance(item, dict) and isinstance(item.get("values"), list):
                item = dict(item)
                item["values"] = item["values"][-keep:]
            trimmed.append(item)
        group[key] = trimmed
    return group

_STATEMENT_GROUP_SPECS: dict[str, dict[str, Any]] = {
    "income": {
        "title": "손익계산서",
        "note": "최근 기간의 손익 주요 항목을 같은 단위로 비교합니다.",
        "highlights": ("매출액", "영업이익", "순이익"),
        "rows": (
            {"label": "매출액", "candidates": ("Total Revenue", "Operating Revenue", "Revenue", "totalRevenue", "매출액", "영업수익", "수익(매출액)")},
            {"label": "매출총이익", "candidates": ("Gross Profit", "grossProfit", "매출총이익")},
            {
                "label": "영업이익",
                "candidates": ("Operating Income", "Total Operating Income As Reported", "operatingIncome", "영업이익", "영업이익(손실)"),
            },
            {"label": "EBITDA", "candidates": ("EBITDA", "Normalized EBITDA", "ebitda")},
            {"label": "EBIT", "candidates": ("EBIT", "Operating Income", "ebit", "operatingIncome", "영업이익")},
            {"label": "세전이익", "candidates": ("Pretax Income", "incomeBeforeTax", "법인세비용차감전순이익", "법인세비용차감전순이익(손실)")},
            {
                "label": "순이익",
                "candidates": (
                    "Net Income",
                    "Net Income Common Stockholders",
                    "Net Income Including Noncontrolling Interests",
                    "netIncome",
                    "당기순이익",
                    "당기순이익(손실)",
                    "연결당기순이익",
                ),
            },
            {
                "label": "이자비용",
                "candidates": ("Interest Expense", "Interest Expense Non Operating", "interestExpense", "이자비용", "금융원가"),
            },
        ),
    },
    "balance": {
        "title": "재무상태표",
        "note": "자산, 부채, 자본과 유동성 관련 굵직한 항목을 확인합니다.",
        "highlights": ("자산총계", "부채총계", "자본총계"),
        "rows": (
            {
                "label": "현금및단기투자",
                "candidates": (
                    "Cash Cash Equivalents And Short Term Investments",
                    "Cash And Cash Equivalents",
                    "cashAndShortTermInvestments",
                    "cashAndCashEquivalentsAtCarryingValue",
                    "현금및현금성자산",
                ),
            },
            {"label": "매출채권", "candidates": ("Accounts Receivable", "Receivables", "currentNetReceivables", "매출채권", "매출채권및기타채권")},
            {"label": "재고자산", "candidates": ("Inventory", "inventory", "재고자산")},
            {"label": "유동자산", "candidates": ("Current Assets", "totalCurrentAssets", "유동자산")},
            {
                "label": "비유동자산",
                "candidates": ("Total Non Current Assets", "Non Current Assets Total", "totalNonCurrentAssets", "비유동자산"),
            },
            {"label": "자산총계", "candidates": ("Total Assets", "totalAssets", "자산총계")},
            {"label": "유동부채", "candidates": ("Current Liabilities", "totalCurrentLiabilities", "유동부채")},
            {
                "label": "총차입금",
                "candidates": (
                    "Total Debt",
                    "Long Term Debt And Capital Lease Obligation",
                    "Current Debt And Capital Lease Obligation",
                    "shortLongTermDebtTotal",
                ),
            },
            {
                "label": "부채총계",
                "candidates": ("Total Liabilities Net Minority Interest", "Total Liabilities", "totalLiabilities", "부채총계"),
            },
            {
                "label": "자본총계",
                "candidates": (
                    "Stockholders Equity",
                    "Total Equity Gross Minority Interest",
                    "Common Stock Equity",
                    "totalShareholderEquity",
                    "자본총계",
                    "자본",
                ),
            },
            {"label": "운전자본", "resolver": lambda data: _subtract_series(data, "Current Assets", "Current Liabilities")},
        ),
    },
    "cashflow": {
        "title": "현금흐름표",
        "note": "영업·투자·재무 현금흐름과 잉여현금흐름을 함께 봅니다.",
        "highlights": ("영업현금흐름", "설비투자", "잉여현금흐름"),
        "rows": (
            {
                "label": "영업현금흐름",
                "candidates": ("Operating Cash Flow", "Cash Flow From Continuing Operating Activities", "operatingCashflow", "영업활동현금흐름", "영업활동으로인한현금흐름"),
            },
            {
                "label": "투자현금흐름",
                "candidates": ("Investing Cash Flow", "Cash Flow From Continuing Investing Activities", "cashflowFromInvestment", "투자활동현금흐름", "투자활동으로인한현금흐름"),
            },
            {
                "label": "재무현금흐름",
                "candidates": ("Financing Cash Flow", "Cash Flow From Continuing Financing Activities", "cashflowFromFinancing", "재무활동현금흐름", "재무활동으로인한현금흐름"),
            },
            {"label": "설비투자", "candidates": ("Capital Expenditure", "Purchase Of PPE", "capitalExpenditures", "유형자산의 취득", "유형자산의취득")},
            {"label": "잉여현금흐름", "candidates": ("Free Cash Flow", "freeCashFlow")},
            {"label": "현금증감", "candidates": ("Changes In Cash", "changeInCashAndCashEquivalents", "현금및현금성자산의순증가", "현금의증감")},
        ),
    },
}


def _filter_by_date(data: pd.DataFrame, curr_date: str | None) -> pd.DataFrame:
    if not curr_date or data.empty:
        return data
    cutoff = pd.Timestamp(curr_date)
    mask = [
        str(column).startswith("사업연도 ") or pd.to_datetime(column, errors="coerce") <= cutoff
        for column in data.columns
    ]
    return data.loc[:, mask]


def _period_sort_key(value: Any) -> tuple[int, int, int]:
    # Undated fiscal labels can coexist with confirmed dates when the closing month changes.
    if str(value).startswith("사업연도 "):
        year, *quarter = str(value).split()[1:]
        return int(year), int(quarter[0][1:]) * 3 if quarter else 12, 0
    stamp = pd.Timestamp(value)
    return (stamp.year, stamp.month, stamp.day) if not pd.isna(stamp) else (0, 0, 0)


def _sort_columns_ascending(data: pd.DataFrame) -> pd.DataFrame:
    if data.empty:
        return data
    return data.loc[:, sorted(data.columns, key=_period_sort_key)]


def _prepare_dataset(
    data: pd.DataFrame,
    *,
    curr_date: str | None,
    max_periods: int,
) -> pd.DataFrame:
    if data is None or data.empty:
        return pd.DataFrame()
    filtered = _sort_columns_ascending(_filter_by_date(data, curr_date))
    if filtered.empty:
        return filtered
    return filtered.iloc[:, -max_periods:]


def _unify_statement_columns(
    datasets: dict[str, pd.DataFrame],
    *,
    max_periods: int,
    failed_columns: set[pd.Timestamp] | None = None,
) -> tuple[dict[str, pd.DataFrame], list[Any]]:
    """Align income/balance/cashflow onto one shared, date-sorted period axis.

    Each statement can arrive with a different set of report dates. Building the
    chart x-axis from just one statement (and pairing metrics positionally with
    ``zip``) misaligns the series and combines values from different dates. We
    instead reindex every statement onto the union of their dates (capped to
    ``max_periods``), so every produced series shares the same length and the
    same date at each index.

    ``failed_columns`` (조회 실패 기간) are kept on the axis as empty cells so a
    failed report shows up as a failed cell instead of silently vanishing.
    """
    normalized: dict[str, pd.DataFrame] = {}
    timestamps: set[pd.Timestamp] = set()
    for key, frame in datasets.items():
        if frame is None or frame.empty:
            normalized[key] = pd.DataFrame()
            continue
        reframed = frame.copy()
        reframed.columns = [column if str(column).startswith("사업연도 ") else pd.Timestamp(column) for column in reframed.columns]
        normalized[key] = reframed
        timestamps.update(reframed.columns)
    if not timestamps:
        return {key: pd.DataFrame() for key in datasets}, []
    timestamps.update(failed_columns or ())
    unified = sorted(timestamps, key=_period_sort_key)[-max_periods:]
    aligned = {
        key: (frame.reindex(columns=unified) if not frame.empty else pd.DataFrame())
        for key, frame in normalized.items()
    }
    return aligned, unified


def _format_quarter_label(value: Any) -> str:
    if str(value).startswith("사업연도 "):
        return str(value)
    timestamp = pd.Timestamp(value)
    quarter = ((timestamp.month - 1) // 3) + 1
    return f"{timestamp.year}Q{quarter}"


def _format_half_label(value: Any) -> str:
    if str(value).startswith("사업연도 "):
        return str(value).replace("Q2", "H1").replace("Q4", "H2")
    timestamp = pd.Timestamp(value)
    half = 1 if timestamp.month <= 6 else 2
    return f"{timestamp.year}H{half}"


def _format_annual_label(value: Any) -> str:
    return str(value).removesuffix(" Q4") if str(value).startswith("사업연도 ") else str(pd.Timestamp(value).year)


def _coerce_numeric_series(series: pd.Series | None) -> pd.Series | None:
    if series is None:
        return None
    return pd.to_numeric(series, errors="coerce")


def _first_matching_series(
    data: pd.DataFrame,
    candidates: tuple[str, ...],
) -> tuple[pd.Series | None, str | None]:
    # 국장 DART는 연도에 따라 같은 계정의 이름이 바뀐다('수익(매출액)'→'매출액' 등).
    # 한 후보 행만 쓰면 이름이 다른 연도가 전부 NaN 이 되므로, 첫 후보를 우선하되
    # 비어 있는 기간만 뒤 후보로 채워(coalesce) 시계열을 잇는다.
    series: pd.Series | None = None
    matched: str | None = None
    for candidate in candidates:
        if candidate not in data.index:
            continue
        candidate_series = _coerce_numeric_series(data.loc[candidate])
        if candidate_series is None:
            continue
        if series is None:
            series = candidate_series
            matched = candidate
        else:
            series = series.combine_first(candidate_series)
    return series, matched


def _subtract_series(
    data: pd.DataFrame,
    left_metric: str,
    right_metric: str,
) -> pd.Series | None:
    left, _ = _first_matching_series(data, (left_metric,))
    right, _ = _first_matching_series(data, (right_metric,))
    if left is None or right is None:
        return None
    return left.subtract(right, fill_value=0)


def _resolve_metric_series(
    data: pd.DataFrame,
    spec: dict[str, Any],
) -> tuple[pd.Series | None, str | None]:
    resolver = spec.get("resolver")
    if callable(resolver):
        return _coerce_numeric_series(resolver(data)), spec.get("source_metric") or spec["label"]
    return _first_matching_series(data, spec.get("candidates", ()))


def _values_from_series(
    series: pd.Series,
    *,
    value_format: str,
    scale_divisor: float = _SCALE_DIVISOR,
) -> list[float | None]:
    values: list[float | None] = []
    for value in series.tolist():
        if value is None or pd.isna(value):
            values.append(None)
            continue
        numeric = float(value)
        if value_format == "number":
            numeric = numeric / scale_divisor
        precision = 2 if value_format == "number" else 3
        values.append(round(numeric, precision))
    return values


def _build_statement_rows(
    data: pd.DataFrame,
    specs: tuple[dict[str, Any], ...],
    *,
    unit_label: str,
) -> list[dict[str, Any]]:
    rows: list[dict[str, Any]] = []
    for spec in specs:
        series, source_metric = _resolve_metric_series(data, spec)
        if series is None:
            continue
        values = _values_from_series(series, value_format="number")
        if not any(value is not None for value in values):
            continue
        rows.append(
            {
                "label": spec["label"],
                "source_metric": source_metric,
                "values": values,
                "unit_label": unit_label,
                "value_format": "number",
            }
        )
    return rows


def _raw_values_from_series(series: pd.Series) -> list[float | None]:
    values: list[float | None] = []
    for value in series.tolist():
        if value is None or pd.isna(value):
            values.append(None)
            continue
        values.append(float(value))
    return values


def _statement_metric_map(
    data: pd.DataFrame,
    specs: tuple[dict[str, Any], ...],
) -> dict[str, list[float | None]]:
    metrics: dict[str, list[float | None]] = {}
    for spec in specs:
        series, _source_metric = _resolve_metric_series(data, spec)
        if series is None:
            continue
        values = _raw_values_from_series(series)
        if not any(value is not None for value in values):
            continue
        metrics[spec["label"]] = values
    return metrics


def _ratio_series_from_values(
    label: str,
    values: list[float | None],
    *,
    unit_label: str,
    value_format: str,
) -> dict[str, Any] | None:
    if not any(value is not None for value in values):
        return None
    rounded: list[float | None] = []
    for value in values:
        if value is None:
            rounded.append(None)
            continue
        precision = 2 if value_format != "number" else 3
        rounded.append(round(float(value), precision))
    return {
        "label": label,
        "values": rounded,
        "unit_label": unit_label,
        "value_format": value_format,
    }


def _ratio_divide(
    numerators: list[float | None],
    denominators: list[float | None],
    *,
    multiplier: float = 1.0,
    abs_denominator: bool = False,
) -> list[float | None]:
    values: list[float | None] = []
    for numerator, denominator in zip(numerators, denominators):
        if numerator is None or denominator is None:
            values.append(None)
            continue
        base = abs(denominator) if abs_denominator else denominator
        if not base:
            values.append(None)
            continue
        values.append((numerator / base) * multiplier)
    return values


def _growth_values(values: list[float | None], lag: int) -> list[float | None]:
    growth: list[float | None] = []
    for index, value in enumerate(values):
        if index < lag:
            growth.append(None)
            continue
        previous = values[index - lag]
        if value is None or previous in (None, 0):
            growth.append(None)
            continue
        growth.append(((value - previous) / abs(previous)) * 100.0)
    return growth


def _build_ratio_groups(
    metric_values: dict[str, list[float | None]],
    *,
    granularity: str,
    periods: list[str],
) -> list[dict[str, Any]]:
    if not periods:
        return []

    lag = _GROWTH_LAG_BY_GRANULARITY.get(granularity, 1)
    revenue = metric_values.get("매출액", [])
    gross_profit = metric_values.get("매출총이익", [])
    operating_income = metric_values.get("영업이익", [])
    net_income = metric_values.get("순이익", [])
    liabilities = metric_values.get("부채총계", [])
    equity = metric_values.get("자본총계", [])
    current_assets = metric_values.get("유동자산", [])
    current_liabilities = metric_values.get("유동부채", [])
    ebit = metric_values.get("EBIT", []) or metric_values.get("영업이익", [])
    interest_expense = metric_values.get("이자비용", [])

    groups: list[dict[str, Any]] = []
    profitability_series = [
        _ratio_series_from_values(
            "매출총이익률",
            _ratio_divide(gross_profit, revenue, multiplier=100.0),
            unit_label="%",
            value_format="percent",
        ),
        _ratio_series_from_values(
            "영업이익률",
            _ratio_divide(operating_income, revenue, multiplier=100.0),
            unit_label="%",
            value_format="percent",
        ),
        _ratio_series_from_values(
            "순이익률",
            _ratio_divide(net_income, revenue, multiplier=100.0),
            unit_label="%",
            value_format="percent",
        ),
    ]
    profitability_series = [series for series in profitability_series if series]
    if profitability_series:
        groups.append(
            {
                "id": f"profitability_{granularity}",
                "title": "수익성",
                "category": "profitability",
                "group_kind": "ratio",
                "granularity": granularity,
                "periods": periods,
                "series": profitability_series,
                "rows": profitability_series,
                "note": "매출 대비 이익률을 같은 기간 기준으로 비교합니다.",
            }
        )

    growth_series = [
        _ratio_series_from_values(
            "매출 성장률",
            _growth_values(revenue, lag),
            unit_label="%",
            value_format="percent",
        ),
        _ratio_series_from_values(
            "영업이익 성장률",
            _growth_values(operating_income, lag),
            unit_label="%",
            value_format="percent",
        ),
        _ratio_series_from_values(
            "순이익 성장률",
            _growth_values(net_income, lag),
            unit_label="%",
            value_format="percent",
        ),
    ]
    # 분기·반기는 위(lag)가 전년동기(YoY)이므로, 직전 기간 대비(QoQ, lag=1)도 함께 노출한다.
    if granularity in ("quarterly", "semiannual"):
        growth_series += [
            _ratio_series_from_values(
                "매출 성장률(QoQ)",
                _growth_values(revenue, 1),
                unit_label="%",
                value_format="percent",
            ),
            _ratio_series_from_values(
                "영업이익 성장률(QoQ)",
                _growth_values(operating_income, 1),
                unit_label="%",
                value_format="percent",
            ),
            _ratio_series_from_values(
                "순이익 성장률(QoQ)",
                _growth_values(net_income, 1),
                unit_label="%",
                value_format="percent",
            ),
        ]
    growth_series = [series for series in growth_series if series]
    if growth_series:
        groups.append(
            {
                "id": f"growth_{granularity}",
                "title": "성장성",
                "category": "growth",
                "group_kind": "ratio",
                "granularity": granularity,
                "periods": periods,
                "series": growth_series,
                "rows": growth_series,
                "note": "분기·반기는 전년동기 대비, 연간은 전년 대비 성장률입니다.",
            }
        )

    stability_series = [
        _ratio_series_from_values(
            "부채비율",
            _ratio_divide(liabilities, equity, multiplier=100.0),
            unit_label="%",
            value_format="percent",
        ),
        _ratio_series_from_values(
            "유동비율",
            _ratio_divide(current_assets, current_liabilities, multiplier=100.0),
            unit_label="%",
            value_format="percent",
        ),
        _ratio_series_from_values(
            "이자보상비율",
            _ratio_divide(ebit, interest_expense, multiplier=1.0, abs_denominator=True),
            unit_label="배",
            value_format="multiple",
        ),
    ]
    stability_series = [series for series in stability_series if series]
    if stability_series:
        groups.append(
            {
                "id": f"stability_{granularity}",
                "title": "안정성",
                "category": "stability",
                "group_kind": "ratio",
                "granularity": granularity,
                "periods": periods,
                "series": stability_series,
                "rows": stability_series,
                "note": "재무구조와 단기 상환여력, 이자 상환능력을 함께 보여줍니다.",
            }
        )

    return groups


def _highlight_rows(
    rows: list[dict[str, Any]],
    labels: tuple[str, ...],
) -> list[dict[str, Any]]:
    by_label = {row["label"]: row for row in rows}
    highlighted = [by_label[label] for label in labels if label in by_label]
    return [
        {
            "label": row["label"],
            "source_metric": row.get("source_metric"),
            "values": list(row["values"]),
            "unit_label": row.get("unit_label"),
            "value_format": row.get("value_format", "number"),
        }
        for row in highlighted
    ]


def _build_statement_group(
    group_id: str,
    data: pd.DataFrame,
    *,
    granularity: str,
    periods: list[str],
    unit_label: str,
) -> dict[str, Any] | None:
    spec = _STATEMENT_GROUP_SPECS[group_id]
    rows = _build_statement_rows(data, spec["rows"], unit_label=unit_label)
    if not rows:
        return None
    return {
        "id": f"{group_id}_{granularity}",
        "title": spec["title"],
        "group_kind": "statement",
        "granularity": granularity,
        "unit_label": unit_label,
        "periods": periods,
        "series": _highlight_rows(rows, spec["highlights"]),
        "rows": rows,
        "note": spec["note"],
    }


def _quarter_number(value: Any, fiscal_end_month: int = 12) -> int:
    match = re.search(r" Q([1-4])$", str(value))
    return int(match[1]) if match else ((pd.Timestamp(value).month - fiscal_end_month - 1) % 12) // 3 + 1


def _fiscal_year(value: Any, fiscal_end_month: int) -> int:
    if str(value).startswith("사업연도 "):
        return int(str(value).split()[1])
    stamp = pd.Timestamp(value)
    return stamp.year + int(stamp.month > fiscal_end_month)


def _fiscal_quarter(value: Any, fiscal_end_month: int, fiscal_quarters: dict) -> tuple[int, int]:
    label = str(value) if str(value).startswith("사업연도 ") else pd.Timestamp(value).date().isoformat()
    if label in fiscal_quarters:
        return fiscal_quarters[label]
    return _fiscal_year(value, fiscal_end_month), _quarter_number(value, fiscal_end_month)


def _build_semiannual_frame(
    data: pd.DataFrame,
    *,
    statement_kind: str,
    fiscal_end_month: int = 12,
) -> pd.DataFrame:
    if data.empty:
        return pd.DataFrame()
    quarterly = _sort_columns_ascending(data)
    columns = list(quarterly.columns)
    semiannual_columns: list[Any] = []
    semiannual_series: list[pd.Series] = []
    fiscal_quarters = data.attrs.get("fiscal_quarters", {})

    for index, column in enumerate(columns):
        year, quarter = _fiscal_quarter(column, fiscal_end_month, fiscal_quarters)
        if quarter not in (2, 4) or index == 0:
            continue
        previous_column = columns[index - 1]
        previous_year, previous_quarter = _fiscal_quarter(previous_column, fiscal_end_month, fiscal_quarters)
        if year != previous_year or previous_quarter != quarter - 1:
            continue

        current_series = _coerce_numeric_series(quarterly[column])
        previous_series = _coerce_numeric_series(quarterly[previous_column])
        if current_series is None:
            continue
        combined = (
            current_series
            if statement_kind == "balance" or previous_series is None
            else previous_series.add(current_series, fill_value=0)
        )
        semiannual_columns.append(column)
        semiannual_series.append(combined)

    if not semiannual_series:
        return pd.DataFrame()

    semiannual = pd.concat(semiannual_series, axis=1)
    semiannual.columns = semiannual_columns
    semiannual.attrs = dict(data.attrs)
    return semiannual


def _failed_columns_by_granularity(
    kr_failed: dict[str, dict[str, set[str]]],
    curr_date: str | None,
    fiscal_end_month: int = 12,
    *,
    fiscal_quarters: dict | None = None,
) -> dict[str, dict[str, set[pd.Timestamp]]]:
    """DART 조회 실패 기간을 축 날짜로. 반기는 그 반기를 이루는 분기가 실패하면 실패다.
    분석일 이후 기간(아직 올 수 없는 보고서)은 넣지 않는다."""
    cutoff = pd.Timestamp(curr_date) if curr_date else None

    def _until_cutoff(stamps) -> set[pd.Timestamp]:
        return {stamp for stamp in stamps if str(stamp).startswith("사업연도 ") or cutoff is None or stamp <= cutoff}

    def _stamp(value):
        return value if str(value).startswith("사업연도 ") else pd.Timestamp(value)

    def _half_end(stamp):
        _, quarter = _fiscal_quarter(stamp, fiscal_end_month, fiscal_quarters or {})
        if str(stamp).startswith("사업연도 "):
            return re.sub(r"Q[1-4]$", "Q2" if quarter <= 2 else "Q4", str(stamp))
        return stamp + pd.offsets.MonthEnd(3 if quarter in (1, 3) else 0)

    annual = {
        kind: _until_cutoff(_stamp(value) for value in values)
        for kind, values in kr_failed.get("annual", {}).items()
    }
    quarterly = {
        kind: _until_cutoff(_stamp(value) for value in values)
        for kind, values in kr_failed.get("quarterly", {}).items()
    }
    semiannual = {
        kind: _until_cutoff(_half_end(stamp) for stamp in stamps)
        for kind, stamps in quarterly.items()
    }
    return {"annual": annual, "semiannual": semiannual, "quarterly": quarterly}


def _mark_failed_periods(
    group: dict[str, Any],
    failed: set[pd.Timestamp],
    period_labeler: Callable[[Any], str],
) -> dict[str, Any]:
    """조회 실패 기간 라벨을 ``failed_periods`` 로 싣는다(실패가 없으면 키를 두지 않는다).
    값이 빈 칸 중 여기 있는 기간은 「조회 실패」, 나머지는 「자료 없음」이다."""
    if not failed:
        return group
    failed_labels = {period_labeler(stamp) for stamp in failed}
    marked = [period for period in group.get("periods") or [] if period in failed_labels]
    if marked:
        group = dict(group)
        group["failed_periods"] = marked
    return group


def _history_status_group(reason: str) -> dict[str, Any]:
    """시계열 밖에 원천 상태를 싣는다. 기존 소비자는 status로 조회 실패를 구분한다."""
    failed = reason != "not_yet_filed"
    return {
        "id": "fetch_failed" if failed else reason,
        "title": "재무 추이",
        "group_kind": "status",
        "status": "failed" if failed else reason,
        "reason": reason,
        "granularity": None,
        "periods": [],
        "series": [],
        "rows": [],
    }


def build_growth_change_markdown(groups: list[dict[str, Any]] | None) -> dict[str, str]:
    """statement_history_groups의 '성장성' 그룹에서 QoQ/YoY 성장률을 분리해 markdown으로 만든다.
    fundamentals 분석가의 qoq_changes/yoy_changes를 financial_statement 재탕이 아니라
    실제 계산된 성장률(매출/영업이익/순이익)로 채우는 데 쓴다."""
    qoq_lines: list[str] = []
    yoy_lines: list[str] = []
    for group in groups or []:
        if group.get("category") != "growth":
            continue
        periods = group.get("periods") or []
        failed = set(group.get("failed_periods") or [])
        for series in group.get("series") or []:
            label = str(series.get("label", ""))
            values = series.get("values") or []
            # 값과 그 값의 기간을 함께 쓴다 — 마지막 축이 비었을 때 앞 기간 값에 마지막
            # 기간 이름을 붙이면 다른 분기의 성장률이 최신 분기 것으로 둔갑한다.
            index = next((i for i in range(len(values) - 1, -1, -1) if values[i] is not None), None)
            if index is None:
                continue
            latest = values[index]
            period_label = periods[index] if index < len(periods) else ""
            line = f"- {label}: {latest:+.2f}%"
            if period_label:
                line += f" ({period_label} 기준)"
            later_failed = [period for period in periods[index + 1 :] if period in failed]
            if later_failed:
                line += f" — 이후 {', '.join(later_failed)} 조회 실패"
            badge = (group.get("source_diagnostics") or {}).get("source_badge")
            if badge:
                line += f" — {badge}"
            if "(QoQ)" in label:
                qoq_lines.append(line)
            else:
                yoy_lines.append(line)
    qoq = "### 직전 기간 대비 성장률(QoQ)\n" + "\n".join(qoq_lines) if qoq_lines else ""
    yoy = "### 전년 대비 성장률(YoY)\n" + "\n".join(yoy_lines) if yoy_lines else ""
    return {"qoq": qoq, "yoy": yoy}


def _load_sec_history(ticker, curr_date, fiscal_context=None):
    annual, quarterly = get_us_sec_dataframes(ticker, curr_date)
    diagnostics = {}
    for name, datasets in (("annual", annual), ("quarterly", quarterly)):
        attrs = datasets.get("income", pd.DataFrame()).attrs
        diagnostics[name] = {
            "canonical_source": "SEC companyfacts",
            "identity_failures": attrs.get("identity_failures", {}),
            "finnhub_as_reported": attrs.get("finnhub_as_reported", {}),
            "corrected": attrs.get("corrected", False),
            "not_yet_filed": attrs.get("not_yet_filed", False),
        }
    return annual, quarterly, {}, diagnostics


def _load_dart_history(ticker, curr_date, fiscal_context=None):
    kwargs = {"fiscal_context": fiscal_context} if fiscal_context else {}
    annual, quarterly, failed = get_kr_dart_dataframes(ticker, curr_date, **kwargs)
    diagnostics = {}
    for name, datasets in (("annual", annual), ("quarterly", quarterly)):
        attrs = datasets.get("income", pd.DataFrame()).attrs
        diagnostics[name] = {
            "canonical_source": "OpenDART",
            **{key: attrs.get(key, False) for key in ("corrected", "not_yet_filed", "unconfirmed", "outage")},
        }
    return annual, quarterly, failed, diagnostics


def _load_yahoo_history(ticker, missing):
    ticker_obj = yf.Ticker(ticker.upper())
    attributes = {
        "annual": {"income": "income_stmt", "balance": "balance_sheet", "cashflow": "cashflow"},
        "quarterly": {
            "income": "quarterly_income_stmt", "balance": "quarterly_balance_sheet",
            "cashflow": "quarterly_cashflow",
        },
    }
    datasets = {
        name: {
            kind: yf_retry(lambda attr=attr: getattr(ticker_obj, attr))
            for kind, attr in fields.items()
        } for name, fields in attributes.items() if name in missing
    }
    return datasets.get("annual", {}), datasets.get("quarterly", {})


_HISTORY_SOURCE_SPECS = {
    "kr": {"load": _load_dart_history, "fallback": _load_yahoo_history, "unit_label": "백만원"},
    "us": {"load": _load_sec_history, "fallback": _load_yahoo_history, "unit_label": "백만USD"},
}


def build_statement_history_groups(
    ticker: str,
    *,
    curr_date: str | None = None,
    market: str = "kr",
    fiscal_context: dict | None = None,
) -> list[dict[str, Any]]:
    spec = _HISTORY_SOURCE_SPECS[market]
    unit_label = spec["unit_label"]
    annual_sets, quarterly_sets, kr_failed, source_diagnostics = {}, {}, {}, {}
    today = (kst_now() if market == "kr" else et_now()).date().isoformat()
    live = curr_date is None or curr_date == today
    fetch_failed = False
    failure_reason = "fetch_failure"
    source_down = False
    try:
        annual_sets, quarterly_sets, kr_failed, source_diagnostics = spec["load"](ticker, curr_date, fiscal_context)
    except Exception as exc:
        fetch_failed = True
        source_down = is_source_outage(exc)
        if isinstance(exc, OpenDartIncompleteReportList):
            failure_reason = "incomplete_filing_list"
    if any(item.get("unconfirmed") for item in source_diagnostics.values()):
        failure_reason = "unconfirmed"
    if any(periods for by_kind in kr_failed.values() for periods in by_kind.values()):
        fetch_failed = True

    fiscal = next((frame.attrs["fiscal_calendar"] for frame in [*annual_sets.values(), *quarterly_sets.values()] if "fiscal_calendar" in frame.attrs), {})
    fiscal_quarters = next((
        frame.attrs["fiscal_quarters"] for frame in quarterly_sets.values() if "fiscal_quarters" in frame.attrs
    ), {})
    # 날짜 없는 사업연도 축에서는 회계 Q 번호만 사용한다. 실제 날짜를 합성하지 않는다.
    fiscal_end_month = fiscal.get("fiscal_end_month") or 12

    # 공식 원천의 관측치만 보존: 아래 Yahoo fallback은 공시 비율에 사용하지 않는다.
    ratio_observations = annual_sets.get("income", pd.DataFrame()).attrs.get("disclosure_observations", {})

    not_yet_filed = any(item.get("not_yet_filed") for item in source_diagnostics.values())
    missing = {
        name for name, datasets in (("annual", annual_sets), ("quarterly", quarterly_sets))
        if (source_down or source_diagnostics.get(name, {}).get("outage"))
        and all(frame.empty for frame in datasets.values())
    }
    fallback = spec["fallback"]
    if live and missing and fallback is not None:
        try:
            fallback_annual, fallback_quarterly = fallback(ticker, missing)
            for name, datasets in (("annual", fallback_annual), ("quarterly", fallback_quarterly)):
                if name not in missing or not any(not frame.empty for frame in datasets.values()):
                    continue
                if name == "annual":
                    annual_sets = datasets
                else:
                    quarterly_sets = datasets
                kr_failed.pop(name, None)
                missing.remove(name)
                source_diagnostics[name] = {
                    "canonical_source": "Yahoo Finance",
                    "source_badge": "비공식 출처(Yahoo)",
                    "reason": "fetch_failure",
                }
        except Exception:
            fetch_failed = True

    def group_diagnostics(granularity):
        name = "annual" if granularity == "annual" else "quarterly"
        metadata = dict(source_diagnostics.get(name, {}))
        corrected = metadata.pop("corrected", False)
        if live and corrected:
            metadata["source_badge"] = "정정 공시 반영"
        return metadata

    annual_sets = {
        "income": _prepare_dataset(
            annual_sets.get("income", pd.DataFrame()),
            curr_date=curr_date,
            max_periods=_fetch_periods_for("annual"),
        ),
        "balance": _prepare_dataset(
            annual_sets.get("balance", pd.DataFrame()),
            curr_date=curr_date,
            max_periods=_fetch_periods_for("annual"),
        ),
        "cashflow": _prepare_dataset(
            annual_sets.get("cashflow", pd.DataFrame()),
            curr_date=curr_date,
            max_periods=_fetch_periods_for("annual"),
        ),
    }
    # 반기는 "분기 20개 컷" 이전의 원본 분기에서 합성해야 한다. 컷 이후 프레임으로
    # 만들면 가장 오래된 반기의 앞 분기(Q1/Q3)가 잘려 반기 10개를 못 채운다.
    raw_quarterly_sets = {
        key: quarterly_sets.get(key, pd.DataFrame())
        for key in ("income", "balance", "cashflow")
    }
    quarterly_sets = {
        key: _prepare_dataset(
            dataset,
            curr_date=curr_date,
            max_periods=_fetch_periods_for("quarterly"),
        )
        for key, dataset in raw_quarterly_sets.items()
    }
    quarterly_fiscal_month = 12 if source_diagnostics.get("quarterly", {}).get("canonical_source") == "Yahoo Finance" else fiscal_end_month
    semiannual_sets = {
        key: _prepare_dataset(
            _build_semiannual_frame(dataset, statement_kind=key, fiscal_end_month=quarterly_fiscal_month),
            curr_date=curr_date,
            max_periods=_fetch_periods_for("semiannual"),
        )
        for key, dataset in raw_quarterly_sets.items()
    }

    periods_by_granularity = {
        "annual": _format_annual_label,
        "semiannual": _format_half_label,
        "quarterly": _format_quarter_label,
    }
    datasets_by_granularity = {
        "annual": annual_sets,
        "semiannual": semiannual_sets,
        "quarterly": quarterly_sets,
    }

    failed_by_granularity = _failed_columns_by_granularity(
        kr_failed, curr_date, fiscal_end_month, fiscal_quarters=fiscal_quarters
    )

    rendered_groups: list[dict[str, Any]] = []
    for granularity, datasets in datasets_by_granularity.items():
        period_labeler = periods_by_granularity[granularity]
        diagnostics = group_diagnostics(granularity)
        official = diagnostics.get("canonical_source") != "Yahoo Finance"
        if official and (fiscal.get("mixed_year_ends") or (fiscal.get("year_offset") is not None and fiscal_end_month != 12)):
            def period_labeler(value):
                if str(value).startswith("사업연도 "):
                    return periods_by_granularity[granularity](value)
                return pd.Timestamp(value).date().isoformat()
        failed_by_kind = failed_by_granularity.get(granularity, {})
        aligned, unified_columns = _unify_statement_columns(
            datasets,
            max_periods=_fetch_periods_for(granularity),
            failed_columns=set().union(*failed_by_kind.values()) if failed_by_kind else None,
        )
        if not unified_columns:
            continue
        # Single, shared x-axis: every statement and ratio series for this
        # granularity is built against the same date-sorted periods, so series
        # lengths always match ``periods`` and each index maps to one date.
        periods = [period_labeler(column) for column in unified_columns]
        metric_values: dict[str, list[float | None]] = {}

        for group_id in ("income", "balance", "cashflow"):
            dataset = aligned.get(group_id, pd.DataFrame())
            if dataset.empty:
                continue
            metric_values.update(
                _statement_metric_map(
                    dataset,
                    _STATEMENT_GROUP_SPECS[group_id]["rows"],
                )
            )
            group = _build_statement_group(
                group_id,
                dataset,
                granularity=granularity,
                periods=periods,
                unit_label=unit_label,
            )
            if group is None:
                continue
            # 계산용으로 더 읽은 앞 구간을 여기서 잘라 표시 개수로 맞춘다.
            rendered = _mark_failed_periods(
                _trim_group_to_display(group, granularity),
                failed_by_kind.get(group_id, set()),
                period_labeler,
            )
            if diagnostics:
                rendered["source_diagnostics"] = diagnostics
            if fiscal and official:
                rendered["fiscal_calendar"] = fiscal
            rendered_groups.append(rendered)

        for group in _build_ratio_groups(
            metric_values,
            granularity=granularity,
            periods=periods,
        ):
            # 비율은 세 제표를 섞어 쓰므로 어느 제표든 실패한 기간을 표시한다.
            rendered = _mark_failed_periods(
                _trim_group_to_display(group, granularity),
                set().union(*failed_by_kind.values()) if failed_by_kind else set(),
                period_labeler,
            )
            if diagnostics:
                rendered["source_diagnostics"] = diagnostics
            rendered_groups.append(rendered)

    disclosure_ratios = calculate_disclosure_ratios(ratio_observations, curr_date=curr_date)
    if disclosure_ratios:
        diagnostics = group_diagnostics("annual")
        if diagnostics and diagnostics.get("canonical_source") != "Yahoo Finance":
            disclosure_ratios["source_diagnostics"] = diagnostics
        rendered_groups.append(disclosure_ratios)

    unrepresented_failure = any(
        any(periods for periods in by_kind.values())
        and not any(group.get("granularity") == granularity for group in rendered_groups)
        for granularity, by_kind in kr_failed.items()
    )
    if fetch_failed and (not rendered_groups or unrepresented_failure or (source_down and missing)):
        rendered_groups.append(_history_status_group(failure_reason))
    if not_yet_filed:
        rendered_groups.append(_history_status_group("not_yet_filed"))
    return rendered_groups
