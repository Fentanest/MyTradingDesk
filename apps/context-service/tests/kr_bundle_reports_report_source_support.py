from __future__ import annotations

from service.providers import kr as kr_provider


def install_kr_reports_report_source_fakes(
    monkeypatch,
    *,
    broker_reports: str = "",
    thinkpool_snapshot: str = "",
    earnings_call_transcript: str = "",
) -> None:
    monkeypatch.setattr(
        kr_provider,
        "fetch_thinkpool_issue_news_report_snapshot",
        lambda *args, **kwargs: thinkpool_snapshot,
    )
    monkeypatch.setattr(kr_provider, "get_broker_reports", lambda *args, **kwargs: broker_reports)
    monkeypatch.setattr(
        kr_provider,
        "get_earnings_call_transcript",
        lambda *args, **kwargs: earnings_call_transcript,
    )
