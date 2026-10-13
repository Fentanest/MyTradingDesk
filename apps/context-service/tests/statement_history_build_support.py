from __future__ import annotations

from service.providers.adapters import statement_history

from statement_history_frame_fixture_support import build_dummy_statement_history_frames


def build_dummy_statement_history_groups(monkeypatch):
    frames = build_dummy_statement_history_frames()
    monkeypatch.setattr(
        statement_history,
        "get_us_sec_dataframes",
        lambda *_args, **_kwargs: (
            {
                "income": frames["income_stmt"],
                "balance": frames["balance_sheet"],
                "cashflow": frames["cashflow"],
            },
            {
                "income": frames["quarterly_income_stmt"],
                "balance": frames["quarterly_balance_sheet"],
                "cashflow": frames["quarterly_cashflow"],
            },
        ),
    )
    return statement_history.build_statement_history_groups(
        "AMD",
        curr_date="2026-12-31",
        market="us",
    )
