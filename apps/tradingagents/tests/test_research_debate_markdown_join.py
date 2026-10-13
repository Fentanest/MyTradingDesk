from tradingagents.agents.utils.agent_utils import append_markdown_block


def test_append_markdown_block_separates_sections_cleanly():
    combined = append_markdown_block(
        "### Bear의 1차 보고서\n첫 주장",
        "### Bull의 1차 보고서\n첫 반응",
    )

    assert combined == "### Bear의 1차 보고서\n첫 주장\n\n### Bull의 1차 보고서\n첫 반응"
