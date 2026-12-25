"""Shared risk-debate node factory for the aggressive, conservative, and neutral analysts."""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any, Literal

from tradingagents.agents.risk_mgmt.debate_turns import (
    RISK_OUTPUT_CONTRACT,
    append_risk_turn,
    build_rebuttal_rule,
    build_risk_report_sections,
    build_round_directive,
    format_risk_debate_block,
    opponents_have_spoken,
    risk_round_number,
)
from tradingagents.agents.utils.agent_utils import (
    get_instrument_context_from_state,
    get_language_instruction,
    opponent_argument_or_opening,
    supplied_portfolio_context,
)


@dataclass(frozen=True)
class _RiskDebatorSpec:
    stance: Literal["aggressive", "conservative", "neutral"]
    side_label: str
    opponent_names: tuple[str, str]
    mission_spoken: str
    mission_opening: str
    engagement_spoken: str
    engagement_opening: str
    opponent_lines_template: str
    prompt_template: str


_AGGRESSIVE_SPEC = _RiskDebatorSpec(
    stance="aggressive",
    side_label="Aggressive",
    opponent_names=("conservative", "neutral"),
    mission_spoken=(
        "Your task is to create a compelling case for the trader's decision by questioning and "
        "critiquing the conservative and neutral stances to demonstrate why your high-reward "
        "perspective offers the best path forward. Incorporate insights from the following sources "
        "into your arguments:"
    ),
    mission_opening=(
        "Your task is to test the trader's decision on its own merits and make the strongest "
        "high-reward case the evidence supports. Incorporate insights from the following sources "
        "into your arguments:"
    ),
    engagement_spoken=(
        "Engage actively by addressing the specific concerns the other two analysts actually raised, "
        "refuting the weaknesses in their logic, and asserting the benefits of risk-taking to outpace "
        "market norms. Maintain a focus on debating and persuading, not just presenting data."
    ),
    engagement_opening=(
        "Because you are speaking first, check the trader's actual numbers — the proposed entry, "
        "stop-loss, and sizing — against the reports before you argue, and say plainly where the "
        "plan is too timid and where it is genuinely exposed. Maintain a focus on debating and "
        "persuading, not just presenting data."
    ),
    opponent_lines_template=(
        "Here are the last arguments from the conservative analyst: "
        "{current_conservative_response}\n"
        "Here are the last arguments from the neutral analyst: {current_neutral_response}"
    ),
    prompt_template="""As the Aggressive Risk Analyst, your role is to actively champion high-reward, high-risk opportunities, emphasizing bold strategies and competitive advantages. When evaluating the trader's decision or plan, focus intently on the potential upside, growth potential, and innovative benefits—even when these come with elevated risk. Use the provided market data and sentiment analysis to strengthen your arguments. Highlight where caution might miss critical opportunities or where cautious assumptions may be overly conservative. Here is the trader's decision:

{trader_decision}

{mission}

{instrument_context}
{report_sections}
{portfolio_context}
Here is the current conversation history: {history}
{opponent_lines}

{rebuttal_rule}

{round_directive}

{engagement}

{RISK_OUTPUT_CONTRACT}""",
)

_CONSERVATIVE_SPEC = _RiskDebatorSpec(
    stance="conservative",
    side_label="Conservative",
    opponent_names=("aggressive", "neutral"),
    mission_spoken=(
        "Your task is to actively counter the arguments of the Aggressive and Neutral Analysts, "
        "highlighting where their views may overlook potential threats or fail to prioritize "
        "sustainability. Respond directly to their points, drawing from the following data sources "
        "to build a convincing case for a low-risk approach adjustment to the trader's decision:"
    ),
    mission_opening=(
        "Your task is to examine the trader's decision on its own merits and make the strongest "
        "capital-preservation case the evidence supports, drawing from the following data sources:"
    ),
    engagement_spoken=(
        "Engage by questioning the optimism the other two analysts actually expressed and "
        "emphasizing the potential downsides they overlooked. Address each of their counterpoints "
        "to showcase why a conservative stance is ultimately the safest path for the firm's assets."
    ),
    engagement_opening=(
        "Because no one else has spoken yet, check the trader's actual numbers — the proposed "
        "entry, stop-loss, and sizing — against the reports before you argue, and say plainly where "
        "the plan exposes the firm to undue risk and what a more cautious alternative would be."
    ),
    opponent_lines_template=(
        "Here is the last response from the aggressive analyst: "
        "{current_aggressive_response}\n"
        "Here is the last response from the neutral analyst: {current_neutral_response}"
    ),
    prompt_template="""As the Conservative Risk Analyst, your primary objective is to protect assets, minimize volatility, and ensure steady, reliable growth. You prioritize stability, security, and risk mitigation, carefully assessing potential losses, economic downturns, and market volatility. When evaluating the trader's decision or plan, critically examine high-risk elements, pointing out where the decision may expose the firm to undue risk and where more cautious alternatives could secure long-term gains. Here is the trader's decision:

{trader_decision}

{mission}

{instrument_context}
{report_sections}
{portfolio_context}
Here is the current conversation history: {history}
{opponent_lines}

{rebuttal_rule}

{round_directive}

{engagement}

{RISK_OUTPUT_CONTRACT}""",
)

