from __future__ import annotations

from app_context_source_alias_payload_test_support import build_fake_source_alias_bundle


def build_fake_source_alias_bundle_loader(
    captured: list[tuple[str, str, str, bool, str]],
):
    def fake_bundle(
        market: str,
        ticker: str,
        analysis_date: str,
        force_refresh: bool = False,
        scope: str = "bundle",
        build_origin: str = "test",
    ):
        captured.append((market, ticker, analysis_date, force_refresh, scope))
        return build_fake_source_alias_bundle(
            market,
            ticker,
            analysis_date,
            force_refresh,
            scope,
        )

    return fake_bundle
