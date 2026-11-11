"""공시 관측치만으로 계산하는 국장·미장 공용 연간 재무비율.

수집/가격 조회는 하지 않는다. 두 원천 어댑터는 계정·날짜·통화·연결 기준만
대응시킨다. 기말 분모를 쓰며 연환산/TTM이나 다른 결산기간 대체는 하지 않는다.
"""

from __future__ import annotations

import math
from datetime import date
from typing import Any

# 공통 키: (DART 계정 후보, SEC us-gaap 태그 후보). 계산에는 시장 분기가 없다.
ACCOUNTS = {
    "revenue": (
        ("매출액", "영업수익", "수익(매출액)"),
        (
            "RevenueFromContractWithCustomerExcludingAssessedTax",
            "RevenueFromContractWithCustomerIncludingAssessedTax",
            "SalesRevenueNet",
            "Revenues",
        ),
    ),
    "operating_income": (("영업이익", "영업이익(손실)"), ("OperatingIncomeLoss",)),
    "net_income": (
        ("당기순이익", "당기순이익(손실)", "연결당기순이익"),
        ("ProfitLoss", "NetIncomeLoss"),
    ),
    "gross_profit": (("매출총이익",), ("GrossProfit",)),
    "assets": (("자산총계",), ("Assets",)),
    "liabilities": (("부채총계",), ("Liabilities",)),
    "equity": (
        ("자본총계", "자본"),
        (
            "StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest",
            "StockholdersEquity",
        ),
    ),
    "current_assets": (("유동자산",), ("AssetsCurrent",)),
    "current_liabilities": (("유동부채",), ("LiabilitiesCurrent",)),
    "inventory": (("재고자산",), ("InventoryNet",)),
    "capital_surplus": (("자본잉여금",), ("AdditionalPaidInCapital",)),
    "retained_earnings": (
        ("이익잉여금", "이익잉여금(결손금)"),
        ("RetainedEarningsAccumulatedDeficit",),
    ),
    "paid_capital": (("자본금",), ("CommonStockValue",)),
}
STOCK_KEYS = {
    "assets",
    "liabilities",
    "equity",
    "current_assets",
    "current_liabilities",
    "inventory",
    "capital_surplus",
    "retained_earnings",
    "paid_capital",
}
# label, numerator, denominator, denominator 설명. 모두 percent.
RATIOS = (
    ("ROE", "net_income", "equity", "기말 자본총계"),
    ("ROA", "net_income", "assets", "기말 자산총계"),
    ("부채비율", "liabilities", "equity", "기말 자본총계"),
    ("유동비율", "current_assets", "current_liabilities", "기말 유동부채"),
    ("당좌비율", "quick_assets", "current_liabilities", "기말 유동부채"),
    ("유보비율", "reserves", "paid_capital", "기말 자본금"),
    ("영업이익률", "operating_income", "revenue", "연간 매출액"),
    ("순이익률", "net_income", "revenue", "연간 매출액"),
    ("매출총이익률", "gross_profit", "revenue", "연간 매출액"),
)
GROWTH = (
    ("매출액 증가율", "revenue"),
    ("영업이익 증가율", "operating_income"),
    ("순이익 증가율", "net_income"),
    ("자기자본 증가율", "equity"),
    ("총자산 증가율", "assets"),
)


def _date(value: Any) -> date | None:
    try:
        return date.fromisoformat(str(value))
    except (ValueError, TypeError):
        return None


def _valid(observation: dict, period: str) -> bool:
    finish, start = _date(observation.get("end")), _date(observation.get("start"))
    value = observation.get("value")
    return bool(
        observation.get("period_id") == period
        and observation.get("period_kind") == "annual"
        and (start is None or (finish and 330 <= (finish - start).days <= 380))
        and isinstance(value, (int, float))
        and math.isfinite(value)
        and all(
            observation.get(key)
            for key in ("currency", "basis", "accounting", "source", "report_id")
        )
    )


def _compatible(left: dict, right: dict) -> bool:
    return all(
        left.get(key) == right.get(key)
        for key in (
            "currency",
            "basis",
            "accounting",
            "source",
            "report_id",
            "period_id",
            "period_kind",
            "end",
        )
    ) and (
        not left.get("start")
        or not right.get("start")
        or left["start"] == right["start"]
    )


