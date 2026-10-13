"""SPLIT-P3F: independent context boundary and visible analysis failure."""
from datetime import datetime

from service.providers.adapters.candle_store import (
    CandleStoreRangeError,
    ContextCandleStore,
    map_daily_key,
)


class Response:
    def __init__(self, payload):
        self.payload = payload

    def raise_for_status(self):
        pass

    def json(self):
        return self.payload


class Session:
    def __init__(self, health="healthy"):
        self.health, self.calls = health, []

    def post(self, url, *, json, timeout):
        self.calls.append((url, json))
        return Response({"key": json["key"], "health": self.health, "verified": True,
                         "reason": "fixture gap", "source": "kis",
                         "bars": [{"state": "Closed", "candle": {
                             "ts": int(datetime.fromisoformat("2026-08-28T00:00:00+00:00").timestamp()),
                             "open": 100, "high": 102, "low": 99, "close": 101, "volume": 1234}}]})


def test_context_symbol_mapping_keeps_existing_aliases():
    assert map_daily_key("005930.KS").symbol == "005930"
    assert map_daily_key("^KS11").symbol == "001"
    assert map_daily_key("^KQ11").symbol == "301"
    assert map_daily_key("^SOX").symbol == "USI@SOXX"


def test_context_uses_core_key_and_utc_frame_without_store(tmp_path):
    session = Session()
    frame = ContextCandleStore(tmp_path, "http://core.test", session=session).read_daily(
        "^KS11", "2026-08-28", "2026-08-28")
    url, payload = session.calls[0]
    assert url == "http://core.test/api/history-cache"
    assert payload["key"] == {"market": "kr", "axis": "J", "symbol": "0001",
                              "timeframe": "D", "adjusted": True, "session": "J"}
    assert payload["from"] == payload["to"] == "2026-08-28"
    assert payload["as_of"] == "2026-08-28T15:00:00+00:00"
    assert payload["min_bars"] == 1
    assert str(frame.index.tz) == "UTC"
    assert frame["Close"].tolist() == [101]


def test_unhealthy_cache_is_visible_to_direct_analysis_consumers(monkeypatch):
    from service.providers.adapters import (
        kr_index,
        kr_macro_linkage,
        kr_technical,
        us_finance,
    )
    def fail(*args, **kwargs):
        raise CandleStoreRangeError(map_daily_key("^KS11"), datetime(2026, 8, 28).date(),
                                    datetime(2026, 8, 28).date(), "gap", "fixture gap")
    monkeypatch.setattr(ContextCandleStore, "read_daily", fail)
    monkeypatch.setattr(us_finance, "fetch_us_daily_candles", fail)
    assert "health=gap" in kr_technical.get_kr_technical_indicators("005930", "2026-08-28")
    assert "health=gap" in us_finance.get_technical_indicators("IBM", "2026-08-28")
    bundle = kr_macro_linkage.fetch_kr_index_daily(analysis_date="2026-08-28", start_date="2026-08-28")
    assert not bundle.daily and all("health=gap" in x for x in bundle.missing)
    assert "health=gap" in kr_index._fetch_sox_snapshot("2026-08-28")["unavailable"]


def test_context_sox_connection_reaches_analysis(monkeypatch):
    from service.providers.adapters import kr_index
    session = Session()
    monkeypatch.setattr(kr_index, "ContextCandleStore", lambda: ContextCandleStore(session=session))
    snapshot = kr_index._fetch_sox_snapshot("2026-08-28")
    assert snapshot["close"] == 101
    assert "unavailable" not in snapshot
    assert session.calls[0][1]["key"] == {
        "market": "us", "axis": "USI", "symbol": "USI@SOXX",
        "timeframe": "D", "adjusted": True, "session": "regular"}
