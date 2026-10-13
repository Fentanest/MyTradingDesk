"""MiniMax client build support."""

from __future__ import annotations

import os

from tradingagents.llm_clients.openai_client import MinimaxChatOpenAI


def build_minimax_client(model: str = "MiniMax-M2.7") -> MinimaxChatOpenAI:
    os.environ.setdefault("MINIMAX_API_KEY", "placeholder")
    return MinimaxChatOpenAI(
        model=model,
        api_key="placeholder",
        base_url="https://api.minimax.io/v1",
    )
