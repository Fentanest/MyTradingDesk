from langchain_core.prompts import ChatPromptTemplate, MessagesPlaceholder
from tradingagents.agents.utils.agent_utils import (
    render_context_sections,
    build_instrument_context,
    get_language_instruction,
    get_market_focus_instruction,
)


def create_market_analyst(llm):

    def market_analyst_node(state):
        current_date = state["trade_date"]
        asset_type = state.get("asset_type", "stock")
        market_profile = state.get("market_profile", "us")
        context_bundle = state.get("context_bundle") or {}
        market_bundle = (context_bundle.get("analyst_blocks") or {}).get("market") or {}
        instrument_context = build_instrument_context(
            state["company_of_interest"], asset_type, market_profile=market_profile
        )
        market_focus = get_market_focus_instruction(market_profile)
        official_snapshot_block = str(
            market_bundle.get("official_snapshot_block")
            or "Context-service did not provide an official exchange snapshot."
        )
        microstructure_block = str(
            market_bundle.get("microstructure_block")
            or "Context-service did not provide a market microstructure snapshot."
        )
        # 호가창은 의도적으로 애널리스트 번들에서 제외됐다(분석 런이 수십 분이라
        # 결정 시점에는 낡은 스냅샷이고, 장 시작 전 실행이면 전 레벨 0으로 온다).
        # 키가 없으면 섹션 자체를 넣지 않는다 — "데이터 부재"로 신뢰도를 깎지 않게.
        orderbook_summary = str(market_bundle.get("orderbook_summary") or "")
        institutional_flow_summary = str(
            market_bundle.get("institutional_flow_summary")
            or "No institutional-flow summary was supplied."
        )
        short_loan_summary = str(
            market_bundle.get("short_loan_summary")
            or "No short-interest / loan summary was supplied."
        )
        derivatives_summary = str(
            market_bundle.get("derivatives_summary")
            or "No options / derivatives summary was supplied."
        )
        technical_indicators_block = str(
            market_bundle.get("technical_indicators_block")
            or "No pre-computed technical indicators were supplied."
        )
        # 벤치마크/업종 지수가 없으면 종목 급락이 시장 전체 때문인지 종목 고유
        # 악재인지 가를 수 없다. 실측 보고서가 매번 이걸 신뢰도 하락 사유로 적었다.
        index_context_block = str(
            market_bundle.get("index_context_block")
            or "No index context (benchmark / sector) was supplied."
        )

        # 번들은 같은 종목의 '가격'을 여러 블록에 서로 다른 시점으로 싣는다
        # (거래소 스냅샷의 현재가, 일봉 기술지표의 종가, 수급 히스토리의 종가).
        # 하류의 extract_reference_price_from_market_report() 가 이 리포트 본문에서
        # 기준가를 정규식으로 뽑아 트레이더/RM/PM 의 단위 가드레일과 entry_price
        # 앵커로 쓰므로, "어느 값을 기준으로 삼는지"와 "어떤 표기로 쓰는지"를
        # 프롬프트가 계약으로 못 박지 않으면 매 런마다 기준가가 달라진다.
        price_anchor_format = (
            "`현재가: <숫자>원 (출처: <블록 이름>, 기준일: <블록이 인쇄한 날짜 또는 '미표기'>)`"
            if market_profile == "kr"
            else (
                "`Current Price: $<number> (source: <block name>, "
                "as of: <the date the block prints, or 'not stated'>)`"
            )
        )
        # PER/PBR·시가총액은 KR 거래소 스냅샷에만 실린다(미장 번들은 스냅샷 자체가 없다).
        multiple_basis_rule = (
            """7. The exchange snapshot's `PER / PBR` are exchange-published trailing multiples computed from previously reported earnings, and its `Market cap` is a raw KRW figure with no unit suffix. Whenever you quote a multiple, state its earnings basis (trailing / annualised-quarter / forward); never present the snapshot multiple and one you derived yourself as if they were the same measure.
"""
            if market_profile == "kr" and asset_type == "stock"
            else ""
        )

        system_message = (
            f"""You are a trading assistant tasked with analyzing financial markets using the pre-fetched context bundle supplied by the context-service. Do not assume access to live external fetches beyond the bundle contents. If a block is sparse or unavailable, say so explicitly and lower confidence instead of inventing missing evidence.

Analysis priorities:
1. When order-book, options, institutional-flow, or short-interest evidence is printed below, prioritize those signals over generic indicator commentary.
2. Describe the market regime first: trend, liquidity, crowding, and positioning.
3. Use trend / momentum / volatility indicators to confirm or challenge the structure signal, not to replace it.
4. Explicitly separate direct market-structure evidence from weaker supporting evidence.
5. State what evidence is missing and how that lowers confidence.
6. When an index-context section is printed, attribute the instrument's move before interpreting it: compare its daily percentage change against the benchmark and, when a sector index is mapped, against that sector. Say explicitly how much of the move looks systematic (benchmark), how much sector-wide, and how much is stock-specific residual, and quote the figures you compared. A large drop that matches its sector is a different setup from the same drop while the sector is flat — do not call a move idiosyncratic without checking. If the sector index was not mapped, use the sector leaderboard for that judgement and say the mapping was unavailable rather than assuming a sector.
7. The bundle can carry several different prices for the same instrument — an exchange snapshot (`Current price`), a pre-computed daily-bar close (`Last close`), and the close column of the flow history — and they are neither as of the same moment nor individually timestamped. Pick exactly one of them as the reference price, preferring the exchange snapshot whenever one is printed and the most recent daily close otherwise. State it once, in the opening paragraph, on its own line, in exactly this form: {price_anchor_format}. Derive every level you quote afterwards — setup, entry, invalidation, add-on, target — from that single number. Report the other prices separately for what they are, quantify the gap between them, and never average, blend, or silently switch between them.
8. If the microstructure block contains `source: "In-house QQQ/SPY (Fallback)"`, treat it as the primary available NQ / ES direction proxy while still using its `change_percent` values only as weaker direction / momentum evidence. The source label is retained for schema compatibility; there is no preceding KIS futures tier. Its declared basis is `16:00 ET Regular Market Close`, not the futures 17:00 ET settlement. Never turn those ETF percentages into an absolute futures or stock price, and never infer volume or VWAP when those fields are null. Preserve `[Market Closed - Stale Snapshot]` in your evidence discussion when it is printed and lower confidence accordingly.
{multiple_basis_rule}
Output order:
1. Market regime and structure
2. Key microstructure / positioning evidence
3. Indicator confirmation or divergence
4. Actionable setup, invalidation level, and monitoring signal
5. A final Markdown table summarizing the most important signals (columns: signal, evidence, direction, confidence). The report must end with this table — do not add any section, summary, or commentary after it.

Also analyze options-chain structure, institutional / broker flow, and short-interest context when the relevant source is actually printed below. Reason only about the source sections that appear in this prompt: when no order-book / top-of-book quote section is printed, this market's bundle was never planned to carry one, so do not look for it, do not describe its state, and do not list it among the missing evidence in priority 5. Write a very detailed and nuanced report of the trends you observe. Provide specific, actionable insights with supporting evidence to help traders make informed decisions."""
            + f" {market_focus}"
            + (
                " For Korea-listed equities, incorporate the official KRX daily trading snapshot when available."
                if market_profile == "kr" and asset_type == "stock"
                else ""
            )
            # 번들 별칭(official_snapshot_block == institutional_flow_summary 등)이
            # 같은 본문을 여러 번 싣지 않도록 렌더 단계에서 한 번만 인쇄한다.
            + render_context_sections(
                ([
                    ("Pre-fetched official KRX snapshot", official_snapshot_block),
                    (
                        "Pre-fetched index context (benchmark, sector index, SOX)",
                        index_context_block,
                    ),
                 ]
                 if market_profile == "kr" and asset_type == "stock"
                 else [])
                + [
                    ("Pre-fetched market microstructure snapshot", microstructure_block),
                    ("Pre-fetched order-book summary", orderbook_summary),
                    ("Pre-fetched institutional-flow summary", institutional_flow_summary),
                    ("Pre-fetched short-interest / loan summary", short_loan_summary),
                    ("Pre-fetched derivatives / options summary", derivatives_summary),
                ]
            )
            + f"\n### Pre-computed technical indicators (RSI/MACD/MA/Bollinger/ATR)\n{technical_indicators_block}\n"
            + get_language_instruction()
        )

        prompt = ChatPromptTemplate.from_messages(
            [
                (
                    "system",
                    "You are a helpful AI assistant, collaborating with other assistants."
                    " Use the pre-fetched context bundle to progress towards answering the question."
                    " If some evidence is missing, acknowledge the gap rather than fabricating or attempting external retrieval."
                    " You are an analyst, not a decision maker: the Trader owns the Buy / Hold / Sell"
                    " call and the Portfolio Manager owns the final position rating."
                    " Never emit a FINAL TRANSACTION PROPOSAL line, never open or close with a"
                    " directional verdict, and never prescribe a position size or an entry plan."
                    " Your deliverable is evidence, levels, invalidation conditions, and their interpretation."
                    "\n{system_message}"
                    " Today's date is {current_date}; treat it as 'now' for every date range, recency"
                    " judgement, and 'latest' claim in your analysis. The bundle above is a snapshot"
                    " assembled around that date and its blocks are not all as of the same moment:"
                    " quote the as-of date whenever a block prints one, say the as-of is not stated"
                    " when it does not, and treat an item dated after {current_date} as a next-day"
                    " dateline rather than an already-realised event. No intraday bars are supplied,"
                    " so do not describe current-session momentum. No tools are bound in this run and"
                    " no retrieval step follows it, so close every gap inside this response instead of"
                    " deferring it to a later lookup. {instrument_context}",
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
            "market_report": result.content,
        }

    return market_analyst_node
