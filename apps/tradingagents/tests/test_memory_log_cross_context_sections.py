"""TradingMemoryLog cross-ticker past-context section tests."""

from .memory_log_completed_entry_support import _seed_completed
from .memory_log_storage_support import make_log


def test_get_past_context_cross_ticker(tmp_path):
    log = make_log(tmp_path)
    _seed_completed(tmp_path, "AAPL", "2026-01-05", "Buy AAPL - Services growth.", "Correct.")
    ctx = log.get_past_context("NVDA")
    assert "Recent cross-ticker lessons" in ctx
    assert "Past analyses of NVDA" not in ctx
