"""Track 12 HTTP error envelope, fixture, exclusion, and parser lockstep."""

from __future__ import annotations

import json
from pathlib import Path


from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]
CONTRACT = ROOT / "apps/open-trading-api/contracts/http-error-contract.json"


def _contract() -> dict:
    return json.loads(CONTRACT.read_text(encoding="utf-8"))
