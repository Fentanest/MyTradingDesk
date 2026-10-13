"""Research Manager: turns the bull/bear debate into a structured investment plan for the trader."""

from __future__ import annotations

from tradingagents.agents.schemas import ResearchPlan, render_research_plan
from tradingagents.agents.utils.agent_utils import (
    build_price_unit_guardrail,
    extract_reference_price_from_market_report,
    get_instrument_context_from_state,
    get_language_instruction,
    render_context_sections,
    sanitize_decision_price_units,
)
from tradingagents.agents.utils.structured import (
    NO_EXTERNAL_TOOLS,
    bind_structured,
    invoke_structured_or_freetext,
)


def create_research_manager(llm):
    structured_llm = bind_structured(llm, ResearchPlan, "Research Manager")

    def research_manager_node(state) -> dict:
        # Use the identity-resolved context computed once at run start, exactly
        # like the researchers and risk debaters do. Rebuilding it here without
        # ``identity`` dropped the #814 anchor from the three agents that write
        # executable orders.
        instrument_context = get_instrument_context_from_state(state)
        current_price = extract_reference_price_from_market_report(
            state.get("market_report", "")
        )
        unit_guardrail = build_price_unit_guardrail(
            state["company_of_interest"],
            state.get("market_profile"),
            current_price,
        )
        history = state["investment_debate_state"].get("history", "")

        investment_debate_state = state["investment_debate_state"]

        # The debaters argue *from* these four reports, so judging the debate
        # without them means the most rhetorically confident number wins:
        # a bull-derived annualised PER beat the exchange-reported PER, and two
        # distinct support levels were merged into one stop. Rendered through
        # ``render_context_sections`` so a body that several reports carry
        # verbatim is printed once instead of reading as corroboration.
        analyst_reports = render_context_sections(
            [
                ("Market research report", state.get("market_report", "")),
                (
                    "Multi-source sentiment report (official disclosures, domestic media, "
                    "broker notes and retail boards — not social media only)",
                    state.get("sentiment_report", ""),
                ),
                (
                    "News and catalyst report (ticker catalysts first, then sector, then macro)",
                    state.get("news_report", ""),
                ),
                ("Company fundamentals report", state.get("fundamentals_report", "")),
            ]
        )

        past_context = state.get("past_context", "")
        lessons_block = (
            "**Prior decisions and outcomes for this desk:**\n"
            "Treat these as evidence about your own failure modes, not as market data. Name at least one "
            "lesson you are applying and how it changes this plan, or say explicitly that none of them "
            f"apply to this setup and why.\n{past_context}\n\n---\n\n"
            if past_context
            else ""
        )

        prompt = f"""As the Research Manager and debate facilitator, your role is to critically evaluate this round of debate and deliver a clear, actionable investment plan for the trader.

{instrument_context}

---

**Rating Scale** (use exactly one):
- **Buy**: Strong conviction in the bull thesis; recommend taking or growing the position
- **Overweight**: Constructive view; recommend gradually increasing exposure
- **Hold**: Balanced view; recommend maintaining the current position
- **Underweight**: Cautious view; recommend trimming exposure
- **Sell**: Strong conviction in the bear thesis; recommend exiting or avoiding the position

The debate always contains conflicting arguments; deciding which side is stronger is the job, so conflict alone is not a reason to Hold. Commit to the side with the stronger case, sized by how decisively it wins. Choose Hold only when the evidence is still balanced after that weighing, or too thin to support a call; do not manufacture a direction to appear decisive. Weigh the bull and bear cases on their merits, independent of which side spoke first or last.

---

**Analyst Reports — the source of record:**
The bull and the bear argued from these reports. Every figure either side quoted must be checked against them; a number you cannot find here is a debater's own derivation, not evidence, and must be labelled as such.
{analyst_reports}

---

{lessons_block}**Debate History:**
{history}

---

Before you decide, adjudicate every quantity the two sides quoted differently or that a debater derived rather than took from a report. For each contested figure, state (a) the value the analyst reports above actually contain, (b) whether either side's recalculation is legitimate, and (c) which value you are adopting and why. A figure that one debater derived and the other explicitly challenged may not become your decisive factor until you have ruled on that challenge, and a number that appears only inside the debate is never "sourced".

Take every price level you put in the plan from the market research report, and keep distinct levels distinct: a Bollinger lower band, a moving average, and a swing low are separate levels even when they sit close together, so quote each with its own value and its own name instead of merging them into one stop.

Your output must make the following explicit:
1. the recommendation itself, exactly one of Buy / Overweight / Hold / Underweight / Sell
2. strongest bull reason
3. strongest bear reason
4. decisive factor
5. why the chosen rating beats the adjacent alternative (for example, why Buy instead of Overweight, or why Underweight instead of Hold)
6. strategic actions — the concrete action-now step, the sizing bias consistent with the rating, and the price levels the trader executes against, each level named and attributed to the report it came from. Keep the invalidate / revisit conditions OUT of this item; they have their own field.
7. invalidate / revisit conditions — the specific triggers, stated only here and not repeated inside the strategic actions
8. your ruling on each contested figure: which value you used and why
""" + unit_guardrail + NO_EXTERNAL_TOOLS + get_language_instruction()

        investment_plan = invoke_structured_or_freetext(
            structured_llm,
            llm,
            prompt,
            render_research_plan,
            "Research Manager",
        )
        investment_plan = sanitize_decision_price_units(
            investment_plan,
            state["company_of_interest"],
            state.get("market_profile"),
            current_price,
        )

        new_investment_debate_state = {
            "judge_decision": investment_plan,
            "history": investment_debate_state.get("history", ""),
            "bear_history": investment_debate_state.get("bear_history", ""),
            "bull_history": investment_debate_state.get("bull_history", ""),
            "current_response": investment_plan,
            "count": investment_debate_state["count"],
            "bull_round_count": investment_debate_state.get("bull_round_count", 0),
            "bear_round_count": investment_debate_state.get("bear_round_count", 0),
        }

        return {
            "investment_debate_state": new_investment_debate_state,
            "investment_plan": investment_plan,
        }

    return research_manager_node
