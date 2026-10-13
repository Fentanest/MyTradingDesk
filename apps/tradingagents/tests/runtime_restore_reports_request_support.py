from __future__ import annotations


def build_completed_saved_report_request(ticker: str, analysis_date: str) -> dict[str, str]:
    return {"ticker": ticker, "analysis_date": analysis_date}
