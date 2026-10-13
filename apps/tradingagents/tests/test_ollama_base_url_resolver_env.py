"""Tests for the Ollama base-url resolver reading OLLAMA_BASE_URL."""

from __future__ import annotations

from .ollama_base_url_resolver_support import (
    reload_openai_client_module,
    resolved_base_url,
)


def test_resolver_returns_env_when_set(monkeypatch):
    monkeypatch.setenv("OLLAMA_BASE_URL", "http://remote-ollama:11434/v1")
    mod = reload_openai_client_module()
    assert resolved_base_url(mod, "ollama") == "http://remote-ollama:11434/v1"
