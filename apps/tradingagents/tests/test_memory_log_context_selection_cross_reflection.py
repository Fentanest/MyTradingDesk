"""TradingMemoryLog cross-ticker reflection-only section regression."""

from .memory_log_completed_entry_support import _resolve_entry
from .memory_log_storage_support import DECISION_SELL, make_log


def test_cross_ticker_reflection_only(tmp_path):
    """Cross-ticker context surfaces only the REFLECTION text, not the raw DECISION."""
    log = make_log(tmp_path)
    _resolve_entry(log, "AAPL", "2026-01-06", DECISION_SELL, "Overvalued correction.")
    result = log.get_past_context("NVDA")
    assert "Overvalued correction." in result
    assert "Exit position immediately." not in result
