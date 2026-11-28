from datetime import datetime, timedelta

from langchain_core.prompts import ChatPromptTemplate, MessagesPlaceholder

from tradingagents.agents.utils.agent_utils import (
    build_instrument_context,
    get_language_instruction,
    get_market_focus_instruction,
)

from .news_context import COMMON_NEWS_SOURCES, NEWS_CONTEXT_SPECS, render_news_context


def create_news_analyst(llm):
    def news_analyst_node(state):
        current_date = state["trade_date"]
        asset_type = state.get("asset_type", "stock")
        market_profile = state.get("market_profile", "us")
        context_bundle = state.get("context_bundle") or {}
        news_bundle = (context_bundle.get("analyst_blocks") or {}).get("news") or {}
        asset_label = "company" if asset_type == "stock" else "asset"
        instrument_context = build_instrument_context(
            state["company_of_interest"], asset_type, market_profile=market_profile
        )
        market_focus = get_market_focus_instruction(market_profile)

        _ = (datetime.strptime(current_date, "%Y-%m-%d") - timedelta(days=6)).strftime(
            "%Y-%m-%d"
        )
        context_spec = NEWS_CONTEXT_SPECS.get(market_profile, NEWS_CONTEXT_SPECS["us"])

        system_message = (
            f"You are a news researcher tasked with analyzing recent news and trends over the past week. Please write a comprehensive report that stays tightly focused on the {asset_label}, its sector, and only then the broader macro environment, using the pre-fetched context-service bundle. Do not assume access to live external fetches beyond the supplied bundle. {market_focus} Provide specific, actionable insights with supporting evidence to help traders make informed decisions."
            + context_spec["guidance"]
            + render_news_context(
                bundle=news_bundle,
                sources=context_spec["sources"] + COMMON_NEWS_SOURCES,
            )
            + """

Analysis rules:
1. Prioritize instrument-specific catalysts first, then sector catalysts, then macro narratives, then market-wide risks.
2. Clearly separate direct company catalysts from indirect macro commentary.
"""
            + context_spec["regional_rule"]
            + """4. Treat official disclosures and direct company statements as higher-confidence evidence than summary headlines or noisy community interpretation.
5. If one source is sparse or unavailable, say so explicitly instead of filling the gap with generic macro discussion.
6. Treat Fed prediction markets and Fed Funds futures as two separate forward-looking signals. Do not merge them into the news narrative or claim that one is CME FedWatch. A prediction-market probability is valid only at its printed `fetched_at`; the service intentionally withholds today's probability from past-date analyses. The ZQ block is a monthly term structure, not a directly comparable meeting-probability calculation.
"""
            + context_spec["macro_rules"]
            # 뉴스 번들에는 이 종목의 가격이 단 한 건도 없는데 매크로 블록은 지수
            # 포인트·환율·금리를 4자리 숫자로 싣는다. 앵커가 없으면 모델이 유일하게
            # 가진 4자리 숫자(예: KOSPI 6,500p)를 종목 매수단가 "6,500원"으로 옮겨
            # 적는다(실측 사고). 애널리스트에는 build_price_unit_guardrail 이 붙지
            # 않으므로 이 지시가 유일한 방어선이다.
            + """
Price-level discipline:
1. This bundle contains no price series for the instrument. Index levels (index points such as S&P 500, KOSPI, or KOSDAQ), FX rates, and bond yields printed in the macro blocks are market-wide readings, not share prices: never restate one as an entry, target, stop, or support level for this ticker, and never attach 원 or $ to a point value.
2. Because you cannot see this instrument's price, express any trading idea as a condition — "on a 5% pullback", "if the 5-day average is reclaimed", "after the Q2 print" — and leave every absolute price level to the market analyst and the trader. Do not invent one.

Output order:
1. Direct ticker catalysts
2. Sector / industry catalysts
3. Country / macro catalysts
4. Market-wide risks and watch items
5. A final Markdown table that summarizes catalyst, direction, timing, confidence, and source. The report must end with this table — do not add any section, summary, or trade recommendation after it.
"""
            + get_language_instruction()
        )

        prompt = ChatPromptTemplate.from_messages(
            [
                (
                    "system",
                    "You are a helpful AI assistant, collaborating with other assistants."
                    " Use the supplied context bundle to progress towards answering the question."
                    " If one source block is sparse, say so explicitly instead of attempting outside retrieval."
                    " You are an analyst, not a decision maker: the Trader owns the Buy / Hold / Sell"
                    " call and the Portfolio Manager owns the final position rating."
                    " Never emit a FINAL TRANSACTION PROPOSAL line, never open or close with a"
                    " directional verdict, and never prescribe a position size or an entry plan."
                    " Your deliverable is evidence, catalysts, and their interpretation."
                    "\n{system_message}"
                    " Today's date is {current_date}; treat it as 'now' for every date range, recency"
                    " judgement, and 'latest' claim in your analysis. The bundle above is a snapshot"
                    " assembled around that date and its blocks are not all as of the same moment:"
                    " quote the as-of date whenever a block prints one, say the as-of is not stated"
                    " when it does not, and treat an item dated after {current_date} as a next-day"
                    " dateline rather than an already-realised event. No tools are bound in this run"
                    " and no retrieval step follows it, so close every gap inside this response"
                    " instead of deferring it to a later lookup. {instrument_context}",
                ),
                MessagesPlaceholder(variable_name="messages"),
            ]
        )

        prompt = prompt.partial(system_message=system_message)
        prompt = prompt.partial(current_date=current_date)
        prompt = prompt.partial(instrument_context=instrument_context)

        chain = prompt | llm
        result = chain.invoke(state["messages"])

        return {
            "messages": [result],
            "news_report": result.content,
        }

    return news_analyst_node
