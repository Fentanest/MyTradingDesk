from __future__ import annotations

from .runtime_results_root_manager_support import build_runtime_manager_with_run


def build_runtime_report_manager(tmp_path, monkeypatch):
    return build_runtime_manager_with_run(
        tmp_path,
        monkeypatch,
        initialize_storage=True,
    )
