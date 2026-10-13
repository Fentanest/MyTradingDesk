from tradingagents.agents.utils.agent_utils import format_investment_debate_block
from tradingagents.dataflows.config import get_config, set_config


def test_korean_research_debate_headings_include_report_and_rebuttal():
    original = get_config()
    try:
        set_config({"output_language": "Korean"})

        first = format_investment_debate_block("bear", 1, "약세 논리")
        third = format_investment_debate_block("bull", 3, "강세 반박")

        assert first.startswith("### Bear의 1차 보고서\n")
        assert third.startswith("### Bull의 3차 반박\n")
    finally:
        set_config(original)
