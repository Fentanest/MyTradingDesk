from __future__ import annotations

from tradingagents.agents.utils.memory import TradingMemoryLog

from .memory_log_completed_entry_support import _resolve_entry
from .memory_log_storage_support import DECISION_BUY


def test_rotation_prunes_oldest_resolved(tmp_path):
    log = TradingMemoryLog(
        {
            "memory_log_path": str(tmp_path / "trading_memory.md"),
            "memory_log_max_entries": 3,
        }
    )
    for index in range(5):
        _resolve_entry(log, "NVDA", f"2026-01-{index + 1:02d}", DECISION_BUY, f"Lesson {index}.")
    entries = log.load_entries()
    assert len(entries) == 3
    dates = [entry["date"] for entry in entries]
    assert dates == ["2026-01-03", "2026-01-04", "2026-01-05"]
