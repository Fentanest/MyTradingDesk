"""Tests for legacy Google client API-key compatibility."""

from __future__ import annotations

from unittest.mock import patch

from .google_api_key_test_support import build_google_call_kwargs


@patch("tradingagents.llm_clients.google_client.NormalizedChatGoogleGenerativeAI")
def test_google_client_accepts_legacy_google_api_key(mock_chat):
    call_kwargs = build_google_call_kwargs(mock_chat, google_api_key="legacy-key-456")
    assert call_kwargs.get("google_api_key") == "legacy-key-456"
