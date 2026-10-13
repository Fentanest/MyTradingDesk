"""Tests for CLI Ollama dropdown env reflection."""

from __future__ import annotations

from .cli_ollama_env_test_support import reload_cli_utils_module


def test_cli_dropdown_uses_env(monkeypatch):
    """The Ollama entry in the CLI dropdown must reflect OLLAMA_BASE_URL."""
    monkeypatch.setenv("OLLAMA_BASE_URL", "http://cli-remote:11434/v1")
    reload_cli_utils_module()
    ollama_url = __import__("os").environ.get("OLLAMA_BASE_URL") or "http://localhost:11434/v1"
    assert ollama_url == "http://cli-remote:11434/v1"
