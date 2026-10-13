"""ET 16:30 일별 prediction-market dual-venue 스냅샷 스케줄러(주말 포함)."""

from __future__ import annotations

import logging
import os
import threading
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from typing import Any
from zoneinfo import ZoneInfo

from .prediction_market_snapshot_store import snapshot_exists, store_snapshot
from .providers.adapters.prediction_markets import fetch_fed_prediction_topic_snapshot

logger = logging.getLogger(__name__)
ET = ZoneInfo("America/New_York")
TOPICS = ("next_fomc", "annual_cuts")
_RETRY_MINUTES = (16 * 60 + 30, 17 * 60, 17 * 60 + 30)


class PredictionMarketSnapshotScheduler:
    def __init__(
        self,
        *,
        poll_seconds: int = 60,
        now_fn: Callable[[], datetime] | None = None,
        fetch_fn: Callable[..., dict[str, Any]] = fetch_fed_prediction_topic_snapshot,
        exists_fn: Callable[[str, str], bool] = snapshot_exists,
        store_fn: Callable[[dict[str, Any]], str] = store_snapshot,
    ) -> None:
        self._poll = max(10, poll_seconds)
        self._now_fn = now_fn or (lambda: datetime.now(UTC))
        self._fetch_fn = fetch_fn
        self._exists_fn = exists_fn
        self._store_fn = store_fn
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None
        self._attempts: dict[tuple[str, str], int] = {}
        self._pending_results: dict[tuple[str, str], dict[str, Any]] = {}
        self._audited_on: set[str] = set()

    def start(self) -> None:
        if self._thread is not None:
            return
        self._thread = threading.Thread(
            target=self._loop,
            name="prediction-market-snapshot-scheduler",
            daemon=True,
        )
        self._thread.start()

    def stop(self) -> None:
        self._stop.set()

    def _loop(self) -> None:
        self._tick()
        while not self._stop.wait(self._poll):
            self._tick()

    def _tick(self) -> None:
        now = self._now_fn()
        if now.tzinfo is None:
            now = now.replace(tzinfo=UTC)
        now_et = now.astimezone(ET)
        snapshot_date = now_et.date().isoformat()
        self._audit_recent_missing(now_et)
        minutes = now_et.hour * 60 + now_et.minute
        if minutes < _RETRY_MINUTES[0]:
            return
        allowed_attempts = sum(1 for trigger in _RETRY_MINUTES if minutes >= trigger)
        for topic in TOPICS:
            key = (topic, snapshot_date)
            if self._exists_fn(topic, snapshot_date):
                continue
            completed = self._attempts.get(key, 0)
            while completed < allowed_attempts and completed < 3:
                completed += 1
                self._attempts[key] = completed
                previous = self._pending_results.get(key)
                refresh_venues = self._retryable_venues(previous) if previous else None
                try:
                    result = self._fetch_fn(
                        topic,
                        snapshot_date,
                        now=now,
                        force_refresh=True,
                        refresh_venues=refresh_venues,
                        previous_result=previous,
                    )
                except Exception as exc:  # 스케줄러 스레드를 죽이지 않고 실패 자체를 보존
                    if previous:
                        result = dict(previous)
                        scheduler_errors = list(result.get("scheduler_errors") or [])
                        scheduler_errors.append({"kind": type(exc).__name__, "message": str(exc)})
                        result["scheduler_errors"] = scheduler_errors
                    else:
                        result = {
                            "status": "unavailable",
                            "price_source": None,
                            "degraded_price": False,
                            "retryable": True,
                            "fetched_at": None,
                            "venues": {},
                            "raw": {"venues": {}},
                            "parsed_result": {"venues": {}},
                            "error": {"kind": type(exc).__name__, "message": str(exc)},
                        }
                self._pending_results[key] = result
                retryable = self._result_retryable(result)
                if not retryable or completed >= 3:
                    envelope = self._envelope(topic, snapshot_date, completed, result)
                    outcome = self._store_fn(envelope)
                    logger.info(
                        "prediction snapshot %s %s attempt=%s result=%s",
                        topic,
                        snapshot_date,
                        completed,
                        outcome,
                    )
                    self._pending_results.pop(key, None)
                    break
                # 같은 tick에서 16:30·17:00·17:30을 모두 지난 재기동이면 총 3회까지
                # 즉시 보충한다. 평상시에는 다음 trigger까지 한 번만 실행된다.

    def _audit_recent_missing(self, now_et: datetime) -> None:
        """기동일마다 최근 7일의 과거 누락을 기록하되 과거값을 지어내지는 않는다."""
        audit_key = now_et.date().isoformat()
        if audit_key in self._audited_on:
            return
        self._audited_on.add(audit_key)
        for offset in range(1, 7):
            missing_date = (now_et.date() - timedelta(days=offset)).isoformat()
            for topic in TOPICS:
                if not self._exists_fn(topic, missing_date):
                    logger.warning(
                        "prediction snapshot missing and not backfilled: topic=%s date_et=%s",
                        topic,
                        missing_date,
                    )

    @staticmethod
    def _retryable_venues(result: dict[str, Any] | None) -> set[str] | None:
        if not isinstance(result, dict):
            return None
        venues = result.get("venues")
        if not isinstance(venues, dict):
            return None
        return {
            str(venue)
            for venue, value in venues.items()
            if isinstance(value, dict) and bool(value.get("retryable"))
        }

    @staticmethod
    def _result_retryable(result: dict[str, Any]) -> bool:
        venues = result.get("venues")
        if isinstance(venues, dict) and venues:
            return any(
                isinstance(value, dict) and bool(value.get("retryable"))
                for value in venues.values()
            )
        return bool(
            result.get("retryable")
            or result.get("status") in {"unavailable", "incomplete", "search_truncated"}
            or result.get("price_source") in {"gamma_only", "last_price", "mixed"}
        )

    @staticmethod
    def _envelope(topic: str, snapshot_date: str, attempt_count: int, result: dict[str, Any]) -> dict[str, Any]:
        venues = result.get("venues") if isinstance(result.get("venues"), dict) else {}
        snapshot_degraded = any(
            isinstance(value, dict) and bool(value.get("degraded_price"))
            for value in venues.values()
        ) or (not venues and bool(result.get("degraded_price")))
        return {
            "schema_version": 2,
            "topic": topic,
            "snapshot_date_et": snapshot_date,
            "status": result.get("status") or "unavailable",
            "price_source": result.get("price_source"),
            "degraded_price": snapshot_degraded,
            "fetched_at": result.get("fetched_at"),
            "attempt_count": attempt_count,
            "raw": result.get("raw"),
            "parsed_result": result.get("parsed_result"),
            "comparison": result.get("comparison"),
            "error": result.get("error"),
            "retry_attempts": {
                venue: value.get("retry_attempts") or []
                for venue, value in venues.items()
                if isinstance(value, dict)
            },
            "scheduler_errors": result.get("scheduler_errors") or [],
            "stored_at": datetime.now(UTC).replace(microsecond=0).isoformat().replace("+00:00", "Z"),
        }


_SCHEDULER: PredictionMarketSnapshotScheduler | None = None


def start_prediction_market_snapshot_scheduler() -> None:
    global _SCHEDULER
    if _SCHEDULER is not None:
        return
    enabled = os.getenv("PREDICTION_MARKET_SNAPSHOT_SCHEDULER_ENABLED", "true").strip().lower()
    if enabled not in {"1", "true", "yes", "on"}:
        logger.info("prediction market snapshot scheduler disabled")
        return
    _SCHEDULER = PredictionMarketSnapshotScheduler()
    _SCHEDULER.start()
