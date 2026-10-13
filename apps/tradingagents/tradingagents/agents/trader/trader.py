"""Trader: turns the Research Manager's investment plan into a concrete transaction proposal."""

from __future__ import annotations

import functools

from langchain_core.messages import AIMessage

from tradingagents.agents.schemas import TraderProposal, render_trader_proposal
from tradingagents.agents.utils.agent_utils import (
    supplied_portfolio_context,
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


def create_trader(llm):
    structured_llm = bind_structured(llm, TraderProposal, "Trader")

    def trader_node(state, name):
        company_name = state["company_of_interest"]
        instrument_context = get_instrument_context_from_state(state)
        portfolio_context = supplied_portfolio_context(state)
        portfolio_block = f"{portfolio_context}\n" if portfolio_context else ""
        current_price = extract_reference_price_from_market_report(
            state.get("market_report", "")
        )
        unit_guardrail = build_price_unit_guardrail(
            company_name,
            state.get("market_profile"),
            current_price,
        )
        investment_plan = state["investment_plan"]

        # The trader's entry_price / stop_loss are the numbers the execution
        # record and the ENTRY_SIGNAL variable actually carry, so this seat gets
        # the same primary evidence the risk debaters already receive. Without
        # it the trader could only copy whatever level the plan happened to
        # mention: one run exported a stop 4.6x wider than the desk's real
        # first stop because the market report's invalidation table was never
        # visible here.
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

        messages = [
            {
                "role": "system",
                "content": (
                    "You are a trading agent turning the research team's investment plan into one "
                    "executable transaction. Provide a specific recommendation to buy, sell, or hold. "
                    "The analyst reports and the research plan supplied below are your only evidence — "
                    "you have no live market access, so anchor every number you quote in them and treat "
                    "anything they do not state as unknown rather than filling it in."
                    + NO_EXTERNAL_TOOLS
                    + get_language_instruction()
                ),
            },
            {
                "role": "user",
                "content": (
                    f"A team of analysts studied {company_name} and their research manager produced the "
                    f"investment plan below, together with the reports the plan was built from. "
                    f"{instrument_context}\n"
                    f"{analyst_reports}\n"
                    f"{portfolio_block}"
                    f"Proposed Investment Plan: {investment_plan}\n\n"
                    f"Turn this into exactly one transaction: action, entry price, stop-loss, and position "
                    f"sizing. Entry price and stop-loss are mandatory whenever the action is Buy or Sell, "
                    f"and both must be levels the reports or the plan actually state — if a source gives a "
                    f"range, pick one number and say which and why. When the market research report lists "
                    f"more than one invalidation level, set the stop-loss to the level that invalidates the "
                    f"entry you are actually proposing rather than the widest one, and name the level you "
                    f"chose in your reasoning. Where the plan and a report disagree on a level, say which "
                    f"you followed."
                    f"{unit_guardrail}"
                ),
            },
        ]

        trader_plan = invoke_structured_or_freetext(
            structured_llm,
            llm,
            messages,
            render_trader_proposal,
            "Trader",
        )
        trader_plan = sanitize_decision_price_units(
            trader_plan,
            company_name,
            state.get("market_profile"),
            current_price,
        )

        return {
            "messages": [AIMessage(content=trader_plan)],
            "trader_investment_plan": trader_plan,
            "sender": name,
        }

    return functools.partial(trader_node, name="Trader")
