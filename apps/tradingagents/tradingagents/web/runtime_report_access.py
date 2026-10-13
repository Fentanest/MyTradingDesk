from __future__ import annotations

from pathlib import Path
from typing import Any, Dict, Optional

from .runtime_reports import (
    infer_combined_report_paths,
    load_or_build_report_manifest,
    load_or_build_structured_report,
    saved_report_dir_for_result,
)


def _final_state_from_run(run: Any) -> Dict[str, Any]:
    return {
        "investment_plan": run.report_sections.get("investment_plan"),
        "trader_investment_plan": run.report_sections.get("trader_investment_plan"),
        "final_trade_decision": run.report_sections.get("final_trade_decision"),
    }


def resolve_run_combined_report_paths(run: Any) -> dict[str, Optional[str]]:
    combined_paths = infer_combined_report_paths(
        result_dir=run.result_dir,
        report_file=run.report_file,
        report_docx_file=run.report_docx_file,
    )
    if combined_paths["markdown"]:
        run.report_file = combined_paths["markdown"]
    if combined_paths["docx"]:
        run.report_docx_file = combined_paths["docx"]
    return combined_paths


def resolve_run_report_file(run: Any) -> Optional[Path]:
    path = resolve_run_combined_report_paths(run).get("markdown")
    return Path(path) if path else None


def resolve_run_report_docx_file(run: Any) -> Optional[Path]:
    path = resolve_run_combined_report_paths(run).get("docx")
    return Path(path) if path else None


def resolve_run_saved_report_dir(run: Any) -> Optional[Path]:
    return saved_report_dir_for_result(run.result_dir)


def resolve_run_section_docx_file(run: Any, section_key: str) -> Optional[Path]:
    path = run.section_docx_files.get(section_key)
    return Path(path) if path else None


def resolve_run_agent_docx_file(run: Any, agent_key: str) -> Optional[Path]:
    path = run.agent_docx_files.get(agent_key)
    return Path(path) if path else None


def build_run_manifest(run: Any) -> Dict[str, Any]:
    combined_paths = resolve_run_combined_report_paths(run)
    return load_or_build_report_manifest(
        result_dir=run.result_dir,
        final_state=_final_state_from_run(run),
        ticker=run.request.get("ticker") or run.ticker,
        analysis_date=run.request.get("analysis_date") or "",
        generated_at=run.completed_at or run.started_at or run.created_at,
        run_id=run.run_id,
        market_profile=run.market_profile,
        signal=run.signal,
        report_file=combined_paths["markdown"],
        report_docx_file=combined_paths["docx"],
    )


def build_run_structured_report(run: Any) -> Optional[Dict[str, Any]]:
    combined_paths = resolve_run_combined_report_paths(run)
    return load_or_build_structured_report(
        result_dir=run.result_dir,
        final_state=_final_state_from_run(run),
        ticker=run.request.get("ticker") or run.ticker,
        analysis_date=run.request.get("analysis_date") or "",
        generated_at=run.completed_at or run.started_at or run.created_at,
        run_id=run.run_id,
        market_profile=run.market_profile,
        signal=run.signal,
        report_file=combined_paths["markdown"],
        report_docx_file=combined_paths["docx"],
    )
