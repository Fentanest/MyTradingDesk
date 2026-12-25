"""Conservative risk debator thin wrapper.

The shared risk-debate factory applies get_language_instruction() so the
configured output language reaches every saved report.
"""

from tradingagents.agents.risk_mgmt._base import create_risk_debator


def create_conservative_debator(llm):
    return create_risk_debator(llm, "conservative")
