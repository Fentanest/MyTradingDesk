import pytest
from langchain_core.messages import AIMessage, HumanMessage
from langchain_core.prompt_values import ChatPromptValue

from .deepseek_reasoning_test_support import build_deepseek_client


@pytest.mark.unit
def test_deepseek_propagates_reasoning_content_through_chat_prompt_value():
    client = build_deepseek_client()
    prior = AIMessage(
        content="Plan",
        additional_kwargs={"reasoning_content": "weighed bull case"},
    )
    prompt_value = ChatPromptValue(messages=[prior, HumanMessage(content="Refine.")])
    payload = client._get_request_payload(prompt_value)
    assistant_messages = [message for message in payload["messages"] if message.get("role") == "assistant"]
    assert assistant_messages[0]["reasoning_content"] == "weighed bull case"
