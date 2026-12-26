from __future__ import annotations


def build_prefetch_bundle_payload(
    *,
    scope: str,
    market: str,
    ticker: str,
    analysis_date: str | None = None,
    force_refresh: bool = False,
) -> dict:
    return {
        "status": "ok",
        "scope": scope,
        "market": market,
        "ticker": ticker,
        "generated_at": "2026-05-23T12:00:00Z",
        "source_status": {},
        "warnings": [],
        "panels": {},
    }
