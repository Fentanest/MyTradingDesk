from __future__ import annotations

import pandas as pd

from statement_history_quarterly_balance_support import build_quarterly_balance_frame
from statement_history_quarterly_cashflow_support import build_quarterly_cashflow_frame
from statement_history_quarterly_income_support import build_quarterly_income_frame


def build_quarterly_statement_history_frames(
    quarterly_columns,
    income_index: list[str],
    balance_index: list[str],
    cashflow_index: list[str],
) -> dict[str, pd.DataFrame]:
    return {
        "quarterly_income_stmt": build_quarterly_income_frame(
            quarterly_columns, income_index
        ),
        "quarterly_balance_sheet": build_quarterly_balance_frame(
            quarterly_columns, balance_index
        ),
        "quarterly_cashflow": build_quarterly_cashflow_frame(
            quarterly_columns, cashflow_index
        ),
    }
