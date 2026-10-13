from __future__ import annotations

from app_context_bundle_scope_alias_payload_support import (
    build_bundle_scope_alias_payload,
)


def build_bundle_scope_alias_loader(
    calls: list[tuple[str, str, str, bool, str]],
):
    def fake_bundle(
        market: str,
        ticker: str,
        analysis_date: str,
        force_refresh: bool = False,
        scope: str = "bundle",
        build_origin: str = "test",
        max_staleness_seconds: int | None = None,
        register: bool = True,
        consumer: str | None = None,
    ):
        calls.append((market, ticker, analysis_date, force_refresh, scope))
        return build_bundle_scope_alias_payload(
            market=market,
            ticker=ticker,
            analysis_date=analysis_date,
            scope=scope,
        )

    return fake_bundle
