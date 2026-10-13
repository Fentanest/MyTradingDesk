"""Tests for Ollama client explicit base-url override behavior."""

from __future__ import annotations

from .ollama_client_env_test_support import reload_openai_client_module


def test_explicit_base_url_overrides_env(monkeypatch):
    monkeypatch.setenv("OLLAMA_BASE_URL", "http://env-set:11434/v1")
    mod = reload_openai_client_module()
    client = mod.OpenAIClient(
        model="llama3.1",
        provider="ollama",
        base_url="http://explicit:11434/v1",
    )
    llm = client.get_llm()
    assert "explicit" in str(llm.openai_api_base)
    assert "env-set" not in str(llm.openai_api_base)
