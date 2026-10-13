from __future__ import annotations

from tradingagents.web.runtime_query_api import build_run_detail_payload

from .runtime_query_new_run_support import build_runtime_query_new_run
from .runtime_query_old_run_support import build_runtime_query_old_run
from .runtime_query_serialize_support import build_runtime_query_serializer


def test_runtime_query_api_resolves_detail_payload_with_logs():
    run_old = build_runtime_query_old_run()
    run_new = build_runtime_query_new_run()
    calls, fake_serialize = build_runtime_query_serializer()

    detail = build_run_detail_payload(
        "run-old",
        {"run-old": run_old, "run-new": run_new},
        ["run-new"],
        serialize_run_fn=fake_serialize,
    )

    assert detail == {
        "run_id": "run-old",
        "include_logs": True,
        "queue": ["run-new"],
    }
    assert calls == [
        ("run-old", True),
    ]
