from __future__ import annotations

from app_context_bundle_callback_support import build_fake_bundle_loader
from app_context_bundle_fetch_support import fetch_bundle_response


def fetch_bundle_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    captured: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_fake_bundle_loader(captured),
    )
    return fetch_bundle_response(), captured
