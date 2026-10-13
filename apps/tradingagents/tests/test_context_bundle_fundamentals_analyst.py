from __future__ import annotations

from tradingagents.agents.analysts.fundamentals_analyst import create_fundamentals_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm


def test_fundamentals_analyst_uses_context_bundle_only():
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "fundamentals report")
    state = base_state()
    state["context_bundle"]["analyst_blocks"] = {
        "fundamentals": {
            "official_company_block": "Company overview",
            "official_listing_block": "KRX listing data",
            "official_financial_statement_block": "Official FS",
            "official_report_body_block": "Report body",
            "deep_dive_block": "Transcript and broker",
            "latest_statement_set": "Latest quarter summary",
            "qoq_changes": "QoQ improved",
            "yoy_changes": "YoY improved",
            "note_highlights": "Inventory note",
            "management_commentary": "Mgmt says demand strong",
            "broker_report_digest": "Broker target raised",
        }
    }

    result = create_fundamentals_analyst(llm)(state)

    assert result["fundamentals_report"] == "fundamentals report"
    joined = "\n".join(message.content for message in captured["messages"] if getattr(message, "content", ""))
    assert "Official FS" in joined
    assert "QoQ improved" in joined
    assert "Broker target raised" in joined
