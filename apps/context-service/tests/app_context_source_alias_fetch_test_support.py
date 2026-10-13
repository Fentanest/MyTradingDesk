from __future__ import annotations

from app_context_source_alias_bundle_support import build_fake_source_alias_bundle_loader
from app_context_source_alias_fetch_support import fetch_source_alias_response


def fetch_source_alias_payload(monkeypatch) -> tuple[dict, list[tuple[str, str, str, bool, str]]]:
    captured: list[tuple[str, str, str, bool, str]] = []
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_fake_source_alias_bundle_loader(captured),
    )
    return fetch_source_alias_response(), captured
