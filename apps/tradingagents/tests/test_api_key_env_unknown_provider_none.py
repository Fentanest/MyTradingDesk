"""Tests for unknown-provider API key env lookups."""

from __future__ import annotations

from tradingagents.llm_clients.api_key_env import get_api_key_env


def test_unknown_provider_returns_none():
    assert get_api_key_env("not-a-real-provider") is None
