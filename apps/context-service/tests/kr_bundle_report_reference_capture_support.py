from __future__ import annotations

from service.providers import kr as kr_provider


def install_kr_bundle_report_reference_capture_fakes(
    monkeypatch, captured: dict[str, str]
) -> None:
    monkeypatch.setattr(
        kr_provider,
        "get_recent_periodic_report_body_dart",
        lambda ticker, *args, **kwargs: captured.setdefault("report_body", ticker) or "- report",
    )
    monkeypatch.setattr(
        kr_provider,
        "get_prioritized_note_sections_dart",
        lambda ticker, *args, **kwargs: captured.setdefault("notes", ticker) or "- notes",
    )
    monkeypatch.setattr(
        kr_provider,
        "get_broker_reports",
        lambda ticker, *args, **kwargs: captured.setdefault("broker", ticker) or "- broker",
    )
    monkeypatch.setattr(
        kr_provider,
        "get_earnings_call_transcript",
        lambda ticker, *args, **kwargs: captured.setdefault("call", ticker) or "- call",
    )
