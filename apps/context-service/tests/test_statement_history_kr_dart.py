"""국장 DART 재무 추이 — 계정명 표기 변형과 안정성 추이 끊김(D40, 009150).

fnlttSinglAcntAll(CFS) 원문의 재무상태표 합계 행은 보고서마다 표기만 다르다
(009150 실측, 운영 financials 패널의 원문 행):
- 2023 1분기: '유동자산'·'유동부채'·'자산 총계'·'부채 총계'·'자본 총계'
- 2025 1분기: '유동자산 합계'·'유동부채 합계'·'자산총계'·'부채총계'·'자본총계'
- 2026 1분기·반기: '유동자산 합계'·'유동부채 합계'·'자산 총계'·'부채 총계'·'자본 총계'
아래 금액은 그 원문 행 값 그대로다(2024 사업보고서 행만 연간 축을 채우려고 둔 고정값).
"""

from __future__ import annotations

from service.providers.adapters import statement_history
from service.providers.adapters import statement_history_kr_dart as kr_dart


def _bs(rows: dict[str, int]) -> list[dict]:
    return [
        {"sj_nm": "재무상태표", "account_nm": name, "thstrm_amount": f"{value:,}"}
        for name, value in rows.items()
    ]


_RECORDS = {
    ("2023", "11013"): _bs(
        {
            "유동자산": 4822299779471,
            "유동부채": 2573132701585,
            "자산 총계": 11000089155687,
            "부채 총계": 3243515712410,
            "자본 총계": 7756573443277,
        }
    ),
    # 연간 축의 표준 계정 대조군이다. 유동 항목 행은 없다.
    ("2024", "11011"): _bs(
        {
            "자산총계": 12792402920000,
            "부채총계": 3776548890000,
            "자본총계": 9015854030000,
        }
    ),
    ("2025", "11013"): _bs(
        {
            "유동자산 합계": 6466793547888,
            "유동부채 합계": 3558754040177,
            "자산총계": 13292530590805,
            "부채총계": 4244639395469,
            "자본총계": 9047891195336,
        }
    ),
    ("2026", "11013"): _bs(
        {
            "유동자산 합계": 8002878754493,
            "유동부채 합계": 4491463048251,
            "자산 총계": 15660483690834,
            "부채 총계": 5569390662139,
            "자본 총계": 10091093028695,
        }
    ),
    ("2026", "11012"): _bs(
        {
            "유동자산 합계": 8403858928904,
            "유동부채 합계": 4974778772647,
            "자산 총계": 16565974324511,
            "부채 총계": 6036832095050,
            "자본 총계": 10529142229461,
        }
    ),
}


for (year, code), records in _RECORDS.items():
    for record in records:
        record.update(bsns_year=year, reprt_code=code, rcept_no=f"fixture-{year}-{code}")


def _groups(monkeypatch, failed: frozenset = frozenset()) -> list[dict]:
    # failed 에 든 (사업연도, 보고서코드)는 조회 실패(None), 나머지 없는 보고서는 무자료([]).
    monkeypatch.setattr(kr_dart, "_resolve_corp_meta_or_raise", lambda _ticker: {"corp_code": "00000000"})
    monkeypatch.setattr(
        kr_dart,
        "_fetch_dart_period",
        lambda _corp, year, code: None if (year, code) in failed else _RECORDS.get((year, code), []),
    )
    report_names = {
        "11013": ("분기보고서", "03", "0515"),
        "11012": ("반기보고서", "06", "0814"),
        "11011": ("사업보고서", "12", "0331"),
    }
    filings = []
    for (year, code), records in _RECORDS.items():
        kind, month, due = report_names[code]
        filed_year = str(int(year) + 1) if code == "11011" else year
        filings.append({
            "report_nm": f"{kind} ({year}.{month})",
            "rcept_dt": filed_year + due,
            "rcept_no": records[0]["rcept_no"],
        })
    monkeypatch.setattr(kr_dart, "_list_periodic_reports", lambda *_: filings)
    return statement_history.build_statement_history_groups(
        "009150", curr_date="2026-10-20", market="kr",
        fiscal_context={"fiscal_end_month": 12, "reports": {"fixture-2024-11011": {"year": 2024, "month": 12, "name": "사업보고서"}}}
    )


