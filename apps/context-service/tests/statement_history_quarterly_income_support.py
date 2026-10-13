from __future__ import annotations

import pandas as pd


def build_quarterly_income_frame(
    quarterly_columns, income_index: list[str]
) -> pd.DataFrame:
    return pd.DataFrame(
        {
            quarterly_columns[0]: [230, 105, 30, 26, 18, 2],
            quarterly_columns[1]: [240, 110, 35, 31, 21, 2],
            quarterly_columns[2]: [250, 115, 38, 34, 24, 2],
            quarterly_columns[3]: [260, 120, 42, 38, 27, 3],
            quarterly_columns[4]: [270, 123, 44, 40, 30, 3],
            quarterly_columns[5]: [280, 127, 47, 43, 32, 3],
            quarterly_columns[6]: [290, 130, 49, 45, 34, 3],
            quarterly_columns[7]: [300, 135, 55, 50, 39, 4],
        },
        index=income_index,
    )
