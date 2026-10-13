from __future__ import annotations

import json

from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_manager_api import resolve_structured_report_payload


def test_manager_api_resolves_legacy_structured_report_payload(tmp_path):
    report_dir = tmp_path / "saved_report"
    report_dir.mkdir(parents=True, exist_ok=True)
    structured_payload = {"ticker": "NVDA", "signal": "BUY"}
    legacy_payload_path = tmp_path / "structured.json"
    legacy_payload_path.write_text(json.dumps(structured_payload, ensure_ascii=False), encoding="utf-8")
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        ticker="NVDA",
        structured_report_file=str(legacy_payload_path),
    )

    loaded = resolve_structured_report_payload(
        run,
        saved_report_dir_for_run_fn=lambda _: report_dir,
        load_structured_report_fn=lambda _: None,
    )
    assert loaded == structured_payload
