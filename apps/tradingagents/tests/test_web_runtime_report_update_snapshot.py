from __future__ import annotations

import json
from pathlib import Path

from tradingagents.run_constants import AGENT_BULL_RESEARCHER

from .runtime_report_updates_apply_support import apply_runtime_report_updates
from .runtime_report_updates_manager_support import build_runtime_report_manager


def test_runtime_report_update_helpers_persist_snapshot_and_docx_files(
    tmp_path, monkeypatch
):
    manager, run = build_runtime_report_manager(tmp_path, monkeypatch)

    apply_runtime_report_updates(manager, run)

    snapshot_path = Path(run.result_dir) / "run_state.json"
    payload = json.loads(snapshot_path.read_text(encoding="utf-8"))
    assert payload["current_report_section"] == "market_report"
    assert payload["agent_status"][AGENT_BULL_RESEARCHER] == "completed"
    assert Path(run.section_docx_files["market_report"]).exists()
    assert Path(run.agent_docx_files["market_analyst"]).exists()
