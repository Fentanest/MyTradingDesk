from __future__ import annotations

from pathlib import Path
from typing import Any, Optional

from tradingagents.report_manifest import (
    build_report_manifest,
    build_structured_report,
    load_report_manifest,
    load_structured_report,
)


def saved_report_dir_for_result(result_dir: Optional[str]) -> Optional[Path]:
    if not result_dir:
        return None
    return Path(result_dir) / "saved_report"


def resolve_saved_report_artifact(
    report_dir: Optional[Path],
    *,
    glob_pattern: str,
    legacy_name: str,
) -> Optional[Path]:
    if report_dir is None or not report_dir.exists():
        return None
    candidates = sorted(
        report_dir.glob(glob_pattern),
        key=lambda path: path.stat().st_mtime,
        reverse=True,
    )
    if candidates:
        return candidates[0]
    legacy_path = report_dir / legacy_name
    if legacy_path.exists():
        return legacy_path
    return None


def infer_combined_report_paths(
    *,
    result_dir: Optional[str],
    report_file: Optional[str],
    report_docx_file: Optional[str],
) -> dict[str, Optional[str]]:
    report_dir = saved_report_dir_for_result(result_dir)
    markdown_path = Path(report_file) if report_file else None
    docx_path = Path(report_docx_file) if report_docx_file else None

    if markdown_path is None or not markdown_path.exists():
        markdown_path = resolve_saved_report_artifact(
            report_dir,
            glob_pattern="*_complete_report.md",
            legacy_name="complete_report.md",
        )

    if docx_path is None or not docx_path.exists():
        docx_path = resolve_saved_report_artifact(
            report_dir,
            glob_pattern="*_complete_report.docx",
            legacy_name="complete_report.docx",
        )

    return {
        "markdown": str(markdown_path) if markdown_path and markdown_path.exists() else None,
        "docx": str(docx_path) if docx_path and docx_path.exists() else None,
    }


def load_or_build_report_manifest(
    *,
    result_dir: Optional[str],
    final_state: dict[str, Any],
    ticker: str,
    analysis_date: str,
    generated_at: str,
    run_id: str,
    market_profile: str,
    signal: Optional[str],
    report_file: Optional[str],
    report_docx_file: Optional[str],
) -> dict[str, Any]:
    report_dir = saved_report_dir_for_result(result_dir)
    if report_dir is not None:
        manifest = load_report_manifest(report_dir)
        if manifest is not None:
            return manifest

    return build_report_manifest(
        final_state,
        ticker=ticker,
        analysis_date=analysis_date,
        generated_at=generated_at,
        run_id=run_id,
        market_profile=market_profile,
        signal=signal,
        report_file=report_file,
        report_docx_file=report_docx_file,
    )


def load_or_build_structured_report(
    *,
    result_dir: Optional[str],
    final_state: dict[str, Any],
    ticker: str,
    analysis_date: str,
    generated_at: str,
    run_id: str,
    market_profile: str,
    signal: Optional[str],
    report_file: Optional[str],
    report_docx_file: Optional[str],
) -> Optional[dict[str, Any]]:
    report_dir = saved_report_dir_for_result(result_dir)
    if report_dir is not None:
        payload = load_structured_report(report_dir)
        if payload is not None:
            return payload

    return build_structured_report(
        final_state,
        ticker=ticker,
        analysis_date=analysis_date,
        generated_at=generated_at,
        run_id=run_id,
        market_profile=market_profile,
        signal=signal,
        report_file=report_file,
        report_docx_file=report_docx_file,
        context_bundle=None,
    )
