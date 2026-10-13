from __future__ import annotations

from app_context_financial_statement_bundle_support import (
    build_fake_financial_statement_bundle,
)
from app_context_financial_statement_typed_panel_support import (
    build_fake_financials_panel,
)


def build_fake_financials_bundle(
    market: str,
    ticker: str,
    analysis_date: str,
    force_refresh: bool = False,
    scope: str = "bundle",
    build_origin: str = "test",
):
    assert market == "kr"
    assert ticker == "005930"
    assert analysis_date == "2026-05-23"
    assert scope == "financials"
    return build_fake_financial_statement_bundle(
        market=market,
        ticker=ticker,
        analysis_date=analysis_date,
        scope=scope,
        source_timings_ms={"financial_statements": 1240},
        source_status={"financials": "ok"},
        panel_payload=build_fake_financials_panel(),
    )
