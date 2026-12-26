from __future__ import annotations

from app_context_bundle_scope_alias_payload_support import (
    build_bundle_scope_alias_payload,
)
from app_context_support import build_bundle_loader, fetch_api_response


def fetch_bundle_scope_alias_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    calls: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_bundle_loader(calls, payload_factory=build_bundle_scope_alias_payload),
    )
    response = fetch_api_response(
        "get",
        "/api/context/kr/005930/bundle",
        params={"analysis_date": "2026-05-23", "scope": "company-overview"},
    )
    return response, calls
