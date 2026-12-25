from __future__ import annotations

import pytest
from mtd_shared import kr_web_common
from mtd_shared.symbols import (
    CRYPTO_BASES,
    CRYPTO_QUOTES,
    crypto_base,
    domestic_code_from_ticker,
    normalize_domestic_stock_code,
    safe_ticker_component,
    stock_code_from_ticker,
)


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("BTC-USD", "BTC"),
        ("BTCUSD", "BTC"),
        ("btc-usdt", "BTC"),
        ("ETH-USDC", "ETH"),
        ("SOLUSD+", "SOL"),
        ("DOGEUSD", "DOGE"),
        ("LINK-USD", "LINK"),
        ("AAPL", None),
        ("GOLD", None),
        ("XYZ-USD", None),
        ("USD", None),
        ("", None),
        (None, None),
    ],
)
def test_crypto_base_known_quotes_only(raw, expected) -> None:
    assert crypto_base(raw) == expected


def test_crypto_constants_and_kr_web_reexport_surface() -> None:
    assert "BTC" in CRYPTO_BASES and "LINK" in CRYPTO_BASES
    assert CRYPTO_QUOTES == ("USDT", "USDC", "USD")
    assert kr_web_common.stock_code_from_ticker is stock_code_from_ticker


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("005930", "005930"),
        ("5930", "005930"),
        ("0005D0", "0005D0"),
        ("A005930", "005930"),
        ("a0005d0", "0005D0"),
        ("A123", "000123"),
        (" 12 ", "000012"),
        ("1234567", None),
        ("-", None),
        ("", None),
        ("５９３０", None),
        ("abc123", None),
    ],
)
def test_normalize_domestic_stock_code(raw, expected) -> None:
    assert normalize_domestic_stock_code(raw) == expected


@pytest.mark.parametrize(
    ("ticker", "expected"),
    [
        ("005930", "005930"),
        ("005930.KS", "005930"),
        ("005930.KQ", "005930"),
        (" a0005d0.kq ", "0005D0"),
        ("0005D0", "0005D0"),
        ("1234", None),
        ("BRK.B", None),
        ("", None),
    ],
)
def test_domestic_code_from_ticker(ticker, expected) -> None:
    assert domestic_code_from_ticker(ticker) == expected


@pytest.mark.parametrize(
    ("ticker", "expected"),
    [
        ("005930", "005930"),
        ("005930.KS", "005930"),
        (" 005930.kq ", "005930"),
        ("0005D0", None),
        ("0005D0.KQ", None),
        ("BRK-B", None),
        ("AAPL", None),
        ("", None),
    ],
)
def test_stock_code_from_ticker_six_digit_only(ticker, expected) -> None:
    assert stock_code_from_ticker(ticker) == expected


@pytest.mark.parametrize(
    "ticker",
    ["AAPL", "005930.KS", "GC=F", "EURUSD=X", "^GSPC", "BTC-USD", "BRK.B", "XAUUSD+"],
)
def test_safe_ticker_component_allows_documented_symbols(ticker) -> None:
    assert safe_ticker_component(ticker) == ticker


@pytest.mark.parametrize(
    "bad",
    ["", "../etc/passwd", "a/b", "a b", "..", ".", "...", "GC=F;rm", "a\nb", "x" * 33],
)
def test_safe_ticker_component_rejects_unsafe_values(bad) -> None:
    with pytest.raises(ValueError):
        safe_ticker_component(bad)
    with pytest.raises(ValueError):
        safe_ticker_component(None)  # type: ignore[arg-type]


def test_safe_ticker_component_respects_max_len() -> None:
    assert safe_ticker_component("A" * 40, max_len=40) == "A" * 40
