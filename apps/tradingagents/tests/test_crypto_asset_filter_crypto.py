from __future__ import annotations

from cli.models import AnalystType, AssetType
from cli.utils import filter_analysts_for_asset_type


def test_filters_out_fundamentals_analyst_for_crypto() -> None:
    analysts = [
        AnalystType.MARKET,
        AnalystType.SOCIAL,
        AnalystType.NEWS,
        AnalystType.FUNDAMENTALS,
    ]

    assert filter_analysts_for_asset_type(analysts, AssetType.CRYPTO) == [
        AnalystType.MARKET,
        AnalystType.SOCIAL,
        AnalystType.NEWS,
    ]
