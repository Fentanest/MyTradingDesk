from __future__ import annotations

from unittest.mock import MagicMock

import pytest

from tradingagents.agents.managers.portfolio_manager import create_portfolio_manager


def test_portfolio_manager_no_memory_param():
    mock_llm = MagicMock()
    create_portfolio_manager(mock_llm)
    with pytest.raises(TypeError):
        create_portfolio_manager(mock_llm, memory=MagicMock())
