from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun

from .runtime_restore_reports_run_payload_support import (
    build_completed_saved_report_run_payload,
)
from .runtime_restore_reports_request_support import (
    build_completed_saved_report_request,
)


def build_completed_saved_report_run(
    *,
    run_id: str,
    ticker: str,
    analysis_date: str,
    market_profile: str,
    signal: str,
    result_dir: str,
    report_sections: dict[str, str],
) -> AnalysisRun:
    return AnalysisRun(
        run_id=run_id,
        request=build_completed_saved_report_request(ticker, analysis_date),
        **build_completed_saved_report_run_payload(
            ticker=ticker,
            market_profile=market_profile,
            signal=signal,
            result_dir=result_dir,
            report_sections=report_sections,
        ),
    )
