from __future__ import annotations

from tradingagents.web.runtime_report_updates import update_report_section
from tradingagents.web.runtime_sections import refresh_report_views


def apply_runtime_report_section_update(manager, run):
    update_report_section(
        run,
        "market_report",
        "# Market\nbody",
        update_live_section_docx=manager._update_live_section_docx,
        refresh_report_views_fn=refresh_report_views,
        persist_run_snapshot=manager._persist_run_snapshot,
    )
