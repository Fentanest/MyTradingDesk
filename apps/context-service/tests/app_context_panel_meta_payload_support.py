from __future__ import annotations


def build_panel_meta_bundle_payload(
    *,
    market: str,
    ticker: str | None = None,
    analysis_date: str | None = None,
    force_refresh: bool = False,
    scope: str,
    panel_key: str,
    panel_payload: dict,
    source_timings_ms: dict | None = None,
    source_status: dict | None = None,
) -> dict:
    return {
        "status": "ok",
        "scope": scope,
        "market": market,
        "generated_at": "2026-05-23T12:00:00Z",
        "source_timings_ms": source_timings_ms or {},
        "source_status": source_status or {},
        "warnings": [],
        "panels": {
            panel_key: panel_payload,
        },
    }
