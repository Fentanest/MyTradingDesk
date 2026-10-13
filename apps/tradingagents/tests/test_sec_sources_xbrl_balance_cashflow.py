import pytest

from .sec_sources_xbrl_render_support import render_sec_xbrl_details


@pytest.mark.unit
def test_get_financial_statement_details_sec_renders_profitability_balance_and_cashflow(monkeypatch):
    result = render_sec_xbrl_details(monkeypatch)

    assert "Operating income = $42,800,000,000" in result
    assert "Total assets = $366,800,000,000" in result
    assert "Operating cash flow = $38,900,000,000" in result
