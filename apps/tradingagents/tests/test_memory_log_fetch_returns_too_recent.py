from __future__ import annotations

from unittest.mock import MagicMock, patch

from tradingagents.graph.trading_graph import TradingAgentsGraph

from .memory_log_returns_fixture_support import _price_df


def test_fetch_returns_too_recent_returns_none_triplet():
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    with patch(
        "tradingagents.graph.trading_graph.load_candle_store_ohlcv",
        return_value=_price_df([100.0]),
    ):
        raw, alpha, days, resolved = TradingAgentsGraph._fetch_returns(
            mock_graph, "NVDA", "2026-04-19"
        )

    assert raw is None and alpha is None and days is None and resolved is None
