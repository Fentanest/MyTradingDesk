from __future__ import annotations


def build_report_lookup_structured_payload(_run):
    return {
        "thesis": {"summary": "bullish"},
        "risk": {"summary": "watch volatility"},
        "sources": {"context_bundle_id": "context-1"},
        "trade_plan": {"entry_price": "100"},
    }