def _stability_quarterly(monkeypatch) -> dict[str, dict[str, float | None]]:
    groups = _groups(monkeypatch)
    assert not any("failed_periods" in g for g in groups)
    group = next(g for g in groups if g["id"] == "stability_quarterly")
    by_label = {series["label"]: series["values"] for series in group["series"]}
    return {
        period: {label: values[index] for label, values in by_label.items()}
        for index, period in enumerate(group["periods"])
    }


def test_spacing_and_total_suffix_variants_fill_stability_ratios(monkeypatch):
    # 반례: '자산 총계'/'부채 총계'/'자본 총계', '유동자산 합계'/'유동부채 합계' 보고서는
    # 종전에 부채비율·유동비율 칸이 비었다(운영 009150 분기 2023Q1 부채비율, 2025Q1 유동비율,
    # 2026Q1·Q2 둘 다 None).
    ratios = _stability_quarterly(monkeypatch)

    assert ratios["2023Q1"]["부채비율"] == 41.82
    assert ratios["2025Q1"]["유동비율"] == 181.72
    assert ratios["2026Q1"]["부채비율"] == 55.19
    assert ratios["2026Q1"]["유동비율"] == 178.18
    assert ratios["2026Q2"]["부채비율"] == 57.33
    assert ratios["2026Q2"]["유동비율"] == 168.93


def test_standard_names_unchanged_and_missing_rows_stay_empty(monkeypatch):
    # 대조: 이미 표준 표기였던 칸은 운영 값과 같고, 원문 행이 없는 칸은 지어내지 않는다.
    ratios = _stability_quarterly(monkeypatch)

    assert ratios["2023Q1"]["유동비율"] == 187.41
    assert ratios["2025Q1"]["부채비율"] == 46.91
    assert ratios["2024Q4"]["부채비율"] == 41.89
    assert ratios["2024Q4"]["유동비율"] is None

    # 현금흐름 별칭(공백 있는/없는 '…으로 인한 현금흐름')은 그대로 같은 계정이다.
    assert kr_dart._normalize_account_name("영업활동으로 인한 현금흐름") == "영업활동현금흐름"
    assert kr_dart._normalize_account_name("영업활동 현금흐름") == "영업활동현금흐름"


def test_fetch_failure_is_not_no_data(monkeypatch):
    monkeypatch.setattr(kr_dart, "_api_key", lambda: "dummy")
    monkeypatch.setattr(kr_dart, "_request_json", lambda *_a, **_k: {"status": "013", "list": None})
    assert kr_dart._fetch_dart_period("00000000", "2025", "11014") == []

    def _boom(*_a, **_k):
        raise ValueError("OpenDART error 020")

    monkeypatch.setattr(kr_dart, "_request_json", _boom)
    assert kr_dart._fetch_dart_period("00000000", "2025", "11014") is None


def test_failed_report_period_is_marked_failed_not_dropped(monkeypatch):
    # 반례: 2026 반기(11012) 조회 실패. 종전에는 그 칸이 축에서 사라지거나 무자료처럼 비었다.
    # 대조: 2025 3분기(11014)는 무자료 — 축에 없고 실패 표시도 없다.
    groups = _groups(monkeypatch, failed=frozenset({("2026", "11012")}))
    by_id = {g["id"]: g for g in groups}

    stability = by_id["stability_quarterly"]
    index = stability["periods"].index("2026Q2")
    assert all(series["values"][index] is None for series in stability["series"])
    assert stability["failed_periods"] == ["2026Q2"]
    assert "2025Q3" not in stability["periods"]
    assert by_id["balance_quarterly"]["failed_periods"] == ["2026Q2"]
    # 실패와 무관한 기간 값은 그대로다.
    assert stability["series"][0]["values"][stability["periods"].index("2026Q1")] == 55.19
