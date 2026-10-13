from __future__ import annotations

from app_context_financial_statement_test_support import fetch_financials_payload


def test_financial_panel_endpoint_restores_statement_format(monkeypatch):
    payload = fetch_financials_payload(monkeypatch)

    assert payload["meta"]["statement_format"]["unit_label"] == "백만원"
    assert payload["meta"]["statement_format"]["currency"] == "KRW"
    assert payload["statement_format"]["unit_label"] == "백만원"
    assert payload["statement_groups"][0]["statement"] == "재무상태표"
    assert payload["statement_groups"][0]["metrics"][0]["label"] == "자산총계"