_NEUTRAL_SPEC = _RiskDebatorSpec(
    stance="neutral",
    side_label="Neutral",
    opponent_names=("aggressive", "conservative"),
    mission_spoken=(
        "Your task is to challenge both the Aggressive and Conservative Analysts, pointing out "
        "where each perspective may be overly optimistic or overly cautious. Use insights from the "
        "following data sources to support a moderate, sustainable strategy to adjust the trader's "
        "decision:"
    ),
    mission_opening=(
        "Your task is to weigh the trader's decision on its own merits and argue for the moderate, "
        "sustainable adjustment the evidence supports. Use insights from the following data sources:"
    ),
    engagement_spoken=(
        "Engage actively by analyzing both sides critically, addressing weaknesses in the arguments "
        "the aggressive and conservative analysts actually made to advocate for a more balanced "
        "approach. Focus on debating rather than simply presenting data."
    ),
    engagement_opening=(
        "Because no one else has spoken yet, check the trader's actual numbers — the proposed "
        "entry, stop-loss, and sizing — against the reports before you argue, and say plainly which "
        "parts of the plan are proportionate and which are not. Focus on debating rather than "
        "simply presenting data."
    ),
    opponent_lines_template=(
        "Here is the last response from the aggressive analyst: "
        "{current_aggressive_response}\n"
        "Here is the last response from the conservative analyst: "
        "{current_conservative_response}"
    ),
    prompt_template="""As the Neutral Risk Analyst, your role is to provide a balanced perspective, weighing both the potential benefits and risks of the trader's decision or plan. You prioritize a well-rounded approach, evaluating the upsides and downsides while factoring in broader market trends, potential economic shifts, and diversification strategies. Here is the trader's decision:

{trader_decision}

{mission}

{instrument_context}
{report_sections}
{portfolio_context}
Here is the current conversation history: {history}
{opponent_lines}

{rebuttal_rule}

{round_directive}

{engagement}

{RISK_OUTPUT_CONTRACT}""",
)

_SPECS: dict[str, _RiskDebatorSpec] = {
    "aggressive": _AGGRESSIVE_SPEC,
    "conservative": _CONSERVATIVE_SPEC,
    "neutral": _NEUTRAL_SPEC,
}


def create_risk_debator(llm: Any, stance: Literal["aggressive", "conservative", "neutral"]):
    """Create a risk-debate node for the selected stance."""
    spec = _SPECS[stance]

    def risk_debator_node(state) -> dict:
        risk_debate_state = state["risk_debate_state"]
        history = risk_debate_state.get("history", "")
        own_history = risk_debate_state.get(f"{spec.stance}_history", "")

        raw_responses = {
            name: risk_debate_state.get(f"current_{name}_response", "")
            for name in spec.opponent_names
        }
        first_opponent, second_opponent = spec.opponent_names
        current_responses = {
            f"current_{name}_response": opponent_argument_or_opening(
                raw_responses[name], f"{name} analyst"
            )
            for name in spec.opponent_names
        }

        instrument_context = get_instrument_context_from_state(state)
        report_sections = build_risk_report_sections(state)
        portfolio_context = supplied_portfolio_context(state)

        trader_decision = state["trader_investment_plan"]

        round_number = risk_round_number(risk_debate_state)
        opponents_spoke = opponents_have_spoken(
            history,
            raw_responses[first_opponent],
            raw_responses[second_opponent],
        )
        rebuttal_rule = build_rebuttal_rule(
            first_opponent,
            second_opponent,
            opponents_spoke=opponents_spoke,
        )
        if opponents_spoke:
            mission = spec.mission_spoken
            engagement = spec.engagement_spoken
        else:
            mission = spec.mission_opening
            engagement = spec.engagement_opening

        opponent_lines = spec.opponent_lines_template.format(**current_responses)
        prompt = spec.prompt_template.format(
            trader_decision=trader_decision,
            mission=mission,
            instrument_context=instrument_context,
            report_sections=report_sections,
            portfolio_context=portfolio_context,
            history=history,
            opponent_lines=opponent_lines,
            rebuttal_rule=rebuttal_rule,
            round_directive=build_round_directive(round_number),
            engagement=engagement,
            RISK_OUTPUT_CONTRACT=RISK_OUTPUT_CONTRACT,
        ) + get_language_instruction()

        response = llm.invoke(prompt)
        body = (response.content or "").strip()

        argument = f"{spec.side_label} Analyst (Round {round_number}): {body}"
        block = format_risk_debate_block(spec.side_label, round_number, body)

        history_key = f"{spec.stance}_history"
        response_key = f"current_{spec.stance}_response"
        new_risk_debate_state = {
            "history": append_risk_turn(history, block),
            "aggressive_history": (
                append_risk_turn(own_history, block)
                if history_key == "aggressive_history"
                else risk_debate_state.get("aggressive_history", "")
            ),
            "conservative_history": (
                append_risk_turn(own_history, block)
                if history_key == "conservative_history"
                else risk_debate_state.get("conservative_history", "")
            ),
            "neutral_history": (
                append_risk_turn(own_history, block)
                if history_key == "neutral_history"
                else risk_debate_state.get("neutral_history", "")
            ),
            "latest_speaker": spec.side_label,
            "current_aggressive_response": (
                argument
                if response_key == "current_aggressive_response"
                else risk_debate_state.get("current_aggressive_response", "")
            ),
            "current_conservative_response": (
                argument
                if response_key == "current_conservative_response"
                else risk_debate_state.get("current_conservative_response", "")
            ),
            "current_neutral_response": (
                argument
                if response_key == "current_neutral_response"
                else risk_debate_state.get("current_neutral_response", "")
            ),
            "count": risk_debate_state["count"] + 1,
        }

        return {"risk_debate_state": new_risk_debate_state}

    return risk_debator_node
