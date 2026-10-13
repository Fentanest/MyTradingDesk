from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun

from .runtime_report_saved_report_run_payload_support import (
    build_runtime_saved_report_run_payload,
)
from .runtime_report_saved_report_request_support import (
    build_runtime_saved_report_request,
)


def build_runtime_saved_report_run(run_dir: str) -> AnalysisRun:
    return AnalysisRun(
        run_id="run-1",
        request=build_runtime_saved_report_request(),
        **build_runtime_saved_report_run_payload(run_dir),
    )
