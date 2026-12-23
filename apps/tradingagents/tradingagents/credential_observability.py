"""TradingAgents owner implementation of the five-field credential ledger."""

from __future__ import annotations

import logging
import re
import threading
from pathlib import Path
from typing import Any

import mtd_shared.credential_observability as _shared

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
    return _shared.normalize_observation_label(value)


def record_credential_observation(
    logical_credential: str,
    operation_class: str,
    success_failure_class: str,
) -> None:
    _shared.record_credential_observation(
        owner="tradingagents",
        ledger_path=_path(),
        logical_credential=logical_credential,
        operation_class=operation_class,
        success_failure_class=success_failure_class,
        lock=_LOCK,
        logger=logger,
        field_labels=("label", "label", "label"),
    )


def _latest() -> dict[str, dict[str, Any]]:
    return _shared.latest_observations(_path())


def credential_status() -> dict[str, Any]:
    return _shared.build_credential_status(
        owner="tradingagents", ledger_path=_path(), declared=_DECLARED
    )
