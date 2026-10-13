from __future__ import annotations

from collections import deque

import pytest

import tradingagents.web.runtime_manager_threads as runtime_manager_threads_module
from tradingagents.web.runtime_manager_threads import run_runtime_manager_worker_loop


class _StopLoop(BaseException):
    """Escape hatch for the worker loop.

    ``run_runtime_manager_worker_loop`` deliberately swallows every
    ``Exception`` so one bad cycle can never kill the worker thread (a dead
    worker left every run stuck in ``queued``). A test that raises a plain
    ``RuntimeError`` to break out therefore loops forever — it must raise a
    ``BaseException`` subclass instead.
    """


def test_run_runtime_manager_worker_loop_delegates_to_run_worker_cycle(monkeypatch):
    captured: dict[str, object] = {}

    class DummyManager:
        def __init__(self):
            self._condition = object()
            self._queue = deque(["run-1"])
            self._runs = {"run-1": object()}
            self._persist_run_snapshot = object()
            self._execute_run = object()

    def fake_run_worker_cycle(condition, queue, runs, *, persist_run_snapshot, execute_run):
        captured["condition"] = condition
        captured["queue"] = queue
        captured["runs"] = runs
        captured["persist_run_snapshot"] = persist_run_snapshot
        captured["execute_run"] = execute_run
        raise _StopLoop

    monkeypatch.setattr(runtime_manager_threads_module, "run_worker_cycle", fake_run_worker_cycle)

    manager = DummyManager()
    with pytest.raises(_StopLoop):
        run_runtime_manager_worker_loop(manager)

    assert captured["condition"] is manager._condition
    assert captured["queue"] is manager._queue
    assert captured["runs"] is manager._runs
    assert captured["persist_run_snapshot"] is manager._persist_run_snapshot
    assert captured["execute_run"] is manager._execute_run


def test_worker_loop_survives_a_failing_cycle(monkeypatch):
    """A cycle raising Exception must be logged and retried, not kill the loop."""
    calls = {"n": 0}

    class DummyManager:
        def __init__(self):
            self._condition = object()
            self._queue = deque()
            self._runs = {}
            self._persist_run_snapshot = object()
            self._execute_run = object()

    def flaky_cycle(*_args, **_kwargs):
        calls["n"] += 1
        if calls["n"] == 1:
            raise RuntimeError("transient cycle failure")
        raise _StopLoop

    monkeypatch.setattr(runtime_manager_threads_module, "run_worker_cycle", flaky_cycle)
    monkeypatch.setattr(runtime_manager_threads_module.time, "sleep", lambda _s: None)

    with pytest.raises(_StopLoop):
        run_runtime_manager_worker_loop(DummyManager())

    assert calls["n"] == 2
