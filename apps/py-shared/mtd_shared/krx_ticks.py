"""Unified KRX quotation tick sizes (호가가격단위, 2023-01-25~).

KOSPI and KOSDAQ share one price-band table since 2023-01-25. This module is
the canonical WTS source for that table; the backtester keeps its own
historical engine tables but delegates its runtime helper here for parity.
"""

from __future__ import annotations


def krx_tick_size(price: float) -> int:
    """Return the KRX quotation tick (원) for ``price``.

    Example:
        >>> krx_tick_size(120_000)
        100
        >>> krx_tick_size(600_000)
        1000
    """
    price = abs(price)
    if price < 2_000:
        return 1
    if price < 5_000:
        return 5
    if price < 20_000:
        return 10
    if price < 50_000:
        return 50
    if price < 200_000:
        return 100
    if price < 500_000:
        return 500
    return 1_000
