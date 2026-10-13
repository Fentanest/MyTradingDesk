"""SPLIT-P3F: core history-cache boundary, no disk/backfill/fallback."""
from datetime import UTC, datetime

import pytest
import requests

from tradingagents.dataflows.candle_store import (
    CandleStoreDataError, CandleStoreProvider, CandleStoreRangeError,
    map_candle_store_key,
)


class Response:
    def __init__(self, payload):
        self.payload = payload

    def raise_for_status(self):
        pass

    def json(self):
        return self.payload


class Session:
    def __init__(self, *, health="healthy", verified=True, ts=1787875200):
        self.health, self.verified, self.ts = health, verified, ts
        self.posts, self.gets = [], []

    def get(self, url, **kwargs):
        self.gets.append((url, kwargs))
        return Response({"items": [{"symbol": "IBM", "exchange": "NYS"}]})

    def post(self, url, *, json, timeout):
        self.posts.append((url, json, timeout))
        return Response({"key": json["key"], "health": self.health,
                         "verified": self.verified, "source": "fixture", "reason": "fixture reason",
                         "bars": [{"state": "Closed", "candle": {
                             "ts": self.ts, "open": 100, "high": 102,
                             "low": 99, "close": 101, "volume": 1234}}]})


def test_symbol_mapping_preserves_fork_names():
    assert map_candle_store_key("A005930").symbol == "005930"
    assert map_candle_store_key("005930.KS").symbol == "005930"
    assert map_candle_store_key("^KS11").symbol == "001"
    assert map_candle_store_key("^GSPC").symbol == "SPI@SPX"


def test_core_daily_request_and_dataframe_ignore_local_store(tmp_path):
    path = tmp_path / "us/D/IBM.csv"
    path.parent.mkdir(parents=True)
    path.write_text("corrupt local history must never be read")
    session = Session()
    frame = CandleStoreProvider(tmp_path, "http://core.test", session=session).read(
        "IBM", "2026-08-28", "2026-08-28")
    url, payload, timeout = session.posts[0]
    assert url == "http://core.test/api/history-cache"
    assert payload == {"key": {"market": "us", "axis": "NYS", "symbol": "IBM",
                              "timeframe": "D", "adjusted": True, "session": "regular"},
                       "from": "2026-08-28", "to": "2026-08-28",
                       "as_of": "2026-08-29T04:00:00+00:00", "min_bars": 1}
    assert timeout == 5
    assert session.gets[0][0].endswith("/api/symbols/overseas/search")
    assert frame.index.tz is UTC
    assert frame["Close"].tolist() == frame["Adj Close"].tolist() == [101]
    assert frame.attrs["history_cache"]["health"] == "healthy"


def test_intraday_preserves_market_zone_and_raw_basis():
    session = Session(ts=int(datetime.fromisoformat("2026-08-28T09:00:00+09:00").timestamp()))
    frame = CandleStoreProvider(session=session).read("005930", "2026-08-28", "2026-08-28", timeframe="1m")
    assert str(frame.index.tz) == "Asia/Seoul"
    assert frame.index[0].hour == 9
    assert session.posts[0][1]["key"] == {"market": "kr", "axis": "J", "symbol": "005930",
                                          "timeframe": "1m", "adjusted": False, "session": "J"}


@pytest.mark.parametrize("health,verified", [("gap", True), ("healthy", False)])
def test_unhealthy_or_unverified_bars_are_not_analysis_input(health, verified):
    session = Session(health=health, verified=verified)
    with pytest.raises(CandleStoreRangeError, match=f"health={health}"):
        CandleStoreProvider(session=session).read("005930", "2026-08-28", "2026-08-28")
    assert len(session.posts) == 1


def test_transport_failure_is_explicit_and_no_backfill():
    class Failed(Session):
        def post(self, url, **kwargs):
            assert url.endswith("/api/history-cache")
            raise requests.ConnectionError()
    with pytest.raises(CandleStoreRangeError, match="health=query_failed"):
        CandleStoreProvider(session=Failed()).read("005930", "2026-08-28", "2026-08-28")


def test_malformed_history_and_restored_index_connection():
    with pytest.raises(CandleStoreDataError, match="health=unverified"):
        CandleStoreProvider(session=Session(ts=0)).read("005930", "2026-08-28", "2026-08-28")
    session = Session()
    provider = CandleStoreProvider(session=session)
    expected = {"^KS11": ("J", "0001"), "KOSPI": ("J", "0001"),
                "^KQ11": ("J", "1001"), "KOSDAQ": ("J", "1001"),
                "KOSPI200": ("J", "2001"),
                "^GSPC": ("SPI", "SPI@SPX"), "SPX": ("SPI", "SPI@SPX"),
                "SPX500": ("SPI", "SPI@SPX"), "US500": ("SPI", "SPI@SPX"),
                "^IXIC": ("NAS", "NAS@IXIC"), "COMP": ("NAS", "NAS@IXIC"),
                "^DJI": ("DJI", "DJI@DJI"), "^SOX": ("USI", "USI@SOXX"),
                "^SOXX": ("USI", "USI@SOXX")}
    for alias, (axis, symbol) in expected.items():
        frame = provider.read(alias, "2026-08-28", "2026-08-28")
        assert frame["Close"].tolist() == [101]
        assert session.posts[-1][1]["key"]["axis"] == axis
        assert session.posts[-1][1]["key"]["symbol"] == symbol
    assert session.gets == []
    with pytest.raises(CandleStoreRangeError, match="provider_not_provided.*no annual bars"):
        provider.read("^SOX", "2026-08-28", "2026-08-28", timeframe="Y")
