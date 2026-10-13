from __future__ import annotations

from tradingagents.agents.utils.memory import TradingMemoryLog

from .memory_log_completed_entry_support import _resolve_entry
from .memory_log_storage_support import DECISION_BUY


class TestMemoryLogRotationUnderCap:
    def test_rotation_under_cap_is_noop(self, tmp_path):
        log = TradingMemoryLog(
            {
                "memory_log_path": str(tmp_path / "trading_memory.md"),
                "memory_log_max_entries": 10,
            }
        )
        for index in range(3):
            _resolve_entry(log, "NVDA", f"2026-01-{index + 1:02d}", DECISION_BUY, f"Lesson {index}.")
        assert len(log.load_entries()) == 3
