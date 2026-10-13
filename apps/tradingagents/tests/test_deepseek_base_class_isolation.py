"""Tests that DeepSeek behavior stays isolated to the subclass."""

import pytest

from tradingagents.llm_clients.openai_client import NormalizedChatOpenAI


@pytest.mark.unit
class TestBaseClassIsolation:
    def test_normalized_does_not_propagate_reasoning_content(self):
        assert not hasattr(NormalizedChatOpenAI, "_get_request_payload") or (
            NormalizedChatOpenAI._get_request_payload
            is NormalizedChatOpenAI.__bases__[0]._get_request_payload
        )
