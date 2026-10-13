"""Shared helpers for Ollama client env-binding regression slices."""

from __future__ import annotations

import importlib


def reload_openai_client_module():
    import tradingagents.llm_clients.openai_client as mod

    return importlib.reload(mod)
