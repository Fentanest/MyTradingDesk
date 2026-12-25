from __future__ import annotations

import pytest

from mtd_shared.url_utils import (
    normalize_gateway_base_url,
    normalize_open_trading_api_base_url,
)


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("", ""),
        ("   ", ""),
        ("http://gateway:2997", "http://gateway:2997/api"),
        ("http://gateway:2997/", "http://gateway:2997/api"),
        ("http://gateway:2997/api", "http://gateway:2997/api"),
        ("http://gateway:2997/api/", "http://gateway:2997/api"),
    ],
)
def test_normalize_base_urls(raw: str, expected: str) -> None:
    assert normalize_open_trading_api_base_url(raw) == expected
    assert normalize_gateway_base_url(raw) == expected
