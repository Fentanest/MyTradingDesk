from __future__ import annotations

from common_market_summary_backfill_test_support import (
    normalize_bundle_with_official_snapshot_backfill,
)


def test_normalize_bundle_contract_backfills_market_summary_cards():
    normalized = normalize_bundle_with_official_snapshot_backfill()

    assert normalized["market_summary_cards"][0]["id"] == "official_snapshot"
    assert normalized["market_summary_cards"][0]["sections"][1]["ladder_rows"][0]["ask_price"] == "201.6"
