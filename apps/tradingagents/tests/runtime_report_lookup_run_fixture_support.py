from __future__ import annotations

from .runtime_report_lookup_completed_run_support import (
    build_completed_report_lookup_run,
)
from .runtime_report_lookup_running_run_support import build_running_report_lookup_run


def build_report_lookup_runs(tmp_path):
    return (
        build_completed_report_lookup_run(tmp_path),
        build_running_report_lookup_run(),
    )
