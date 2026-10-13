from datetime import datetime, timedelta

from langchain_core.prompts import ChatPromptTemplate, MessagesPlaceholder
from tradingagents.agents.utils.agent_utils import (
    render_context_sections,
    build_instrument_context,
    get_language_instruction,
    get_market_focus_instruction,
)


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
        official_disclosures_block = str(
            news_bundle.get("official_disclosures_block")
            or "Context-service did not provide an official disclosure snapshot."
        )
        domestic_media_block = str(
            news_bundle.get("domestic_media_block")
            or "Context-service did not provide a domestic media snapshot."
        )
        # 국내 매체와 해외 와이어는 같은 실적을 정반대로 프레이밍하는 일이 있다
        # (실측: 국내 "사상 최대 실적" vs 로이터 "misses forecasts"). 그래서
        # 병합하지 않고 별도 섹션으로 인쇄해 대비가 그대로 보이게 한다.
        global_wire_news_block = str(
            news_bundle.get("global_wire_news_block")
            or "Context-service did not provide a global wire snapshot."
        )
        policy_feed_block = str(
            news_bundle.get("policy_feed_block")
            or "Context-service did not provide a Korean policy feed snapshot."
        )
        insider_activity_block = str(
            news_bundle.get("insider_activity_block")
            or "Context-service did not provide an insider/shareholding snapshot."
        )
        thinkpool_signal_block = str(
            news_bundle.get("thinkpool_signal_block")
            or "Context-service did not provide a ThinkPool issue/report snapshot."
        )
        # 미국 매크로 <-> 국장 지표를 같은 날짜축으로 정렬하고 상관/베타/민감도까지
        # 코드가 계산해 넣어 주는 블록. LLM 이 눈대중으로 추정하지 않도록 KR 경로에만 주입한다.
        us_macro_linkage_block = str(
            news_bundle.get("us_macro_linkage_block")
            or "Context-service did not provide a US→KR macro linkage snapshot."
        )
        us_macro_regime_block = str(
            news_bundle.get("us_macro_regime_block")
            or "Context-service did not provide a US macro-regime snapshot."
        )
        prediction_markets_block = str(
            news_bundle.get("prediction_markets_block")
            or "Context-service did not provide a prediction-market snapshot."
        )
        rate_expectations_block = str(
            news_bundle.get("rate_expectations_block")
            or "Context-service did not provide a Fed Funds futures curve."
        )
        company_catalysts = str(
            news_bundle.get("company_catalysts")
            or "No direct ticker catalyst summary was supplied."
        )
        sector_catalysts = str(
            news_bundle.get("sector_catalysts")
            or "No sector catalyst summary was supplied."
        )
        macro_catalysts = str(
            news_bundle.get("macro_catalysts")
            or "No macro catalyst summary was supplied."
        )
        broad_risks = str(
            news_bundle.get("broad_risks")
            or "No broad market risk summary was supplied."
        )

        system_message = (
            f"You are a news researcher tasked with analyzing recent news and trends over the past week. Please write a comprehensive report that stays tightly focused on the {asset_label}, its sector, and only then the broader macro environment, using the pre-fetched context-service bundle. Do not assume access to live external fetches beyond the supplied bundle. {market_focus} Provide specific, actionable insights with supporting evidence to help traders make informed decisions."
            + (
                " When the instrument is Korea-listed, also consult domestic Korean media, ThinkPool issue/report snapshots, official BOK/MOFE/MOTIE policy feeds, normalized Korean insider/shareholding activity, and official OpenDART disclosures for company-specific events, governance, capital allocation, and regulatory filings. Korea does not price US macro independently, so also read the pre-computed US→KR macro linkage snapshot and infer, from its date-aligned history and its code-computed statistics, how the current US macro regime is likely to propagate into Korean equities and the won."
                if market_profile == "kr"
                else ""
            )
            + (
                " For US-listed names, read the FRED macro-regime block as measured economic context, not as company news."
                if market_profile != "kr"
                else ""
            )
            # catalyst/risk 요약 키들은 원본 블록의 별칭이거나 그것들의 병합이라
            # 그대로 인쇄하면 같은 기사·피드가 프롬프트에 두세 번 실린다.
            + render_context_sections(
                ([
                    ("Pre-fetched domestic media snapshot", domestic_media_block),
                    (
                        "Pre-fetched global wire snapshot (English wires: Reuters / WSJ / Barron's …)",
                        global_wire_news_block,
                    ),
                    ("Pre-fetched ThinkPool issue/report snapshot", thinkpool_signal_block),
                    ("Pre-fetched official Korean policy feed snapshot", policy_feed_block),
                    ("Pre-fetched normalized insider/shareholding activity", insider_activity_block),
                    ("Pre-fetched official disclosure snapshot", official_disclosures_block),
                    (
                        "Pre-fetched US→KR macro linkage snapshot (date-aligned series plus code-computed correlation / beta / sensitivity)",
                        us_macro_linkage_block,
                    ),
                ] if market_profile == "kr" else [])
                + ([
                    ("Pre-fetched US macro regime (FRED)", us_macro_regime_block),
                ] if market_profile != "kr" else [])
                + [
                    ("Pre-fetched Fed prediction-market scenarios (Kalshi / Polymarket)", prediction_markets_block),
                    ("Pre-fetched Fed Funds futures term structure", rate_expectations_block),
                    ("Context-service direct ticker catalyst summary", company_catalysts),
                    ("Context-service sector catalyst summary", sector_catalysts),
                    ("Context-service macro catalyst summary", macro_catalysts),
                    ("Context-service broad market risk summary", broad_risks),
                ]
            )
            + """

Analysis rules:
1. Prioritize instrument-specific catalysts first, then sector catalysts, then macro narratives, then market-wide risks.
2. Clearly separate direct company catalysts from indirect macro commentary.
3. For Korea-listed names, explicitly check whether KRW, BOK policy, exports, semiconductor cycle, China demand, tariffs, or domestic regulation are directly relevant to this ticker.
4. Treat official disclosures and direct company statements as higher-confidence evidence than summary headlines or noisy community interpretation.
5. If one source is sparse or unavailable, say so explicitly instead of filling the gap with generic macro discussion.
6. Treat Fed prediction markets and Fed Funds futures as two separate forward-looking signals. Do not merge them into the news narrative or claim that one is CME FedWatch. A prediction-market probability is valid only at its printed `fetched_at`; the service intentionally withholds today's probability from past-date analyses. The ZQ block is a monthly term structure, not a directly comparable meeting-probability calculation.
"""
            # 국장 전용 규칙 7~11. 미장 경로 출력은 바이트 단위로 기존과 동일해야 하므로
            # `Analysis rules` 리터럴을 여기서 끊고 KR 일 때만 규칙을 끼워 넣는다.
            + (
                """7. The US→KR macro linkage snapshot is not a news summary: it is a date-aligned series plus statistics computed in code. Read the numbers as given and never re-estimate them by eye. Know exactly what it does and does not carry: correlation and beta exist ONLY for the daily pairs printed in the sensitivity table (KOSPI / KOSDAQ / USDKRW / Korea Treasury Bond yields against 10y Treasury, dollar index, VIX, and USDKRW). The policy rate, CPI, core PCE, and the 2s10s curve appear only as levels or window changes for context and carry no correlation or beta — do not ask the block for one. The block carries no foreign-flow, program-trade, or investor-type data at all. Rate betas are quoted per +1.00%p (=100bp) of the driver, which is not a move that happens in one session: before quoting one, rescale it to a realistic daily move (a 10bp day is one tenth of the printed beta) and say which move you rescaled to. Quoting the raw per-100bp figure as if it were a daily impact overstates it roughly tenfold.
8. Reason historically from what the block actually prints. It gives, per pair, the latest rolling-window correlation and beta, the min–max range those rolling values took across the window, and the full-window values. Place the latest reading inside that historical range — high end, low end, or middle — and say what that implies for how strongly the channel is transmitting right now versus its own history. Then read the window-change summary to characterise the direction of the current US regime, and project the likely transmission into the current setup under "Country / macro catalysts". Cite the specific rows, correlations, or betas you relied on. Do not claim a named historical episode or a regime split that the block does not print.
9. Before applying any macro transmission to this name, judge whether the ticker is genuinely exposed to the channel in question (rates, dollar / DXY, volatility, USDKRW). Exporters and semiconductor, auto, shipbuilding, and battery names are typically FX- and dollar-sensitive; domestic-demand, utility, telecom, and regulated names are far less so. If the ticker is not exposed to a channel, say so and drop it rather than pushing an index-level number onto the stock.
10. Respect the statistical limits of the block: correlation is not causation, a beta is a historical average rather than a forecast, and a small sample size (low n) or a short rolling window means low confidence — say so explicitly and widen the range you quote. Never invent a correlation, beta, sensitivity, or lag value that the block does not print.
11. If the US→KR macro linkage snapshot is a placeholder or reports that its data was unavailable, skip the macro-transmission inference entirely and note the gap instead of substituting a generic "US rates up, Korea down" narrative.
12. The domestic media snapshot and the global wire snapshot cover the same company for different audiences and routinely frame the same event in opposite directions — Korean outlets lead with the headline number ("사상 최대 실적"), English wires lead with the number versus consensus ("misses forecasts"). Read both and treat any divergence as a first-class signal rather than a contradiction to resolve: state which side mentioned consensus, guidance, or a miss, and note that foreign institutional flow and the ADR generally trade off the wire framing. Where the two agree, say so — that raises confidence. If either snapshot is a placeholder, say which one is missing instead of generalising from the one you have.
"""
                if market_profile == "kr"
                else ""
            )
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
