from __future__ import annotations

from tradingagents.web.runtime_query_api import resolve_optional_run_value

from .runtime_query_new_run_support import build_runtime_query_new_run


def test_runtime_query_api_resolves_optional_run_values():
    run_new = build_runtime_query_new_run()

    assert resolve_optional_run_value(
        "run-new",
        {"run-new": run_new},
        resolver_fn=lambda run: run.ticker,
    ) == "NVDA"
    assert resolve_optional_run_value(
        "missing",
        {"run-new": run_new},
        resolver_fn=lambda run: run.ticker,
    ) is None
