"""Helpers for inferring the market profile behind a ticker.

The project already distinguishes asset classes (stock vs crypto).  The
``market_profile`` layer adds a second dimension for stock analysis so we
can preserve the existing US-centric flow while branching into a Korea-
specific track for ``.KS`` / ``.KQ`` listings.
"""

from __future__ import annotations

import re
from typing import Optional

KR_SUFFIXES = (".KS", ".KQ")
SUPPORTED_MARKET_PROFILES = ("auto", "us", "kr")
_KR_NUMERIC_CODE_RE = re.compile(r"^\d{6}$")


def normalize_market_profile(profile: Optional[str]) -> Optional[str]:
    """Normalize a market-profile string to ``auto`` / ``us`` / ``kr``."""
    if profile is None:
        return None
    normalized = profile.strip().lower()
    return normalized if normalized in SUPPORTED_MARKET_PROFILES else None


def infer_market_profile(
    ticker: str,
    explicit: Optional[str] = None,
) -> str:
    """Infer the market profile from an explicit override or ticker suffix."""
    explicit_profile = normalize_market_profile(explicit)
    if explicit_profile in ("us", "kr"):
        return explicit_profile

    ticker_upper = (ticker or "").strip().upper()
    if ticker_upper.endswith(KR_SUFFIXES):
        return "kr"
    if _KR_NUMERIC_CODE_RE.fullmatch(ticker_upper):
        return "kr"
    return "us"


def is_korean_market_ticker(ticker: str) -> bool:
    """Return True when ``ticker`` belongs to the Korea track."""
    return infer_market_profile(ticker) == "kr"
