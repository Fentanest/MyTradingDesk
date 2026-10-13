import pytest

from .sec_sources_xbrl_render_support import render_sec_xbrl_details


@pytest.mark.unit
def test_get_financial_statement_details_sec_renders_revenue_and_previous_period(monkeypatch):
    result = render_sec_xbrl_details(monkeypatch)

    assert "Official SEC XBRL detailed financial statements for AAPL" in result
    assert "Filing form: 10-Q" in result
    assert "Revenue = $124,300,000,000" in result
    assert "prev: $119,600,000,000 @ 2025-09-30" in result
