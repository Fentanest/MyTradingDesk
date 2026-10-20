from __future__ import annotations

from datetime import datetime
from typing import Any, Callable

from tradingagents.run_constants import (
    AGENT_INDIVIDUAL_REPORT_MAP,
    ANALYST_AGENT_NAMES,
    ANALYST_INDIVIDUAL_REPORT_MAP,
    FIXED_AGENTS,
    REPORT_SECTION_TITLES,
)

from ._runtime_clock import iso_timestamp, utc_now


def initialize_run_state(run: Any) -> None:
    run.agent_status = {}
    for analyst in run.selected_analysts:
        run.agent_status[ANALYST_AGENT_NAMES[analyst]] = "pending"
    for team_agents in FIXED_AGENTS.values():
        for agent in team_agents:
            run.agent_status[agent] = "pending"

    run.report_sections = {}
    run.agent_reports = {}
    run.section_docx_files = {}
    run.agent_docx_files = {}
    run.investment_debate_history = None
    run.risk_debate_history = None

    for report_key in REPORT_SECTION_TITLES:
        if report_key in ("market_report", "sentiment_report", "news_report", "fundamentals_report"):
            key = report_key.split("_report")[0]
            normalized = "social" if key == "sentiment" else key
            if normalized not in run.selected_analysts:
                continue
        run.report_sections[report_key] = None

    for analyst in run.selected_analysts:
        run.agent_reports[ANALYST_INDIVIDUAL_REPORT_MAP[analyst]] = None
    for individual_key in AGENT_INDIVIDUAL_REPORT_MAP.values():
        run.agent_reports[individual_key] = None


def prepare_run_for_restart(
    run: Any,
    *,
    original_status: str,
    initialize_run_state_fn: Callable[[Any], None],
    now_fn: Callable[[], datetime] = utc_now,
) -> None:
    checkpoint_enabled = bool(run.request.get("checkpoint_enabled"))
    if original_status == "running":
        if checkpoint_enabled:
            note = "서버 재시작 후 이전 실행을 다시 큐에 올렸습니다. 저장된 체크포인트가 있으면 이어서 실행합니다."
        else:
            note = "서버 재시작 후 이전 실행을 다시 큐에 올렸습니다. 체크포인트가 꺼져 있어 처음부터 다시 실행합니다."
    else:
        note = "서버 재시작 후 대기 중이던 실행을 다시 큐에 올렸습니다."

    with run.lock:
        run.request["clear_checkpoints"] = False
        run.status = "queued"
        run.started_at = None
        run.completed_at = None
        run.error = None
        run.signal = None
        run.wall_time_summary = None
        run.report_file = None
        run.report_docx_file = None
        run.final_state_log_file = None
        run.final_decision_markdown = None
        run.section_docx_files = {}
        run.agent_docx_files = {}
        run.investment_debate_history = None
        run.risk_debate_history = None
        run.checkpoint_note = None
        run.current_report_section = None
        run.current_report_markdown = None
        run.stats = {"llm_calls": 0, "tool_calls": 0, "tokens_in": 0, "tokens_out": 0}
        initialize_run_state_fn(run)
        run.processed_message_ids.clear()
        run.messages.append(
            {
                "timestamp": iso_timestamp(now_fn()),
                "type": "시스템",
                "content": note,
            }
        )
