from __future__ import annotations

from langgraph.graph import END, StateGraph

from .checkpoint_resume_state_support import SimpleState


def build_graph(crash_flag: dict[str, bool]) -> StateGraph:
    def node_a(state: SimpleState) -> dict:
        return {"count": state["count"] + 1}

    def node_b(state: SimpleState) -> dict:
        if crash_flag["enabled"]:
            raise RuntimeError("simulated mid-analysis crash")
        return {"count": state["count"] + 10}

    builder = StateGraph(SimpleState)
    builder.add_node("analyst", node_a)
    builder.add_node("trader", node_b)
    builder.set_entry_point("analyst")
    builder.add_edge("analyst", "trader")
    builder.add_edge("trader", END)
    return builder
