"""Tests for canonical provider-to-env-var resolution."""

from __future__ import annotations

import pytest

from tradingagents.llm_clients.api_key_env import get_api_key_env


@pytest.mark.parametrize(
    "provider,env_var",
    [
        ("openai", "OPENAI_API_KEY"),
        ("anthropic", "ANTHROPIC_API_KEY"),
        ("google", "GOOGLE_API_KEY"),
        ("azure", "AZURE_OPENAI_API_KEY"),
        ("xai", "XAI_API_KEY"),
        ("deepseek", "DEEPSEEK_API_KEY"),
        ("qwen", "DASHSCOPE_API_KEY"),
        ("qwen-cn", "DASHSCOPE_CN_API_KEY"),
        ("glm", "ZHIPU_API_KEY"),
        ("glm-cn", "ZHIPU_CN_API_KEY"),
        ("minimax", "MINIMAX_API_KEY"),
        ("minimax-cn", "MINIMAX_CN_API_KEY"),
        ("openrouter", "OPENROUTER_API_KEY"),
    ],
)
def test_known_providers_resolve(provider, env_var):
    assert get_api_key_env(provider) == env_var
