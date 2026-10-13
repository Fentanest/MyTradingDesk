from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime_setup import prepare_runtime_execution

from .runtime_prepare_execution_graph_support import (
    FakeGraph,
    FakeStatsHandler,
    FakeTracker,
)
from .runtime_prepare_execution_state_support import (
    make_runtime_prepare_request,
    make_runtime_prepare_run,
)


def test_runtime_setup_prepare_execution_wires_runtime_objects_and_status():
    run = make_runtime_prepare_run()
    status_updates: list[tuple[str, str]] = []

    execution = prepare_runtime_execution(
        run,
        make_runtime_prepare_request(),
        default_config=DEFAULT_CONFIG,
        append_message_fn=lambda *_args: None,
        update_agent_status_fn=lambda _run, agent, status: status_updates.append((agent, status)),
        stats_handler_cls=FakeStatsHandler,
        build_analyst_execution_plan_fn=lambda analysts: {
            "analysts": list(analysts),
        },
        analyst_wall_time_tracker_cls=FakeTracker,
        trading_graph_cls=FakeGraph,
        get_initial_analyst_node_fn=lambda plan: plan["analysts"][0],
    )

    assert execution["config"]["max_debate_rounds"] == 2
    assert isinstance(execution["stats_handler"], FakeStatsHandler)
    assert execution["analyst_execution_plan"]["analysts"] == ["market", "news"]
    assert execution["analyst_wall_time_tracker"].started == ["market"]
    assert execution["graph"].analysts == ["market", "news"]
    assert status_updates == [("market", "in_progress")]
