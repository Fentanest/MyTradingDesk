from __future__ import annotations

import threading
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional

from tradingagents.tickers import is_crypto_ticker

from ._runtime_clock import iso_timestamp, utc_now


@dataclass
class AnalysisRun:
    run_id: str
    request: Dict[str, Any]
    status: str = "queued"
    created_at: Optional[str] = field(default_factory=lambda: iso_timestamp(utc_now()))
    started_at: Optional[str] = None
    completed_at: Optional[str] = None
    ticker: str = ""
    asset_type: str = "stock"
    market_profile: str = "auto"
    selected_analysts: List[str] = field(default_factory=list)
    agent_status: Dict[str, str] = field(default_factory=dict)
    report_sections: Dict[str, Optional[str]] = field(default_factory=dict)
    current_report_section: Optional[str] = None
    current_report_markdown: Optional[str] = None
    messages: List[Dict[str, Any]] = field(default_factory=list)
    tool_calls: List[Dict[str, Any]] = field(default_factory=list)
    stats: Dict[str, int] = field(default_factory=lambda: {"llm_calls": 0, "tool_calls": 0, "tokens_in": 0, "tokens_out": 0})
    signal: Optional[str] = None
    wall_time_summary: Optional[str] = None
    error: Optional[str] = None
    result_dir: Optional[str] = None
    report_file: Optional[str] = None
    report_docx_file: Optional[str] = None
    structured_report_file: Optional[str] = None
    message_log_file: Optional[str] = None
    final_state_log_file: Optional[str] = None
    checkpoint_note: Optional[str] = None
    final_decision_markdown: Optional[str] = None
    section_docx_files: Dict[str, str] = field(default_factory=dict)
    agent_reports: Dict[str, Optional[str]] = field(default_factory=dict)
    agent_docx_files: Dict[str, str] = field(default_factory=dict)
    investment_debate_history: Optional[str] = None
    risk_debate_history: Optional[str] = None
    context_bundle_received: bool = False
    context_bundle_status: Optional[str] = None
    context_bundle_summary: Optional[str] = None
    context_bundle_warning: Optional[str] = None
    context_bundle_source_status: Dict[str, str] = field(default_factory=dict)
    context_bundle_recovery: Dict[str, Dict[str, Any]] = field(default_factory=dict)
    processed_message_ids: set = field(default_factory=set, repr=False)
    # 사용자 강제 중지 요청 플래그. running 중이면 graph chunk 루프가 다음 경계에서
    # 이 값을 확인해 RunCancelledError를 던지고 status를 cancelled로 정리한다.
    cancel_requested: bool = field(default=False, repr=False)
    lock: threading.Lock = field(default_factory=threading.Lock, repr=False)
    # Submission identity stays unchanged when restart adjusts execution options.
    submitted_request: Optional[Dict[str, Any]] = field(default=None, repr=False)


class RunCancelledError(Exception):
    """사용자가 실행 중인 분석을 강제 중지했을 때 graph 루프가 던지는 신호."""


def detect_asset_type(ticker: str) -> str:
    if is_crypto_ticker(ticker):
        return "crypto"
    return "stock"
