from __future__ import annotations

from app_context_refresh_bundle_support import build_refresh_bundle_loader
from app_context_refresh_fetch_support import post_refresh_response


def fetch_refresh_calls(monkeypatch) -> list[tuple[str, str, str, bool, str]]:
    calls: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_refresh_bundle_loader(calls),
    )
    post_refresh_response()
    return calls
