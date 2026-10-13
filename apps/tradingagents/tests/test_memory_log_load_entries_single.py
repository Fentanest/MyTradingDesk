"""TradingMemoryLog single-entry load regression."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_load_entries_single(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    entries = log.load_entries()
    assert len(entries) == 1
    entry = entries[0]
    assert entry["date"] == "2026-01-10"
    assert entry["ticker"] == "NVDA"
    assert entry["rating"] == "Buy"
    assert entry["pending"] is True
    assert entry["raw"] is None
