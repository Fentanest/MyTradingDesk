from __future__ import annotations

import json
from pathlib import Path
from typing import Any, Dict, Mapping

from cli.reporting import save_report_to_disk
from .docx_export import build_report_docx_bundle
from .runtime_execution import build_docx_sections, build_final_state_summary_payload
from tradingagents.report_manifest import (
    build_report_manifest,
    build_structured_report,
    write_canonical_structured_report,
    write_report_manifest,
    write_structured_report,
)


def persist_runtime_artifacts(
    final_state: Mapping[str, Any],
    *,
    run: Any,
    request: Mapping[str, Any],
    results_dir: Path,
    results_root: str,
    market_profile: str,
    signal: str,
    report_generated_at: str,
    context_bundle: Dict[str, Any] | None,
    report_section_titles: Mapping[str, str],
) -> Dict[str, Any]:
    report_file = save_report_to_disk(
        dict(final_state),
        request["ticker"],
        results_dir / "saved_report",
        generated_at=report_generated_at,
        analysis_date=request["analysis_date"],
        run_id=run.run_id,
        market_profile=market_profile,
        signal=signal,
    )

    docx_sections = build_docx_sections(run, report_section_titles=report_section_titles)
    report_docx_file, section_docx_files = build_report_docx_bundle(
        results_dir / "saved_report",
        request["ticker"],
        request["analysis_date"],
        docx_sections,
        generated_at=report_generated_at,
    )
    report_manifest = build_report_manifest(
        dict(final_state),
        ticker=request["ticker"],
        analysis_date=request["analysis_date"],
        generated_at=report_generated_at,
        run_id=run.run_id,
        market_profile=market_profile,
        signal=signal,
        report_file=report_file,
        report_docx_file=report_docx_file,
    )
    report_manifest_file = write_report_manifest(results_dir / "saved_report", report_manifest)
    structured_report = build_structured_report(
        dict(final_state),
        ticker=request["ticker"],
        analysis_date=request["analysis_date"],
        generated_at=report_generated_at,
        run_id=run.run_id,
        market_profile=market_profile,
        signal=signal,
        report_file=report_file,
        report_docx_file=report_docx_file,
        context_bundle=context_bundle,
    )
    structured_report_file = write_structured_report(results_dir / "saved_report", structured_report)
    canonical_structured_report_file = write_canonical_structured_report(
        results_root,
        structured_report,
    )
    final_state_log = results_dir / "final_state_summary.json"
    final_state_log.write_text(
        json.dumps(
            build_final_state_summary_payload(
                final_state,
                asset_type=request["asset_type"],
                market_profile=market_profile,
                analysis_date=request["analysis_date"],
                signal=signal,
                report_manifest_file=str(report_manifest_file),
                report_manifest=report_manifest,
                structured_report_file=str(structured_report_file),
                canonical_structured_report_file=str(canonical_structured_report_file),
                structured_report=structured_report,
                individual_report_sections=run.agent_reports,
                investment_debate_history=run.investment_debate_history,
                risk_debate_history=run.risk_debate_history,
            ),
            ensure_ascii=False,
            indent=2,
        ),
        encoding="utf-8",
    )

    return {
        "report_file": report_file,
        "report_docx_file": report_docx_file,
        "section_docx_files": section_docx_files,
        "report_manifest": report_manifest,
        "report_manifest_file": report_manifest_file,
        "structured_report": structured_report,
        "structured_report_file": structured_report_file,
        "canonical_structured_report_file": canonical_structured_report_file,
        "final_state_log": final_state_log,
    }
