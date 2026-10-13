from __future__ import annotations

from tradingagents.web.runtime_query_api import build_run_list_payloads

from .runtime_query_new_run_support import build_runtime_query_new_run
from .runtime_query_old_run_support import build_runtime_query_old_run
def test_runtime_query_api_orders_run_list_payloads():
    run_old = build_runtime_query_old_run()
    run_new = build_runtime_query_new_run()
    calls = []

    def fake_serialize_summary(run, queue_snapshot):
        calls.append(run.run_id)
        return {"run_id": run.run_id, "queue": list(queue_snapshot)}

    listed = build_run_list_payloads(
        [run_old, run_new],
        ["run-new"],
        serialize_run_summary_fn=fake_serialize_summary,
    )

    assert [item["run_id"] for item in listed] == ["run-new", "run-old"]
    assert calls == ["run-new", "run-old"]
