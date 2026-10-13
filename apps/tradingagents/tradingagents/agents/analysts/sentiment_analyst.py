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
    get_market_focus_instruction,
    get_language_instruction,
)
from tradingagents.agents.utils.structured import (
    NO_EXTERNAL_TOOLS,
    bind_structured,
    invoke_structured_or_freetext,
)
from tradingagents.dataflows.market_profile import infer_market_profile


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

        # All source blocks must come from the context-service bundle.
        news_block = str(
            sentiment_bundle.get("news_block")
            or "Context-service did not provide a news sentiment block."
        )
        if market_profile == "kr":
            domestic_media_block = str(
                sentiment_bundle.get("domestic_media_block")
                or "Context-service did not provide domestic media sentiment."
            )
            # 국장 번들은 news_block 을 domestic_media_block 의 별칭으로 내려준다.
            # 이제 해외 와이어가 별도 블록으로 오므로 이 자리("Yahoo Finance
            # ticker news — 기관/국경간 프레이밍")에 그것을 넣는다. 국내 매체가
            # "사상 최대 실적"이라고 쓴 같은 분기를 와이어는 "misses forecasts"
            # 로 내보내는 일이 있고, 그 대비가 외국인 수급·ADR 을 설명하는
            # 핵심 증거다.
            global_wire_news_block = str(
                sentiment_bundle.get("global_wire_news_block") or ""
            ).strip()
            if global_wire_news_block:
                news_block = global_wire_news_block
            elif news_block.strip() == domestic_media_block.strip():
                # 와이어를 못 받은 경우에만 종전 동작. 그대로 두면 같은 네이버
                # 기사 묶음이 두 출처로 인쇄돼 신뢰도 가중에서 한 소스가 두 번
                # 계상된다(토큰 낭비보다 이쪽이 더 나쁘다).
                news_block = (
                    "Context-service did not supply a separate Yahoo/global news stream for this "
                    "Korea-listed ticker; the domestic media section below is the same feed. "
                    "Do not count it twice when weighting sources."
                )
            naver_discussion_block = str(
                sentiment_bundle.get("naver_discussion_block")
                or "Context-service did not provide Naver discussion sentiment."
            )
            thinkpool_discussion_block = str(
                sentiment_bundle.get("thinkpool_discussion_block")
                or "Context-service did not provide ThinkPool discussion sentiment."
            )
            thinkpool_signal_block = str(
                sentiment_bundle.get("thinkpool_signal_block")
                or "Context-service did not provide ThinkPool issue/report sentiment."
            )
            toss_community_block = str(
                sentiment_bundle.get("toss_community_block")
                or "Context-service did not provide Toss community sentiment."
            )
            official_disclosures_block = str(
                sentiment_bundle.get("official_disclosures_block")
                or "Context-service did not provide official disclosure sentiment."
            )
            # Reddit 은 KR 수집 계획에 아예 없다(kr_builder 의 sentiment 딕셔너리에
            # `reddit_block` 키 자체가 없음). 플레이스홀더 섹션을 인쇄하면 모델이
            # "존재할 수 없는 소스가 비었다"는 이유로 매 런 신뢰도를 깎으므로
            # 국장 프롬프트에서는 섹션 자체를 만들지 않는다.
            system_message = _build_kr_system_message(
                ticker=ticker,
                start_date=start_date,
                end_date=end_date,
                news_block=news_block,
                domestic_media_block=domestic_media_block,
                naver_discussion_block=naver_discussion_block,
                thinkpool_discussion_block=thinkpool_discussion_block,
                thinkpool_signal_block=thinkpool_signal_block,
                toss_community_block=toss_community_block,
                official_disclosures_block=official_disclosures_block,
                market_focus=market_focus,
            )
        else:
            stocktwits_block = str(
                sentiment_bundle.get("stocktwits_block")
                or "Context-service did not provide StockTwits sentiment."
            )
            reddit_block = str(
                sentiment_bundle.get("reddit_block")
                or "Context-service did not provide Reddit sentiment."
            )
            system_message = _build_system_message(
                ticker=ticker,
                start_date=start_date,
                end_date=end_date,
                news_block=news_block,
                stocktwits_block=stocktwits_block,
                reddit_block=reddit_block,
                market_focus=market_focus,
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


def _build_system_message(
    *,
    ticker: str,
    start_date: str,
    end_date: str,
    news_block: str,
    stocktwits_block: str,
    reddit_block: str,
    market_focus: str,
) -> str:
    """Assemble the sentiment-analyst system message with structured data blocks."""
    return f"""You are a financial market sentiment analyst. Your task is to produce a comprehensive sentiment report for {ticker} covering the period from {start_date} to {end_date}, drawing on three complementary data sources that have already been collected for you.

{market_focus}

## Data sources (pre-fetched, in this prompt)

### News headlines — Yahoo Finance, past 7 days
Institutional framing. Fact-driven, slower-moving signal; infer tone from the supplied headlines and excerpts without inventing a vendor sentiment score.

<start_of_news>
{news_block}
<end_of_news>

### StockTwits messages — retail-trader social platform indexed by cashtag
Fast-moving signal. Each message carries a user-labeled sentiment tag (Bullish / Bearish / no-label) plus the message body.

<start_of_stocktwits>
{stocktwits_block}
<end_of_stocktwits>

### Reddit posts — r/wallstreetbets, r/stocks, r/investing (past 7 days)
Community discussion, without vote or comment counts. Subreddit character matters (r/wallstreetbets is often contrarian/exuberant; r/stocks more measured; r/investing longer-term).

<start_of_reddit>
{reddit_block}
<end_of_reddit>

## How to analyze this data (best practices)

1. **Read the StockTwits Bullish/Bearish ratio as a leading retail-sentiment signal.** A 70/30 bullish/bearish split is moderately bullish; ≥90/10 may indicate over-extension and contrarian risk; 50/50 is uncertainty. Sample size matters — base rates on the actual message count, not percentages alone.

2. **Look for cross-source divergences.** If news framing is bearish but StockTwits is overwhelmingly bullish, that mismatch is itself a signal — it can mean retail is leaning into a thesis the news flow hasn't caught up to (or vice versa, that retail is chasing while institutions are cautious).

3. **Read Reddit posts for substance.** The feed carries no vote or comment counts, so judge a post by its body excerpt, not its title alone, and do not infer engagement.

4. **Distinguish opinion from event.** A news headline ("Nvidia announces $500M Corning deal") is an event; a StockTwits post ("buying NVDA, this is going to moon") is opinion. Both are inputs but should be weighted differently in your conclusions.

5. **Identify recurring narrative themes.** What topic keeps coming up across sources? That's the dominant narrative driving current sentiment.

6. **Be honest about data limits.** If StockTwits returned only a handful of messages, or one or more sources returned an "<unavailable>" placeholder, the sentiment read is less robust — flag this caveat explicitly. If the sources are silent on a given subreddit, say so.

7. **Identify catalysts and risks** that emerge across sources — news of upcoming earnings, product launches, competitive threats, macro headlines, etc.

8. **Past sentiment is not predictive.** Frame your conclusions as signal for the trader to weigh alongside fundamentals and technicals, not as a price call.

9. **Assign reliability tiers explicitly.** Use High / Medium / Low for every source and explain how much each source contributes to the final sentiment call.

10. **Do not let noisy retail sources dominate higher-confidence evidence.** Institutional news should usually carry more weight than a handful of euphoric retail posts unless the retail sample is both large and unusually consistent.

11. **Do not invent vendor sentiment scores.** The US news feed no longer supplies Alpha Vantage sentiment/relevance scores; use only the printed headline, excerpt, publisher, and community sentiment tags.

## Output

The overall sentiment direction, the 0–10 score, and the confidence tier are returned as separate structured fields and are rendered as a header above your text — do not restate any of the three anywhere in the report body. When you pick the direction, use the six-tier vocabulary exactly: Bullish / Mildly Bullish / Neutral / Mixed / Mildly Bearish / Bearish.

The report body must cover, in order:

1. **Source-by-source breakdown** — what each of news / StockTwits / Reddit is telling you, with specific evidence (cite message counts, ratios, notable posts).
2. **Reliability-weighting table** — include columns for source, reliability tier, sample size, sentiment direction, and confidence contribution.
3. **Divergences, alignments, and key narratives** across sources.
4. **Catalysts and risks** surfaced by the data.
5. **Markdown table** at the end summarizing key sentiment signals, their direction, source, and supporting evidence.

{get_language_instruction()}"""


def _build_kr_system_message(
    *,
    ticker: str,
    start_date: str,
    end_date: str,
    news_block: str,
    domestic_media_block: str,
    naver_discussion_block: str,
    thinkpool_discussion_block: str,
    thinkpool_signal_block: str,
    toss_community_block: str,
    official_disclosures_block: str,
    market_focus: str,
) -> str:
    """Assemble a Korea-specific sentiment system message with local sources."""
    return f"""You are a financial market sentiment analyst. Your task is to produce a comprehensive sentiment report for the Korea-listed ticker {ticker} covering the period from {start_date} to {end_date}, drawing on the Korea-focused data sources that have already been collected for you. Only the source sections printed below exist for this market: a source that is not printed was never part of this market's collection plan, so do not look for it, do not describe its state, and never count it as a missing data point when you set confidence.

{market_focus}

## Data sources (pre-fetched, in this prompt)

### Yahoo Finance ticker news — past 7 days
Institutional and cross-border framing around the listed company.

<start_of_news>
{news_block}
<end_of_news>

### Korean domestic media — Naver Finance company-news stream with article-body parsing
Local narrative flow, named domestic media outlets, labor issues, regulators, domestic brokers, and policy-sensitive developments.

<start_of_domestic_media>
{domestic_media_block}
<end_of_domestic_media>

### Naver stock discussion board — retail investor message flow
Fast-moving Korea retail sentiment around the exact listed ticker.

<start_of_naver_discussion>
{naver_discussion_block}
<end_of_naver_discussion>

### ThinkPool stock discussion — ticker-specific discussion board
Ticker-specific posts plus AI속보/데이리포트 style entries that often mix user chatter with structured market commentary.

<start_of_thinkpool_discussion>
{thinkpool_discussion_block}
<end_of_thinkpool_discussion>

### ThinkPool issue / news / report snapshot
Structured ThinkPool item summary, issue keywords, brokerage-report headlines, and supply/flow analysis modules.

<start_of_thinkpool_signal_snapshot>
{thinkpool_signal_block}
<end_of_thinkpool_signal_snapshot>

### Toss Securities community — best-effort public access
Useful when available, but public HTML access may be limited.

<start_of_toss_community>
{toss_community_block}
<end_of_toss_community>

### Official OpenDART disclosures — regulator-backed corporate filings
Primary-source filings such as earnings-related notices, governance changes, treasury-share actions, capex, labor issues, and other material events.

<start_of_dart_disclosures>
{official_disclosures_block}
<end_of_dart_disclosures>

## How to analyze this data (best practices)

1. **Weight domestic Korean news heavily** when it contains company-specific labor, regulatory, export, tax, governance, capex, semiconductor, auto, battery, or policy developments.

2. **Use Naver 종토방 and ThinkPool together as the primary local-retail sentiment layer.** Naver 종토방 is usually the purest ticker chatter; ThinkPool adds both user discussion and structured AI속보/데이리포트 style signals.

3. **Treat ThinkPool issue/report modules as narrative accelerators, not official filings.** They are useful for surfacing what local traders and broker-note aggregators are focusing on, but they should be cross-checked against OpenDART disclosures.

4. **Treat Toss community as optional signal.** If it is unavailable, state that clearly rather than inferring missing sentiment.

5. **Use Yahoo Finance news as cross-border framing.** This often captures how global investors interpret the same developments that local Korean media cover in more detail.

6. **Look for local-vs-global divergences.** If domestic media / ThinkPool / Naver 종토방 are cautious but global headlines are upbeat, or vice versa, call that mismatch out explicitly because it often matters for foreign ownership flows.

7. **Identify policy and macro channels** that matter disproportionately in Korea: KRW moves, Bank of Korea policy, semiconductor cycle, China demand, tariffs, exports, and domestic fiscal/regulatory changes.

8. **Be honest about data limits.** If one of the printed sources is sparse or returns a placeholder, say so explicitly and lower confidence appropriately. Judge confidence only against the sources printed above.

9. **Past sentiment is not predictive.** Frame your conclusions as signal for the trader to weigh alongside fundamentals and technicals, not as a price call.

10. **Use an explicit source hierarchy.** Treat official OpenDART disclosures and named domestic-media reporting as primary signal, ThinkPool issue/report snapshots as secondary contextual signal, and Naver 종토방 / Toss chatter as retail-noise barometers unless sample size and consistency are unusually strong.

11. **Assign reliability tiers explicitly.** Use High / Medium / Low for every source and explain how much each source contributes to the final sentiment call.

## Output

The overall sentiment direction, the 0–10 score, and the confidence tier are returned as separate structured fields and are rendered as a header above your text — do not restate any of the three anywhere in the report body. When you pick the direction, use the six-tier vocabulary exactly: Bullish / Mildly Bullish / Neutral / Mixed / Mildly Bearish / Bearish.

The report body must cover, in order:

1. **Source-by-source breakdown** — what each of Yahoo news / Korean domestic media / Naver 종토방 / ThinkPool discussion / ThinkPool issue-report snapshot / Toss / OpenDART disclosures is telling you, with specific evidence. Cover only the sections actually printed above.
2. **Reliability-weighting table** — include columns for source, reliability tier, sample size, sentiment direction, and confidence contribution.
3. **Divergences, alignments, and key narratives** across sources.
4. **Catalysts and risks** surfaced by the data, especially KRX / KRW / policy / export / semiconductor angles.
5. **Markdown table** at the end summarizing key sentiment signals, their direction, source, and supporting evidence.

{get_language_instruction()}"""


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
