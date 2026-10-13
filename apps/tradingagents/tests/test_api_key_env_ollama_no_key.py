"""Tests for provider lookups that intentionally have no API key env var."""

from __future__ import annotations

from tradingagents.llm_clients.api_key_env import get_api_key_env


def test_ollama_has_no_key():
    assert get_api_key_env("ollama") is None
