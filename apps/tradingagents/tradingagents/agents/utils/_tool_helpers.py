from __future__ import annotations

from collections.abc import Callable

from tradingagents.dataflows.date_window import as_of_window


def run_date_window_vendor_tool(
    vendor: str,
    symbol: str,
    start_date: str,
    end_date: str,
    trade_date: str,
    *,
    route_to_vendor_fn: Callable[..., str],
) -> str:
    """Resolve an as-of date window and route the request to a data vendor."""
    try:
        start_date, end_date = as_of_window(start_date, end_date, trade_date)
    except ValueError as exc:
        return str(exc)
    return route_to_vendor_fn(vendor, symbol, start_date, end_date)
