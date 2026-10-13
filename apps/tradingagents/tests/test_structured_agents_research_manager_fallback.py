from __future__ import annotations

from unittest.mock import MagicMock

import pytest

from .structured_agents_research_manager_test_support import make_research_manager_state
from tradingagents.agents.managers.research_manager import create_research_manager


@pytest.mark.unit
def test_falls_back_to_freetext_when_structured_unavailable():
    plain_response = "**Recommendation**: Sell\n\n**Rationale**: ...\n\n**Strategic Actions**: ..."
    llm = MagicMock()
    llm.with_structured_output.side_effect = NotImplementedError("provider unsupported")
    llm.invoke.return_value = MagicMock(content=plain_response)
    manager = create_research_manager(llm)
    result = manager(make_research_manager_state())
    assert result["investment_plan"] == plain_response
