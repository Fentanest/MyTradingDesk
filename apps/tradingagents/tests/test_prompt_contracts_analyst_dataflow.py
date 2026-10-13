from __future__ import annotations

from .prompt_contracts_test_support import read_source


def test_bundle_analysts_consume_context_bundle_without_direct_fetcher_imports():
    analyst_files = {
        "market": "tradingagents/agents/analysts/market_analyst.py",
        "news": "tradingagents/agents/analysts/news_analyst.py",
        "sentiment": "tradingagents/agents/analysts/sentiment_analyst.py",
        "fundamentals": "tradingagents/agents/analysts/fundamentals_analyst.py",
    }

    for role, rel in analyst_files.items():
        source = read_source(*rel.split("/"))
        assert "context_bundle" in source, f"{role} analyst should consume the context bundle"

        dataflow_import_lines = [
            line.strip()
            for line in source.splitlines()
            if "tradingagents.dataflows" in line
        ]

        if role == "sentiment":
            assert dataflow_import_lines == [
                "from tradingagents.dataflows.market_profile import infer_market_profile"
            ]
        else:
            assert not dataflow_import_lines, (
                f"{role} analyst should not import direct dataflow fetchers: {dataflow_import_lines}"
            )

