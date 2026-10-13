"""Tests for provider choice coverage in the API-key environment table."""

from __future__ import annotations

from tradingagents.llm_clients.api_key_env import PROVIDER_API_KEY_ENV


def test_every_select_llm_provider_choice_has_an_entry():
    """select_llm_provider() must not present a provider the mapping doesn't know about."""
    expected = {
        "openai",
        "google",
        "anthropic",
        "xai",
        "deepseek",
        "qwen",
        "qwen-cn",
        "glm",
        "glm-cn",
        "minimax",
        "minimax-cn",
        "openrouter",
        "azure",
        "ollama",
    }
    assert expected.issubset(PROVIDER_API_KEY_ENV.keys())
