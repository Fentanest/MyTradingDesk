from __future__ import annotations

from provider_boundaries_root_support import provider_root


def read_provider_source(filename: str) -> str:
    return (provider_root() / filename).read_text(encoding="utf-8")
