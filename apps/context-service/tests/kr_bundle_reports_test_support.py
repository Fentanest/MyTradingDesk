from __future__ import annotations

from kr_bundle_reports_company_context_support import (
    install_kr_reports_company_context_fakes,
)
from kr_bundle_reports_source_support import install_kr_reports_source_fakes


def stub_kr_reports_scope(
    monkeypatch,
    *,
    broker_reports: str = "",
    thinkpool_snapshot: str = "",
    earnings_call_transcript: str = "",
) -> None:
    install_kr_reports_company_context_fakes(monkeypatch)
    install_kr_reports_source_fakes(
        monkeypatch,
        broker_reports=broker_reports,
        thinkpool_snapshot=thinkpool_snapshot,
        earnings_call_transcript=earnings_call_transcript,
    )
