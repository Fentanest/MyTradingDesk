"""Phase-3 TradingAgents credential observations use the common DTO."""

from __future__ import annotations

import json

from tradingagents.credential_observability import (
    credential_status,
    record_credential_observation,
)


def test_tradingagents_credential_recorder_is_exact(tmp_path, monkeypatch):
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path))
    monkeypatch.setenv("ALPHA_VANTAGE_API_KEY", "must-not-appear")

    record_credential_observation("alpha-vantage", "business", "success")

    path = tmp_path / "credential-observations.jsonl"
    event = json.loads(path.read_text(encoding="utf-8"))
    assert set(event) == {
        "timestamp",
        "owner",
        "logical_credential",
        "operation_class",
        "success_failure_class",
    }
    assert path.stat().st_mode & 0o777 == 0o640
    encoded = json.dumps(event)
    for forbidden in ("url", "query", "body", "raw_error", "must-not-appear"):
        assert forbidden not in encoded

    alpha = next(
        item
        for item in credential_status()["credentials"]
        if item["id"] == "alpha-vantage"
    )
    assert alpha["configured"] is True
    assert alpha["last_operation_class"] == "business"
    assert alpha["last_result_class"] == "success"
