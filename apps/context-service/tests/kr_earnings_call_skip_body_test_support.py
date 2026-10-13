from __future__ import annotations

from service.providers.adapters import kr_research


def render_earnings_call_without_fallback_body() -> str:
    return kr_research.get_earnings_call_transcript_with_options(
        "005930.KS",
        "2026-05-23",
        include_fallback_body=False,
    )
