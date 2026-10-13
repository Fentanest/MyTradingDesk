"""Tests that the Ollama base-url resolver reads the env at call time."""

from __future__ import annotations

from .ollama_base_url_resolver_support import (
    reload_openai_client_module,
    resolved_base_url,
)


def test_resolver_evaluation_is_call_time(monkeypatch):
    """Setting the env AFTER module import must still take effect."""
    monkeypatch.delenv("OLLAMA_BASE_URL", raising=False)
    mod = reload_openai_client_module()
    monkeypatch.setenv("OLLAMA_BASE_URL", "http://late-set:11434/v1")
    assert resolved_base_url(mod, "ollama") == "http://late-set:11434/v1"
