"""TradingMemoryLog parsed-entry outcome regression tests."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_update_appends_reflection_to_loaded_entry(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    log.update_with_outcome("NVDA", "2026-01-10", 0.042, 0.021, 5, "Momentum confirmed.")

    entries = log.load_entries()
    assert len(entries) == 1
    entry = entries[0]
    assert entry["pending"] is False
    assert entry["reflection"] == "Momentum confirmed."
    assert entry["decision"] == DECISION_BUY.strip()
