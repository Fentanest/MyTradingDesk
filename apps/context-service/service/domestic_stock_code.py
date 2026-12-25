"""KR equity identifiers shared by Context cache and provider adapters.

Canonical normalization lives in ``mtd_shared.symbols``; this module keeps the
historical context-service import surface.
"""

from __future__ import annotations

from mtd_shared.symbols import domestic_code_from_ticker, normalize_domestic_stock_code

__all__ = ["domestic_code_from_ticker", "normalize_domestic_stock_code"]
