"""TradingMemoryLog pending-entry past-context exclusion tests."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_get_past_context_pending_excluded(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    assert log.get_past_context("NVDA") == ""
