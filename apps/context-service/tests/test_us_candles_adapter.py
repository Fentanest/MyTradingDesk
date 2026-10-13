from test_candle_store_provider import Response, Session

from service.providers.adapters import candle_store, us_candles


def test_us_daily_candles_use_core_cache_and_exact_exchange(monkeypatch):
    session = Session()
    def get(url, **kwargs):
        assert url.endswith("/api/symbols/overseas/search")
        assert kwargs["params"]["q"] == "SPY"
        return Response({"items": [{"symbol": "SPY", "exchange": "AMS"}]})
    monkeypatch.setattr(candle_store.requests, "get", get)
    monkeypatch.setattr(candle_store.requests, "post", session.post)
    frame = us_candles.fetch_us_daily_candles("SPY", period="6mo", curr_date="2026-08-28")
    assert session.calls[0][0].endswith("/api/history-cache")
    assert session.calls[0][1]["key"]["axis"] == "AMS"
    assert session.calls[0][1]["to"] == "2026-08-28"
    assert frame.index.tz is None
    assert list(frame["Close"]) == [101]
