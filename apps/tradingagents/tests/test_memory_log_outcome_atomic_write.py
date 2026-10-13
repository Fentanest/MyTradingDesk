"""TradingMemoryLog outcome atomic-write regression tests."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_update_overwrites_stale_tmp_file(tmp_path):
    """A pre-existing .tmp file is overwritten and removed after update."""
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    stale_tmp = tmp_path / "trading_memory.tmp"
    stale_tmp.write_text("GARBAGE CONTENT - should be overwritten", encoding="utf-8")

    log.update_with_outcome("NVDA", "2026-01-10", 0.042, 0.021, 5, "Correct.")

    assert not stale_tmp.exists()
    entries = log.load_entries()
    assert len(entries) == 1
    assert entries[0]["reflection"] == "Correct."
    assert entries[0]["pending"] is False
