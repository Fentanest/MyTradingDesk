from __future__ import annotations

from app_context_panel_meta_bundle_support import build_panel_meta_bundle_loader
from app_context_panel_meta_fetch_support import fetch_panel_meta_response


def fetch_panel_meta_payload(
    monkeypatch,
    *,
    path: str,
    panel_key: str,
    panel_payload: dict,
    source_timings_ms: dict | None = None,
    source_status: dict | None = None,
) -> dict:
    monkeypatch.setattr(
        "service.app._load_or_build_bundle",
        build_panel_meta_bundle_loader(
            panel_key=panel_key,
            panel_payload=panel_payload,
            source_timings_ms=source_timings_ms,
            source_status=source_status,
        ),
    )
    return fetch_panel_meta_response(path)
