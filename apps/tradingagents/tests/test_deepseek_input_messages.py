"""Tests for DeepSeek input normalization helpers."""

import pytest
from langchain_core.messages import HumanMessage
from langchain_core.prompt_values import ChatPromptValue

from tradingagents.llm_clients.openai_client import _input_to_messages


@pytest.mark.unit
class TestInputToMessages:
    def test_list_input_returned_as_is(self):
        messages = [HumanMessage(content="hi")]
        assert _input_to_messages(messages) is messages

    def test_chat_prompt_value_unwrapped(self):
        messages = [HumanMessage(content="hi")]
        prompt_value = ChatPromptValue(messages=messages)
        assert _input_to_messages(prompt_value) == messages

    def test_string_input_yields_empty_list(self):
        assert _input_to_messages("hello") == []
