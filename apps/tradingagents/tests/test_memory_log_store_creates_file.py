"""TradingMemoryLog store/create file regression."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_store_creates_file(tmp_path):
    log = make_log(tmp_path)
    assert not (tmp_path / "trading_memory.md").exists()
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    assert (tmp_path / "trading_memory.md").exists()
