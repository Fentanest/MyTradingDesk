"""Tests for string-valued TRADINGAGENTS_* env overrides."""

from __future__ import annotations

from .env_override_test_support import reload_default_config_with_env


def test_string_overrides(monkeypatch):
    dc = reload_default_config_with_env(
        monkeypatch,
        TRADINGAGENTS_LLM_PROVIDER="google",
        TRADINGAGENTS_DEEP_THINK_LLM="gemini-3-pro-preview",
        TRADINGAGENTS_QUICK_THINK_LLM="gemini-3-flash-preview",
        TRADINGAGENTS_LLM_BACKEND_URL="https://example.invalid/v1",
        TRADINGAGENTS_OUTPUT_LANGUAGE="Chinese",
    )
    assert dc.DEFAULT_CONFIG["llm_provider"] == "google"
    assert dc.DEFAULT_CONFIG["deep_think_llm"] == "gemini-3-pro-preview"
    assert dc.DEFAULT_CONFIG["quick_think_llm"] == "gemini-3-flash-preview"
    assert dc.DEFAULT_CONFIG["backend_url"] == "https://example.invalid/v1"
    assert dc.DEFAULT_CONFIG["output_language"] == "Chinese"


def test_tier_provider_and_backend_overrides(monkeypatch):
    dc = reload_default_config_with_env(
        monkeypatch,
        TRADINGAGENTS_DEEP_THINK_PROVIDER="anthropic",
        TRADINGAGENTS_QUICK_THINK_BACKEND_URL="http://localhost:8000/v1",
    )
    assert dc.DEFAULT_CONFIG["deep_think_provider"] == "anthropic"
    assert dc.DEFAULT_CONFIG["quick_think_backend_url"] == "http://localhost:8000/v1"
    assert dc.DEFAULT_CONFIG["quick_think_provider"] is None
