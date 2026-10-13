"""The run collection is compact even when one detail contains huge reports."""

from __future__ import annotations

import json

from .runtime_run_serialization_manager_support import (
    build_runtime_run_serialization_manager,
)
from .runtime_run_serialization_registration_support import (
    build_registered_run_serialization_payloads,
)
from .runtime_run_serialization_run_support import build_runtime_serialized_run


def test_run_list_serialization_excludes_detail_content_and_markdown_rendering(
    tmp_path,
    monkeypatch,
):
    manager = build_runtime_run_serialization_manager(tmp_path, monkeypatch)
    run = build_runtime_serialized_run()
    marker = "DETAIL-CONTENT-" + ("x" * 1_000_000)
    run.current_report_markdown = marker
    run.final_decision_markdown = marker
    run.report_sections = {"final_trade_decision": marker}
    run.agent_reports = {"portfolio_manager": marker}

    markdown_calls = []
    monkeypatch.setattr(
        "tradingagents.web.runtime_serialization.markdown",
        lambda value, **_kwargs: markdown_calls.append(value) or "<p>rendered</p>",
    )

    listed, detail = build_registered_run_serialization_payloads(manager, run)
    encoded_list = json.dumps(listed, ensure_ascii=False).encode("utf-8")

    assert set(listed) == {
        "run_id",
        "status",
        "created_at",
        "started_at",
        "completed_at",
        "ticker",
        "analysis_date",
        "asset_type",
        "market_profile",
        "selected_analysts",
        "agent_status",
        "stats",
        "current_report_section",
        "queue_position",
    }
    assert len(encoded_list) < 4_096
    assert b"DETAIL-CONTENT" not in encoded_list
    assert detail["current_report_markdown"] == marker
    assert detail["report_sections"]["final_trade_decision"]["markdown"] == marker
    assert len(markdown_calls) >= 4
