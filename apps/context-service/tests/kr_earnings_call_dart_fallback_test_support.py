from __future__ import annotations

from service.providers.adapters import kr_research


def render_earnings_call_dart_fallback(monkeypatch) -> str:
    monkeypatch.setattr(
        kr_research,
        "get_recent_periodic_report_body_dart",
        lambda *args, **kwargs: "## DART 본문\n- 경영진 코멘터리",
    )
    return kr_research.get_earnings_call_transcript("005930.KS", "2026-05-23")
