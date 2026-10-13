from __future__ import annotations

from app_context_bundle_scope_alias_bundle_support import (
    build_bundle_scope_alias_loader,
)
from app_context_bundle_scope_alias_fetch_support import (
    fetch_bundle_scope_alias_response,
)


def fetch_bundle_scope_alias_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    calls: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_bundle_scope_alias_loader(calls),
    )
    return fetch_bundle_scope_alias_response(), calls
