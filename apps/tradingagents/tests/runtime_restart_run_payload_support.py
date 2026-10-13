from __future__ import annotations


def build_restartable_run_payload() -> dict[str, object]:
    return {
        "status": "running",
        "started_at": "2026-05-26T12:01:00",
        "completed_at": "2026-05-26T12:09:00",
        "ticker": "NVDA",
        "selected_analysts": ["market"],
        "signal": "BUY",
        "error": "old error",
        "wall_time_summary": "old summary",
        "report_file": "/tmp/report.md",
        "report_docx_file": "/tmp/report.docx",
        "final_state_log_file": "/tmp/final.json",
        "checkpoint_note": "old checkpoint note",
        "final_decision_markdown": "decision",
        "current_report_section": "market_report",
        "current_report_markdown": "body",
        "investment_debate_history": "debate",
        "risk_debate_history": "risk",
        "stats": {"llm_calls": 9, "tool_calls": 8, "tokens_in": 7, "tokens_out": 6},
        "messages": [{"timestamp": "12:00:00", "type": "시스템", "content": "old"}],
    }
