from __future__ import annotations

from app_context_prefetch_capture_support import capture_prefetch_bundle_call
from app_context_prefetch_payload_support import build_prefetch_bundle_payload


def build_prefetch_bundle_loader(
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
        capture_prefetch_bundle_call(
            captured,
            market=market,
            ticker=ticker,
            analysis_date=analysis_date,
            force_refresh=force_refresh,
            scope=scope,
        )
        return build_prefetch_bundle_payload(
            scope=scope,
            market=market,
            ticker=ticker,
        )

    return fake_bundle
