from __future__ import annotations

import json

from .runtime_artifact_persist_support import build_runtime_artifact_bundle


def test_runtime_artifacts_helper_persists_final_state_summary(tmp_path, monkeypatch):
    artifact_bundle = build_runtime_artifact_bundle(tmp_path, monkeypatch)

    assert artifact_bundle["final_state_log"].exists()
    final_summary = json.loads(artifact_bundle["final_state_log"].read_text(encoding="utf-8"))
    assert final_summary["signal"] == "BUY"
    assert final_summary["company_of_interest"] == "NVDA"
    assert final_summary["structured_report"]["ticker"] == "NVDA"
