from __future__ import annotations

from tradingagents.agents.utils.memory import TradingMemoryLog

from .memory_log_completed_entry_support import _resolve_entry
from .memory_log_storage_support import DECISION_BUY, DECISION_OVERWEIGHT


def test_rotation_never_prunes_pending(tmp_path):
    log = TradingMemoryLog(
        {
            "memory_log_path": str(tmp_path / "trading_memory.md"),
            "memory_log_max_entries": 2,
        }
    )
    for index in range(3):
        _resolve_entry(log, "NVDA", f"2026-01-{index + 1:02d}", DECISION_BUY, f"Resolved {index}.")
    log.store_decision("NVDA", "2026-02-01", DECISION_BUY)
    log.store_decision("NVDA", "2026-02-02", DECISION_OVERWEIGHT)
    _resolve_entry(log, "NVDA", "2026-01-04", DECISION_BUY, "Resolved 3.")
    entries = log.load_entries()
    pending = [entry for entry in entries if entry["pending"]]
    resolved = [entry for entry in entries if not entry["pending"]]
    assert len(pending) == 2, "pending entries must never be pruned"
    assert len(resolved) == 2, f"expected 2 resolved after rotation, got {len(resolved)}"
