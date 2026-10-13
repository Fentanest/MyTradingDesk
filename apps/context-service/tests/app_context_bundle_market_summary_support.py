from __future__ import annotations


def build_fake_market_summary_cards() -> list[dict]:
    return [
        {
            "id": "official_snapshot",
            "title": "공식 거래 스냅샷",
            "sections": [
                {
                    "title": "KIS current price snapshot for 005930.KS",
                    "metrics": [{"label": "Current price", "value": "70000"}],
                }
            ],
        }
    ]
