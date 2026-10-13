"""Shared helpers for Google client API-key regression slices."""

from __future__ import annotations

from tradingagents.llm_clients.google_client import GoogleClient


def build_google_call_kwargs(mock_chat, **client_kwargs):
    mock_chat.reset_mock()
    client = GoogleClient("gemini-2.5-flash", **client_kwargs)
    client.get_llm()
    return mock_chat.call_args[1]
