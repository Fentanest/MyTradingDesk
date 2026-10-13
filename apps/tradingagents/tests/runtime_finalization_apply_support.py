from __future__ import annotations

from tradingagents.web.runtime_execution import apply_final_state_to_run
from tradingagents.web.runtime_sections import rebuild_grouped_sections


def apply_runtime_final_state(run, final_state):
    apply_final_state_to_run(
        run,
        final_state,
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        ensure_section_docx_files_fn=lambda _: None,
        ensure_agent_docx_files_fn=lambda _: None,
    )
