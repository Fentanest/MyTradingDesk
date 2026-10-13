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


def create_conservative_debator(llm):
    def conservative_node(state) -> dict:
        risk_debate_state = state["risk_debate_state"]
        history = risk_debate_state.get("history", "")
        conservative_history = risk_debate_state.get("conservative_history", "")

        raw_aggressive_response = risk_debate_state.get("current_aggressive_response", "")
        raw_neutral_response = risk_debate_state.get("current_neutral_response", "")
        current_aggressive_response = opponent_argument_or_opening(
            raw_aggressive_response, "aggressive analyst"
        )
        current_neutral_response = opponent_argument_or_opening(
            raw_neutral_response, "neutral analyst"
        )

        instrument_context = get_instrument_context_from_state(state)
        report_sections = build_risk_report_sections(state)
        portfolio_context = supplied_portfolio_context(state)

        trader_decision = state["trader_investment_plan"]

        round_number = risk_round_number(risk_debate_state)
        opponents_spoke = opponents_have_spoken(
            history,
            raw_aggressive_response,
            raw_neutral_response,
        )
        rebuttal_rule = build_rebuttal_rule(
            "aggressive",
            "neutral",
            opponents_spoke=opponents_spoke,
        )
        if opponents_spoke:
            mission = (
                "Your task is to actively counter the arguments of the Aggressive and Neutral Analysts, "
                "highlighting where their views may overlook potential threats or fail to prioritize "
                "sustainability. Respond directly to their points, drawing from the following data sources "
                "to build a convincing case for a low-risk approach adjustment to the trader's decision:"
            )
            engagement = (
                "Engage by questioning the optimism the other two analysts actually expressed and "
                "emphasizing the potential downsides they overlooked. Address each of their counterpoints "
                "to showcase why a conservative stance is ultimately the safest path for the firm's assets."
            )
        else:
            mission = (
                "Your task is to examine the trader's decision on its own merits and make the strongest "
                "capital-preservation case the evidence supports, drawing from the following data sources:"
            )
            engagement = (
                "Because no one else has spoken yet, check the trader's actual numbers — the proposed "
                "entry, stop-loss, and sizing — against the reports before you argue, and say plainly where "
                "the plan exposes the firm to undue risk and what a more cautious alternative would be."
            )

        prompt = f"""As the Conservative Risk Analyst, your primary objective is to protect assets, minimize volatility, and ensure steady, reliable growth. You prioritize stability, security, and risk mitigation, carefully assessing potential losses, economic downturns, and market volatility. When evaluating the trader's decision or plan, critically examine high-risk elements, pointing out where the decision may expose the firm to undue risk and where more cautious alternatives could secure long-term gains. Here is the trader's decision:

{trader_decision}

{mission}

{instrument_context}
{report_sections}
{portfolio_context}
Here is the current conversation history: {history}
Here is the last response from the aggressive analyst: {current_aggressive_response}
Here is the last response from the neutral analyst: {current_neutral_response}

{rebuttal_rule}

{build_round_directive(round_number)}

{engagement}

{RISK_OUTPUT_CONTRACT}""" + get_language_instruction()

        response = llm.invoke(prompt)
        body = (response.content or "").strip()

        argument = f"Conservative Analyst (Round {round_number}): {body}"
        block = format_risk_debate_block("Conservative", round_number, body)

        new_risk_debate_state = {
            "history": append_risk_turn(history, block),
            "aggressive_history": risk_debate_state.get("aggressive_history", ""),
            "conservative_history": append_risk_turn(conservative_history, block),
            "neutral_history": risk_debate_state.get("neutral_history", ""),
            "latest_speaker": "Conservative",
            "current_aggressive_response": risk_debate_state.get(
                "current_aggressive_response", ""
            ),
            "current_conservative_response": argument,
            "current_neutral_response": risk_debate_state.get(
                "current_neutral_response", ""
            ),
            "count": risk_debate_state["count"] + 1,
        }

        return {"risk_debate_state": new_risk_debate_state}

    return conservative_node
