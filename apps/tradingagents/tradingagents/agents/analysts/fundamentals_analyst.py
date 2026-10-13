from langchain_core.prompts import ChatPromptTemplate, MessagesPlaceholder
from tradingagents.agents.utils.agent_utils import (
    render_context_sections,
    build_instrument_context,
    get_language_instruction,
    get_market_focus_instruction,
)


def create_fundamentals_analyst(llm):
    def fundamentals_analyst_node(state):
        current_date = state["trade_date"]
        market_profile = state.get("market_profile", "us")
        context_bundle = state.get("context_bundle") or {}
        fundamentals_bundle = (context_bundle.get("analyst_blocks") or {}).get("fundamentals") or {}
        instrument_context = build_instrument_context(
            state["company_of_interest"],
            state.get("asset_type", "stock"),
            market_profile=market_profile,
        )
        market_focus = get_market_focus_instruction(market_profile)
        official_company_block = str(
            fundamentals_bundle.get("official_company_block")
            or "Context-service did not provide an official company overview block."
        )
        official_listing_block = str(
            fundamentals_bundle.get("official_listing_block")
            or "Context-service did not provide an official listing metadata block."
        )
        official_financial_statement_block = str(
            fundamentals_bundle.get("official_financial_statement_block")
            or "Context-service did not provide an official financial statement block."
        )
        official_report_body_block = str(
            fundamentals_bundle.get("official_report_body_block")
            or "Context-service did not provide an official filing-body block."
        )
        deep_dive_block = str(
            fundamentals_bundle.get("deep_dive_block")
            or "Context-service did not provide a deep-dive filing / broker / notes block."
        )
        latest_statement_set = str(
            fundamentals_bundle.get("latest_statement_set")
            or "No latest statement-set summary was supplied."
        )
        qoq_changes = str(
            fundamentals_bundle.get("qoq_changes")
            or "No QoQ change summary was supplied."
        )
        yoy_changes = str(
            fundamentals_bundle.get("yoy_changes")
            or "No YoY change summary was supplied."
        )
        note_highlights = str(
            fundamentals_bundle.get("note_highlights")
            or "No filing-note highlight summary was supplied."
        )
        management_commentary = str(
            fundamentals_bundle.get("management_commentary")
            or "No management commentary summary was supplied."
        )
        broker_report_digest = str(
            fundamentals_bundle.get("broker_report_digest")
            or "No broker-report digest was supplied."
        )
        insider_activity_block = str(
            fundamentals_bundle.get("insider_activity_block")
            or "Context-service did not provide Finnhub insider activity."
        )
        alt_data_block = str(
            fundamentals_bundle.get("alt_data_block")
            or "Context-service did not provide Finnhub alternative data."
        )

        system_message = (
            "You are a researcher tasked with analyzing a company's fundamental information using the pre-fetched context-service bundle. Focus on the latest official filing set, the most recent reported quarter, and the change versus the prior quarter and prior-year period. Write a comprehensive report that helps traders understand what changed, why it changed, and what matters most for valuation and risk. If a fundamental block is unavailable, say so clearly and continue from the remaining official evidence."
            + f" {market_focus}"
            + (
                " For Korea-listed equities, explicitly incorporate official OpenDART company-overview data, detailed OpenDART financial statement line items, full filing-note extraction with prioritized paragraphs, periodic-report body excerpts, earnings-commentary fallback material, and official KRX listing metadata when available."
                if market_profile == "kr"
                else " For US-listed equities, explicitly incorporate official SEC XBRL financial statement line items, official SEC filing-body analysis, dedicated 10-K/10-Q note-section extraction, Finnhub insider activity and alternative data, and broker recommendation/earnings-surprise context when available."
            )
            # 번들은 같은 본문을 여러 semantic 키로 노출한다(note_highlights ==
            # official_note_sections_block 등). 키별로 그대로 인쇄하면 같은 본문이
            # 두세 번 실려 예산을 태우고, 모델에게는 독립된 여러 출처로 읽힌다.
            + render_context_sections(
                (
                    [
                        ("Pre-fetched official company overview", official_company_block),
                        ("Pre-fetched official KRX listing metadata", official_listing_block),
                        ("Pre-fetched detailed OpenDART financial statements", official_financial_statement_block),
                        ("Pre-fetched OpenDART periodic-report body excerpts", official_report_body_block),
                    ]
                    if market_profile == "kr"
                    else [
                        ("Pre-fetched official SEC XBRL financial statements", official_financial_statement_block),
                        ("Pre-fetched Finnhub insider transactions and sentiment", insider_activity_block),
                        ("Pre-fetched Finnhub lobbying / government contracts / patents / H-1B / FDA data", alt_data_block),
                    ]
                )
                + [
                    ("Pre-fetched deep-dive filing / broker bundle", deep_dive_block),
                    ("Context-service latest statement-set summary", latest_statement_set),
                    ("Context-service QoQ change summary", qoq_changes),
                    ("Context-service YoY change summary", yoy_changes),
                    ("Context-service note highlights", note_highlights),
                    ("Context-service management commentary", management_commentary),
                    ("Context-service broker-report digest", broker_report_digest),
                ]
            )
            + """

Analysis rules:
1. Compare the latest reported period against both the prior quarter and the prior-year period when the data supports it.
2. Separate hard financial line items from management narrative and broker interpretation.
3. For Korea-listed equities, prioritize DART note topics such as revenue recognition, inventory valuation, capex, debt covenant, related party, litigation / contingency, and tax when they appear.
4. For US-listed equities, explicitly note where SEC XBRL line items, filing-note sections, insider activity, alternative data, and broker commentary align or conflict. Alternative-data coverage is asymmetric by industry; if a category has no rows, report it as absent rather than treating it as adverse evidence.
5. If a source is unavailable, call it out and explain what is still knowable from the remaining official sources.
6. This bundle carries no share price, no market capitalisation, and no exchange-published multiple — only the filings themselves plus, where the listing-metadata block prints them, share counts such as `Listed shares` and `Par value`. So the valuation section must stay price-free: work in per-share amounts derived from the printed share count, in growth and margin terms, and in balance-sheet quality. Never estimate, assume, or recall a market capitalisation or a PER / PBR / EV multiple, and never phrase one as an approximation ("약 …로 추정" / "roughly ~Nx"). Say plainly that price-based multiples cannot be computed here and that the market analyst's exchange snapshot is the only source for them.

Output order:
1. Core number changes
2. Filing-note / accounting observations
3. Management commentary highlights
4. Key risks and weak spots
5. Valuation-relevant implications (price-free, per rule 6)
6. A final Markdown table summarizing metric, change, implication, and source. The report must end with this table — do not add any section, summary, or commentary after it.
"""
            + get_language_instruction()
        )

        prompt = ChatPromptTemplate.from_messages(
            [
                (
                    "system",
                    "You are a helpful AI assistant, collaborating with other assistants."
                    " Use the supplied context bundle to progress towards answering the question."
                    " If a filing, note, alternative-data, or broker block is sparse, state that explicitly instead of attempting outside retrieval."
                    " You are an analyst, not a decision maker: the Trader owns the Buy / Hold / Sell"
                    " call and the Portfolio Manager owns the final position rating."
                    " Never emit a FINAL TRANSACTION PROPOSAL line, never open or close with a"
                    " directional verdict, and never prescribe a position size or an entry plan."
                    " Your deliverable is evidence, reported numbers, and their interpretation."
                    "\n{system_message}"
                    " Today's date is {current_date}; treat it as 'now' for every date range, recency"
                    " judgement, and 'latest' claim in your analysis. The bundle above is a snapshot"
                    " assembled around that date and its blocks are not all as of the same moment:"
                    " filings and vendor blocks are as of their own dates, so quote the as-of"
                    " date whenever a block prints one, say the as-of is not stated when it does not,"
                    " and treat an item dated after {current_date} as a next-day dateline rather than"
                    " an already-realised event. No tools are bound in this run and no retrieval step"
                    " follows it, so close every gap inside this response instead of deferring it to"
                    " a later lookup. {instrument_context}",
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
            "fundamentals_report": result.content,
        }

    return fundamentals_analyst_node
