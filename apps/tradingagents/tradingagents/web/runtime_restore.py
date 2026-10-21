from __future__ import annotations

import json
from copy import deepcopy
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Optional

from tradingagents.report_manifest import canonical_structured_report_path
from tradingagents.run_constants import REPORT_ANALYST_MAP

from ._runtime_clock import restore_timestamp
from .runtime_reports import infer_combined_report_paths


@dataclass(frozen=True)
class RuntimeSnapshotSeed:
    run_kwargs: dict[str, Any]
    original_status: str
    had_payload_individual_report_sections: bool
    summary_individual_report_sections: dict[str, Any]


@dataclass(frozen=True)
class LegacySummarySeed:
    run_kwargs: dict[str, Any]


def discover_runtime_snapshot_paths(base_dir: Path, *, limit: int) -> list[Path]:
    return sorted(
        base_dir.glob("**/run_state.json"),
        key=lambda path: path.stat().st_mtime,
        reverse=True,
    )[:limit]


def discover_legacy_summary_paths(
    base_dir: Path,
    *,
    restored_run_ids: set[str],
    limit: int,
) -> list[Path]:
    return sorted(
        (
            path
            for path in base_dir.glob("**/final_state_summary.json")
            if path.parent.name not in restored_run_ids
        ),
        key=lambda path: path.stat().st_mtime,
        reverse=True,
    )[:limit]


def _load_json_file(path: Path) -> dict[str, Any] | None:
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
    except Exception:
        return None
    if not isinstance(payload, dict):
        return None
    return payload


def build_snapshot_restore_seed(snapshot_path: Path) -> Optional[RuntimeSnapshotSeed]:
    payload = _load_json_file(snapshot_path)
    if payload is None:
        return None

    summary_path = snapshot_path.parent / "final_state_summary.json"
    summary_payload = _load_json_file(summary_path) if summary_path.exists() else {}
    if summary_payload is None:
        summary_payload = {}

    run_id = payload.get("run_id")
    request = payload.get("request") or {}
    if not run_id or not request:
        return None

    report_sections_payload = payload.get("report_sections") or {}
    individual_report_sections = payload.get("individual_report_sections") or {}
    return RuntimeSnapshotSeed(
        run_kwargs={
            "run_id": run_id,
            "request": request,
            # Capture older snapshots before prepare_run_for_restart mutates request.
            "submitted_request": deepcopy(payload.get("submitted_request") or request),
            "status": payload.get("status", "completed"),
            "created_at": restore_timestamp(payload.get("created_at")),
            "started_at": restore_timestamp(payload.get("started_at")),
            "completed_at": restore_timestamp(payload.get("completed_at")),
            "ticker": payload.get("ticker") or request.get("ticker", ""),
            "asset_type": payload.get("asset_type") or request.get("asset_type", "stock"),
            "market_profile": payload.get("market_profile") or request.get("market_profile", "auto"),
            "selected_analysts": list(payload.get("selected_analysts") or request.get("analysts") or []),
            "agent_status": dict(payload.get("agent_status") or {}),
            "report_sections": {
                key: (value or {}).get("markdown") or ""
                for key, value in report_sections_payload.items()
            },
            "current_report_section": payload.get("current_report_section"),
            "current_report_markdown": payload.get("current_report_markdown"),
            "messages": [{**event, "timestamp": restore_timestamp(event.get("timestamp"))}
                for event in (payload.get("messages") or [])],
            "tool_calls": [{**event, "timestamp": restore_timestamp(event.get("timestamp"))}
                for event in (payload.get("tool_calls") or [])],
            "stats": dict(
                payload.get("stats")
                or {"llm_calls": 0, "tool_calls": 0, "tokens_in": 0, "tokens_out": 0}
            ),
            "signal": payload.get("signal"),
            "wall_time_summary": payload.get("wall_time_summary"),
            "error": payload.get("error"),
            "result_dir": payload.get("result_dir") or str(snapshot_path.parent),
            "report_file": payload.get("report_file"),
            "report_docx_file": payload.get("report_docx_file"),
            "structured_report_file": payload.get("structured_report_file"),
            "message_log_file": payload.get("message_log_file"),
            "final_state_log_file": payload.get("final_state_log_file")
            or (str(summary_path) if summary_path.exists() else None),
            "checkpoint_note": payload.get("checkpoint_note"),
            "final_decision_markdown": payload.get("final_decision_markdown"),
            "section_docx_files": {
                key: value.get("docx_file")
                for key, value in report_sections_payload.items()
                if value.get("docx_file")
            },
            "agent_reports": {
                key: (value or {}).get("markdown") or ""
                for key, value in individual_report_sections.items()
            },
            "agent_docx_files": {
                key: value.get("docx_file")
                for key, value in individual_report_sections.items()
                if value.get("docx_file")
            },
            "investment_debate_history": payload.get("investment_debate_history")
            or summary_payload.get("investment_debate_history"),
            "risk_debate_history": payload.get("risk_debate_history")
            or summary_payload.get("risk_debate_history"),
            "context_bundle_received": bool(payload.get("context_bundle_received")),
            "context_bundle_status": payload.get("context_bundle_status"),
            "context_bundle_summary": payload.get("context_bundle_summary"),
            "context_bundle_warning": payload.get("context_bundle_warning"),
            "context_bundle_source_status": dict(payload.get("context_bundle_source_status") or {}),
            "context_bundle_recovery": dict(payload.get("context_bundle_recovery") or {}),
        },
        original_status=payload.get("status", "completed"),
        had_payload_individual_report_sections=bool(individual_report_sections),
        summary_individual_report_sections=dict(summary_payload.get("individual_report_sections") or {}),
    )


