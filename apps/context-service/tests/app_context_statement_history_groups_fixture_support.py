from __future__ import annotations


TYPED_HISTORY_GROUPS = [
    {
        "id": "income_annual",
        "title": "손익계산서",
        "group_kind": "statement",
        "granularity": "annual",
        "unit_label": "백만원",
        "periods": ["2022", "2023", "2024", "2025"],
        "series": [{"label": "매출액", "values": [10.0, 11.0, 12.0, 13.0]}],
        "rows": [{"label": "매출액", "values": [10.0, 11.0, 12.0, 13.0]}],
    }
]


BACKFILLED_TYPED_HISTORY_GROUPS = [
    {
        "id": "profitability_annual",
        "title": "수익성",
        "group_kind": "ratio",
        "granularity": "annual",
        "periods": ["2022", "2023", "2024", "2025"],
        "series": [{"label": "영업이익률", "values": [10.0, 12.0, 13.0, 14.0]}],
        "rows": [{"label": "영업이익률", "values": [10.0, 12.0, 13.0, 14.0]}],
    }
]
