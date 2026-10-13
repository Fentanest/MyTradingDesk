from __future__ import annotations

from tradingagents.graph.analyst_execution import (
    AnalystWallTimeTracker,
    build_analyst_execution_plan,
)


def build_runtime_chunk_event_tracker(selected_analysts):
    return AnalystWallTimeTracker(build_analyst_execution_plan(selected_analysts))
