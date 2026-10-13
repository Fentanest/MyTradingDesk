from __future__ import annotations


def build_runtime_restore_requeue_state_payload():
    return {
        "run_id": "run-1",
        "status": "running",
        "created_at": "2026-05-26T12:00:00",
        "started_at": "2026-05-26T12:01:00",
        "ticker": "NVDA",
        "asset_type": "stock",
        "market_profile": "us",
        "request": {
            "ticker": "NVDA",
            "analysis_date": "2026-05-26",
            "market_profile": "us",
            "analysts": ["market", "news"],
        },
        "selected_analysts": ["market", "news"],
        "agent_status": {"market": "completed", "news": "completed"},
        "report_sections": {
            "market_report": {"markdown": "market body"},
            "news_report": {"markdown": "news body"},
        },
        "messages": [{"timestamp": "12:01:00", "type": "시스템", "content": "진행 중"}],
    }
