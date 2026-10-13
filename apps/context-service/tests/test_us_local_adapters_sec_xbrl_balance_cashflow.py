from __future__ import annotations

from us_sec_xbrl_render_support import render_sec_xbrl_details


def test_get_financial_statement_details_sec_renders_balance_and_cashflow_items(monkeypatch):
    rendered = render_sec_xbrl_details(monkeypatch)

    assert "Operating income = $42,800,000,000" in rendered
    assert "Total assets = $366,800,000,000" in rendered
    assert "Operating cash flow = $38,900,000,000" in rendered
