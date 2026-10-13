from __future__ import annotations


def build_fake_source_alias_bundle(
    market: str,
    ticker: str,
    analysis_date: str,
    force_refresh: bool = False,
    scope: str = "bundle",
):
    return {
        "status": "ok",
        "scope": scope,
        "generated_at": "2026-05-23T12:00:00Z",
        "cache_ttl_seconds": 900,
        "source_timings_ms": {"domestic_media": 14},
        "source_status": {"news": "ok"},
        "warnings": [],
        "panels": {
            "headlines": {
                "kind": "headlines",
                "title": "헤드라인",
                "markdown": "headline panel",
                "status": "ok",
            }
        },
    }
