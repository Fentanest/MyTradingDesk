from __future__ import annotations

from common_market_summary_cards_test_support import build_sample_market_summary_cards


def test_build_market_summary_cards_extracts_derivatives_source_link():
    cards = build_sample_market_summary_cards()

    assert cards[2]["id"] == "derivatives"
    assert cards[2]["sections"][1]["links"][0]["label"] == "KRX 원문"
