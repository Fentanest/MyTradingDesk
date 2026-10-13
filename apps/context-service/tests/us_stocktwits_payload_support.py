from __future__ import annotations


def build_stocktwits_payload() -> dict[str, object]:
    return {
        "messages": [
            {
                "created_at": "2026-05-23T09:00:00Z",
                "user": {"username": "bull_one"},
                "entities": {"sentiment": {"basic": "Bullish"}},
                "body": "Still long NVDA.",
            },
            {
                "created_at": "2026-05-23T09:01:00Z",
                "user": {"username": "bear_two"},
                "entities": {"sentiment": {"basic": "Bearish"}},
                "body": "Watching for pullback.",
            },
        ]
    }
