"""TradingMemoryLog portfolio-manager full-cycle regression tests."""

from .memory_log_storage_support import DECISION_BUY, make_log


def test_full_cycle_store_resolve_inject(tmp_path):
    """store pending -> resolve with outcome -> past_context non-empty for PM."""
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-05", DECISION_BUY)
    assert len(log.get_pending_entries()) == 1
    assert log.get_past_context("NVDA") == ""
    log.update_with_outcome("NVDA", "2026-01-05", 0.05, 0.02, 5, "Correct call.")
    assert log.get_pending_entries() == []
    past_ctx = log.get_past_context("NVDA")
    assert past_ctx != ""
    assert "NVDA" in past_ctx
    assert "Correct call." in past_ctx
    assert "DECISION:" in past_ctx
    assert "REFLECTION:" in past_ctx
