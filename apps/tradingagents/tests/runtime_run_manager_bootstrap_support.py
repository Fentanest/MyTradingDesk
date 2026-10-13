from __future__ import annotations

from .runtime_data_cache_manager_support import configure_runtime_data_cache_dir
from .runtime_results_root_manager_support import (
    build_runtime_manager_with_results_root,
)


def build_runtime_run_manager(tmp_path, monkeypatch):
    manager, results_root = build_runtime_manager_with_results_root(
        tmp_path,
        monkeypatch,
    )
    configure_runtime_data_cache_dir(tmp_path, monkeypatch)
    return manager, results_root
