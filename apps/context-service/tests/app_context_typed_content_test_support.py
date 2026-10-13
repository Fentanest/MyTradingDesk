from __future__ import annotations

from app_context_typed_content_bundle_support import (
    build_typed_content_bundle_loader,
)
from app_context_typed_content_fetch_support import fetch_typed_content_response


def fetch_typed_content_payload(
    monkeypatch,
    *,
    path: str,
    panel_key: str,
    panel_payload: dict,
    source_timings_ms: dict | None = None,
) -> dict:
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_typed_content_bundle_loader(
            panel_key=panel_key,
            panel_payload=panel_payload,
            source_timings_ms=source_timings_ms,
        ),
    )
    return fetch_typed_content_response(path)
