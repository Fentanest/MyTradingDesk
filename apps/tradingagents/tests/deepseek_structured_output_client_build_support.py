"""DeepSeek structured-output client build helpers."""

from __future__ import annotations

from tradingagents.llm_clients.openai_client import DeepSeekChatOpenAI


def client(model: str):
    return DeepSeekChatOpenAI(
        model=model,
        api_key="placeholder",
        base_url="https://api.deepseek.com",
    )
