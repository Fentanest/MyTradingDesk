from __future__ import annotations

from dataclasses import dataclass
from typing import Literal


@dataclass(frozen=True)
class DocSyncEntry:
    key: str
    category: Literal["prompt", "source"]
    owner: str
    source_path: str
    doc_paths: tuple[str, ...]
    notes: str = ""


PROMPT_DOC_SYNC_REGISTRY: tuple[DocSyncEntry, ...] = (
    DocSyncEntry(
        key="market_analyst",
        category="prompt",
        owner="Market Analyst",
        source_path="apps/tradingagents/tradingagents/agents/analysts/market_analyst.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="System-message plus ChatPromptTemplate prompt for market analysis.",
    ),
    DocSyncEntry(
        key="sentiment_analyst",
        category="prompt",
        owner="Sentiment Analyst",
        source_path="apps/tradingagents/tradingagents/agents/analysts/sentiment_analyst.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="US/KR sentiment system-message builders with pre-fetched context blocks.",
    ),
    DocSyncEntry(
        key="news_analyst",
        category="prompt",
        owner="News Analyst",
        source_path="apps/tradingagents/tradingagents/agents/analysts/news_analyst.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Tool-calling prompt for company plus macro news interpretation.",
    ),
    DocSyncEntry(
        key="fundamentals_analyst",
        category="prompt",
        owner="Fundamentals Analyst",
        source_path="apps/tradingagents/tradingagents/agents/analysts/fundamentals_analyst.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Tool-calling prompt for filings, financials, and broker reports.",
    ),
    DocSyncEntry(
        key="bull_researcher",
        category="prompt",
        owner="Bull Researcher",
        source_path="apps/tradingagents/tradingagents/agents/researchers/bull_researcher.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Bull-side debate prompt for the investment plan stage.",
    ),
    DocSyncEntry(
        key="bear_researcher",
        category="prompt",
        owner="Bear Researcher",
        source_path="apps/tradingagents/tradingagents/agents/researchers/bear_researcher.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Bear-side debate prompt for the investment plan stage.",
    ),
    DocSyncEntry(
        key="research_manager",
        category="prompt",
        owner="Research Manager",
        source_path="apps/tradingagents/tradingagents/agents/managers/research_manager.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Debate-facilitator prompt that turns bull/bear arguments into the trader plan.",
    ),
    DocSyncEntry(
        key="trader",
        category="prompt",
        owner="Trader",
        source_path="apps/tradingagents/tradingagents/agents/trader/trader.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Structured trading-plan prompt that consumes the research manager output.",
    ),
    DocSyncEntry(
        key="aggressive_debator",
        category="prompt",
        owner="Aggressive Risk Analyst",
        source_path="apps/tradingagents/tradingagents/agents/risk_mgmt/aggressive_debator.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="High-risk upside debate prompt for the risk round.",
    ),
    DocSyncEntry(
        key="conservative_debator",
        category="prompt",
        owner="Conservative Risk Analyst",
        source_path="apps/tradingagents/tradingagents/agents/risk_mgmt/conservative_debator.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Downside-protection debate prompt for the risk round.",
    ),
    DocSyncEntry(
        key="neutral_debator",
        category="prompt",
        owner="Neutral Risk Analyst",
        source_path="apps/tradingagents/tradingagents/agents/risk_mgmt/neutral_debator.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Balanced debate prompt for the risk round.",
    ),
    DocSyncEntry(
        key="portfolio_manager",
        category="prompt",
        owner="Portfolio Manager",
        source_path="apps/tradingagents/tradingagents/agents/managers/portfolio_manager.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
            "docs/tradingagents/agent-prompts-excerpts.md",
        ),
        notes="Final trading-decision synthesis prompt after the risk debate.",
    ),
    DocSyncEntry(
        key="reflection_prompt",
        category="prompt",
        owner="Reflector",
        source_path="apps/tradingagents/tradingagents/graph/reflection.py",
        doc_paths=(
            "docs/tradingagents/agent-prompts.md",
        ),
        notes="Deferred reflection prompt reused in future analyst context.",
    ),
)


