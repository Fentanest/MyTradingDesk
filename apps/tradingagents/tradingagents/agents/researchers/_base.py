"""Shared researcher debate-node factory for the bull and bear researchers."""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Literal

from tradingagents.agents.utils.agent_utils import (
    append_markdown_block,
    format_investment_debate_block,
    get_instrument_context_from_state,
    get_language_instruction,
    opponent_argument_or_opening,
    report_or_absent,
)


@dataclass(frozen=True)
class _ResearcherSpec:
    side: Literal["bull", "bear"]
    side_label: str
    own_history_key: str
    opponent_history_key: str
    own_round_key: str
    opponent_round_key: str
    opponent_label: str
    counterpoint_spoken: str
    counterpoint_opening: str
    engagement_spoken: str
    engagement_opening: str
    opponent_spoken_block: str
    opponent_opening_block: str
    closing_spoken: str
    closing_opening: str
    round_followup: str
    prompt_template: str


_BULL_SPEC = _ResearcherSpec(
    side="bull",
    side_label="Bull",
    own_history_key="bull_history",
    opponent_history_key="bear_history",
    own_round_key="bull_round_count",
    opponent_round_key="bear_round_count",
    opponent_label="bear analyst",
    counterpoint_spoken=(
        "- Bear Counterpoints: Critically analyze the bear argument with specific data and sound "
        "reasoning, addressing concerns thoroughly and showing why the bull perspective holds "
        "stronger merit. Rebut only what the bear actually wrote in the debate history below — "
        "quote or closely paraphrase the sentence you are answering before you answer it, and "
        "never introduce a bear claim yourself in order to knock it down."
    ),
    counterpoint_opening=(
        "- Opening turn: the bear has not spoken yet, so there is nothing to rebut. Build your own "
        "positive case and write no rebuttal section at all. Do not summarize, characterize, or "
        "invent a bear position — attributing an argument to an analyst who has not spoken is a hard "
        "error, and whatever you put in the bear's mouth becomes the agenda for the entire debate."
    ),
    engagement_spoken=(
        "- Engagement: Present your argument in a conversational style, engaging directly with the "
        "bear analyst's points and debating effectively rather than just listing data."
    ),
    engagement_opening=(
        "- Engagement: Present your argument in a conversational style, making the case itself "
        "persuasive rather than just listing data."
    ),
    opponent_spoken_block="Last bear argument: {current_response}",
    opponent_opening_block="Last bear argument: (none — the bear has not spoken yet)",
    closing_spoken=(
        "Use this information to deliver a compelling bull argument, refute the bear's concerns, and "
        "engage in a dynamic debate that demonstrates the strengths of the bull position."
    ),
    closing_opening=(
        "Use this information to open the debate with a compelling bull argument that demonstrates "
        "the strengths of the bull position."
    ),
    round_followup=(
        "Debate round: this is your round {round_count}. Every section must either answer a "
        "specific sentence of the bear's latest turn that you have not answered before, or introduce "
        "evidence from the reports above that has not yet appeared in the debate history. Do not "
        "restate a catalyst, statistic, or argument that already appears under one of your own "
        "headings in the history — if you have nothing new on a point, write one line saying your "
        "earlier position stands and move on."
    ),
    prompt_template="""You are a Bull Analyst advocating for investing in the {target_label}. Your task is to build a strong, evidence-based case emphasizing growth potential, competitive advantages, and positive market indicators. Leverage the provided research and data to address concerns and counter bearish arguments effectively.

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
""",
)

