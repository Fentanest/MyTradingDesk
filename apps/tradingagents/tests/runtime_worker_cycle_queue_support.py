from __future__ import annotations

from collections import deque
import threading

from tradingagents.web.runtime import AnalysisRun


def build_runtime_worker_cycle_queue_state():
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        status="queued",
        ticker="NVDA",
    )
    condition = threading.Condition()
    queue = deque(["run-1"])
    runs = {"run-1": run}
    return run, condition, queue, runs
