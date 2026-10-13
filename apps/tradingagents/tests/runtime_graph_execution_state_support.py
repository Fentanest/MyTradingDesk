from __future__ import annotations

from .runtime_graph_run_checkpointer_support import FakeCheckpointer
from .runtime_graph_run_memory_support import FakeGraph
from .runtime_graph_run_seed_support import build_analysis_run
from .runtime_graph_run_stats_support import FakeStatsHandler


def build_graph_execution_state():
    return {
        "run": build_analysis_run(),
        "graph": FakeGraph(),
        "stats_handler": FakeStatsHandler(),
        "messages": [],
        "processed_chunks": [],
        "checkpoint_ctx": FakeCheckpointer(),
        "cleared": [],
    }
