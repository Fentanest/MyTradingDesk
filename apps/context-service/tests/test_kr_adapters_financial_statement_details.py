from __future__ import annotations

from kr_financial_statement_details_test_support import render_financial_statement_details_dart


def test_get_financial_statement_details_dart_renders_local_payload(monkeypatch):
    rendered = render_financial_statement_details_dart(monkeypatch)

    assert "OpenDART detailed financial statements for 005930.KS" in rendered
    assert "자산총계 = 1000 KRW" in rendered
    assert "매출액 = 500 KRW" in rendered
