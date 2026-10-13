from __future__ import annotations

from us_stocktwits_test_support import render_stocktwits_messages


def test_fetch_stocktwits_messages_formats_summary(monkeypatch):
    payload = render_stocktwits_messages(monkeypatch)

    assert "Bullish: 1 (50%)" in payload
    assert "Bearish: 1 (50%)" in payload
    assert "@bull_one" in payload
    assert "@bear_two" in payload
