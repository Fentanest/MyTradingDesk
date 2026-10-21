from __future__ import annotations

from datetime import datetime
from typing import Any, Callable

from ._runtime_clock import iso_timestamp, utc_now
from .runtime_model import RunCancelledError


def start_queued_run(
    run: Any,
    *,
    persist_run_snapshot: Callable[[Any], None],
    now_fn: Callable[[], datetime] = utc_now,
) -> None:
    run.status = "running"
    run.started_at = iso_timestamp(now_fn())
    persist_run_snapshot(run)


def cancel_run_status(
    run: Any,
    *,
    persist_run_snapshot: Callable[[Any], None],
    now_fn: Callable[[], datetime] = utc_now,
) -> None:
    with run.lock:
        run.status = "cancelled"
        run.completed_at = iso_timestamp(now_fn())
        run.messages.append(
            {
                "timestamp": iso_timestamp(now_fn()),
                "type": "시스템",
                "content": "사용자 요청으로 분석을 강제 중지했습니다.",
            }
        )
    persist_run_snapshot(run)


def fail_run(
    run: Any,
    exc: Exception,
    *,
    persist_run_snapshot: Callable[[Any], None],
    now_fn: Callable[[], datetime] = utc_now,
) -> None:
    with run.lock:
        run.status = "failed"
        run.error = f"{type(exc).__name__}: {exc}"
        run.completed_at = iso_timestamp(now_fn())
        run.messages.append(
            {
                "timestamp": iso_timestamp(now_fn()),
                "type": "시스템",
                "content": f"실행 실패: {type(exc).__name__}: {exc}",
            }
        )
    persist_run_snapshot(run)


def run_worker_cycle(
    condition: Any,
    queue: Any,
    runs: dict[str, Any],
    *,
    persist_run_snapshot: Callable[[Any], None],
    execute_run: Callable[[Any], None],
) -> None:
    with condition:
        while not queue:
            condition.wait()
        run_id = queue.popleft()
        run = runs[run_id]
        start_queued_run(run, persist_run_snapshot=persist_run_snapshot)

    try:
        execute_run(run)
    except RunCancelledError:
        cancel_run_status(run, persist_run_snapshot=persist_run_snapshot)
    except Exception as exc:
        fail_run(run, exc, persist_run_snapshot=persist_run_snapshot)
