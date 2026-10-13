from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun

from .runtime_run_serialization_logs_support import (
    build_runtime_run_serialization_messages,
    build_runtime_run_serialization_tool_calls,
)
from .runtime_run_serialization_request_support import (
    build_runtime_run_serialization_request,
)


def build_runtime_serialized_run():
    return AnalysisRun(
        run_id="run-1",
        request=build_runtime_run_serialization_request(),
        status="completed",
        ticker="NVDA",
        messages=build_runtime_run_serialization_messages(),
        tool_calls=build_runtime_run_serialization_tool_calls(),
    )
