"""TradingAgentsGraph US-default benchmark regression tests for memory logs."""

from unittest.mock import MagicMock

from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_resolve_benchmark_us_ticker_defaults_to_spy():
    """US tickers (no dotted suffix) take the empty-suffix entry."""
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {
        "benchmark_ticker": None,
        "benchmark_map": {"": "SPY", ".T": "^N225"},
    }

    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "NVDA") == "SPY"
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "AAPL") == "SPY"
