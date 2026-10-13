from __future__ import annotations

from common_market_summary_cards_test_support import build_sample_market_summary_cards


def test_build_market_summary_cards_structures_official_snapshot_ladder():
    cards = build_sample_market_summary_cards()

    assert cards[0]["id"] == "official_snapshot"
    assert cards[0]["sections"][1]["ladder_rows"][0]["level"] == "L1"
