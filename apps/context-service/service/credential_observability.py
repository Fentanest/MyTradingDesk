"""Five-field credential observation ledger for context-service transports.

The recorder intentionally cannot accept URLs, parameters, payloads, raw
exceptions, or credential values. Derived status is reconstructed from the
append-only events and exposed by a sanitized owner endpoint.
"""

from __future__ import annotations

import fcntl
import json
import logging
import os
import re
import threading
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

_LOCK = threading.Lock()
logger = logging.getLogger(__name__)
_SAFE = re.compile(r"^[a-z0-9][a-z0-9._:-]{0,127}$")
_DECLARED = (
    ("finnhub", "api_key", "FINNHUB_API_KEY"),
    ("opendart-context", "api_key", "OPENDART_API_KEY"),
    ("sec-client-identity", "client_identity", "SEC_API_USER_AGENT"),
)


def _root() -> Path:
    return Path(os.getenv("CONTEXT_SERVICE_DATA_ROOT", "/app/data")) / "diagnostics"


def _ledger_path() -> Path:
    return _root() / "credential-observations.jsonl"


def _validate(value: str, label: str) -> str:
    normalized = str(value).strip().lower()
    if not _SAFE.fullmatch(normalized):
        raise ValueError(f"invalid credential observation {label}")
    return normalized


def record_credential_observation(
    logical_credential: str,
    operation_class: str,
    success_failure_class: str,
) -> None:
    """Durably append the exact common DTO after one transport boundary."""
    event = {
        "timestamp": datetime.now(timezone.utc).isoformat(),
        "owner": "context-service",
        "logical_credential": _validate(logical_credential, "credential"),
        "operation_class": _validate(operation_class, "operation class"),
        "success_failure_class": _validate(
            success_failure_class, "success/failure class"
        ),
    }
    try:
        root = _root()
        root.mkdir(mode=0o750, parents=True, exist_ok=True)
        ledger_path = _ledger_path()
        lock_path = root / "credential-observations.lock"
        encoded = json.dumps(event, ensure_ascii=False, separators=(",", ":"))
        with _LOCK, lock_path.open("a+", encoding="utf-8") as lock_file:
            fcntl.flock(lock_file.fileno(), fcntl.LOCK_EX)
            try:
                if ledger_path.is_symlink():
                    raise OSError("credential observation ledger must not be a symlink")
                descriptor = os.open(
                    ledger_path,
                    os.O_CREAT | os.O_APPEND | os.O_WRONLY | os.O_NOFOLLOW,
                    0o640,
                )
                try:
                    os.fchmod(descriptor, 0o640)
                    body = (encoded + "\n").encode("utf-8")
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
        lines = _ledger_path().read_text(encoding="utf-8").splitlines()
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
        if event.get("success_failure_class") == "success":
            status["last_success_at"] = event.get("timestamp")
        else:
            status["last_failure_at"] = event.get("timestamp")
    return latest


def credential_status() -> dict[str, Any]:
    latest = _latest()
    credentials: list[dict[str, Any]] = []
    for logical, kind, env_name in _DECLARED:
        status = latest.get(logical, {})
        credentials.append(
            {
                "id": logical,
                "owner": "context-service",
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
