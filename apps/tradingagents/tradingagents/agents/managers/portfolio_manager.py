"""Portfolio Manager: synthesises the risk-analyst debate into the final decision.

Uses LangChain's ``with_structured_output`` so the LLM produces a typed
``PortfolioDecision`` directly, in a single call.  The result is rendered
back to markdown for storage in ``final_trade_decision`` so memory log,
CLI display, and saved reports continue to consume the same shape they do
today.  When a provider does not expose structured output, the agent falls
back gracefully to free-text generation.
"""

from __future__ import annotations

from tradingagents.agents.schemas import PortfolioDecision, render_pm_decision
from tradingagents.agents.utils.agent_utils import (
    build_price_unit_guardrail,
    extract_reference_price_from_market_report,
    get_instrument_context_from_state,
    supplied_portfolio_context,
    get_language_instruction,
    sanitize_decision_price_units,
)
from tradingagents.agents.utils.structured import (
    NO_EXTERNAL_TOOLS,
    bind_structured,
    invoke_structured_or_freetext,
)


def create_portfolio_manager(llm):
    structured_llm = bind_structured(llm, PortfolioDecision, "Portfolio Manager")

    def portfolio_manager_node(state) -> dict:
        # Reuse the identity-resolved context from run start rather than
        # rebuilding a ticker-only one: the PM writes the final rating, so it is
        # the last place that should be missing the #814 identity anchor.
        instrument_context = get_instrument_context_from_state(state)
        portfolio_context = supplied_portfolio_context(state)
        current_price = extract_reference_price_from_market_report(
            state.get("market_report", "")
        )
        unit_guardrail = build_price_unit_guardrail(
            state["company_of_interest"],
            state.get("market_profile"),
            current_price,
        )

        history = state["risk_debate_state"]["history"]
        risk_debate_state = state["risk_debate_state"]
        research_plan = state["investment_plan"]
        trader_plan = state["trader_investment_plan"]

        past_context = state.get("past_context", "")
        lessons_line = (
            "- Lessons from prior decisions and outcomes — these are your own realised results, not "
            "market data. Name at least one lesson you are applying and how it changes this decision, "
            "or state explicitly that none of them apply to this setup and why.\n"
            f"{past_context}\n"
            if past_context
            else ""
        )

        prompt = f"""As the Portfolio Manager, synthesize the risk analysts' debate and deliver the final trading decision.

{instrument_context}

{portfolio_context}

---

**Rating Scale** (use exactly one):
- **Buy**: Strong conviction to enter or add to position
- **Overweight**: Favorable outlook, gradually increase exposure
- **Hold**: Maintain current position, no action needed
- **Underweight**: Reduce exposure, take partial profits
- **Sell**: Exit position or avoid entry

**Context:**

Research Manager's investment plan:
<research_plan>
{research_plan}
</research_plan>

Trader's transaction proposal:
<trader_proposal>
{trader_plan}
</trader_proposal>
{lessons_line}
**Risk Analysts Debate History:**
{history}

---

Ground every conclusion in specific evidence from the analysts. The risk debate always contains conflicting stances; deciding which is stronger is the job, so conflict alone is not a reason to Hold. Commit to the stronger case, sized by how decisively it wins. Choose Hold only when the evidence is still balanced after that weighing, or too thin to support a call; do not force a direction to appear decisive. Weigh the analysts on their merits, independent of speaking order.

## Output

Write these sections, in this order, starting with the rating on its own line:

- **Rating**: exactly one of Buy / Overweight / Hold / Underweight / Sell
- **Executive Summary**: the call and how to act on it
- **Investment Thesis**: the evidence that decided it, and what would change it

Your final decision must make the following explicit:
1. final rating
2. action now
3. size bias
4. top 3 reasons
5. invalidate / revisit conditions — state them as concrete price, flow, or event levels, and if you use a staged stop, give every stage with its own number
6. price target and time horizon — put a concrete number in `price_target` and a concrete period in `time_horizon`, taken from the research plan or the risk debate. These two fields are the only exit levels the downstream execution record can read, so leaving them empty ships an entry with no exit. If the evidence genuinely supports no upside target, still name the level at which you would trim and put that number in `price_target`.

Reference the strongest evidence inline and explain why this final stance beats the nearest alternative rating instead of defaulting to Hold.{unit_guardrail}{NO_EXTERNAL_TOOLS}{get_language_instruction()}"""

        final_trade_decision = invoke_structured_or_freetext(
            structured_llm,
            llm,
            prompt,
            render_pm_decision,
            "Portfolio Manager",
        )
        final_trade_decision = sanitize_decision_price_units(
            final_trade_decision,
            state["company_of_interest"],
            state.get("market_profile"),
            current_price,
        )

        new_risk_debate_state = {
            "judge_decision": final_trade_decision,
            "history": risk_debate_state["history"],
            "aggressive_history": risk_debate_state["aggressive_history"],
            "conservative_history": risk_debate_state["conservative_history"],
            "neutral_history": risk_debate_state["neutral_history"],
            "latest_speaker": "Judge",
            "current_aggressive_response": risk_debate_state["current_aggressive_response"],
            "current_conservative_response": risk_debate_state["current_conservative_response"],
            "current_neutral_response": risk_debate_state["current_neutral_response"],
            "count": risk_debate_state["count"],
        }

        return {
            "risk_debate_state": new_risk_debate_state,
            "final_trade_decision": final_trade_decision,
        }

    return portfolio_manager_node
