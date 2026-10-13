from __future__ import annotations


def build_graph_execution_result(state, final_state, fetched_context_bundle):
    return {
        **state,
        "final_state": final_state,
        "fetched_context_bundle": fetched_context_bundle,
    }
