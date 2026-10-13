from __future__ import annotations

from app_context_panel_bundle_support import build_fake_panel_bundle_loader
from app_context_panel_fetch_support import fetch_panel_response


def fetch_panel_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    captured: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_fake_panel_bundle_loader(captured),
    )
    return fetch_panel_response(), captured
