"""같은 공시 금액 → 같은 공용 함수 → 같은 수계산 결과. 외부 망은 conftest 차단."""

import json
from copy import deepcopy
from pathlib import Path

import pytest

from service.providers.adapters import (
    statement_history,
)
from service.providers.adapters import (
    statement_history_kr_dart as dart,
)
from service.providers.adapters import (
    statement_history_us_sec as sec,
)
from service.providers.adapters.disclosure_ratios import (
    ACCOUNTS,
    STOCK_KEYS,
    calculate_disclosure_ratios,
)

VALUES = dict(
    revenue=200,
    operating_income=40,
    net_income=20,
    gross_profit=80,
    assets=400,
    liabilities=200,
    equity=200,
    current_assets=100,
    current_liabilities=50,
)


def dart_records():
    return [
        dict(
            sj_nm="재무상태표" if key in STOCK_KEYS else "손익계산서",
            account_nm=ACCOUNTS[key][0][0],
            thstrm_amount=str(value),
            frmtrm_amount=str(value / 2),
            currency="KRW",
            bsns_year="2025",
            reprt_code="11011",
            fs_div="CFS",
            rcept_no="20260301000001",
        )
        for key, value in VALUES.items()
    ]


def sec_facts():
    facts = {}
    for key, value in VALUES.items():
        rows = []
        for year, amount in ((2024, value / 2), (2025, value)):
            row = dict(
                val=amount,
                end=f"{year}-09-27",
                filed="2025-11-01",
                form="10-K",
                accn="000-test-25",
            )
            if key not in STOCK_KEYS:
                row["start"] = f"{year - 1}-09-28"
            rows.append(row)
        facts[ACCOUNTS[key][1][0]] = {"units": {"USD": rows}}
    return {"facts": {"us-gaap": facts}}


def result(observations):
    return {
        row["label"]: row["values"][0]
        for row in calculate_disclosure_ratios(observations)["rows"]
    }


@pytest.mark.parametrize("source", ["dart", "sec"])
def test_same_function_and_hand_calculated_values(source):
    observations = (
        dart._disclosure_observations(dart_records(), "2025")
        if source == "dart"
        else sec._disclosure_observations(sec_facts(), "2026-01-01")
    )
    assert result(observations) == {
        "ROE": 10,
        "ROA": 5,
        "부채비율": 100,
        "유동비율": 200,
        "당좌비율": None,
        "유보비율": None,
        "영업이익률": 20,
        "순이익률": 10,
        "매출총이익률": 40,
        "매출액 증가율": 100,
        "영업이익 증가율": 100,
        "순이익 증가율": 100,
        "자기자본 증가율": 100,
        "총자산 증가율": 100,
    }
    group = calculate_disclosure_ratios(observations)
    fixtures = json.loads((Path(__file__).resolve().parents[3] / "tests/e2e/fixtures/disclosure-ratios.json").read_text())
    assert group == fixtures["kr" if source == "dart" else "us"]
    roe = group["rows"][0]
    assert (
        roe["denominator"] == "기말 자본총계"
        and roe["formula"] == "net_income / equity × 100"
    )
    if source == "dart":
        assert group["ratio_basis"]["business_year"] == 2025
        assert group["ratio_basis"]["period_end"] is None  # 날짜가 없어도 계산한다.
    else:
        assert group["ratio_basis"]["period_end"] == "2025-09-27"
        assert group["ratio_basis"]["period_start"] == "2024-09-28"


def test_invalid_denominators_missing_and_incompatible_inputs():
    base = dart._disclosure_observations(dart_records(), "2025")
    for invalid in (0, -1, None):
        observations = deepcopy(base)
        observations["2025"]["equity"]["value"] = invalid
        assert result(observations)["ROE"] is None
        assert result(observations)["부채비율"] is None
    for field, value in (
        ("currency", "USD"),
        ("basis", "별도"),
        ("period_kind", "quarterly"),
        ("report_id", "other-filing"),
    ):
        observations = deepcopy(base)
        observations["2025"]["net_income"][field] = value
        assert result(observations)["ROE"] is None
    observations = deepcopy(base)
    observations["2025"]["revenue"]["previous"]["value"] = -50
    assert result(observations)["매출액 증가율"] is None
    observations["2025"]["revenue"]["previous"]["report_id"] = "other"
    assert result(observations)["매출액 증가율"] is None


def test_sec_period_mismatch_units_and_no_previous_report_substitution():
    payload = sec_facts()
    tag = ACCOUNTS["net_income"][1][0]
    payload["facts"]["us-gaap"][tag]["units"]["USD"][-1]["start"] = "2025-07-01"
    assert result(sec._disclosure_observations(payload, "2026-01-01"))["ROE"] is None
    payload = sec_facts()
    payload["facts"]["us-gaap"][tag]["units"] = {
        "EUR": payload["facts"]["us-gaap"][tag]["units"]["USD"]
    }
    assert result(sec._disclosure_observations(payload, "2026-01-01"))["ROE"] is None
    payload = sec_facts()
    payload["facts"]["us-gaap"][tag]["units"]["USD"][0]["end"] = "2024-12-31"
    assert (
        result(sec._disclosure_observations(payload, "2026-01-01"))["순이익 증가율"]
        is None
    )


def test_existing_history_response_carries_official_ratios(monkeypatch):
    monkeypatch.setattr(
        dart, "_resolve_corp_meta_or_raise", lambda _: {"corp_code": "fixture"}
    )
    calls = []

    def fetch(_, year, code):
        calls.append((year, code))
        return dart_records() if (year, code) == ("2025", "11011") else []

    monkeypatch.setattr(dart, "_fetch_dart_period", fetch)
    monkeypatch.setattr(dart, "_list_periodic_reports", lambda *_: [
        {"report_nm": "사업보고서 (2025.12)", "rcept_dt": "20260301", "rcept_no": "20260301000001"},
    ])
    monkeypatch.setitem(statement_history._HISTORY_SOURCE_SPECS["kr"], "fallback", None)
    groups = statement_history.build_statement_history_groups(
        "005930", curr_date="2026-11-12", market="kr"
    )
    ratios = next(
        group for group in groups if group["id"] == "disclosure_ratios_annual"
    )
    assert ratios["rows"][0]["values"] == [10]
    assert len(calls) == 28 and len(set(calls)) == 28  # 기존 7개 사업연도 조회 범위 유지.
