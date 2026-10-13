"""DeepSeek structured-output schema helpers."""

from __future__ import annotations

from pydantic import BaseModel


class SampleSchema(BaseModel):
    answer: str
