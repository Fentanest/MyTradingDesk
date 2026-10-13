from __future__ import annotations

import math

from service.providers.adapters.common_yfinance import safe_float, safe_int


def _legacy_safe_int(value):
    if value is None:
        return 0
    try:
        text = str(value).replace(",", "").strip()
        if not text:
            return 0
        return int(float(text))
    except Exception:
        return 0


def _legacy_safe_float(value):
    if value is None:
        return 0.0
    try:
        text = str(value).replace(",", "").strip()
        if not text:
            return 0.0
        return float(text)
    except Exception:
        return 0.0


def test_shared_loose_numeric_parsers_preserve_both_microstructure_copies():
    values = [None, "", "  ", "1,234", "-1,234.75", 42, 3.5, "nan", "bad"]
    for value in values:
        assert safe_int(value) == _legacy_safe_int(value)
        actual_float = safe_float(value)
        legacy_float = _legacy_safe_float(value)
        if math.isnan(legacy_float):
            assert math.isnan(actual_float)
        else:
            assert actual_float == legacy_float
