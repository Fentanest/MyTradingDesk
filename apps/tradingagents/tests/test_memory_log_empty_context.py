"""TradingMemoryLog empty past-context regression tests."""

from .memory_log_storage_support import make_log


def test_get_past_context_empty(tmp_path):
    log = make_log(tmp_path)
    assert log.get_past_context("NVDA") == ""
