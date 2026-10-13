"""TradingAgentsGraph unknown-suffix benchmark fallback regression tests."""

from unittest.mock import MagicMock

from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_resolve_benchmark_unknown_suffix_falls_back_to_spy():
    """Unrecognized suffixes fall back to the empty-suffix benchmark."""
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {
        "benchmark_ticker": None,
        "benchmark_map": {"": "SPY", ".T": "^N225"},
    }

    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "FAKE.XX") == "SPY"
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "BRK.B") == "SPY"
