"""Phase-3 common credential recorder stays exact and secret-free."""

from __future__ import annotations

import json

from service.credential_observability import (
    credential_status,
    record_credential_observation,
)


def test_context_credential_recorder_has_exact_five_fields(tmp_path, monkeypatch):
    monkeypatch.setenv("CONTEXT_SERVICE_DATA_ROOT", str(tmp_path))
    monkeypatch.setenv("SEC_API_USER_AGENT", "ops@example.invalid")

    record_credential_observation("sec-client-identity", "business", "success")

    path = tmp_path / "diagnostics" / "credential-observations.jsonl"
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
    for forbidden in ("url", "query", "body", "raw_error", "ops@example.invalid"):
        assert forbidden not in encoded

    sec = next(
        item
        for item in credential_status()["credentials"]
        if item["id"] == "sec-client-identity"
    )
    assert sec["credential_kind"] == "client_identity"
    assert sec["configured"] is True
    assert sec["last_result_class"] == "success"
