"""TradingMemoryLog pending-entry listing regression tests."""

from .memory_log_completed_entry_support import _seed_completed
from .memory_log_storage_support import DECISION_BUY, make_log


def test_get_pending_returns_pending_only(tmp_path):
    log = make_log(tmp_path)
    _seed_completed(tmp_path, "NVDA", "2026-01-05", "Buy NVDA.", "Correct.")
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    pending = log.get_pending_entries()
    assert len(pending) == 1
    assert pending[0]["ticker"] == "NVDA"
    assert pending[0]["date"] == "2026-01-10"
