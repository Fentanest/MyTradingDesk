"""TradingAgentsGraph China A-share benchmark-map regression tests."""

from unittest.mock import MagicMock

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_resolve_benchmark_china_a_shares():
    """A-share tickers route to their exchange composite.

    Uses the real default ``benchmark_map`` since A-share support relies on it.
    """
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {
        "benchmark_ticker": None,
        "benchmark_map": DEFAULT_CONFIG["benchmark_map"],
    }

    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "600519.SS") == "000001.SS"
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "000001.SZ") == "399001.SZ"
