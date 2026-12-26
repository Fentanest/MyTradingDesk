from __future__ import annotations

from app_context_source_alias_payload_test_support import (
    build_fake_source_alias_bundle,
)
from app_context_support import build_bundle_loader, fetch_api_response


def fetch_source_alias_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    captured: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_bundle_loader(captured, payload_factory=build_fake_source_alias_bundle),
    )
    response = fetch_api_response(
        "get",
        "/sources/kr/005930/headlines",
        params={"analysis_date": "2026-05-23"},
    )
    return response, captured
