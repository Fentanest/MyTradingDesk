"""Canonical symbol, ticker-path, and Korean stock-code helpers.

Shared by context-service and TradingAgents adapters. The functions here are
deterministic and side-effect free; market transport, caching, and credential
handling stay in the service adapters.
"""

from __future__ import annotations

import re

# Bases accepted as crypto. Deliberately a closed list: "GOLD" and "LINK"-like
# tickers are real equities, so an open-ended rule would misroute them.
CRYPTO_BASES = frozenset(
    {"BTC", "ETH", "SOL", "XRP", "ADA", "DOGE", "LTC", "BCH", "DOT", "AVAX", "LINK"}
)
# Longest first so ``USDT``/``USDC`` match before the ``USD`` substring.
CRYPTO_QUOTES = ("USDT", "USDC", "USD")
_CRYPTO_BASES = CRYPTO_BASES
_CRYPTO_QUOTES = CRYPTO_QUOTES

_DOMESTIC_SHORT_CODE = re.compile(r"[0-9][0-9A-Z]{5}")
_DOMESTIC_NUMERIC_ALIAS = re.compile(r"[0-9]{1,6}")

# Tickers can contain letters, digits, dot, dash, underscore, caret
# (index symbols like ^GSPC), equals (futures like GC=F), and plus
# (forex/CFD symbols like XAUUSD+). None of these enable directory
# traversal, so the value never escapes a containing directory when
# interpolated into a path. Anything else is rejected.
_TICKER_PATH_RE = re.compile(r"^[A-Za-z0-9._\-\^=+]+$")


def crypto_base(raw: str) -> str | None:
    """Return the crypto base (e.g. ``BTC``) for a known USD/USDT/USDC-quoted
    crypto symbol in any form the pipeline may hold — ``BTC-USD``, ``BTCUSD``,
    ``BTC-USDT`` — or None for non-crypto symbols. Purely syntactic.
    """
    if not isinstance(raw, str):
        return None
    compact = raw.strip().upper().rstrip("+").replace("-", "")
    for quote in CRYPTO_QUOTES:
        if compact.endswith(quote):
            base = compact[: -len(quote)]
            return base if base in CRYPTO_BASES else None
    return None


def normalize_domestic_stock_code(raw: str) -> str | None:
    """Normalize Korean domestic equity short codes and suffix aliases."""
    text = raw.strip()
    if not text.isascii():
        return None
    code = text.upper()
    if code.startswith("A"):
        suffix = code[1:]
        if _DOMESTIC_SHORT_CODE.fullmatch(suffix) or _DOMESTIC_NUMERIC_ALIAS.fullmatch(suffix):
            code = suffix
    if _DOMESTIC_SHORT_CODE.fullmatch(code):
        return code
    if _DOMESTIC_NUMERIC_ALIAS.fullmatch(code):
        return code.zfill(6)
    return None


def domestic_code_from_ticker(ticker: str) -> str | None:
    """Resolve six-character equity tickers and known Context suffix aliases."""
    text = ticker.strip()
    if text[-3:].upper() in {".KS", ".KQ"}:
        text = text[:-3]
    return normalize_domestic_stock_code(text) if len(text) in (6, 7) else None


def stock_code_from_ticker(ticker: str) -> str | None:
    """Return the six-digit KR stock code for a ticker, or None."""
    base = (ticker or "").strip().upper().split(".", 1)[0]
    return base if len(base) == 6 and base.isdigit() else None


def safe_ticker_component(value: str, *, max_len: int = 32) -> str:
    """Validate ``value`` is safe to interpolate into a filesystem path.

    Tickers come from user CLI input or from LLM tool calls, both of which
    can be influenced by attacker-controlled content (e.g. prompt injection
    embedded in fetched news). Without validation, a value like
    ``"../../../etc/foo"`` flows into ``os.path.join`` / ``Path /`` and
    escapes the configured cache, checkpoint, or results directory.

    Returns ``value`` unchanged when it matches the allowed pattern; raises
    ``ValueError`` otherwise.
    """
    if not isinstance(value, str) or not value:
        raise ValueError(f"ticker must be a non-empty string, got {value!r}")
    if len(value) > max_len:
        raise ValueError(f"ticker exceeds {max_len} chars: {value!r}")
    if not _TICKER_PATH_RE.fullmatch(value):
        raise ValueError(
            f"ticker contains characters not allowed in a filesystem path: {value!r}"
        )
    # The regex above allows '.', so values like '.', '..', '...' would pass,
    # and as a path component they traverse the parent directory. Reject any
    # value that's only dots.
    if set(value) == {"."}:
        raise ValueError(f"ticker cannot consist solely of dots: {value!r}")
    return value


__all__ = [
    "CRYPTO_BASES",
    "CRYPTO_QUOTES",
    "crypto_base",
    "domestic_code_from_ticker",
    "normalize_domestic_stock_code",
    "safe_ticker_component",
    "stock_code_from_ticker",
]
