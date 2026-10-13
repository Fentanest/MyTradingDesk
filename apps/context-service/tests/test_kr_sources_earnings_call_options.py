from __future__ import annotations

from kr_earnings_call_options_test_support import render_earnings_call_with_fallback_options


def test_kr_sources_earnings_call_accepts_fallback_options(monkeypatch):
    rendered, captured = render_earnings_call_with_fallback_options(monkeypatch)

    assert rendered == "ok"
    assert captured == {
        "ticker": "005930.KS",
        "curr_date": "2026-05-23",
        "include_fallback_body": False,
        "fallback_max_headings": 3,
        "fallback_max_paragraphs": 4,
    }
