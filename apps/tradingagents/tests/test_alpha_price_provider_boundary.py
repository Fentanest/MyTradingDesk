"""C4 boundary: keep Alpha research surfaces, reject it as a price provider."""

from tradingagents.dataflows import interface


def test_alpha_vantage_is_not_a_stock_or_indicator_provider():
    assert set(interface.VENDOR_METHODS["get_stock_data"]) == {"candle_store"}
    assert set(interface.VENDOR_METHODS["get_indicators"]) == {"candle_store"}


def test_alpha_vantage_non_price_research_providers_remain_available():
    for method in (
        "get_fundamentals",
        "get_balance_sheet",
        "get_cashflow",
        "get_income_statement",
        "get_news",
        "get_global_news",
        "get_insider_transactions",
    ):
        assert "alpha_vantage" in interface.VENDOR_METHODS[method]

    advanced = (
        interface.__file__.replace("interface.py", "advanced_market_data.py")
    )
    with open(advanced, encoding="utf-8") as source:
        assert "EARNINGS_CALL_TRANSCRIPT" in source.read()
