from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun


def build_runtime_run_request():
    return AnalysisRun(
        run_id="run-1",
        request={
            "ticker": "NVDA",
            "analysis_date": "2026-05-26",
            "asset_type": "stock",
            "research_depth": 1,
            "clear_checkpoints": True,
            "checkpoint_enabled": False,
            "market_profile": "auto",
            "llm_provider": "openai",
            "quick_model": "gpt-fast",
            "deep_model": "gpt-deep",
        },
        status="running",
        ticker="NVDA",
        selected_analysts=["market"],
    )
