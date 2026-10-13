from __future__ import annotations

from collections.abc import Iterable

from kr_scope_noop_callable_support import noop_kr_scope_provider
from service.providers import kr as kr_provider

_REFERENCE_PROVIDER_NAMES = (
    "get_recent_disclosures_dart",
    "fetch_korean_policy_feeds",
    "fetch_us_kr_macro_linkage",
    "get_normalized_insider_activity_dart",
    "get_company_overview_dart",
    "get_industry_code_dart",
    "get_listing_info_krx",
    "get_financial_statement_details_dart",
    "get_recent_periodic_report_body_dart",
    "get_prioritized_note_sections_dart",
    "get_broker_reports",
    "get_earnings_call_transcript",
    "get_market_snapshot_krx",
    "get_market_microstructure_overview",
)
def patch_kr_scope_reference_noops(monkeypatch, *, skip: Iterable[str] = ()) -> None:
    skipped = set(skip)
    for name in _REFERENCE_PROVIDER_NAMES:
        if name in skipped:
            continue
        monkeypatch.setattr(kr_provider, name, noop_kr_scope_provider)
