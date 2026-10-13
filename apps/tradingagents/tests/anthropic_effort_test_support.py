from __future__ import annotations

from tradingagents.llm_clients import anthropic_client as mod


def capture_kwargs(monkeypatch):
    captured: dict = {}
    monkeypatch.setattr(
        mod,
        "NormalizedChatAnthropic",
        lambda **kwargs: captured.setdefault("kwargs", kwargs),
    )
    return captured

