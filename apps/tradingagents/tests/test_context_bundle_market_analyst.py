from __future__ import annotations

from tradingagents.agents.analysts.market_analyst import create_market_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm


def test_market_analyst_uses_context_bundle_only():
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "market report")
    state = base_state()
    state["context_bundle"]["analyst_blocks"] = {
        "market": {
            "official_snapshot_block": "KRX official snapshot",
            "microstructure_block": "Orderbook depth",
            "orderbook_summary": "Bid stack stable",
            "institutional_flow_summary": "Institutions net buyers",
            "short_loan_summary": "Short pressure mild",
            "derivatives_summary": "Options skew bullish",
        }
    }

    result = create_market_analyst(llm)(state)

    assert result["market_report"] == "market report"
    joined = "\n".join(message.content for message in captured["messages"] if getattr(message, "content", ""))
    assert "KRX official snapshot" in joined
    assert "Institutions net buyers" in joined
    assert "Options skew bullish" in joined


def test_market_analyst_prompt_preserves_in_house_etf_fallback_contract():
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "market report")
    state = base_state()
    state.update(
        {
            "company_of_interest": "NVDA",
            "market_profile": "us",
        }
    )
    fallback_block = """## In-house ETF direction fallback for NVDA
```json
{
  "source": "In-house QQQ/SPY (Fallback)",
  "percentage_basis": "16:00 ET Regular Market Close",
  "warning": "[Market Closed - Stale Snapshot]",
  "proxies": [
    {"futures_product": "NQ", "etf_symbol": "QQQ", "change_percent": 0.73, "volume": null, "vwap": null},
    {"futures_product": "ES", "etf_symbol": "SPY", "change_percent": -0.21, "volume": null, "vwap": null}
  ]
}
```"""
    state["context_bundle"]["analyst_blocks"] = {
        "market": {
            "microstructure_block": fallback_block,
            "derivatives_summary": fallback_block,
        }
    }

    create_market_analyst(llm)(state)

    joined = "\n".join(
        message.content
        for message in captured["messages"]
        if getattr(message, "content", "")
    )
    assert 'source: "In-house QQQ/SPY (Fallback)"' in joined
    assert '"source": "In-house QQQ/SPY (Fallback)"' in joined
    assert '"percentage_basis": "16:00 ET Regular Market Close"' in joined
    assert '"warning": "[Market Closed - Stale Snapshot]"' in joined
    assert '"volume": null' in joined
    assert '"vwap": null' in joined
    assert "Never turn those ETF percentages into an absolute futures or stock price" in joined
