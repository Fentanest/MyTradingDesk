from __future__ import annotations

from collections import deque
import threading

from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_read_service import (
    get_runtime_run_detail,
    list_runtime_runs,
    queue_length,
)


def test_runtime_read_service_snapshots_runs_and_queue():
    run_old = AnalysisRun(
        run_id="run-old",
        request={"ticker": "AAPL", "analysis_date": "2026-05-25"},
        created_at="2026-05-25T09:00:00",
        ticker="AAPL",
    )
    run_new = AnalysisRun(
        run_id="run-new",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        created_at="2026-05-26T09:00:00",
        status="completed",
        ticker="NVDA",
        market_profile="us",
    )

    runs = {"run-old": run_old, "run-new": run_new}
    queue = deque(["run-new"])
    lock = threading.Lock()
    calls: list[tuple[str, bool | None]] = []

    def fake_serialize_summary(run: AnalysisRun, queue_snapshot):
        calls.append((run.run_id, None))
        return {"run_id": run.run_id, "queue": list(queue_snapshot)}

    def fake_serialize(run: AnalysisRun, queue_snapshot, *, include_logs: bool):
        calls.append((run.run_id, include_logs))
        return {"run_id": run.run_id, "include_logs": include_logs, "queue": list(queue_snapshot)}

    listed = list_runtime_runs(
        lock,
        runs,
        queue,
        serialize_run_summary_fn=fake_serialize_summary,
    )
    detail = get_runtime_run_detail("run-old", lock, runs, queue, serialize_run_fn=fake_serialize)

    assert queue_length(lock, queue) == 1
    assert [item["run_id"] for item in listed] == ["run-new", "run-old"]
    assert detail == {"run_id": "run-old", "include_logs": True, "queue": ["run-new"]}
    assert calls == [
        ("run-new", None),
        ("run-old", None),
        ("run-old", True),
    ]
