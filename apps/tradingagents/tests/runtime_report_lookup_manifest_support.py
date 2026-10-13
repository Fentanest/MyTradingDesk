from __future__ import annotations


def build_report_lookup_manifest(run):
    return {
        "ticker": run.ticker,
        "ticker_aliases": ["NVDA", "nvda"],
        "analysis_date": run.request["analysis_date"],
        "signal": run.signal,
        "market_profile": run.market_profile,
        "research_plan": {"entry_price": "100"},
        "trade_plan": {"stop_loss": "90"},
        "variables": {"entry_price": "100"},
    }
