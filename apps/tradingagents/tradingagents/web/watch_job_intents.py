"""Durable 24h idempotency ledger for TradingAgents watch-job creation."""

from __future__ import annotations

import json
import os
import threading
from collections.abc import Callable
from copy import deepcopy
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any

from ._runtime_clock import iso_timestamp, utc_now

WATCH_JOB_INTENT_TTL = timedelta(hours=24)
WATCH_JOB_INTENTS_FILENAME = "watch_job_intents.json"


def _parse_created_at(value: Any) -> datetime | None:
    if not isinstance(value, str) or not value.strip():
        return None
    try:
        return datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return None


def _is_active(created_at: Any, now: datetime) -> bool:
    parsed = _parse_created_at(created_at)
    if parsed is None:
        return False
    return now - parsed < WATCH_JOB_INTENT_TTL


class WatchJobIntentStore:
    """File-backed 24h TTL store keyed by ``(run_id, client_request_id)``."""

    def __init__(
        self,
        root_resolver: Callable[[], Path],
        *,
        now_fn: Callable[[], datetime] = utc_now,
    ) -> None:
        self._root_resolver = root_resolver
        self._now_fn = now_fn
        self._loaded_path: Path | None = None
        self._records: dict[str, dict[str, dict[str, Any]]] = {}

    def file_path(self) -> Path:
        return self._root_resolver() / WATCH_JOB_INTENTS_FILENAME

    def clear_memory(self) -> None:
        """Drop in-memory cache without deleting disk state (used in restart tests)."""
        self._loaded_path = None
        self._records = {}

    def _ensure_loaded(self) -> Path:
        path = self.file_path()
        if self._loaded_path == path:
            return path
        self._records = {}
        if path.exists():
            try:
                raw = json.loads(path.read_text(encoding="utf-8"))
                records = raw.get("records") if isinstance(raw, dict) else None
                if isinstance(records, dict):
                    for run_id, by_key in records.items():
                        if not isinstance(run_id, str) or not isinstance(by_key, dict):
                            continue
                        cleaned = {
                            key: entry
                            for key, entry in by_key.items()
                            if isinstance(key, str) and isinstance(entry, dict)
                        }
                        if cleaned:
                            self._records[run_id] = cleaned
            except (OSError, ValueError):
                self._records = {}
        self._loaded_path = path
        return path

    def _prune_expired(self, now: datetime) -> None:
        for run_id in list(self._records):
            by_key = self._records[run_id]
            active = {
                key: entry
                for key, entry in by_key.items()
                if _is_active(entry.get("created_at"), now)
            }
            if active:
                self._records[run_id] = active
            else:
                del self._records[run_id]

    def _persist_atomic(self, path: Path) -> None:
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp_path = path.with_name(
            f".{path.name}.{os.getpid()}.{threading.get_ident()}.tmp"
        )
        payload = json.dumps(
            {"version": 1, "records": self._records},
            ensure_ascii=False,
            indent=2,
            sort_keys=True,
        )
        try:
            with tmp_path.open("w", encoding="utf-8") as handle:
                handle.write(payload)
                handle.flush()
                os.fsync(handle.fileno())
            os.replace(tmp_path, path)
        finally:
            if tmp_path.exists():
                try:
                    tmp_path.unlink()
                except OSError:
                    pass

    def get(self, run_id: str, client_request_id: str) -> dict[str, Any] | None:
        self._ensure_loaded()
        entry = self._records.get(run_id, {}).get(client_request_id)
        if entry is None:
            return None
        if not _is_active(entry.get("created_at"), self._now_fn()):
            return None
        return deepcopy(entry)

    def put(
        self,
        run_id: str,
        client_request_id: str,
        *,
        inputs: dict[str, Any],
        response: dict[str, Any],
    ) -> None:
        path = self._ensure_loaded()
        now = self._now_fn()
        self._prune_expired(now)
        self._records.setdefault(run_id, {})[client_request_id] = {
            "inputs": deepcopy(inputs),
            "response": deepcopy(response),
            "created_at": iso_timestamp(now),
        }
        self._persist_atomic(path)