DATA_SOURCE_DOC_SYNC_REGISTRY: tuple[DocSyncEntry, ...] = (
    DocSyncEntry(
        key="source_progress",
        category="source",
        owner="Analysis Runtime",
        source_path="apps/tradingagents/tradingagents/source_progress.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="User-visible context source catalog and pre-analysis collection failure progress.",
    ),
    DocSyncEntry(
        key="context_bundle_bridge",
        category="source",
        owner="Context Service Bridge",
        source_path="apps/tradingagents/tradingagents/context_service.py",
        doc_paths=(
            "docs/tradingagents/README.md",
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="KR/US context bundle fetch bridge used by the web runtime and graph execution.",
    ),
    DocSyncEntry(
        key="advanced_market_data",
        category="source",
        owner="open-trading-api Bridge",
        source_path="apps/tradingagents/tradingagents/dataflows/advanced_market_data.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Same-origin bridge for quotes, orderbook, broker flow, and official market snapshots.",
    ),
    DocSyncEntry(
        key="korea_sources",
        category="source",
        owner="KR Source Wrapper",
        source_path="apps/tradingagents/tradingagents/dataflows/korea_sources.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Monkeypatch-safe wrapper that fronts Korea-specific source adapters.",
    ),
    DocSyncEntry(
        key="korea_sources_http",
        category="source",
        owner="KR Source HTTP Helpers",
        source_path="apps/tradingagents/tradingagents/dataflows/korea_sources_http.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Shared request/fetch/retry helpers used by the Korea source wrapper surface.",
    ),
    DocSyncEntry(
        key="korea_sources_endpoints",
        category="source",
        owner="KR Source Endpoint Constants",
        source_path="apps/tradingagents/tradingagents/dataflows/korea_sources_endpoints.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Shared Naver, ThinkPool, community, and policy endpoint/header constants.",
    ),
    DocSyncEntry(
        key="korea_sources_naver",
        category="source",
        owner="KR Naver Adapters",
        source_path="apps/tradingagents/tradingagents/dataflows/korea_sources_naver.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Naver company-news and discussion adapters.",
    ),
    DocSyncEntry(
        key="korea_sources_policy",
        category="source",
        owner="KR Policy Adapters",
        source_path="apps/tradingagents/tradingagents/dataflows/korea_sources_policy.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
            "docs/tradingagents/kr-official-market-data-capabilities.md",
        ),
        notes="BOK, MOFE, MOTIE, and ECOS policy-feed adapters.",
    ),
    DocSyncEntry(
        key="korea_sources_thinkpool",
        category="source",
        owner="KR ThinkPool Adapters",
        source_path="apps/tradingagents/tradingagents/dataflows/korea_sources_thinkpool.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="ThinkPool issue, discussion, and report adapters.",
    ),
    DocSyncEntry(
        key="korea_sources_community",
        category="source",
        owner="KR Community Adapters",
        source_path="apps/tradingagents/tradingagents/dataflows/korea_sources_community.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Dormant compatibility adapters; the production bundle deliberately excludes DCInside, FM Korea, and Clien.",
    ),
    DocSyncEntry(
        key="korea_sources_toss",
        category="source",
        owner="KR Toss Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/korea_sources_toss.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Toss community export and HTML fallback adapters.",
    ),
    DocSyncEntry(
        key="opendart",
        category="source",
        owner="OpenDART Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/opendart.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
            "docs/tradingagents/kr-official-market-data-capabilities.md",
        ),
        notes="KR disclosures, financials, insider activity, and notes adapters.",
    ),
    DocSyncEntry(
        key="krx_openapi",
        category="source",
        owner="KRX OpenAPI Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/krx_openapi.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
            "docs/tradingagents/kr-official-market-data-capabilities.md",
        ),
        notes="KRX official market snapshot and listing metadata adapter.",
    ),
    DocSyncEntry(
        key="sec_sources",
        category="source",
        owner="SEC Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/sec_sources.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="US EDGAR filing body, notes, and companyfacts adapter.",
    ),
    DocSyncEntry(
        key="stocktwits",
        category="source",
        owner="StockTwits Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/stocktwits.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="US retail social-sentiment adapter.",
    ),
    DocSyncEntry(
        key="reddit",
        category="source",
        owner="Reddit Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/reddit.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="US/KR fallback social discussion adapter.",
    ),
    DocSyncEntry(
        key="y_finance",
        category="source",
        owner="Yahoo Finance Price Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/y_finance.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Shared OHLCV, fundamentals, and table-data adapter.",
    ),
    DocSyncEntry(
        key="yfinance_news",
        category="source",
        owner="Yahoo Finance News Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/yfinance_news.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Shared company/global news adapter.",
    ),
    DocSyncEntry(
        key="fred",
        category="source",
        owner="FRED Macro Vendor",
        source_path="apps/tradingagents/tradingagents/dataflows/fred.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="US Federal Reserve macro series (rates, inflation, labor, growth); enabled for the KR track too.",
    ),
    DocSyncEntry(
        key="polymarket",
        category="source",
        owner="Polymarket Prediction Vendor",
        source_path="apps/tradingagents/tradingagents/dataflows/polymarket.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Keyless prediction-market probabilities used as a forward-looking macro/event signal.",
    ),
    DocSyncEntry(
        key="symbol_utils",
        category="source",
        owner="Symbol Normalizer",
        source_path="apps/tradingagents/tradingagents/dataflows/symbol_utils.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Single source of truth for user input -> canonical vendor symbol; KR 6-digit and .KS/.KQ pass through unchanged.",
    ),
    DocSyncEntry(
        key="market_data_validator",
        category="source",
        owner="Market Data Validator",
        source_path="apps/tradingagents/tradingagents/dataflows/market_data_validator.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="Deterministic OHLCV snapshot used to ground numeric claims; rejects stale frames.",
    ),
    DocSyncEntry(
        key="vendor_errors",
        category="source",
        owner="Vendor Error Hierarchy",
        source_path="apps/tradingagents/tradingagents/dataflows/errors.py",
        doc_paths=(
            "docs/tradingagents/project-structure.md",
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="VendorError/NoMarketDataError hierarchy that unifies how vendor failures degrade.",
    ),
    DocSyncEntry(
        key="google_news",
        category="source",
        owner="Google News Adapter",
        source_path="apps/tradingagents/tradingagents/dataflows/google_news.py",
        doc_paths=(
            "docs/tradingagents/us-vs-kr-data-source-comparison.md",
        ),
        notes="KR macro/global RSS news adapter.",
    ),
)


def iter_doc_sync_entries() -> tuple[DocSyncEntry, ...]:
    return PROMPT_DOC_SYNC_REGISTRY + DATA_SOURCE_DOC_SYNC_REGISTRY
