import pytest

from .deepseek_reasoning_test_support import build_deepseek_client


@pytest.mark.unit
def test_deepseek_captures_reasoning_content_on_receive():
    client = build_deepseek_client()
    result = client._create_chat_result(
        {
            "model": "deepseek-v4-flash",
            "choices": [
                {
                    "index": 0,
                    "message": {
                        "role": "assistant",
                        "content": "Plan: buy NVDA.",
                        "reasoning_content": "Step 1: trend is up. Step 2: ...",
                    },
                    "finish_reason": "stop",
                }
            ],
            "usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
        }
    )
    ai_message = result.generations[0].message
    assert ai_message.additional_kwargs["reasoning_content"] == "Step 1: trend is up. Step 2: ..."
