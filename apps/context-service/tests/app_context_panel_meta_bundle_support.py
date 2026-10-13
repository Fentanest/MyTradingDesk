from __future__ import annotations

from app_context_panel_meta_payload_support import build_panel_meta_bundle_payload


def build_panel_meta_bundle_loader(
    *,
    panel_key: str,
    panel_payload: dict,
    source_timings_ms: dict | None = None,
    source_status: dict | None = None,
):
    def fake_bundle(
        market: str,
        ticker: str,
        analysis_date: str,
        force_refresh: bool = False,
        scope: str = "bundle",
        build_origin: str = "test",
    ):
        return build_panel_meta_bundle_payload(
            market=market,
            scope=scope,
            panel_key=panel_key,
            panel_payload=panel_payload,
            source_timings_ms=source_timings_ms,
            source_status=source_status,
        )

    return fake_bundle
