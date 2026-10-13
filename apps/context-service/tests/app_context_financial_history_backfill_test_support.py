from __future__ import annotations

from app_context_financial_history_backfill_groups_support import (
    patch_financial_history_backfill_groups,
)
from app_context_financial_statement_fetch_support import fetch_financial_statement_payload
from app_context_financial_statement_legacy_payload_support import (
    build_fake_legacy_financials_bundle,
)


def fetch_financials_backfilled_payload(monkeypatch) -> dict:
    monkeypatch.setattr("service.app._load_or_build_bundle", build_fake_legacy_financials_bundle)
    patch_financial_history_backfill_groups(monkeypatch)
    return fetch_financial_statement_payload(monkeypatch)
