from __future__ import annotations

from typing import Any, Optional


def extract_content_string(content: Any) -> Optional[str]:
    """Extract meaningful text from LangChain message payload variants."""

    def is_empty(value: Any) -> bool:
        """Whether a value carries nothing to show.

        Text is judged by whether anything was written, not by what it would
        mean as Python: a report saying "0" or "None" is a message the run
        produced, and reading it as a falsy literal dropped it from the display
        (upstream v0.5.0 6398951).
        """
        if isinstance(value, str):
            return not value.strip()
        return value is None or not bool(value)

    if is_empty(content):
        return None

    if isinstance(content, str):
        return content.strip()

    if isinstance(content, dict):
        text = content.get("text", "")
        return text.strip() if not is_empty(text) else None

    if isinstance(content, list):
        text_parts = [
            item.get("text", "").strip()
            if isinstance(item, dict) and item.get("type") == "text"
            else (item.strip() if isinstance(item, str) else "")
            for item in content
        ]
        result = " ".join(text for text in text_parts if text and not is_empty(text))
        return result or None

    return str(content).strip() if not is_empty(content) else None


def classify_message_type(message: Any) -> tuple[str, Optional[str]]:
    """Map LangChain messages to UI-friendly display buckets."""
    from langchain_core.messages import AIMessage, HumanMessage, ToolMessage

    content = extract_content_string(getattr(message, "content", None))

    if isinstance(message, HumanMessage):
        if content and content.strip() == "Continue":
            return ("Control", content)
        return ("User", content)

    if isinstance(message, ToolMessage):
        return ("Data", content)

    if isinstance(message, AIMessage):
        return ("Agent", content)

    return ("System", content)
