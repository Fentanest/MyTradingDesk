from __future__ import annotations

from cli.models import AssetType
from cli.utils import detect_asset_type


def test_defaults_non_crypto_symbols_to_stock() -> None:
    assert detect_asset_type("AAPL") == AssetType.STOCK
    assert detect_asset_type("SPY") == AssetType.STOCK
