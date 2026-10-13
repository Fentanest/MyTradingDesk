from __future__ import annotations

from app_context_financial_statement_test_support import fetch_financials_payload
from app_context_statement_history_groups_fixture_support import TYPED_HISTORY_GROUPS


def test_financial_panel_endpoint_passes_through_typed_history_groups(monkeypatch):
    payload = fetch_financials_payload(monkeypatch)

    assert payload["meta"]["statement_history_groups"] == TYPED_HISTORY_GROUPS
