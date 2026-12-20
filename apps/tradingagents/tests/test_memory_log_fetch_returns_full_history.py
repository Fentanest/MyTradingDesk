from __future__ import annotations

from unittest.mock import MagicMock, patch

from tradingagents.graph.trading_graph import TradingAgentsGraph

from .memory_log_returns_fixture_support import _price_df


class TestMemoryLogFetchReturnsFullHistory:
    def test_fetch_returns_valid_ticker(self):
        stock_prices = [100.0, 102.0, 104.0, 103.0, 105.0, 106.0, 107.0]
        spy_prices = [400.0, 402.0, 404.0, 403.0, 405.0, 406.0, 407.0]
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
        assert raw is not None and alpha is not None and days is not None
        assert isinstance(raw, float) and isinstance(alpha, float) and isinstance(days, int)
        assert days == 5
        assert resolved == "2026-01-13"
