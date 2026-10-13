from __future__ import annotations


def seed_restartable_run_outputs(run):
    run.agent_status = {"market_analyst": "completed", "research_manager": "completed"}
    run.report_sections = {
        "market_report": "market body",
        "final_trade_decision": "pm body",
    }
    run.agent_reports = {
        "market_analyst": "market body",
        "research_manager": "pm body",
    }
    run.processed_message_ids.add("msg-1")
    run.section_docx_files = {"market_report": "/tmp/section.docx"}
    run.agent_docx_files = {"market_analyst": "/tmp/agent.docx"}
