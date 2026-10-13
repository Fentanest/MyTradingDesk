"""TradingMemoryLog load/decode plain decision-content preservation regression."""

from .memory_log_storage_support import DECISION_BUY, make_log


class TestTradingMemoryLogLoadEntriesDecisionContent:
    def test_decision_content_preserved(self, tmp_path):
        log = make_log(tmp_path)
        log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
        assert log.load_entries()[0]["decision"] == DECISION_BUY.strip()
