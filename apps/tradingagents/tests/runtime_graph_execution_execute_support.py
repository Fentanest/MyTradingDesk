from __future__ import annotations

from tradingagents.web.runtime_graph_run import execute_runtime_graph

from .runtime_graph_execution_bundle_support import build_graph_execution_context_bundle
from .runtime_graph_execution_callback_support import build_graph_execution_execute_kwargs
from .runtime_graph_execution_config_support import build_graph_execution_runtime_config
from .runtime_graph_execution_result_support import build_graph_execution_result
from .runtime_graph_execution_state_support import build_graph_execution_state


def execute_graph_run_with_context_bundle():
    state = build_graph_execution_state()
    run = state["run"]
    graph = state["graph"]
    stats_handler = state["stats_handler"]
    context_bundle = build_graph_execution_context_bundle()
    execute_kwargs = build_graph_execution_execute_kwargs(state, context_bundle)

    final_state, fetched_context_bundle = execute_runtime_graph(
        graph,
        run,
        run.request,
        build_graph_execution_runtime_config(),
        resolved_market_profile="us",
        stats_handler=stats_handler,
        wall_time_tracker=object(),
        **execute_kwargs,
    )

    return build_graph_execution_result(
        state,
        final_state,
        fetched_context_bundle,
    )
