from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun


def build_runtime_query_fake_serialize(calls):
    def fake_serialize(run: AnalysisRun, queue_snapshot, *, include_logs: bool):
        calls.append((run.run_id, include_logs))
        return {
            "run_id": run.run_id,
            "include_logs": include_logs,
            "queue": list(queue_snapshot),
        }

    return fake_serialize
