from __future__ import annotations

from langchain_core.messages import AIMessage
from langchain_core.runnables import RunnableLambda


def capture_llm(captured: dict[str, object], content: str):
    """Fake LLM that records the messages it was handed.

    Accepts both call shapes used by the analysts: a ``PromptValue`` (from
    ``prompt | llm``) and a plain message list (from the structured-output
    path, which formats the template first so the structured and free-text
    calls receive identical input).
    """

    def _invoke(prompt_value):
        to_messages = getattr(prompt_value, "to_messages", None)
        captured["messages"] = to_messages() if to_messages else list(prompt_value)
        return AIMessage(content=content)

    return RunnableLambda(_invoke)
