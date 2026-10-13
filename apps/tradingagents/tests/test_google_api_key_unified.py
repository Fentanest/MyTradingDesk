"""Tests for unified Google client API-key mapping."""

from __future__ import annotations

from unittest.mock import patch

from .google_api_key_test_support import build_google_call_kwargs


@patch("tradingagents.llm_clients.google_client.NormalizedChatGoogleGenerativeAI")
def test_google_client_maps_unified_api_key(mock_chat):
    call_kwargs = build_google_call_kwargs(mock_chat, api_key="test-key-123")
    assert call_kwargs.get("google_api_key") == "test-key-123"
