from __future__ import annotations


def test_bm25_not_imported():
    import tradingagents.agents.utils.memory as memory_module

    assert not hasattr(memory_module, "BM25Okapi")