def build_legacy_summary_restore_seed(
    summary_path: Path,
    *,
    results_dir: str,
) -> Optional[LegacySummarySeed]:
    payload = _load_json_file(summary_path)
    if payload is None:
        return None

    run_dir = summary_path.parent
    run_id = run_dir.name
    date_dir = run_dir.parent.parent.name if run_dir.parent.parent else payload.get("trade_date")
    ticker_dir = run_dir.parent.name if run_dir.parent else payload.get("company_of_interest", "")
    trade_date = payload.get("trade_date") or date_dir
    ticker = payload.get("company_of_interest") or ticker_dir
    if not trade_date or not ticker:
        return None

    report_sections: dict[str, Any] = {
        "market_report": payload.get("market_report"),
        "sentiment_report": payload.get("sentiment_report"),
        "news_report": payload.get("news_report"),
        "fundamentals_report": payload.get("fundamentals_report"),
        "investment_plan": payload.get("investment_plan"),
        "trader_investment_plan": payload.get("trader_investment_plan"),
        "final_trade_decision": payload.get("final_trade_decision"),
    }
    request = {
        "ticker": ticker,
        "analysis_date": trade_date,
        "asset_type": payload.get("asset_type", "stock"),
        "market_profile": payload.get("market_profile", "auto"),
        "analysts": [
            REPORT_ANALYST_MAP[key]
            for key, value in report_sections.items()
            if value and key in REPORT_ANALYST_MAP
        ],
    }
    combined_paths = infer_combined_report_paths(
        result_dir=str(run_dir),
        report_file=None,
        report_docx_file=None,
    )
    structured_path = canonical_structured_report_path(
        results_dir,
        market_profile=payload.get("market_profile", "auto"),
        ticker=ticker,
        analysis_date=trade_date,
    )
    # A summary's file modification time does not prove when the run executed.
    return LegacySummarySeed(
        run_kwargs={
            "run_id": run_id,
            "request": request,
            "status": "completed",
            "created_at": None,
            "completed_at": None,
            "ticker": ticker,
            "asset_type": payload.get("asset_type", "stock"),
            "market_profile": payload.get("market_profile", "auto"),
            "selected_analysts": request["analysts"],
            "agent_status": {agent: "completed" for agent in request["analysts"]},
            "report_sections": report_sections,
            "signal": payload.get("signal"),
            "result_dir": str(run_dir),
            "report_file": combined_paths["markdown"],
            "report_docx_file": combined_paths["docx"],
            "structured_report_file": str(structured_path) if structured_path.exists() else None,
            "final_state_log_file": str(summary_path),
            "final_decision_markdown": payload.get("final_trade_decision"),
            "messages": [
                {
                    "timestamp": None,
                    "type": "시스템",
                    "content": "기존 저장 보고서에서 복원된 실행입니다.",
                }
            ],
        },
    )
