from __future__ import annotations

from tradingagents.dataflows.market_profile import infer_market_profile, is_korean_market_ticker


def test_plain_six_digit_ticker_is_treated_as_korean_market() -> None:
    assert infer_market_profile("005930") == "kr"
    assert is_korean_market_ticker("005930") is True
