from __future__ import annotations

import threading
from dataclasses import dataclass, field
from typing import Any

from tradingagents.tickers import is_crypto_ticker

from ._runtime_clock import iso_timestamp, utc_now


@dataclass
class AnalysisRun:
    run_id: str
    request: dict[str, Any]
    status: str = "queued"
    created_at: str | None = field(default_factory=lambda: iso_timestamp(utc_now()))
    started_at: str | None = None
    completed_at: str | None = None
    ticker: str = ""
    asset_type: str = "stock"
    market_profile: str = "auto"
    selected_analysts: list[str] = field(default_factory=list)
    agent_status: dict[str, str] = field(default_factory=dict)
    report_sections: dict[str, str | None] = field(default_factory=dict)
    current_report_section: str | None = None
    current_report_markdown: str | None = None
    messages: list[dict[str, Any]] = field(default_factory=list)
    tool_calls: list[dict[str, Any]] = field(default_factory=list)
    stats: dict[str, int] = field(default_factory=lambda: {"llm_calls": 0, "tool_calls": 0, "tokens_in": 0, "tokens_out": 0})
    signal: str | None = None
    wall_time_summary: str | None = None
    error: str | None = None
    result_dir: str | None = None
    report_file: str | None = None
    report_docx_file: str | None = None
    structured_report_file: str | None = None
    message_log_file: str | None = None
    final_state_log_file: str | None = None
    checkpoint_note: str | None = None
    final_decision_markdown: str | None = None
    section_docx_files: dict[str, str] = field(default_factory=dict)
    agent_reports: dict[str, str | None] = field(default_factory=dict)
    agent_docx_files: dict[str, str] = field(default_factory=dict)
    investment_debate_history: str | None = None
    risk_debate_history: str | None = None
    context_bundle_received: bool = False
    context_bundle_status: str | None = None
    context_bundle_summary: str | None = None
    context_bundle_warning: str | None = None
    context_bundle_source_status: dict[str, str] = field(default_factory=dict)
    context_bundle_recovery: dict[str, dict[str, Any]] = field(default_factory=dict)
    processed_message_ids: set = field(default_factory=set, repr=False)
    # 사용자 강제 중지 요청 플래그. running 중이면 graph chunk 루프가 다음 경계에서
    # 이 값을 확인해 RunCancelledError를 던지고 status를 cancelled로 정리한다.
    cancel_requested: bool = field(default=False, repr=False)
    lock: threading.Lock = field(default_factory=threading.Lock, repr=False)
    # Submission identity stays unchanged when restart adjusts execution options.
    submitted_request: dict[str, Any] | None = field(default=None, repr=False)


class RunCancelledError(Exception):
    """사용자가 실행 중인 분석을 강제 중지했을 때 graph 루프가 던지는 신호."""


def detect_asset_type(ticker: str) -> str:
    if is_crypto_ticker(ticker):
        return "crypto"
    return "stock"
