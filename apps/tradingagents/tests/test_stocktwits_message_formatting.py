import tradingagents.dataflows.stocktwits as stocktwits_module


def test_fetch_stocktwits_messages_formats_payload(monkeypatch):
    monkeypatch.setattr(
        stocktwits_module,
        "fetch_stocktwits_payload",
        lambda ticker, timeout=10.0: {
            "messages": [
                {
                    "created_at": "2026-05-22T09:00:00Z",
                    "body": "Still bullish on NVDA earnings momentum.",
                    "user": {"username": "alpha"},
                    "entities": {"sentiment": {"basic": "Bullish"}},
                },
                {
                    "created_at": "2026-05-22T09:05:00Z",
                    "body": "Watching for a pullback first.",
                    "user": {"username": "beta"},
                    "entities": {"sentiment": {"basic": "Bearish"}},
                },
            ]
        },
    )

    block = stocktwits_module.fetch_stocktwits_messages("nvda", limit=2)

    assert "Bullish: 1 (50%)" in block
    assert "Bearish: 1 (50%)" in block
    assert "@alpha" in block
    assert "@beta" in block
