"""Sentiment analyst — multi-source sentiment analysis for a target ticker.

Previously named ``social_media_analyst``. Renamed and redesigned because
the old version had a prompt that demanded social-media analysis but the
only tool available was Yahoo Finance news — which led LLMs to fabricate
Reddit/X/StockTwits content under prompt pressure (verified live).

The redesigned agent pre-fetches three complementary data sources before
the LLM is invoked and injects them into the prompt as structured blocks:

  1. News headlines     — Yahoo Finance (institutional framing)
  2. StockTwits messages — retail-trader posts indexed by cashtag, with
                           user-labeled Bullish/Bearish sentiment tags
  3. Reddit posts        — r/wallstreetbets, r/stocks, r/investing

That trio is the US collection plan. The Korea path has its own plan
(domestic media, Naver 종토방, ThinkPool discussion + issue/report, Toss,
OpenDART) and deliberately carries **no** StockTwits and no Reddit — the
KR bundle builder never emits those keys — so the KR prompt must not print
placeholder sections for them, or every KR run reports "a source is
missing" and discounts its own confidence for a source that never existed.
Each source is trimmed to the analysis window. These text feeds serve recent
items and are not archived as of a past date, so sentiment inputs for a
historical run are not guaranteed to be point-in-time.

The agent does not use tool-calling; the data is in the prompt from
turn 0. The LLM produces the sentiment report in a single invocation.

See: https://github.com/TauricResearch/TradingAgents/issues/557
"""

from datetime import datetime, timedelta

from langchain_core.messages import AIMessage
from langchain_core.prompts import ChatPromptTemplate, MessagesPlaceholder

from tradingagents.agents.schemas import SentimentReport, render_sentiment_report
from tradingagents.agents.utils.agent_utils import (
    build_instrument_context,
    get_language_instruction,
    get_market_focus_instruction,
)
from tradingagents.agents.utils.structured import (
    NO_EXTERNAL_TOOLS,
    bind_structured,
    invoke_structured_or_freetext,
)
from tradingagents.dataflows.market_profile import infer_market_profile

from .sentiment_context import render_sentiment_context


def _seven_days_back(trade_date: str) -> str:
    return (datetime.strptime(trade_date, "%Y-%m-%d") - timedelta(days=7)).strftime("%Y-%m-%d")

def create_sentiment_analyst(llm):
    """Create a sentiment analyst node for the trading graph.

    Pre-fetches news + StockTwits + Reddit data, injects them into the
    prompt as structured blocks, and produces a deterministic sentiment
    report via structured output (with a free-text fallback for providers
    that do not support it).
    """
    structured_llm = bind_structured(llm, SentimentReport, "Sentiment Analyst")

    def sentiment_analyst_node(state):
        ticker = state["company_of_interest"]
        end_date = state["trade_date"]
        start_date = _seven_days_back(end_date)
        asset_type = state.get("asset_type", "stock")
        market_profile = infer_market_profile(ticker, state.get("market_profile"))
        context_bundle = state.get("context_bundle") or {}
        sentiment_bundle = (context_bundle.get("analyst_blocks") or {}).get("sentiment") or {}
        instrument_context = build_instrument_context(
            ticker,
            asset_type,
            market_profile=market_profile,
        )
        market_focus = get_market_focus_instruction(market_profile)

        system_message = render_sentiment_context(
            market_profile=market_profile, bundle=sentiment_bundle, ticker=ticker,
            start_date=start_date, end_date=end_date, market_focus=market_focus,
            language_instruction=get_language_instruction(),
        )

        prompt = ChatPromptTemplate.from_messages(
            [
                (
                    "system",
                    "You are a helpful AI assistant, collaborating with other assistants."
                    " You are an analyst, not a decision maker: the Trader owns the Buy / Hold / Sell"
                    " call and the Portfolio Manager owns the final position rating."
                    " Never emit a FINAL TRANSACTION PROPOSAL line, never open or close with a"
                    " directional verdict, and never prescribe a position size or an entry plan."
                    " Your deliverable is the sentiment evidence and its interpretation."
                    "\n{system_message}\n"
                    "Today's date is {current_date}; treat it as 'now' for every date range,"
                    " recency judgement, and 'latest' claim in your analysis. The source blocks"
                    " above are a snapshot assembled around that date and are not all as of the"
                    " same moment: quote the as-of date whenever a block prints one, say the as-of"
                    " is not stated when it does not, and treat an item dated after {current_date}"
                    " as a next-day dateline rather than an already-realised event. No tools are"
                    " bound in this run and no retrieval step follows it, so close every gap inside"
                    " this response instead of deferring it to a later lookup. {instrument_context}"
                    + NO_EXTERNAL_TOOLS,
                ),
                MessagesPlaceholder(variable_name="messages"),
            ]
        )

        prompt = prompt.partial(system_message=system_message)
        prompt = prompt.partial(current_date=end_date)
        prompt = prompt.partial(instrument_context=instrument_context)

        # Format the template into a concrete message list so the structured
        # and free-text paths receive the same input. No bind_tools — the
        # data is already in the prompt.
        formatted_messages = prompt.format_messages(messages=state["messages"])

        report_text = invoke_structured_or_freetext(
            structured_llm,
            llm,
            formatted_messages,
            render_sentiment_report,
            "Sentiment Analyst",
        )

        return {
            "messages": [AIMessage(content=report_text)],
            "sentiment_report": report_text,
        }

    return sentiment_analyst_node



# ---------------------------------------------------------------------------
# Backwards-compatibility shim
# ---------------------------------------------------------------------------
def create_social_media_analyst(llm):
    """Deprecated alias for :func:`create_sentiment_analyst`.

    Kept so existing code that imports ``create_social_media_analyst``
    continues to work.

    .. deprecated::
        Import :func:`create_sentiment_analyst` directly instead.
    """
    import warnings
    warnings.warn(
        "create_social_media_analyst is deprecated and will be removed in a "
        "future version. Use create_sentiment_analyst instead.",
        DeprecationWarning,
        stacklevel=2,
    )
    return create_sentiment_analyst(llm)
