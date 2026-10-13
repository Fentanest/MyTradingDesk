from __future__ import annotations

import pytest

from .structured_agents_research_manager_test_support import (
    make_research_manager_state,
    structured_research_manager_llm,
)
from tradingagents.agents.managers.research_manager import create_research_manager


@pytest.mark.unit
class TestResearchManagerStructuredPromptScale:
    def test_prompt_uses_5_tier_rating_scale(self):
        captured = {}
        llm = structured_research_manager_llm(captured)
        manager = create_research_manager(llm)
        manager(make_research_manager_state())
        prompt = captured["prompt"]
        for tier in ("Buy", "Overweight", "Hold", "Underweight", "Sell"):
            assert f"**{tier}**" in prompt, f"missing {tier} in prompt"
