from __future__ import annotations

from tradingagents.run_constants import AGENT_BULL_RESEARCHER
from tradingagents.web.runtime_report_updates import update_agent_status


def apply_runtime_report_status_update(manager, run):
    update_agent_status(
        run,
        AGENT_BULL_RESEARCHER,
        "completed",
        persist_run_snapshot=manager._persist_run_snapshot,
    )
