from __future__ import annotations

from tradingagents.web.runtime_worker import run_worker_cycle

from .runtime_worker_cycle_snapshot_support import build_runtime_worker_cycle_state


def test_worker_cycle_marks_run_running_before_execute():
    run, condition, queue, runs, snapshots, persist_snapshot = build_runtime_worker_cycle_state()
    executed: list[tuple[str, str | None]] = []

    def execute_run(candidate):
        executed.append((candidate.status, candidate.started_at))

    run_worker_cycle(
        condition,
        queue,
        runs,
        persist_run_snapshot=persist_snapshot,
        execute_run=execute_run,
    )

    assert executed == [("running", run.started_at)]
    assert run.status == "running"
    assert run.started_at is not None
    assert snapshots[0][0] == "running"
    assert not queue
