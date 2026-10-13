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
    supplied_portfolio_context,
    opponent_argument_or_opening,
)


def create_neutral_debator(llm):
    def neutral_node(state) -> dict:
        risk_debate_state = state["risk_debate_state"]
        history = risk_debate_state.get("history", "")
        neutral_history = risk_debate_state.get("neutral_history", "")

        raw_aggressive_response = risk_debate_state.get("current_aggressive_response", "")
        raw_conservative_response = risk_debate_state.get("current_conservative_response", "")
        current_aggressive_response = opponent_argument_or_opening(
            raw_aggressive_response, "aggressive analyst"
        )
        current_conservative_response = opponent_argument_or_opening(
            raw_conservative_response, "conservative analyst"
        )

        instrument_context = get_instrument_context_from_state(state)
        report_sections = build_risk_report_sections(state)
        portfolio_context = supplied_portfolio_context(state)

        trader_decision = state["trader_investment_plan"]

        round_number = risk_round_number(risk_debate_state)
        opponents_spoke = opponents_have_spoken(
            history,
            raw_aggressive_response,
            raw_conservative_response,
        )
        rebuttal_rule = build_rebuttal_rule(
            "aggressive",
            "conservative",
            opponents_spoke=opponents_spoke,
        )
        if opponents_spoke:
            mission = (
                "Your task is to challenge both the Aggressive and Conservative Analysts, pointing out "
                "where each perspective may be overly optimistic or overly cautious. Use insights from the "
                "following data sources to support a moderate, sustainable strategy to adjust the trader's "
                "decision:"
            )
            engagement = (
                "Engage actively by analyzing both sides critically, addressing weaknesses in the arguments "
                "the aggressive and conservative analysts actually made to advocate for a more balanced "
                "approach. Focus on debating rather than simply presenting data."
            )
        else:
            mission = (
                "Your task is to weigh the trader's decision on its own merits and argue for the moderate, "
                "sustainable adjustment the evidence supports. Use insights from the following data sources:"
            )
            engagement = (
                "Because no one else has spoken yet, check the trader's actual numbers — the proposed "
                "entry, stop-loss, and sizing — against the reports before you argue, and say plainly which "
                "parts of the plan are proportionate and which are not. Focus on debating rather than "
                "simply presenting data."
            )

        prompt = f"""As the Neutral Risk Analyst, your role is to provide a balanced perspective, weighing both the potential benefits and risks of the trader's decision or plan. You prioritize a well-rounded approach, evaluating the upsides and downsides while factoring in broader market trends, potential economic shifts, and diversification strategies. Here is the trader's decision:

{trader_decision}

{mission}

{instrument_context}
{report_sections}
{portfolio_context}
Here is the current conversation history: {history}
Here is the last response from the aggressive analyst: {current_aggressive_response}
Here is the last response from the conservative analyst: {current_conservative_response}

{rebuttal_rule}

{build_round_directive(round_number)}

{engagement}

{RISK_OUTPUT_CONTRACT}""" + get_language_instruction()

        response = llm.invoke(prompt)
        body = (response.content or "").strip()

        argument = f"Neutral Analyst (Round {round_number}): {body}"
        block = format_risk_debate_block("Neutral", round_number, body)

        new_risk_debate_state = {
            "history": append_risk_turn(history, block),
            "aggressive_history": risk_debate_state.get("aggressive_history", ""),
            "conservative_history": risk_debate_state.get("conservative_history", ""),
            "neutral_history": append_risk_turn(neutral_history, block),
            "latest_speaker": "Neutral",
            "current_aggressive_response": risk_debate_state.get(
                "current_aggressive_response", ""
            ),
            "current_conservative_response": risk_debate_state.get("current_conservative_response", ""),
            "current_neutral_response": argument,
            "count": risk_debate_state["count"] + 1,
        }

        return {"risk_debate_state": new_risk_debate_state}

    return neutral_node
