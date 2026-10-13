from __future__ import annotations

import tradingagents.web.runtime_run_service as runtime_run_service_module


def install_runtime_run_graph_execution_fake(monkeypatch, captured):
    def fake_execute_runtime_graph(*args, **kwargs):
        captured["graph_run_append_message_fn"] = kwargs["append_message_fn"]
        captured["graph_run_process_chunk_fn"] = kwargs["process_chunk_fn"]
        return (
            {
                "market_report": "# Market\nbody",
                "final_trade_decision": "# Final\nBUY",
            },
            {"status": "ok"},
        )

    monkeypatch.setattr(
        runtime_run_service_module,
        "execute_runtime_graph",
        fake_execute_runtime_graph,
    )
