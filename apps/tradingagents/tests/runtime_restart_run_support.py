from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun

from .runtime_restart_run_payload_support import build_restartable_run_payload
from .runtime_restart_request_support import build_restart_request


def build_restartable_run():
    return AnalysisRun(
        run_id="run-1",
        request=build_restart_request(),
        **build_restartable_run_payload(),
    )
