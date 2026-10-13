import pytest

from tradingagents.agents.utils.fundamental_data_tools import (
    get_official_financial_statement_details_cross_market,
)


@pytest.mark.unit
def test_official_financial_statement_details_cross_market_routes_by_ticker(monkeypatch):
    monkeypatch.setattr(
        "tradingagents.agents.utils.fundamental_data_tools.get_financial_statement_details_dart",
        lambda ticker, curr_date=None: f"KR:{ticker}:{curr_date}",
    )
    monkeypatch.setattr(
        "tradingagents.agents.utils.fundamental_data_tools.get_financial_statement_details_sec",
        lambda ticker, curr_date=None: f"US:{ticker}:{curr_date}",
    )

    assert (
        get_official_financial_statement_details_cross_market("005930.KS", "2026-05-22")
        == "KR:005930.KS:2026-05-22"
    )
    assert (
        get_official_financial_statement_details_cross_market("AAPL", "2026-05-22")
        == "US:AAPL:2026-05-22"
    )
