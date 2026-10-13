"""TradingMemoryLog batch outcome resolution regression tests."""

from .memory_log_storage_support import DECISION_BUY, DECISION_SELL, make_log


def test_batch_update_resolves_multiple_entries(tmp_path):
    """batch_update_with_outcomes resolves multiple pending entries in one write."""
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-05", DECISION_BUY)
    log.store_decision("NVDA", "2026-01-12", DECISION_SELL)

    updates = [
        {
            "ticker": "NVDA",
            "trade_date": "2026-01-05",
            "raw_return": 0.05,
            "alpha_return": 0.02,
            "holding_days": 5,
            "reflection": "First correct.",
        },
        {
            "ticker": "NVDA",
            "trade_date": "2026-01-12",
            "raw_return": -0.03,
            "alpha_return": -0.01,
            "holding_days": 5,
            "reflection": "Second correct.",
        },
    ]
    log.batch_update_with_outcomes(updates)

    entries = log.load_entries()
    assert len(entries) == 2
    assert all(not entry["pending"] for entry in entries)
    assert entries[0]["reflection"] == "First correct."
    assert entries[1]["reflection"] == "Second correct."
