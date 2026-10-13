from __future__ import annotations


def build_runtime_artifact_metadata():
    return {
        "signal": "BUY",
        "report_generated_at": "2026-05-26T12:00:00",
        "context_bundle": {
            "status": "ok",
            "overview": {
                "requested_ticker": "NVDA",
                "normalized_ticker": "NVDA",
                "analysis_date": "2026-05-26",
                "market_profile": "us",
            },
            "source_timings_ms": {"market": 10},
        },
    }