_BEAR_SPEC = _ResearcherSpec(
    side="bear",
    side_label="Bear",
    own_history_key="bear_history",
    opponent_history_key="bull_history",
    own_round_key="bear_round_count",
    opponent_round_key="bull_round_count",
    opponent_label="bull analyst",
    counterpoint_spoken=(
        "- Bull Counterpoints: Critically analyze the bull argument with specific data and sound "
        "reasoning, exposing weaknesses or over-optimistic assumptions. Rebut only what the bull "
        "actually wrote in the debate history below — quote or closely paraphrase the sentence you "
        "are answering before you answer it, and never introduce a bull claim yourself in order to "
        "knock it down."
    ),
    counterpoint_opening=(
        "- Opening turn: the bull has not spoken yet, so there is nothing to rebut. Build your own "
        "negative case and write no rebuttal section at all. Do not summarize, characterize, or "
        "invent a bull position — attributing an argument to an analyst who has not spoken is a hard "
        "error, and whatever you put in the bull's mouth becomes the agenda for the entire debate."
    ),
    engagement_spoken=(
        "- Engagement: Present your argument in a conversational style, directly engaging with the "
        "bull analyst's points and debating effectively rather than simply listing facts."
    ),
    engagement_opening=(
        "- Engagement: Present your argument in a conversational style, making the case itself "
        "persuasive rather than simply listing facts."
    ),
    opponent_spoken_block="Last bull argument: {current_response}",
    opponent_opening_block="Last bull argument: (none — the bull has not spoken yet)",
    closing_spoken=(
        "Use this information to deliver a compelling bear argument, refute the bull's claims, and "
        "engage in a dynamic debate that demonstrates the risks and weaknesses of investing in the "
        "{target_label}."
    ),
    closing_opening=(
        "Use this information to open the debate with a compelling bear argument that demonstrates "
        "the risks and weaknesses of investing in the {target_label}."
    ),
    round_followup=(
        "Debate round: this is your round {round_count}. Every section must either answer a "
        "specific sentence of the bull's latest turn that you have not answered before, or introduce "
        "evidence from the reports above that has not yet appeared in the debate history. Do not "
        "restate a risk, statistic, or argument that already appears under one of your own headings "
        "in the history — if you have nothing new on a point, write one line saying your earlier "
        "position stands and move on."
    ),
    prompt_template="""You are a Bear Analyst making the case against investing in the {target_label}. Your goal is to present a well-reasoned argument emphasizing risks, challenges, and negative indicators. Leverage the provided research and data to highlight potential downsides and counter bullish arguments effectively.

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
""",
)

_SPECS: dict[str, _ResearcherSpec] = {
    "bull": _BULL_SPEC,
    "bear": _BEAR_SPEC,
}


def create_researcher(llm: Any, side: Literal["bull", "bear"]):
    """Create a debate node for the selected researcher side."""
    spec = _SPECS[side]

    def researcher_node(state) -> dict:
        investment_debate_state = state["investment_debate_state"]
        history = investment_debate_state.get("history", "")
        own_history = investment_debate_state.get(spec.own_history_key, "")
        opponent_history = investment_debate_state.get(spec.opponent_history_key, "")

        raw_current_response = investment_debate_state.get("current_response", "")
        current_response = opponent_argument_or_opening(
            raw_current_response, spec.opponent_label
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

        opponent_has_spoken = bool((opponent_history or "").strip()) or bool(
            (raw_current_response or "").strip()
        )
        own_round_count = investment_debate_state.get(spec.own_round_key, 0) + 1
        opponent_round_count = investment_debate_state.get(spec.opponent_round_key, 0)

        if opponent_has_spoken:
            counterpoint_directive = spec.counterpoint_spoken
            engagement_directive = spec.engagement_spoken
            opponent_block = spec.opponent_spoken_block.format(
                current_response=current_response
            )
            closing_directive = spec.closing_spoken.format(target_label=target_label)
        else:
            counterpoint_directive = spec.counterpoint_opening
            engagement_directive = spec.engagement_opening
            opponent_block = spec.opponent_opening_block
            closing_directive = spec.closing_opening.format(target_label=target_label)

        if own_round_count <= 1:
            round_directive = (
                "Debate round: this is your round 1, the opening case. State your position once, in full."
            )
        else:
            round_directive = spec.round_followup.format(round_count=own_round_count)

        prompt = spec.prompt_template.format(
            target_label=target_label,
            counterpoint_directive=counterpoint_directive,
            engagement_directive=engagement_directive,
            instrument_context=instrument_context,
            market_research_report=market_research_report,
            sentiment_report=sentiment_report,
            news_report=news_report,
            fundamentals_label=fundamentals_label,
            fundamentals_report=fundamentals_report,
            history=history,
            opponent_block=opponent_block,
            round_directive=round_directive,
            closing_directive=closing_directive,
        ) + get_language_instruction()

        response = llm.invoke(prompt)
        response_content = (response.content or "").strip()
        argument = f"{spec.side_label} Analyst: {response_content}"
        formatted_argument = format_investment_debate_block(
            spec.side,
            own_round_count,
            response_content,
        )

        if spec.side == "bull":
            bull_round_count = own_round_count
            bear_round_count = opponent_round_count
        else:
            bull_round_count = opponent_round_count
            bear_round_count = own_round_count
        new_investment_debate_state = {
            "history": append_markdown_block(history, formatted_argument),
            spec.own_history_key: append_markdown_block(own_history, formatted_argument),
            spec.opponent_history_key: investment_debate_state.get(
                spec.opponent_history_key, ""
            ),
            "current_response": argument,
            "count": investment_debate_state["count"] + 1,
            "bull_round_count": bull_round_count,
            "bear_round_count": bear_round_count,
        }

        return {"investment_debate_state": new_investment_debate_state}

    return researcher_node
