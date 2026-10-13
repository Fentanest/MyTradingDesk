"""TradingAgents owner implementation of the five-field credential ledger."""

from __future__ import annotations

from datetime import datetime, timezone
import fcntl
import json
import logging
import os
from pathlib import Path
import re
import threading
from typing import Any

from tradingagents.runtime_state import tradingagents_state_dir


_LOCK = threading.Lock()
logger = logging.getLogger(__name__)
_SAFE = re.compile(r"^[a-z0-9][a-z0-9._:-]{0,127}$")
_DECLARED = (
    ("alpha-vantage", "api_key", "ALPHA_VANTAGE_API_KEY"),
    ("opendart-tradingagents", "api_key", "OPENDART_API_KEY"),
)


def _path() -> Path:
    return tradingagents_state_dir() / "credential-observations.jsonl"


def _normalize(value: str) -> str:
    value = str(value).strip().lower()
    if not _SAFE.fullmatch(value):
        raise ValueError("invalid credential observation label")
    return value


def record_credential_observation(
    logical_credential: str,
    operation_class: str,
    success_failure_class: str,
) -> None:
    event = {
        "timestamp": datetime.now(timezone.utc).isoformat(),
        "owner": "tradingagents",
        "logical_credential": _normalize(logical_credential),
        "operation_class": _normalize(operation_class),
        "success_failure_class": _normalize(success_failure_class),
    }
    try:
        path = _path()
        path.parent.mkdir(parents=True, mode=0o750, exist_ok=True)
        lock_path = path.with_suffix(".lock")
        with _LOCK, lock_path.open("a+", encoding="utf-8") as lock_file:
            fcntl.flock(lock_file.fileno(), fcntl.LOCK_EX)
            try:
                if path.is_symlink():
                    raise OSError("credential observation ledger must not be a symlink")
                descriptor = os.open(
                    path,
                    os.O_CREAT | os.O_APPEND | os.O_WRONLY | os.O_NOFOLLOW,
                    0o640,
                )
                try:
                    os.fchmod(descriptor, 0o640)
                    body = (
                        json.dumps(event, ensure_ascii=False, separators=(",", ":"))
                        + "\n"
                    ).encode("utf-8")
                    if os.write(descriptor, body) != len(body):
                        raise OSError("credential observation ledger short write")
                    os.fsync(descriptor)
                finally:
                    os.close(descriptor)
            finally:
                fcntl.flock(lock_file.fileno(), fcntl.LOCK_UN)
    except OSError:
        logger.warning("credential observation recorder is unavailable")


def _latest() -> dict[str, dict[str, Any]]:
    latest: dict[str, dict[str, Any]] = {}
    try:
        lines = _path().read_text(encoding="utf-8").splitlines()
    except OSError:
        return latest
    for line in lines:
        try:
            event = json.loads(line)
        except (json.JSONDecodeError, TypeError):
            continue
        if not isinstance(event, dict) or set(event) != {
            "timestamp",
            "owner",
            "logical_credential",
            "operation_class",
            "success_failure_class",
        }:
            continue
        logical = str(event.get("logical_credential") or "")
        if not _SAFE.fullmatch(logical):
            continue
        status = latest.setdefault(logical, {})
        status.update(
            {
                "last_observed_at": str(event.get("timestamp") or ""),
                "last_operation_class": str(event.get("operation_class") or ""),
                "last_result_class": str(event.get("success_failure_class") or ""),
            }
        )
        key = (
            "last_success_at"
            if event.get("success_failure_class") == "success"
            else "last_failure_at"
        )
        status[key] = event.get("timestamp")
    return latest


def credential_status() -> dict[str, Any]:
    latest = _latest()
    credentials = []
    for logical, kind, env_name in _DECLARED:
        status = latest.get(logical, {})
        credentials.append(
            {
                "id": logical,
                "owner": "tradingagents",
                "credential_kind": kind,
                "configured": bool(os.getenv(env_name, "").strip()),
                "last_operation_class": status.get("last_operation_class", ""),
                "last_result_class": status.get("last_result_class", ""),
                "last_observed_at": status.get("last_observed_at", ""),
                "last_success_at": status.get("last_success_at", ""),
                "last_failure_at": status.get("last_failure_at", ""),
            }
        )
    return {"credentials": credentials}
