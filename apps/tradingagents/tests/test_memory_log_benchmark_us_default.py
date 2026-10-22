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


def test_resolve_benchmark_bare_korean_code_is_unconfirmed_not_spy():
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {"benchmark_ticker": None, "benchmark_map": {"": "SPY", ".KS": "^KS11"}}

    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "247540") is None
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "247540.KS") == "^KS11"


def test_unconfirmed_benchmark_still_records_watch_bot_fill_result():
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.memory_log = MagicMock()
    mock_graph.config = {}
    mock_graph.memory_log.get_pending_entries.return_value = [
        {"ticker": "247540", "date": "2026-07-01", "run_id": "r1", "decision": "BUY"}
    ]
    mock_graph._resolve_benchmark.return_value = None
    mock_graph._fetch_watch_bot_outcome.return_value = {
        "raw_return_pct": 2.0, "holding_seconds": 86400, "realized_pnl": 10,
        "currency": "KRW", "source": "fill",
    }
    mock_graph.memory_log.update_with_realized_execution.return_value = True

    TradingAgentsGraph._resolve_pending_entries(mock_graph, "247540")

    mock_graph.memory_log.update_with_realized_execution.assert_called_once()
    mock_graph._fetch_returns.assert_not_called()
