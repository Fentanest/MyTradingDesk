from __future__ import annotations


def build_typed_content_bundle_payload(
    *,
    scope: str,
    panel_key: str,
    panel_payload: dict,
    source_timings_ms: dict | None = None,
) -> dict:
    return {
        "status": "ok",
        "scope": scope,
        "source_timings_ms": source_timings_ms or {},
        "warnings": [],
        "panels": {
            panel_key: panel_payload,
        },
    }
