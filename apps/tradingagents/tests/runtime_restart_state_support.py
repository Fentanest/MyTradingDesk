from __future__ import annotations

from .runtime_restart_manager_support import build_runtime_restart_manager
from .runtime_restart_output_state_support import seed_restartable_run_outputs
from .runtime_restart_run_support import build_restartable_run


def build_runtime_restart_state(tmp_path, monkeypatch):
    manager = build_runtime_restart_manager(tmp_path, monkeypatch)
    run = build_restartable_run()
    seed_restartable_run_outputs(run)
    return manager, run
