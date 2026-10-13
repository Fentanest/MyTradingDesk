from __future__ import annotations


def build_completed_saved_report_run_payload(
    *,
    ticker: str,
    market_profile: str,
    signal: str,
    result_dir: str,
    report_sections: dict[str, str],
) -> dict[str, object]:
    return {
        "status": "completed",
        "ticker": ticker,
        "market_profile": market_profile,
        "signal": signal,
        "result_dir": result_dir,
        "report_sections": report_sections,
    }
