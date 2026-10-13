from __future__ import annotations

from kr_earnings_call_skip_body_test_support import render_earnings_call_without_fallback_body


def test_get_earnings_call_transcript_can_skip_heavy_fallback_body():
    rendered = render_earnings_call_without_fallback_body()

    assert "omitted in the full bundle to keep refresh latency lower" in rendered
    assert "OpenDART narrative on demand" in rendered
    assert "DART 본문" not in rendered
