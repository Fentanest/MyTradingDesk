from tradingagents.agents.utils.agent_utils import format_investment_debate_block
from tradingagents.dataflows.config import get_config, set_config


def test_english_research_debate_headings_are_readable():
    original = get_config()
    try:
        set_config({"output_language": "English"})

        first = format_investment_debate_block("bull", 1, "Initial thesis")
        second = format_investment_debate_block("bear", 2, "Counterargument")

        assert first.startswith("### Bull Round 1 Report\n")
        assert second.startswith("### Bear Round 2 Rebuttal\n")
    finally:
        set_config(original)
