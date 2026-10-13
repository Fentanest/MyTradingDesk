from __future__ import annotations

from app_context_panel_envelope_support import build_fake_panel_envelope
from app_context_panel_official_support import build_fake_official_panel_payload


def build_fake_panel_bundle(
    market: str,
    ticker: str,
    analysis_date: str,
    force_refresh: bool = False,
    scope: str = "bundle",
):
    bundle = build_fake_panel_envelope(scope=scope)
    bundle["panels"] = build_fake_official_panel_payload()
    return bundle
