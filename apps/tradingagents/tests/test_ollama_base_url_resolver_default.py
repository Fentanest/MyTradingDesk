"""Tests for the Ollama base-url default when OLLAMA_BASE_URL is unset."""

from __future__ import annotations

from .ollama_base_url_resolver_support import (
    reload_openai_client_module,
    resolved_base_url,
)


def test_resolver_returns_default_when_env_unset(monkeypatch):
    monkeypatch.delenv("OLLAMA_BASE_URL", raising=False)
    mod = reload_openai_client_module()
    assert resolved_base_url(mod, "ollama") == "http://localhost:11434/v1"
