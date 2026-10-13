from __future__ import annotations


def test_financial_situation_memory_removed():
    import tradingagents.agents.utils.memory as memory_module

    assert not hasattr(memory_module, "FinancialSituationMemory")
