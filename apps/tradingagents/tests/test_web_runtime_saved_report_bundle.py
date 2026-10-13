from __future__ import annotations

from pathlib import Path

from .runtime_artifact_persist_support import build_runtime_artifact_bundle


def test_runtime_artifacts_helper_persists_saved_report_bundle(tmp_path, monkeypatch):
    artifact_bundle = build_runtime_artifact_bundle(tmp_path, monkeypatch)

    assert Path(artifact_bundle["report_file"]).exists()
    assert artifact_bundle["report_file"].suffix == ".md"
    assert artifact_bundle["report_docx_file"] is not None
    assert Path(artifact_bundle["report_docx_file"]).exists()
    assert artifact_bundle["report_manifest_file"].exists()
    assert artifact_bundle["structured_report_file"].exists()
    assert artifact_bundle["canonical_structured_report_file"].exists()
    assert set(artifact_bundle["section_docx_files"]) >= {
        "market_report",
        "news_report",
        "investment_plan",
        "trader_investment_plan",
        "final_trade_decision",
    }
