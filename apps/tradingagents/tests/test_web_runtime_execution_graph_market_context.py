from tradingagents.web.runtime_graph_run import configure_graph_market_context

from .runtime_graph_run_memory_support import FakeGraph
from .runtime_graph_run_seed_support import build_analysis_run


def test_runtime_graph_run_configures_market_context():
    run = build_analysis_run()
    graph = FakeGraph()
    set_config_calls: list[dict] = []

    resolved_market = configure_graph_market_context(
        run,
        run.request,
        {"market_profile": "auto"},
        graph,
        infer_market_profile_fn=lambda ticker, profile: "us",
        set_config_fn=lambda payload: set_config_calls.append(payload),
    )

    assert resolved_market == "us"
    assert run.market_profile == "us"
    assert graph.market_profile == "us"
    assert graph.ticker == "NVDA"
    assert graph.pending_entries == "NVDA"
    assert set_config_calls == [{"market_profile": "us"}]
