"""Pure base-URL normalization shared by adapters and web bridges."""

from __future__ import annotations

import re


def normalize_open_trading_api_base_url(value: str) -> str:
    """Normalize an open-trading-api base URL to end with ``/api``."""
    url = (value or "").strip().rstrip("/")
    if not url:
        return ""
    if re.search(r"/api$", url):
        return url
    return f"{url}/api"


def normalize_gateway_base_url(value: str) -> str:
    """Alias for the gateway base-URL normalization rule."""
    return normalize_open_trading_api_base_url(value)


__all__ = [
    "normalize_gateway_base_url",
    "normalize_open_trading_api_base_url",
]
