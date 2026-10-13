from __future__ import annotations

from tradingagents.doc_sync_markdown import render_doc_sync_by_document


def test_doc_sync_by_document_renders_filtered_doc_sections():
    markdown = render_doc_sync_by_document()

    assert markdown.startswith("# TradingAgents Doc Sync By Document")
    assert "linked entries" in markdown
    assert "PYTHONPATH=apps/tradingagents python -m tradingagents.doc_sync_markdown --view by-document" in markdown
    assert "## `docs/tradingagents/agent-prompts.md`" in markdown
    assert "## `docs/tradingagents/us-vs-kr-data-source-comparison.md`" in markdown
    assert "`market_analyst`" in markdown
    assert "`google_news`" in markdown
