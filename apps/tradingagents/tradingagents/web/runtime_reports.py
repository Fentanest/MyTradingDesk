from __future__ import annotations

from collections.abc import Callable
from pathlib import Path
from typing import Any

from tradingagents.report_manifest import (
    build_report_manifest,
    build_structured_report,
    load_report_manifest,
    load_structured_report,
)


def saved_report_dir_for_result(result_dir: str | None) -> Path | None:
    if not result_dir:
        return None
    return Path(result_dir) / "saved_report"


def resolve_saved_report_artifact(
    report_dir: Path | None,
    *,
    glob_pattern: str,
    legacy_name: str,
) -> Path | None:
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
    result_dir: str | None,
    report_file: str | None,
    report_docx_file: str | None,
) -> dict[str, str | None]:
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


def _load_or_build_report_artifact(
    result_dir: str | None,
    *,
    load_fn: Callable[[Path], dict[str, Any] | None],
    build_fn: Callable[[], Any],
) -> Any:
    report_dir = saved_report_dir_for_result(result_dir)
    if report_dir is not None:
        payload = load_fn(report_dir)
        if payload is not None:
            return payload
    return build_fn()


def _report_build_kwargs(
    *,
    ticker: str,
    analysis_date: str,
    generated_at: str,
    run_id: str,
    market_profile: str,
    signal: str | None,
    report_file: str | None,
    report_docx_file: str | None,
) -> dict[str, Any]:
    return {
        "ticker": ticker,
        "analysis_date": analysis_date,
        "generated_at": generated_at,
        "run_id": run_id,
        "market_profile": market_profile,
        "signal": signal,
        "report_file": report_file,
        "report_docx_file": report_docx_file,
    }


def load_or_build_report_manifest(
    *,
    result_dir: str | None,
    final_state: dict[str, Any],
    ticker: str,
    analysis_date: str,
    generated_at: str,
    run_id: str,
    market_profile: str,
    signal: str | None,
    report_file: str | None,
    report_docx_file: str | None,
) -> dict[str, Any]:
    build_kwargs = _report_build_kwargs(
        ticker=ticker,
        analysis_date=analysis_date,
        generated_at=generated_at,
        run_id=run_id,
        market_profile=market_profile,
        signal=signal,
        report_file=report_file,
        report_docx_file=report_docx_file,
    )
    return _load_or_build_report_artifact(
        result_dir,
        load_fn=load_report_manifest,
        build_fn=lambda: build_report_manifest(final_state, **build_kwargs),
    )


def load_or_build_structured_report(
    *,
    result_dir: str | None,
    final_state: dict[str, Any],
    ticker: str,
    analysis_date: str,
    generated_at: str,
    run_id: str,
    market_profile: str,
    signal: str | None,
    report_file: str | None,
    report_docx_file: str | None,
) -> dict[str, Any] | None:
    build_kwargs = _report_build_kwargs(
        ticker=ticker,
        analysis_date=analysis_date,
        generated_at=generated_at,
        run_id=run_id,
        market_profile=market_profile,
        signal=signal,
        report_file=report_file,
        report_docx_file=report_docx_file,
    )
    return _load_or_build_report_artifact(
        result_dir,
        load_fn=load_structured_report,
        build_fn=lambda: build_structured_report(
            final_state,
            **build_kwargs,
            context_bundle=None,
        ),
    )
