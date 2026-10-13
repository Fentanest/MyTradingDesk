from __future__ import annotations

from .runtime_restore_requeue_manager_support import (
    build_runtime_restore_requeue_manager_factory,
)
from .runtime_restore_requeue_state_support import seed_runtime_restore_requeue_state


def restore_requeued_run(tmp_path, monkeypatch):
    results_root, manager_cls = build_runtime_restore_requeue_manager_factory(
        tmp_path, monkeypatch
    )
    seed_runtime_restore_requeue_state(results_root)

    manager = manager_cls()
    return manager.get_run("run-1")
