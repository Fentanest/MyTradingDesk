from __future__ import annotations

from app_context_financial_statement_legacy_panel_support import (
    build_fake_legacy_financials_panel,
)
from app_context_support import build_financials_bundle_loader

build_fake_legacy_financials_bundle = build_financials_bundle_loader(
    source_timings_ms={},
    source_status={"financials": "ok"},
    panel_factory=build_fake_legacy_financials_panel,
)
