"""TradingMemoryLog cross-ticker past-context count cap regression."""

from .memory_log_completed_entry_support import _resolve_entry
from .memory_log_storage_support import DECISION_BUY, make_log


def test_n_cross_limit_respected(tmp_path):
    """More than 3 cross-ticker completed entries -> only 3 injected."""
    log = make_log(tmp_path)
    tickers = ["AAPL", "MSFT", "TSLA", "AMZN", "GOOG"]
    for i, ticker in enumerate(tickers):
        _resolve_entry(log, ticker, f"2026-01-{i + 1:02d}", DECISION_BUY, f"{ticker} lesson.")
    result = log.get_past_context("NVDA", n_cross=3)
    cross_count = sum(result.count(f"{t} lesson.") for t in tickers)
    assert cross_count == 3
