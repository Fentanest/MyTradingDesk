"""Shared lifecycle scaffolding for context-service background schedulers."""

from __future__ import annotations

import logging
import os
import threading
from collections.abc import Callable
from datetime import UTC, datetime
from typing import Any
from zoneinfo import ZoneInfo

ET = ZoneInfo("America/New_York")
_TRUTHY_VALUES = {"1", "true", "yes", "on"}


def utc_now() -> datetime:
    return datetime.now(UTC)


class PeriodicScheduler:
    """Threaded scheduler with an optional immediate tick and configurable loop."""

    thread_name = "periodic-scheduler"
    initial_tick = True

    def __init__(self, *, poll_seconds: int = 60) -> None:
        self._poll = max(10, poll_seconds)
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None

    def _on_started(self) -> None:
        return None

    def start(self) -> None:
        if self._thread is not None:
            return
        self._thread = threading.Thread(
            target=self._loop,
            name=self.thread_name,
            daemon=True,
        )
        self._thread.start()
        self._on_started()

    def stop(self) -> None:
        self._stop.set()

    def _loop(self) -> None:
        if self.initial_tick:
            self._tick()
        while not self._stop.wait(self._poll):
            self._tick()

    def _tick(self) -> None:
        raise NotImplementedError


class SnapshotSchedulerBase(PeriodicScheduler):
    """Common state and ET clock context for snapshot collection schedulers."""

    def __init__(
        self,
        *,
        poll_seconds: int = 60,
        now_fn: Callable[[], datetime],
        fetch_fn: Callable[..., dict[str, Any]],
        exists_fn: Callable[[str, str], bool],
        store_fn: Callable[[dict[str, Any]], str],
    ) -> None:
        super().__init__(poll_seconds=poll_seconds)
        self._now_fn = now_fn
        self._fetch_fn = fetch_fn
        self._exists_fn = exists_fn
        self._store_fn = store_fn
        self._audited_on: set[str] = set()

    def _audit_recent_missing(self, now_et: datetime) -> None:
        return None

    def _tick_et_context(self) -> tuple[datetime, datetime, str, int]:
        now = self._now_fn()
        if now.tzinfo is None:
            now = now.replace(tzinfo=UTC)
        now_et = now.astimezone(ET)
        snapshot_date = now_et.date().isoformat()
        self._audit_recent_missing(now_et)
        minutes = now_et.hour * 60 + now_et.minute
        return now, now_et, snapshot_date, minutes


def start_env_gated_scheduler(
    *,
    current: Any,
    env_var: str,
    logger: logging.Logger,
    disabled_message: str,
    factory: Callable[[], PeriodicScheduler],
) -> Any:
    if current is not None:
        return current
    enabled = os.getenv(env_var, "true").strip().lower()
    if enabled not in _TRUTHY_VALUES:
        logger.info(disabled_message)
        return None
    scheduler = factory()
    scheduler.start()
    return scheduler
