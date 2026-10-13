from __future__ import annotations


def capture_prefetch_bundle_call(
    captured: list[tuple[str, str, str, bool, str]],
    *,
    market: str,
    ticker: str,
    analysis_date: str,
    force_refresh: bool,
    scope: str,
) -> None:
    captured.append((market, ticker, analysis_date, force_refresh, scope))
