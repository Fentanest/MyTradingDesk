"""정기보고서 조회 인자 — report_nm '(YYYY.MM)' 기준 (009150 실측 결함).

- '분기보고서 (2024.09)' 를 11013(1분기)으로 조회해 3분기 보고서 자리에 1분기 금액이 나왔다.
- '사업보고서 (2025.12)'(2026-03 접수)를 접수 연도 2026 으로 조회해 무자료 → 화면 unavailable.
"""

from __future__ import annotations

import pytest

from service.providers.adapters import kr_official


@pytest.mark.parametrize(
    ("report_nm", "rcept_dt", "bsns_year", "reprt_code"),
    [
        ("분기보고서 (2024.09)", "20241114", "2024", "11014"),  # 반례: 3분기
        ("사업보고서 (2025.12)", "20260310", "2025", "11011"),  # 반례: 이듬해 접수 사업보고서
        ("분기보고서 (2024.03)", "20240514", "2024", "11013"),  # 대조: 1분기
        ("반기보고서 (2024.06)", "20240814", "2024", "11012"),  # 대조: 반기
    ],
)
def test_financial_statement_query_uses_report_period(monkeypatch, report_nm, rcept_dt, bsns_year, reprt_code):
    monkeypatch.setenv("OPENDART_API_KEY", "dummy")
    monkeypatch.setattr(
        kr_official,
        "_find_latest_periodic_report",
        lambda *_a, **_k: {"report_nm": report_nm, "rcept_dt": rcept_dt, "rcept_no": "1"},
    )
    monkeypatch.setattr(kr_official, "_resolve_corp_meta", lambda *_a, **_k: {"corp_code": "00000000"})
    seen: dict = {}

    def _fake(endpoint, params, **_k):
        seen.update(params)
        return {"list": [{"sj_nm": "재무상태표", "account_nm": "자산총계", "thstrm_amount": "1"}]}

    monkeypatch.setattr(kr_official, "_request_json", _fake)
    kr_official.get_financial_statement_details_dart("009150.KS", "2026-10-20")

    assert (seen["bsns_year"], seen["reprt_code"]) == (bsns_year, reprt_code)


def _pick(monkeypatch, items: list[dict], curr_date: str) -> tuple[dict | None, dict]:
    # list.json 응답은 공식 명세 형식(report_nm = 공시구분+보고서명+기타정보, rm 비고)의 합성 목록.
    monkeypatch.setenv("OPENDART_API_KEY", "dummy")
    monkeypatch.setattr(kr_official, "_resolve_corp_meta", lambda *_a, **_k: {"corp_code": "00000000"})
    seen: dict = {}

    def _fake(endpoint, params, **_k):
        seen.update(params)
        return {"status": "000", "list": items, "page_no": 1, "total_page": 1, "total_count": len(items)}

    monkeypatch.setattr(kr_official, "_request_json", _fake)
    kr_official._find_latest_periodic_report_cached_raw.cache_clear()
    try:
        return kr_official._find_latest_periodic_report_cached_raw("009150.KS", curr_date), seen
    finally:
        kr_official._find_latest_periodic_report_cached_raw.cache_clear()


_Q3_2023 = {"report_nm": "분기보고서 (2023.09)", "rcept_dt": "20231114", "rcept_no": "20231114002199", "rm": "유연"}


def test_corrected_annual_report_is_selected(monkeypatch):
    # 반례: 009150 은 2024-03-29 에 '[기재정정]사업보고서 (2023.12)'를 냈다(운영 공시 목록 실측).
    # 머리말 때문에 정기보고서로 인정되지 않아 2024-04-15 에 3분기 보고서가 골라졌다.
    corrected = {"report_nm": "[기재정정]사업보고서 (2023.12)", "rcept_dt": "20240329", "rcept_no": "2", "rm": "유연"}
    picked, seen = _pick(monkeypatch, [corrected, _Q3_2023], "2024-04-15")

    assert picked["rcept_no"] == "2"
    assert seen["last_reprt_at"] == "N"
    assert kr_official._report_code_from_name(picked["report_nm"]) == "11011"
    assert kr_official._report_business_year(picked) == "2023"


