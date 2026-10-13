from __future__ import annotations

import pandas as pd


def build_quarterly_cashflow_frame(
    quarterly_columns, cashflow_index: list[str]
) -> pd.DataFrame:
    return pd.DataFrame(
        {
            quarterly_columns[0]: [28, -14, 8, -9, 19, 6],
            quarterly_columns[1]: [30, -15, 9, -10, 20, 7],
            quarterly_columns[2]: [32, -16, 10, -11, 21, 7],
            quarterly_columns[3]: [34, -18, 11, -12, 22, 8],
            quarterly_columns[4]: [36, -19, 12, -13, 23, 8],
            quarterly_columns[5]: [39, -20, 13, -14, 25, 9],
            quarterly_columns[6]: [41, -21, 14, -15, 26, 10],
            quarterly_columns[7]: [44, -23, 15, -16, 28, 11],
        },
        index=cashflow_index,
    )
