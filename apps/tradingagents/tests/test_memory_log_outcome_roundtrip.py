"""TradingMemoryLog outcome roundtrip regression tests."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_formatting_roundtrip_after_update(tmp_path):
    """All fields remain intact and markdown spacing is preserved after update."""
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    log.update_with_outcome("NVDA", "2026-01-10", 0.042, 0.021, 5, "Momentum confirmed.")

    entries = log.load_entries()
    assert len(entries) == 1
    entry = entries[0]
    assert entry["pending"] is False
    assert entry["decision"] == DECISION_BUY.strip()
    assert entry["reflection"] == "Momentum confirmed."
    assert entry["raw"] == "+4.2%"
    assert entry["alpha"] == "+2.1%"
    assert entry["holding"] == "5d"

    raw_text = (tmp_path / "trading_memory.md").read_text(encoding="utf-8")
    assert "[2026-01-10 | NVDA | Buy | +4.2% | +2.1% | 5d]\n\nDECISION:" in raw_text
