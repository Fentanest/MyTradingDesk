from __future__ import annotations

from us_sec_xbrl_render_support import render_sec_xbrl_details


def test_get_financial_statement_details_sec_renders_revenue_and_prev_period(monkeypatch):
    rendered = render_sec_xbrl_details(monkeypatch)

    assert "Official SEC XBRL detailed financial statements for AAPL" in rendered
    assert "Filing form: 10-Q" in rendered
    assert "Revenue = $124,300,000,000" in rendered
    assert "prev: $119,600,000,000 @ 2025-09-30" in rendered
