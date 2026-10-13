from __future__ import annotations

from pathlib import Path
from typing import Any, Callable, Dict, Type

from cli.stats_handler import StatsCallbackHandler
from tradingagents.graph.analyst_execution import (
    AnalystWallTimeTracker,
    build_analyst_execution_plan,
    get_initial_analyst_node,
)
from tradingagents.graph.trading_graph import TradingAgentsGraph
from tradingagents.run_constants import ANALYST_AGENT_NAMES

from .runtime_execution import build_runtime_graph_config


def prepare_runtime_execution(
    run: Any,
    request: Dict[str, Any],
    *,
    default_config: Dict[str, Any],
    append_message_fn: Callable[[Any, str, str], None],
    update_agent_status_fn: Callable[[Any, str, str], None],
    build_runtime_graph_config_fn: Callable[..., Dict[str, Any]] = build_runtime_graph_config,
    stats_handler_cls: Type[Any] = StatsCallbackHandler,
    build_analyst_execution_plan_fn: Callable[..., Any] = build_analyst_execution_plan,
    analyst_wall_time_tracker_cls: Type[Any] = AnalystWallTimeTracker,
    trading_graph_cls: Type[Any] = TradingAgentsGraph,
    get_initial_analyst_node_fn: Callable[[Any], str] = get_initial_analyst_node,
    analyst_agent_names: Dict[str, str] = ANALYST_AGENT_NAMES,
) -> Dict[str, Any]:
    config = build_runtime_graph_config_fn(request, default_config=default_config)
    stats_handler = stats_handler_cls()
    analyst_execution_plan = build_analyst_execution_plan_fn(run.selected_analysts)
    analyst_wall_time_tracker = analyst_wall_time_tracker_cls(analyst_execution_plan)
    graph = trading_graph_cls(
        run.selected_analysts,
        config=config,
        debug=True,
        callbacks=[stats_handler],
    )

    first_analyst = get_initial_analyst_node_fn(analyst_execution_plan)
    update_agent_status_fn(run, first_analyst, "in_progress")
    if run.selected_analysts:
        analyst_wall_time_tracker.mark_started(run.selected_analysts[0])

    selected_analyst_labels = [analyst_agent_names[analyst] for analyst in run.selected_analysts]
    append_message_fn(run, "시스템", f"선택한 티커: {request['ticker']}")
    append_message_fn(run, "시스템", f"감지된 자산 유형: {request['asset_type']}")
    append_message_fn(run, "시스템", f"분석 날짜: {request['analysis_date']}")
    append_message_fn(run, "시스템", f"선택한 분석가: {', '.join(selected_analyst_labels)}")

    return {
        "config": config,
        "stats_handler": stats_handler,
        "analyst_execution_plan": analyst_execution_plan,
        "analyst_wall_time_tracker": analyst_wall_time_tracker,
        "graph": graph,
    }


def ensure_runtime_results_dir(
    run: Any,
    request: Dict[str, Any],
    *,
    results_dir_for_fn: Callable[[Dict[str, Any], str], Path],
) -> Path:
    results_dir = Path(run.result_dir) if run.result_dir else results_dir_for_fn(request, run.run_id)
    results_dir.mkdir(parents=True, exist_ok=True)
    (results_dir / "reports").mkdir(parents=True, exist_ok=True)
    return results_dir
