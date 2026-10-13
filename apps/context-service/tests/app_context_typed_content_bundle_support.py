from __future__ import annotations

from app_context_typed_content_payload_support import (
    build_typed_content_bundle_payload,
)


def build_typed_content_bundle_loader(
    *,
    panel_key: str,
    panel_payload: dict,
    source_timings_ms: dict | None = None,
):
    def fake_bundle(
        market: str,
        ticker: str,
        analysis_date: str,
        force_refresh: bool = False,
        scope: str = "bundle",
        build_origin: str = "test",
    ):
        return build_typed_content_bundle_payload(
            scope=scope,
            panel_key=panel_key,
            panel_payload=panel_payload,
            source_timings_ms=source_timings_ms,
        )

    return fake_bundle
