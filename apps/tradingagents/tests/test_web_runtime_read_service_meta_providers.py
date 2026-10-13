from __future__ import annotations

from .runtime_read_service_meta_payload_support import build_runtime_meta_payload
from .runtime_read_service_meta_state_support import build_runtime_meta_state


def test_runtime_read_service_builds_provider_meta(monkeypatch):
    meta = build_runtime_meta_payload(*build_runtime_meta_state(monkeypatch, queue_items=["run-1", "run-2"]))

    assert meta["providers"][0]["env_var"] == "OPENAI_API_KEY"
    assert meta["providers"][0]["models"]["quick"] == [{"label": "openai-quick", "value": "quick"}]
    assert meta["env_status"]["OPENAI_API_KEY"] is True
