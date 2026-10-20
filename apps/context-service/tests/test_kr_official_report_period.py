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
