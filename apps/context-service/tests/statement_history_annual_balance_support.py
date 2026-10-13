from __future__ import annotations

import pandas as pd


def build_annual_balance_frame(
    annual_columns, balance_index: list[str]
) -> pd.DataFrame:
    return pd.DataFrame(
        {
            annual_columns[0]: [220, 140, 380, 720, 300, 180, 420, 240],
            annual_columns[1]: [250, 150, 420, 780, 330, 190, 450, 290],
            annual_columns[2]: [270, 170, 460, 860, 350, 200, 510, 350],
            annual_columns[3]: [300, 180, 500, 920, 380, 220, 540, 380],
            annual_columns[4]: [340, 200, 560, 1000, 410, 250, 590, 410],
        },
        index=balance_index,
    )
