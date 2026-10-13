from __future__ import annotations

from service.providers.adapters import us_sec
from us_sec_xbrl_facts_payload_support import build_sec_xbrl_facts_payload


def install_sec_xbrl_request_fakes(monkeypatch) -> None:
    monkeypatch.setattr(
        us_sec,
        "_resolve_company_meta",
        lambda ticker: {"ticker": ticker, "title": "Apple Inc.", "cik": "0000320193"},
    )
    monkeypatch.setattr(
        us_sec,
        "_find_latest_filing",
        lambda ticker, form_prefixes, curr_date=None: {
            "form": "10-Q",
            "filingDate": "2026-02-01",
            "accessionNumber": "0000320193-26-000001",
        },
    )
    monkeypatch.setattr(us_sec, "_request_companyfacts", lambda cik: build_sec_xbrl_facts_payload())
