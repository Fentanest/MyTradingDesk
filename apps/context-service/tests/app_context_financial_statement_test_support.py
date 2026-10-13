from __future__ import annotations

from app_context_financial_statement_fetch_support import fetch_financial_statement_payload
from app_context_financial_statement_typed_payload_support import build_fake_financials_bundle


def fetch_financials_payload(monkeypatch) -> dict:
    monkeypatch.setattr("service.app._load_or_build_bundle", build_fake_financials_bundle)
    return fetch_financial_statement_payload(monkeypatch)
