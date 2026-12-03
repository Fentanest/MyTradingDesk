from copy import deepcopy
from datetime import date, timedelta

import pandas as pd
import pytest

from service.providers.adapters import statement_history as history
from service.providers.adapters import statement_history_kr_dart as dart
from service.providers.adapters.dart_fiscal_periods import (
    fiscal_context_from_text,
    period_end,
    resolve_fiscal_calendar,
)


def inputs(month):
    # 원문이 사업연도=2025, 보고서명=2026.03 등으로 달력 연도 관계를 확정한 fixture.
    end_year = 2025 if month == 12 else 2026
    records = {}
    for code, quarter in dart.REPORT_QUARTERS.items():
        records[("2025", code)] = [
            dict(
                sj_nm="손익계산서",
                account_nm="매출액",
                thstrm_amount=str([10, 30, 60, 100][quarter - 1] * 1_000_000),
                thstrm_add_amount=str([10, 30, 60, 100][quarter - 1] * 1_000_000),
                currency="KRW",
                bsns_year="2025",
                reprt_code=code,
                rcept_no=f"fixture-{code}",
            )
        ]
    context = fiscal_context_from_text(
        f"Fiscal Year End: {month:02}",
        f"- Report: 사업보고서 ({end_year}.{month:02})\n- Receipt no: fixture-11011",
    )
    return records, context


def patch_records(monkeypatch, records, dates):
    monkeypatch.setattr(
        dart, "_resolve_corp_meta_or_raise", lambda _: {"corp_code": "fixture"}
    )
    monkeypatch.setattr(
        dart,
        "_fetch_dart_period",
        lambda _, year, code: deepcopy(records.get((year, code), [])),
    )
    kinds = {1: "분기보고서", 2: "반기보고서", 3: "분기보고서", 4: "사업보고서"}
    reports = [
        {
            "report_nm": f"{kinds[quarter]} ({end[:7].replace('-', '.')})",
            "rcept_no": f"fixture-{code}",
            "rcept_dt": (date.fromisoformat(end) + timedelta(days=30)).strftime("%Y%m%d"),
        }
        for (code, quarter), end in zip(dart.REPORT_QUARTERS.items(), dates, strict=True)
    ]
    monkeypatch.setattr(dart, "_list_periodic_reports", lambda *_: reports)
    monkeypatch.setitem(history._HISTORY_SOURCE_SPECS["kr"], "fallback", None)


@pytest.mark.parametrize(
    "month,expected",
    [
        (3, ["2025-06-30", "2025-09-30", "2025-12-31", "2026-03-31"]),
        (6, ["2025-09-30", "2025-12-31", "2026-03-31", "2026-06-30"]),
        (9, ["2025-12-31", "2026-03-31", "2026-06-30", "2026-09-30"]),
        (12, ["2025-03-31", "2025-06-30", "2025-09-30", "2025-12-31"]),
    ],
)
def test_fiscal_dates_values_and_half_years(monkeypatch, month, expected):
    records, context = inputs(month)
    patch_records(monkeypatch, records, expected)
    annual, quarterly, failures = dart.get_kr_dart_dataframes(
        "fixture", "2027-01-01", fiscal_context=context
    )
    assert list(quarterly["income"].columns) == expected
    assert list(quarterly["income"].loc["매출액"]) == [
        10_000_000,
        20_000_000,
        30_000_000,
        40_000_000,
    ]
    assert list(annual["income"].columns) == [expected[-1]]
    assert annual["income"].iloc[0, 0] == 100_000_000
    assert not any(values for kinds in failures.values() for values in kinds.values())
    groups = history.build_statement_history_groups(
        "fixture", curr_date="2027-01-01", market="kr", fiscal_context=context
    )
    half = next(group for group in groups if group["id"] == "income_semiannual")
    assert half["rows"][0]["values"] == [30, 70]
    failed_halves = history._failed_columns_by_granularity({"quarterly": {"income": {expected[0]}}}, "2027-01-01", month)
    assert failed_halves["semiannual"]["income"] == {pd.Timestamp(expected[1])}

    if month == 12:  # 이전 12월 결산의 날짜/값/표시 라벨 그대로.
        assert half["periods"] == ["2025H1", "2025H2"]
        annual_group = next(group for group in groups if group["id"] == "income_annual")
        assert annual_group["periods"] == ["2025"] and annual_group["rows"][0][
            "values"
        ] == [100]
    else:
        assert half["periods"] == [expected[1], expected[3]]


def test_unknown_dates_keep_fiscal_labels_without_invented_calendar(monkeypatch):
    records, _ = inputs(3)
    patch_records(monkeypatch, records, ["2025-06-30", "2025-09-30", "2025-12-31", "2026-03-31"])
    groups = history.build_statement_history_groups(
        "fixture", curr_date="2027-01-01", market="kr"
    )
    annual = next(group for group in groups if group["id"] == "income_annual")
    assert annual["periods"] == ["사업연도 2025"]
    assert annual["rows"][0]["values"] == [100]
    half = next(group for group in groups if group["id"] == "income_semiannual")
    assert half["periods"] == ["사업연도 2025 H1", "사업연도 2025 H2"]
    assert half["rows"][0]["values"] == [30, 70]
    ratios = next(
        group for group in groups if group["id"] == "disclosure_ratios_annual"
    )
    assert ratios["ratio_basis"]["period_end"] is None


def test_report_name_wins_over_company_month_and_unconfirmed_year_stays_undated():
    records, context = inputs(3)
    context["fiscal_end_month"] = 12
    fiscal = resolve_fiscal_calendar(context, records)
    assert period_end("2025", "11011", fiscal) == "2026-03-31"
    assert "불일치" in fiscal["note"]
    assert (
        period_end(
            "2025", "11011", resolve_fiscal_calendar({"fiscal_end_month": 3}, records)
        )
        == "사업연도 2025 Q4"
    )
