"""Bull researcher thin wrapper.

The shared factory applies the configured output language through
get_language_instruction() and keeps the researcher prompt contract,
including the requirement to cite the supporting source class inline and to
make the decisive upside catalysts unmistakably clear.
"""

from tradingagents.agents.researchers._base import create_researcher


def create_bull_researcher(llm):
    return create_researcher(llm, "bull")
