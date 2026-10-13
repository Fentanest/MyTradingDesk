from __future__ import annotations

import tradingagents.web.runtime as runtime_module
from tradingagents.web.runtime_report_updates import update_individual_report
from tradingagents.web.runtime_sections import rebuild_grouped_sections, refresh_report_views


def apply_runtime_individual_report_update(manager, run):
    update_individual_report(
        run,
        "market_analyst",
        "# Analyst\nbody",
        update_live_agent_docx=manager._update_live_agent_docx,
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        refresh_report_views_fn=refresh_report_views,
        ensure_section_docx_files_fn=manager._ensure_section_docx_files,
        persist_run_snapshot=manager._persist_run_snapshot,
        individual_to_grouped_section=runtime_module.INDIVIDUAL_TO_GROUPED_SECTION,
    )
