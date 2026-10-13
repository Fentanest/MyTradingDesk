from __future__ import annotations

from .runtime_report_accessors_manager_support import build_runtime_report_access_manager
from .runtime_report_saved_report_artifact_support import seed_runtime_saved_report
from .runtime_report_saved_report_dir_support import build_runtime_saved_report_dir
from .runtime_report_saved_report_registration_support import (
    register_runtime_saved_report_run,
)
from .runtime_report_saved_report_run_support import build_runtime_saved_report_run


def build_runtime_report_manager(tmp_path, monkeypatch):
    manager, results_root = build_runtime_report_access_manager(tmp_path, monkeypatch)
    run_dir = build_runtime_saved_report_dir(results_root)
    report_path, report_docx_path = seed_runtime_saved_report(run_dir)
    run = build_runtime_saved_report_run(str(run_dir))
    register_runtime_saved_report_run(manager, run)

    return manager, run, run_dir, report_path, report_docx_path
