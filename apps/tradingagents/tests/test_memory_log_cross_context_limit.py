"""TradingMemoryLog cross-ticker past-context limit regression tests."""

from .memory_log_completed_entry_support import _seed_completed
from .memory_log_storage_support import make_log


def test_n_cross_limit_respected(tmp_path):
    """Only the n_cross most recent cross-ticker entries are included."""
    log = make_log(tmp_path)
    for index, ticker in enumerate(["AAPL", "MSFT", "GOOG", "META"]):
        _seed_completed(tmp_path, ticker, f"2026-01-{index + 1:02d}", f"Buy {ticker}.", "Correct.")
    ctx = log.get_past_context("NVDA", n_cross=3)
    assert "AAPL" not in ctx
    assert "META" in ctx
