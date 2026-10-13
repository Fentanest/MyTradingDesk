import pytest
from langchain_core.messages import AIMessage, HumanMessage

from .deepseek_reasoning_test_support import build_deepseek_client


@pytest.mark.unit
def test_deepseek_propagates_reasoning_content_on_send():
    client = build_deepseek_client()
    prior = AIMessage(
        content="Plan",
        additional_kwargs={"reasoning_content": "weighed bull case"},
    )
    new_user = HumanMessage(content="Refine.")
    payload = client._get_request_payload([prior, new_user])
    assistant_messages = [message for message in payload["messages"] if message.get("role") == "assistant"]
    assert assistant_messages, "assistant message missing from outgoing payload"
    assert assistant_messages[0]["reasoning_content"] == "weighed bull case"
