from __future__ import annotations


def build_graph_execution_context_bundle():
    return {
        "status": "partial",
        "warnings": ["news stale"],
        "source_status": {"news": "stale", "market": "ok"},
    }
