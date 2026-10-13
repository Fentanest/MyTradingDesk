from __future__ import annotations

from app_context_bundle_payload_test_support import build_fake_bundle


def build_fake_bundle_loader(
    captured: list[tuple[str, str, str, bool, str]],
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
        captured.append((market, ticker, analysis_date, force_refresh, scope))
        return build_fake_bundle(
            market,
            ticker,
            analysis_date,
            force_refresh,
            scope,
        )

    return fake_bundle
