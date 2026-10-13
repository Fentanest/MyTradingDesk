"""``invoke_structured_or_freetext`` must fall back when the parser returns None.

A thinking model can answer in plain text, leaving the parser with None. That
must fall back to free text, not crash on ``render(None)`` (#1051).
"""

from unittest.mock import MagicMock

import pytest

from tradingagents.agents.utils.structured import invoke_structured_or_freetext


@pytest.mark.unit
def test_invoke_structured_falls_back_when_result_is_none():
    structured = MagicMock()
    structured.invoke.return_value = None
    plain = MagicMock()
    plain.invoke.return_value = MagicMock(content="FREETEXT")

    out = invoke_structured_or_freetext(
        structured, plain, "prompt", render=lambda result: result.rating, agent_name="t"
    )

    assert out == "FREETEXT"
    plain.invoke.assert_called_once()
