from tradingagents.agents.utils.agent_utils import (
    append_markdown_block,
    format_investment_debate_block,
    get_instrument_context_from_state,
    get_language_instruction,
    opponent_argument_or_opening,
    report_or_absent,
)


def create_bear_researcher(llm):
    def bear_node(state) -> dict:
        investment_debate_state = state["investment_debate_state"]
        history = investment_debate_state.get("history", "")
        bear_history = investment_debate_state.get("bear_history", "")
        bull_history = investment_debate_state.get("bull_history", "")

        raw_current_response = investment_debate_state.get("current_response", "")
        current_response = opponent_argument_or_opening(
            raw_current_response, "bull analyst"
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

        # Symmetric to the bull guard: the bear normally answers a bull turn,
        # but a resumed / reordered debate can reach this node with nothing to
        # answer. Never ask for a rebuttal of an argument that does not exist —
        # the model will manufacture one and then argue against its own
        # invention for the rest of the debate.
        bull_has_spoken = bool((bull_history or "").strip()) or bool(
            (raw_current_response or "").strip()
        )
        bear_round_count = investment_debate_state.get("bear_round_count", 0) + 1

        if bull_has_spoken:
            counterpoint_directive = (
                "- Bull Counterpoints: Critically analyze the bull argument with specific data and sound "
                "reasoning, exposing weaknesses or over-optimistic assumptions. Rebut only what the bull "
                "actually wrote in the debate history below — quote or closely paraphrase the sentence you "
                "are answering before you answer it, and never introduce a bull claim yourself in order to "
                "knock it down."
            )
            engagement_directive = (
                "- Engagement: Present your argument in a conversational style, directly engaging with the "
                "bull analyst's points and debating effectively rather than simply listing facts."
            )
            opponent_block = f"Last bull argument: {current_response}"
            closing_directive = (
                f"Use this information to deliver a compelling bear argument, refute the bull's claims, and "
                f"engage in a dynamic debate that demonstrates the risks and weaknesses of investing in the "
                f"{target_label}."
            )
        else:
            counterpoint_directive = (
                "- Opening turn: the bull has not spoken yet, so there is nothing to rebut. Build your own "
                "negative case and write no rebuttal section at all. Do not summarize, characterize, or "
                "invent a bull position — attributing an argument to an analyst who has not spoken is a hard "
                "error, and whatever you put in the bull's mouth becomes the agenda for the entire debate."
            )
            engagement_directive = (
                "- Engagement: Present your argument in a conversational style, making the case itself "
                "persuasive rather than simply listing facts."
            )
            opponent_block = "Last bull argument: (none — the bull has not spoken yet)"
            closing_directive = (
                f"Use this information to open the debate with a compelling bear argument that demonstrates "
                f"the risks and weaknesses of investing in the {target_label}."
            )

        if bear_round_count <= 1:
            round_directive = (
                "Debate round: this is your round 1, the opening case. State your position once, in full."
            )
        else:
            round_directive = (
                f"Debate round: this is your round {bear_round_count}. Every section must either answer a "
                "specific sentence of the bull's latest turn that you have not answered before, or introduce "
                "evidence from the reports above that has not yet appeared in the debate history. Do not "
                "restate a risk, statistic, or argument that already appears under one of your own headings "
                "in the history — if you have nothing new on a point, write one line saying your earlier "
                "position stands and move on."
            )

        prompt = f"""You are a Bear Analyst making the case against investing in the {target_label}. Your goal is to present a well-reasoned argument emphasizing risks, challenges, and negative indicators. Leverage the provided research and data to highlight potential downsides and counter bullish arguments effectively.

Key points to focus on:

- Risks and Challenges: Highlight factors like market saturation, financial instability, or macroeconomic threats that could hinder the stock's performance.
- Competitive Weaknesses: Emphasize vulnerabilities such as weaker market positioning, declining innovation, or threats from competitors.
- Negative Indicators: Use evidence from financial data, market trends, or recent adverse news to support your position.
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
For every major claim, cite the supporting source class inline using labels such as (Market), (Sentiment), (News), (Fundamentals), (Filing), (Transcript), (Orderbook), or (Options). Make the decisive downside catalysts unmistakably clear.
Every figure you use must come from the reports above. You may argue that a reported figure is misleading or backward-looking, but you may not declare it a data error and you may not silently replace it with a number of your own; if you compute your own metric, label it explicitly as your own estimate and state the inputs you used.
""" + get_language_instruction()

        response = llm.invoke(prompt)
        response_content = (response.content or "").strip()
        argument = f"Bear Analyst: {response_content}"
        formatted_argument = format_investment_debate_block(
            "bear",
            bear_round_count,
            response_content,
        )

        new_investment_debate_state = {
            "history": append_markdown_block(history, formatted_argument),
            "bear_history": append_markdown_block(bear_history, formatted_argument),
            "bull_history": investment_debate_state.get("bull_history", ""),
            "current_response": argument,
            "count": investment_debate_state["count"] + 1,
            "bull_round_count": investment_debate_state.get("bull_round_count", 0),
            "bear_round_count": bear_round_count,
        }

        return {"investment_debate_state": new_investment_debate_state}

    return bear_node
