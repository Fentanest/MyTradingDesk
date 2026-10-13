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


def create_aggressive_debator(llm):
    def aggressive_node(state) -> dict:
        risk_debate_state = state["risk_debate_state"]
        history = risk_debate_state.get("history", "")
        aggressive_history = risk_debate_state.get("aggressive_history", "")

        raw_conservative_response = risk_debate_state.get("current_conservative_response", "")
        raw_neutral_response = risk_debate_state.get("current_neutral_response", "")
        current_conservative_response = opponent_argument_or_opening(
            raw_conservative_response, "conservative analyst"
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
            raw_conservative_response,
            raw_neutral_response,
        )
        rebuttal_rule = build_rebuttal_rule(
            "conservative",
            "neutral",
            opponents_spoke=opponents_spoke,
        )
        if opponents_spoke:
            mission = (
                "Your task is to create a compelling case for the trader's decision by questioning and "
                "critiquing the conservative and neutral stances to demonstrate why your high-reward "
                "perspective offers the best path forward. Incorporate insights from the following sources "
                "into your arguments:"
            )
            engagement = (
                "Engage actively by addressing the specific concerns the other two analysts actually raised, "
                "refuting the weaknesses in their logic, and asserting the benefits of risk-taking to outpace "
                "market norms. Maintain a focus on debating and persuading, not just presenting data."
            )
        else:
            mission = (
                "Your task is to test the trader's decision on its own merits and make the strongest "
                "high-reward case the evidence supports. Incorporate insights from the following sources "
                "into your arguments:"
            )
            engagement = (
                "Because you are speaking first, check the trader's actual numbers — the proposed entry, "
                "stop-loss, and sizing — against the reports before you argue, and say plainly where the "
                "plan is too timid and where it is genuinely exposed. Maintain a focus on debating and "
                "persuading, not just presenting data."
            )

        prompt = f"""As the Aggressive Risk Analyst, your role is to actively champion high-reward, high-risk opportunities, emphasizing bold strategies and competitive advantages. When evaluating the trader's decision or plan, focus intently on the potential upside, growth potential, and innovative benefits—even when these come with elevated risk. Use the provided market data and sentiment analysis to strengthen your arguments. Highlight where caution might miss critical opportunities or where cautious assumptions may be overly conservative. Here is the trader's decision:

{trader_decision}

{mission}

{instrument_context}
{report_sections}
{portfolio_context}
Here is the current conversation history: {history}
Here are the last arguments from the conservative analyst: {current_conservative_response}
Here are the last arguments from the neutral analyst: {current_neutral_response}

{rebuttal_rule}

{build_round_directive(round_number)}

{engagement}

{RISK_OUTPUT_CONTRACT}""" + get_language_instruction()

        response = llm.invoke(prompt)
        body = (response.content or "").strip()

        argument = f"Aggressive Analyst (Round {round_number}): {body}"
        block = format_risk_debate_block("Aggressive", round_number, body)

        new_risk_debate_state = {
            "history": append_risk_turn(history, block),
            "aggressive_history": append_risk_turn(aggressive_history, block),
            "conservative_history": risk_debate_state.get("conservative_history", ""),
            "neutral_history": risk_debate_state.get("neutral_history", ""),
            "latest_speaker": "Aggressive",
            "current_aggressive_response": argument,
            "current_conservative_response": risk_debate_state.get("current_conservative_response", ""),
            "current_neutral_response": risk_debate_state.get(
                "current_neutral_response", ""
            ),
            "count": risk_debate_state["count"] + 1,
        }

        return {"risk_debate_state": new_risk_debate_state}

    return aggressive_node
