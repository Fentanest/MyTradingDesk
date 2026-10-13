"""Tests that OLLAMA_BASE_URL does not leak into other providers."""

from __future__ import annotations

from .ollama_base_url_resolver_support import (
    reload_openai_client_module,
    resolved_base_url,
)


def test_resolver_does_not_affect_other_providers(monkeypatch):
    """OLLAMA_BASE_URL should NOT leak into xai/deepseek/etc."""
    monkeypatch.setenv("OLLAMA_BASE_URL", "http://elsewhere/v1")
    mod = reload_openai_client_module()
    assert resolved_base_url(mod, "xai") == "https://api.x.ai/v1"
    assert resolved_base_url(mod, "deepseek") == "https://api.deepseek.com"