def _previous(item: dict | None) -> dict | None:
    if not item:
        return None
    previous = item.get("previous")
    if not previous or not _valid(previous, previous.get("period_id", "")):
        return None
    if any(
        item.get(key) != previous.get(key)
        for key in (
            "currency",
            "basis",
            "accounting",
            "source",
            "report_id",
            "period_kind",
        )
    ):
        return None
    end, prior_end = _date(item.get("end")), _date(previous.get("end"))
    if end and prior_end:
        if not (
            end.year - prior_end.year == 1 and 358 <= (end - prior_end).days <= 372
        ):
            return None
        start, prior_start = _date(item.get("start")), _date(previous.get("start"))
        if start and (not prior_start or not 358 <= (start - prior_start).days <= 372):
            return None
    elif item.get("business_year", 0) - previous.get("business_year", 0) != 1:
        return None
    return previous


def calculate_disclosure_ratios(
    observations: dict[str, dict[str, dict]], *, curr_date: str | None = None
) -> dict | None:
    """보고 기간 → 공통 계정 → 관측치. 최신 기간의 결손을 과거 값으로 메우지 않는다."""
    ends = sorted(
        period
        for period in observations
        if observations[period] and (not curr_date or period <= curr_date)
    )
    if not ends:
        return None
    end = ends[-1]
    current = {
        key: item for key, item in observations[end].items() if _valid(item, end)
    }
    anchor = next(
        (current[key] for key in ("revenue", "net_income", "assets") if key in current),
        next(iter(current.values()), None),
    )
    if not anchor:
        return None
    current = {key: item for key, item in current.items() if _compatible(anchor, item)}
    if "current_assets" in current and "inventory" in current:
        current["quick_assets"] = {
            **current["current_assets"],
            "value": current["current_assets"]["value"] - current["inventory"]["value"],
        }
    if "capital_surplus" in current and "retained_earnings" in current:
        current["reserves"] = {
            **current["capital_surplus"],
            "value": current["capital_surplus"]["value"]
            + current["retained_earnings"]["value"],
        }
    rows = []
    basis = {
        key: anchor.get(key) for key in ("source", "currency", "basis", "accounting")
    }
    basis.update(
        period_start=anchor.get("start"),
        period_end=anchor.get("end"),
        period_kind="annual",
        business_year=anchor.get("business_year"),
        report_kind=anchor.get("report_kind"),
        report_id=anchor["report_id"],
    )
    for label, numerator, denominator, description in RATIOS:
        left, right = current.get(numerator), current.get(denominator)
        value = (
            left["value"] / right["value"] * 100
            if left and right and right["value"] > 0
            else None
        )
        rows.append(
            {
                "label": label,
                "values": [
                    round(value, 3)
                    if value is not None and math.isfinite(value)
                    else None
                ],
                "formula": f"{ {'quick_assets': '(current_assets - inventory)', 'reserves': '(capital_surplus + retained_earnings)'}.get(numerator, numerator) } / {denominator} × 100",
                "denominator": description,
                "unit_label": "%",
                "value_format": "percent",
                **basis,
            }
        )
    for label, key in GROWTH:
        item = current.get(key)
        previous = _previous(item)
        value = (
            (item["value"] - previous["value"]) / previous["value"] * 100
            if item and previous and previous["value"] > 0
            else None
        )
        rows.append(
            {
                "label": label,
                "values": [
                    round(value, 3)
                    if value is not None and math.isfinite(value)
                    else None
                ],
                "formula": f"({key} - previous_{key}) / previous_{key} × 100",
                "denominator": "전년 동기 양수 값",
                "previous_period_end": previous.get("end") if previous else None,
                "previous_business_year": previous.get("business_year")
                if previous
                else None,
                "unit_label": "%",
                "value_format": "percent",
                **basis,
            }
        )
    return {
        "id": "disclosure_ratios_annual",
        "title": "공시 재무비율",
        "group_kind": "ratio",
        "granularity": None,
        "periods": [end],
        "ratio_basis": basis,
        "series": rows,
        "rows": rows,
    }
