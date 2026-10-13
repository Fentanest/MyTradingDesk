"""TradingMemoryLog pending-tag write-format regression tests."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_store_decision_writes_pending_tag(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)

    text = (tmp_path / "trading_memory.md").read_text(encoding="utf-8")
    assert "[2026-01-10 | NVDA | Buy | pending]" in text
