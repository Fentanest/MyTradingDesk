from __future__ import annotations

import json

from tradingagents.report_manifest import canonical_structured_report_path


def seed_runtime_restore_legacy_artifacts(results_root):
    run_dir = results_root / "by_date" / "2026-05-26" / "NVDA" / "run-legacy"
    saved_report_dir = run_dir / "saved_report"
    saved_report_dir.mkdir(parents=True, exist_ok=True)

    report_path = saved_report_dir / "20260526_120000_complete_report.md"
    report_path.write_text("# combined report", encoding="utf-8")

    canonical_path = canonical_structured_report_path(
        str(results_root),
        market_profile="us",
        ticker="NVDA",
        analysis_date="2026-05-26",
    )
    canonical_path.parent.mkdir(parents=True, exist_ok=True)
    canonical_path.write_text(
        json.dumps({"ticker": "NVDA"}, ensure_ascii=False),
        encoding="utf-8",
    )

    return run_dir, canonical_path
