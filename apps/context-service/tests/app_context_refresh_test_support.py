from __future__ import annotations

from app_context_bundle_payload_test_support import build_fake_bundle
from app_context_support import build_bundle_loader, request_api


def fetch_refresh_calls(monkeypatch) -> list[tuple[str, str, str, bool, str]]:
    calls: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_bundle_loader(calls, payload_factory=build_fake_bundle),
    )
    request_api(
        "post",
        "/api/context/kr/005930/refresh",
        params={"analysis_date": "2026-05-23"},
    )
    return calls
