"""Purely syntactic symbol helpers for the US adapters.

Mirrors the crypto rules in ``apps/tradingagents/tradingagents/dataflows/
symbol_utils.py``. The two services run in separate containers and share no
package, so this is a deliberate small copy rather than an import; keep the
tables in sync when either side changes.

Only the crypto part is mirrored — the alias/forex tables in TradingAgents
exist to pick a Yahoo Finance symbol, which none of these adapters do.
"""

from __future__ import annotations

# Bases we accept as crypto. Deliberately a closed list: "GOLD" and "LINK"-like
# tickers are real equities, so an open-ended rule would misroute them.
_CRYPTO_BASES = frozenset(
    {"BTC", "ETH", "SOL", "XRP", "ADA", "DOGE", "LTC", "BCH", "DOT", "AVAX", "LINK"}
)
_CRYPTO_QUOTES = ("USDT", "USDC", "USD")


def crypto_base(raw: str) -> str | None:
    """Return the crypto base (e.g. ``BTC``) for a known USD/USDT/USDC-quoted
    crypto symbol in any form the pipeline may hold — ``BTC-USD``, ``BTCUSD``,
    ``BTC-USDT`` — or None for non-crypto symbols. Purely syntactic.
    """
    if not isinstance(raw, str):
        return None
    compact = raw.strip().upper().rstrip("+").replace("-", "")
    for quote in _CRYPTO_QUOTES:
        if compact.endswith(quote):
            base = compact[: -len(quote)]
            return base if base in _CRYPTO_BASES else None
    return None
