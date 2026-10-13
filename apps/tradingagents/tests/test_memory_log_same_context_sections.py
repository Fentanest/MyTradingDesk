"""TradingMemoryLog same-ticker past-context section tests."""

from .memory_log_completed_entry_support import _seed_completed
from .memory_log_storage_support import make_log


def test_get_past_context_same_ticker(tmp_path):
    log = make_log(tmp_path)
    _seed_completed(
        tmp_path,
        "NVDA",
        "2026-01-05",
        "Buy NVDA - AI capex thesis intact.",
        "Directionally correct.",
    )
    ctx = log.get_past_context("NVDA")
    assert "Past analyses of NVDA" in ctx
    assert "Buy NVDA" in ctx
