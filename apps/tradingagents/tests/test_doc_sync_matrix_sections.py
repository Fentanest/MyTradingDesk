from __future__ import annotations

from tradingagents.doc_sync_markdown import render_doc_sync_matrix


def test_doc_sync_matrix_renders_prompt_and_source_sections():
    markdown = render_doc_sync_matrix()

    assert markdown.startswith("# TradingAgents Doc Sync Matrix")
    assert "## Prompt Modules" in markdown
    assert "## Source And Context Modules" in markdown
    assert "## Documents By Sync Scope" in markdown
    assert "`market_analyst`" in markdown
    assert "`korea_sources_policy`" in markdown
    assert "`docs/tradingagents/agent-prompts.md`" in markdown
    assert "`docs/tradingagents/us-vs-kr-data-source-comparison.md`" in markdown
    assert "PYTHONPATH=apps/tradingagents python -m tradingagents.doc_sync_markdown" in markdown
