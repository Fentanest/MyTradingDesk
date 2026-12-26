from __future__ import annotations

from tradingagents.dataflows import sec_sources

from _adapter_test_support import build_sec_xbrl_facts_payload


def render_sec_xbrl_details(monkeypatch) -> str:
    monkeypatch.setattr(
        sec_sources,
        "_resolve_company_meta",
        lambda ticker: {"ticker": ticker, "title": "Apple Inc.", "cik": "0000320193"},
    )
    monkeypatch.setattr(
        sec_sources,
        "_find_latest_filing",
        lambda ticker, form_prefixes, curr_date=None: {
            "form": "10-Q",
            "filingDate": "2026-02-01",
            "accessionNumber": "0000320193-26-000001",
        },
    )
    monkeypatch.setattr(
        sec_sources,
        "_request_json",
        lambda url: build_sec_xbrl_facts_payload(include_liabilities=True),
    )
    return sec_sources.get_financial_statement_details_sec("AAPL", "2026-02-15")
