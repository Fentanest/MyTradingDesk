from __future__ import annotations

import tradingagents.web.runtime as runtime_module
from tradingagents.web.runtime_execution import (
    apply_final_state_to_run,
    build_docx_sections,
)
from tradingagents.web.runtime_sections import rebuild_grouped_sections

from .runtime_finalization_state_support import build_runtime_run_and_final_state


def test_apply_final_state_populates_reports_and_docx_sections(tmp_path, monkeypatch):
    run, final_state = build_runtime_run_and_final_state(tmp_path, monkeypatch)

    apply_final_state_to_run(
        run,
        final_state,
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        ensure_section_docx_files_fn=lambda _: None,
        ensure_agent_docx_files_fn=lambda _: None,
    )
    docx_sections = build_docx_sections(
        run,
        report_section_titles=runtime_module.REPORT_SECTION_TITLES,
    )

    assert run.investment_debate_history == "debate history"
    assert run.risk_debate_history == "risk history"
    assert run.agent_reports["market_analyst"] == "market body"
    assert run.agent_reports["news_analyst"] == "news body"
    assert run.agent_reports["research_manager"] == "invest plan"
    assert run.agent_reports["trader"] == "trader plan"
    assert run.agent_reports["portfolio_manager"] == "BUY"
    assert [item.key for item in docx_sections] == [
        "market_report",
        "news_report",
        "investment_plan",
        "trader_investment_plan",
        "final_trade_decision",
    ]
