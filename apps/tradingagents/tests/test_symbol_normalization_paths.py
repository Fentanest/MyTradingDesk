"""Symbol normalization remains on the yfinance identity/news paths.

Price outcome resolution has moved to the candle store and is tested here as a
separate raw-symbol boundary; yfinance normalization remains valid only for the
non-price identity/news calls.
"""
import pandas as pd

import tradingagents.agents.utils.agent_utils as au
import tradingagents.dataflows.yfinance_news as ynews
import tradingagents.graph.trading_graph as tg
from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_identity_lookup_normalizes_symbol(monkeypatch):
    seen = {}

    class FakeTicker:
        def __init__(self, symbol):
            seen["symbol"] = symbol

        @property
        def info(self):
            return {"longName": "Gold Futures", "quoteType": "FUTURE"}

    monkeypatch.setattr(au.yf, "Ticker", FakeTicker)
    au.resolve_instrument_identity.cache_clear()

    identity = au.resolve_instrument_identity("XAUUSD")

    assert seen["symbol"] == "GC=F"  # normalized, not the raw broker symbol
    assert identity.get("company_name") == "Gold Futures"


def test_fetch_returns_uses_candle_store_provider(monkeypatch):
    queried = []

    def read(symbol, *_args):
        queried.append(symbol)
        prices = [100.0, 101.0, 102.0, 103.0, 104.0, 105.0, 106.0]
        idx = pd.date_range(start="2025-01-02", periods=len(prices), freq="D")
        return pd.DataFrame({"Close": prices}, index=idx)

    monkeypatch.setattr(tg, "load_candle_store_ohlcv", read)

    # _fetch_returns does not use ``self``; call unbound to avoid building the graph.
    raw, alpha, days, resolved = TradingAgentsGraph._fetch_returns(
        None, "005930.KS", "2025-01-02", holding_days=5, benchmark="^KS11"
    )

    assert queried == ["005930.KS", "^KS11"]
    assert raw is not None and days is not None
    assert resolved == "2025-01-08"  # resolution date recorded (#1251)


def test_news_lookup_normalizes_symbol(monkeypatch):
    seen = {}

    class FakeTicker:
        def __init__(self, symbol):
            seen["symbol"] = symbol

        def get_news(self, count):
            return []

    class FakeSearch:
        def __init__(self, query, **k):
            seen["searched"] = query
            self.news = [{"title": "Gold", "publisher": "P", "link": "l",
                          "providerPublishTime": 1736150400, "relatedTickers": ["GC=F"]}]
            self.quotes = [{"symbol": "GC=F"}]

    monkeypatch.setattr(ynews.yf, "Ticker", FakeTicker)
    monkeypatch.setattr(ynews.yf, "Search", FakeSearch)
    monkeypatch.setattr(ynews, "yf_retry", lambda fn: fn())

    out = ynews.get_news_yfinance("XAUUSD", "2025-01-01", "2025-01-10")

    assert seen["symbol"] == "GC=F"   # news queried with the canonical symbol
    assert seen["searched"] == "GC=F"
    assert "XAUUSD" in out            # the user's ticker stays in the report
    assert "GC=F" in out              # provenance noted
