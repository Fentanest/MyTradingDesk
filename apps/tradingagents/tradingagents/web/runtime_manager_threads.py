from __future__ import annotations

import logging
import threading
import time
from typing import Any, Callable

from .runtime_worker import run_worker_cycle

logger = logging.getLogger(__name__)


def start_runtime_manager_worker(
    manager: Any,
    *,
    thread_cls: Callable[..., Any] = threading.Thread,
) -> Any:
    worker = thread_cls(target=manager._worker_loop, daemon=True)
    worker.start()
    return worker


def bootstrap_runtime_manager(
    manager: Any,
    *,
    start_worker_fn: Callable[[Any], Any] = start_runtime_manager_worker,
) -> None:
    manager._load_persisted_runs()
    manager._worker = start_worker_fn(manager)


def run_runtime_manager_worker_loop(manager: Any) -> None:
    while True:
        # 한 사이클의 예외가 워커 스레드를 죽이지 않도록 격리한다. 이전엔 cycle 안
        # start_queued_run/fail_run(try 밖)에서 예외가 나면 루프가 통째로 탈출 →
        # 워커 영구 종료 → 모든 run이 queued에 갇혔다. 예외는 로깅 후 계속 진행한다.
        try:
            run_worker_cycle(
                manager._condition,
                manager._queue,
                manager._runs,
                persist_run_snapshot=manager._persist_run_snapshot,
                execute_run=manager._execute_run,
            )
        except Exception:  # noqa: BLE001 - 워커 루프는 어떤 예외에도 살아남아야 한다
            logger.exception("runtime worker cycle failed; continuing")
            time.sleep(0.5)
