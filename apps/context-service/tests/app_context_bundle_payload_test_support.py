from __future__ import annotations

from app_context_bundle_market_summary_support import build_fake_market_summary_cards
from app_context_bundle_panels_support import build_fake_bundle_panels


def build_fake_bundle(
    market: str,
    ticker: str,
    analysis_date: str,
    force_refresh: bool = False,
    scope: str = "bundle",
):
    return {
        "status": "ok",
        "scope": scope,
        "market": market,
        "ticker": ticker,
        "analysis_date": analysis_date,
        "generated_at": "2026-05-23T12:00:00Z",
        "overview": {},
        "source_status": {},
        "warnings": [],
        "market_summary_cards": build_fake_market_summary_cards(),
        "analyst_blocks": {},
        "panels": build_fake_bundle_panels(),
    }
