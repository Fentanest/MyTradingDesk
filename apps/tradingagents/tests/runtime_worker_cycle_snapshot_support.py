from __future__ import annotations

from .runtime_worker_cycle_queue_support import build_runtime_worker_cycle_queue_state


def build_runtime_worker_cycle_state():
    run, condition, queue, runs = build_runtime_worker_cycle_queue_state()
    snapshots: list[tuple[str, str | None, str | None]] = []

    def persist_snapshot(candidate):
        snapshots.append((candidate.status, candidate.started_at, candidate.error))

    return run, condition, queue, runs, snapshots, persist_snapshot
