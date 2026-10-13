from __future__ import annotations

import pandas as pd


def build_quarterly_balance_frame(
    quarterly_columns, balance_index: list[str]
) -> pd.DataFrame:
    return pd.DataFrame(
        {
            quarterly_columns[0]: [250, 145, 400, 760, 305, 188, 438, 322],
            quarterly_columns[1]: [255, 150, 410, 780, 308, 190, 442, 338],
            quarterly_columns[2]: [260, 155, 420, 800, 315, 195, 455, 345],
            quarterly_columns[3]: [265, 160, 430, 820, 320, 198, 465, 355],
            quarterly_columns[4]: [275, 168, 450, 860, 330, 205, 485, 375],
            quarterly_columns[5]: [285, 172, 465, 890, 338, 210, 500, 390],
            quarterly_columns[6]: [295, 178, 480, 930, 348, 218, 520, 410],
            quarterly_columns[7]: [310, 184, 500, 960, 355, 224, 536, 424],
        },
        index=balance_index,
    )
