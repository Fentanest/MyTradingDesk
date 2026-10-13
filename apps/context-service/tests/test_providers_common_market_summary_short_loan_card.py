from __future__ import annotations

from common_market_summary_cards_test_support import build_sample_market_summary_cards


def test_build_market_summary_cards_extracts_short_loan_links():
    cards = build_sample_market_summary_cards()

    assert cards[1]["id"] == "short_loan"
    assert cards[1]["links"][0]["href"].startswith("https://finance.naver.com/item/short_trade.naver")
