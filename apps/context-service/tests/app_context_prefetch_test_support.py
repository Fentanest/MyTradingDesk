from __future__ import annotations

from app_context_prefetch_payload_support import build_prefetch_bundle_payload
from app_context_support import build_bundle_loader, fetch_api_response


def fetch_prefetch_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    captured: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_bundle_loader(captured, payload_factory=build_prefetch_bundle_payload),
    )
    response = fetch_api_response(
        "post",
        "/api/context/kr/005930/prefetch",
        params={"analysis_date": "2026-05-23"},
        json_body={"scopes": ["financials", "reports", "official"], "force_refresh": False},
    )
    return response, captured
