from __future__ import annotations

from cli.models import AssetType
from cli.utils import detect_asset_type


def test_detects_crypto_pair_symbols() -> None:
    assert detect_asset_type("BTC-USD") == AssetType.CRYPTO
    assert detect_asset_type("eth-usd") == AssetType.CRYPTO
