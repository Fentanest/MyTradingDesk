"""Pending-entry completion regression tests for TradingAgentsGraph."""

from unittest.mock import MagicMock

from tradingagents.graph.trading_graph import TradingAgentsGraph

from .memory_log_storage_support import DECISION_BUY, make_log


def test_resolve_pending_marks_entry_completed(tmp_path):
    """After resolve, pending entries clear and reflection/returns are written back."""
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-05", DECISION_BUY)
    mock_reflector = MagicMock()
    mock_reflector.reflect_on_final_decision.return_value = "Momentum confirmed."
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.memory_log = log
    mock_graph.reflector = mock_reflector
    mock_graph._fetch_returns = MagicMock(return_value=(0.05, 0.02, 5, "2026-01-12"))
    mock_graph.config = {}  # v0.5.0 reads holding_period_days from config

    TradingAgentsGraph._resolve_pending_entries(mock_graph, "NVDA")

    assert log.get_pending_entries() == []
    entries = log.load_entries()
    assert len(entries) == 1
    assert entries[0]["pending"] is False
    assert entries[0]["reflection"] == "Momentum confirmed."
    assert "+5.0%" in entries[0]["raw"]
    assert "+2.0%" in entries[0]["alpha"]
    assert entries[0]["resolved"] == "2026-01-12"
