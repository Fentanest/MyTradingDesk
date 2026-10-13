from __future__ import annotations

from typing import TypedDict


DEFAULT_TICKER = "TEST"
DEFAULT_DATE = "2026-04-20"


class SimpleState(TypedDict):
    count: int
