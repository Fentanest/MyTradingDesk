from __future__ import annotations

from .runtime_results_root_manager_support import build_runtime_manager_factory


def build_runtime_restore_requeue_manager_factory(tmp_path, monkeypatch):
    return build_runtime_manager_factory(tmp_path, monkeypatch)
