from __future__ import annotations


def build_sample_official_snapshot_block() -> str:
    return (
        "## KIS current price snapshot for 005930.KS\n\n"
        "- Source: open-trading-api -> Korea Investment & Securities Open API\n"
        "- Current price: 12345\n"
        "- Volume: 67890\n\n"
        "### 10-level ladder\n"
        "- L1: bid 12300 x 10 | ask 12350 x 20\n"
        "- L2: bid 12290 x 30 | ask 12360 x 40\n"
    )
