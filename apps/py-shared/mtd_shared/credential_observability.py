"""Shared five-field credential observation ledger core.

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
from collections.abc import Sequence
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

_SAFE = re.compile(r"^[a-z0-9][a-z0-9._:-]{0,127}$")
_REQUIRED_FIELDS = frozenset(
    {
        "timestamp",
        "owner",
        "logical_credential",
        "operation_class",
        "success_failure_class",
    }
)
_DEFAULT_LOCK = threading.Lock()


def normalize_observation_label(value: str, label: str = "label") -> str:
    normalized = str(value).strip().lower()
    if not _SAFE.fullmatch(normalized):
        raise ValueError(f"invalid credential observation {label}")
    return normalized


def record_credential_observation(
    *,
    owner: str,
    ledger_path: Path,
    logical_credential: str,
    operation_class: str,
    success_failure_class: str,
    lock: threading.Lock | None = None,
    logger: logging.Logger | None = None,
    field_labels: tuple[str, str, str] = ("label", "label", "label"),
) -> None:
    credential_label, operation_label, result_label = field_labels
    event = {
        "timestamp": datetime.now(UTC).isoformat(),
        "owner": owner,
        "logical_credential": normalize_observation_label(
            logical_credential, credential_label
        ),
        "operation_class": normalize_observation_label(
            operation_class, operation_label
        ),
        "success_failure_class": normalize_observation_label(
            success_failure_class, result_label
        ),
    }
    active_logger = logger if logger is not None else logging.getLogger(__name__)
    try:
        ledger_path.parent.mkdir(parents=True, mode=0o750, exist_ok=True)
        lock_path = ledger_path.with_suffix(".lock")
        active_lock = lock if lock is not None else _DEFAULT_LOCK
        with active_lock, lock_path.open("a+", encoding="utf-8") as lock_file:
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
        active_logger.warning("credential observation recorder is unavailable")


def latest_observations(ledger_path: Path) -> dict[str, dict[str, Any]]:
    latest: dict[str, dict[str, Any]] = {}
    try:
        lines = ledger_path.read_text(encoding="utf-8").splitlines()
    except OSError:
        return latest
    for line in lines:
        try:
            event = json.loads(line)
        except (json.JSONDecodeError, TypeError):
            continue
        if not isinstance(event, dict) or set(event) != _REQUIRED_FIELDS:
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


def build_credential_status(
    *,
    owner: str,
    ledger_path: Path,
    declared: Sequence[tuple[str, str, str]],
) -> dict[str, Any]:
    latest = latest_observations(ledger_path)
    credentials: list[dict[str, Any]] = []
    for logical, kind, env_name in declared:
        status = latest.get(logical, {})
        credentials.append(
            {
                "id": logical,
                "owner": owner,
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
