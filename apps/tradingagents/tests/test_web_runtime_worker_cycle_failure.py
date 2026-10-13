from __future__ import annotations

from tradingagents.web.runtime_worker import run_worker_cycle

from .runtime_worker_cycle_snapshot_support import build_runtime_worker_cycle_state


def test_worker_cycle_marks_run_failed_when_execute_raises():
    run, condition, queue, runs, snapshots, persist_snapshot = build_runtime_worker_cycle_state()

    def execute_run(_):
        raise RuntimeError("boom")

    run_worker_cycle(
        condition,
        queue,
        runs,
        persist_run_snapshot=persist_snapshot,
        execute_run=execute_run,
    )

    assert run.status == "failed"
    assert run.started_at is not None
    assert run.completed_at is not None
    assert run.error == "RuntimeError: boom"
    assert run.messages[-1]["content"] == "실행 실패: RuntimeError: boom"
    assert snapshots[0][0] == "running"
    assert snapshots[-1][0] == "failed"
