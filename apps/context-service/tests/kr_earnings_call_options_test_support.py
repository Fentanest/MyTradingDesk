from __future__ import annotations

from service.providers.adapters import kr_sources


def render_earnings_call_with_fallback_options(monkeypatch) -> tuple[str, dict[str, object]]:
    captured: dict[str, object] = {}

    def fake_with_options(ticker, curr_date=None, **kwargs):
        captured["ticker"] = ticker
        captured["curr_date"] = curr_date
        captured.update(kwargs)
        return "ok"

    monkeypatch.setattr(
        kr_sources,
        "get_earnings_call_transcript_with_options",
        fake_with_options,
    )

    rendered = kr_sources.get_earnings_call_transcript(
        "005930.KS",
        "2026-05-23",
        include_fallback_body=False,
        fallback_max_headings=3,
        fallback_max_paragraphs=4,
    )
    return rendered, captured
