from __future__ import annotations

from app_context_support import build_bundle_loader, fetch_api_response
from app_context_typed_content_payload_support import (
    build_typed_content_bundle_payload,
)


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
        build_bundle_loader(
            record=False,
            payload_factory=build_typed_content_bundle_payload,
            payload_kwargs={
                "panel_key": panel_key,
                "panel_payload": panel_payload,
                "source_timings_ms": source_timings_ms,
            },
        ),
    )
    return fetch_api_response(
        "get",
        path,
        params={"analysis_date": "2026-05-23"},
    )
