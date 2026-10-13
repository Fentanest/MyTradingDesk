from __future__ import annotations

from .runtime_results_root_manager_support import (
    build_runtime_manager_with_results_root,
)


def build_runtime_restart_manager(tmp_path, monkeypatch):
    manager, _results_root = build_runtime_manager_with_results_root(
        tmp_path,
        monkeypatch,
    )
    return manager