def test_latest_period_then_latest_filing_and_withdrawn_excluded(monkeypatch):
    # 대조: 분석일 전 원본만 있으면 원본, 같은 기간의 정정본이 있으면 늦은 정정본.
    # 뒤늦게 정정된 옛 기간(3분기)은 더 최근 기간(사업보고서)을 이기지 못하고, 철회 건은 빠진다.
    original = {"report_nm": "사업보고서 (2023.12)", "rcept_dt": "20240312", "rcept_no": "1", "rm": "유연정"}
    corrected = {"report_nm": "[기재정정]사업보고서 (2023.12)", "rcept_dt": "20240329", "rcept_no": "2", "rm": "유연"}
    late_q3_fix = {"report_nm": "[기재정정]분기보고서 (2023.09)", "rcept_dt": "20240405", "rcept_no": "3", "rm": "유연"}
    withdrawn = {"report_nm": "분기보고서 (2024.03)", "rcept_dt": "20240410", "rcept_no": "4", "rm": "유철"}

    picked, _ = _pick(monkeypatch, [original, _Q3_2023], "2024-03-20")
    assert picked["rcept_no"] == "1"
    picked, _ = _pick(monkeypatch, [withdrawn, late_q3_fix, corrected, original, _Q3_2023], "2024-04-15")
    assert picked["rcept_no"] == "2"


def test_corrected_quarter_and_half_reports_replace_stale_annual(monkeypatch):
    # 000020(동화약품) 실측: '[기재정정]분기보고서 (2026.03)'(20260617)·'[기재정정]반기보고서 (2026.06)'
    # (20261002)만 최종본이라, 종전 코드는 2026-10-20 에도 '사업보고서 (2025.12)'를 골랐다.
    annual = {"report_nm": "사업보고서 (2025.12)", "rcept_dt": "20260318", "rcept_no": "20260318001027", "rm": "유연"}
    q1_fix = {"report_nm": "[기재정정]분기보고서 (2026.03)", "rcept_dt": "20260617", "rcept_no": "5", "rm": "유연"}
    h1_fix = {"report_nm": "[기재정정]반기보고서 (2026.06)", "rcept_dt": "20261002", "rcept_no": "6", "rm": "유연"}
    picked, _ = _pick(monkeypatch, [h1_fix, q1_fix, annual], "2026-10-20")
    assert picked["rcept_no"] == "6"
    assert kr_official._report_code_from_name(picked["report_nm"]) == "11012"


@pytest.mark.parametrize(
    ("month", "report_nm", "expected_year", "expected_code"),
    [
        (3, "사업보고서 (2026.03)", "2025", "11011"),
        (3, "분기보고서 (2025.06)", "2025", "11013"),
        (3, "분기보고서 (2025.12)", "2025", "11014"),
        (6, "사업보고서 (2026.06)", "2025", "11011"),
        (6, "분기보고서 (2025.09)", "2025", "11013"),
        (6, "분기보고서 (2026.03)", "2025", "11014"),
        (9, "사업보고서 (2026.09)", "2025", "11011"),
        (9, "분기보고서 (2025.12)", "2025", "11013"),
        (9, "분기보고서 (2026.06)", "2025", "11014"),
        (12, "사업보고서 (2025.12)", "2025", "11011"),
        (12, "분기보고서 (2025.03)", "2025", "11013"),
        (12, "반기보고서 (2025.06)", "2025", "11012"),
        (12, "분기보고서 (2025.09)", "2025", "11014"),
        # 결산월 미확정: 기존 선택을 유지하며 새 안내 문구를 만들지 않는다.
        (None, "사업보고서 (2026.03)", "2026", "11011"),
        (None, "분기보고서 (2025.09)", "2025", "11014"),
    ],
)
def test_snapshot_query_reuses_cached_company_fiscal_month(monkeypatch, month, report_nm, expected_year, expected_code):
    monkeypatch.setenv("OPENDART_API_KEY", "dummy")
    monkeypatch.setattr(kr_official, "_find_latest_periodic_report", lambda *_a, **_k: {"report_nm": report_nm, "rcept_dt": "20261112", "rcept_no": "fixture"})
    monkeypatch.setattr(kr_official, "_resolve_corp_meta", lambda *_a: {"corp_code": "fixture"})
    cached_reads, requests = [], []
    def cached(*args, **kwargs):
        cached_reads.append((args[:2], kwargs["scope"]))
        return {"panels": {"company_overview": {"markdown": f"Fiscal Year End: {month:02}"}}} if month else None
    def request(endpoint, params, **kwargs):
        requests.append((endpoint, params))
        return {"list": [{"rcept_no": "fixture", "sj_nm": "재무상태표", "account_nm": "자산총계", "thstrm_amount": "100"}]}
    monkeypatch.setattr(kr_official, "load_latest_bundle", cached)
    monkeypatch.setattr(kr_official, "_request_json", request)
    rendered = kr_official.get_financial_statement_details_dart("009150.KS", "2026-11-12")
    assert cached_reads == [(("kr", "009150"), "company_overview")]
    assert len(requests) == 1 and requests[0][0] == "fnlttSinglAcntAll.json"
    assert (requests[0][1]["bsns_year"], requests[0][1]["reprt_code"]) == (expected_year, expected_code)
    assert rendered.startswith("## OpenDART detailed financial statements")
    assert "자산총계 = 100 KRW" in rendered
