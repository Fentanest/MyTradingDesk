from __future__ import annotations

from cli.models import AnalystType, AssetType
from cli.utils import filter_analysts_for_asset_type


def test_keeps_all_analysts_for_stock() -> None:
    analysts = [
        AnalystType.MARKET,
        AnalystType.SOCIAL,
        AnalystType.NEWS,
        AnalystType.FUNDAMENTALS,
    ]

    assert filter_analysts_for_asset_type(analysts, AssetType.STOCK) == analysts
