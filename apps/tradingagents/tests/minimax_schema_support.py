"""MiniMax structured-output schema support."""

from __future__ import annotations

from pydantic import BaseModel


class PickAction(BaseModel):
    action: str
