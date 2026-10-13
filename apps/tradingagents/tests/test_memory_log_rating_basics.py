"""TradingMemoryLog basic rating-parse regression tests."""

from .memory_log_storage_support import (
    DECISION_BUY,
    DECISION_NO_RATING,
    DECISION_OVERWEIGHT,
    make_log,
)


class TestMemoryLogRatingBasics:
    def test_rating_parsed_buy(self, tmp_path):
        log = make_log(tmp_path)
        log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
        assert log.load_entries()[0]["rating"] == "Buy"

    def test_rating_parsed_overweight(self, tmp_path):
        log = make_log(tmp_path)
        log.store_decision("AAPL", "2026-01-11", DECISION_OVERWEIGHT)
        assert log.load_entries()[0]["rating"] == "Overweight"

    def test_rating_fallback_review(self, tmp_path):
        # v0.5.0 (#1170): an unreadable decision is tagged REVIEW, never a Hold.
        log = make_log(tmp_path)
        log.store_decision("MSFT", "2026-01-12", DECISION_NO_RATING)
        assert log.load_entries()[0]["rating"] == "REVIEW"
