"""Track 12 healthcheck contract.

Compose orders HTTP backends by readiness, while the container restart policy
observes process liveness. UI reachability and datastore-native probes stay in
their established form; turning UI page loads into backend readiness probes was
rejected because it would erase those distinct failure signals.
"""

from __future__ import annotations

from pathlib import Path

import yaml


ROOT = Path(__file__).resolve().parents[2]


def _services() -> dict:
    return yaml.safe_load((ROOT / "docker-compose.yml").read_text(encoding="utf-8"))["services"]


def _health_command(service: dict) -> str:
    return " ".join(service["healthcheck"]["test"])
