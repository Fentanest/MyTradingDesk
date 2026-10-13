"""TradingMemoryLog outcome tag-replacement regression tests."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_update_replaces_pending_tag_with_return_fields(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    log.update_with_outcome("NVDA", "2026-01-10", 0.042, 0.021, 5, "Momentum confirmed.")

    text = (tmp_path / "trading_memory.md").read_text(encoding="utf-8")
    assert "[2026-01-10 | NVDA | Buy | pending]" not in text
    assert "+4.2%" in text
    assert "+2.1%" in text
    assert "5d" in text
