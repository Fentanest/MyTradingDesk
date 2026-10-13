from __future__ import annotations


def make_runtime_prepare_request() -> dict[str, object]:
    return {
        "ticker": "005930.KS",
        "asset_type": "stock",
        "analysis_date": "2026-05-30",
        "research_depth": 2,
        "quick_model": "gpt-fast",
        "deep_model": "gpt-deep",
        "backend_url": "http://llm.internal/v1",
        "llm_provider": "openai",
        "output_language": "ko",
        "market_profile": "kr",
    }
