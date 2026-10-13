from __future__ import annotations

import json

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import TradingAgentsWebManager


def test_run_detail_infers_combined_report_docx_from_saved_report_directory(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))

    run_dir = results_root / "by_date" / "2026-05-26" / "NVDA" / "run-1"
    saved_report_dir = run_dir / "saved_report"
    saved_report_dir.mkdir(parents=True, exist_ok=True)
    (saved_report_dir / "20260526_120000_complete_report.docx").write_bytes(b"fake-docx")

    (run_dir / "run_state.json").write_text(
        json.dumps(
            {
                "run_id": "run-1",
                "status": "completed",
                "request": {"ticker": "NVDA", "analysis_date": "2026-05-26"},
                "ticker": "NVDA",
                "asset_type": "stock",
                "market_profile": "us",
            },
            ensure_ascii=False,
        ),
        encoding="utf-8",
    )

    manager = TradingAgentsWebManager()
    run = manager.get_run("run-1")

    assert run["report_docx_file"].endswith("_complete_report.docx")
    assert run["report_docx_download_url"] == "/api/runs/run-1/report/docx"
