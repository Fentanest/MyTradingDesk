from __future__ import annotations

import pandas as pd


def build_annual_cashflow_frame(
    annual_columns, cashflow_index: list[str]
) -> pd.DataFrame:
    return pd.DataFrame(
        {
            annual_columns[0]: [120, -60, 30, -40, 80, 20],
            annual_columns[1]: [140, -70, 35, -44, 96, 24],
            annual_columns[2]: [170, -80, 40, -50, 115, 30],
            annual_columns[3]: [190, -90, 45, -58, 132, 35],
            annual_columns[4]: [220, -100, 50, -64, 156, 42],
        },
        index=cashflow_index,
    )
