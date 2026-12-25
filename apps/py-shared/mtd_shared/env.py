"""Pure environment-variable parsing helpers shared across WTS services."""

from __future__ import annotations

import os
from collections.abc import Mapping

TRUTHY_VALUES = frozenset({"1", "true", "yes", "on"})
FALSY_VALUES = frozenset({"0", "false", "no", "off"})


def _lookup(
    name: str, env: Mapping[str, str] | None = None
) -> str | None:
    if env is not None:
        return env.get(name)
    return os.getenv(name)


def parse_bool(raw: str | None) -> bool:
    """Parse a strict boolean literal, raising ``ValueError`` otherwise."""
    lowered = (raw or "").strip().lower()
    if lowered in TRUTHY_VALUES:
        return True
    if lowered in FALSY_VALUES:
        return False
    raise ValueError(f"Unsupported boolean literal: {raw}")


def env_bool(
    name: str,
    default: bool = False,
    *,
    env: Mapping[str, str] | None = None,
    unknown: bool | None = None,
) -> bool:
    """Read a boolean environment variable.

    Missing variables return ``default``. Recognized truthy/falsy literals use
    the shared sets. Unrecognized values return ``unknown`` when supplied, else
    fail closed (``False``).
    """
    raw = _lookup(name, env)
    if raw is None:
        return default
    lowered = raw.strip().lower()
    if lowered in TRUTHY_VALUES:
        return True
    if lowered in FALSY_VALUES:
        return False
    return bool(unknown) if unknown is not None else False


def env_int(
    name: str,
    default: int,
    *,
    env: Mapping[str, str] | None = None,
) -> int:
    raw = _lookup(name, env)
    if raw is None:
        return default
    return int(raw.strip())


def env_float(
    name: str,
    default: float,
    *,
    env: Mapping[str, str] | None = None,
) -> float:
    raw = _lookup(name, env)
    if raw is None:
        return default
    return float(raw.strip())


def env_str(
    name: str,
    default: str = "",
    *,
    env: Mapping[str, str] | None = None,
) -> str:
    raw = _lookup(name, env)
    return default if raw is None else raw


__all__ = [
    "FALSY_VALUES",
    "TRUTHY_VALUES",
    "env_bool",
    "env_float",
    "env_int",
    "env_str",
    "parse_bool",
]
