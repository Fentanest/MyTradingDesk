"""TradingMemoryLog no-log-path regression tests."""

from tradingagents.agents.utils.memory import TradingMemoryLog

from .memory_log_storage_support import DECISION_BUY


def test_no_log_path_is_noop():
    log = TradingMemoryLog(config=None)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    assert log.load_entries() == []
    assert log.get_past_context("NVDA") == ""
