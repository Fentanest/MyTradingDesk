"""The decision log is safe under concurrent writers and ordered by decision date."""

from __future__ import annotations

import threading
import time

import pytest

from tradingagents.agents.utils.memory import TradingMemoryLog
from tradingagents.dataflows.utils import locked

from .memory_log_completed_entry_support import _resolve_entry, _seed_completed
from .memory_log_storage_support import DECISION_BUY, make_log


@pytest.mark.unit
def test_concurrent_writers_keep_every_decision_and_outcome(tmp_path):
    path = tmp_path / "memory.md"
    tickers = [f"T{i}" for i in range(8)]
    dates = [f"2026-01-{day:02d}" for day in range(1, 13)]
    errors = []

    def work(ticker):
        log = TradingMemoryLog({"memory_log_path": str(path)})
        try:
            for date in dates:
                log.store_decision(ticker, date, "**Rating**: Buy")
                log.update_with_outcome(ticker, date, 0.01, 0.005, 5, "held up")
        except Exception as exc:  # noqa: BLE001 — collected for the assertion
            errors.append(exc)

    threads = [threading.Thread(target=work, args=(t,)) for t in tickers]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()

    entries = TradingMemoryLog({"memory_log_path": str(path)}).load_entries()
    assert errors == []
    assert len(entries) == len(tickers) * len(dates)
    assert all(not e["pending"] for e in entries)


@pytest.mark.unit
def test_update_with_outcome_reports_whether_it_updated_an_entry(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("NVDA", "2026-01-10", DECISION_BUY)
    assert log.update_with_outcome("NVDA", "2026-01-10", 0.01, 0.0, 5, "ok") is True
    assert log.update_with_outcome("NVDA", "2026-01-10", 0.01, 0.0, 5, "again") is False


@pytest.mark.unit
def test_a_lock_held_elsewhere_is_reported_when_not_waiting(tmp_path):
    path = tmp_path / "log.md"
    held, release = threading.Event(), threading.Event()

    def holder():
        with locked(path):
            held.set()
            release.wait(5)

    worker = threading.Thread(target=holder)
    worker.start()
    held.wait(5)
    with locked(path, wait=False) as acquired:
        assert acquired is False
    release.set()
    worker.join()
    with locked(path, wait=False) as acquired:
        assert acquired is True


@pytest.mark.unit
def test_a_run_does_not_wait_on_another_settlement_pass(tmp_path):
    """settling(wait=False) skips a pass already running on the same log."""
    log = make_log(tmp_path)
    log.store_decision("AAPL", "2026-01-05", DECISION_BUY)
    held, release = threading.Event(), threading.Event()

    def other_pass():
        with make_log(tmp_path).settling():
            held.set()
            release.wait(5)

    worker = threading.Thread(target=other_pass)
    worker.start()
    held.wait(5)
    started = time.monotonic()
    with log.settling(wait=False) as acquired:
        elapsed = time.monotonic() - started
    release.set()
    worker.join()

    assert elapsed < 1 and acquired is False


@pytest.mark.unit
def test_the_most_recent_decisions_are_the_latest_dated_not_the_latest_written(tmp_path):
    log = make_log(tmp_path)
    _seed_completed(tmp_path, "NVDA", "2026-06-01", "Buy entry June.", "Correct.")
    for i in range(5):
        _seed_completed(tmp_path, "NVDA", f"2026-01-{i+1:02d}", f"Buy entry {i}.", "Correct.")
    ctx = log.get_past_context("NVDA", n_same=5)
    assert "Buy entry June" in ctx and "Buy entry 0" not in ctx
    assert ctx.index("Buy entry June") < ctx.index("Buy entry 4")


@pytest.mark.unit
def test_rotation_prunes_the_oldest_dated_not_the_first_written(tmp_path):
    log = TradingMemoryLog({
        "memory_log_path": str(tmp_path / "trading_memory.md"),
        "memory_log_max_entries": 3,
    })
    for date in ("2026-06-01", "2026-06-02", "2026-01-01", "2026-01-02", "2026-01-03"):
        _resolve_entry(log, "NVDA", date, DECISION_BUY, f"Lesson {date}.")
    assert sorted(e["date"] for e in log.load_entries()) == ["2026-01-03", "2026-06-01", "2026-06-02"]
