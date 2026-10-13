"""TradingAgentsGraph case-insensitive benchmark-map regression tests."""

from unittest.mock import MagicMock

from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_resolve_benchmark_suffix_matching_is_case_insensitive():
    """Suffix matching is case-insensitive for lowercase exchange codes."""
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {
        "benchmark_ticker": None,
        "benchmark_map": {".T": "^N225", "": "SPY"},
    }

    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "7203.t") == "^N225"
