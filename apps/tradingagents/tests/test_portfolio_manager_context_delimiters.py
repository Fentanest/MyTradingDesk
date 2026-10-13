"""S4-09: the PM's context blocks must not be wrapped in inline bold markers.

``research_plan`` and ``trader_plan`` are multi-line markdown documents that
already start with ``**Recommendation**:`` / ``**Action**:``. Wrapping them in
``**…**`` produced ``****Recommendation**:`` and left a bare ``**`` line
floating between the two documents, and since both used the same delimiter the
PM had no marker for where one document ended and the next began.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.managers.portfolio_manager import create_portfolio_manager

from .execution_agents_prompt_audit_test_support import (
    make_portfolio_manager_state,
    portfolio_manager_llm,
)


def _prompt() -> str:
    captured = {}
    create_portfolio_manager(portfolio_manager_llm(captured))(
        make_portfolio_manager_state()
    )
    return captured["prompt"]


@pytest.mark.unit
def test_no_quadruple_asterisk_markup_is_produced():
    assert "****" not in _prompt()


@pytest.mark.unit
def test_no_line_is_a_bare_bold_delimiter():
    stray = [line for line in _prompt().splitlines() if line.strip() == "**"]

    assert stray == []


@pytest.mark.unit
def test_each_document_gets_its_own_named_delimiter():
    prompt = _prompt()

    assert "<research_plan>" in prompt and "</research_plan>" in prompt
    assert "<trader_proposal>" in prompt and "</trader_proposal>" in prompt
    assert prompt.index("</research_plan>") < prompt.index("<trader_proposal>")
