from __future__ import annotations

from app_context_build_history_overview_support import build_fake_history_overview
from app_context_build_history_panels_support import build_fake_history_panels


def build_fake_history_bundle(market: str, ticker: str, analysis_date: str, scope: str):
    return {
        "status": "ok",
        "scope": scope,
        "market": market,
        "ticker": ticker,
        "requested_ticker": ticker,
        "analysis_date": analysis_date,
        "generated_at": "2026-05-23T12:00:00Z",
        "overview": build_fake_history_overview(ticker),
        "source_status": {},
        "source_timings_ms": {
            "financial_statements": 4304,
            "insider_activity": 691,
            "policy_feed": 611,
        },
        "warnings": ["partial upstream response"],
        "analyst_blocks": {},
        "panels": build_fake_history_panels(),
    }
