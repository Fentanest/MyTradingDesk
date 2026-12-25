"""Text normalization helpers shared by TradingAgents and context-service."""

from __future__ import annotations

import html
import re


def strip_html(content: str) -> str:
    """Reduce Reddit's Atom HTML body to prompt-ready plain text."""
    if not content:
        return ""
    # Reddit wraps the real selftext between SC_OFF / SC_ON markers.
    if "<!-- SC_OFF -->" in content and "<!-- SC_ON -->" in content:
        content = content.split("<!-- SC_OFF -->")[1].split("<!-- SC_ON -->")[0]
    text = re.sub(r"<[^>]+>", " ", content)
    return " ".join(html.unescape(text).split())
