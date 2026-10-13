"""Tests for unified-over-legacy Google API-key precedence."""

from __future__ import annotations

from unittest.mock import patch

from .google_api_key_test_support import build_google_call_kwargs


@patch("tradingagents.llm_clients.google_client.NormalizedChatGoogleGenerativeAI")
def test_google_client_prefers_unified_api_key_over_legacy_key(mock_chat):
    call_kwargs = build_google_call_kwargs(
        mock_chat,
        api_key="unified",
        google_api_key="legacy",
    )
    assert call_kwargs.get("google_api_key") == "unified"
