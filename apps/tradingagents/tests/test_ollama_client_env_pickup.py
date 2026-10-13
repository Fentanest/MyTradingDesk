"""Tests for Ollama client env-derived base-url binding."""

from __future__ import annotations

from .ollama_client_env_test_support import reload_openai_client_module


def test_client_get_llm_picks_up_env(monkeypatch):
    monkeypatch.setenv("OLLAMA_BASE_URL", "http://my-ollama:11434/v1")
    mod = reload_openai_client_module()
    client = mod.OpenAIClient(model="llama3.1", provider="ollama")
    llm = client.get_llm()
    assert "my-ollama" in str(llm.openai_api_base)
