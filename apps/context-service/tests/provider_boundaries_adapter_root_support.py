from __future__ import annotations

from pathlib import Path

from provider_boundaries_provider_root_support import provider_root


def adapter_root() -> Path:
    return provider_root() / "adapters"
