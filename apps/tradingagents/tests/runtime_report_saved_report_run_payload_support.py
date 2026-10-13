from __future__ import annotations


def build_runtime_saved_report_run_payload(run_dir: str):
    return {
        "status": "completed",
        "ticker": "NVDA",
        "market_profile": "us",
        "result_dir": run_dir,
        "section_docx_files": {"final_trade_decision": f"{run_dir}/section.docx"},
        "agent_docx_files": {"market_analyst": f"{run_dir}/agent.docx"},
    }
