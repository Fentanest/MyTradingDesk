from __future__ import annotations


def build_fake_panel_envelope(*, scope: str) -> dict:
    return {
        "status": "ok",
        "scope": scope,
        "generated_at": "2026-05-23T12:00:00Z",
        "cache_ttl_seconds": 900,
        "source_timings_ms": {"official_filing_body": 42},
        "source_status": {"official": "ok"},
        "warnings": [],
        "stale_reason": "cached upstream timeout",
    }
