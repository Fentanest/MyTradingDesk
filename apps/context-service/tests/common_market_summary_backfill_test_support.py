from __future__ import annotations

from service.providers.common import normalize_bundle_contract


def normalize_bundle_with_official_snapshot_backfill():
    return normalize_bundle_contract(
        {
            "market": "us",
            "analyst_blocks": {
                "market": {
                    "microstructure_block": (
                        "## US order-book snapshot for AAPL\n\n"
                        "- Source: open-trading-api -> Korea Investment & Securities Overseas Price API\n"
                        "- Current price / currency: 201.5 / USD\n\n"
                        "### 10-level ladder\n"
                        "- L1: bid 201.4 x 50 | ask 201.6 x 42\n"
                    )
                }
            },
            "panels": {},
        }
    )
