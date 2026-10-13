from __future__ import annotations

from app_context_prefetch_bundle_support import build_prefetch_bundle_loader
from app_context_prefetch_fetch_support import fetch_prefetch_response


def fetch_prefetch_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    captured: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_prefetch_bundle_loader(captured),
    )
    return fetch_prefetch_response(), captured
