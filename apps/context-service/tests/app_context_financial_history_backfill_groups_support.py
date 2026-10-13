from __future__ import annotations

from app_context_statement_history_groups_fixture_support import (
    BACKFILLED_TYPED_HISTORY_GROUPS,
)


def patch_financial_history_backfill_groups(monkeypatch):
    monkeypatch.setattr(
        "service.app.build_statement_history_groups",
        lambda ticker, curr_date=None, market="kr": BACKFILLED_TYPED_HISTORY_GROUPS,
    )
