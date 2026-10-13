"""TradingMemoryLog multi-entry load ordering regression."""

from .memory_log_storage_support import (
    DECISION_BUY,
    DECISION_NO_RATING,
    DECISION_OVERWEIGHT,
    make_log,
)


def test_load_entries_multiple(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    log.store_decision("AAPL", "2026-01-11", DECISION_OVERWEIGHT)
    log.store_decision("MSFT", "2026-01-12", DECISION_NO_RATING)
    entries = log.load_entries()
    assert len(entries) == 3
    assert [entry["ticker"] for entry in entries] == ["NVDA", "AAPL", "MSFT"]
