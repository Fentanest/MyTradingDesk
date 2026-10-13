from __future__ import annotations

from collections import deque

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_manager_threads import run_runtime_manager_worker_loop
from tradingagents.web.runtime_manager_bindings import bind_runtime_manager_runtime_helpers


def test_runtime_manager_bindings_attach_runtime_helpers(tmp_path, monkeypatch):
    results_root = tmp_path / "results"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))

    class DummyManager:
        def __init__(self):
            self._runs = {}
            self._queue = deque()

    manager = DummyManager()
    bind_runtime_manager_runtime_helpers(
        manager,
        results_root=DEFAULT_CONFIG["results_dir"],
        default_config=DEFAULT_CONFIG,
        analysis_run_cls=AnalysisRun,
    )

    assert manager._load_persisted_runs.func.__name__ == "_load_manager_persisted_runs"
    assert manager._execute_run.func.__name__ == "_execute_manager_run"
    # Bound as a partial carrying the manager: runtime.py calls
    # ``self._run_worker_loop()`` with no arguments, so binding the bare
    # function would raise TypeError and kill the worker thread.
    assert manager._run_worker_loop.func is run_runtime_manager_worker_loop
    assert manager._run_worker_loop.args == (manager,)
