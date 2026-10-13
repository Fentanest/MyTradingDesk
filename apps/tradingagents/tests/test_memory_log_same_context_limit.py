"""TradingMemoryLog same-ticker past-context limit regression tests."""

from .memory_log_completed_entry_support import _seed_completed
from .memory_log_storage_support import make_log


def test_n_same_limit_respected(tmp_path):
    """Only the n_same most recent same-ticker entries are included."""
    log = make_log(tmp_path)
    for index in range(6):
        _seed_completed(
            tmp_path,
            "NVDA",
            f"2026-01-{index + 1:02d}",
            f"Buy entry {index}.",
            "Correct.",
        )
    ctx = log.get_past_context("NVDA", n_same=5)
    assert "Buy entry 0" not in ctx
    assert "Buy entry 5" in ctx
