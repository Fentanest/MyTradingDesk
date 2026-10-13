from __future__ import annotations

import pandas as pd

from statement_history_annual_frame_support import build_annual_statement_history_frames
from statement_history_columns_support import build_statement_history_columns
from statement_history_metric_index_support import build_statement_history_metric_indexes
from statement_history_quarterly_frame_support import build_quarterly_statement_history_frames


def build_dummy_statement_history_frames() -> dict[str, pd.DataFrame]:
    annual_columns, quarterly_columns = build_statement_history_columns()
    income_index, balance_index, cashflow_index = (
        build_statement_history_metric_indexes()
    )

    frames = build_annual_statement_history_frames(
        annual_columns, income_index, balance_index, cashflow_index
    )
    frames.update(
        build_quarterly_statement_history_frames(
            quarterly_columns, income_index, balance_index, cashflow_index
        )
    )
    return frames
