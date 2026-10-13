from __future__ import annotations

from provider_boundaries_root_support import adapter_root


def read_adapter_source(filename: str) -> str:
    return (adapter_root() / filename).read_text(encoding="utf-8")
