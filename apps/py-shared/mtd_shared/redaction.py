"""Canonical API-key redaction helpers shared by vendor adapters."""

from __future__ import annotations

from collections.abc import Mapping
from typing import Any


def redact_api_key(value: object, api_key: str) -> str:
    message = str(value)
    return message.replace(api_key, "[REDACTED]") if api_key else message


def redact_params_api_key(
    value: object,
    params: Mapping[str, Any],
    key_name: str = "crtfc_key",
) -> str:
    message = str(value)
    key = str(params.get(key_name) or "")
    return message.replace(key, "[REDACTED]") if key else message


__all__ = [
    "redact_api_key",
    "redact_params_api_key",
]
