"""TradingMemoryLog same-ticker past-context section placement regression."""

from .memory_log_completed_entry_support import _resolve_entry
from .memory_log_storage_support import DECISION_BUY, DECISION_SELL, make_log


def test_same_ticker_prioritised(tmp_path):
    """Same-ticker entries stay in the same-ticker block before cross-ticker lessons."""
    log = make_log(tmp_path)
    _resolve_entry(log, "NVDA", "2026-01-05", DECISION_BUY, "Momentum confirmed.")
    _resolve_entry(log, "AAPL", "2026-01-06", DECISION_SELL, "Overvalued.")
    result = log.get_past_context("NVDA")
    assert "Past analyses of NVDA" in result
    assert "Recent cross-ticker lessons" in result
    same_block, cross_block = result.split("Recent cross-ticker lessons")
    assert "NVDA" in same_block
    assert "AAPL" in cross_block
