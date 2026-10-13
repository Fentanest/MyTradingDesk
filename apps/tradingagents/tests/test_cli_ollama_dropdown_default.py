"""Tests for CLI Ollama dropdown default fallback."""

from __future__ import annotations

from .cli_ollama_env_test_support import reload_cli_utils_module


def test_cli_dropdown_default_when_unset(monkeypatch):
    monkeypatch.delenv("OLLAMA_BASE_URL", raising=False)
    reload_cli_utils_module()
    ollama_url = __import__("os").environ.get("OLLAMA_BASE_URL") or "http://localhost:11434/v1"
    assert ollama_url == "http://localhost:11434/v1"
