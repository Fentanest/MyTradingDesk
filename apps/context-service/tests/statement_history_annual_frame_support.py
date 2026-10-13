from __future__ import annotations

import pandas as pd

from statement_history_annual_balance_support import build_annual_balance_frame
from statement_history_annual_cashflow_support import build_annual_cashflow_frame
from statement_history_annual_income_support import build_annual_income_frame


def build_annual_statement_history_frames(
    annual_columns,
    income_index: list[str],
    balance_index: list[str],
    cashflow_index: list[str],
) -> dict[str, pd.DataFrame]:
    return {
        "income_stmt": build_annual_income_frame(annual_columns, income_index),
        "balance_sheet": build_annual_balance_frame(annual_columns, balance_index),
        "cashflow": build_annual_cashflow_frame(annual_columns, cashflow_index),
    }
