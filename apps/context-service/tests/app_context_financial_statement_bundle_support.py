from __future__ import annotations


def build_fake_financial_statement_bundle(
    *,
    market: str,
    ticker: str,
    analysis_date: str,
    scope: str,
    source_timings_ms: dict,
    source_status: dict,
    panel_payload: dict,
) -> dict:
    return {
        "status": "ok",
        "scope": scope,
        "market": market,
        "ticker": ticker,
        "analysis_date": analysis_date,
        "generated_at": "2026-05-23T12:00:00Z",
        "cache_ttl_seconds": 900,
        "source_timings_ms": source_timings_ms,
        "source_status": source_status,
        "warnings": [],
        "panels": {
            "financials": panel_payload
        },
    }
