from __future__ import annotations

from tradingagents.run_constants import AGENT_BULL_RESEARCHER

from .runtime_report_updates_apply_support import apply_runtime_report_updates
from .runtime_report_updates_manager_support import build_runtime_report_manager


def test_runtime_report_update_helpers_refresh_run_state(tmp_path, monkeypatch):
    manager, run = build_runtime_report_manager(tmp_path, monkeypatch)

    apply_runtime_report_updates(manager, run)

    assert run.current_report_section == "market_report"
    assert run.agent_status[AGENT_BULL_RESEARCHER] == "completed"
