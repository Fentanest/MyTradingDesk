"""Pending-entry ticker-filter regression tests for TradingAgentsGraph."""

from unittest.mock import MagicMock

from tradingagents.graph.trading_graph import TradingAgentsGraph

from .memory_log_storage_support import DECISION_BUY, make_log


def test_resolve_pending_skips_other_tickers(tmp_path):
    """Pending AAPL entry is not resolved when the run is for NVDA."""
    log = make_log(tmp_path)
    log.store_decision("AAPL", "2026-01-10", DECISION_BUY)
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.memory_log = log
    mock_graph._fetch_returns = MagicMock(return_value=(0.05, 0.02, 5))

    TradingAgentsGraph._resolve_pending_entries(mock_graph, "NVDA")

    mock_graph._fetch_returns.assert_not_called()
    assert len(log.get_pending_entries()) == 1
