"""TradingMemoryLog store idempotency regression."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_store_decision_idempotent(tmp_path):
    """Calling store_decision twice with same (ticker, date) stores only one entry."""
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    assert len(log.load_entries()) == 1
