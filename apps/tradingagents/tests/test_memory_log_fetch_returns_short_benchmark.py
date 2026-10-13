from __future__ import annotations

from unittest.mock import MagicMock, patch

from tradingagents.graph.trading_graph import TradingAgentsGraph

from .memory_log_returns_fixture_support import _price_df


class TestMemoryLogFetchReturnsShortBenchmark:
    def test_fetch_returns_spy_shorter_than_stock(self):
        stock_prices = [100.0, 102.0, 104.0, 103.0, 105.0, 106.0]
        spy_prices = [400.0, 402.0, 403.0]
        mock_graph = MagicMock(spec=TradingAgentsGraph)
        with patch(
            "tradingagents.graph.trading_graph.load_candle_store_ohlcv"
        ) as read:
            read.side_effect = lambda symbol, *_args: _price_df(
                spy_prices if symbol == "SPY" else stock_prices
            )
            raw, alpha, days, resolved = TradingAgentsGraph._fetch_returns(
                mock_graph, "NVDA", "2026-01-05"
            )
        assert raw is None and alpha is None and days is None and resolved is None
