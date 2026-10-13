"""Test helpers for DeepSeek reasoning_content propagation."""

import os

from tradingagents.llm_clients.openai_client import DeepSeekChatOpenAI


def build_deepseek_client():
    os.environ.setdefault("DEEPSEEK_API_KEY", "placeholder")
    return DeepSeekChatOpenAI(
        model="deepseek-v4-flash",
        api_key="placeholder",
        base_url="https://api.deepseek.com",
    )
