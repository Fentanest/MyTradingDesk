"""TradingMemoryLog same-ticker past-context count cap regression."""

from .memory_log_completed_entry_support import _resolve_entry
from .memory_log_storage_support import DECISION_BUY, make_log


def test_n_same_limit_respected(tmp_path):
    """More than 5 same-ticker completed entries -> only 5 injected."""
    log = make_log(tmp_path)
    for i in range(7):
        _resolve_entry(log, "NVDA", f"2026-01-{i + 1:02d}", DECISION_BUY, f"Lesson {i}.")
    result = log.get_past_context("NVDA", n_same=5)
    lessons_present = sum(1 for i in range(7) if f"Lesson {i}." in result)
    assert lessons_present == 5
