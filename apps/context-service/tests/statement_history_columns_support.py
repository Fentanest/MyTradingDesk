from __future__ import annotations

import pandas as pd


def build_statement_history_columns() -> tuple[pd.DatetimeIndex, pd.DatetimeIndex]:
    annual_columns = pd.to_datetime(
        [
            "2022-12-31",
            "2023-12-31",
            "2024-12-31",
            "2025-12-31",
            "2026-12-31",
        ]
    )
    quarterly_columns = pd.to_datetime(
        [
            "2025-03-31",
            "2025-06-30",
            "2025-09-30",
            "2025-12-31",
            "2026-03-31",
            "2026-06-30",
            "2026-09-30",
            "2026-12-31",
        ]
    )
    return annual_columns, quarterly_columns
