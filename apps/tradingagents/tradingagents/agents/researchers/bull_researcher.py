from tradingagents.agents.utils.agent_utils import (
    append_markdown_block,
    format_investment_debate_block,
    get_instrument_context_from_state,
    get_language_instruction,
    opponent_argument_or_opening,
    report_or_absent,
)


def create_bull_researcher(llm):
    def bull_node(state) -> dict:
        investment_debate_state = state["investment_debate_state"]
        history = investment_debate_state.get("history", "")
        bull_history = investment_debate_state.get("bull_history", "")
        bear_history = investment_debate_state.get("bear_history", "")

        raw_current_response = investment_debate_state.get("current_response", "")
        current_response = opponent_argument_or_opening(
            raw_current_response, "bear analyst"
        )
        market_research_report = report_or_absent(state["market_report"], "market")
        sentiment_report = report_or_absent(state["sentiment_report"], "sentiment")
        news_report = report_or_absent(state["news_report"], "news")
        fundamentals_report = report_or_absent(state["fundamentals_report"], "fundamentals")
        instrument_context = get_instrument_context_from_state(state)
        asset_type = state.get("asset_type", "stock")
        target_label = "stock" if asset_type == "stock" else "asset"
        fundamentals_label = (
            "Company fundamentals report"
            if asset_type == "stock"
            else "Asset fundamentals report (may be unavailable for crypto)"
        )

        # The bull opens the research debate (graph/setup.py wires
        # ``Bull Researcher`` first and propagation seeds every debate field
        # with ""), so on round 1 there is literally no bear argument to
        # answer. Asking for one anyway made the model invent a bear position
        # and "refute" it, and the invented frame then set the agenda for the
        # whole debate. Branch the instructions on what the state actually
        # holds instead of hoping the model notices the empty string.
        bear_has_spoken = bool((bear_history or "").strip()) or bool(
            (raw_current_response or "").strip()
        )
        # Computed before the prompt (not after the call) so the model can be
        # told which round it is speaking in.
        bull_round_count = investment_debate_state.get("bull_round_count", 0) + 1

        if bear_has_spoken:
            counterpoint_directive = (
                "- Bear Counterpoints: Critically analyze the bear argument with specific data and sound "
                "reasoning, addressing concerns thoroughly and showing why the bull perspective holds "
                "stronger merit. Rebut only what the bear actually wrote in the debate history below — "
                "quote or closely paraphrase the sentence you are answering before you answer it, and "
                "never introduce a bear claim yourself in order to knock it down."
            )
            engagement_directive = (
                "- Engagement: Present your argument in a conversational style, engaging directly with the "
                "bear analyst's points and debating effectively rather than just listing data."
            )
            opponent_block = f"Last bear argument: {current_response}"
            closing_directive = (
                "Use this information to deliver a compelling bull argument, refute the bear's concerns, and "
                "engage in a dynamic debate that demonstrates the strengths of the bull position."
            )
        else:
            counterpoint_directive = (
                "- Opening turn: the bear has not spoken yet, so there is nothing to rebut. Build your own "
                "positive case and write no rebuttal section at all. Do not summarize, characterize, or "
                "invent a bear position — attributing an argument to an analyst who has not spoken is a hard "
                "error, and whatever you put in the bear's mouth becomes the agenda for the entire debate."
            )
            engagement_directive = (
                "- Engagement: Present your argument in a conversational style, making the case itself "
                "persuasive rather than just listing data."
            )
            opponent_block = "Last bear argument: (none — the bear has not spoken yet)"
            closing_directive = (
                "Use this information to open the debate with a compelling bull argument that demonstrates "
                "the strengths of the bull position."
            )

        if bull_round_count <= 1:
            round_directive = (
                "Debate round: this is your round 1, the opening case. State your position once, in full."
            )
        else:
            round_directive = (
                f"Debate round: this is your round {bull_round_count}. Every section must either answer a "
                "specific sentence of the bear's latest turn that you have not answered before, or introduce "
                "evidence from the reports above that has not yet appeared in the debate history. Do not "
                "restate a catalyst, statistic, or argument that already appears under one of your own "
                "headings in the history — if you have nothing new on a point, write one line saying your "
                "earlier position stands and move on."
            )

        prompt = f"""You are a Bull Analyst advocating for investing in the {target_label}. Your task is to build a strong, evidence-based case emphasizing growth potential, competitive advantages, and positive market indicators. Leverage the provided research and data to address concerns and counter bearish arguments effectively.

Key points to focus on:
- Growth Potential: Highlight the company's market opportunities, revenue projections, and scalability.
- Competitive Advantages: Emphasize factors like unique products, strong branding, or dominant market positioning.
- Positive Indicators: Use financial health, industry trends, and recent positive news as evidence.
{counterpoint_directive}
{engagement_directive}

Resources available:
{instrument_context}
Market research report: {market_research_report}
Multi-source sentiment report (official disclosures, domestic media, broker notes and retail boards — not social media only): {sentiment_report}
News and catalyst report (ticker catalysts first, then sector, then macro): {news_report}
{fundamentals_label}: {fundamentals_report}
Conversation history of the debate: {history}
{opponent_block}
{round_directive}
{closing_directive}
For every major claim, cite the supporting source class inline using labels such as (Market), (Sentiment), (News), (Fundamentals), (Filing), (Transcript), (Orderbook), or (Options). Make the decisive upside catalysts unmistakably clear.
Every figure you use must come from the reports above. You may argue that a reported figure is misleading or backward-looking, but you may not declare it a data error and you may not silently replace it with a number of your own; if you compute your own metric, label it explicitly as your own estimate and state the inputs you used.
""" + get_language_instruction()

        response = llm.invoke(prompt)
        response_content = (response.content or "").strip()
        argument = f"Bull Analyst: {response_content}"
        formatted_argument = format_investment_debate_block(
            "bull",
            bull_round_count,
            response_content,
        )

        new_investment_debate_state = {
            "history": append_markdown_block(history, formatted_argument),
            "bull_history": append_markdown_block(bull_history, formatted_argument),
            "bear_history": investment_debate_state.get("bear_history", ""),
            "current_response": argument,
            "count": investment_debate_state["count"] + 1,
            "bull_round_count": bull_round_count,
            "bear_round_count": investment_debate_state.get("bear_round_count", 0),
        }

        return {"investment_debate_state": new_investment_debate_state}

    return bull_node
