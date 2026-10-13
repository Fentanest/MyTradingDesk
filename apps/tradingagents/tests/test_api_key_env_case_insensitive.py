"""Tests for case-insensitive provider lookup semantics."""

from __future__ import annotations

from tradingagents.llm_clients.api_key_env import get_api_key_env


def test_case_insensitive_lookup():
    assert get_api_key_env("OpenAI") == "OPENAI_API_KEY"
    assert get_api_key_env("QWEN-CN") == "DASHSCOPE_CN_API_KEY"
