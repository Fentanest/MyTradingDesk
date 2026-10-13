from __future__ import annotations

from tradingagents.web.runtime_manager_api import build_report_lookup_results

from .runtime_report_lookup_manifest_support import build_report_lookup_manifest
from .runtime_report_lookup_structured_payload_support import (
    build_report_lookup_structured_payload,
)


def build_report_lookup_results_fixture(*runs):
    return build_report_lookup_results(
        "nvda",
        list(runs),
        analysis_date="2026-05-26",
        limit=5,
        ticker_aliases_fn=lambda ticker: {ticker.upper(), "NVDA"},
        manifest_for_run_fn=build_report_lookup_manifest,
        structured_report_for_run_fn=build_report_lookup_structured_payload,
    )
