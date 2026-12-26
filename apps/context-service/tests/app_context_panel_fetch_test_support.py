from __future__ import annotations

from app_context_panel_payload_test_support import build_fake_panel_bundle
from app_context_support import build_bundle_loader, fetch_api_response


def fetch_panel_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    captured: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_bundle_loader(captured, payload_factory=build_fake_panel_bundle),
    )
    response = fetch_api_response(
        "get",
        "/api/context/us/nvda/official",
        params={"analysis_date": "2026-05-23"},
    )
    return response, captured
