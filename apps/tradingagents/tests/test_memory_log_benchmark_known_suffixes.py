"""TradingAgentsGraph known-suffix benchmark-map regression tests."""

from unittest.mock import MagicMock

from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_resolve_benchmark_known_suffixes():
    """Known suffixes route to their regional benchmark index."""
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {
        "benchmark_ticker": None,
        "benchmark_map": {
            ".T": "^N225",
            ".HK": "^HSI",
            ".NS": "^NSEI",
            ".L": "^FTSE",
            ".TO": "^GSPTSE",
            ".AX": "^AXJO",
            ".BO": "^BSESN",
            "": "SPY",
        },
    }

    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "7203.T") == "^N225"
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "0700.HK") == "^HSI"
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "RELIANCE.NS") == "^NSEI"
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "AZN.L") == "^FTSE"
