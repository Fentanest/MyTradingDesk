from __future__ import annotations

from .runtime_run_manager_bootstrap_support import build_runtime_run_manager
from .runtime_run_manager_request_support import build_runtime_run_request
from .runtime_run_manager_state_support import initialize_runtime_run_state
from .runtime_run_manager_storage_support import initialize_runtime_run_storage


def build_runtime_manager_and_run(tmp_path, monkeypatch):
    manager, _results_root = build_runtime_run_manager(tmp_path, monkeypatch)
    run = build_runtime_run_request()
    initialize_runtime_run_state(manager, run)
    initialize_runtime_run_storage(manager, run)
    return manager, run
