from __future__ import annotations

from unittest.mock import MagicMock, patch

import pandas as pd

from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_fetch_returns_delisted_symbol_returns_none_triplet():
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    with patch(
        "tradingagents.graph.trading_graph.load_candle_store_ohlcv",
        return_value=pd.DataFrame({"Close": []}),
    ):
        raw, alpha, days, resolved = TradingAgentsGraph._fetch_returns(
            mock_graph, "XXXXXFAKE", "2026-01-10"
        )

    assert raw is None and alpha is None and days is None and resolved is None
