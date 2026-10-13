"""Shared helpers for registry-driven base-url resolution slices."""

from __future__ import annotations

from .ollama_client_env_test_support import reload_openai_client_module


def resolved_base_url(mod, provider, **kwargs):
    """The base URL the provider registry hands to the underlying chat model."""
    client = mod.OpenAIClient(model="m", provider=provider, **kwargs)
    return str(client.get_llm().openai_api_base)


__all__ = ["reload_openai_client_module", "resolved_base_url"]
