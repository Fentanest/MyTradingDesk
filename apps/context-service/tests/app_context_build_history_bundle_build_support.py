from __future__ import annotations

from app_context_build_history_payload_support import build_fake_history_bundle


def patch_bundle_build_history_build(monkeypatch):
    monkeypatch.setattr(
        "service.app._build_bundle",
        build_fake_history_bundle,
    )
