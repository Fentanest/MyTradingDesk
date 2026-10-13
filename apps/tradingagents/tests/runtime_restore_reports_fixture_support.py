from __future__ import annotations

from .runtime_restore_reports_artifact_support import seed_completed_saved_report
from .runtime_restore_reports_run_support import build_completed_saved_report_run


def build_completed_run_with_saved_report(
    results_root,
    *,
    ticker: str,
    analysis_date: str,
    market_profile: str,
    signal: str,
    report_sections: dict[str, str],
    run_id: str = "run-1",
) -> AnalysisRun:
    run_dir = seed_completed_saved_report(
        results_root,
        ticker=ticker,
        analysis_date=analysis_date,
        run_id=run_id,
    )

    return build_completed_saved_report_run(
        run_id=run_id,
        ticker=ticker,
        market_profile=market_profile,
        signal=signal,
        analysis_date=analysis_date,
        result_dir=str(run_dir),
        report_sections=report_sections,
    )
