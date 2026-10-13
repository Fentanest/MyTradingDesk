"""TradingMemoryLog outcome no-log-path regression tests."""

from tradingagents.agents.utils.memory import TradingMemoryLog


def test_update_is_noop_when_no_log_path():
    log = TradingMemoryLog(config=None)
    log.update_with_outcome("NVDA", "2026-01-10", 0.05, 0.02, 5, "Reflection")
