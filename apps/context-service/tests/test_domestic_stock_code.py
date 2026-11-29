import json
from pathlib import Path

from service.domestic_stock_code import normalize_domestic_stock_code
from service.providers.adapters.candle_store import CandleStoreKey, map_daily_key


def test_domestic_short_code_contract():
    cases = Path(__file__).resolve().parents[2] / "open-trading-api/contracts/domestic-stock-code-cases.json"
    rows = json.loads(cases.read_text(encoding="utf-8"))
    assert rows
    for raw, expected in rows:
        assert (normalize_domestic_stock_code(raw) or "") == expected, raw


def test_domestic_candle_key_preserves_alphanumeric_code_and_suffix_aliases():
    for symbol in ("0005D0", "A0005D0", "0005D0.KS", "a0005d0.kq"):
        assert map_daily_key(symbol) == CandleStoreKey("equity_kr", "krx", "0005D0")
    assert map_daily_key("000050") == CandleStoreKey("equity_kr", "krx", "000050")
    assert map_daily_key("BRK.B") == CandleStoreKey("equity_us", "us", "BRK.B")
