"""Five-field credential observation ledger for context-service transports.

The recorder intentionally cannot accept URLs, parameters, payloads, raw
exceptions, or credential values. Derived status is reconstructed from the
append-only events and exposed by a sanitized owner endpoint.
"""

from __future__ import annotations

import logging
import os
import re
import threading
from pathlib import Path
from typing import Any

import mtd_shared.credential_observability as _shared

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
    return _shared.normalize_observation_label(value, label)


def record_credential_observation(
    logical_credential: str,
    operation_class: str,
    success_failure_class: str,
) -> None:
    """Durably append the exact common DTO after one transport boundary."""
    _shared.record_credential_observation(
        owner="context-service",
        ledger_path=_ledger_path(),
        logical_credential=logical_credential,
        operation_class=operation_class,
        success_failure_class=success_failure_class,
        lock=_LOCK,
        logger=logger,
        field_labels=("credential", "operation class", "success/failure class"),
    )


def _latest() -> dict[str, dict[str, Any]]:
    return _shared.latest_observations(_ledger_path())


def credential_status() -> dict[str, Any]:
    return _shared.build_credential_status(
        owner="context-service", ledger_path=_ledger_path(), declared=_DECLARED
    )
