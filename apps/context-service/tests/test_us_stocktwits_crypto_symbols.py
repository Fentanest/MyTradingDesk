from __future__ import annotations

import pytest

from service.providers.adapters import us_stocktwits


@pytest.mark.parametrize(
    ("ticker", "expected"),
    [
        ("BTC-USD", "BTC.X"),
        ("btcusd", "BTC.X"),
        ("eth-usd", "ETH.X"),
        ("ETH-USDT", "ETH.X"),
        ("SOL-USDC", "SOL.X"),
        ("AMD", "AMD"),
        ("amd", "AMD"),
        ("BRK-B", "BRK-B"),
        ("GOLD", "GOLD"),
        ("XYZ-USD", "XYZ-USD"),
    ],
)
def test_stocktwits_symbol_maps_only_known_crypto_pairs(ticker, expected):
    assert us_stocktwits._stocktwits_symbol(ticker) == expected
