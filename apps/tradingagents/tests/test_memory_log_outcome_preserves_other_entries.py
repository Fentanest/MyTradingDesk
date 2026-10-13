"""TradingMemoryLog outcome preservation regression tests."""

from .memory_log_storage_support import DECISION_BUY, DECISION_SELL, make_log


def test_update_preserves_other_entries(tmp_path):
    """Only the matching entry is modified; all other entries remain unchanged."""
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    log.store_decision("AAPL", "2026-01-11", "Rating: Hold\nHold AAPL.")
    log.store_decision("MSFT", "2026-01-12", DECISION_SELL)

    log.update_with_outcome("AAPL", "2026-01-11", 0.01, -0.01, 5, "Neutral result.")

    entries = log.load_entries()
    assert len(entries) == 3
    nvda, aapl, msft = entries
    assert nvda["ticker"] == "NVDA" and nvda["pending"] is True
    assert aapl["ticker"] == "AAPL" and aapl["pending"] is False
    assert aapl["reflection"] == "Neutral result."
    assert msft["ticker"] == "MSFT" and msft["pending"] is True
