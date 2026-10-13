from __future__ import annotations

from app_context_financial_history_backfill_test_support import fetch_financials_backfilled_payload
from app_context_statement_history_groups_fixture_support import BACKFILLED_TYPED_HISTORY_GROUPS


def test_financial_panel_endpoint_backfills_statement_history_groups_when_missing(monkeypatch):
    payload = fetch_financials_backfilled_payload(monkeypatch)

    assert payload["meta"]["statement_history_groups"] == BACKFILLED_TYPED_HISTORY_GROUPS
