from __future__ import annotations

import pandas as pd


def build_annual_income_frame(
    annual_columns, income_index: list[str]
) -> pd.DataFrame:
    return pd.DataFrame(
        {
            annual_columns[0]: [1000, 450, 150, 120, 90, 10],
            annual_columns[1]: [1100, 500, 180, 150, 110, 12],
            annual_columns[2]: [1200, 560, 220, 190, 140, 14],
            annual_columns[3]: [1400, 630, 260, 210, 160, 16],
            annual_columns[4]: [1600, 720, 320, 280, 210, 18],
        },
        index=income_index,
    )
