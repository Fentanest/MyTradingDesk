"""TradingMemoryLog store append-order regression."""

from .memory_log_storage_support import DECISION_BUY, DECISION_OVERWEIGHT, make_log


def test_store_appends_not_overwrites(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    log.store_decision("AAPL", "2026-01-11", DECISION_OVERWEIGHT)
    entries = log.load_entries()
    assert len(entries) == 2
    assert entries[0]["ticker"] == "NVDA"
    assert entries[1]["ticker"] == "AAPL"
